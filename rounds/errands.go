package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
	"loadedmile/demo/payments"
)

// Round is what every errand is given.
type Round struct {
	conf  *Config
	set   *parts.Setup
	rides func(ctx context.Context, a *parts.Agency) ([]*Ride, error)
	now   time.Time
	web   *http.Client
	kept  bool // what this errand found the last time is on disk
}

// Errand asks one part one thing and says what people should know. It may run
// again at any time: nothing it does counts twice.
type Errand struct {
	Name  string
	Every time.Duration
	Keep  bool // it hears each thing only once
	Run   func(ctx context.Context, r *Round) (found []Finding, told string, err error)
}

// refusal is an answer that asking again will not change.
type refusal struct {
	Status int
	Text   string
}

func (r *refusal) Error() string { return fmt.Sprintf("answered %d: %s", r.Status, r.Text) }

// key is what a part behind the shared sign-in wants from a program: its own key,
// which ops hands to this one too.
func (r *Round) key(at string) string {
	c := r.conf
	if c == nil {
		return ""
	}
	if c.Series != nil && c.Series.DispatchURL != "" && strings.HasPrefix(at, strings.TrimRight(c.Series.DispatchURL, "/")+"/") {
		return os.Getenv("LM_DISPATCH_KEY")
	}
	for s, env := range map[*Site]string{c.Enroll: "LM_ENROLL_KEY", c.Coding: "LM_CODING_KEY", c.Series: "LM_SERIES_KEY", c.Owed: "LM_OWED_KEY"} {
		if s != nil && strings.HasPrefix(at, strings.TrimRight(s.URL, "/")+"/") {
			return os.Getenv(env)
		}
	}
	return ""
}

func (r *Round) call(ctx context.Context, method, at string, head map[string]string, in, out any) error {
	var body io.Reader
	switch x := in.(type) {
	case nil:
	case json.RawMessage:
		body = bytes.NewReader(x)
	default:
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, at, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range head {
		req.Header.Set(k, v)
	}
	if key := r.key(at); key != "" {
		req.SetBasicAuth("rounds", key)
	}
	resp, err := r.web.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return &refusal{resp.StatusCode, short(string(raw), 400)}
	}
	switch x := out.(type) {
	case nil:
		return nil
	case *json.RawMessage:
		*x = raw
		return nil
	}
	return json.Unmarshal(raw, out)
}

func inBatches[T any](list []T, n int, f func([]T) error) error {
	for part := range slices.Chunk(list, n) {
		if err := f(part); err != nil {
			return err
		}
	}
	return nil
}

func counted(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// ---- may this agency bill this payer ----

func enrollErrand(at string) func(context.Context, *Round) ([]Finding, string, error) {
	type item struct {
		Agency  string `json:"agency_id"`
		Trip    string `json:"trip_id"`
		Claim   string `json:"claim_id,omitempty"`
		Payer   string `json:"payer_id"`
		Day     string `json:"service_date"`
		State   string `json:"pickup_state"`
		Vehicle string `json:"vehicle_id,omitempty"`
		Paid    int64  `json:"paid_cents,omitempty"`
	}
	return func(ctx context.Context, r *Round) ([]Finding, string, error) {
		g, asked := gather{}, 0
		for i := range r.set.Agencies {
			a := &r.set.Agencies[i]
			rides, err := r.rides(ctx, a)
			if err != nil {
				return nil, "", err
			}
			list, open := []item{}, map[string]bool{}
			for _, x := range rides {
				if x.Chart == nil || x.Day == "" || x.Outcome == "nobody_transported" || x.Outcome == "cancelled" {
					continue
				}
				for _, p := range x.Order {
					q := item{a.AgencyID, x.Trip, "", p, x.Day, x.Chart.Origin.Address.State, x.Chart.Vehicle, max(0, x.Paid(p))}
					for _, f := range x.Filings {
						if f.Payer == p {
							q.Claim = f.ID
						}
					}
					if x.Stage == "closed" && q.Paid == 0 {
						continue // over, and the payer has nothing to get back
					}
					list = append(list, q)
					open[x.Trip] = x.Stage != "closed"
				}
			}
			name := func(id string) string {
				if p := payerOf(a, id); p != nil {
					return p.Name
				}
				return id
			}
			err = inBatches(list, 1000, func(some []item) error {
				var got struct {
					Answers []struct {
						Trip    string `json:"trip_id"`
						Payer   string `json:"payer_id"`
						May     string `json:"may_bill"`
						Reasons []struct {
							Code string `json:"code"`
							Say  string `json:"say"`
							Do   string `json:"do"`
						} `json:"reasons"`
						FileBy string `json:"file_by"`
						Back   int64  `json:"overpayment_to_review_cents"`
					} `json:"answers"`
					Not []struct {
						Trip  string `json:"trip_id"`
						Payer string `json:"payer_id"`
						Error string `json:"error"`
					} `json:"not_answered"`
				}
				if err := r.call(ctx, "POST", at+"/v1/may-bill", nil, map[string]any{"as_of": today(a, r.now), "trips": some}, &got); err != nil {
					return err
				}
				if len(got.Answers)+len(got.Not) != len(some) {
					return fmt.Errorf("enroll answered %d of %d trips", len(got.Answers)+len(got.Not), len(some))
				}
				asked += len(some)
				for _, x := range got.Answers {
					if x.May == "yes" {
						continue
					}
					money := 0 // the reason the money belongs to
					for i, y := range x.Reasons {
						if strings.HasPrefix(y.Code, "paid") {
							money = i
						}
					}
					for i, y := range x.Reasons {
						f := g.add(a.AgencyID, x.Payer+"/"+y.Code, name(x.Payer)+": "+y.Say, y.Do, x.Trip)
						if open[x.Trip] && x.May == "hold" { // the last day to file matters only to a claim that may still go
							f.by(x.FileBy)
						}
						if i == money {
							f.Cents += x.Back
						}
					}
				}
				for _, x := range got.Not {
					g.add(a.AgencyID, x.Payer+"/not_answered", name(x.Payer)+": nobody could say whether these trips may be billed. "+x.Error, "Put the fact right on the trip. Until then this is not a yes.", x.Trip)
				}
				return nil
			})
			if err != nil {
				return nil, "", err
			}
		}
		return g.all(), counted(asked, "trip and payer asked about", "trips and payers asked about"), nil
	}
}

// ---- codes no payer accepts ----

func codingErrand(at string) func(context.Context, *Round) ([]Finding, string, error) {
	return func(ctx context.Context, r *Round) ([]Finding, string, error) {
		type use struct{ agency, trip string }
		g, asked := gather{}, 0
		uses := map[string]map[string][]use{} // by day and code
		put := func(day, code string, u use) {
			if code == "" {
				return
			}
			if uses[day] == nil {
				uses[day] = map[string][]use{}
			}
			uses[day][code] = append(uses[day][code], u)
		}
		for i := range r.set.Agencies {
			a := &r.set.Agencies[i]
			rides, err := r.rides(ctx, a)
			if err != nil {
				return nil, "", err
			}
			for _, x := range rides {
				if x.Chart == nil || x.Day == "" || x.Stage == "closed" || x.Outcome != "" {
					continue
				}
				u := use{a.AgencyID, x.Trip}
				for _, d := range x.Chart.Diagnoses {
					put(x.Day, d, u)
				}
				for _, l := range x.Lines {
					put(x.Day, l.Code, u)
				}
				put(x.Day, x.Chart.Origin.Address.Zip, u)
			}
		}
		for day, codes := range uses {
			list := []string{}
			for c := range codes {
				list = append(list, c)
			}
			slices.Sort(list)
			err := inBatches(list, 1000, func(some []string) error {
				var got struct {
					Answers []struct {
						Code  string `json:"code"`
						Known bool   `json:"known"`
						Valid bool   `json:"valid"`
						Why   string `json:"why"`
						More  []struct {
							Code  string `json:"code"`
							Title string `json:"title"`
						} `json:"more"`
					} `json:"answers"`
				}
				if err := r.call(ctx, "POST", at+"/v1/check", nil, map[string]any{"day": day, "codes": some}, &got); err != nil {
					return err
				}
				if len(got.Answers) != len(some) {
					return fmt.Errorf("coding answered %d of %d codes", len(got.Answers), len(some))
				}
				asked += len(some)
				for _, x := range got.Answers {
					if x.Valid {
						continue
					}
					do := "Ask the crew what they saw, and put the exact code on the trip."
					if len(x.More) > 0 {
						names := []string{}
						for _, m := range x.More[:min(4, len(x.More))] {
							names = append(names, m.Code+" ("+m.Title+")")
						}
						do = "Choose the exact one from the chart, such as " + strings.Join(names, ", ") + "."
					}
					code, say := x.Code, x.Why
					if !x.Known {
						code, say, do = "unknown_day", "The official code lists here do not reach the day of these trips, so nobody checked their codes.", "Update the lists in the coding part."
					}
					for _, u := range codes[x.Code] {
						g.add(u.agency, code, say+".", do, u.trip)
					}
				}
				return nil
			})
			if err != nil {
				return nil, "", err
			}
		}
		out := g.all()
		for i := range out {
			out[i].Say = strings.ReplaceAll(out[i].Say, "..", ".")
		}
		return out, counted(asked, "code checked", "codes checked"), nil
	}
}

// ---- repeating rides ----

func seriesErrand(at, dispatch, user string) func(context.Context, *Round) ([]Finding, string, error) {
	return func(ctx context.Context, r *Round) ([]Finding, string, error) {
		g, sent, asked := gather{}, 0, 0
		for i := range r.set.Agencies {
			a := &r.set.Agencies[i]
			day, _ := time.Parse(time.DateOnly, today(a, r.now))
			for from := -90; from < 90; from += 30 { // a course of treatment, and what is planned
				var feed json.RawMessage
				err := r.call(ctx, "GET", fmt.Sprintf("%s/api/agencies/%s/billing?from=%s&to=%s", dispatch, url.PathEscape(a.AgencyID), day.AddDate(0, 0, from).Format(time.DateOnly), day.AddDate(0, 0, from+29).Format(time.DateOnly)), map[string]string{"X-User-Id": user}, nil, &feed)
				if err != nil {
					return nil, "", fmt.Errorf("dispatch: %w", err)
				}
				var got struct {
					Trips int `json:"trips"`
				}
				if err := r.call(ctx, "POST", at+"/v1/dispatch", nil, feed, &got); err != nil {
					return nil, "", fmt.Errorf("series: %w", err)
				}
				sent += got.Trips
			}
			rides, err := r.rides(ctx, a)
			if err != nil {
				return nil, "", err
			}
			for _, x := range rides {
				if !x.Booked || x.Emergency || x.Stage == "closed" || len(x.Order) == 0 {
					continue
				}
				if p := payerOf(a, x.Order[0]); p == nil || p.Kind != engine.Medicare {
					continue
				}
				var ride struct {
					Billing string `json:"billing"`
					Number  string `json:"unique_tracking_number"`
					Say     string `json:"say"`
				}
				err := r.call(ctx, "GET", at+"/v1/rides/"+url.PathEscape(a.AgencyID)+"/"+url.PathEscape(x.Trip), nil, nil, &ride)
				var no *refusal
				if errors.As(err, &no) && no.Status == 404 {
					continue // not one of these
				}
				if err != nil {
					return nil, "", fmt.Errorf("series: %w", err)
				}
				asked++
				have := ""
				if x.Coverage != nil {
					for _, c := range x.Coverage.Covers {
						if c.Authorization != nil && c.Authorization.Decision == "approved" {
							have = c.Authorization.Number
						}
					}
				}
				switch {
				case ride.Billing == "wait" && len(x.Filings) == 0:
					g.add(a.AgencyID, "wait", "Medicare wants to approve these repeating rides ahead, and has not. "+ride.Say, "Hold the claims, and send the request that the series part has ready.", x.Trip)
				case ride.Billing == "wait":
					g.add(a.AgencyID, "sent_without", "Claims for repeating rides went to Medicare before it approved them.", "Send the request now. A yes can reach back to these rides.", x.Trip)
				case ride.Billing == "no_certification":
					g.add(a.AgencyID, "no_certification", "Repeating rides were driven without a physician's statement that covers them. It cannot be made up later.", "Compliance has to look before anything is billed.", x.Trip)
				case ride.Billing == "approved" && ride.Number != "" && have != ride.Number && len(x.Filings) == 0:
					g.add(a.AgencyID, "number/"+ride.Number, "Medicare approved these rides under "+ride.Number+", and the number is not on the trips.", "Put the number on the trips, so it goes on the claims.", x.Trip)
				}
			}
			var all struct {
				Work []struct {
					Patient string `json:"patient_id"`
					What    string `json:"what"`
					About   string `json:"about"`
					Due     string `json:"due_date"`
					Say     string `json:"say"`
				} `json:"work"`
			}
			if err := r.call(ctx, "GET", at+"/v1/cases?agency_id="+url.QueryEscape(a.AgencyID), nil, nil, &all); err != nil {
				return nil, "", fmt.Errorf("series: %w", err)
			}
			soon := day.AddDate(0, 0, 14).Format(time.DateOnly)
			for _, w := range all.Work {
				if w.Due <= soon {
					g.add(a.AgencyID, "work/"+w.Patient+"/"+w.What+"/"+w.About, w.Say, "Open the patient in the series part.", "").by(w.Due)
				}
			}
		}
		return g.all(), fmt.Sprintf("%s handed over, %s asked about", counted(sent, "planned ride", "planned rides"), counted(asked, "claim", "claims")), nil
	}
}

// ---- what private plans owe under Texas law ----

// Plan says who regulates a plan, which no other part knows.
type Plan struct {
	Kind     string            `json:"plan_kind"`
	Network  string            `json:"network"`
	Agencies map[string]string `json:"agencies,omitempty"`
}

var private = []string{engine.Commercial}

func owedErrand(at string, plans map[string]Plan) func(context.Context, *Round) ([]Finding, string, error) {
	type line struct {
		ID         string `json:"line_id"`
		Code       string `json:"hcpcs"`
		Units      string `json:"units"`
		Billed     int64  `json:"billed_cents"`
		Contracted int64  `json:"contracted_cents,omitempty"`
		Allowed    int64  `json:"allowed_cents"`
		Paid       int64  `json:"paid_cents"`
		Patient    int64  `json:"patient_cents"`
	}
	type ask struct {
		Agency    string `json:"agency_id"`
		Trip      string `json:"trip_id"`
		Claim     string `json:"claim_id"`
		Payer     string `json:"payer_id"`
		Name      string `json:"payer_name"`
		Kind      string `json:"plan_kind"`
		Network   string `json:"network"`
		Emergency *bool  `json:"emergency,omitempty"`
		Day       string `json:"service_date"`
		Zip       string `json:"pickup_zip"`
		State     string `json:"pickup_state"`
		NPI       string `json:"npi,omitempty"`
		SentAs    string `json:"sent_as"`
		Received  string `json:"received_date,omitempty"`
		PaidOn    string `json:"paid_date,omitempty"`
		Denied    bool   `json:"denied,omitempty"`
		Lines     []line `json:"lines"`
	}
	return func(ctx context.Context, r *Round) ([]Finding, string, error) {
		g, asked := gather{}, 0
		for i := range r.set.Agencies {
			a := &r.set.Agencies[i]
			rides, err := r.rides(ctx, a)
			if err != nil {
				return nil, "", err
			}
			list := []ask{}
			for _, x := range rides {
				if x.Chart == nil || len(x.Order) == 0 || len(x.Filings) == 0 {
					continue
				}
				p := payerOf(a, x.Order[0])
				if p == nil || !slices.Contains(private, p.Kind) {
					continue
				}
				q := ask{Agency: a.AgencyID, Trip: x.Trip, Payer: p.PayerID, Name: p.Name, Kind: "unknown", Network: "unknown", Day: x.Day, Zip: x.Chart.Origin.Address.Zip, State: x.Chart.Origin.Address.State, NPI: a.Billing.NPI, SentAs: "electronic", Lines: []line{}}
				if len(q.Zip) > 5 {
					q.Zip = q.Zip[:5]
				}
				if p.InNetwork != nil {
					q.Network = map[bool]string{true: "in", false: "out"}[*p.InNetwork]
				}
				if w, ok := plans[p.PayerID]; ok {
					q.Kind = w.Kind
					if w.Network != "" {
						q.Network = w.Network
					}
					if n := w.Agencies[a.AgencyID]; n != "" {
						q.Network = n
					}
				}
				if c := x.Chart.Call; c.EmergencyLine != nil || c.ImmediateResponse != nil {
					yes := x.Emergency
					q.Emergency = &yes
				}
				for _, f := range x.Filings {
					if f.Payer == p.PayerID && q.Claim == "" {
						q.Claim, q.Received = f.ID, f.Accepted
					}
				}
				if q.Claim == "" {
					continue
				}
				answer, on := firstAnswer(x.Postings, p.PayerID)
				q.PaidOn = on
				paid := int64(0)
				for _, l := range x.Lines {
					y := line{ID: l.LineID, Code: l.Code, Units: tenths(l.UnitsTenths), Billed: l.ChargeCents}
					if q.Network == "in" {
						y.Contracted = contracted(p, l)
					}
					for _, z := range answer {
						if z.LineID != l.LineID {
							continue
						}
						y.Paid += z.PaidCents
						for _, j := range z.Adjustments {
							if j.Group == "PR" && (j.Reason == "1" || j.Reason == "2" || j.Reason == "3") {
								y.Patient += j.AmountCents
							}
						}
					}
					y.Allowed, paid = y.Paid+y.Patient, paid+y.Paid+y.Patient
					q.Lines = append(q.Lines, y)
				}
				if len(q.Lines) == 0 {
					continue
				}
				if on != "" && paid == 0 {
					q.PaidOn, q.Denied = "", true
				}
				list = append(list, q)
			}
			err = inBatches(list, 1000, func(some []ask) error {
				var got struct {
					Results []struct {
						Trip    string `json:"trip_id"`
						Payer   string `json:"payer_id"`
						Result  string `json:"result"`
						Basis   string `json:"basis"`
						Short   int64  `json:"short_cents"`
						Penalty *struct {
							Cents    int64  `json:"cents"`
							NoticeBy string `json:"notice_by"`
						} `json:"penalty"`
						Ask []struct {
							Code string `json:"code"`
							Say  string `json:"say"`
						} `json:"ask"`
						Draft string `json:"demand_draft"`
					} `json:"results"`
					Not []struct {
						Claim string `json:"claim_id"`
						Trip  string `json:"trip_id"`
						Error string `json:"error"`
					} `json:"not_judged"`
				}
				if err := r.call(ctx, "POST", at+"/v1/owed", nil, map[string]any{"as_of": today(a, r.now), "cases": some}, &got); err != nil {
					return err
				}
				if len(got.Results)+len(got.Not) != len(some) {
					return fmt.Errorf("owed answered %d of %d claims", len(got.Results)+len(got.Not), len(some))
				}
				asked += len(some)
				for _, x := range got.Results {
					name := x.Payer
					if p := payerOf(a, x.Payer); p != nil {
						name = p.Name
					}
					switch x.Result {
					case "owed":
						f := g.add(a.AgencyID, x.Payer+"/owed", name+" paid less, or later, than Texas law says ("+x.Basis+"). A letter is drafted for each trip.", "Read the drafts, and approve or drop each one. Do not bill the patient for this money.", x.Trip)
						f.Cents += x.Short
						if x.Penalty != nil {
							f.Cents += x.Penalty.Cents
							f.by(x.Penalty.NoticeBy)
						}
						f.Papers = append(f.Papers, Paper{x.Trip, x.Draft})
					case "person":
						for _, q := range x.Ask {
							g.add(a.AgencyID, x.Payer+"/ask/"+q.Code, name+": "+q.Say, "Find it out once, and write it in the settings or on the trip.", x.Trip)
						}
					}
				}
				for _, x := range got.Not {
					g.add(a.AgencyID, "not_judged", "What the plan owes could not be judged: "+x.Error+".", "Put the fact right on the trip.", first(x.Trip, x.Claim))
				}
				return nil
			})
			if err != nil {
				return nil, "", err
			}
		}
		return g.all(), counted(asked, "claim to a private plan judged", "claims to private plans judged"), nil
	}
}

func first(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

func tenths(n int64) string {
	if n%10 == 0 {
		return fmt.Sprint(n / 10)
	}
	return fmt.Sprintf("%d.%d", n/10, n%10)
}

// contracted is the contract price of one line, when the setup can say it without
// anybody else's price list.
func contracted(p *parts.Payer, l payments.ClaimLine) int64 {
	if c, ok := p.RatesCents[l.Code]; ok {
		return (c*l.UnitsTenths + 5) / 10
	}
	if p.PercentBps > 0 {
		return (l.ChargeCents*p.PercentBps + 5000) / 10000
	}
	return 0
}

// firstAnswer is what the plan said first and did not take back.
func firstAnswer(all []payments.Posting, payer string) (out []payments.Posting, on string) {
	gone := map[string]bool{}
	for _, p := range all {
		if p.PayerID == payer && p.Reverses != "" {
			gone[p.Reverses], gone[p.AnswerID] = true, true
		}
	}
	id := ""
	for _, p := range all {
		if p.PayerID != payer || gone[p.AnswerID] {
			continue
		}
		if id == "" {
			id, on = p.AnswerID, p.Date
		}
		if p.AnswerID == id {
			out = append(out, p)
		}
	}
	return
}

// ---- trips a hospital or nursing home owes ----

func facilitiesErrand(at string, key func(agency string) string) func(context.Context, *Round) ([]Finding, string, error) {
	type place struct {
		Kind string `json:"kind"`
		ID   string `json:"facility_id"`
	}
	kinds := map[string]string{"hospital": "hospital", "skilled_nursing": "nursing_home", "nursing_facility": "nursing_home", "hospice": "hospice", "dialysis_center": "dialysis_center", "physician_office": "doctor_office", "residence": "home", "scene": "scene"}
	type heard struct {
		id   string
		head map[string]string
	}
	saved := []heard{} // what the last visit wrote down, so it can be taken off their list now
	return func(ctx context.Context, r *Round) ([]Finding, string, error) {
		g, sent := gather{}, 0
		if !r.kept {
			saved = nil // it was heard and never written down, so it is heard again
		}
		for _, e := range saved {
			if err := r.call(ctx, "POST", at+"/v1/events/"+url.PathEscape(e.id)+"/ack", e.head, nil, nil); err != nil {
				return nil, "", err
			}
		}
		saved = nil
		for i := range r.set.Agencies {
			a := &r.set.Agencies[i]
			k := key(a.AgencyID)
			if k == "" {
				return nil, "", fmt.Errorf("there is no key for agency %s", a.AgencyID)
			}
			head := map[string]string{"Authorization": "Bearer " + k}
			rides, err := r.rides(ctx, a)
			if err != nil {
				return nil, "", err
			}
			homes, trips := map[string]map[string]any{}, []map[string]any{}
			end := func(p engine.Place) place {
				k := kinds[p.Kind]
				if k == "" {
					k = "other"
				}
				if k != "hospital" && k != "nursing_home" && k != "hospice" || strings.TrimSpace(p.Name) == "" {
					return place{k, ""}
				}
				h := sha256.Sum256([]byte(strings.ToLower(strings.Join(strings.Fields(p.Name), " ")) + "|" + p.Address.Zip))
				id := "F-" + hex.EncodeToString(h[:6])
				homes[id] = map[string]any{"facility_id": id, "version": 1, "name": p.Name, "kind": k, "address": strings.TrimSpace(fmt.Sprintf("%s, %s, %s %s", p.Address.Street, p.Address.City, p.Address.State, p.Address.Zip))}
				return place{k, id}
			}
			for _, x := range rides {
				if x.Chart == nil || x.Coverage == nil || len(x.Order) == 0 || x.Outcome == "nobody_transported" || x.Outcome == "cancelled" {
					continue
				}
				from, to := end(x.Chart.Origin), end(x.Chart.Destination)
				stays, papers := []map[string]string{}, []map[string]string{}
				for _, c := range x.Coverage.Covers {
					if c.SNFPartA != nil && *c.SNFPartA {
						for _, p := range []place{from, to} {
							if p.Kind == "nursing_home" && len(stays) == 0 {
								stays = append(stays, map[string]string{"kind": "snf_part_a", "facility_id": p.ID, "from": x.Day, "to": ""})
								papers = append(papers, map[string]string{"document_id": "coverage-" + x.Coverage.CheckedOn, "kind": "eligibility"})
							}
						}
					}
				}
				if s := x.Chart.InpatientStay; s != nil && s.Admitted != "" {
					for _, p := range []place{from, to} {
						if p.Kind == "hospital" && (len(stays) == 0 || stays[len(stays)-1]["kind"] != "hospital_inpatient") {
							stays = append(stays, map[string]string{"kind": "hospital_inpatient", "facility_id": p.ID, "from": string(s.Admitted), "to": string(s.Discharged)})
						}
					}
				}
				payer := map[string]any{"status": "not_billed", "paid_cents": max(0, x.Paid(x.Order[0])), "denial": "", "bill_cents": 0}
				if len(x.Filings) > 0 {
					payer["status"], payer["bill_cents"] = "sent", x.Filings[0].Cents
				}
				if answer, on := firstAnswer(x.Postings, x.Order[0]); on != "" {
					payer["status"] = "denied"
					for _, p := range answer {
						if p.PaidCents > 0 {
							payer["status"] = "paid"
						}
						for _, j := range p.Adjustments {
							switch j.Reason {
							case "197":
								payer["denial"] = "no_authorization"
							case "190", "97":
								payer["denial"] = "bundled"
							}
						}
					}
					if payer["status"] == "denied" && payer["denial"] == "" {
						payer["denial"] = "other"
					}
					if payer["status"] == "paid" {
						payer["denial"] = ""
					}
					if payer["denial"] == "no_authorization" {
						papers = append(papers, map[string]string{"document_id": "answer-" + answer[0].AnswerID, "kind": "denied_bill"})
					}
				}
				if len(stays) == 0 && payer["denial"] != "no_authorization" && payer["denial"] != "bundled" {
					continue // nothing points to a facility
				}
				p := payerOf(a, x.Order[0])
				if p == nil || len(x.Lines) == 0 {
					continue
				}
				kind := map[string]string{engine.Medicare: "medicare", engine.MedicareAdvantage: "medicare_advantage", engine.TexasMedicaid: "medicaid", engine.Commercial: "commercial"}[p.Kind]
				if kind == "" {
					kind = "other"
				}
				if kind == "medicare" && len(x.Order) > 1 {
					if q := payerOf(a, x.Order[1]); q != nil && q.Kind == engine.TexasMedicaid {
						kind = "medicare_and_medicaid"
					}
				}
				miles, level := int64(0), ""
				for _, l := range x.Lines {
					if l.Code == "A0425" {
						miles += l.UnitsTenths
					} else if level == "" {
						level = l.Code
					}
				}
				n := x.Chart.Necessity
				facts := map[string]any{"service_date": x.Day, "emergency": x.Emergency, "payer_kind": kind, "from": from, "to": to, "stays": stays, "payer": payer, "documents": papers}
				if n.CannotWalk != nil || n.Stretcher != nil {
					facts["medically_necessary"] = n.CannotWalk != nil && *n.CannotWalk || n.Stretcher != nil && *n.Stretcher
				}
				trips = append(trips, map[string]any{"trip_id": x.Trip, "version": 1 + len(x.Postings) + len(x.Filings), "patient": x.Chart.Patient.LastName + ", " + x.Chart.Patient.FirstName, "level": level, "miles_tenths": miles, "facts": facts})
			}
			places := []map[string]any{}
			for _, h := range homes {
				places = append(places, h)
			}
			slices.SortFunc(places, func(x, y map[string]any) int {
				return strings.Compare(x["facility_id"].(string), y["facility_id"].(string))
			})
			if len(trips) == 0 {
				places = nil
			}
			tell := func(f, t []map[string]any) error {
				in := map[string]any{"agency_id": a.AgencyID, "facilities": f, "trips": t}
				if f == nil {
					delete(in, "facilities")
				}
				raw, err := json.Marshal(in)
				if err != nil {
					return err
				}
				h := sha256.Sum256(raw) // the same news has the same name, so it counts once
				in["message_id"] = "rounds-" + hex.EncodeToString(h[:12])
				return r.call(ctx, "POST", at+"/v1/feed", head, in, nil)
			}
			if err := inBatches(places, 200, func(some []map[string]any) error { return tell(some, []map[string]any{}) }); err != nil {
				return nil, "", err
			}
			if err := inBatches(trips, 200, func(some []map[string]any) error { return tell(nil, some) }); err != nil {
				return nil, "", err
			}
			sent += len(trips)
			var got struct {
				Events []struct {
					ID   string `json:"event_id"`
					Type string `json:"type"`
					Body struct {
						Trip string `json:"trip_id"`
						Why  string `json:"why"`
						Rule string `json:"rule"`
						Back int64  `json:"pay_back_cents"`
						By   string `json:"bill_by"`
					} `json:"body"`
				} `json:"events"`
			}
			if err := r.call(ctx, "GET", at+"/v1/events?limit=1000", head, nil, &got); err != nil {
				return nil, "", err
			}
			for _, e := range got.Events {
				switch e.Type {
				case "facility.owes":
					f := g.add(a.AgencyID, "owes/"+e.Body.Trip, "A facility owes for this trip, not the insurance or the patient. "+e.Body.Why, "Stop the claim and any bill to the patient. The bill to the facility waits in the facilities part.", e.Body.Trip)
					f.Cents = e.Body.Back
				case "trip.back_to_insurance":
					g.add(a.AgencyID, "back/"+e.Body.Trip, "The facility does not owe for this trip after all. "+e.Body.Why, "Bill the insurance.", e.Body.Trip).by(e.Body.By)
				default:
					continue // for gateway and the others
				}
				saved = append(saved, heard{e.ID, head})
			}
		}
		return g.all(), counted(sent, "trip handed over", "trips handed over"), nil
	}
}

// ---- a program of another part, by the clock ----

func commandErrand(run []string, say, do string) func(context.Context, *Round) ([]Finding, string, error) {
	return func(ctx context.Context, _ *Round) ([]Finding, string, error) {
		c := exec.CommandContext(ctx, run[0], run[1:]...)
		c.Env = os.Environ()
		c.WaitDelay = 5 * time.Second
		out, err := c.CombinedOutput()
		words := short(string(out), 500)
		var bad *exec.ExitError
		if errors.As(err, &bad) && bad.Exited() && say != "" { // it worked, and it has something to say
			g := gather{}
			g.add("", "said_no", say+" It says: "+words, do, "")
			return g.all(), "it has something to say", nil
		}
		if err != nil {
			return nil, "", fmt.Errorf("%w: %s", err, words)
		}
		l := strings.Split(words, "\n")
		return nil, short(l[len(l)-1], 160), nil
	}
}
