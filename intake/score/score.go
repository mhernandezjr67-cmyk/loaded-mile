// Package score sends made-up exports through the real door and compares what
// comes out with the answer key.
package score

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/intake/care"
	"loadedmile/intake/desk"
	"loadedmile/intake/fake"
	"loadedmile/intake/web"
)

// Result is what the trial found. Wrong has the first examples of each trouble.
type Result struct {
	Calls     int                 `json:"calls"`
	Files     int                 `json:"files"`
	Reports   int                 `json:"reports"`
	Seconds   float64             `json:"seconds"`
	PerSecond float64             `json:"reports_per_second"`
	MemoryMB  uint64              `json:"program_memory_mb"`
	Facts     int                 `json:"facts_compared"`
	Right     int                 `json:"facts_right"`
	Checks    map[string][2]int   `json:"checks"` // right, all
	Wrong     map[string][]string `json:"wrong"`
	Messes    map[string]int      `json:"troubles_put_in"`
	Codes     map[string]int      `json:"web_service_answers"`
}

func (r *Result) check(what string, ok bool, format string, a ...any) {
	c := r.Checks[what]
	c[1]++
	if ok {
		c[0]++
	} else if len(r.Wrong[what]) < 5 {
		r.Wrong[what] = append(r.Wrong[what], fmt.Sprintf(format, a...))
	}
	r.Checks[what] = c
}

// OK says whether every check held.
func (r *Result) OK() bool { return len(r.Wrong) == 0 }

const soap = `<?xml version="1.0"?><soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/" xmlns:ws="http://ws.nemsis.org/"><soapenv:Header/><soapenv:Body><ws:SubmitDataRequest><ws:username>%s</ws:username><ws:password>%s</ws:password><ws:organization>%s</ws:organization><ws:requestType>SubmitData</ws:requestType><ws:submitPayload><ws:payloadOfXmlElement>`
const soapEnd = `</ws:payloadOfXmlElement></ws:submitPayload><ws:requestDataSchema>%s</ws:requestDataSchema><ws:schemaVersion>3.5.1</ws:schemaVersion><ws:additionalInfo></ws:additionalInfo></ws:SubmitDataRequest></soapenv:Body></soapenv:Envelope>`

// Send puts one file through the web service and gives its status code.
func Send(url, user, password, org, schema string, body []byte) (string, error) {
	if i := bytes.Index(body, []byte("?>")); i > 0 && bytes.HasPrefix(body, []byte("<?xml")) {
		if bytes.Contains(body[:i], []byte("windows-1252")) { // inside a message everything is UTF-8
			body = bytes.ReplaceAll(body, []byte{0x96}, []byte("\u2013"))
		}
		body = body[i+2:]
	}
	b := append([]byte(fmt.Sprintf(soap, user, password, org)), body...)
	b = append(b, fmt.Sprintf(soapEnd, schema)...)
	resp, err := http.Post(url+"/nemsis", "text/xml; charset=utf-8", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck // only read
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	var x struct {
		Code string `xml:"Body>SubmitDataResponse>statusCode"`
	}
	if err := xml.Unmarshal(got, &x); err != nil || x.Code == "" {
		return "", fmt.Errorf("no answer from the web service: %.300s", got)
	}
	return x.Code, nil
}

// Setup makes the made-up agencies with their lists, run lists and a sender each.
func Setup(ctx context.Context, d *desk.Desk, set *fake.Set, url string) (map[string]string, error) {
	pw := map[string]string{}
	runs := map[string][]desk.Run{}
	seen := map[string]bool{}
	for _, t := range append(slices.Clone(set.Trips), set.Missing...) {
		if k := t.Agency.ID + t.Run; !seen[k] {
			seen[k] = true
			runs[t.Agency.ID] = append(runs[t.Agency.ID], desk.Run{Number: t.Run, Unit: "Unit " + t.Unit, Date: t.Sent.Format(time.DateOnly), SentAt: t.Sent.Format(time.RFC3339)})
		}
	}
	for _, a := range set.Agencies {
		s := desk.Settings{Agency: care.Agency{AgencyID: a.ID, Name: a.Name, State: "TX", StateNumbers: []string{a.Number}, TimeZone: a.Zone, FormAssigns: true, FormReleases: true}}
		if a.Style == "batch" {
			s.Custom = map[string]string{"charted_miles": "pretendTrip.07"}
		}
		if err := d.SaveAgency(ctx, s, "trial"); err != nil {
			return nil, err
		}
		p, err := d.AddProgram(ctx, desk.Program{Username: "send-" + a.ID, Kind: "sender", Agencies: []string{a.ID}, Name: a.Style + " charting"}, "trial")
		if err != nil {
			return nil, err
		}
		pw[a.ID] = p
		if code, err := Send(url, "send-"+a.ID, p, a.ID, "62", a.Lists()); err != nil || code != "1" {
			return nil, fmt.Errorf("the lists of %s: code %s, %v", a.ID, code, err)
		}
		if _, err := d.SaveRuns(ctx, a.ID, runs[a.ID], "trial"); err != nil {
			return nil, err
		}
	}
	return pw, nil
}

// Run does the whole trial on an empty database.
func Run(ctx context.Context, d *desk.Desk, calls int, seed uint64) (*Result, error) {
	set := fake.Make(calls, seed)
	d.Now = func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) }
	srv := httptest.NewServer((&web.Server{Desk: d, Door: &desk.Door{Desk: d}}).Handler())
	defer srv.Close()
	res := &Result{Calls: calls, Checks: map[string][2]int{}, Wrong: map[string][]string{}, Messes: map[string]int{}, Codes: map[string]int{}}
	pw, err := Setup(ctx, d, set, srv.URL)
	if err != nil {
		return nil, err
	}
	// Files arrive in any order, several at once.
	send := func(files []fake.File) error {
		r := rand.New(rand.NewPCG(seed, 99))
		order := r.Perm(len(files))
		var wg sync.WaitGroup
		var mu sync.Mutex
		var bad error
		next := make(chan int)
		for range 8 {
			wg.Go(func() {
				for i := range next {
					f := files[order[i]]
					code, err := Send(srv.URL, "send-"+f.Agency.ID, pw[f.Agency.ID], f.Agency.ID, "61", f.Body)
					mu.Lock()
					if err != nil && bad == nil {
						bad = fmt.Errorf("%s: %w", f.Name, err)
					}
					res.Codes[code]++
					mu.Unlock()
				}
			})
		}
		for i := range files {
			next <- i
		}
		close(next)
		wg.Wait()
		return bad
	}
	for _, t := range set.Trips {
		res.Reports++
		if t.Mess != "" {
			res.Messes[t.Mess]++
		}
	}
	res.Messes["no report"] = len(set.Missing)
	res.Files = len(set.Files)
	var high uint64
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				high = max(high, m.Sys-m.HeapReleased)
			}
		}
	}()
	start := time.Now()
	if err := send(set.Files); err != nil {
		return nil, err
	}
	res.Seconds = time.Since(start).Seconds()
	close(stop)
	res.MemoryMB = high >> 20
	res.PerSecond = float64(res.Reports) / res.Seconds
	d.Now = func() time.Time { return time.Date(2027, 1, 1, 13, 0, 0, 0, time.UTC) } // a day later, nothing waits for time any more
	if _, _, err := d.Tick(ctx); err != nil {
		return nil, err
	}
	if err := res.compare(ctx, d, set, false); err != nil {
		return nil, err
	}
	res.Files += len(set.Later)
	if err := send(set.Later); err != nil {
		return nil, err
	}
	return res, res.compare(ctx, d, set, true)
}

type got struct {
	line desk.TripLine
	page care.Chart
}

func (r *Result) compare(ctx context.Context, d *desk.Desk, set *fake.Set, later bool) error {
	for _, a := range set.Agencies {
		have := map[string]got{}
		rows, err := d.DB.Query(ctx, "SELECT trip_id, status, chart FROM intake.trip WHERE agency_id = $1", a.ID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var g got
			if err := rows.Scan(&g.line.TripID, &g.line.Status, &g.page); err != nil {
				return err
			}
			if _, twice := have[g.page.Report]; twice {
				r.check("one trip for each report", false, "%s: report %s has two trips", a.ID, g.page.Report)
			}
			have[g.page.Report] = g
		}
		if err := rows.Err(); err != nil {
			return err
		}
		wrote := map[string]int{}
		var feed []desk.FeedLine
		for after := int64(0); ; {
			l, err := d.Feed(ctx, a.ID, after, 1000)
			if err != nil {
				return err
			}
			if len(l) == 0 {
				break
			}
			feed = append(feed, l...)
			after = l[len(l)-1].Seq
		}
		for i, l := range feed {
			wrote[l.TripID]++
			r.check("the list for billing has no gap", l.Seq == int64(i+1), "%s: line %d has number %d", a.ID, i+1, l.Seq)
		}
		n, late := 0, map[string]bool{}
		for _, t := range set.Missing {
			if t.Agency == a {
				late[t.Run] = true
			}
		}
		for _, t := range set.Trips {
			if t.Agency != a {
				continue
			}
			if t.NoGo {
				late[t.Run] = true
				continue
			}
			n++
			g, ok := have[t.Number]
			r.check("every good report became a trip", ok, "%s: report %s is not here", a.ID, t.Number)
			if !ok {
				continue
			}
			fixed := set.Fixed[a.ID+"/"+t.Number]
			if !later {
				r.facts(t, &g)
				r.asked(t, &g)
				if t.Mess == "charted twice" { // whichever came first may have gone on, but never both
					twin := have[t.Twin]
					r.check("a trip charted twice is billed once at most", wrote[g.line.TripID]+wrote[twin.line.TripID] <= 1 && g.line.Status != desk.Released, "%s %s: both went on, or %s is not marked", a.ID, t.Number, g.line.TripID)
					continue
				}
				r.check("only clear trips were handed on", (wrote[g.line.TripID] == 1) == !t.Stops && wrote[g.line.TripID] <= 1, "%s %s (%s): on the list %d times, status %s", a.ID, t.Number, t.Mess, wrote[g.line.TripID], g.line.Status)
				continue
			}
			switch fixed {
			case "same":
				r.check("a correction that changes nothing for billing passes", g.line.Status == desk.Released && wrote[g.line.TripID] == 1, "%s %s: status %s", a.ID, t.Number, g.line.Status)
			case "changed":
				r.check("a correction that matters waits for a person", g.line.Status == desk.Changed && wrote[g.line.TripID] == 1, "%s %s: status %s", a.ID, t.Number, g.line.Status)
			default:
				if t.Mess == "charted twice" {
					continue
				}
				r.check("repeats change nothing", wrote[g.line.TripID] <= 1 && (g.line.Status == desk.Released) == !t.Stops, "%s %s (%s): status %s, on the list %d times", a.ID, t.Number, t.Mess, g.line.Status, wrote[g.line.TripID])
			}
		}
		r.check("no trip from nowhere", len(have) == n, "%s: %d trips for %d reports", a.ID, len(have), n)
		runs, err := d.Runs(ctx, a.ID, "late", 1_000_000)
		if err != nil {
			return err
		}
		for _, x := range runs {
			r.check("missing reports are found", late[x.Number], "%s: run %s is called missing", a.ID, x.Number)
			delete(late, x.Number)
		}
		for x := range late {
			r.check("missing reports are found", false, "%s: run %s was not noticed", a.ID, x)
		}
		s, err := d.Summary(ctx, a.ID)
		if err != nil {
			return err
		}
		sum := 0
		for _, v := range s.Runs {
			sum += v
		}
		r.check("the counts add up", sum == s.AllRuns && s.Trips[desk.Waiting]+s.Trips[desk.Ready]+s.Trips[desk.Released]+s.Trips[desk.Changed]+s.Trips[desk.SetAside] == s.AllTrips, "%s: %+v", a.ID, s)
	}
	return nil
}

func (r *Result) asked(t *fake.Trip, g *got) {
	want, have := slices.Clone(t.Asks), []string{}
	for _, q := range g.page.Questions {
		if q.Code == "city_number" || q.Code == "zip_other_state" {
			continue
		}
		if !slices.Contains(have, q.Code) {
			have = append(have, q.Code)
		}
	}
	sort.Strings(want)
	sort.Strings(have)
	r.check("the right questions are asked", slices.Equal(want, have), "%s %s (%s): asked %v, should ask %v", t.Agency.ID, t.Number, t.Mess, have, want)
}

// facts compares a trip with what happened, fact by fact.
func (r *Result) facts(t *fake.Trip, g *got) {
	x := &g.page.Trip
	is := func(field, want, have string) {
		r.Facts++
		if want == have {
			r.Right++
		}
		r.check("facts", want == have, "%s %s (%s) %s: %q, should be %q", t.Agency.ID, t.Number, t.Mess, field, have, want)
	}
	carried := t.Outcome == "carried"
	outcome := map[string]string{"carried": engine.Transported, "refused": engine.NoTransport, "no_patient": engine.NoTransport, "tried": engine.DiedBeforeLoading, "dead": ""}[t.Outcome]
	is("outcome", outcome, x.Outcome)
	day := t.Sent
	switch {
	case carried:
		day = t.Left
		is("pickup_time", t.Left.Format("15:04"), x.PickupTime)
		is("dropoff_time", t.There.Format("15:04"), x.DropoffTime)
	case t.Outcome != "no_patient":
		day = t.Scene
	default:
		day = t.Moving
	}
	is("date_of_service", day.Format(time.DateOnly), string(x.DateOfService))
	is("run", t.Run, g.page.Run)
	is("unit", t.Unit, g.page.Unit)
	if t.Outcome != "no_patient" {
		is("last_name", t.Last, x.Patient.LastName)
		is("first_name", t.First, x.Patient.FirstName)
		is("birth_date", t.Birth, string(x.Patient.BirthDate))
		is("sex", t.Sex, x.Patient.Sex)
		is("street", t.Street, x.Patient.Address.Street)
		is("zip", t.Zip, x.Patient.Address.Zip)
		is("state", "TX", x.Patient.Address.State)
		is("diagnoses", strings.Join(t.Dx, " "), strings.Join(x.Diagnoses, " "))
		kinds := map[string]string{"MB": "medicare", "MC": "texas_medicaid", "CI": "commercial"}
		want, have := t.Payer+"/"+kinds[t.PayerType]+"/"+t.Member, ""
		if t.Second != "" {
			want += " " + t.Second + "/texas_medicaid/" + t.Second2
		}
		for _, p := range x.Payers {
			have += " " + p.Name + "/" + p.Kind + "/" + p.MemberID
		}
		is("payers", want, strings.TrimSpace(have))
	}
	crew := func(p fake.Person) string {
		if p.Number == "777777" {
			return "crew member 777777/emt"
		}
		return p.First + " " + p.Last + "/" + map[string]string{"9925007": "paramedic", "9925005": "emt", "9925001": "aemt"}[p.Level]
	}
	if len(x.Crew) == 2 {
		is("crew", crew(t.Crew[0])+", "+crew(t.Crew[1]), x.Crew[0].Name+"/"+x.Crew[0].Level+", "+x.Crew[1].Name+"/"+x.Crew[1].Level)
	} else {
		is("crew", "2 people", fmt.Sprint(len(x.Crew)))
	}
	is("emergency", fmt.Sprint(t.Service == "2205001"), fmt.Sprint(x.Call.EmergencyLine != nil && *x.Call.EmergencyLine))
	if !carried {
		return
	}
	loaded := ""
	if a, b := x.Mileage.OdometerAtPickup, x.Mileage.OdometerAtDestination; a != nil && b != nil {
		loaded = (*b - *a).String()
	} else if x.Mileage.Charted != nil {
		loaded = x.Mileage.Charted.String()
	}
	want := ""
	if t.Miles > 0 {
		want = engine.Quantity(t.Miles * 100).String()
	}
	is("loaded_miles", want, loaded)
	from, to := "scene", or(t.To.Kind, care.NursingHome)
	switch {
	case t.Home:
		from = "residence"
	case t.From != nil:
		from = t.From.Kind
	}
	is("origin", from, x.Origin.Kind)
	is("destination", t.To.Name+"/"+to+"/"+t.To.Zip, x.Destination.Name+"/"+x.Destination.Kind+"/"+x.Destination.Address.Zip)
	is("patients_on_board", fmt.Sprint(t.Riders), fmt.Sprint(x.PatientsOnBoard))
	others := 0
	if t.Mess == "two patients" {
		others = 1
	}
	is("other_patients", fmt.Sprint(others), fmt.Sprint(len(x.OtherPatients)))
	is("medicines", fmt.Sprint(len(t.Meds)), fmt.Sprint(len(x.Care.Medications)))
	is("procedures", fmt.Sprint(len(t.Procs)), fmt.Sprint(len(x.Care.Procedures)))
	kind := ""
	if x.Signature != nil {
		kind = x.Signature.Kind
	}
	is("signature", t.Sign, kind)
	is("certification", fmt.Sprint(t.PCS), fmt.Sprint(x.PCS != nil && x.PCS.SignerName == "Nurse Signer" && x.PCS.SignerRole == "registered_nurse" && x.PCS.SignedDate == engine.Date(t.Sent.Format(time.DateOnly))))
	is("stretcher", fmt.Sprint(t.Stretcher), fmt.Sprint(x.Necessity.Stretcher != nil && *x.Necessity.Stretcher))
}

func or(a, b string) string {
	if a == "" {
		return b
	}
	return a
}
