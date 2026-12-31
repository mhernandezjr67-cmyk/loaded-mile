package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"loadedmile/claims/engine"
	"loadedmile/claims/flow"
	"loadedmile/demo/payments"
	"loadedmile/world"
)

var kindInPayments = map[string]string{"texas_medicaid": "medicaid", "medicaid_plan": "medicaid", "medicare_supplement": "supplement", "auto_no_fault": "auto"}

// openPayments writes down what the payments software must know before any
// money comes: agencies, payers with their contracts, patients and trips.
func (o *office) openPayments() {
	in := &payments.Input{Policy: &payments.Policy{UnderpaymentToleranceCents: 1, DepositWaitDays: 14}, Approvers: []payments.Approver{{Person: "Sample Manager", May: []string{"appeal", "refund", "write_off"}}}}
	in.Agencies = []payments.Agency{{AgencyID: o.id, Name: o.a.Name, PayeeIDs: []string{o.a.NPI}, ChargesCents: o.a.Prices}}
	for _, p := range o.w.Payers {
		x := payments.Payer{PayerID: p.PayerID, Name: p.Name, Kind: p.Kind, RemitIDs: []string{p.RemitID}, PayDays: p.Lag[1] + 21, AppealDays: p.AppealDays, FilingDays: p.FilingDays, CorrectionDays: p.AppealDays, TakebackDisputeDays: p.DisputeDays, AcceptsReplacement: p.Replacement}
		if k := kindInPayments[p.Kind]; k != "" {
			x.Kind = k
		}
		if x.FilingDays == 0 {
			x.FilingDays = 365
		}
		for _, c := range o.w.Contracts(p, o.a) {
			areas := []payments.Area{}
			for _, z := range c.Areas {
				areas = append(areas, payments.Area{Zips: []string{z.Zip}, RatesCents: z.Rates, FirstMilesTenth: z.FirstTenths, FirstMileCents: z.FirstMile})
			}
			x.Contracts = append(x.Contracts, payments.Contract{Areas: areas, Authorization: ptr(p.AuthNeeded), ContractID: c.ID, AgencyID: o.id, From: c.From, To: c.To, Method: c.Method, RatesCents: c.Rates, PercentBps: c.Percent, CoinsuranceBps: c.Coinsurance, SequestrationBps: c.Sequestration, DialysisCutBps: c.DialysisCut})
		}
		in.Payers = append(in.Payers, x)
	}
	o.pay = in
}

func moneyLines(c *engine.Claim) []world.Line {
	out := []world.Line{}
	for i, l := range c.Lines {
		out = append(out, world.Line{Code: l.HCPCS, Mods: l.Modifiers, Tenths: int64(l.Units) / 100, Charge: l.ChargeCents, ID: fmt.Sprintf("%s-%d", c.ClaimID, i+1), Trip: l.TripID})
	}
	return out
}

// addMoney gives the payments software a claim that went out, with its patient,
// trip and papers.
func (o *office) addMoney(f *file, lines []world.Line) {
	t, id := f.t, f.claimID
	for i := range lines { // a correction for another payer has a number of its own; the books keep the first one
		lines[i].ID = fmt.Sprintf("%s-%d", id, i+1)
	}
	c := o.claim(id)
	if c == nil {
		p := t.Patient
		if o.once("patient", p.PatientID) {
			x := payments.Patient{PatientID: p.PatientID, LastName: p.Last, FirstName: p.First, BirthDate: p.Birth, Deceased: t.DiedAfterLoading || t.DiedBeforeLoading}
			if p.Guardian != "" {
				x.GuarantorName = p.Guardian + " " + p.Last
			}
			start := fmt.Sprintf("%d-01-01", o.w.Year-1)
			if p.Medicaid {
				x.Protections = append(x.Protections, payments.Protection{Kind: "medicaid", From: start})
			}
			if l := p.Late; l != nil && (t.Added == "" || f.settled["late_medicaid"]) {
				x.Protections = append(x.Protections, payments.Protection{Kind: "medicaid", From: l.From})
				o.once("late medicaid", p.PatientID)
			}
			if p.QMB {
				x.Protections = append(x.Protections, payments.Protection{Kind: "qmb", From: start})
			}
			o.pay.Patients = append(o.pay.Patients, x)
		}
		if t.DiedAfterLoading || t.DiedBeforeLoading {
			for i := range o.pay.Patients {
				if o.pay.Patients[i].PatientID == p.PatientID {
					o.pay.Patients[i].Deceased = true
				}
			}
		}
		o.folder[t.TripID] = len(o.pay.Trips)
		o.pay.Trips = append(o.pay.Trips, o.moneyTrip(f))
		n := payments.Claim{ClaimID: id, AgencyID: o.id, PatientID: p.PatientID, PickupZip: t.Origin.Town.Zip()}
		n.Coverages = o.coverages(f)
		o.money[id] = len(o.pay.Claims)
		o.pay.Claims = append(o.pay.Claims, n)
		c = o.claim(id)
	}
	c.Lines = nil
	for _, l := range lines {
		trip := t.TripID
		if l.Trip != "" {
			trip = l.Trip
		}
		c.Lines = append(c.Lines, payments.ClaimLine{LineID: l.ID, TripID: trip, Code: l.Code, Modifiers: l.Mods, UnitsTenths: l.Tenths, UnitChargeCents: o.a.Prices[l.Code], ChargeCents: l.Charge})
	}
}

// claim is the payments software's copy of a claim. The pointer is good until
// the next claim is added.
func (o *office) claim(id string) *payments.Claim {
	if i, ok := o.money[id]; ok {
		return &o.pay.Claims[i]
	}
	return nil
}

func (o *office) coverages(f *file) []payments.Coverage {
	out := []payments.Coverage{}
	for i, c := range covers(f) {
		p, m := c.Payer, member(c.Member)
		if i == 0 && f.t.Has("old_coverage") && !f.settled["old_coverage"] {
			p, m = o.w.Lapsed(f.t), "0Z"+c.Member[2:]
		}
		v := payments.Coverage{PayerID: p.PayerID, MemberID: m}
		if i == 0 {
			v.SubmittedOn = f.sentOn
			if f.t.Auth != nil {
				v.Authorization = f.t.Auth.Number
			}
		}
		out = append(out, v)
	}
	return out
}

func (o *office) moneyTrip(f *file) payments.Trip {
	t := f.t
	x := payments.Trip{TripID: t.TripID, AgencyID: o.id, PatientID: t.Patient.PatientID, ServiceDate: t.Date, RoundTripID: t.RoundTripID, OriginType: t.Origin.Letter(), DestinationType: t.Dest.Letter(), PickupZip: t.Origin.Town.Zip(), LoadedMilesTenth: t.Miles, Emergency: t.Kind == world.Emergency}
	n := 0
	doc := func(d payments.Document) {
		n++
		d.DocumentID = fmt.Sprintf("%s-D%d", t.TripID, n)
		x.Documents = append(x.Documents, d)
	}
	doc(payments.Document{Kind: "run_report", Date: t.ChartDone, LevelCode: t.Code, Supports: []string{"medical_necessity", "closest_facility"}, Facts: []string{t.Problem.Why()}})
	doc(payments.Document{Kind: "dispatch_record", Date: t.Date, Facts: []string{"Call taken for " + t.Problem.Words()}})
	if t.PCS != nil {
		doc(payments.Document{Kind: "physician_certification", Date: t.PCS.Signed, Signed: true, Facts: []string{"Signed by " + t.PCS.Signer}})
	}
	if len(covers(f)) > 0 {
		c := covers(f)[0]
		doc(payments.Document{Kind: "signature", Date: t.Date, Signed: true})
		if t.Auth != nil {
			doc(payments.Document{Kind: "prior_authorization", Date: t.Auth.From, PayerID: c.Payer.PayerID, Reference: t.Auth.Number, From: t.Auth.From, To: t.Auth.To})
		}
	} else {
		doc(payments.Document{Kind: "eligibility", Date: world.AddDays(t.Date, 1), NoCoverageFound: true})
	}
	return x
}

// addPaper puts one more document in a trip's folder.
func (o *office) addPaper(f *file, d payments.Document) {
	for _, x := range f.day { // a paper about the claim is about each trip on it
		o.addPaper(x, d)
	}
	if i, ok := o.folder[f.t.TripID]; ok {
		x := &o.pay.Trips[i]
		d.DocumentID = fmt.Sprintf("%s-D%d", x.TripID, len(x.Documents)+1)
		x.Documents = append(x.Documents, d)
	}
}

func (o *office) selfPay(f *file) {
	f.state = "closed"
	f.why = "nothing to bill"
	if !f.t.Key.Payable {
		return
	}
	f.firstSent = o.day
	f.state, f.claimID, f.sentOn = "sent", "SELF"+strings.ReplaceAll(f.t.TripID, "-", ""), o.day
	lines := append([]world.Line{}, f.t.Key.Lines...)
	for i := range lines {
		lines[i].ID = fmt.Sprintf("%s-%d", f.claimID, i+1)
	}
	o.byNo[f.claimID] = f
	o.addMoney(f, lines)
}

// accepted files the payer's receipt, which proves the claim was in time.
func (o *office) accepted(f *file, claimID string, rec *flow.Record) {
	no := ""
	for _, a := range rec.Attempts[len(rec.Attempts)-1].Answers {
		for range a.Codes {
			if a.From == "payer" {
				no = "receipt " + a.Reply
			}
		}
	}
	p := f.t.Covers[min(f.stage, len(f.t.Covers)-1)].Payer
	day := o.day
	if at := o.h.First[f.t.TripID+"|"+p.PayerID]; at != "" && at < day { // the date on the receipt, not the day somebody read it
		day = at
	}
	o.addPaper(f, payments.Document{Kind: "filing_acceptance", Date: day, PayerID: p.PayerID, Reference: no})
}

// post runs the payments software on everything new, then lets people answer
// what it asks.
func (o *office) post() error {
	in := *o.pay
	in.AsOf, in.PaymentFiles, in.Decisions = o.day, o.newFiles, o.decisions
	for _, d := range o.h.Deposits() {
		o.pay.Deposits = append(o.pay.Deposits, payments.Deposit{DepositID: d.DepositID, AgencyID: o.id, Date: d.Day, AmountCents: d.Cents, Trace: d.Trace, Traces: d.Traces, PayerID: d.PayerID})
	}
	in.Deposits = o.pay.Deposits
	for i := range in.Patients {
		in.Patients[i].CoverageCheckedOn = o.day
	}
	if o.last != nil {
		in.State = o.last.State
	}
	out, err := payments.Run(&in)
	if err != nil {
		return fmt.Errorf("%s on %s: %w", o.id, o.day, err)
	}
	o.payments++
	o.newFiles, o.decisions, o.last = nil, nil, out
	o.work(out)
	if o.october == nil && o.day >= fmt.Sprintf("%d-10-01", o.w.Year) {
		o.october = o.shoot()
	}
	return nil
}

// slip asks for the files of the checks that went to the bank with this one.
func (o *office) slip(trace string, out *payments.Output) {
	have := map[string]bool{}
	for _, p := range out.Payments {
		have[p.Trace] = true
	}
	for _, d := range o.pay.Deposits {
		if !slices.Contains(d.Traces, trace) {
			continue
		}
		for _, no := range d.Traces {
			if !have[no] && o.once("file of a payment", no) {
				o.touches["asked_for_a_payment_file_again"]++
				o.h.AskFile(no, "", 0)
			}
		}
	}
}

func (o *office) trip(claim string) string {
	if f := o.byNo[claim]; f != nil {
		return f.t.TripID
	}
	return ""
}

// payerOf finds the outside account a payments claim is about. A second payer
// knows the claim by the number the claims software gave it.
func (o *office) payerOf(claim, payer string) string {
	if o.h.About(claim, payer) != nil {
		return claim
	}
	if f := o.byNo[claim]; f != nil {
		if n := f.numbers[payer]; n != "" {
			return n
		}
	}
	return claim
}

func (o *office) dispute(claim, payer string) {
	o.h.Dispute(o.payerOf(claim, payer), payer)
}

func (o *office) work(out *payments.Output) {
	for _, a := range out.Approvals {
		trip := o.trip(a.ClaimID)
		switch {
		case a.Status == "waiting" && o.once("approval", a.ApprovalID):
			o.touch(trip, "approved_"+a.Type)
			o.decisions = append(o.decisions, payments.Decision{ApprovalID: a.ApprovalID, Decision: "approve", Person: "Sample Manager", Date: o.day, AmountCents: a.AmountCents})
		}
	}
	for _, a := range out.State.Actions { // what a person has approved
		if a.Status == "approved" && a.Type == "refund" && o.once("refunded", a.ApprovalID) {
			if a.Party == "patient" {
				o.patientMoney[o.trip(a.ClaimID)] -= a.AmountCents
			} else {
				o.h.Refund(o.payerOf(a.ClaimID, a.Party), a.Party, a.AmountCents)
			}
		}
	}
	for _, a := range out.Appeals {
		switch a.Status {
		case "approved_to_send":
			if o.once("appeal", a.AppealID) {
				o.dispute(a.ClaimID, a.PayerID)
			}
		case "needs_evidence":
			if o.once("evidence", a.AppealID) {
				o.touch(o.trip(a.ClaimID), "found_papers_for_an_appeal")
				a := a
				o.after(9, func() { o.dispute(a.ClaimID, a.PayerID) })
			}
		}
	}
	for _, d := range out.Denials {
		f := o.byNo[d.ClaimID]
		switch d.Action {
		case "gather_records", "bill_facility", "person_review":
			if !o.once("denial", d.DenialID) {
				continue
			}
			o.touch(f.t.TripID, "worked_a_denial_"+d.Cause)
			d := d
			if d.Cause == "eligibility" && f.t.Has("old_coverage") && !f.settled["old_coverage"] {
				o.after(o.flaw(f, "old_coverage").Fix, func() { // the person finds the right plan
					o.settle(f, "old_coverage")
					c := f.t.Covers[0]
					o.addPaper(f, payments.Document{Kind: "eligibility", Date: o.day, PayerID: c.Payer.PayerID, MemberID: member(c.Member), From: fmt.Sprintf("%d-01-01", o.w.Year), To: fmt.Sprintf("%d-12-31", o.w.Year), Primary: true})
				})
				continue
			}
			o.after(7, func() { o.dispute(d.ClaimID, d.PayerID) })
		}
	}
	for _, c := range out.CorrectedClaims {
		if o.once("corrected", c.CorrectedClaimID) {
			o.corrected(c)
		}
	}
	for _, n := range out.NextPayerClaims {
		if o.once("next", n.NextPayerClaimID) {
			o.nextPayer(n)
		}
	}
	for _, m := range out.Missing {
		o.missing(m)
	}
	denied := map[string]bool{}
	for _, d := range out.Denials {
		denied[d.ClaimID+"|"+d.PayerID] = true
	}
	for _, t := range out.Takebacks {
		if t.Kind == "duplicate_recovered" || !o.once("takeback", t.TakebackID) || denied[t.ClaimID+"|"+t.PayerID] {
			continue // nothing to argue about, or it is already being worked as a denial
		}
		o.touch(o.trip(t.ClaimID), "argued_about_a_takeback")
		t := t
		o.after(7, func() { o.dispute(t.ClaimID, t.PayerID) })
	}
	for _, x := range out.Exceptions {
		if !o.once("exception", x.Code, x.Trace, x.ClaimID, x.ClaimRef, x.FileName) {
			continue
		}
		switch x.Code {
		case "file_damaged", "file_rejected":
			o.touches["asked_for_a_payment_file_again"]++
			parts := strings.Split(strings.TrimSuffix(x.FileName, ".835"), "_")
			o.h.AskFile(parts[len(parts)-1], "", 0)
		default:
			o.exceptions[x.Code]++
			if o.example[x.Code] == "" {
				o.example[x.Code] = x.ClaimID + " " + x.Trace + ": " + x.Why
			}
			o.touch(o.trip(x.ClaimID), "looked_into_an_exception")
			if x.Code == "bank_does_not_match" && x.AmountCents > 0 { // the deposit slip lists a check no file belongs to
				o.slip(x.Trace, out)
			}
		}
	}
	for _, s := range out.Statements {
		o.statement(s)
	}
	why := map[string]string{}
	for _, n := range out.NotBilled {
		if !n.Final && why[n.ClaimID] == "" {
			why[n.ClaimID] = n.Rule
		}
	}
	for _, c := range out.Claims {
		if c.Next != "person_review" {
			delete(o.seen, c.ClaimID)
			continue
		}
		if o.seen[c.ClaimID]++; o.seen[c.ClaimID] == 1 {
			o.review[why[c.ClaimID]]++
		}
		// Most of these settle by themselves when a deposit lands, so a sensible
		// person looks only at what is still there two weeks later.
		if o.seen[c.ClaimID] == 2 && o.once("review", c.ClaimID) {
			o.touch(o.trip(c.ClaimID), "decided_who_owes_the_rest")
		}
	}
}

// corrected sends a claim the payments software put right. The record is put
// right first, a person approves, and the claims software sends it.
func (o *office) corrected(c payments.CorrectedClaim) {
	f := o.byNo[c.ClaimID]
	if f == nil {
		return
	}
	o.touch(f.t.TripID, "approved_a_corrected_claim")
	why, err := o.correct(f, &c)
	if err != nil {
		why = err.Error()
	}
	if why == "" {
		return
	}
	k := "a corrected claim cannot be sent: " + plainReason(why)
	o.why[k]++
	if o.example[k] == "" {
		o.example[k] = f.t.TripID
	}
	o.touch(f.t.TripID, "typed_a_corrected_claim")
	place := -1
	for i, v := range f.t.Covers {
		if v.Payer.PayerID == c.PayerID {
			place = i
		}
	}
	if m := o.claim(c.ClaimID); m != nil {
		cov := append([]payments.Coverage{}, c.Claim.Coverages...)
		for i := range cov {
			if cov[i].PayerID == c.PayerID {
				cov[i].SubmittedOn = o.day
			}
		}
		m.Coverages, m.Lines, m.PickupZip = cov, c.Claim.Lines, c.Claim.PickupZip
	}
	if place < 0 {
		return
	}
	x := o.h.Truth(f.t, place, c.ClaimID, f.prior)
	x.Frequency, x.OriginalNo = c.Claim.FrequencyCode, c.Claim.OriginalPayerNo
	x.Lines, x.Total = nil, 0
	for _, l := range c.Claim.Lines {
		x.Lines = append(x.Lines, world.Line{Code: l.Code, Mods: l.Modifiers, Tenths: l.UnitsTenths, Charge: l.ChargeCents, ID: l.LineID})
		x.Total += l.ChargeCents
	}
	o.h.ByHand(x)
}

// correct hands a corrected claim to the claims software. why says what stood in the way.
func (o *office) correct(f *file, c *payments.CorrectedClaim) (why string, err error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	list, err := flow.ReadCorrections(bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	m, err := o.store(f)
	if err != nil {
		return "", err
	}
	if m.run.Store.Claims[c.ClaimID] == nil {
		return "The claim went out by hand, or to a later payer.", nil
	}
	for _, x := range f.t.Flaws { // the person who approves it reads the record again
		if x.Fix >= 0 {
			f.settled[x.Kind] = true
		}
	}
	f.in = nil
	t, err := o.given(f)
	if err != nil {
		return "", err
	}
	res, err := m.run.Correct(&engine.Batch{AsOf: engine.Date(o.day), TestData: true, WantEmergencyCodes: true, Agencies: []engine.Agency{o.agency}, Trips: []engine.Trip{*t}}, list, "Sample Approver")
	if err != nil {
		return "", err
	}
	if len(res.NotSent) > 0 {
		return res.NotSent[0].Reason, nil
	}
	f.sentOn = o.day
	other := ""
	if n := res.Sent; len(n) > 0 && n[0].SentAs != c.ClaimID { // another payer, so another number
		other = n[0].SentAs
		o.byNo[other] = f
		if f.numbers == nil {
			f.numbers = map[string]string{}
		}
		f.numbers[c.PayerID] = other
	}
	if k := o.claim(c.ClaimID); k != nil {
		cov := append([]payments.Coverage{}, c.Claim.Coverages...)
		for i := range cov {
			if cov[i].PayerID == c.PayerID {
				cov[i].SubmittedOn = o.day
				if other != "" {
					cov[i].ClaimNumbers = append(cov[i].ClaimNumbers, other)
				}
			}
		}
		k.Coverages, k.Lines, k.PickupZip = cov, c.Claim.Lines, c.Claim.PickupZip
	}
	return "", nil
}

// nextPayer turns the payments software's next claim into a trip the claims
// software can bill to the second or third payer.
func (o *office) nextPayer(n payments.NextPayerClaim) {
	f := o.byNo[n.ClaimID]
	if f == nil || n.Order-1 >= len(f.t.Covers) || f.t.Covers[n.Order-1].Payer.PayerID != n.PayerID {
		return
	}
	f.before, f.prior = nil, nil
	for _, p := range n.PriorPayers {
		a := world.Answered{Date: p.Date}
		f.prior = nil
		for _, l := range p.Lines {
			adjs, paid := []world.M{}, world.Paid{Paid: l.PaidCents}
			for _, x := range l.Adjustments {
				adjs = append(adjs, world.M{"group": x.Group, "reason": x.Reason, "amount_cents": x.AmountCents})
				paid.Adjs = append(paid.Adjs, world.Adj{Group: x.Group, Reason: x.Reason, Cents: x.AmountCents})
			}
			code := ""
			for _, m := range o.claim(n.ClaimID).Lines {
				if m.LineID == l.LineID {
					code = m.Code
				}
			}
			paid.Code = code
			f.prior = append(f.prior, paid)
			a.Lines = append(a.Lines, world.M{"hcpcs": code, "paid_cents": l.PaidCents, "adjustments": adjs})
		}
		f.before = append(f.before, a)
	}
	f.stage, f.state, f.since, f.in = n.Order-1, "waiting", o.day, nil
}

// sentNext notes that a later payer now has the claim.
func (o *office) sentNext(f *file) {
	p := f.t.Covers[f.stage].Payer.PayerID
	if f.numbers == nil {
		f.numbers = map[string]string{}
	}
	if f.lastClaim != nil && f.lastClaim.Payer.OfficeAllyID == o.w.Payer(p).ClearingID {
		f.numbers[p] = f.lastClaim.ClaimID
	}
	if c := o.claim(f.claimID); c != nil {
		for i := range c.Coverages {
			if c.Coverages[i].PayerID == p {
				c.Coverages[i].SubmittedOn = o.day
				if no := f.numbers[p]; no != "" && !slices.Contains(c.Coverages[i].ClaimNumbers, no) {
					c.Coverages[i].ClaimNumbers = append(c.Coverages[i].ClaimNumbers, no)
				}
			}
		}
	}
}

func (o *office) missing(m payments.MissingPayment) {
	switch m.Kind {
	case "no_answer", "line_not_answered":
		n := (m.DaysOld) / 45 // ask again every month and a half
		if !o.once("missing", m.ClaimID, m.PayerID, fmt.Sprint(n)) {
			return
		}
		f := o.byNo[m.ClaimID]
		claim := o.payerOf(m.ClaimID, m.PayerID)
		if r, err := o.askStatus(f, claim, m.PayerID); err != nil {
			o.problems["claim status: "+plainReason(err.Error())]++
		} else if r != nil {
			k := r.Status + ", so " + strings.ReplaceAll(r.Next, "_", " ")
			o.statuses[k]++
			if o.example["status "+k] == "" {
				o.example["status "+k] = f.t.TripID
			}
			switch {
			case r.Next == "wait":
				return
			case r.Next == "find_payment" && r.CheckNumber != "":
				if o.once("file of a payment", r.CheckNumber) {
					o.touches["asked_for_a_payment_file_again"]++
					o.h.AskFile(r.CheckNumber, "", 0)
				}
				return
			}
		}
		o.touch(f.t.TripID, "called_a_payer")
		said := o.h.Call(claim, m.PayerID)
		o.calls[m.Kind+", payer says "+said]++
		if o.example[m.Kind+", payer says "+said] == "" {
			o.example[m.Kind+", payer says "+said] = f.t.TripID + " " + m.PayerID + " " + o.day
		}
		if no := o.h.CheckFor(claim, m.PayerID); said == "answered" && no != "" && o.once("file of a payment", no) {
			o.touches["asked_for_a_payment_file_again"]++
			o.h.AskFile(no, "", 0)
		}
		if said == "unknown" && f.t.Key.Payable {
			for i, c := range f.t.Covers {
				if c.Payer.PayerID == m.PayerID && (i == 0 || len(f.prior) > 0) {
					o.touch(f.t.TripID, "claim_filed_by_hand")
					o.h.ByHand(o.h.Truth(f.t, i, claim, f.prior))
				}
			}
		}
	case "deposit_without_file":
		if o.once("money without a file", m.Reference, fmt.Sprint(m.AmountCents)) {
			o.touches["asked_for_a_payment_file_again"]++
			o.h.AskFile(m.Reference, m.PayerID, m.AmountCents)
			for _, d := range o.pay.Deposits {
				if d.DepositID == m.Reference {
					o.h.AskFile(d.Trace, m.PayerID, m.AmountCents)
				}
			}
		}
	case "file_without_deposit":
		if o.once("file without money", m.Reference) {
			o.touches["asked_the_bank_about_a_deposit"]++
		}
	}
}

// statement plays the patient who gets a bill.
func (o *office) statement(s payments.Statement) {
	f := o.byNo[s.ClaimID]
	if !o.once("statement", s.StatementID) {
		return
	}
	k := f.t.Key
	o.billed[k.TripID] = s.AmountCents
	pays := k.PatientPays
	if f.t.Added != "" && !f.settled["late_medicaid"] { // nobody could know yet, and one in eleven pays
		if pays = 0; f.t.PaysBeforeMedicaid() {
			pays = s.AmountCents
		}
	} else if s.AmountCents > k.PatientOwes-o.patientMoney[k.TripID] {
		o.mistake("patient_billed_too_much", k.TripID)
	}
	cents := s.AmountCents - o.paying[k.TripID]
	if pays == 0 || cents <= 0 {
		return
	}
	o.paying[k.TripID] += cents
	days := world.Roll(o.w.Seed, "patient pays", k.TripID, s.StatementID).Between(9, 70)
	o.after(days, func() {
		o.paying[k.TripID] -= cents
		o.patientMoney[k.TripID] += cents
		o.pay.PatientPayments = append(o.pay.PatientPayments, payments.PatientPayment{PatientPaymentID: fmt.Sprintf("PP-%s-%d", k.TripID, len(o.pay.PatientPayments)), ClaimID: s.ClaimID, Date: o.day, AmountCents: cents})
	})
}
