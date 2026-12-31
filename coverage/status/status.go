// Package status asks a payer what became of a claim (276/277), so that nobody
// has to phone about a silent one. It decides what the answer means and what to
// do next. It never sends a claim again: "not found" is a reason to look, since a
// second copy of a claim the payer does have is a duplicate.
package status

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"loadedmile/coverage/check"
	"loadedmile/coverage/x12"
)

type Question struct {
	AgencyID         string `json:"agency_id"`
	TripID           string `json:"trip_id"`
	ClaimID          string `json:"claim_id"` // exactly as it was sent, in CLM01
	PayerID          string `json:"payer_id"`
	PayerClaimNumber string `json:"payer_claim_number"` // when a reply gave one
	LastName         string `json:"last_name"`
	FirstName        string `json:"first_name"`
	BirthDate        string `json:"birth_date"`
	Sex              string `json:"sex"`
	MemberID         string `json:"member_id"`
	ServiceDate      string `json:"service_date"`
	ServiceEnd       string `json:"service_end"` // when a claim covers more than one day
	ChargeCents      int64  `json:"charge_cents"`
	SentOn           string `json:"sent_on"`
	AcceptedOn       string `json:"accepted_on"` // the day the payer's front door took it (277CA), if it did
	FileBy           string `json:"file_by"`     // the last day to file, if known
}

// Result is the payer's word and what follows from it.
type Result struct {
	AskedOn   string `json:"asked_on"`
	Status    string `json:"status"` // see the README
	Why       string `json:"why"`
	Next      string `json:"next"`          // wait, find_payment, get_remittance, or person
	LookAgain string `json:"look_again_on"` // empty when asking again will not help
	ActBy     string `json:"act_by,omitempty"`
	Slow      bool   `json:"slow"` // the payer has had it longer than it should need

	PayerClaimNumber string   `json:"payer_claim_number"`
	PaidCents        *int64   `json:"paid_cents"` // null when the payer did not say
	DecidedOn        string   `json:"decided_on"`
	PaidOn           string   `json:"paid_on"`
	CheckNumber      string   `json:"check_number"` // the trace to look for in the 835 and at the bank
	Codes            []string `json:"codes"`
	Copies           int      `json:"copies"` // how many claims of ours the payer showed
	Notes            []string `json:"notes"`
	Traces           []string `json:"traces"`
}

type Asker struct {
	Config  *check.Config
	Carrier check.StatusCarrier
	Now     func() time.Time
	Keep    func(trace string, question, answer []byte) error
	Trace   func() (string, int)
}

func (q *Question) check() error {
	for _, x := range [][2]string{{"agency_id", q.AgencyID}, {"claim_id", q.ClaimID}, {"payer_id", q.PayerID}, {"last_name", x12.Clean(q.LastName)}, {"member_id", q.MemberID}} {
		if x[1] == "" {
			return fmt.Errorf("%s is empty", x[0])
		}
	}
	for _, x := range []struct {
		name, v string
		need    bool
	}{{"birth_date", q.BirthDate, true}, {"service_date", q.ServiceDate, true}, {"service_end", q.ServiceEnd, false}, {"sent_on", q.SentOn, true}, {"accepted_on", q.AcceptedOn, false}, {"file_by", q.FileBy, false}} {
		if _, err := time.Parse(time.DateOnly, x.v); err != nil && (x.need || x.v != "") {
			return fmt.Errorf("%s must be written YYYY-MM-DD", x.name)
		}
	}
	if q.ChargeCents <= 0 {
		return errors.New("charge_cents must be more than zero")
	}
	return nil
}

func after(day string, n int) string {
	d, _ := time.Parse(time.DateOnly, day)
	return d.AddDate(0, 0, n).Format(time.DateOnly)
}

// Ask returns an error only for a bad question. Trouble on the way is a Result.
func (a *Asker) Ask(ctx context.Context, q Question) (*Result, error) {
	if err := q.check(); err != nil {
		return nil, err
	}
	var ag *check.Agency
	for i := range a.Config.Agencies {
		if a.Config.Agencies[i].AgencyID == q.AgencyID {
			ag = &a.Config.Agencies[i]
		}
	}
	var p *check.Payer
	for i := range a.Config.Payers {
		if a.Config.Payers[i].PayerID == q.PayerID {
			p = &a.Config.Payers[i]
		}
	}
	if ag == nil || p == nil {
		return nil, fmt.Errorf("agency_id %q or payer_id %q is not in the setup", q.AgencyID, q.PayerID)
	}
	today := a.Now().Format(time.DateOnly)
	if q.SentOn > today {
		return nil, errors.New("sent_on is in the future")
	}
	r := &Result{AskedOn: today, Codes: []string{}, Notes: []string{}, Traces: []string{}}
	person := func(status, why string) *Result {
		r.Status, r.Why, r.Next, r.LookAgain = status, why, "person", ""
		return r
	}
	if p.Status == nil {
		return person("cannot_ask", p.Name+" is not set up for claim status questions; call them"), nil
	}
	s := p.Status
	if again := after(q.SentOn, s.WaitDays); again > today {
		r.Status, r.Why, r.Next, r.LookAgain = "too_early", fmt.Sprintf("%s needs %d days before it can say", p.Name, s.WaitDays), "wait", again
		return r, nil
	}
	if q.ServiceDate < after(today, -s.PastDays) {
		return person("cannot_ask", fmt.Sprintf("%s answers only for trips of the last %d days; call them", p.Name, s.PastDays)), nil
	}
	got, err := a.send(ctx, q, ag, p, r)
	if err != nil {
		if errors.Is(err, check.ErrSetup) {
			return person("cannot_ask", err.Error()), nil
		}
		r.Status, r.Why, r.Next, r.LookAgain = "no_answer", err.Error(), "wait", after(today, 1)
		return r, nil
	}
	a.decide(&q, p, got, r, today)
	return r, nil
}

func (a *Asker) send(ctx context.Context, q Question, ag *check.Agency, p *check.Payer, r *Result) (*x12.StatusAnswer, error) {
	if q.ServiceEnd == "" {
		q.ServiceEnd = q.ServiceDate
	}
	var last error
	for range 2 {
		if ctx.Err() != nil {
			return nil, errors.New("the question was stopped before the payer answered")
		}
		next := a.Trace
		if next == nil {
			next = check.NewTrace
		}
		trace, control := next()
		sex := ""
		if q.Sex == "M" || q.Sex == "F" {
			sex = q.Sex
		}
		raw, err := x12.StatusQuestion{Envelope: x12.Envelope{Test: a.Config.Test, SenderID: a.Config.SenderID, ReceiverID: p.Status.ReceiverID, Control: control, Now: a.Now(), Separators: p.Separators},
			PayerName: p.Name, PayerNumber: p.Status.AskAs, SenderName: a.Config.SenderName, ProviderName: ag.Name, NPI: ag.NPI, Trace: trace, LastName: q.LastName, FirstName: q.FirstName, MemberID: q.MemberID,
			BirthDate: q.BirthDate, Sex: sex, ClaimID: q.ClaimID, PayerClaimNo: q.PayerClaimNumber, ServiceFrom: q.ServiceDate, ServiceTo: q.ServiceEnd, ChargeCents: q.ChargeCents}.Write()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", check.ErrSetup, err)
		}
		r.Traces = append(r.Traces, trace)
		got, err := a.Carrier.ExchangeStatus(ctx, p, raw)
		if a.Keep != nil {
			if e := a.Keep(trace, raw, got); e != nil {
				return nil, fmt.Errorf("the answer could not be saved: %v", e)
			}
		}
		if err != nil {
			if errors.Is(err, check.ErrSetup) {
				return nil, err
			}
			last = fmt.Errorf("no answer came (%v)", err)
			continue
		}
		ans, err := x12.ReadStatus(got)
		if err != nil {
			last = fmt.Errorf("the answer could not be read: %v", err)
			continue
		}
		if ans.Kind != "277" {
			return nil, fmt.Errorf("%w: the payer's system refused the question itself (%s)", check.ErrSetup, ans.Kind)
		}
		for _, c := range ans.Claims {
			if c.Trace != trace {
				ans = nil
				break
			}
		}
		if ans == nil {
			last = errors.New("the answer belongs to another question")
			continue
		}
		return ans, nil
	}
	return nil, last
}

// Groups of status categories, by what they mean for us.
var meaning = map[string]string{
	"A0": "forwarded", "A1": "received", "A2": "pending", "A3": "returned", "A4": "not_found", "A5": "pending", "A6": "returned", "A7": "returned", "A8": "returned",
	"P0": "pending", "P1": "pending", "P2": "pending", "P3": "needs_records", "P4": "needs_patient", "P5": "pending",
	"F0": "finished", "F1": "paid", "F2": "denied", "F3": "finished", "F3F": "finished", "F3N": "finished", "F4": "finished",
	"R0": "needs_records", "R1": "needs_records", "R3": "needs_records", "R4": "needs_records", "R5": "needs_records", "R6": "needs_records", "R7": "needs_records", "R8": "needs_records", "R9": "needs_records",
	"R10": "needs_records", "R11": "needs_records", "R12": "needs_records", "R13": "needs_records", "R14": "needs_records", "R15": "needs_records", "R16": "needs_records", "R17": "needs_records",
	"D0": "not_found", "E0": "refused", "E1": "later", "E2": "later", "E3": "refused", "E4": "refused",
}

func mean(s x12.State) string {
	m := meaning[s.Category]
	if m == "" {
		return "unclear"
	}
	if m == "finished" && s.PaidCents != nil && *s.PaidCents > 0 {
		return "paid"
	}
	if m == "paid" && s.PaidCents != nil && *s.PaidCents == 0 {
		return "finished" // decided, and nothing paid
	}
	return m
}

// one says what a single claim's statuses add up to. The order puts what needs
// an answer from us first, so a claim that is "in process" and "waiting for
// records" is waiting for records.
var weight = []string{"unclear", "refused", "later", "returned", "needs_records", "needs_patient", "paid", "denied", "finished", "forwarded", "pending", "received", "not_found"}

func one(states []x12.State) (string, x12.State) {
	best, at := len(weight), states[0]
	final, open := false, false
	for _, s := range states {
		m := mean(s)
		switch m {
		case "paid", "denied", "finished":
			final = true
		case "pending", "received", "needs_records", "needs_patient":
			open = true
		}
		for i, w := range weight {
			if w == m && i < best {
				best, at = i, s
			}
		}
	}
	if final && open {
		return "unclear", at
	}
	return weight[best], at
}

func same(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }

func (a *Asker) decide(q *Question, p *check.Payer, ans *x12.StatusAnswer, r *Result, today string) {
	set := func(status, why, next, again string) { r.Status, r.Why, r.Next, r.LookAgain = status, why, next, again }
	code := func(s x12.State) {
		c := s.Category + ":" + s.Code
		if s.Entity != "" {
			c += ":" + s.Entity
		}
		for _, x := range r.Codes {
			if x == c {
				return
			}
		}
		r.Codes = append(r.Codes, c)
	}
	if len(ans.Claims) == 0 {
		later := true
		for _, s := range ans.Stopped {
			code(s)
			later = later && mean(s) == "later"
		}
		if later {
			set("no_answer", p.Name+"'s system cannot answer right now", "wait", after(today, 1))
		} else {
			set("cannot_ask", p.Name+" refused the question about this agency or sender ("+strings.Join(r.Codes, ", ")+")", "person", "")
		}
		return
	}
	if pr := ans.Person; pr.LastName != "" && !same(x12.Clean(pr.LastName), x12.Clean(q.LastName)) && pr.BirthDate != "" && pr.BirthDate != q.BirthDate {
		set("unclear", "the answer is about another person", "person", "")
		return
	}
	// A payer may say "not found" first and then list the claim it found another way.
	type hit struct {
		c     *x12.Found
		m     string
		s     x12.State
		exact bool
	}
	var hits []hit
	missing, strangers := 0, 0
	for _, c := range ans.Claims {
		m, s := one(c.States)
		if m == "not_found" {
			missing++
			code(s)
			continue
		}
		if m == "later" || m == "refused" {
			hits = append(hits, hit{c, m, s, false})
			continue
		}
		exact := same(c.ClaimID, q.ClaimID) || q.PayerClaimNumber != "" && same(c.PayerClaimNo, q.PayerClaimNumber)
		if !exact {
			charge := s.ChargeCents != nil && *s.ChargeCents == q.ChargeCents
			day := c.From == q.ServiceDate
			if c.ClaimID != "" || !charge || !day { // it names another claim, or does not agree with ours
				strangers++
				continue
			}
		}
		hits = append(hits, hit{c, m, s, exact})
	}
	exact := false
	for _, h := range hits {
		exact = exact || h.exact
	}
	if exact {
		k := hits[:0]
		for _, h := range hits {
			if h.exact {
				k = append(k, h)
			} else {
				strangers++
			}
		}
		hits = k
	}
	if strangers > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("the payer also showed %d other claims for this patient", strangers))
	}
	if len(hits) == 0 {
		a.lost(q, p, r, today)
		return
	}
	pick := hits[0]
	for _, h := range hits[1:] {
		if pick.m != "paid" && (h.m == "paid" || rank(h.m) < rank(pick.m)) {
			pick = h
		}
	}
	r.Codes = r.Codes[:0]
	r.Copies = len(hits)
	paid := 0
	for _, h := range hits {
		for _, s := range h.c.States {
			code(s)
		}
		if h.m == "paid" {
			paid++
		}
	}
	if !pick.exact && pick.m != "later" && pick.m != "refused" {
		if len(hits) > 1 {
			set("unclear", fmt.Sprintf("%d claims fit the date and the amount, and none shows our number", len(hits)), "person", "")
			return
		}
		r.Notes = append(r.Notes, "matched by date and amount, because the answer does not show our claim number")
	}
	if len(hits) > 1 {
		r.Notes = append(r.Notes, fmt.Sprintf("the payer holds %d copies of this claim", len(hits)))
	}
	s := pick.s
	r.PayerClaimNumber, r.PaidCents, r.DecidedOn, r.PaidOn, r.CheckNumber = pick.c.PayerClaimNo, s.PaidCents, s.DecidedOn, s.PaidOn, s.Check
	if s.ChargeCents != nil && *s.ChargeCents != q.ChargeCents {
		r.Notes = append(r.Notes, "the payer shows another billed amount than we sent")
	}
	if n := p.Status.SlowDays; n > 0 && (pick.m == "pending" || pick.m == "received") {
		r.Slow = after(q.SentOn, n) < today
	}
	again := after(today, p.Status.AgainDays)
	switch pick.m {
	case "paid":
		if paid > 1 {
			set("paid", p.Name+" shows more than one payment for this claim", "person", "")
			return
		}
		why := p.Name + " says it paid"
		if s.PaidCents != nil {
			why += " " + money(*s.PaidCents)
		}
		if s.PaidOn != "" {
			why += " on " + s.PaidOn
		}
		if s.PaidOn > today || s.PaidOn == "" && s.Check == "" { // decided, and waiting for the payment run
			set("paid", why+"; the money is not out yet", "wait", again)
			return
		}
		set("paid", why, "find_payment", "")
	case "denied":
		set("denied", p.Name+" denied it. The remittance says why", "get_remittance", "")
	case "finished":
		why := " finished it and paid nothing. The remittance says why"
		if s.PaidCents == nil && s.Category != "F4" {
			why = " finished it and does not say what it paid. The remittance does"
		}
		set("finished", p.Name+why, "get_remittance", "")
	case "forwarded":
		set("forwarded", p.Name+" passed it on to another payer", "person", "")
	case "needs_records":
		set("needs_records", p.Name+" is waiting for papers from us", "person", "")
	case "needs_patient":
		set("needs_patient", p.Name+" is waiting for an answer from the patient", "person", "")
	case "returned":
		set("returned", p.Name+" sent it back without deciding it, so it does not count as filed", "person", "")
		r.ActBy = q.FileBy
	case "received":
		set("received", p.Name+" has it and has not started on it", "wait", again)
	case "pending":
		set("pending", p.Name+" is working on it", "wait", again)
	case "later":
		set("no_answer", p.Name+"'s system cannot answer right now", "wait", after(today, 1))
	case "refused":
		set("cannot_ask", p.Name+" could not use the question ("+strings.Join(r.Codes, ", ")+")", "person", "")
	default:
		set("unclear", p.Name+"'s answer does not settle it ("+strings.Join(r.Codes, ", ")+")", "person", "")
	}
	if r.Slow {
		r.Next = "person"
		r.Why += fmt.Sprintf(". It has had the claim since %s, longer than the %d days it should need", q.SentOn, p.Status.SlowDays)
	}
}

func rank(m string) int {
	for i, w := range weight {
		if w == m {
			return i
		}
	}
	return len(weight)
}

// lost handles "we do not have it". Whether to send the claim again is a
// person's decision, and what matters is the proof that it once got in.
func (a *Asker) lost(q *Question, p *check.Payer, r *Result, today string) {
	r.Status, r.Next, r.ActBy = "not_found", "person", q.FileBy
	if q.AcceptedOn != "" {
		r.Why = fmt.Sprintf("%s says it does not have the claim, but its front door took it on %s. Call them with that proof before sending anything again", p.Name, q.AcceptedOn)
		return
	}
	r.Why = p.Name + " does not have the claim, and nothing here shows that it ever arrived. Check the clearinghouse, then send it again"
	if q.FileBy != "" && q.FileBy < today {
		r.Why += ". The last day to file was " + q.FileBy
	}
}

func money(n int64) string { return fmt.Sprintf("$%d.%02d", n/100, n%100) }
