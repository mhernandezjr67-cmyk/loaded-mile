package engine

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Kinds of approval. Nothing in these three ever happens without a person.
const (
	ApproveAppeal   = "appeal"
	ApproveRefund   = "refund"
	ApproveWriteOff = "write_off"
)

// LineAmount is part of a request that belongs to one claim line.
type LineAmount struct {
	LineID string `json:"line_id"`
	Amount Cents  `json:"amount_cents"`
}

// Request is what a person is asked to approve. Its ID is made from its
// contents, so an approval covers exactly this action and this amount. If the
// facts change, the ID changes and a person is asked again.
type Request struct {
	ApprovalID string       `json:"approval_id"`
	Kind       string       `json:"kind"`
	ClaimID    string       `json:"claim_id"`
	AgencyID   string       `json:"agency_id"`
	PayTo      string       `json:"pay_to,omitempty"` // payer_id or "patient", for refunds
	Amount     Cents        `json:"amount_cents"`
	Lines      []LineAmount `json:"lines"`
	Why        string       `json:"why"`
	Basis      string       `json:"basis"` // what the request rests on, such as a letter's fingerprint
}

func (r Request) id() string {
	return "ap-" + digest(strings.Join([]string{r.Kind, r.ClaimID, r.AgencyID, r.PayTo, fmt.Sprint(int64(r.Amount)), fmt.Sprint(r.Lines), r.Why, r.Basis}, "\x00"))
}

// Approval is a request and what became of it.
type Approval struct {
	Request
	RefID     string `json:"ref_id,omitempty"` // appeal, denial or credit it belongs to
	Deadline  string `json:"deadline,omitempty"`
	Status    string `json:"status"` // waiting, approved, rejected
	DecidedBy string `json:"decided_by,omitempty"`
	DecidedOn string `json:"decided_on,omitempty"`
	Note      string `json:"note,omitempty"`
}

// verdict is a decision that passed every check.
type verdict struct {
	Decision
	name string
	used bool
}

// readDecisions keeps only decisions that a named person was allowed to make.
func (e *engine) readDecisions() {
	e.verdicts = map[string]*verdict{}
	staff := map[string]Person{}
	for _, p := range e.in.Staff {
		staff[p.PersonID] = p
	}
	clash := map[string]bool{}
	for _, d := range e.in.Decisions {
		bad := func(why string) {
			e.out.InputProblems = append(e.out.InputProblems, InputProblem{"decision on " + d.ApprovalID, why})
		}
		p, known := staff[d.By]
		switch {
		case !known || p.Name == "":
			bad(fmt.Sprintf("%q is not a person on the staff list, so nothing was done", d.By))
		case d.Decision != "approve" && d.Decision != "reject":
			bad("the decision must be approve or reject")
		case !validDate(d.On) || d.On > e.in.AsOf:
			bad("it needs a YYYY-MM-DD date that is not in the future")
		case d.Request.id() != d.ApprovalID:
			bad("it does not carry the exact request that was shown, so nothing was done")
		case !slices.Contains(p.CanApprove, d.Request.Kind):
			bad(fmt.Sprintf("%s may not decide on a %s", p.Name, strings.ReplaceAll(d.Request.Kind, "_", "-")))
		case e.verdicts[d.ApprovalID] != nil && e.verdicts[d.ApprovalID].Decision.Decision != d.Decision:
			clash[d.ApprovalID] = true
			bad("it was both approved and rejected; it stays open until one of them is removed")
		default:
			e.verdicts[d.ApprovalID] = &verdict{Decision: d, name: p.Name}
		}
	}
	for id := range clash {
		delete(e.verdicts, id)
	}
}

// applyDecisions books approved refunds and write-offs. They are facts from then
// on, even if the reason for them later changes.
func (e *engine) applyDecisions() {
	ids := make([]string, 0, len(e.verdicts))
	for id := range e.verdicts {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		v := e.verdicts[id]
		r := v.Request
		if r.Kind == ApproveAppeal {
			continue
		}
		c := e.byID[r.ClaimID]
		bad := func(why string) {
			e.out.InputProblems = append(e.out.InputProblems, InputProblem{"decision on " + id, why})
			delete(e.verdicts, id)
		}
		if c == nil {
			bad("its claim is not on file")
			continue
		}
		if v.Decision.Decision == "approve" {
			var why string
			if r.Kind == ApproveRefund {
				why = e.refund(c, r, v)
			} else {
				why = e.forgive(c, r, v)
			}
			if why != "" {
				bad(why)
				continue
			}
		}
		v.used = true
		e.out.Approvals = append(e.out.Approvals, &Approval{Request: r, Status: map[string]string{"approve": "approved", "reject": "rejected"}[v.Decision.Decision], DecidedBy: v.name, DecidedOn: v.On, Note: v.Note})
	}
}

func (e *engine) refund(c *claim, r Request, v *verdict) string {
	if r.Amount <= 0 {
		return "a refund must be above zero"
	}
	note := "approved by " + v.name
	if r.PayTo == "patient" {
		if r.Amount > c.patientPaid-c.patientBack {
			return "the refund is more than the patient has paid"
		}
		c.patientBack += r.Amount
		e.post(Entry{Date: v.On, Kind: KindRefund, AgencyID: c.AgencyID, ClaimID: c.ClaimID, Amount: r.Amount, Cash: -r.Amount, Note: "to the patient, " + note})
		return ""
	}
	var sum Cents
	for _, x := range r.Lines {
		sum += x.Amount
		l := c.line(x.LineID)
		if l == nil || x.Amount <= 0 {
			return "it names a line that is not on the claim"
		}
		if x.Amount > l.paidBy(r.PayTo)-l.refunded {
			return "the refund is more than this payer has paid"
		}
	}
	if sum != r.Amount {
		return "its lines do not add up to its total"
	}
	for _, x := range r.Lines {
		l := c.line(x.LineID)
		l.refunded += x.Amount
		l.owed += x.Amount
		e.post(Entry{Date: v.On, Kind: KindRefund, AgencyID: c.AgencyID, ClaimID: c.ClaimID, TripID: l.TripID, LineID: l.LineID, PayerID: r.PayTo, Amount: x.Amount, Cash: -x.Amount, Note: "to the payer, " + note})
	}
	return ""
}

// forgive books a write-off, but never more than is still open. If a payer pays
// later after all, the write-off shrinks by itself instead of making a credit.
func (e *engine) forgive(c *claim, r Request, v *verdict) string {
	for _, x := range r.Lines {
		l := c.line(x.LineID)
		if l == nil || x.Amount <= 0 {
			return "it names a line that is not on the claim"
		}
		if n := min(x.Amount, l.owed); n > 0 {
			l.forgiven += n
			e.postLine(l, KindWriteOff, -n, 0, v.On, nil, "approved by "+v.name)
		}
	}
	return ""
}

func (c *claim) line(id string) *line {
	for _, l := range c.lines {
		if l.LineID == id {
			return l
		}
	}
	return nil
}

func (l *line) paidBy(payerID string) (n Cents) {
	for _, a := range l.answers {
		if a.payer.PayerID == payerID && !a.reversed {
			n += a.paid
		}
	}
	return n
}

// ask puts a request in front of a person, or finds the answer already given.
func (e *engine) ask(r Request, ref, deadline string) *Approval {
	if r.Lines == nil {
		r.Lines = []LineAmount{}
	}
	r.ApprovalID = r.id()
	a := &Approval{Request: r, RefID: ref, Deadline: deadline, Status: "waiting"}
	for _, old := range e.out.Approvals {
		if old.ApprovalID == r.ApprovalID {
			old.RefID, old.Deadline = cmp.Or(old.RefID, ref), cmp.Or(old.Deadline, deadline)
			return old
		}
	}
	if v := e.verdicts[r.ApprovalID]; v != nil {
		v.used = true
		a.Status = map[string]string{"approve": "approved", "reject": "rejected"}[v.Decision.Decision]
		a.DecidedBy, a.DecidedOn, a.Note = v.name, v.On, v.Note
	}
	e.out.Approvals = append(e.out.Approvals, a)
	return a
}

// askWriteOff asks to give up on what is still open on some lines.
func (e *engine) askWriteOff(c *claim, lines []*line, amount func(*line) Cents, why, ref string) *Approval {
	r := Request{Kind: ApproveWriteOff, ClaimID: c.ClaimID, AgencyID: c.AgencyID, Why: why}
	var before Cents
	for _, l := range lines {
		before += l.forgiven
		if n := min(amount(l), l.owed); n > 0 {
			r.Lines = append(r.Lines, LineAmount{l.LineID, n})
			r.Amount += n
		}
	}
	if r.Amount == 0 {
		return nil
	}
	r.Basis = "written off before: " + before.String()
	return e.ask(r, ref, "")
}

func (e *engine) writeOff(d *Denial, why string) {
	d.NextStep, d.Why = StepWriteOff, why
	open := map[*line]Cents{}
	for i, l := range d.lines {
		open[l] = d.answers[i].sum(adjDenial)
	}
	if a := e.askWriteOff(d.c, d.lines, func(l *line) Cents { return open[l] }, why, d.DenialID); a != nil {
		d.ApprovalID = a.ApprovalID
		if a.Status == "rejected" {
			d.person("A write-off was refused by " + a.DecidedBy + ". A person has to choose another way.")
		}
	}
}

// staleDecisions reports answers to questions nobody is asking any more.
func (e *engine) staleDecisions() {
	for _, d := range e.in.Decisions {
		if v := e.verdicts[d.ApprovalID]; v != nil && !v.used {
			v.used = true
			e.out.Approvals = append(e.out.Approvals, &Approval{Request: d.Request, Status: "no_longer_needed", DecidedBy: v.name, DecidedOn: v.On, Note: v.Note})
		}
	}
}
