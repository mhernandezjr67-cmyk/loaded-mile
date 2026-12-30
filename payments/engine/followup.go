package engine

import (
	"cmp"
	"fmt"
	"slices"
)

// Underpayment is an answer that allowed less than the agreed rate.
type Underpayment struct {
	UnderpaymentID string      `json:"underpayment_id"`
	ClaimID        string      `json:"claim_id"`
	AgencyID       string      `json:"agency_id"`
	PayerID        string      `json:"payer_id"`
	Lines          []ShortLine `json:"lines"`
	Short          Cents       `json:"short_cents"`
	DisputeBy      string      `json:"dispute_by"`
	NextStep       string      `json:"next_step"`
	Why            string      `json:"why"`
	Needed         []string    `json:"records_needed"`
	ApprovalID     string      `json:"approval_id,omitempty"`
	open           bool
}

type ShortLine struct {
	LineID   string `json:"line_id"`
	TripID   string `json:"trip_id"`
	Code     string `json:"code"`
	PaidAs   string `json:"paid_as,omitempty"`
	Expected Cents  `json:"expected_allowed_cents"`
	Allowed  Cents  `json:"payer_allowed_cents"`
	Short    Cents  `json:"short_cents"`
	Why      string `json:"why"`
}

func (e *engine) findUnderpayments() {
	for _, c := range e.claims {
		for _, v := range c.Coverages {
			p := e.payer[v.PayerID]
			u := &Underpayment{ClaimID: c.ClaimID, AgencyID: c.AgencyID, PayerID: p.PayerID, Lines: []ShortLine{}, Needed: []string{}}
			var lines []*line
			var last *answer
			lower := false
			for _, l := range c.lines {
				a := l.from(p.PayerID)
				if a == nil || a.short <= 0 || l.owed-a.sum(adjCostShare) <= 0 {
					continue
				}
				s := ShortLine{LineID: l.LineID, TripID: l.TripID, Code: l.Code, PaidAs: a.code, Expected: a.expected, Allowed: a.expected - a.short, Short: a.short}
				switch seq := a.sum(adjSequester); {
				case a.code != "":
					s.Why, lower = fmt.Sprintf("The payer changed %s to %s.", l.Code, a.code), true
				case seq > a.seq:
					s.Why = fmt.Sprintf("The payer took %s for sequestration, and the rule allows %s.", seq, a.seq)
				default:
					s.Why = fmt.Sprintf("The rate on file allows %s. The payer allowed %s.", a.expected, s.Allowed)
				}
				u.Lines, u.Short, lines, last = append(u.Lines, s), u.Short+a.short, append(lines, l), a
			}
			if last == nil {
				continue
			}
			u.open = true
			u.DisputeBy = addDays(last.date, p.AppealDays)
			u.UnderpaymentID = e.hash("up", c.ClaimID, p.PayerID, last.rs.id)
			e.out.Underpayments = append(e.out.Underpayments, u)
			e.dispute(c, p, u, lines, last, lower)
		}
	}
}

func (e *engine) dispute(c *claim, p *Payer, u *Underpayment, lines []*line, last *answer, lower bool) {
	giveUp := func(why string) {
		u.NextStep, u.Why = StepWriteOff, why
		if a := e.askWriteOff(c, lines, func(l *line) Cents { return l.from(p.PayerID).short }, why, u.UnderpaymentID); a != nil {
			u.ApprovalID = a.ApprovalID
			if a.Status == "rejected" {
				u.NextStep, u.Why = StepPerson, "The write-off was refused by "+a.DecidedBy+". A person has to choose another way."
			}
		}
	}
	var list []Evidence
	if lower {
		for _, l := range lines {
			if isMileage(l.Code) || l.from(p.PayerID).code == "" {
				continue
			}
			ev, ok, bad := e.proof(l.TripID, DocRunReport, "level_supported")
			switch {
			case !ok:
				u.NextStep, u.Why = StepNeed, "The payer lowered the level of service. The records on file do not yet show the billed level."
				u.Needed = append(u.Needed, cmp.Or(bad, "a run report for trip "+l.TripID+" that shows the care given"))
				return
			case ev.Value != l.Code:
				giveUp(fmt.Sprintf("The run report supports %s, so the payer's lower level looks right.", ev.Value))
				return
			}
			list = append(list, ev)
		}
	}
	if u.DisputeBy < e.in.AsOf {
		giveUp("The payment was short, but the deadline to dispute it, " + u.DisputeBy + ", has passed.")
		return
	}
	argument := "Your payment is " + u.Short.String() + " below what is due."
	for _, s := range u.Lines {
		argument += fmt.Sprintf(" Line %s: %s", s.LineID, s.Why)
	}
	a := e.draft(c, p, "underpayment", last.payerClaimNo, u.Short, u.DisputeBy, lines, list, "We ask you to review your payment dated "+long(last.date)+".", argument,
		"Please process these lines again at the correct amount.", u.UnderpaymentID)
	u.NextStep, u.Why, u.ApprovalID = StepAppeal, argument, a.ApprovalID
	if a.Status == "rejected" {
		giveUp("A person decided not to dispute the short payment.")
	}
}

// Credit is money the agency holds that belongs to someone else.
type Credit struct {
	CreditID   string       `json:"credit_id"`
	ClaimID    string       `json:"claim_id"`
	AgencyID   string       `json:"agency_id"`
	OwedTo     string       `json:"owed_to"` // payer_id or "patient"
	Amount     Cents        `json:"amount_cents"`
	Lines      []LineAmount `json:"lines"`
	Kind       string       `json:"kind"` // paid_twice, paid_out_of_turn, patient_overpaid, patient_should_not_have_paid, paid_above_rate
	Why        string       `json:"why"`
	Since      string       `json:"since"`
	ReturnBy   string       `json:"return_by,omitempty"`
	ApprovalID string       `json:"approval_id,omitempty"`
	Status     string       `json:"status"` // waiting_for_approval, rejected, check_first
}

func (e *engine) credit(c *claim, to, kind, why, since string, amount Cents, lines []LineAmount) {
	k := &Credit{ClaimID: c.ClaimID, AgencyID: c.AgencyID, OwedTo: to, Kind: kind, Why: why, Since: since, Amount: amount, Lines: append([]LineAmount{}, lines...), Status: "waiting_for_approval"}
	k.CreditID = e.hash("cr", c.ClaimID, to, kind)
	if p := e.payer[to]; p != nil && (isMedicareKind(p.Kind) || p.Kind == Medicaid) {
		// Federal money must be reported and returned within 60 days of finding it
		// (42 U.S.C. 1320a-7k(d)). Counting from the day it arrived is the safe side.
		k.ReturnBy = addDays(since, 60)
	}
	before := c.patientBack
	for _, l := range c.lines {
		before += l.refunded
	}
	a := e.ask(Request{Kind: ApproveRefund, ClaimID: c.ClaimID, AgencyID: c.AgencyID, PayTo: to, Amount: amount, Lines: k.Lines, Why: why, Basis: "refunded before: " + before.String()}, k.CreditID, k.ReturnBy)
	k.ApprovalID = a.ApprovalID
	if a.Status == "rejected" {
		k.Status = "rejected"
	}
	e.out.Credits = append(e.out.Credits, k)
}

// findPayerCredits looks for lines that insurers have paid more than once.
func (e *engine) findPayerCredits() {
	for _, c := range e.claims {
		type owner struct{ id, kind string }
		var order []owner
		sums := map[owner][]LineAmount{}
		since := map[owner]string{}
		for _, l := range c.lines {
			over := -l.owed
			if over <= 0 {
				continue
			}
			paid := slices.DeleteFunc(slices.Clone(l.answers), func(a *answer) bool { return a.reversed || a.paid == 0 })
			// Second payments go back first, then whoever was last in line.
			slices.SortStableFunc(paid, func(a, b *answer) int {
				if a.extra != b.extra {
					if a.extra {
						return -1
					}
					return 1
				}
				return cmp.Compare(b.rank, a.rank)
			})
			for _, a := range paid {
				n := min(over, a.paid)
				if n <= 0 {
					break
				}
				over -= n
				k := owner{a.payer.PayerID, "paid_out_of_turn"}
				if a.extra {
					k.kind = "paid_twice"
				}
				if sums[k] == nil {
					order = append(order, k)
				}
				sums[k] = append(sums[k], LineAmount{l.LineID, n})
				since[k] = max(since[k], a.rs.postDate)
			}
		}
		for _, k := range order {
			var sum Cents
			for _, x := range sums[k] {
				sum += x.Amount
			}
			why := e.payer[k.id].Name + " paid the same lines twice."
			if k.kind == "paid_out_of_turn" {
				why = e.payer[k.id].Name + " and another payer together paid more than the trip allows. This one comes last in line, so the extra goes back to it."
			}
			e.credit(c, k.id, k.kind, why, since[k], sum, sums[k])
		}
		for _, l := range c.lines {
			for _, a := range l.answers {
				if a.standing() && a.above > 0 && a.rank == 1 {
					e.out.Credits = append(e.out.Credits, &Credit{CreditID: e.hash("cr", c.ClaimID, l.LineID, "above"), ClaimID: c.ClaimID, AgencyID: c.AgencyID, OwedTo: a.payer.PayerID, Kind: "paid_above_rate",
						Amount: a.above, Lines: []LineAmount{{l.LineID, a.above}}, Since: a.rs.postDate, Status: "check_first",
						Why: fmt.Sprintf("The payer allowed %s more than the rate on file for %s. Check the rate before sending anything back.", a.above, l.Code)})
				}
			}
		}
	}
}

// Kinds of missing money.
const (
	MissingRemit   = "bank_money_without_a_file"
	MissingDeposit = "file_without_bank_money"
	MissingAnswer  = "claim_without_an_answer"
	MissingLine    = "line_without_an_answer"
	MissingSecond  = "second_payer_without_an_answer"
	MissingClaim   = "claim_never_sent"
)

// Missing is money or an answer that should have come by now.
type Missing struct {
	Kind      string `json:"kind"`
	AgencyID  string `json:"agency_id,omitempty"`
	ClaimID   string `json:"claim_id,omitempty"`
	LineID    string `json:"line_id,omitempty"`
	PayerID   string `json:"payer_id,omitempty"`
	RemitID   string `json:"remit_id,omitempty"`
	DepositID string `json:"deposit_id,omitempty"`
	Amount    Cents  `json:"amount_cents"`
	Since     string `json:"since"`
	Days      int    `json:"days"`
	RefileBy  string `json:"refile_by,omitempty"`
	Why       string `json:"why"`
}

func (e *engine) findMissingDeposits() {
	for _, rs := range e.remits {
		if rs.status == StatusNoDeposit && rs.agency != nil {
			e.out.Missing = append(e.out.Missing, Missing{Kind: MissingDeposit, AgencyID: rs.agency.AgencyID, PayerID: idOr(rs.payer), RemitID: rs.id, Amount: rs.Amount, Since: rs.Date, Days: daysBetween(rs.Date, e.in.AsOf),
				Why: "The payer says it paid, but " + rs.why + "."})
		}
	}
}

func (e *engine) missing(c *claim, kind, payerID, since string, amount Cents, why string) {
	m := Missing{Kind: kind, AgencyID: c.AgencyID, ClaimID: c.ClaimID, PayerID: payerID, Amount: amount, Since: since, Days: daysBetween(since, e.in.AsOf), Why: why}
	if p := e.payer[payerID]; p != nil && p.FilingDays > 0 {
		m.RefileBy = addDays(c.serviceDate(), p.FilingDays)
	}
	e.out.Missing = append(e.out.Missing, m)
}
