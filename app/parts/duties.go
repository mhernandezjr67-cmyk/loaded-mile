package parts

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	compliance "loadedmile/compliance/engine"
)

// This file is the part of compliance that is not about a claim on its way out:
// money that may have to go back, the monthly reading of finished claims, months
// that look unlike the ones before, and names on the exclusion list.

// Duty is one of these, waiting for a person.
type Duty struct {
	Kind    string // sample, pattern, refund, exclusion, excluded or screening
	Ref     string // names it in the answer
	ClaimID string // the number the payer saw
	TripID  string
	Why     string
	Due     string // the last day, when there is one
	Cents   int64
}

// DutyAnswer is what a person found.
type DutyAnswer struct {
	Today, AgencyID, Kind, Ref, Person, Action, Words string
	Fields                                            map[string]string
}

// Extra is money a payer seems to have paid too much. The books tell compliance
// when it is found and again when a person has decided.
type Extra struct {
	Today     string `json:"today"`
	AgencyID  string `json:"agency_id"`
	TripID    string `json:"trip_id"`
	ClaimID   string `json:"claim_id"` // a corrected claim may have a new number, so the trip and payer say which money it is
	Payer     string `json:"payer"`
	PayerKind string `json:"payer_kind"`
	Why       string `json:"why"`
	Cents     int64  `json:"cents"`
	Ref       string `json:"ref,omitempty"`      // compliance's own number, when it found the money itself
	Decision  string `json:"decision,omitempty"` // returned or kept; empty while nobody has decided
	ID        string `json:"id,omitempty"`       // of the decision, so telling it twice changes nothing
	Person    string `json:"person,omitempty"`
	Words     string `json:"words,omitempty"`
}

// NotConfirmed must be shown to whoever returns money to a payer other than
// Medicare. Compliance has them say they saw it.
const NotConfirmed = "The rules for returning money to this payer were not confirmed."

const (
	inOurBooks = "the books" // how an overpayment found by our own bookkeeping is marked
	inASample  = "sample "   // and how compliance marks one found by reading a sampled claim
	patternDay = 15          // of the month, when nearly all of last month's claims have gone out
)

// Duties brings compliance up to date and lists what now waits for a person: it
// searches the newest exclusion list, draws the samples that are due and
// measures last month.
func (c *Compliance) Duties(agency, today string) ([]Duty, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.screen(today); err != nil {
		return nil, err
	}
	day := compliance.Date(today)
	due, err := c.book.Today(compliance.TodayIn{AsOf: day, AgencyID: agency})
	if err != nil {
		return nil, fmt.Errorf("compliance: %w", err)
	}
	drew := false
	for _, d := range due.Due {
		if d.Kind == "sample" && compliance.Date(d.Ref+"-01").Valid() { // a month, not a sample already drawn
			if _, err := c.book.Sample(compliance.SampleIn{AsOf: day, AgencyID: agency, Month: d.Ref}); err != nil {
				return nil, fmt.Errorf("compliance: %w", err)
			}
			drew = true
		}
	}
	measured, err := c.measure(agency, today)
	if err != nil {
		return nil, err
	}
	if drew || measured {
		if due, err = c.book.Today(compliance.TodayIn{AsOf: day, AgencyID: agency}); err != nil {
			return nil, fmt.Errorf("compliance: %w", err)
		}
	}
	out := []Duty{}
	for _, d := range due.Due {
		switch {
		case d.Kind == "pattern", d.Kind == "screening":
			out = append(out, Duty{Kind: d.Kind, Ref: d.Ref, Why: d.What})
		case d.Kind == "exclusion" && d.Ref != agency: // possible matches are listed one by one below
			out = append(out, Duty{Kind: "excluded", Ref: d.Ref, Why: c.nameOf(agency, d.Ref) + ": " + d.What})
		}
	}
	screens, err := c.book.Screens(compliance.ScreensIn{AgencyID: agency})
	if err != nil {
		return nil, fmt.Errorf("compliance: %w", err)
	}
	for _, r := range screens.Results {
		for _, m := range r.Matches {
			if m.Answer == "" {
				out = append(out, Duty{Kind: "exclusion", Ref: r.StaffID + "|" + m.Row, Why: c.nameOf(agency, r.StaffID) + " may be on the exclusion list: " + m.Why + ". Look them up with OIG's online search, which is the only proof. Until then every claim they worked on stops."})
			}
		}
	}
	samples, err := c.book.Samples(compliance.SamplesIn{AsOf: day, AgencyID: agency})
	if err != nil {
		return nil, fmt.Errorf("compliance: %w", err)
	}
	for _, s := range samples.Samples {
		for _, id := range s.Left {
			x, err := c.book.ClaimShow(compliance.ClaimRef{AgencyID: agency, ClaimID: id})
			if err != nil {
				return nil, fmt.Errorf("compliance: %w", err)
			}
			d := Duty{Kind: "sample", Ref: s.SampleID + "|" + id, ClaimID: id, TripID: x.Trip.TripID,
				Why: fmt.Sprintf("Monthly check of claims finished in %s, sample %s. Read claim %s to %s beside its chart: level, miles, need, signature, certification.", s.Month, s.SampleID, id, x.Claim.Payer.Name)}
			if x.Finished != nil {
				d.Cents = x.Finished.PaidCents
			}
			out = append(out, d)
		}
	}
	money, err := c.book.Overpayments(compliance.OverpaymentsIn{AsOf: day, AgencyID: agency})
	if err != nil {
		return nil, fmt.Errorf("compliance: %w", err)
	}
	for _, o := range money.Overpayments {
		if o.Status != "owed" || !strings.HasPrefix(o.FoundBy, inASample) || o.AmountCents == nil {
			continue // our own books ask about the money they found
		}
		d := Duty{Kind: "refund", Ref: o.OverpaymentID, ClaimID: o.ClaimID, TripID: o.TripID, Cents: *o.AmountCents, Due: string(o.Clock.DueDate),
			Why: fmt.Sprintf("Found while reading a finished claim: %s. It must go back to %s by %s. %s", o.Cause, o.PayerName, o.Clock.DueDate, o.Clock.Words)}
		if o.PayerKind != "medicare" {
			d.Why += " " + NotConfirmed
		}
		out = append(out, d)
	}
	return out, nil
}

func (c *Compliance) nameOf(agency, staff string) string {
	for _, a := range c.set.Agencies {
		for _, p := range a.Crew {
			if a.AgencyID == agency && p.UserID == staff {
				return p.Name
			}
		}
	}
	return staff
}

// measure compares each finished month with the agency's own past, once.
func (c *Compliance) measure(agency, today string) (did bool, err error) {
	at, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return false, err
	}
	first := time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, -1, 0)
	if at.Day() < patternDay {
		last = first.AddDate(0, -2, 0)
	}
	path, done := filepath.Join(c.dir, "measured.json"), map[string]string{}
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err == nil {
		if err := json.Unmarshal(raw, &done); err != nil {
			return false, err
		}
	}
	m := last
	if was, err := time.Parse("2006-01", done[agency]); err == nil {
		m = was.AddDate(0, 1, 0) // months missed while the program was off come first
	}
	for ; !m.After(last); m = m.AddDate(0, 1, 0) {
		month := m.Format("2006-01")
		if _, err := c.book.Patterns(compliance.PatternsIn{Month: month, AgencyID: agency}); err != nil {
			return did, fmt.Errorf("compliance: %w", err)
		}
		done[agency], did = month, true
		if raw, err = json.Marshal(done); err != nil {
			return did, err
		}
		if err := errors.Join(os.WriteFile(path+".new", raw, 0o600), os.Rename(path+".new", path)); err != nil {
			return did, err
		}
	}
	return did, nil
}

// Settle writes a person's finding into compliance's log. A second telling after
// a crash changes nothing.
func (c *Compliance) Settle(a *DutyAnswer) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if a.Kind == "screening" || a.Kind == "excluded" {
		return nil // a reminder, with nothing to record
	}
	id, pass, err := c.signer(a.AgencyID, a.Person)
	if err != nil {
		return err
	}
	by, day := compliance.Signer{By: id, Passphrase: pass}, compliance.Date(a.Today)
	ref, rest, _ := strings.Cut(a.Ref, "|")
	switch a.Kind {
	case "sample":
		in := compliance.ReviewIn{Signer: by, AsOf: day, SampleID: ref, ClaimID: rest, Notes: a.Words}
		if a.Action == "claim_is_wrong" {
			in.Errors = []compliance.ReviewError{{Kind: a.Fields["error"], Note: a.Words}}
			for name, to := range map[string]*int64{"overpaid_cents": &in.OverpaidCents, "underpaid_cents": &in.UnderpaidCents} {
				if a.Fields[name] == "" {
					continue
				}
				if *to, err = strconv.ParseInt(a.Fields[name], 10, 64); err != nil {
					return &Refused{Status: 409, Code: "bad_number", Text: name + " must be whole cents."}
				}
			}
		}
		_, err = c.book.ReviewClaim(in)
		if err != nil && strings.HasSuffix(err.Error(), "was already reviewed by "+id) {
			return nil
		}
	case "pattern":
		did := a.Fields["done"]
		if did == "" {
			did = "none needed"
		}
		_, err = c.book.PatternAnswer(compliance.PatternAnswerIn{Signer: by, AsOf: day, FlagID: a.Ref, Explanation: a.Words, Action: did})
	case "exclusion":
		_, err = c.book.ScreenAnswer(compliance.ScreenAnswerIn{Signer: by, AsOf: day, AgencyID: a.AgencyID, StaffID: ref, Row: rest, Answer: a.Action, Proof: a.Words})
	default:
		return fmt.Errorf("compliance has no %q questions", a.Kind)
	}
	if err != nil {
		return &Refused{Status: 409, Code: "compliance", Text: err.Error()}
	}
	return nil
}

// Extra keeps compliance's list of overpayments, with its 60-day clock, in step
// with the books. The person who decided signs each step.
func (c *Compliance) Extra(x *Extra) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	day := compliance.Date(x.Today)
	list, err := c.book.Overpayments(compliance.OverpaymentsIn{AsOf: day, AgencyID: x.AgencyID, All: true})
	if err != nil {
		return fmt.Errorf("compliance: %w", err)
	}
	mark := " (" + x.Decision + ", decision " + x.ID + ")"
	var o *compliance.OverpaymentView
	for i := range list.Overpayments {
		v := &list.Overpayments[i]
		ours := v.FoundBy == inOurBooks && v.PayerName == x.Payer && (v.TripID == x.TripID || v.TripID == "" && v.ClaimID == x.ClaimID)
		if x.Ref != "" && v.OverpaymentID != x.Ref || x.Ref == "" && !ours {
			continue
		}
		switch {
		case v.Status == "looking" || v.Status == "owed":
			o = v
		case x.ID != "" && strings.HasSuffix(v.Proof+v.Reason, mark):
			return nil // written down before a crash
		}
	}
	if o == nil {
		if x.Ref != "" {
			return &Refused{Status: 409, Code: "compliance", Text: "Overpayment " + x.Ref + " is not open."}
		}
		v, err := c.book.OverpaymentOpen(compliance.OverpaymentOpenIn{AsOf: day, AgencyID: x.AgencyID, ClaimID: x.ClaimID, PayerKind: x.PayerKind, PayerName: x.Payer, FoundBy: inOurBooks, Cause: x.Why, AmountCents: &x.Cents})
		if err != nil {
			return &Refused{Status: 409, Code: "compliance", Text: err.Error()}
		}
		o = &v
	}
	if x.Decision == "" {
		return nil
	}
	id, pass, err := c.signer(x.AgencyID, x.Person)
	if err != nil {
		return err
	}
	by := compliance.Signer{By: id, Passphrase: pass}
	words := x.Words
	if strings.TrimSpace(words) == "" {
		words = "Decided in the billing program, no reason given"
	}
	step := func(name string, more func(*compliance.OverpaymentStepIn)) {
		if err != nil {
			return
		}
		in := compliance.OverpaymentStepIn{Signer: by, AsOf: day, OverpaymentID: o.OverpaymentID, Step: name, What: words + mark}
		if more != nil {
			more(&in)
		}
		var v compliance.OverpaymentView
		if v, err = c.book.OverpaymentStep(in); err == nil {
			o = &v
		}
	}
	if x.Decision == "kept" {
		step("not_owed", nil)
	} else {
		// Each step looks at where a crash may have left it.
		if o.Status == "looking" {
			step("owed", func(in *compliance.OverpaymentStepIn) {
				in.AmountCents, in.HowCounted = &x.Cents, "What the payers paid on this claim, less what they owed."
			})
		}
		how := func(in *compliance.OverpaymentStepIn) { in.Method = "refund letter, handed to the mail service" }
		if err == nil && o.ApprovalID == "" {
			step("draft_refund", how)
		}
		if err == nil {
			err = c.approve(by, day, o.ApprovalID, x.AgencyID)
		}
		step("returned", how)
	}
	if err != nil {
		return &Refused{Status: 409, Code: "compliance", Text: err.Error()}
	}
	return nil
}

// approve signs a refund notice for the person who approved the refund itself.
func (c *Compliance) approve(by compliance.Signer, day compliance.Date, id, agency string) error {
	list, err := c.book.Approvals(compliance.ApprovalsIn{AgencyID: agency})
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list.Approvals, func(a compliance.Approval) bool { return a.ApprovalID == id })
	if i < 0 {
		return nil // signed before a crash
	}
	a := list.Approvals[i]
	for _, s := range a.Acknowledge {
		if s != NotConfirmed { // the question never showed the person this
			return fmt.Errorf("a person must see this first: %q", s)
		}
	}
	_, err = c.book.Approve(compliance.ApproveIn{Signer: by, AsOf: day, ApprovalID: id, SHA256: a.SHA256, Acknowledge: a.Acknowledge})
	return err
}

// Report is what compliance has open at one agency, for a person to read.
func (c *Compliance) Report(agency, today string) (any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	day := compliance.Date(today)
	due, err1 := c.book.Today(compliance.TodayIn{AsOf: day, AgencyID: agency})
	money, err2 := c.book.Overpayments(compliance.OverpaymentsIn{AsOf: day, AgencyID: agency, All: true})
	samples, err3 := c.book.Samples(compliance.SamplesIn{AsOf: day, AgencyID: agency, All: true})
	return map[string]any{"as_of": today, "due": due.Due, "overpayments": money.Overpayments, "samples": samples.Samples}, errors.Join(err1, err2, err3)
}

func (BasicGuard) Duties(string, string) ([]Duty, error) { return nil, nil }
func (BasicGuard) Settle(*DutyAnswer) error              { return nil }
func (BasicGuard) Extra(*Extra) error                    { return nil }
func (BasicGuard) Report(string, string) (any, error)    { return map[string]any{}, nil }
