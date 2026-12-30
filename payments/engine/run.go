// Package engine posts ambulance insurance payments and works out what happens
// next. It holds no state: run it again on the same records and it gives the
// same answer, so nothing can post twice.
package engine

import (
	"cmp"
	"fmt"
	"slices"
)

// Output is everything one run produces. Each list becomes one JSON file.
type Output struct {
	Summary       Summary
	Files         []FileResult
	Balances      []Balance
	Ledger        []Entry
	Held          []*Held
	Claims        []ClaimStatus
	Denials       []*Denial
	Corrected     []*Submission
	Appeals       []*Appeal
	Underpayments []*Underpayment
	Takebacks     []*Takeback
	ProviderLevel []ProviderLevel
	Credits       []*Credit
	Missing       []Missing
	NextPayer     []*Submission
	PatientBills  []*PatientBill
	PatientHolds  []*PatientHold
	Approvals     []*Approval
	InputProblems []InputProblem
}

// ClaimStatus is the money on one claim and who has it next.
type ClaimStatus struct {
	ClaimID     string      `json:"claim_id"`
	AgencyID    string      `json:"agency_id"`
	Status      string      `json:"status"`
	Why         string      `json:"why"`
	Charge      Cents       `json:"charge_cents"`
	Insurance   Cents       `json:"insurance_paid_cents"`
	Adjusted    Cents       `json:"adjusted_cents"`
	PatientPaid Cents       `json:"patient_paid_cents"`
	WrittenOff  Cents       `json:"written_off_cents"`
	Refunded    Cents       `json:"refunded_cents"`
	Balance     Cents       `json:"balance_cents"`
	HeldMoney   Cents       `json:"held_cents"`
	Trips       []TripMoney `json:"trips"`
	SplitHow    []string    `json:"how_payments_were_split"`
	Notes       []string    `json:"notes"`
}

// TripMoney is one trip's part of a claim. A round trip has two of these.
type TripMoney struct {
	TripID      string `json:"trip_id"`
	ServiceDate string `json:"service_date"`
	Charge      Cents  `json:"charge_cents"`
	Insurance   Cents  `json:"insurance_paid_cents"`
	Adjusted    Cents  `json:"adjusted_cents"`
	WrittenOff  Cents  `json:"written_off_cents"`
	Refunded    Cents  `json:"refunded_cents"`
	Balance     Cents  `json:"balance_cents"` // before patient payments
}

// Summary is the day at a glance, plus the proofs that the money ties.
type Summary struct {
	AsOf             string         `json:"as_of"`
	Files            int            `json:"files"`
	FilesUnreadable  int            `json:"files_unreadable"`
	Payments         int            `json:"payments"`
	PaymentsBalanced int            `json:"payments_balanced"`
	PaymentStatus    map[string]int `json:"payment_status"`
	BankMatched      Cents          `json:"bank_matched_cents"`
	Posted           Cents          `json:"posted_cents"`
	Held             Cents          `json:"held_cents"`
	ProviderLevel    Cents          `json:"provider_level_cents"`
	Unexplained      Cents          `json:"unexplained_cents"`
	CashTies         bool           `json:"cash_ties_to_bank"`
	ClaimStatus      map[string]int `json:"claim_status"`
	DenialCauses     map[string]int `json:"denial_causes"`
	Corrected        int            `json:"corrected_claims"`
	Appeals          int            `json:"appeals"`
	NextPayer        int            `json:"next_payer_claims"`
	NextPayerAsk     Cents          `json:"next_payer_cents"`
	PatientBills     int            `json:"patient_bills"`
	PatientBilled    Cents          `json:"patient_billed_cents"`
	PatientStopped   int            `json:"patient_bills_stopped"`
	Short            Cents          `json:"underpaid_cents"`
	TakenBack        Cents          `json:"taken_back_net_cents"`
	Credits          Cents          `json:"credits_cents"`
	WaitingApproval  map[string]int `json:"waiting_for_approval"`
}

// Run does all the work.
func Run(in Input) (*Output, error) {
	if !validDate(in.AsOf) {
		return nil, fmt.Errorf("the as-of date %q is not YYYY-MM-DD", in.AsOf)
	}
	problems := in.check()
	e := newEngine(in)
	e.out.InputProblems = problems

	e.readFiles()
	e.matchDeposits()
	e.postAll()
	e.settle()

	e.readDecisions()
	e.applyDecisions()

	e.findDenials()
	e.findUnderpayments()
	e.finishTakebacks()
	e.findPayerCredits()
	e.findMissingDeposits()
	for _, c := range e.claims {
		e.advance(c)
	}
	e.staleDecisions()
	e.finish()
	return e.out, nil
}

func (e *engine) finish() {
	o := e.out
	o.Held = e.held
	for _, c := range e.claims {
		o.Claims = append(o.Claims, e.report(c))
	}
	for _, h := range o.Held {
		slices.Sort(h.Candidates)
	}
	slices.SortStableFunc(e.ledger, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(a.Date, b.Date), cmp.Compare(a.ClaimID, b.ClaimID))
	})
	o.Ledger = e.ledger
	slices.SortStableFunc(o.Missing, func(a, b Missing) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(b.Amount, a.Amount), cmp.Compare(a.ClaimID, b.ClaimID))
	})
	slices.SortStableFunc(o.Approvals, func(a, b *Approval) int {
		rank := func(s string) int {
			return slices.Index([]string{"waiting", "approved", "rejected", "no_longer_needed"}, s)
		}
		// An open request with a deadline comes before one without.
		due := func(s string) string { return cmp.Or(s, "9999-12-31") }
		return cmp.Or(cmp.Compare(rank(a.Status), rank(b.Status)), cmp.Compare(due(a.Deadline), due(b.Deadline)), cmp.Compare(b.Amount, a.Amount), cmp.Compare(a.ApprovalID, b.ApprovalID))
	})
	slices.SortStableFunc(o.Denials, func(a, b *Denial) int {
		return cmp.Or(cmp.Compare(a.Cause, b.Cause), cmp.Compare(b.Charge, a.Charge), cmp.Compare(a.ClaimID, b.ClaimID))
	})
	e.summarize()
}

func (e *engine) report(c *claim) ClaimStatus {
	s := ClaimStatus{ClaimID: c.ClaimID, AgencyID: c.AgencyID, Status: c.status, Why: c.why, PatientPaid: c.patientPaid, Refunded: c.patientBack, Notes: append([]string{}, c.notes...), SplitHow: []string{}}
	at := map[string]int{}
	for _, t := range c.Trips {
		at[t.TripID] = len(s.Trips)
		s.Trips = append(s.Trips, TripMoney{TripID: t.TripID, ServiceDate: t.ServiceDate})
	}
	for _, l := range c.lines {
		t := &s.Trips[at[l.TripID]]
		t.Charge += l.Charge
		t.WrittenOff += l.forgiven
		t.Refunded += l.refunded
		t.Balance += l.owed
		for _, a := range l.answers {
			if a.split != "" && !slices.Contains(s.SplitHow, a.split) {
				s.SplitHow = append(s.SplitHow, a.split)
			}
			if !a.reversed {
				t.Insurance += a.paid
			}
			t.Adjusted += a.cut + a.seq
		}
	}
	for _, x := range e.byClaim[c.ClaimID] {
		if x.Kind == KindTakeback {
			s.Trips[at[x.TripID]].Insurance -= x.Amount
		}
	}
	for _, t := range s.Trips {
		s.Charge += t.Charge
		s.Insurance += t.Insurance
		s.Adjusted += t.Adjusted
		s.WrittenOff += t.WrittenOff
		s.Refunded += t.Refunded
		s.Balance += t.Balance
	}
	s.Balance += c.patientBack - c.patientPaid
	for _, h := range c.held {
		s.HeldMoney += h.Amount
	}
	if s.Status == StateDone && s.Balance < 0 {
		s.Status, s.Why = StateRefundDue, "The agency holds money that belongs to someone else."
	}
	return s
}

func (e *engine) summarize() {
	o := e.out
	s := &o.Summary
	*s = Summary{AsOf: e.in.AsOf, Files: len(o.Files), Payments: len(o.Balances), PaymentStatus: map[string]int{}, ClaimStatus: map[string]int{}, DenialCauses: map[string]int{}, WaitingApproval: map[string]int{}}
	for _, f := range o.Files {
		if f.Status == "unreadable" {
			s.FilesUnreadable++
		}
	}
	for _, b := range o.Balances {
		s.PaymentStatus[b.Status]++
		if b.Status == StatusBalanced || b.Status == StatusHeldLines || b.Status == StatusNoMoney {
			s.PaymentsBalanced++
		}
	}
	funded := map[string]bool{}
	for _, rs := range e.remits {
		if rs.funded && rs.copyOf == nil {
			s.BankMatched += rs.Amount
			funded[rs.id] = true
		}
	}
	var cash Cents
	for _, x := range o.Ledger {
		if !funded[x.RemitID] {
			continue
		}
		cash += x.Cash
		switch x.Kind {
		case KindPayment, KindReversal:
			s.Posted += x.Cash
		case KindHeld:
			s.Held += x.Cash
		case KindUnexplained:
			s.Unexplained += x.Cash
		default:
			s.ProviderLevel += x.Cash
		}
	}
	s.CashTies = cash == s.BankMatched
	for _, c := range o.Claims {
		s.ClaimStatus[c.Status]++
	}
	for _, d := range o.Denials {
		s.DenialCauses[d.Cause]++
	}
	s.Corrected, s.Appeals, s.NextPayer, s.PatientBills, s.PatientStopped = len(o.Corrected), len(o.Appeals), len(o.NextPayer), len(o.PatientBills), len(o.PatientHolds)
	for _, x := range o.NextPayer {
		s.NextPayerAsk += x.AskCents
	}
	for _, x := range o.PatientBills {
		s.PatientBilled += x.Amount
	}
	for _, x := range o.Underpayments {
		s.Short += x.Short
	}
	for _, x := range o.Takebacks {
		s.TakenBack += max(0, x.Net)
	}
	for _, x := range o.Credits {
		s.Credits += x.Amount
	}
	for _, x := range o.Approvals {
		if x.Status == "waiting" {
			s.WaitingApproval[x.Kind]++
		}
	}
}
