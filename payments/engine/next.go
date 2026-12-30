package engine

import (
	"fmt"
	"slices"
	"strings"

	"loadedmile/demo/payments/x12"
)

// Where a claim stands. Exactly one of these is true at a time.
const (
	StateNotSent    = "not_sent"
	StateWaiting    = "waiting_on_payer"
	StateMoneyHeld  = "money_held"
	StatePartial    = "answer_incomplete"
	StateTakeback   = "takeback_open"
	StateDenied     = "denial_open"
	StateShort      = "short_payment_open"
	StateNextPayer  = "bill_next_payer"
	StateSecondWait = "waiting_on_next_payer"
	StateBill       = "bill_patient"
	StateHold       = "patient_bill_held"
	StateNotPatient = "patient_does_not_owe"
	StateLeftover   = "balance_nobody_owes"
	StateRefundDue  = "refund_due"
	StateDone       = "done"
)

func (c *claim) state(s, why string) { c.status, c.why = s, why }

// PriorPayer is what an earlier payer decided, for the next payer to see.
type PriorPayer struct {
	PayerID      string      `json:"payer_id"`
	PayerClaimNo string      `json:"payer_claim_number,omitempty"`
	AnsweredOn   string      `json:"answered_on"`
	Paid         Cents       `json:"paid_cents"`
	PatientShare Cents       `json:"patient_share_cents"`
	Lines        []PriorLine `json:"lines"`
}

type PriorLine struct {
	LineID      string    `json:"line_id"`
	Paid        Cents     `json:"paid_cents"`
	Adjustments []x12.Adj `json:"adjustments"`
}

// priorPayers collects the standing answers of every payer ahead of a rank.
func (e *engine) priorPayers(c *claim, rank int) (out []PriorPayer) {
	for _, v := range c.Coverages {
		if v.Rank >= rank {
			break
		}
		p := PriorPayer{PayerID: v.PayerID}
		for _, l := range c.lines {
			a := l.from(v.PayerID)
			if a == nil {
				continue
			}
			p.AnsweredOn, p.PayerClaimNo = a.date, a.payerClaimNo
			p.Paid += a.paid
			p.PatientShare += a.patientPart()
			p.Lines = append(p.Lines, PriorLine{l.LineID, a.paid, append([]x12.Adj{}, a.adjs...)})
		}
		if len(p.Lines) > 0 {
			out = append(out, p)
		}
	}
	return out
}

// patientPart is everything the payer assigned to the patient, for any reason.
func (a *answer) patientPart() (n Cents) {
	for _, x := range a.adjs {
		if x.Group == "PR" {
			n += x.Amount
		}
	}
	return n
}

// advance finds the next step for one claim: wait, fix, bill the next payer, or
// put it to the patient gate.
func (e *engine) advance(c *claim) {
	if len(c.held) > 0 {
		c.state(StateMoneyHeld, "A payment for this claim is held: "+c.held[0].Why+".")
		return
	}
	if len(c.Coverages) == 0 {
		var owed []Owed
		for _, l := range c.lines {
			if l.owed > 0 {
				owed = append(owed, Owed{l.LineID, l.TripID, "self-pay", "No insurance", l.owed})
			}
		}
		e.billPatient(c, owed, nil, true)
		return
	}
	var owed []Owed
	var last *Payer
	for i, v := range c.Coverages {
		p := e.payer[v.PayerID]
		var quiet []*line
		for _, l := range c.lines {
			if l.from(p.PayerID) == nil {
				quiet = append(quiet, l)
			}
		}
		if len(quiet) == len(c.lines) {
			if i == 0 {
				e.firstPayerQuiet(c, v, p)
			} else {
				e.nextPayer(c, v, p, owed, last)
			}
			return
		}
		if len(quiet) > 0 {
			for _, l := range quiet {
				if slices.ContainsFunc(l.answers, func(a *answer) bool { return a.payer == p && a.reversed }) {
					c.state(StateTakeback, p.Name+" took money back and gave no new answer.")
					return
				}
			}
			var sum Cents
			for _, l := range quiet {
				sum += l.owed
			}
			e.missing(c, MissingLine, p.PayerID, answered(c, p), sum, fmt.Sprintf("%s answered part of the claim but left out %s.", p.Name, lineNames(quiet)))
			e.out.Missing[len(e.out.Missing)-1].LineID = quiet[0].LineID
			c.state(StatePartial, p.Name+" left out "+lineNames(quiet)+".")
			return
		}
		for _, t := range c.takebacks {
			if t.payer == p && t.How == "withheld" && t.Amount > t.Repaid && e.stillOpen(c, p) {
				c.state(StateTakeback, fmt.Sprintf("%s kept back %s for this claim.", p.Name, t.Amount-t.Repaid))
				return
			}
		}
		for _, d := range e.out.Denials {
			if d.c == c && d.payer == p && d.NextStep != StepPassOn && d.NextStep != StepClosed {
				c.state(StateDenied, d.CauseWords+". Next step: "+strings.ReplaceAll(d.NextStep, "_", " ")+".")
				return
			}
		}
		for _, u := range e.out.Underpayments {
			if u.ClaimID == c.ClaimID && u.PayerID == p.PayerID && u.open {
				c.state(StateShort, fmt.Sprintf("%s paid %s too little.", p.Name, u.Short))
				return
			}
		}
		last, owed = p, nil
		for _, l := range c.lines {
			a, room := l.from(p.PayerID), l.owed
			for _, x := range a.adjs {
				if n := min(x.Amount, room); x.Group == "PR" && n > 0 && sortOf(x) != adjSequester {
					words := shareWords[x.Reason]
					if words == "" {
						words = "Reason " + x.Reason
					}
					owed = append(owed, Owed{l.LineID, l.TripID, x.Tag(), words, n})
					room -= n
				}
			}
		}
		if len(owed) == 0 {
			break
		}
	}
	// Money may be left that no payer claimed and the patient was not given.
	var left Cents
	rest := map[string]Cents{}
	for _, l := range c.lines {
		n := l.owed
		for _, o := range owed {
			if o.LineID == l.LineID {
				n -= o.Amount
			}
		}
		if n > 0 {
			rest[l.LineID], left = n, left+n
		}
	}
	e.billPatient(c, owed, last, false)
	if left > 0 {
		why := fmt.Sprintf("Every payer has answered and %s is left that no one owes.", left)
		e.askWriteOff(c, c.lines, func(l *line) Cents { return rest[l.LineID] }, why, "")
		c.note("%s", why)
		if c.status == StateDone {
			c.state(StateLeftover, why)
		}
	}
}

// stillOpen is true while money taken back has left a hole on the claim beyond
// what the patient was assigned.
func (e *engine) stillOpen(c *claim, p *Payer) bool {
	for _, l := range c.lines {
		if a := l.from(p.PayerID); a != nil && l.owed > a.patientPart() {
			return true
		}
	}
	return false
}

func answered(c *claim, p *Payer) (d string) {
	for _, l := range c.lines {
		if a := l.from(p.PayerID); a != nil {
			d = max(d, a.date)
		}
	}
	return d
}

func lineNames(list []*line) string {
	var s []string
	for _, l := range list {
		s = append(s, l.Code+" on trip "+l.TripID)
	}
	return strings.Join(s, " and ")
}

func (e *engine) firstPayerQuiet(c *claim, v Coverage, p *Payer) {
	if slices.ContainsFunc(c.lines, func(l *line) bool { return len(l.answers) > 0 }) && slices.ContainsFunc(c.takebacks, func(t *Takeback) bool { return t.payer == p }) {
		c.state(StateTakeback, p.Name+" took its payment back and gave no new answer.")
		return
	}
	if v.SubmittedOn == "" {
		c.state(StateNotSent, "The claim has not been sent to "+p.Name+".")
		e.missing(c, MissingClaim, p.PayerID, c.serviceDate(), c.charge(), "The claim was never sent. No payment can come.")
		return
	}
	c.state(StateWaiting, "Sent to "+p.Name+" on "+v.SubmittedOn+".")
	if n := daysBetween(v.SubmittedOn, e.in.AsOf); n > p.AnswerDays {
		e.missing(c, MissingAnswer, p.PayerID, v.SubmittedOn, c.charge(), fmt.Sprintf("Sent %d days ago. %s usually answers within %d.", n, p.Name, p.AnswerDays))
	}
}

// nextPayer bills the payer after the one that just answered, once.
func (e *engine) nextPayer(c *claim, v Coverage, p *Payer, owed []Owed, prev *Payer) {
	var ask Cents
	for _, o := range owed {
		ask += o.Amount
	}
	since := answered(c, prev)
	if c.forwardedTo != "" || v.SubmittedOn != "" {
		if v.SubmittedOn != "" {
			since = v.SubmittedOn
		}
		c.state(StateSecondWait, p.Name+" has the claim. It is not billed twice.")
		if n := daysBetween(since, e.in.AsOf); n > p.AnswerDays {
			e.missing(c, MissingSecond, p.PayerID, since, ask, fmt.Sprintf("%s has had the claim for %d days without an answer.", p.Name, n))
		}
		return
	}
	s := &Submission{Kind: "next_payer", ClaimID: c.ClaimID, AgencyID: c.AgencyID, PayerID: p.PayerID, Status: "ready_to_send", Claim: c.copy(), PriorPayers: e.priorPayers(c, v.Rank), AskCents: ask}
	// The clock usually runs from the first payer's answer.
	s.SendBy = addDays(since, p.FilingDays)
	if s.SendBy < e.in.AsOf {
		s.Status = "deadline_passed_check_with_payer"
	}
	s.SubmissionID = e.hash("sb", c.ClaimID, p.PayerID, v.Rank)
	e.out.NextPayer = append(e.out.NextPayer, s)
	c.state(StateNextPayer, fmt.Sprintf("%s has answered. %s goes to %s next.", prev.Name, ask, p.Name))
}
