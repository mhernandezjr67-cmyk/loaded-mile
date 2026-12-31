// Package cases says where an audit stands: what is due and when, what is owed, what
// stops the money from being taken, and whether a demand's arithmetic holds. It keeps
// nothing and asks nobody; the same case on the same day always gives the same answer.
package cases

import (
	"fmt"
	"slices"
	"strings"

	"loadedmile/audits/rules"
)

// Case is one review: a letter asking for records and everything that follows from it.
type Case struct {
	AgencyID string  `json:"agency_id"`
	CaseID   string  `json:"case_id"`
	Name     string  `json:"name"`
	Kind     string  `json:"kind"`     // outside, or own for the agency's look at itself
	Reviewer string  `json:"reviewer"` // mac, smrc, rac, upic, cert, tx_oig_audit, tx_oig_review, plan; empty for own
	Payer    string  `json:"payer"`    // medicare, texas_medicaid or plan
	Ref      string  `json:"ref,omitempty"`
	Prepay   bool    `json:"prepay,omitempty"`  // looked at before anything was paid
	NoStop   bool    `json:"no_stop,omitempty"` // a demand that an appeal does not hold back, such as most of those about another insurer
	TPE      bool    `json:"tpe,omitempty"`     // Targeted Probe and Educate, which goes in rounds
	Claims   []Claim `json:"claims"`
	Events   []Event `json:"events"`
}

// Claim is one claim under review. What was found about it comes from the events.
type Claim struct {
	ClaimID     string `json:"claim_id"`
	TripID      string `json:"trip_id,omitempty"`
	ServiceDate string `json:"service_date,omitempty"`
	ReceivedOn  string `json:"received_on,omitempty"` // the day the money came
	PaidCents   int64  `json:"paid_cents"`
	Stratum     string `json:"stratum,omitempty"`
	Round       int    `json:"round,omitempty"`
}

// Finding is what a reviewer or a judge says about one claim.
type Finding struct {
	ClaimID   string `json:"claim_id"`
	Outcome   string `json:"outcome"`    // allowed, reduced, denied or no_records
	OverCents int64  `json:"over_cents"` // paid too much; below zero when too little
	Reason    string `json:"reason,omitempty"`
}

// Event is one thing that happened. Which fields count depends on the type.
type Event struct {
	Seq        int       `json:"seq"`
	Type       string    `json:"type"`
	On         string    `json:"on"`                    // the date on the letter, or the day it was done
	ReceivedOn string    `json:"received_on,omitempty"` // when a letter arrived
	DueOn      string    `json:"due_on,omitempty"`      // the day the letter itself gives
	Level      string    `json:"level,omitempty"`
	Outcome    string    `json:"outcome,omitempty"`
	Cents      int64     `json:"cents,omitempty"`
	RatePct    float64   `json:"rate_pct,omitempty"` // the interest the letter names
	How        string    `json:"how,omitempty"`
	RevisedOn  string    `json:"revised_on,omitempty"` // the letter with the new amount after a decision
	ClaimIDs   []string  `json:"claim_ids,omitempty"`  // empty means all of them
	Findings   []Finding `json:"findings,omitempty"`
	Sample     *Sample   `json:"sample,omitempty"`
	Round      int       `json:"round,omitempty"`
	Note       string    `json:"note,omitempty"`
	By         string    `json:"by,omitempty"`
	At         string    `json:"at,omitempty"`
}

// Sample is what a demand says about how it got from some claims to many.
type Sample struct {
	Unit        string    `json:"unit,omitempty"` // claim or claim_line
	Strata      []Stratum `json:"strata"`
	PointCents  int64     `json:"point_cents,omitempty"`
	LowerCents  int64     `json:"lower_cents,omitempty"`
	OverCents   int64     `json:"sample_over_cents,omitempty"` // the sum in the sample, as the reviewer has it
	Given       []string  `json:"given,omitempty"`             // the papers the reviewer gave: frame, random_numbers, method, worksheet, findings
	RandomSeed  string    `json:"random_seed,omitempty"`
	RandomOrder []Pick    `json:"random_order,omitempty"`
}

// Stratum is one part of the list a sample was drawn from.
type Stratum struct {
	Name      string `json:"name,omitempty"`
	Units     int    `json:"units"`
	PaidCents int64  `json:"paid_cents"`
}

// Pick says that a row of the ordered list was drawn.
type Pick struct {
	Row     int    `json:"row"`
	ClaimID string `json:"claim_id"`
}

// Papers are what a reviewer has to be able to give so that a sample can be repeated.
var Papers = map[string]string{
	"frame":          "the whole list the sample was drawn from, with its row numbers",
	"random_numbers": "the random numbers, and how they were used to pick the claims",
	"method":         "the written method: the period, what was left out, and how the claims were grouped",
	"worksheet":      "the worksheet that turns the sample into the estimate",
	"findings":       "the finding, the reason and the amount for each claim",
}

// Types are the events a case can have, in the words the screen uses.
var Types = map[string]string{
	"requested": "Records were asked for", "extended": "More time was given", "sent": "Records were sent", "results": "Findings came for the claims", "educated": "The education call was held",
	"demanded": "A demand came", "rebutted": "A rebuttal was sent", "appealed": "An appeal arrived there", "decided": "A decision came", "paid": "The agency paid", "recouped": "Money was taken out of payments",
	"given_back": "Money came back", "plan_asked": "A payment plan was asked for", "plan_approved": "The payment plan was approved", "plan_refused": "The payment plan was refused", "referred": "The case went to CMS",
	"found": "The agency found money it should not have", "look_started": "The look for more of the same began", "look_ended": "The look for more of the same ended", "disclosed": "The case was disclosed to the government", "disclosure_ended": "The disclosure ended",
	"returned": "The money was reported and returned", "note": "Note", "closed": "The case was closed",
}

var levels = []string{"redetermination", "reconsideration", "alj_hearing", "council", "court"}

var (
	kinds     = []string{"outside", "own"}
	payers    = []string{"medicare", "texas_medicaid", "plan"}
	outcomes  = []string{"allowed", "reduced", "denied", "no_records"}
	decisions = []string{"upheld", "partly", "reversed", "dismissed", "withdrawn", "remanded", "escalated"}
)

const most = 100_000_000_000 // one billion dollars; anything above is a slip

// Refused is something that can not be taken as it is, with a reason for a person.
type Refused string

func (r Refused) Error() string { return string(r) }

func refuse(f string, a ...any) error { return Refused(fmt.Sprintf(f, a...)) }

func okText(name, s string, limit int, must bool) error {
	switch {
	case must && strings.TrimSpace(s) == "":
		return refuse("%s is missing", name)
	case len(s) > limit:
		return refuse("%s is too long", name)
	case strings.ToValidUTF8(s, "") != s || strings.ContainsRune(s, 0):
		return refuse("%s holds letters that can not be read", name)
	}
	return nil
}

func okID(name, s string, must bool) error {
	if err := okText(name, s, 100, must); err != nil {
		return err
	}
	if s != strings.TrimSpace(s) || strings.ContainsAny(s, "\n\r\t/\\") {
		return refuse("%s can not have slashes, or spaces at its ends", name)
	}
	return nil
}

func okDay(name, s string, must bool) error {
	if s == "" && !must {
		return nil
	}
	if _, err := rules.Parse(s); err != nil {
		return refuse("%s: %v", name, err)
	}
	return nil
}

func first(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// Check holds a case's own fields to what the rest relies on.
func (c *Case) Check() error {
	err := first(okID("agency_id", c.AgencyID, true), okID("case_id", c.CaseID, true), okText("name", c.Name, 200, true), okText("ref", c.Ref, 200, false))
	switch {
	case err != nil:
		return err
	case !slices.Contains(kinds, c.Kind):
		return refuse("kind must be outside or own")
	case !slices.Contains(payers, c.Payer):
		return refuse("payer must be medicare, texas_medicaid or plan")
	case c.Kind == "own" && (c.Reviewer != "" || c.TPE || c.Prepay):
		return refuse("the agency's own look has no reviewer, no rounds, and is about money already paid")
	case c.Kind == "outside" && rules.Reviewer(c.Reviewer) == nil:
		return refuse("reviewer must be mac, smrc, rac, upic, cert, tx_oig_audit, tx_oig_review or plan")
	case strings.HasPrefix(c.Reviewer, "tx_") != (c.Payer == "texas_medicaid" && c.Kind == "outside"):
		return refuse("the Texas Inspector General looks at texas_medicaid claims, and the others do not")
	case (c.Reviewer == "plan") != (c.Payer == "plan" && c.Kind == "outside"):
		return refuse("a health plan's review goes with the payer plan")
	case c.TPE && c.Reviewer != "mac":
		return refuse("only the Medicare contractor runs Targeted Probe and Educate")
	case len(c.Claims) > 100_000:
		return refuse("a case can hold 100,000 claims")
	}
	seen := map[string]bool{}
	for i := range c.Claims {
		x := &c.Claims[i]
		if err := first(okID("claim_id", x.ClaimID, true), okID("trip_id", x.TripID, false), okDay("service_date", x.ServiceDate, false), okDay("received_on", x.ReceivedOn, false), okText("stratum", x.Stratum, 100, false)); err != nil {
			return err
		}
		if seen[x.ClaimID] {
			return refuse("claim %s is there twice", x.ClaimID)
		}
		seen[x.ClaimID] = true
		if x.PaidCents < 0 || x.PaidCents > most {
			return refuse("claim %s: paid_cents must be zero or more", x.ClaimID)
		}
		if x.Round < 0 || x.Round > 20 {
			return refuse("claim %s: that round can not be", x.ClaimID)
		}
	}
	return nil
}

func (c *Case) claim(id string) *Claim {
	for i := range c.Claims {
		if c.Claims[i].ClaimID == id {
			return &c.Claims[i]
		}
	}
	return nil
}

func (c *Case) last(types ...string) *Event {
	for i := len(c.Events) - 1; i >= 0; i-- {
		if slices.Contains(types, c.Events[i].Type) {
			return &c.Events[i]
		}
	}
	return nil
}

// Take checks an event against the case and what already happened, and adds it.
// Things are put in the order they happened, not the order they were typed in.
func (c *Case) Take(e Event, today string) error {
	if Types[e.Type] == "" {
		return refuse("there is no event %q", e.Type)
	}
	if err := first(okDay("on", e.On, true), okDay("received_on", e.ReceivedOn, false), okDay("due_on", e.DueOn, false), okDay("revised_on", e.RevisedOn, false), okText("note", e.Note, 4000, e.Type == "note"), okText("how", e.How, 200, false)); err != nil {
		return err
	}
	if e.On > rules.Add(today, 1) {
		return refuse("%s has not happened yet", e.On)
	}
	if e.ReceivedOn != "" && e.ReceivedOn < e.On {
		return refuse("a letter can not arrive before its own date")
	}
	if e.RevisedOn != "" && e.RevisedOn < e.On {
		return refuse("the letter with the new amount can not be older than the decision")
	}
	if e.Cents < 0 || e.Cents > most {
		return refuse("cents must be zero or more")
	}
	if e.RatePct < 0 || e.RatePct > 40 {
		return refuse("rate_pct must be the interest in percent a year")
	}
	if c.last("closed") != nil && e.Type != "note" {
		return refuse("the case is closed")
	}
	own := []string{"found", "look_started", "look_ended", "disclosed", "disclosure_ended", "returned"}
	both := []string{"note", "closed", "results", "sent"}
	if (c.Kind == "own") != slices.Contains(own, e.Type) && !slices.Contains(both, e.Type) {
		return refuse("that does not go with this kind of case")
	}
	for _, id := range e.ClaimIDs {
		if c.claim(id) == nil {
			return refuse("claim %s is not in this case", id)
		}
	}
	seen := map[string]bool{}
	for _, f := range e.Findings {
		k := c.claim(f.ClaimID)
		switch {
		case k == nil:
			return refuse("claim %s is not in this case", f.ClaimID)
		case seen[f.ClaimID]:
			return refuse("claim %s has two findings", f.ClaimID)
		case !slices.Contains(outcomes, f.Outcome):
			return refuse("claim %s: the outcome must be allowed, reduced, denied or no_records", f.ClaimID)
		case f.Outcome == "allowed" && f.OverCents > 0:
			return refuse("claim %s is allowed, so nothing was paid too much", f.ClaimID)
		case f.Outcome != "allowed" && f.OverCents < 0:
			return refuse("claim %s: only an allowed claim can have been paid too little", f.ClaimID)
		case !c.Prepay && f.OverCents > k.PaidCents:
			return refuse("claim %s was paid %s, so it can not be overpaid by %s", f.ClaimID, Dollars(k.PaidCents), Dollars(f.OverCents))
		case f.OverCents < -most:
			return refuse("claim %s: that amount can not be", f.ClaimID)
		}
		if err := okText("reason", f.Reason, 1000, false); err != nil {
			return err
		}
		seen[f.ClaimID] = true
	}
	need := func(t, why string) error {
		if c.last(t) == nil {
			return refuse("%s", why)
		}
		return nil
	}
	switch e.Type {
	case "requested":
		if e.DueOn != "" && e.DueOn < e.On {
			return refuse("the records can not be due before the letter was written")
		}
	case "extended":
		if err := first(okDay("due_on", e.DueOn, true), need("requested", "nothing was asked for yet")); err != nil {
			return err
		}
	case "sent":
		if err := okText("how", e.How, 200, true); err != nil {
			return refuse("say how it was sent, with the tracking number or the receipt")
		}
	case "results":
		if len(e.Findings) == 0 {
			return refuse("give the finding for each claim")
		}
	case "demanded":
		if c.last("demanded") != nil {
			return refuse("this case has a demand already. A new amount after a decision goes with the decision; another demand is another case")
		}
		if c.Prepay {
			return refuse("nothing was paid yet, so there is no money to ask back")
		}
		if e.Cents == 0 {
			return refuse("give the amount of the demand, without interest")
		}
		if err := c.checkSample(e.Sample); err != nil {
			return err
		}
	case "appealed", "decided":
		if err := c.checkAppeal(e); err != nil {
			return err
		}
	case "rebutted", "plan_asked":
		if e.Type == "rebutted" && c.Reviewer == "tx_oig_audit" && c.last("results") != nil {
			break // an answer to the draft report
		}
		if err := need("demanded", "no demand came yet"); err != nil {
			return err
		}
	case "plan_approved", "plan_refused":
		if err := need("plan_asked", "no payment plan was asked for"); err != nil {
			return err
		}
	case "paid", "recouped", "given_back":
		if e.Cents == 0 {
			return refuse("give the amount")
		}
		if err := need("demanded", "no demand came yet"); err != nil {
			return err
		}
	case "look_started", "disclosed", "returned":
		if err := need("found", "say first what was found, and when"); err != nil {
			return err
		}
		if e.Type == "returned" && e.Cents == 0 {
			return refuse("give the amount")
		}
	case "look_ended":
		if err := first(need("look_started", "the look has not begun"), c.checkSample(e.Sample)); err != nil {
			return err
		}
	case "disclosure_ended":
		if err := need("disclosed", "nothing was disclosed"); err != nil {
			return err
		}
		if !slices.Contains([]string{"settled", "withdrawn", "removed"}, e.Outcome) {
			return refuse("the disclosure ends settled, withdrawn or removed")
		}
	}
	for _, x := range c.Events {
		e.Seq = max(e.Seq, x.Seq)
	}
	e.Seq++
	c.Events = append(c.Events, e)
	slices.SortStableFunc(c.Events, func(a, b Event) int { return strings.Compare(a.On, b.On) })
	return nil
}

// checkAppeal keeps the levels in order: a decision answers an appeal, and the next
// appeal answers that decision.
func (c *Case) checkAppeal(e Event) error {
	own := levels
	if c.Payer != "medicare" {
		own = []string{"first", "second"}
	}
	at := slices.Index(own, e.Level)
	if at < 0 {
		return refuse("level must be one of: %s", strings.Join(own, ", "))
	}
	if c.last("results", "demanded") == nil {
		return refuse("there is nothing to appeal yet")
	}
	open := map[string]string{} // level to "asked" or how it was decided
	for _, x := range c.Events {
		switch x.Type {
		case "appealed":
			open[x.Level] = "asked"
		case "decided":
			open[x.Level] = x.Outcome
		}
	}
	if e.Type == "appealed" {
		if open[e.Level] == "asked" {
			return refuse("that appeal is already running")
		}
		if at > 0 && (open[own[at-1]] == "" || open[own[at-1]] == "asked") {
			return refuse("the appeal before this one has not been decided")
		}
		return nil
	}
	if open[e.Level] != "asked" {
		return refuse("no appeal at that level is running")
	}
	if !slices.Contains(decisions, e.Outcome) {
		return refuse("the outcome must be one of: %s", strings.Join(decisions, ", "))
	}
	if e.Outcome == "partly" && e.Cents == 0 && len(e.Findings) == 0 {
		return refuse("a decision that is partly for the agency needs the new amount, or the new finding for each claim it changed")
	}
	return nil
}

func (c *Case) checkSample(s *Sample) error {
	if s == nil {
		return nil
	}
	if len(s.Strata) == 0 || len(s.Strata) > 100 {
		return refuse("say how many claims the sample stands for, in 1 to 100 parts")
	}
	seen := map[string]bool{}
	for _, p := range s.Strata {
		if err := okText("the name of a part", p.Name, 100, false); err != nil {
			return err
		}
		if seen[p.Name] {
			return refuse("the part %q is there twice", p.Name)
		}
		seen[p.Name] = true
		if p.Units < 1 || p.Units > 100_000_000 || p.PaidCents < 0 || p.PaidCents > 100*most {
			return refuse("the part %q needs how many claims it has and what was paid for them", p.Name)
		}
	}
	for _, g := range s.Given {
		if Papers[g] == "" {
			return refuse("given can name frame, random_numbers, method, worksheet and findings")
		}
	}
	if s.PointCents < 0 || s.LowerCents < 0 || s.PointCents > 100*most || s.LowerCents > 100*most || len(s.RandomOrder) > 100_000 {
		return refuse("the sample's figures can not be right")
	}
	return first(okText("unit", s.Unit, 100, false), okText("random_seed", s.RandomSeed, 1000, false))
}

// Dollars writes cents for people.
func Dollars(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	s := fmt.Sprint(c / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, s, c%100)
}
