package payments

import (
	"fmt"
	"sort"
	"strings"
)

func (e *engine) flag(x Exception) { e.out.Exceptions = append(e.out.Exceptions, x) }

func (e *engine) action(subject, kind string) *Action {
	if l := e.acts[subject+"|"+kind]; len(l) > 0 {
		return l[0]
	}
	return nil
}

// lookups rebuilds what depends on held money and on decisions.
func (e *engine) lookups() {
	e.held, e.acts, e.actsOn = map[string]*heldSum{}, map[string][]*Action{}, map[string][]*Action{}
	for _, r := range e.st.Payments {
		for _, h := range r.Held {
			if h.ClaimID == "" || h.Code == "estimate_only" {
				continue
			}
			if e.held[h.ClaimID] == nil {
				e.held[h.ClaimID] = &heldSum{}
			}
			e.held[h.ClaimID].cents += h.AmountCents
			e.held[h.ClaimID].back = e.held[h.ClaimID].back || h.AmountCents < 0
		}
	}
	for i := range e.st.Actions {
		a := &e.st.Actions[i]
		e.acts[a.Subject+"|"+a.Type] = append(e.acts[a.Subject+"|"+a.Type], a)
		e.actsOn[a.ClaimID] = append(e.actsOn[a.ClaimID], a)
	}
}

// prepared gives a document its first-prepared date, which later runs keep.
func (e *engine) prepared(doc string) string {
	if e.st.Prepared[doc] == "" {
		e.st.Prepared[doc] = e.in.AsOf
	}
	return e.st.Prepared[doc]
}

func (e *engine) propose(p Proposal, content ...string) string {
	n := 0
	acts := e.acts[p.Subject+"|"+p.Type]
	for _, a := range acts {
		if a.Status == "approved" && p.Type == "refund" {
			n++ // a later refund on the same claim is a new decision
		}
	}
	parts := append([]string{p.Type, p.ClaimID, p.Party, p.Subject, fmt.Sprint(p.AmountCents), fmt.Sprint(n)}, content...)
	p.ApprovalID, p.Status = id("apr", parts...), "waiting"
	for _, a := range acts {
		if a.ApprovalID == p.ApprovalID {
			p.Status, p.Person, p.DecidedOn = a.Status, a.Person, a.DecidedOn
		}
	}
	e.out.Approvals = append(e.out.Approvals, p)
	return p.ApprovalID
}

func (e *engine) contract(p *Payer, agency, day string) *Contract {
	var any *Contract
	for i := range p.Contracts {
		c := &p.Contracts[i]
		if !within(day, c.From, c.To) {
			continue
		}
		if c.AgencyID == agency {
			return c
		}
		if c.AgencyID == "" && any == nil {
			any = c
		}
	}
	return any
}

// unsure says why the money behind an answer is not confirmed: out_of_balance,
// waiting_for_deposit, or nothing when it is.
func (e *engine) unsure(c *Claim, trace, payer string) (why string) {
	for _, i := range e.payments[payKey(c.AgencyID, payer, trace)] {
		switch s := e.st.Payments[i].Status; s {
		case "out_of_balance":
			return s
		case "waiting_for_deposit":
			why = s
		}
	}
	return
}

func (e *engine) trust(c *Claim, trace, payer string) bool { return e.unsure(c, trace, payer) == "" }

// cashConfirmed reports whether the bank confirms every payment on a claim. No
// refund is proposed for money that may never have arrived.
func (e *engine) cashConfirmed(s *claimState) bool {
	for _, l := range s.lines {
		for i, a := range l.active {
			if a != nil && !e.trust(s.c, a.trace, s.c.Coverages[i].PayerID) {
				return false
			}
		}
		for _, d := range l.dupTraces {
			if !e.trust(s.c, d[1], d[0]) {
				return false
			}
		}
	}
	return true
}

func (e *engine) heldOn(claim string) (n int64, any bool) {
	if h := e.held[claim]; h != nil {
		return h.cents, true
	}
	return 0, false
}

// withholds adds up what payers kept back from later payments and tied to a
// claim, by claim and payer. A claim they also reversed is left out: the reversal
// already lowered it, and the withholding only collects the cash.
func (e *engine) withholds() {
	e.undone, e.withheld = map[string]bool{}, map[string]int64{}
	for _, p := range e.st.Postings {
		if p.Reverses != "" {
			e.undone[p.ClaimID+"|"+p.PayerID] = true
		}
	}
	for _, r := range e.st.Payments {
		for i := range r.Provider {
			a := &r.Provider[i]
			if !recoups(a.Code) {
				continue
			}
			if e.claim[a.ClaimID] == nil { // the claim may have come after the payment, or have a new number
				if id := e.claimByReference(r.AgencyID, r.PayerID, a.Reference); id != "" {
					a.ClaimID = id
				}
			}
			if k := a.ClaimID + "|" + r.PayerID; a.ClaimID != "" && !e.undone[k] {
				e.withheld[k] += a.AmountCents
			}
		}
	}
}

// recoups says whether a provider adjustment takes money back.
func recoups(code string) bool { return code == "WO" || code == "72" || code == "B2" }

func (e *engine) work() {
	e.lookups()
	e.withholds()
	e.recovered = map[string]int64{}
	trips := map[string]*TripAccount{}
	for i := range e.in.Trips {
		t := &e.in.Trips[i]
		trips[t.TripID] = &TripAccount{TripID: t.TripID, AgencyID: t.AgencyID, RoundTripID: t.RoundTripID, ClaimIDs: []string{}}
	}
	for i := range e.in.Claims {
		s := e.state(&e.in.Claims[i])
		for _, l := range s.lines {
			t := trips[l.l.TripID]
			t.ClaimIDs = addOnce(t.ClaimIDs, s.c.ClaimID)
			t.ChargeCents += l.l.ChargeCents
			t.PayerPaidCents += l.paid
			t.ContractualCents += l.contractual
			t.PatientShareCents += total(l.share) + total(l.owed)
			t.DeniedCents += total(l.denied)
			t.NoAnswerCents += l.none
		}
		e.claimWork(s)
	}
	for i := range e.in.Trips {
		e.out.Trips = append(e.out.Trips, *trips[e.in.Trips[i].TripID])
	}
	e.takebacks()
}

func (e *engine) claimWork(s *claimState) {
	c := s.c
	acct := ClaimAccount{ClaimID: c.ClaimID, AgencyID: c.AgencyID, ChargeCents: c.charge()}
	var payerRefund, patientRefund int64
	patientPaid := e.paidIn[c.ClaimID]
	for _, a := range e.actsOn[c.ClaimID] {
		if a.Type == "refund" && a.Status == "approved" {
			if a.Party == "patient" {
				patientRefund += a.AmountCents
			} else {
				payerRefund += a.AmountCents
			}
		}
	}
	denials, denied := e.denials(s)
	tooMuchShare := e.underpaid(s)
	payersDone := e.nextPayer(s, denied > 0)
	e.missing(s)

	// The patient's side.
	var legal, blocked, waiting int64
	var lines []StatementLine
	rules := map[string]*NotBilled{}
	note := func(rule, why string, final bool, n int64) {
		k := fmt.Sprint(rule, final)
		if rules[k] == nil {
			rules[k] = &NotBilled{AgencyID: c.AgencyID, ClaimID: c.ClaimID, PatientID: c.PatientID, Rule: rule, Final: final, Why: why}
		}
		rules[k].AmountCents += n
	}
	for _, l := range s.lines {
		for _, p := range l.share {
			v, rule, why := e.patientRule(l, p.adj, true)
			if v == owes {
				legal += p.amount
				lines = append(lines, StatementLine{l.l.TripID, l.l.LineID, p.amount, map[string]string{"1": "deductible", "2": "coinsurance", "3": "copay", "66": "blood deductible"}[p.adj.Reason]})
			} else {
				blocked += p.amount
				note(rule, why, v == never, p.amount)
			}
		}
		for _, p := range l.owed {
			_, rule, why := e.patientRule(l, p.adj, false)
			legal += p.amount
			lines = append(lines, StatementLine{l.l.TripID, l.l.LineID, p.amount, why})
			_ = rule
		}
		for _, p := range l.denied {
			if p.adj.Group == "PR" {
				v, rule, why := e.patientRule(l, p.adj, false)
				note(rule, why, v == never, p.amount)
			}
		}
		if len(c.Coverages) == 0 {
			day, found, none := e.trip[l.l.TripID].ServiceDate, false, false
			for _, d := range e.trip[l.l.TripID].Documents {
				if d.Kind == "eligibility" && d.Date >= day {
					none = none || d.NoCoverageFound
					found = found || d.PayerID != "" && within(day, d.From, d.To) && !d.NoCoverageFound
				}
			}
			p := e.patient[c.PatientID]
			switch {
			case e.protected(p, "medicaid", day), e.protected(p, "workers_comp", day):
				note("other_coverage", "the patient has coverage that must be billed instead", true, l.none)
				waiting += l.none
			case e.billedLate(c) != "":
				note("billed_too_late", lateWhy(e.billedLate(c)), true, l.none)
				blocked += l.none
				l.none = 0
			case found || !none:
				note("coverage_not_checked", "a self-pay bill needs a coverage search that found nothing", false, l.none)
				waiting += l.none
			default:
				legal += l.none
				lines = append(lines, StatementLine{l.l.TripID, l.l.LineID, l.none, "no coverage was active on the trip date"})
				l.none = 0
			}
		}
	}
	netPaid := patientPaid - patientRefund
	due := max(0, legal-netPaid)

	var waits [][2]string
	wait := func(rule, why string) { waits = append(waits, [2]string{rule, why}) }
	var none int64
	for _, l := range s.lines {
		none += l.none
	}
	if none > 0 && len(c.Coverages) > 0 {
		wait("payer_not_finished", "a payer has not answered every line")
	}
	if !payersDone {
		wait("next_payer_first", "another payer comes before the patient")
	}
	if denied > 0 {
		wait("denial_open", "part of the claim is denied and still being worked")
	}
	if n, any := e.heldOn(c.ClaimID); any {
		wait("money_held", fmt.Sprintf("%s from a payer is held on this claim", dollars(n)))
	}
	if tooMuchShare {
		wait("share_too_high", "the payer put more on the patient than the plan allows")
	}
	onItsWay := false // the payer says it paid, and the bank has not seen the money yet
	for _, l := range s.lines {
		for i, a := range l.active {
			if a == nil {
				continue
			}
			if why := e.unsure(c, a.trace, c.Coverages[i].PayerID); why != "" {
				wait("payment_not_confirmed", "the payment behind this answer does not match the bank yet")
				onItsWay = onItsWay || why == "waiting_for_deposit"
			}
		}
	}
	waits = append(waits, e.patientHolds(c)...)

	settled := none == 0 && payersDone && denied == 0 && e.cashConfirmed(s)
	patientCredit := max(0, netPaid-legal)
	if patientCredit > 0 {
		cr := Credit{AgencyID: c.AgencyID, ClaimID: c.ClaimID, Owner: "patient", AmountCents: patientCredit, Status: "waiting_on_payer", Why: fmt.Sprintf("the patient paid %s and owes %s", dollars(netPaid), dollars(legal))}
		if settled {
			cr.Status = "refund_proposed"
			e.propose(Proposal{Type: "refund", AgencyID: c.AgencyID, ClaimID: c.ClaimID, AmountCents: patientCredit, Party: "patient", Subject: "patient_credit:" + c.ClaimID, Why: cr.Why})
		}
		e.out.Credits = append(e.out.Credits, cr)
	}
	payerCredit, keptBack := e.payerCredits(s)

	// Amounts nobody can be billed for, once every payer is done.
	var off int64
	if blocked > 0 && payersDone && none == 0 && denied == 0 {
		subject := "patient_share:" + c.ClaimID
		if a := e.action(subject, "write_off"); a != nil && a.Status == "approved" {
			off += min(blocked, a.AmountCents)
		}
		if rest := blocked - off; rest > 0 {
			e.propose(Proposal{Type: "write_off", AgencyID: c.AgencyID, ClaimID: c.ClaimID, AmountCents: rest, Subject: subject, Why: "every payer has answered and the patient cannot be billed for this share"})
		}
	}
	for _, d := range denials {
		off += d.off
	}
	for _, k := range sortedKeys(rules) {
		n := *rules[k]
		e.out.NotBilled = append(e.out.NotBilled, n)
	}
	if due > 0 {
		if len(waits) == 0 {
			p := e.patient[c.PatientID]
			to := p.GuarantorName
			if to == "" {
				to = p.FirstName + " " + p.LastName
			}
			if len(c.Coverages) == 0 {
				e.prepared("first_bill:" + c.ClaimID)
			}
			sid := id("stm", c.ClaimID, fmt.Sprint(due))
			e.out.Statements = append(e.out.Statements, Statement{StatementID: sid, AgencyID: c.AgencyID, ClaimID: c.ClaimID, PatientID: c.PatientID, BillTo: to, AmountCents: due, Lines: lines, PatientPaidCents: netPaid, PreparedOn: e.prepared(sid), Status: "prepared"})
		} else {
			seen := map[string]bool{}
			for _, w := range waits {
				if !seen[w[0]] {
					seen[w[0]] = true
					e.out.NotBilled = append(e.out.NotBilled, NotBilled{AgencyID: c.AgencyID, ClaimID: c.ClaimID, PatientID: c.PatientID, AmountCents: due, Rule: w[0], Why: w[1]})
				}
			}
		}
	}

	for _, l := range s.lines {
		acct.ContractualCents += l.contractual
	}
	acct.PayerPaidCents = s.pays - payerRefund - keptBack
	acct.PayerCreditCents = payerCredit
	for _, v := range c.Coverages {
		acct.WithheldCents += e.withheld[c.ClaimID+"|"+v.PayerID]
	}
	acct.PatientPaidCents = netPaid
	acct.PatientCreditCents = patientCredit
	acct.OpenPayerCents = none
	if len(c.Coverages) == 0 {
		acct.OpenPayerCents = 0
	}
	acct.WrittenOffCents = off
	var deniedOff int64
	for _, d := range denials {
		deniedOff += d.off
	}
	acct.OpenDeniedCents = denied
	acct.OpenPatientCents = due + blocked - (off - deniedOff) + waiting
	switch {
	case payerCredit > 0 || patientCredit > 0:
		acct.Next = "refund_review"
	case acct.OpenDeniedCents > 0:
		acct.Next = "work_denial"
	case acct.OpenPayerCents > 0:
		acct.Next = "wait_for_payer"
	case !payersDone:
		acct.Next = s.next
	case due > 0 && len(waits) == 0:
		acct.Next = "bill_patient"
	case onItsWay && acct.OpenPatientCents == due && onlyWait(waits, "payment_not_confirmed"):
		acct.Next = "wait_for_deposit"
	case acct.OpenPatientCents > 0:
		acct.Next = "person_review"
	default:
		acct.Next = "done"
	}
	e.out.Claims = append(e.out.Claims, acct)
}

func onlyWait(waits [][2]string, rule string) bool {
	for _, w := range waits {
		if w[0] != rule {
			return false
		}
	}
	return true
}

// payerCredits reports cash a payer sent twice, or two payers both paying first.
func (e *engine) payerCredits(s *claimState) (left, back int64) {
	by := map[string]int64{}
	why := map[string]string{}
	for _, l := range s.lines {
		for p, n := range l.dup {
			by[p] += n
			why[p] = "this payer paid the same service twice"
		}
		if l.over > 0 {
			p := s.c.Coverages[l.top].PayerID
			by[p] += l.over
			if why[p] == "" {
				why[p] = "the payers together paid more than the allowed amount"
			}
		}
	}
	for p := range by { // extra money the payer kept back from a later payment has gone back already
		k := s.c.ClaimID + "|" + p
		if n := min(by[p], e.withheld[k]); n > 0 {
			by[p] -= n
			e.recovered[k] = n
			back += n
		}
	}
	for _, a := range e.actsOn[s.c.ClaimID] {
		if a.Type == "refund" && a.Status == "approved" && a.Party != "patient" {
			by[a.Party] -= a.AmountCents
		}
	}
	for _, p := range sortedKeys(by) {
		n := by[p]
		left += n
		if n < 0 {
			e.flag(Exception{Code: "refunded_and_taken_back", AgencyID: s.c.AgencyID, ClaimID: s.c.ClaimID, AmountCents: n, Why: "a refund was approved and the payer also took the money back"})
		}
		if n <= 0 {
			continue
		}
		e.out.Credits = append(e.out.Credits, Credit{AgencyID: s.c.AgencyID, ClaimID: s.c.ClaimID, Owner: p, AmountCents: n, Why: why[p], Status: "refund_proposed"})
		if !e.cashConfirmed(s) {
			e.out.Credits[len(e.out.Credits)-1].Status = "waiting_for_deposit"
			continue
		}
		// The payer may be about to take this back itself, or already has.
		if h := e.held[s.c.ClaimID]; h != nil && h.back || e.askedAgain(s, p) {
			e.out.Credits[len(e.out.Credits)-1].Status = "waiting_on_payer"
			continue
		}
		e.propose(Proposal{Type: "refund", AgencyID: s.c.AgencyID, ClaimID: s.c.ClaimID, AmountCents: n, Party: p, Subject: "payer_credit:" + s.c.ClaimID + ":" + p, Why: why[p]})
	}
	return left, back
}

// newest is the date of the latest standing answer among the first n payers.
func (s *claimState) newest(n int) (day string) {
	for _, l := range s.lines {
		for _, a := range l.active[:n] {
			if a != nil {
				day = max(day, a.date)
			}
		}
	}
	return
}

// forwarded reports whether the payer before says it passed its answer on.
func (s *claimState) forwarded(to int) bool {
	for _, l := range s.lines {
		if to > 0 && l.active[to-1] != nil {
			if a := l.active[to-1].status; a == "19" || a == "20" || a == "21" {
				return true
			}
		}
	}
	return false
}

// toldOn is the day the payer whose answer is out of date got the new numbers,
// from us or from the payer before it. Empty: it has not got them.
func (s *claimState) toldOn() string {
	day := s.newest(s.cut)
	if on := s.c.Coverages[s.cut].SubmittedOn; on >= day {
		return on
	}
	if s.forwarded(s.cut) {
		return day
	}
	return ""
}

// askedAgain reports whether a payer still has to answer again, because an
// earlier payer changed its answer. It gets its usual time to do that.
func (e *engine) askedAgain(s *claimState, payer string) bool {
	if s.cut >= len(s.c.Coverages) || s.c.Coverages[s.cut].PayerID != payer {
		return false
	}
	on := s.toldOn()
	return on == "" || daysBetween(on, e.in.AsOf) <= e.payer[payer].PayDays
}

// disputed reports whether a payer's short payment is still argued about and
// there is time to wait for the outcome before the next payer is billed.
func (e *engine) disputed(s *claimState, upTo int, sendBy string) bool {
	for i := 0; i <= upTo; i++ {
		if on := s.disputes[i]; on != "" && e.in.AsOf < addDays(on, e.in.Policy.DisputeWaitDays) && (sendBy == "" || e.in.AsOf < addDays(sendBy, -30)) {
			return true
		}
	}
	return false
}

// nextPayer prepares the claim to the second or third payer. It returns true
// when no payer is left ahead of the patient, and else sets s.next.
func (e *engine) nextPayer(s *claimState, deniedOpen bool) bool {
	c := s.c
	s.next = "wait_for_payer"
	if len(c.Coverages) == 0 {
		return true
	}
	var remaining, over int64
	last := s.last
	for _, l := range s.lines {
		remaining += total(l.share) + total(l.owed)
		over += l.over
		if l.last < s.last {
			last = min(last, l.last)
		}
	}
	if s.last < 0 || last < 0 {
		return false
	}
	for _, l := range s.lines { // a later payer answered before an earlier one
		for i := 0; i < l.last; i++ {
			if l.active[i] == nil {
				e.flag(Exception{Code: "payers_out_of_order", AgencyID: c.AgencyID, ClaimID: c.ClaimID, Why: "a later payer answered before an earlier one"})
				s.next = "person_review"
				return false
			}
		}
	}
	next := last + 1
	again := next == s.cut && next < len(c.Coverages) // it answered, and an earlier payer changed its answer since
	if next >= len(c.Coverages) || remaining == 0 && !again {
		return true
	}
	if refused := s.refused(next); remaining == 0 && over == 0 && (refused || e.paysShare(c, next)) {
		if refused && !deniedOpen {
			e.paidOnDead(s)
		}
		return true
	}
	if _, held := e.heldOn(c.ClaimID); held {
		s.next = "person_review"
		return false
	}
	if deniedOpen || last != s.last {
		return false
	}
	v := c.Coverages[next]
	p := e.payer[v.PayerID]
	if again {
		if s.toldOn() != "" {
			return false // it has the new numbers and will answer again
		}
	} else if s.forwarded(next) || v.SubmittedOn != "" {
		return false // already with the next payer
	}
	newest, sendBy := s.newest(next), ""
	if p.FilingDays > 0 {
		sendBy = addDays(newest, p.FilingDays)
	}
	doc := NextPayerClaim{AgencyID: c.AgencyID, ClaimID: c.ClaimID, PayerID: v.PayerID, MemberID: v.MemberID, Order: next + 1, ChargeCents: c.charge(), RemainingCents: remaining, Submission: "new_claim", Status: "prepared"}
	if again {
		if !p.AcceptsReplacement {
			e.flag(Exception{Code: "later_payer_out_of_date", AgencyID: c.AgencyID, ClaimID: c.ClaimID, AmountCents: remaining - over, Why: fmt.Sprintf("an earlier payer changed its answer on %s, after %s had answered, and %s takes no replacement claim. Call it with the new numbers", newest, p.Name, p.Name)})
			s.next = "person_review"
			return false
		}
		doc.Submission, sendBy = "replacement", ""
		doc.RemainingCents -= over
		for _, l := range s.lines {
			doc.RemainingCents += l.stale
			if a := l.active[next]; a != nil {
				doc.OriginalPayerNo = a.payerNo
				if p.CorrectionDays > 0 {
					sendBy = max(sendBy, addDays(a.date, p.CorrectionDays))
				}
			}
		}
	}
	if e.disputed(s, last, sendBy) {
		return false // what is left to bill may still change
	}
	doc.SendBy = sendBy
	for i := 0; i <= last; i++ {
		pp := PriorPayer{PayerID: c.Coverages[i].PayerID}
		for _, l := range s.lines {
			a := l.active[i]
			if a == nil {
				continue
			}
			pp.PaidCents += a.paid
			pp.Date = max(pp.Date, a.date)
			pp.Lines = append(pp.Lines, PriorLine{l.l.LineID, a.paid, a.adjs})
		}
		doc.PriorPayers = append(doc.PriorPayers, pp)
	}
	doc.NextPayerClaimID = id("nxt", c.ClaimID, v.PayerID, newest, fmt.Sprint(doc.RemainingCents))
	doc.PreparedOn = e.prepared(doc.NextPayerClaimID)
	e.out.NextPayerClaims = append(e.out.NextPayerClaims, doc)
	s.next = "bill_next_payer"
	return false
}

// refused reports whether the payers before this one leave it nothing to answer:
// they denied the claim and allowed no part of it.
func (s *claimState) refused(cov int) bool {
	denied := false
	for _, l := range s.lines {
		for _, a := range l.active[:cov] {
			if a != nil {
				if a.paid > 0 || a.sum("share") > 0 {
					return false
				}
				denied = denied || a.sum("denied") > 0
			}
		}
	}
	return denied
}

// paidOnDead tells a person when an earlier payer refused the claim for good
// after a later one had paid its part. The later payer paid as if the first had
// covered the trip, so it may owe more, or want its money back.
func (e *engine) paidOnDead(s *claimState) {
	var paid int64
	for _, l := range s.lines {
		paid += l.stale
	}
	if paid > 0 {
		p := e.payer[s.c.Coverages[s.cut].PayerID]
		e.flag(Exception{Code: "later_payer_out_of_date", AgencyID: s.c.AgencyID, ClaimID: s.c.ClaimID, AmountCents: paid, Why: fmt.Sprintf("%s paid %s after an earlier payer, which has since refused the claim. Tell %s, because it may owe more or want this back", p.Name, dollars(paid), p.Name)})
	}
}

func (e *engine) missing(s *claimState) {
	c := s.c
	if _, held := e.heldOn(c.ClaimID); held {
		return
	}
	for i, v := range c.Coverages {
		p := e.payer[v.PayerID]
		var quiet, answered []*lineState
		for _, l := range s.lines {
			if l.active[i] != nil && i != s.cut {
				answered = append(answered, l)
			} else {
				quiet = append(quiet, l)
			}
		}
		sent, crossed := v.SubmittedOn, s.forwarded(i)
		if i == s.cut {
			sent = s.toldOn()
		} else if sent == "" && crossed {
			sent = s.newest(i)
		}
		if len(quiet) == 0 {
			continue
		}
		var n int64
		trip := quiet[0].l.TripID
		for _, l := range quiet {
			if i == 0 {
				n += l.l.ChargeCents
			} else {
				n += total(l.share) + total(l.owed)
			}
		}
		age := daysBetween(sent, e.in.AsOf)
		if len(answered) > 0 {
			if n > 0 {
				e.out.Missing = append(e.out.Missing, MissingPayment{Kind: "line_not_answered", AgencyID: c.AgencyID, ClaimID: c.ClaimID, TripID: trip, PayerID: v.PayerID, AmountCents: n, DaysOld: age, Why: fmt.Sprintf("%s answered %d of %d lines", p.Name, len(answered), len(s.lines))})
			}
			continue
		}
		if sent == "" || n == 0 || age <= p.PayDays {
			continue
		}
		why := fmt.Sprintf("%s has not answered in %d days; it usually takes %d", p.Name, age, p.PayDays)
		if crossed && (v.SubmittedOn == "" || i == s.cut && sent != v.SubmittedOn) {
			why += ". The first payer says it forwarded this claim"
		}
		if r := e.trip[trip].RoundTripID; r != "" {
			for _, o := range e.round[r] {
				if o != c && len(e.byClaim[o.ClaimID]) > 0 {
					why += fmt.Sprintf(". The other leg, claim %s, was answered", o.ClaimID)
				}
			}
		}
		e.out.Missing = append(e.out.Missing, MissingPayment{Kind: "no_answer", AgencyID: c.AgencyID, ClaimID: c.ClaimID, TripID: trip, PayerID: v.PayerID, AmountCents: n, DaysOld: age, Why: why})
	}
}

// underpaid compares each payer's payment with the contract. It returns true
// when the payer put more on the patient than the plan allows.
func (e *engine) underpaid(s *claimState) (tooMuch bool) {
	c := s.c
	for i, v := range c.Coverages {
		p := e.payer[v.PayerID]
		if i >= s.cut {
			break // it paid on numbers that changed since, so it answers again before anybody argues
		}
		var expected, paid, tol int64
		var kinds, trips []string
		var ct *Contract
		var excess int64
		trace, date := "", ""
		for _, l := range s.lines {
			a := l.active[i]
			t := e.trip[l.l.TripID]
			if a == nil || a.sum("denied") != 0 || a.paid == 0 && a.sum("share") == 0 && a.sum("prior_payer") == 0 {
				continue
			}
			k := e.contract(p, c.AgencyID, t.ServiceDate)
			if k == nil {
				continue
			}
			share := a.sum("share")
			var want int64
			if a.sum("prior_payer") != 0 || i > 0 && l.active[0] != nil && l.active[0].paid > 0 {
				if k.Method != "patient_share" || i == 0 || l.active[i-1] == nil {
					continue
				}
				for _, x := range l.active[i-1].adjs {
					if x.Group == "PR" && (x.Reason == "2" || x.Reason == "3") {
						want += percent(x.AmountCents, k.PercentBps)
					}
				}
				if a.paid < want {
					kinds = addOnce(kinds, "patient_share_not_covered")
				}
			} else {
				allowed, ok := e.allowed(k, v, s, l, t)
				if !ok {
					continue
				}
				if k.CoinsuranceBps > 0 {
					var coins int64
					for _, x := range a.adjs {
						if x.Group == "PR" && x.Reason == "2" {
							coins += x.AmountCents
						}
					}
					if lim := percent(allowed, k.CoinsuranceBps) + 1; coins > lim {
						excess += coins - lim
						share -= coins - lim
						kinds = addOnce(kinds, "patient_share_too_high")
					}
				}
				base := max(0, allowed-share)
				seq := percent(base, k.SequestrationBps)
				want = base - seq
				var took int64
				for _, x := range a.adjs {
					if x.Group != "PR" && x.Reason == "253" {
						took += x.AmountCents
					}
				}
				if a.code != l.l.Code {
					kinds = addOnce(kinds, "lower_level_paid")
				} else if a.paid+took+a.sum("share")+1 < allowed {
					kinds = addOnce(kinds, "below_contract")
				}
				if took > seq+1 {
					kinds = addOnce(kinds, "sequestration_too_high")
				}
			}
			ct, trace, date = k, a.trace, max(date, a.date)
			expected += want
			paid += a.paid
			tol += e.in.Policy.UnderpaymentToleranceCents
			trips = addOnce(trips, l.l.TripID)
		}
		if ct == nil {
			continue
		}
		if paid-expected > tol {
			e.flag(Exception{Code: "paid_above_contract", AgencyID: c.AgencyID, ClaimID: c.ClaimID, Trace: trace, AmountCents: paid - expected, Why: fmt.Sprintf("%s paid %s and contract %s gives %s; an overpayment may have to go back", p.Name, dollars(paid), ct.ContractID, dollars(expected))})
		}
		if expected-paid <= tol {
			continue
		}
		u := Underpayment{AgencyID: c.AgencyID, ClaimID: c.ClaimID, TripIDs: trips, PayerID: v.PayerID, ContractID: ct.ContractID, Kinds: kinds, ExpectedPaidCents: expected, PaidCents: paid, ShortCents: expected - paid, Status: "open"}
		if u.Kinds == nil {
			u.Kinds = []string{"below_contract"}
		}
		u.UnderpaymentID = id("und", c.ClaimID, v.PayerID, trace, fmt.Sprint(u.ShortCents))
		if a := e.action(u.UnderpaymentID, "appeal"); a != nil {
			u.Status = map[string]string{"approved": "appeal_approved", "rejected": "accepted"}[a.Status]
		}
		tooMuch = tooMuch || excess > 0 && u.Status != "accepted"
		e.out.Underpayments = append(e.out.Underpayments, u)
		if u.Status != "accepted" && e.appealShort(s, i, u) {
			s.disputes[i] = date
		}
	}
	return
}

func (e *engine) allowed(k *Contract, v Coverage, s *claimState, l *lineState, t *Trip) (int64, bool) {
	switch k.Method {
	case "percent_of_charge":
		return percent(l.l.ChargeCents, k.PercentBps), true
	case "fee_schedule":
		if n, ok := v.AllowedCents[l.l.LineID]; ok {
			return min(n, l.l.ChargeCents), true
		}
		rate, ok := k.RatesCents[l.l.Code]
		var first, firstRate int64 // miles at a price of their own
		if a := k.area(t.PickupZip); a != nil {
			if r, own := a.RatesCents[l.l.Code]; own {
				rate, ok = r, true
			}
			if l.l.Code == "A0425" {
				first, firstRate = min(a.FirstMilesTenth, l.l.UnitsTenths), a.FirstMileCents
			}
		}
		if !ok {
			return 0, false
		}
		n := tenths(firstRate, first) + tenths(rate, l.l.UnitsTenths-first)
		if k.DialysisCutBps > 0 && strings.ContainsAny(t.OriginType+t.DestinationType, "GJ") {
			for _, o := range s.lines {
				if o.l.TripID == t.TripID && o.l.Code == "A0428" {
					n = percent(n, 10000-k.DialysisCutBps)
					break
				}
			}
		}
		if n, ok = e.shared(n, k, v.PayerID, l.l, t); !ok {
			return 0, false
		}
		return min(n, l.l.ChargeCents), true
	}
	return 0, false
}

// shared lowers a price for a ride that several patients shared. It says no when
// it cannot know the right price: then nothing is called an underpayment.
func (e *engine) shared(n int64, k *Contract, payer string, l *ClaimLine, t *Trip) (int64, bool) {
	if t.PatientsOnBoard < 2 {
		return n, !has(l.Modifiers, "GM") // the claim says several patients, and nobody says how many
	}
	r := k.SharedRide
	if r == nil {
		switch e.payer[payer].Kind {
		case "medicare":
			r = &SharedRide{TwoBaseBps: 7500, MoreBaseBps: 6000}
		case "medicaid":
			r = &SharedRide{TwoBaseBps: 8000, MoreBaseBps: 8000}
		default:
			return 0, false
		}
	}
	switch {
	case l.Code == "A0425":
		return (n + int64(t.PatientsOnBoard)/2) / int64(t.PatientsOnBoard), true
	case t.PatientsOnBoard == 2:
		return percent(n, r.TwoBaseBps), true
	}
	return percent(n, r.MoreBaseBps), true
}

// area finds the prices for a pickup ZIP code. Only its five digits count.
func (k *Contract) area(zip string) *Area {
	for i := range k.Areas {
		if len(zip) >= 5 && has(k.Areas[i].Zips, zip[:5]) {
			return &k.Areas[i]
		}
	}
	return nil
}

func (e *engine) takebacks() {
	type key struct{ trace, claim, payer string }
	net, first := map[key]int64{}, map[key]Posting{}
	var order []key
	for _, p := range e.st.Postings {
		k := key{p.Trace, p.ClaimID, p.PayerID}
		if _, ok := first[k]; !ok {
			first[k] = p
			order = append(order, k)
		}
		net[k] += p.PaidCents
	}
	for _, k := range order {
		if net[k] >= 0 {
			continue
		}
		p := first[k]
		t := Takeback{TakebackID: id("tkb", k.trace, k.claim, k.payer), AgencyID: p.AgencyID, ClaimID: k.claim, PayerID: k.payer, Trace: k.trace, Date: p.Date, Kind: "reversed", AmountCents: -net[k], Why: "the payer reversed a payment and did not replace all of it"}
		var still int64
		c := e.claim[k.claim]
		if i, _ := c.coverage(k.payer); i >= 0 {
			for _, l := range e.state(c).lines {
				if l.active[i] != nil {
					still += l.active[i].paid
				}
			}
		}
		if still >= -net[k] {
			t.Kind, t.Why = "duplicate_recovered", "the payer took back a second payment; the first one stands"
		} else if n := e.payer[k.payer].TakebackDisputeDays; n > 0 {
			t.RespondBy = addDays(p.Date, n)
		}
		e.out.Takebacks = append(e.out.Takebacks, t)
	}
	for _, r := range e.st.Payments {
		by := map[string]int64{}
		for _, a := range r.Provider {
			if recoups(a.Code) {
				by[a.Reference] += a.AmountCents
			}
			if a.Meaning == "unrecognized" {
				e.flag(Exception{Code: "unknown_provider_adjustment", AgencyID: r.AgencyID, FileName: r.FileName, Trace: r.Trace, AmountCents: a.AmountCents, Why: fmt.Sprintf("adjustment code %q is not recognized", a.Code)})
			}
		}
		for _, ref := range sortedKeys(by) {
			if by[ref] <= 0 {
				continue
			}
			claim := e.claimByReference(r.AgencyID, r.PayerID, ref)
			k := claim + "|" + r.PayerID
			if claim != "" && e.undone[k] {
				continue // the reversal already lowered the claim; this only collects the cash
			}
			if n := min(by[ref], e.recovered[k]); claim != "" && n > 0 {
				e.recovered[k] -= n
				by[ref] -= n
				e.out.Takebacks = append(e.out.Takebacks, Takeback{TakebackID: id("tkb", r.PaymentID, ref, "extra"), AgencyID: r.AgencyID, ClaimID: claim, PayerID: r.PayerID, Trace: r.Trace, Date: r.Date, Kind: "duplicate_recovered", AmountCents: n, Why: fmt.Sprintf("the payer had paid %s too much and kept it back from this payment, so there is nothing left to refund", dollars(n))})
				if by[ref] == 0 {
					continue
				}
			}
			t := Takeback{TakebackID: id("tkb", r.PaymentID, ref), AgencyID: r.AgencyID, ClaimID: claim, PayerID: r.PayerID, Trace: r.Trace, Date: r.Date, Kind: "withheld_without_reversal", AmountCents: by[ref], Why: fmt.Sprintf("the payer withheld %s under reference %q and sent no reversal, so no claim was lowered", dollars(by[ref]), ref)}
			if n := e.payer[r.PayerID].TakebackDisputeDays; n > 0 {
				t.RespondBy = addDays(r.Date, n)
			}
			e.out.Takebacks = append(e.out.Takebacks, t)
		}
	}
	sort.SliceStable(e.out.Takebacks, func(a, b int) bool { return e.out.Takebacks[a].Date < e.out.Takebacks[b].Date })
}
