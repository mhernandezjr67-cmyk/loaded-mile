package payments

import (
	"encoding/json"
	"fmt"
	"strings"
)

func copyState(s *State) *State {
	n := &State{Version: stateVersion}
	if s != nil {
		b, err := json.Marshal(s)
		if err == nil {
			err = json.Unmarshal(b, n)
		}
		if err != nil {
			panic(err) // plain data always round-trips
		}
	}
	if n.Shown == nil {
		n.Shown = map[string]Proposal{}
	}
	if n.Prepared == nil {
		n.Prepared = map[string]string{}
	}
	return n
}

// Run posts new payment files, applies people's decisions, and works out what
// happens next. It reads no clock and no network: the same input always gives
// the same output. The input is not changed.
func Run(in *Input) (*Output, error) {
	c := *in
	if c.Policy == nil {
		c.Policy = &Policy{UnderpaymentToleranceCents: 1, DepositWaitDays: 5, DisputeWaitDays: 60}
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	e := newEngine(&c)
	e.out = &Output{AsOf: c.AsOf}
	e.readFiles()
	e.bank()
	files := e.out.Files
	e.out = &Output{AsOf: c.AsOf, Files: files}
	e.work()
	problems := e.decisions()
	e.out = &Output{AsOf: c.AsOf, Files: files} // again, now that the decisions count
	e.report()
	e.work()
	e.out.Exceptions = append(e.out.Exceptions, problems...)
	for _, p := range e.out.Approvals {
		e.st.Shown[p.ApprovalID] = p
	}
	e.out.Payments, e.out.State = e.st.Payments, e.st
	e.totals()
	fillEmpty(e.out)
	return e.out, nil
}

// bank ties payments to deposits: by trace number, or by a single exact amount
// near the payment date when the bank dropped the trace.
func (e *engine) bank() {
	groups := map[string][]*PaymentRecord{}
	var order []string
	for _, r := range e.st.Payments {
		k := strings.Join([]string{r.AgencyID, r.PayerID, r.Trace}, "|")
		if groups[k] == nil {
			order = append(order, k)
		}
		groups[k] = append(groups[k], r)
		r.DepositID, r.MoreDeposits, r.DepositCents, r.BankOffByCents, r.MatchedBy, r.Status = "", nil, 0, 0, "", ""
	}
	known := map[string]bool{} // checks we have a file for, by agency and trace
	for _, r := range e.st.Payments {
		known[r.AgencyID+"|"+r.Trace] = true
	}
	used := map[string]bool{}
	sum := func(k string) (n int64) {
		for _, r := range groups[k] {
			n += r.PaymentCents
		}
		return
	}
	off := map[string]bool{} // deposits that differ from their payments
	match := func(ks []string, d *Deposit, by string) {
		used[d.DepositID] = true
		gap := d.AmountCents
		for _, k := range ks {
			gap -= sum(k)
		}
		off[d.DepositID] = gap != 0
		for _, k := range ks {
			for _, r := range groups[k] {
				r.DepositID, r.MatchedBy, r.DepositCents = d.DepositID, by, r.PaymentCents
				// One deposit, several payments: any difference shows once.
				r.BankOffByCents = gap
				r.DepositCents += gap
				gap = 0
			}
		}
	}
	traced, bare := map[string][]*Deposit{}, map[string][]*Deposit{} // by agency and trace; by agency and amount
	for i := range e.in.Deposits {
		d := &e.in.Deposits[i]
		if d.Trace != "" {
			traced[d.AgencyID+"|"+d.Trace] = append(traced[d.AgencyID+"|"+d.Trace], d)
		} else if len(d.Traces) == 0 {
			k := fmt.Sprint(d.AgencyID, "|", d.AmountCents)
			bare[k] = append(bare[k], d)
		}
	}
	payers := map[string]int{} // how many payers used one trace number
	for _, k := range order {
		payers[groups[k][0].AgencyID+"|"+groups[k][0].Trace]++
	}
	for _, k := range order {
		r := groups[k][0]
		if payers[r.AgencyID+"|"+r.Trace] == 1 {
			var all []*Deposit
			for _, d := range traced[r.AgencyID+"|"+r.Trace] {
				if d.PayerID == "" || d.PayerID == r.PayerID {
					all = append(all, d)
				}
			}
			if one, more := together(all, sum(k)); one != nil {
				match([]string{k}, one, "trace")
				for _, d := range more {
					used[d.DepositID] = true
					r.MoreDeposits = append(r.MoreDeposits, d.DepositID)
				}
				continue
			}
		}
		for _, d := range traced[r.AgencyID+"|"+r.Trace] {
			if !used[d.DepositID] && (d.PayerID == "" || d.PayerID == r.PayerID) {
				match([]string{k}, d, "trace")
				break
			}
		}
	}
	for i := range e.in.Deposits { // several checks, one deposit
		d := &e.in.Deposits[i]
		if len(d.Traces) == 0 {
			continue
		}
		var ks []string
		for _, k := range order {
			r := groups[k][0]
			if r.DepositID == "" && r.Trace != "" && has(d.Traces, r.Trace) && d.AgencyID == r.AgencyID && (d.PayerID == "" || d.PayerID == r.PayerID) {
				ks = append(ks, k)
			}
		}
		if len(ks) > 0 {
			match(ks, d, "trace")
			var lost []string
			for _, n := range d.Traces {
				if !known[d.AgencyID+"|"+n] {
					lost = addOnce(lost, n)
				}
			}
			if gap := groups[ks[0]][0].BankOffByCents; gap > 0 && len(lost) > 0 {
				e.unread = append(e.unread, unread{d.AgencyID, groups[ks[0]][0].PayerID, d.DepositID, d.Date, strings.Join(lost, ", "), gap, len(lost)})
			}
		}
	}
	rivals := map[string]int{} // payments still open, by agency and amount
	open := func(k string) string { return fmt.Sprint(groups[k][0].AgencyID, "|", sum(k)) }
	for _, k := range order {
		if groups[k][0].DepositID == "" {
			rivals[open(k)]++
		}
	}
	for _, k := range order {
		r := groups[k][0]
		if r.DepositID != "" || sum(k) == 0 {
			continue
		}
		var hit []*Deposit
		for _, d := range bare[open(k)] {
			if gap := daysBetween(r.Date, d.Date); !used[d.DepositID] && (d.PayerID == "" || d.PayerID == r.PayerID) && gap >= -1 && gap <= 5 {
				hit = append(hit, d)
			}
		}
		if len(hit) == 1 && rivals[open(k)] == 1 {
			match([]string{k}, hit[0], "amount_and_date")
		}
	}
	for i := range e.in.Deposits {
		if d := &e.in.Deposits[i]; !used[d.DepositID] && d.AmountCents > 0 {
			ref := d.Trace + strings.Join(d.Traces, ", ")
			if ref == "" {
				ref = d.DepositID
			}
			e.unread = append(e.unread, unread{d.AgencyID, d.PayerID, "", d.Date, ref, d.AmountCents, 0})
		}
	}
	for _, r := range e.st.Payments {
		k := strings.Join([]string{r.AgencyID, r.PayerID, r.Trace}, "|")
		switch {
		case r.FileOffByCents != 0 || off[r.DepositID]:
			r.Status = "out_of_balance"
		case r.DepositID == "" && sum(k) == 0:
			r.Status = "no_money_expected"
		case r.DepositID == "":
			r.Status = "waiting_for_deposit"
		case r.HeldCents != 0 || len(r.Held) > 0:
			r.Status = "balanced_with_held_money"
		default:
			r.Status = "balanced"
		}
	}
}

// unread is money in the bank whose payment file never came. When the check
// shares its deposit with others, deposit names it and checks counts the lost ones.
type unread struct {
	agency, payer, deposit, date, reference string
	cents                                   int64
	checks                                  int
}

// together adds up bank lines that carry one trace number. A bank corrects a
// deposit, or takes a bounced one back, with a line of its own. But when one line
// alone is the whole payment and none is negative, the others are something else,
// and a person sees them.
func together(list []*Deposit, paid int64) (one *Deposit, more []*Deposit) {
	if len(list) < 2 {
		return nil, nil
	}
	all, back := *list[0], list[0].AmountCents < 0
	exact := list[0].AmountCents == paid
	for _, d := range list[1:] {
		all.AmountCents += d.AmountCents
		back, exact = back || d.AmountCents < 0, exact || d.AmountCents == paid
	}
	if all.AmountCents != paid && exact && !back {
		return nil, nil
	}
	return &all, list[1:]
}

// report lists everything about files and deposits that a person should see.
func (e *engine) report() {
	for _, f := range e.st.Rejected {
		e.flag(Exception{Code: "file_rejected", FileName: f.FileName, Why: strings.Join(f.Problems, "; ")})
	}
	for _, f := range e.out.Files {
		if f.Status != "rejected" {
			for _, p := range f.Problems {
				e.flag(Exception{Code: "file_damaged", FileName: f.FileName, Why: p})
			}
		}
	}
	used := map[string]bool{}
	for _, r := range e.st.Payments {
		used[r.DepositID] = true
		for _, d := range r.MoreDeposits {
			used[d] = true
		}
		x := Exception{AgencyID: r.AgencyID, FileName: r.FileName, Trace: r.Trace}
		for _, h := range r.Held {
			x.Code, x.ClaimID, x.ClaimRef, x.AmountCents, x.Why = h.Code, h.ClaimID, h.ClaimRef, h.AmountCents, h.Why
			e.flag(x)
		}
		x.ClaimID, x.ClaimRef = "", ""
		listed := r.HeldCents
		for _, h := range r.Held {
			listed -= h.AmountCents
		}
		if listed != 0 {
			x.Code, x.AmountCents, x.Why = "copies_disagree", listed, "two copies of this payment posted different things; compare the postings with the payer's file"
			e.flag(x)
		}
		if r.FileOffByCents != 0 {
			x.Code, x.AmountCents, x.Why = "file_does_not_add_up", r.FileOffByCents, fmt.Sprintf("the payment is %s and its claims and adjustments add to %s", dollars(r.PaymentCents), dollars(r.PaymentCents-r.FileOffByCents))
			e.flag(x)
		}
		if r.BankOffByCents != 0 {
			x.Code, x.AmountCents, x.Why = "bank_does_not_match", r.BankOffByCents, fmt.Sprintf("the bank received %s more than the payer's files say", dollars(r.BankOffByCents))
			if r.BankOffByCents < 0 {
				x.Why = fmt.Sprintf("the bank received %s less than the payer's files say", dollars(-r.BankOffByCents))
			}
			for _, u := range e.unread {
				if u.deposit != "" && u.deposit == r.DepositID && u.agency == r.AgencyID {
					x.Why += fmt.Sprintf("; the deposit also holds check %s, and no payment file for it has come", u.reference)
				}
			}
			e.flag(x)
		}
		if age := daysBetween(r.Date, e.in.AsOf); r.Status == "waiting_for_deposit" && age > e.in.Policy.DepositWaitDays {
			e.out.Missing = append(e.out.Missing, MissingPayment{Kind: "file_without_deposit", AgencyID: r.AgencyID, PayerID: r.PayerID, Reference: r.Trace, AmountCents: r.PaymentCents, DaysOld: age, Why: "the payer sent a payment file and the bank shows no deposit"})
		}
	}
	for _, u := range e.unread {
		if age := daysBetween(u.date, e.in.AsOf); u.deposit != "" && age > e.in.Policy.DepositWaitDays {
			why := "the bank received this check together with others, and its payment file never came; ask the payer for it"
			if u.checks > 1 {
				why = "the bank received these checks together with others, and their payment files never came; ask the payer for them"
			}
			e.out.Missing = append(e.out.Missing, MissingPayment{Kind: "deposit_without_file", AgencyID: u.agency, PayerID: u.payer, Reference: u.reference, AmountCents: u.cents, DaysOld: age, Why: why})
		}
	}
	for _, d := range e.in.Deposits {
		if age := daysBetween(d.Date, e.in.AsOf); !used[d.DepositID] && age > e.in.Policy.DepositWaitDays {
			ref := d.Trace + strings.Join(d.Traces, ", ")
			if ref == "" {
				ref = d.DepositID
			}
			e.out.Missing = append(e.out.Missing, MissingPayment{Kind: "deposit_without_file", AgencyID: d.AgencyID, PayerID: d.PayerID, Reference: ref, AmountCents: d.AmountCents, DaysOld: age, Why: "money arrived and no usable payment file explains it"})
		}
	}
	for i := range e.in.Claims { // a later payer that misstates what earlier payers did
		c := &e.in.Claims[i]
		for _, l := range e.state(c).lines {
			if l.last < 1 {
				continue
			}
			var before, said int64
			for _, a := range l.active[:l.last] {
				if a != nil {
					before += a.paid + a.sum("contractual")
				}
			}
			said = l.active[l.last].sum("prior_payer")
			if said > before {
				e.flag(Exception{Code: "prior_payment_misstated", AgencyID: c.AgencyID, ClaimID: c.ClaimID, AmountCents: said - before, Why: fmt.Sprintf("%s credits earlier payers with %s and they account for %s", e.payer[c.Coverages[l.last].PayerID].Name, dollars(said), dollars(before))})
			}
		}
	}
}

// decisions records what people decided. A decision must name a person, repeat
// the amount, and match a proposal that an earlier run showed and that still stands.
func (e *engine) decisions() (bad []Exception) {
	now := map[string]Proposal{}
	for _, p := range e.out.Approvals {
		now[p.ApprovalID] = p
	}
	for _, d := range e.in.Decisions {
		refuse := func(why string) {
			bad = append(bad, Exception{Code: "decision_refused", AmountCents: d.AmountCents, ClaimID: e.st.Shown[d.ApprovalID].ClaimID, Why: fmt.Sprintf("decision on %s: %s", d.ApprovalID, why)})
		}
		done := false
		for _, a := range e.st.Actions {
			if a.ApprovalID == d.ApprovalID {
				done = true
				if (a.Status == "approved") != (d.Decision == "approve") {
					refuse(fmt.Sprintf("%s already %s it on %s", a.Person, a.Status, a.DecidedOn))
				}
			}
		}
		if done {
			continue
		}
		p, current := now[d.ApprovalID]
		_, shown := e.st.Shown[d.ApprovalID]
		switch {
		case !shown:
			refuse("no earlier run showed this approval to anyone")
		case !current:
			refuse("the claim has changed since, so this no longer applies")
		case strings.TrimSpace(d.Person) == "":
			refuse("it names no person")
		case !e.mayDecide(d.Person, p.Type):
			refuse(fmt.Sprintf("%q is not on the approvers list for a %s", d.Person, strings.ReplaceAll(p.Type, "_", "-")))
		case d.Decision != "approve" && d.Decision != "reject":
			refuse(fmt.Sprintf("%q is not approve or reject", d.Decision))
		case !validDate(d.Date) || d.Date > e.in.AsOf:
			refuse("it needs a date no later than the run date")
		case d.AmountCents != p.AmountCents:
			refuse(fmt.Sprintf("it says %s and the proposal is %s", dollars(d.AmountCents), dollars(p.AmountCents)))
		default:
			p.Status = map[string]string{"approve": "approved", "reject": "rejected"}[d.Decision]
			p.Person, p.DecidedOn = strings.TrimSpace(d.Person), d.Date
			e.st.Actions = append(e.st.Actions, Action{p, d.Note})
		}
	}
	return
}

func (e *engine) mayDecide(person, kind string) bool {
	for _, a := range e.in.Approvers {
		if a.Person == strings.TrimSpace(person) && has(a.May, kind) {
			return true
		}
	}
	return false
}

func (e *engine) totals() {
	t := &e.out.Totals
	for _, d := range e.in.Deposits {
		t.DepositCents += d.AmountCents
	}
	for _, r := range e.st.Payments {
		t.PaymentCents += r.PaymentCents
		t.PostedCents += r.PostedCents
		t.HeldCents += r.HeldCents
		t.ProviderCents += r.ProviderCents
		t.FileOffByCents += r.FileOffByCents
	}
	for _, s := range e.out.Statements {
		t.PatientStatementCents += s.AmountCents
	}
}

func some[T any](v *[]T) {
	if *v == nil {
		*v = []T{}
	}
}

// fillEmpty makes empty lists [] and not null, so readers need no special case.
func fillEmpty(o *Output) {
	some(&o.Files)
	some(&o.Payments)
	some(&o.Claims)
	some(&o.Trips)
	some(&o.Denials)
	some(&o.CorrectedClaims)
	some(&o.Appeals)
	some(&o.Underpayments)
	some(&o.Takebacks)
	some(&o.Credits)
	some(&o.Missing)
	some(&o.NextPayerClaims)
	some(&o.Statements)
	some(&o.NotBilled)
	some(&o.Approvals)
	some(&o.Exceptions)
	some(&o.State.Postings)
	some(&o.State.Payments)
	some(&o.State.Rejected)
	some(&o.State.Actions)
}
