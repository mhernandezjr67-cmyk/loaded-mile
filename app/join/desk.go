package join

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/app/parts"
	"loadedmile/demo/payments"
	"loadedmile/workspace/api"
	"loadedmile/workspace/desk"
	"loadedmile/workspace/records"
)

// This file puts the work list into the workspace part, the screen a biller
// works in, and carries out what people answer there.
//
// That screen has no sign-in: a name is chosen from a list and nothing proves
// it. So answers given there count only for what needs no approver. Money and
// compliance questions show there, and are answered with a person's own key.

// deskDays is how long a closed trip stays on the screen.
const deskDays = 60

// Desk opens the biller's screen. pages holds that part's web folder.
func (a *App) Desk(ctx context.Context, pages fs.FS) (http.Handler, error) {
	src := &deskSource{a: a, ctx: ctx}
	d, err := desk.Open(src, filepath.Join(a.Data, "workspace.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	a.closers = append(a.closers, func() { d.Close() }) //nolint:errcheck // every answer is on disk already
	go func() {
		rest := 5 * time.Second
		for ctx.Err() == nil {
			pause(ctx, rest)
			if err := a.takeAnswers(ctx, d); err != nil && ctx.Err() == nil {
				slog.Warn("answers from the workspace", "error", err)
			}
			began := time.Now()
			if err := d.Reload(); err != nil && ctx.Err() == nil {
				slog.Warn("the workspace keeps its last list", "error", err)
			}
			rest = max(5*time.Second, 15*time.Since(began)) // a long list is read less often, so billing never waits for it
		}
	}()
	return api.Handler(d, pages), nil
}

func itemID(w Work) string { return w.AgencyID + "~" + strings.ReplaceAll(w.WorkID, "/", "~") }

// takeAnswers carries out answers people can no longer undo, each once.
func (a *App) takeAnswers(ctx context.Context, d *desk.Desk) error {
	if _, err := d.Collect(); err != nil {
		return err
	}
	for i := range a.Setup.Agencies {
		ag := &a.Setup.Agencies[i]
		var after int
		if err := a.In(ctx, ag.AgencyID, func(t *Tx) error {
			v, err := t.cursor("workspace")
			after, _ = strconv.Atoi(v)
			return err
		}); err != nil {
			return err
		}
		for _, x := range d.Decisions(after, 1000) {
			if x.AgencyID == ag.AgencyID {
				if err := a.takeAnswer(ctx, ag, x); err != nil {
					return err
				}
			}
			if err := a.In(ctx, ag.AgencyID, func(t *Tx) error { return t.setCursor("workspace", strconv.Itoa(x.Seq)) }); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *App) takeAnswer(ctx context.Context, ag *parts.Agency, x desk.Decision) error {
	who := (*parts.Person)(nil)
	for i := range ag.People {
		if ag.People[i].Email == x.UserID {
			who = &ag.People[i]
		}
	}
	r := Reply{Action: x.AnswerID, Words: x.Typed, Fields: map[string]string{}}
	if f := typedField[x.AnswerID]; f != "" {
		r.Fields[f], r.Words = x.Typed, "Answered on the billing screen."
	}
	why := ""
	switch {
	case x.AnswerID == "with_key":
		return nil
	case who == nil:
		why = "Nobody at this agency has that name."
	case !openAnswer(x.Kind, x.AnswerID):
		why = "This answer takes a person's own key."
	default:
		// The screen proves nobody, so it never lends an approver's rights.
		plain := *who
		plain.May = slices.DeleteFunc(slices.Clone(who.May), func(m string) bool { return m == "refund" || m == "write_off" })
		err := a.Answer(ctx, ag.AgencyID, strings.ReplaceAll(strings.TrimPrefix(x.ItemID, ag.AgencyID+"~"), "~", "/"), &plain, r)
		if no, ok := parts.IsRefused(err); ok {
			if no.Code == "nothing_waiting" {
				return nil // carried out before a crash, or settled by someone else
			}
			why = no.Text
		} else if err != nil {
			return err
		}
	}
	if why == "" {
		return nil
	}
	return a.In(ctx, ag.AgencyID, func(t *Tx) error {
		tr, err := t.trip(x.TripID)
		if err != nil || tr == nil {
			return err
		}
		return joinErr(tr.step("the program", "answer.not_taken", map[string]any{"answer": x.AnswerID, "why": why}), tr.save())
	})
}

// typedField names what the typed words of an answer mean.
var typedField = map[string]string{"miles": "miles", "level": "level", "authorization": "number", "lacked": "lacked", "added_on": "added_on"}

// queueOf sorts our questions into the screen's queues.
var queueOf = map[string]string{
	"missing_paper": "papers", "paper_to_read": "papers", "paper_without_trip": "papers", "no_chart": "papers", "paper_to_confirm": "papers",
	"payer_order": "coverage", "coverage_refused": "coverage", "insurance_unknown": "coverage", "second_insurance": "coverage", "plan_term": "coverage", "service_lacked": "coverage", "medicaid_added": "coverage", "insurance": "coverage", "authorization_denied": "coverage", "authorization_slow": "coverage",
	"missing_facts": "details", "check_level": "coding", "miles_disagree": "coding", "possible_duplicate": "coding", "check_outcome": "coding", "no_price": "coding", "chart_changed": "coding",
	"claim_rejected": "sentback", "claim_stopped": "sentback", "mail_claim": "sentback", "compliance_question": "sentback", "service_refused": "sentback", "kept_failing": "sentback", "too_late_to_file": "sentback", "already_billed": "sentback",
	"denied": "denials", "approve_appeal": "denials", "all_taken_back": "denials", "help": "patients", "dispute": "patients", "needs_review": "patients", "bankruptcy": "patients", "death": "patients", "bad_address": "patients",
	"approval:write_off": "patients", "approval:refund": "patients", "approval:collections": "patients", "payer_silent": "quiet", "no_receipt": "quiet",
	"compliance_sample": "coding", "no_answer": "quiet", "payer_out_of_date": "quiet",
}

// openAnswer says whether an answer may be given without a key.
func openAnswer(code, action string) bool {
	switch {
	case strings.HasPrefix(code, "approv"), strings.HasPrefix(code, "compliance"), code == "claim_stopped", code == "claim_rejected", code == "refund_gone":
		return false
	}
	return slices.Contains([]string{"retry", "wait", "separate", "miles", "level", "authorization", "appeal", "to_patient", "dismiss", "answer", "done", "asked_the_payer", "asked_the_bank", "asked_the_crew", "told_the_payer", "accept", "try_again", "lacked", "had_it", "added_on"}, action)
}

func plainWords(s string) string {
	return capital(strings.NewReplacer("_", " ", ".", " ", ":", " ").Replace(s))
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

var titles = map[string]string{"approval:collections": "Send this bill to collections?", "approval:write_off": "Forgive part of this bill?", "approval:refund": "Pay the patient back?", "approve_refund": "Pay this back to the payer?",
	"approve_write_off": "Write this off?", "approve_appeal": "Send this appeal?", "help": "The patient asks for help paying", "dispute": "The patient says the bill is wrong", "insurance": "The patient found insurance", "bad_address": "Where does this patient live now?", "plan_term": "What does this plan want?", "service_lacked": "What did the first hospital lack?", "medicaid_added": "When did the state give Medicaid?",
	"claim_stopped": "The claim cannot go", "mail_claim": "Print this claim and mail it", "insurance_unknown": "Does this patient have insurance?", "second_insurance": "Which insurance got this claim from Medicare?", "claim_rejected": "The claim cannot go", "compliance_question": "Send this corrected claim?", "paper_to_confirm": "Who signed this paper?", "paper_to_read": "A paper came", "missing_paper": "A paper never came",
	"payer_silent": "The payer has not answered", "no_receipt": "Nobody says the claim arrived", "denied": "The claim was denied", "no_chart": "The chart never came", "all_taken_back": "The payer took its money back", "balance_left": "Money is left over",
	"compliance_sample": "Read this finished claim", "compliance_refund": "Give this money back", "refund_gone": "Is nothing left to give back?", "payment_held": "Whose money is this?",
	"payer_out_of_date": "Call this payer with the new numbers", "no_answer": "The payer has not answered the new claim"}

func titleOf(code string) string {
	if t := titles[code]; t != "" {
		return t
	}
	return plainWords(code)
}

var codeText = map[string]string{"A0425": "Miles with the patient on board", "A0426": "ALS, not an emergency", "A0427": "ALS, emergency", "A0428": "BLS, not an emergency", "A0429": "BLS, emergency", "A0433": "ALS 2", "A0434": "Specialty care"}

func deskItem(w Work) records.Item {
	it := records.Item{ItemID: itemID(w), Queue: queueOf[w.Code], Kind: w.Code, Title: titleOf(w.Code), Why: capital(w.Why), AmountCents: w.AmountCents, Since: w.Since, Rule: records.Rule{Text: "The program found no rule that settles this, so it asks.", Title: "How this program works"}, Proof: []records.Proof{{RecordID: "claim", Label: "The claim"}}, Answers: []records.Answer{}}
	if it.Queue == "" {
		it.Queue = "money"
	}
	if it.Why == "" {
		it.Why = it.Title + "."
	}
	for _, act := range w.Actions {
		if !openAnswer(w.Code, act) || len(it.Answers) == 8 {
			continue
		}
		x := records.Answer{AnswerID: act, Label: plainWords(act), Says: plainWords(act), Next: "The program carries it out in five minutes."}
		switch act {
		case "retry", "wait", "separate", "done", "accept", "try_again", "asked_the_payer", "asked_the_bank", "asked_the_crew", "told_the_payer":
		case "miles", "level", "authorization":
			x.Input = &records.Input{Label: map[string]string{"miles": "Miles with the patient on board", "level": "Code", "authorization": "Number"}[act], Type: "text", Hint: map[string]string{"miles": "9.4", "level": "A0429", "authorization": ""}[act]}
		default:
			x.Input = &records.Input{Label: "Say why. It goes in the record.", Type: "text"}
		}
		it.Answers = append(it.Answers, x)
	}
	if len(it.Answers) < len(w.Actions) || len(w.Actions) == 0 {
		it.Answers = append(it.Answers, records.Answer{AnswerID: "with_key", Label: "An approver answers this with a key", Says: "Left it for an approver", Next: "It comes back tomorrow unless it is settled.", WaitDays: 1})
	}
	return it
}

// deskSource reads trips for the screen straight from our tables.
type deskSource struct {
	a   *App
	ctx context.Context
}

func (s *deskSource) About() records.About {
	loc, err := time.LoadLocation(s.a.Setup.Agencies[0].Timezone)
	if err != nil {
		loc = time.UTC
	}
	out := records.About{AsOf: s.a.Clock.Now().In(loc).Format(time.DateOnly), MadeUp: true}
	for _, g := range s.a.Setup.Agencies {
		out.Agencies = append(out.Agencies, records.Agency{AgencyID: g.AgencyID, Name: g.Billing.Name})
		for _, p := range g.People {
			out.Users = append(out.Users, records.User{UserID: p.Email, Name: p.Name + ", " + g.AgencyID})
		}
	}
	return out
}

func (s *deskSource) Each(f func(records.Summary) error) error {
	for i := range s.a.Setup.Agencies {
		id := s.a.Setup.Agencies[i].AgencyID
		work, err := s.a.WorkList(s.ctx, id, 5000)
		if err != nil {
			return err
		}
		items := map[string][]records.Item{}
		for _, w := range work {
			if w.TripID != "" { // questions about a whole file or deposit have no trip, and stay in the work list
				items[w.TripID] = append(items[w.TripID], deskItem(w))
			}
		}
		if err := s.a.In(s.ctx, id, func(t *Tx) error {
			ids, err := rowsOf[string](t, "SELECT trip_id FROM trips WHERE agency_id=$1 AND (stage<>'closed' OR closed_at > $2) ORDER BY trip_id", id, t.Now.AddDate(0, 0, -deskDays))
			if err != nil {
				return err
			}
			for _, trip := range ids {
				p, err := t.page(trip, false)
				if err != nil {
					return err
				}
				p.Items = items[trip]
				if p.Items == nil {
					p.Items = []records.Item{}
				} else {
					p.Status, p.StatusText = "needs_person", p.Items[0].Title
				}
				if err := f(p.Summary); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *deskSource) Trip(agency, trip string) (out *records.Trip, err error) {
	if s.a.agency(agency) == nil {
		return nil, records.ErrNotFound
	}
	err = s.a.In(s.ctx, agency, func(t *Tx) error {
		out, err = t.page(trip, true)
		return err
	})
	return
}

// page writes one trip as the screen wants it. Without all it stops at what a list shows.
func (t *Tx) page(id string, all bool) (*records.Trip, error) {
	var stage, outcome, claim string
	var raw []byte
	ok, err := t.one("SELECT claim_id, stage, outcome, record FROM trips WHERE agency_id=$1 AND trip_id=$2", []any{t.Agency.AgencyID, id}, &claim, &stage, &outcome, &raw)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, records.ErrNotFound
	}
	tr := &Trip{t: t, ID: id, Claim: claim, Stage: stage, Outcome: outcome}
	if err := json.Unmarshal(raw, &tr.Rec); err != nil {
		return nil, err
	}
	p := &records.Trip{Summary: records.Summary{AgencyID: t.Agency.AgencyID, TripID: id, ClaimID: claim, Recent: []records.Did{}, Items: []records.Item{}}, Payments: []records.Payment{}, Papers: []records.Paper{}, History: []records.Event{}}
	p.Chart = records.Chart{Unit: "Crew", Crew: []string{}, Sections: []records.Section{}}
	p.Claim = records.Claim{RecordID: "claim", Diagnoses: []records.Code{}, Lines: []records.Line{}, Checks: []records.Check{}, Replies: []records.Reply{}}
	p.Status, p.StatusText = map[string]string{WaitingForChart: "with_agency", Preparing: "sending", InCore: "with_payer", Settling: "with_payer", Closed: "closed"}[stage], plainWords(stage)
	if stage == Closed {
		p.StatusText = plainWords(outcome)
	}
	if len(tr.Rec.Bill) > 0 && stage != Closed {
		p.Status, p.StatusText = "with_patient", "Billed to the patient"
	}
	now, err := tr.balances()
	if err != nil {
		return nil, err
	}
	p.ChargeCents, p.BalanceCents = tr.charged(), now["owed"]
	if len(tr.Rec.Order) > 0 {
		p.Payer = t.Agency.Payer(tr.Rec.Order[0]).Name
	}
	for _, c := range tr.Rec.covers() {
		if x := t.Agency.PayerByOA(c.OfficeAllyID); x != nil && x.Name == p.Payer {
			p.MemberID = c.MemberID
		}
	}
	for i, l := range tr.Rec.Lines {
		if l.Code != "A0425" {
			p.Service = l.Code
		}
		p.Claim.Lines = append(p.Claim.Lines, records.Line{RecordID: fmt.Sprintf("line-%d", i+1), HCPCS: l.Code, Text: codeText[l.Code], Modifiers: []string{}, Units: tenthsText(l.UnitsTenths), ChargeCents: l.ChargeCents})
	}
	if tr.Rec.Chart != nil {
		f, err := tr.facts()
		if err != nil {
			return nil, err
		}
		p.PatientName, p.BirthDate, p.DateOfService = f.Patient.LastName+", "+f.Patient.FirstName, string(f.Patient.BirthDate), string(f.DateOfService)
		p.Patient = records.Patient{Sex: f.Patient.Sex, Address: strings.Trim(f.Patient.Address.Street+", "+f.Patient.Address.City+", "+f.Patient.Address.State+" "+f.Patient.Address.Zip, ", "), Phone: f.Phone}
		p.Chart.From, p.Chart.To = f.Origin.Name, f.Destination.Name
		for _, c := range f.Crew {
			p.Chart.Crew = append(p.Chart.Crew, c.Name+", "+c.Level)
		}
		p.Chart.Sections = append(p.Chart.Sections, records.Section{RecordID: "chart-story", Title: "Story", Text: f.Words}, records.Section{RecordID: "chart-need", Title: "Why an ambulance", Text: f.Necessity.Reason})
		for _, d := range f.Diagnoses {
			p.Claim.Diagnoses = append(p.Claim.Diagnoses, records.Code{Code: d})
		}
	} else if b := tr.Rec.Booking; b != nil {
		p.DateOfService = b.ServiceDate
	}
	if !all {
		return p, nil
	}
	if err := t.QueryRow(t.ctx, "SELECT coalesce(min(sent_on)::text,'') FROM filings WHERE agency_id=$1 AND trip_id=$2", t.Agency.AgencyID, id).Scan(&p.Claim.SentOn); err != nil {
		return nil, err
	}
	if p.Claim.SentOn != "" {
		p.Claim.Checks = append(p.Claim.Checks, records.Check{RecordID: "check-gate", Name: "Compliance", Result: "pass", Text: "The compliance part passed the claim before it left. Its own log has the details."})
	}
	for _, x := range tr.Rec.Papers {
		p.Papers = append(p.Papers, records.Paper{RecordID: "paper-" + x.DocID, Kind: x.Kind, Title: plainWords(x.Kind), On: x.Date, State: "on_file", Text: "Read by the mailroom."})
	}
	posts, err := rowsOf[[]byte](t, "SELECT body FROM postings WHERE agency_id=$1 AND trip_id=$2 ORDER BY seq", t.Agency.AgencyID, id)
	if err != nil {
		return nil, err
	}
	for i, raw := range posts {
		var x payments.Posting
		if err := json.Unmarshal(raw, &x); err != nil {
			return nil, err
		}
		kind, from := "payment", t.Agency.Payer(x.PayerID).Name
		if x.PaidCents < 0 {
			kind = "takeback"
		} else if x.PaidCents == 0 {
			kind = "denial"
		}
		codes := []string{}
		for _, j := range x.Adjustments {
			codes = append(codes, fmt.Sprintf("%s-%s %s", j.Group, j.Reason, Dollars(j.AmountCents)))
		}
		p.Payments = append(p.Payments, records.Payment{RecordID: fmt.Sprintf("pay-%d", i+1), On: x.Date, Kind: kind, From: from, AmountCents: x.PaidCents, Code: strings.Join(codes, ", "), Text: from + " paid " + Dollars(x.PaidCents) + "."})
	}
	rows, err := t.Query(t.ctx, "SELECT seq, at, who, what, detail FROM steps WHERE agency_id=$1 AND trip_id=$2 ORDER BY seq", t.Agency.AgencyID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s Step
		if err := rows.Scan(&s.Seq, &s.At, &s.Who, &s.What, &s.Detail); err != nil {
			return nil, err
		}
		e := records.Event{RecordID: fmt.Sprintf("step-%d", s.Seq), At: s.At.Format(time.RFC3339), UserID: records.Autopilot, Kind: strings.SplitN(s.What, ".", 2)[0], Did: plainWords(s.What), Proof: []records.Proof{{RecordID: "claim", Label: "The claim"}}}
		if x := t.Agency.Person(s.Who); x != nil {
			e.UserID = x.Email
		}
		e.Reason = "Done by " + s.Who + ". " + stepWords(s.Detail)
		p.History = append(p.History, e)
	}
	return p, rows.Err()
}

// stepWords writes the detail of a step for a reader.
func stepWords(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	keys := []string{}
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := []string{}
	for _, k := range keys {
		switch v := m[k].(type) {
		case nil:
		case float64:
			if strings.HasSuffix(k, "cents") {
				out = append(out, plainWords(strings.TrimSuffix(k, "_cents"))+" "+Dollars(int64(v)))
			} else {
				out = append(out, plainWords(k)+" "+strconv.FormatFloat(v, 'f', -1, 64))
			}
		case string:
			if v != "" {
				out = append(out, plainWords(k)+" "+v)
			}
		default:
			b, _ := json.Marshal(v)
			out = append(out, plainWords(k)+" "+string(b))
		}
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "; ") + "."
}

func tenthsText(n int64) string {
	if n%10 == 0 {
		return strconv.FormatInt(n/10, 10)
	}
	return fmt.Sprintf("%d.%d", n/10, n%10)
}
