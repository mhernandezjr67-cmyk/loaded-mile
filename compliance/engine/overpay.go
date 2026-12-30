package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	looking  = "looking"  // there is reason to look, and nobody has decided yet
	owed     = "owed"     // a person decided it must go back: the clock runs
	notOwed  = "not_owed" // a person decided it was right to keep
	returned = "returned"
)

// Overpayment is money that may have to go back, from the first sign to the refund.
type Overpayment struct {
	OverpaymentID string         `json:"overpayment_id"`
	AgencyID      string         `json:"agency_id"`
	ClaimID       string         `json:"claim_id,omitempty"`
	TripID        string         `json:"trip_id,omitempty"`
	PayerKind     string         `json:"payer_kind"` // a payer kind, or patient
	PayerName     string         `json:"payer_name"`
	FoundBy       string         `json:"found_by"` // what turned it up, such as sample SM-1
	Cause         string         `json:"cause"`
	FoundOn       Date           `json:"found_on"`
	PaidOn        Date           `json:"paid_on,omitempty"`
	Status        string         `json:"status"`
	IdentifiedOn  Date           `json:"identified_on,omitempty"`
	AmountCents   *int64         `json:"amount_cents,omitempty"`
	Claims        []OwedClaim    `json:"claims,omitempty"`
	HowCounted    string         `json:"how_counted,omitempty"`
	Investigation *Investigation `json:"investigation,omitempty"`
	Pauses        []Pause        `json:"pauses,omitempty"`
	ApprovalID    string         `json:"approval_id,omitempty"`
	File          string         `json:"file,omitempty"` // the refund notice a person approves
	ReturnedOn    Date           `json:"returned_on,omitempty"`
	Method        string         `json:"method,omitempty"`
	Proof         string         `json:"proof,omitempty"`
	Reason        string         `json:"reason,omitempty"` // why a person decided it is not owed
}

type OwedClaim struct {
	ClaimID     string `json:"claim_id"`
	AmountCents int64  `json:"amount_cents"`
}

type Investigation struct {
	StartedOn Date   `json:"started_on"`
	EndedOn   Date   `json:"ended_on,omitempty"`
	Steps     []Step `json:"steps"`
}

type Step struct {
	On   Date   `json:"on"`
	What string `json:"what"`
	By   string `json:"by"`
}

type Pause struct {
	Kind  string `json:"kind"`
	From  Date   `json:"from"`
	To    Date   `json:"to,omitempty"`
	Proof string `json:"proof"`
}

var pauseKinds = []string{"oig_self_disclosure", "cms_self_referral_disclosure", "extended_repayment_request"}

func init() {
	readers["overpayment_saved"] = reads(func(b *Book, _ Entry, o *Overpayment) {
		if b.s.overpayments[o.OverpaymentID] == nil {
			b.s.count["OP"]++
		}
		b.s.overpayments[o.OverpaymentID] = o
	})
}

// Clock is the deadline to return an overpayment.
type Clock struct {
	DueDate     Date     `json:"due_date,omitempty"` // empty while nobody knows it yet
	DaysLeft    *int     `json:"days_left,omitempty"`
	Paused      bool     `json:"paused"`
	IfNoPause   Date     `json:"due_date_if_the_pause_does_not_hold,omitempty"`
	IfEndsToday Date     `json:"due_date_if_the_pause_ends_today,omitempty"`
	Words       string   `json:"words"`
	Sources     []string `json:"sources"`
	Unverified  []string `json:"unverified,omitempty"`
}

const returnDays = 60

// runOut counts 60 days from the day the overpayment was identified, skipping
// paused days. The day a pause starts still counts, as in CMS's own example.
// An empty answer means a pause with no end is still running.
func runOut(from Date, pauses []Pause) Date {
	left := returnDays
	for d := from.Add(1); ; d = d.Add(1) {
		skip := false
		for _, p := range pauses {
			if d > p.From && (p.To == "" || d <= p.To) {
				if p.To == "" {
					return ""
				}
				skip = true
			}
		}
		if !skip {
			if left--; left == 0 {
				return d
			}
		}
	}
}

func (o *Overpayment) clock(asOf Date, quiet int) Clock {
	c := Clock{Sources: []string{"return-60", "return-statute"}}
	switch {
	case o.Status == looking:
		c.Words = "Nobody has decided yet. The 60 days start the day someone knows it is an overpayment, or the day they chose not to look. Look now."
		if n := Days(o.FoundOn, asOf); n > quiet {
			c.Words = fmt.Sprintf("Nobody has decided in %d days. Not looking can start the 60 days by itself. Decide now.", n)
		}
		c.Sources = append(c.Sources, "keeping-it")
		return c
	case o.Status != owed:
		c.Words = "Settled: " + words(o.Status) + "."
		return c
	}
	c.Sources = append(c.Sources, "return-reason")
	c.IfNoPause = runOut(o.IdentifiedOn, nil)
	c.DueDate = c.IfNoPause
	switch o.PayerKind {
	case medicare:
		c.Sources = append(c.Sources, "return-how")
		pauses := slices.Clone(o.Pauses)
		limit := o.IdentifiedOn.Add(180)
		if v := o.Investigation; v != nil {
			end := limit
			if v.EndedOn != "" {
				end = min(v.EndedOn, limit)
			}
			pauses = append(pauses, Pause{From: v.StartedOn, To: end})
			c.Paused = asOf >= v.StartedOn && asOf <= end && v.StartedOn < c.IfNoPause && (v.EndedOn == "" || asOf < v.EndedOn)
			if c.Paused && v.EndedOn == "" {
				today := slices.Clone(o.Pauses)
				c.IfEndsToday = runOut(o.IdentifiedOn, append(today, Pause{From: v.StartedOn, To: asOf}))
			}
			c.Sources = append(c.Sources, "return-180", "return-remainder")
			c.Unverified = append(c.Unverified, "U-pause-count")
		}
		if len(o.Pauses) > 0 {
			c.Sources = append(c.Sources, "return-paused")
		}
		c.DueDate = runOut(o.IdentifiedOn, pauses)
		if c.DueDate == "" {
			c.Paused = true
			c.IfEndsToday = ""
			c.Words = "Paused with no end date yet. Record the day the pause ends."
			return c
		}
	case medAdvantage:
		c.Unverified = append(c.Unverified, "U-return-advantage")
	case texasMedicaid, otherMedicaid:
		c.Unverified = append(c.Unverified, "U-return-medicaid")
	default:
		c.Sources = []string{}
		c.Unverified = append(c.Unverified, "U-return-plans")
	}
	if c.DueDate == c.IfNoPause {
		c.IfNoPause = ""
	}
	if o.PaidOn != "" && o.IdentifiedOn.time().After(o.PaidOn.time().AddDate(6, 0, 0)) {
		c.Sources = append(c.Sources, "return-6-years")
		c.Words = "This was found more than 6 years after the money came in, so the 60-day rule may not reach it. Ask a lawyer before keeping it. "
	}
	n := Days(asOf, c.DueDate)
	c.DaysLeft = &n
	switch {
	case n < 0:
		c.Words += fmt.Sprintf("%s late. Money kept past the deadline can become a False Claims Act debt. Return it and call a lawyer.", count(-n, "day"))
		c.Sources = append(c.Sources, "keeping-it")
	case c.Paused:
		c.Words += "Paused while related claims are looked into. The date shown is the latest it could be."
		if v := o.Investigation; v != nil && len(v.Steps) > 0 && Days(v.Steps[len(v.Steps)-1].On, asOf) > quiet {
			c.Words += fmt.Sprintf(" But nothing has been recorded for %d days. The pause holds only for a timely, good-faith look.", Days(v.Steps[len(v.Steps)-1].On, asOf))
		}
	default:
		c.Words += count(n, "day") + " left."
	}
	return c
}

type OverpaymentView struct {
	Overpayment
	Clock Clock `json:"clock"`
}

func (b *Book) seeOverpayment(o *Overpayment, asOf Date) OverpaymentView {
	return OverpaymentView{*o, o.clock(asOf, b.s.settings.InvestigationDays)}
}

func (b *Book) saveOverpayment(who string, o Overpayment) *Overpayment {
	b.write(who, "overpayment_saved", ids{agency: o.AgencyID, trip: o.TripID, claim: o.ClaimID, ref: o.OverpaymentID}, o)
	return b.s.overpayments[o.OverpaymentID]
}

type OverpaymentOpenIn struct {
	AsOf        Date   `json:"as_of,omitempty"`
	AgencyID    string `json:"agency_id"`
	ClaimID     string `json:"claim_id,omitempty"`
	PayerKind   string `json:"payer_kind,omitempty"` // needed only when the claim is not on file
	PayerName   string `json:"payer_name,omitempty"`
	FoundBy     string `json:"found_by"`
	Cause       string `json:"cause"`
	PaidOn      Date   `json:"paid_on,omitempty"`
	AmountCents *int64 `json:"amount_cents,omitempty"`
}

// OverpaymentOpen records the first sign that money may have to go back.
func (b *Book) OverpaymentOpen(in OverpaymentOpenIn) (OverpaymentView, error) {
	return do(b, func() (OverpaymentView, error) {
		o, err := b.openOverpayment(in)
		if err != nil {
			return OverpaymentView{}, err
		}
		return b.seeOverpayment(b.saveOverpayment(software, o), b.day(in.AsOf)), nil
	})
}

func (b *Book) openOverpayment(in OverpaymentOpenIn) (Overpayment, error) {
	o := Overpayment{OverpaymentID: b.next("OP"), AgencyID: in.AgencyID, ClaimID: in.ClaimID, PayerKind: in.PayerKind, PayerName: in.PayerName, FoundBy: in.FoundBy, Cause: in.Cause, FoundOn: b.day(in.AsOf), PaidOn: in.PaidOn, AmountCents: in.AmountCents, Status: looking}
	if c := b.s.claims[claimKey{in.AgencyID, in.ClaimID}]; c != nil {
		o.TripID = c.TripID
		if o.PayerKind == "" {
			var k kept
			if err := b.fetch(c.billed(), &k); err != nil {
				return o, err
			}
			o.PayerKind, o.PayerName = k.Claim.Payer.Kind, k.Claim.Payer.Name
		}
		if o.PaidOn == "" && c.Finished != nil {
			o.PaidOn = c.Finished.On
		}
	}
	switch {
	case blank(o.AgencyID) || blank(o.Cause) || blank(o.FoundBy):
		return o, errors.New("give agency_id, found_by and cause")
	case o.PayerKind != "patient" && !has(payerKinds, o.PayerKind):
		return o, fmt.Errorf("payer_kind is %q. The claim is not on file, so say who paid: patient, %s", o.PayerKind, strings.Join(payerKinds, ", "))
	case o.AmountCents != nil && *o.AmountCents <= 0:
		return o, errors.New("amount_cents must be more than zero")
	}
	return o, nil
}

// PaymentsCredit is one line of "credits" from the payments engine.
type PaymentsCredit struct {
	AgencyID    string `json:"agency_id"`
	ClaimID     string `json:"claim_id"`
	Owner       string `json:"owner"`
	AmountCents int64  `json:"amount_cents"`
	Why         string `json:"why"`
	Status      string `json:"status"`
}

type OverpaymentImportIn struct {
	AsOf    Date              `json:"as_of,omitempty"`
	Credits []PaymentsCredit  `json:"credits"`
	Payers  map[string]string `json:"payer_kinds,omitempty"` // payer_id to payer kind, for claims not on file
}

type OverpaymentsOut struct {
	AsOf         Date              `json:"as_of"`
	Overpayments []OverpaymentView `json:"overpayments"`
}

// OverpaymentImport takes the credits the payments engine found. One already on
// file for the same claim and owner is not opened twice.
func (b *Book) OverpaymentImport(in OverpaymentImportIn) (OverpaymentsOut, error) {
	return do(b, func() (OverpaymentsOut, error) {
		out := OverpaymentsOut{b.day(in.AsOf), []OverpaymentView{}}
		for _, c := range in.Credits {
			from := "payments credit for " + c.Owner
			if slices.ContainsFunc(b.allOverpayments(), func(o *Overpayment) bool {
				return o.AgencyID == c.AgencyID && o.ClaimID == c.ClaimID && o.FoundBy == from
			}) {
				continue
			}
			kind := in.Payers[c.Owner]
			if c.Owner == "patient" {
				kind = "patient"
			}
			amount := c.AmountCents
			o, err := b.openOverpayment(OverpaymentOpenIn{AsOf: in.AsOf, AgencyID: c.AgencyID, ClaimID: c.ClaimID, PayerKind: kind, PayerName: c.Owner, FoundBy: from, Cause: c.Why, AmountCents: &amount})
			if err != nil {
				return OverpaymentsOut{}, fmt.Errorf("claim %s: %w", c.ClaimID, err)
			}
			out.Overpayments = append(out.Overpayments, b.seeOverpayment(b.saveOverpayment(software, o), out.AsOf))
		}
		return out, nil
	})
}

func (b *Book) allOverpayments() []*Overpayment {
	out := []*Overpayment{}
	for i := 1; i <= b.s.count["OP"]; i++ {
		out = append(out, b.s.overpayments[fmt.Sprintf("OP-%d", i)])
	}
	return out
}

type OverpaymentsIn struct {
	AsOf     Date   `json:"as_of,omitempty"`
	AgencyID string `json:"agency_id,omitempty"`
	All      bool   `json:"all,omitempty"` // include the settled ones
}

// Overpayments lists them with their deadlines, soonest first.
func (b *Book) Overpayments(in OverpaymentsIn) (OverpaymentsOut, error) {
	out := OverpaymentsOut{b.day(in.AsOf), []OverpaymentView{}}
	for _, o := range b.allOverpayments() {
		if (in.AgencyID == "" || in.AgencyID == o.AgencyID) && (in.All || o.Status == looking || o.Status == owed) {
			out.Overpayments = append(out.Overpayments, b.seeOverpayment(o, out.AsOf))
		}
	}
	slices.SortStableFunc(out.Overpayments, func(x, y OverpaymentView) int {
		return strings.Compare(string(x.Clock.DueDate)+"9", string(y.Clock.DueDate)+"9")
	})
	return out, nil
}

type OverpaymentStepIn struct {
	Signer
	AsOf          Date        `json:"as_of,omitempty"`
	OverpaymentID string      `json:"overpayment_id"`
	Step          string      `json:"step"`
	On            Date        `json:"on,omitempty"` // when it happened, if not today
	What          string      `json:"what"`
	AmountCents   *int64      `json:"amount_cents,omitempty"`
	Claims        []OwedClaim `json:"claims,omitempty"`
	HowCounted    string      `json:"how_counted,omitempty"`
	PauseKind     string      `json:"pause_kind,omitempty"`
	Method        string      `json:"method,omitempty"`
}

var overpaymentSteps = []string{"owed", "not_owed", "investigation_start", "investigation_step", "investigation_end", "pause_start", "pause_end", "draft_refund", "returned"}

// OverpaymentStep moves one overpayment along. A person signs every step.
func (b *Book) OverpaymentStep(in OverpaymentStepIn) (OverpaymentView, error) {
	return do(b, func() (OverpaymentView, error) {
		old := b.s.overpayments[in.OverpaymentID]
		if old == nil {
			return OverpaymentView{}, fmt.Errorf("there is no overpayment %q", in.OverpaymentID)
		}
		who, err := b.sign(in.Signer, mayRefunds)
		if err != nil {
			return OverpaymentView{}, err
		}
		o, asOf := *old, b.day(in.AsOf)
		if in.On == "" {
			in.On = asOf
		}
		if blank(in.What) || in.On > asOf || in.On < o.FoundOn && in.Step != "owed" {
			return OverpaymentView{}, errors.New("say what happened in \"what\", and give a date from the day it was found to today")
		}
		if err := b.stepOverpayment(&o, in); err != nil {
			return OverpaymentView{}, err
		}
		if in.Step == "draft_refund" {
			if err := b.draftRefund(&o, in, asOf); err != nil {
				return OverpaymentView{}, err
			}
		}
		return b.seeOverpayment(b.saveOverpayment(who, o), asOf), nil
	})
}

func (b *Book) stepOverpayment(o *Overpayment, in OverpaymentStepIn) error {
	if in.AmountCents != nil || len(in.Claims) > 0 {
		total := int64(0)
		for _, c := range in.Claims {
			if c.AmountCents <= 0 || blank(c.ClaimID) {
				return errors.New("each claim needs a claim_id and an amount_cents above zero")
			}
			total += c.AmountCents
		}
		if in.AmountCents == nil {
			in.AmountCents = &total
		}
		if *in.AmountCents <= 0 || len(in.Claims) > 0 && total != *in.AmountCents {
			return errors.New("amount_cents must be above zero and equal the claims added together")
		}
		if blank(in.HowCounted) {
			return errors.New("say in \"how_counted\" how the amount was worked out. A sample must be described")
		}
		o.AmountCents, o.Claims, o.HowCounted = in.AmountCents, in.Claims, in.HowCounted
	}
	wrong := func(why string) error { return fmt.Errorf("%s is %s: %s", o.OverpaymentID, words(o.Status), why) }
	v := o.Investigation
	if v != nil {
		steps := slices.Clone(v.Steps)
		v = &Investigation{v.StartedOn, v.EndedOn, steps}
	}
	switch in.Step {
	case "owed":
		if o.Status != looking {
			return wrong("only one still being looked at can be marked owed")
		}
		o.Status, o.IdentifiedOn = owed, in.On
	case "not_owed":
		if o.Status != looking {
			return wrong("only one still being looked at can be marked not owed")
		}
		o.Status, o.Reason = notOwed, in.What
	case "investigation_start":
		if o.Status != owed || v != nil {
			return wrong("start one investigation, after it is marked owed")
		}
		if in.On < o.IdentifiedOn {
			return errors.New("the investigation cannot start before the overpayment was identified")
		}
		v = &Investigation{StartedOn: in.On, Steps: []Step{{in.On, in.What, in.By}}}
	case "investigation_step", "investigation_end":
		if v == nil || v.EndedOn != "" || in.On < v.Steps[len(v.Steps)-1].On {
			return wrong("there is no open investigation with an earlier last step")
		}
		v.Steps = append(v.Steps, Step{in.On, in.What, in.By})
		if in.Step == "investigation_end" {
			if in.AmountCents == nil {
				return errors.New("the investigation ends when the whole amount is known. Give amount_cents and how_counted")
			}
			v.EndedOn = in.On
		}
	case "pause_start":
		if o.Status != owed || !has(pauseKinds, in.PauseKind) {
			return fmt.Errorf("give a pause_kind for an overpayment that is owed. Use one of: %s", strings.Join(pauseKinds, ", "))
		}
		o.Pauses = append(slices.Clone(o.Pauses), Pause{in.PauseKind, in.On, "", in.What})
	case "pause_end":
		o.Pauses = slices.Clone(o.Pauses)
		i := slices.IndexFunc(o.Pauses, func(p Pause) bool { return p.Kind == in.PauseKind && p.To == "" && p.From <= in.On })
		if i < 0 {
			return errors.New("no open pause of that kind started by then")
		}
		o.Pauses[i].To = in.On
	case "draft_refund":
		if o.Status != owed || o.AmountCents == nil {
			return wrong("a refund needs it to be marked owed, with an amount")
		}
	case "returned":
		switch {
		case o.Status != owed || !b.isApproved(o.ApprovalID, o.File):
			return errors.New("a person must approve the refund first")
		case blank(in.Method):
			return errors.New("say in \"method\" how it was returned, and put the proof in \"what\"")
		}
		o.Status, o.ReturnedOn, o.Method, o.Proof = returned, in.On, in.Method, in.What
	default:
		return fmt.Errorf("step %q is not known. Use one of: %s", in.Step, strings.Join(overpaymentSteps, ", "))
	}
	o.Investigation = v
	return nil
}

// RefundNotice is what a person approves and what goes with the money. The
// program never sends it.
type RefundNotice struct {
	AgencyID      string      `json:"agency_id"`
	OverpaymentID string      `json:"overpayment_id"`
	To            string      `json:"to"`
	AmountCents   int64       `json:"amount_cents"`
	Claims        []OwedClaim `json:"claims"`
	Reason        string      `json:"reason"`
	HowCounted    string      `json:"how_counted"`
	Method        string      `json:"method"`
	Identified    Date        `json:"identified_on"`
	Written       Date        `json:"written_on"`
	Text          string      `json:"text"`
}

func (b *Book) draftRefund(o *Overpayment, in OverpaymentStepIn, asOf Date) error {
	claims := o.Claims
	if len(claims) == 0 && o.ClaimID != "" {
		claims = []OwedClaim{{o.ClaimID, *o.AmountCents}}
	}
	n := RefundNotice{AgencyID: o.AgencyID, OverpaymentID: o.OverpaymentID, To: o.PayerName, AmountCents: *o.AmountCents, Claims: append([]OwedClaim{}, claims...), Reason: o.Cause, HowCounted: o.HowCounted, Method: in.Method, Identified: o.IdentifiedOn, Written: asOf}
	if blank(n.HowCounted) {
		n.HowCounted = "The amount paid on the claim above what was owed."
	}
	t := fmt.Sprintf("To: %s\n\nWe are returning %s that was paid to us in error.\n\nReason: %s\nHow the amount was worked out: %s\nIdentified on: %s\n", n.To, dollars(n.AmountCents), n.Reason, n.HowCounted, n.Identified)
	for _, c := range n.Claims {
		t += fmt.Sprintf("Claim %s: %s\n", c.ClaimID, dollars(c.AmountCents))
	}
	n.Text = t
	file, err := b.store(n)
	if err != nil {
		return err
	}
	ack := []string{}
	if o.PayerKind != medicare {
		ack = append(ack, "The rules for returning money to this payer were not confirmed.")
	}
	a := b.ask("refund", o.AgencyID, o.OverpaymentID, file, fmt.Sprintf("Return %s to %s for %s", dollars(n.AmountCents), n.To, o.Cause), ack, asOf)
	o.File, o.ApprovalID = file, a.ApprovalID
	return nil
}
