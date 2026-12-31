package payments_test

import (
	"fmt"
	"strings"
	"testing"

	"loadedmile/demo/payments"
)

// pair is a small world of one patient with a first and a second payer. The
// payment files are written out here by hand, so every number can be checked by eye.
//
// The claim is $1,000.00 for the base and $200.00 for 10 miles.
func pair(first, second payments.Payer) *payments.Input {
	first.PayerID, first.Name, first.RemitIDs = "ONE", "First Plan", []string{"1111111111"}
	second.PayerID, second.Name, second.RemitIDs = "TWO", "Second Plan", []string{"2222222222"}
	for _, p := range []*payments.Payer{&first, &second} {
		p.PayDays, p.AppealDays, p.FilingDays, p.CorrectionDays, p.TakebackDisputeDays = 30, 180, 365, 365, 60
	}
	return &payments.Input{
		AsOf:     "2026-06-30",
		Agencies: []payments.Agency{{AgencyID: "BAY", Name: "Bay EMS (sample)", PayeeIDs: []string{"1999999999"}}},
		Payers:   []payments.Payer{first, second},
		Patients: []payments.Patient{{PatientID: "P1", LastName: "SAMPLE", FirstName: "PAT", BirthDate: "1950-01-01", CoverageCheckedOn: "2026-06-30"}},
		Trips: []payments.Trip{{TripID: "T1", AgencyID: "BAY", PatientID: "P1", ServiceDate: "2026-01-10", OriginType: "R", DestinationType: "H", PickupZip: "10001", LoadedMilesTenth: 100, Emergency: true,
			Documents: []payments.Document{{DocumentID: "D1", Kind: "run_report", Date: "2026-01-10", LevelCode: "A0427", Supports: []string{"medical_necessity"}, Facts: []string{"Chest pain, 9 of 10"}},
				{DocumentID: "D2", Kind: "dispatch_record", Date: "2026-01-10", Facts: []string{"Chest pain"}}}}},
		Claims: []payments.Claim{{ClaimID: "C1", AgencyID: "BAY", PatientID: "P1", PickupZip: "10001",
			Coverages: []payments.Coverage{{PayerID: "ONE", MemberID: "M1", SubmittedOn: "2026-01-12"}, {PayerID: "TWO", MemberID: "M2"}},
			Lines:     []payments.ClaimLine{{LineID: "1", TripID: "T1", Code: "A0427", Modifiers: []string{"RH"}, UnitsTenths: 10, UnitChargeCents: 100000, ChargeCents: 100000}, {LineID: "2", TripID: "T1", Code: "A0425", Modifiers: []string{"RH"}, UnitsTenths: 100, UnitChargeCents: 2000, ChargeCents: 20000}}}},
		Approvers: []payments.Approver{{Person: "A. Manager", May: []string{"appeal", "refund", "write_off"}}},
	}
}

// said is one payer's answer: what it paid on each line, and the rest as
// "group-reason" to cents.
type said struct {
	payer, day, status, number, payerNo string
	base, miles                         int64
	baseWhy, milesWhy                   string // such as "CO-45:20000 PR-2:16000"
}

func usd(n int64) string {
	if n < 0 {
		return "-" + usd(-n)
	}
	return fmt.Sprintf("%d.%02d", n/100, n%100)
}

// answer adds one payment file with some answers, and the deposit behind it.
func answer(in *payments.Input, list ...said) {
	var b strings.Builder
	var sum int64
	for _, s := range list {
		sum += s.base + s.miles
	}
	x := list[0]
	n := len(in.Deposits) + 1
	trace := fmt.Sprintf("TR%06d", n)
	day := strings.ReplaceAll(x.day, "-", "")
	remit, member := "1111111111", "M1"
	if x.payer == "TWO" {
		remit, member = "2222222222", "M2"
	}
	how := "C*ACH"
	if sum == 0 {
		how = "C*NON"
	}
	paid := max(sum, 0)
	fmt.Fprintf(&b, "ISA*00*          *00*          *ZZ*PAYER          *ZZ*AGENCY         *%s*1200*^*00501*%09d*0*T*:~GS*HP*P*A*%s*1200*1*X*005010X221A1~ST*835*0001~", day[2:], n, day)
	fmt.Fprintf(&b, "BPR*I*%s*%s************%s~TRN*1*%s*%s~DTM*405*%s~N1*PR*PLAN*XV*%s~N1*PE*BAY EMS*XX*1999999999~", usd(paid), how, day, trace, remit, day, remit)
	segs := 6 // ST, BPR, TRN, DTM and both N1
	add := func(f string, a ...any) { fmt.Fprintf(&b, f+"~", a...); segs++ }
	for _, s := range list {
		sign := int64(1)
		if s.status == "22" {
			sign = -1
		}
		add("CLP*%s*%s*%s*%s*0*MB*%s", s.number, s.status, usd(sign*120000), usd(s.base+s.miles), s.payerNo)
		add("NM1*QC*1*SAMPLE*PAT****MI*%s", member)
		for i, l := range []struct {
			code   string
			charge int64
			paid   int64
			why    string
		}{{"A0427", 100000, s.base, s.baseWhy}, {"A0425", 20000, s.miles, s.milesWhy}} {
			add("SVC*HC:%s:RH*%s*%s**%s", l.code, usd(sign*l.charge), usd(l.paid), []string{"1", "10"}[i])
			add("DTM*472*20260110")
			for _, w := range strings.Fields(l.why) {
				var g, c string
				var cents int64
				if _, err := fmt.Sscanf(strings.NewReplacer("-", " ", ":", " ").Replace(w), "%s %s %d", &g, &c, &cents); err != nil {
					panic(err)
				}
				add("CAS*%s*%s*%s", g, c, usd(sign*cents))
			}
		}
	}
	if sum < 0 { // the payer keeps the rest from its next payment
		add("PLB*1999999999*20261231*FB:CARRY*%s", usd(sum))
	}
	fmt.Fprintf(&b, "SE*%d*0001~GE*1*1~IEA*1*%09d~", segs+1, n)
	in.PaymentFiles = append(in.PaymentFiles, payments.PaymentFile{FileName: fmt.Sprintf("f%d.835", n), Content: b.String()})
	in.Deposits = append(in.Deposits, payments.Deposit{DepositID: fmt.Sprintf("DEP%d", n), AgencyID: "BAY", Date: x.day, AmountCents: paid, Trace: trace})
}

func posted(t *testing.T, in *payments.Input) *payments.Output {
	t.Helper()
	o := run(t, in)
	for _, f := range o.Files {
		if f.Status != "posted" && f.Status != "nothing_new" {
			t.Fatalf("%s: %s %v", f.FileName, f.Status, f.Problems)
		}
	}
	for _, p := range o.Payments {
		if p.HeldCents != 0 || p.FileOffByCents != 0 || p.BankOffByCents != 0 {
			t.Fatalf("payment %s: %+v", p.Trace, p)
		}
	}
	return o
}

var plan, supplement = payments.Payer{Kind: "commercial", AcceptsReplacement: true}, payments.Payer{Kind: "supplement", AcceptsReplacement: true}

// The first payer's usual answer: $700.00 allowed on the base, $100.00 on the
// miles, and the patient's 20 percent.
var paidFirst = said{payer: "ONE", day: "2026-02-10", status: "1", number: "C1", payerNo: "ONE0000001", base: 56000, miles: 8000, baseWhy: "CO-45:30000 PR-2:14000", milesWhy: "CO-45:10000 PR-2:2000"}

// The second payer covers that share. It knows the claim as C1-B.
var paidSecond = said{payer: "TWO", day: "2026-03-10", status: "2", number: "C1-B", payerNo: "TWO0000001", base: 14000, miles: 2000, baseWhy: "OA-23:86000", milesWhy: "OA-23:18000"}

// undo takes an answer back whole.
func undo(s said, day string) said {
	s.day, s.status, s.base, s.miles = day, "22", -s.base, -s.miles
	return s
}

func refused(s said, day, why string) said {
	s.day, s.status, s.base, s.miles = day, "4", 0, 0
	s.baseWhy, s.milesWhy = why+":100000", why+":20000"
	return s
}

func TestSecondPayersOwnClaimNumber(t *testing.T) {
	in := pair(plan, supplement)
	in.Claims[0].Coverages[1].SubmittedOn = "2026-02-12"
	in.Claims[0].Coverages[1].ClaimNumbers = []string{"C1-B"}
	answer(in, paidFirst)
	answer(in, paidSecond)
	o := posted(t, in)
	if a := account(o, "C1"); a.PayerPaidCents != 80000 || a.Next != "done" {
		t.Errorf("%+v", a)
	}
	for _, p := range o.State.Postings {
		if want := map[string]string{"TWO": "C1-B"}[p.PayerID]; p.ClaimRef != want {
			t.Errorf("%s: claim_ref %q", p.PayerID, p.ClaimRef)
		}
	}

	// Even a different charge, which the last-resort match would refuse, finds
	// the claim. The line that does not fit is held, and it says which claim.
	in = pair(plan, supplement)
	in.Claims[0].Coverages[1].ClaimNumbers = []string{"C1-B"}
	answer(in, paidFirst)
	answer(in, paidSecond)
	in.PaymentFiles[1].Content = strings.ReplaceAll(in.PaymentFiles[1].Content, "SVC*HC:A0425:RH*200.00", "SVC*HC:A0425:RH*200.01")
	in.PaymentFiles[1].Content = strings.ReplaceAll(in.PaymentFiles[1].Content, "CLP*C1-B*2*1200.00", "CLP*C1-B*2*1200.01")
	in.PaymentFiles[1].Content = strings.ReplaceAll(in.PaymentFiles[1].Content, "CAS*OA*23*180.00", "CAS*OA*23*180.01")
	o = run(t, in)
	if a := account(o, "C1"); a.PayerPaidCents != 64000+14000 {
		t.Errorf("%+v", a)
	}
	if h := o.Payments[1].Held; len(h) != 1 || h[0].ClaimID != "C1" {
		t.Errorf("held: %+v", h)
	}
}

func TestTakebackUnderTheSecondPayersNumber(t *testing.T) {
	for _, told := range []bool{true, false} { // with and without the number in the input
		in := pair(plan, supplement)
		in.Claims[0].Coverages[1].SubmittedOn = "2026-02-12"
		if told {
			in.Claims[0].Coverages[1].ClaimNumbers = []string{"C1-B"}
		}
		answer(in, paidFirst)
		answer(in, paidSecond)
		answer(in, undo(paidSecond, "2026-04-14"), refused(paidSecond, "2026-04-14", "CO-50"))
		o := posted(t, in)
		a := account(o, "C1")
		if a.PayerPaidCents != 64000 || a.OpenDeniedCents != 16000 || a.Next != "work_denial" {
			t.Errorf("told %v: %+v", told, a)
		}
		if len(o.Denials) != 1 || o.Denials[0].PayerID != "TWO" || o.Denials[0].Action != "appeal" {
			t.Errorf("told %v: denials %+v", told, o.Denials)
		}
		if len(o.Takebacks) != 1 || o.Takebacks[0].AmountCents != 16000 {
			t.Errorf("told %v: takebacks %+v", told, o.Takebacks)
		}
	}
}

// The same three answers in three runs, so the learned number has to come back
// from the state, and in one more run that sends every file again.
func TestLearnedNumberSurvivesInTheState(t *testing.T) {
	in := pair(plan, supplement)
	in.Claims[0].Coverages[1].SubmittedOn = "2026-02-12"
	answer(in, paidFirst)
	answer(in, paidSecond)
	back := undo(paidSecond, "2026-04-14")
	back.payerNo = "TWO0000099" // a new number for the takeback, so only claim_ref can find it
	answer(in, back, refused(paidSecond, "2026-04-14", "CO-50"))
	files := in.PaymentFiles
	var o *payments.Output
	for _, f := range files {
		in.PaymentFiles = []payments.PaymentFile{f}
		o = posted(t, in)
		in.State = o.State
	}
	if a := account(o, "C1"); a.PayerPaidCents != 64000 || a.Next != "work_denial" {
		t.Errorf("%+v", a)
	}
	in.PaymentFiles = files
	o = posted(t, in)
	for _, f := range o.Files {
		if f.NewLines != 0 {
			t.Errorf("%s posted again", f.FileName)
		}
	}
}

// The second payer takes its payment back and pays another amount. It is owed
// nothing, so no refund may be proposed.
func TestCorrectedSecondPaymentIsNoRefund(t *testing.T) {
	in := pair(plan, supplement)
	in.Claims[0].Coverages[1].SubmittedOn = "2026-02-12"
	answer(in, paidFirst)
	low := paidSecond
	low.base, low.baseWhy = 10000, "OA-23:86000 CO-45:4000"
	answer(in, low)
	fixed := paidSecond
	fixed.day = "2026-04-14"
	answer(in, undo(low, "2026-04-14"), fixed)
	o := posted(t, in)
	if a := account(o, "C1"); a.PayerPaidCents != 80000 || a.PayerCreditCents != 0 || a.Next != "done" {
		t.Errorf("%+v", a)
	}
	if len(o.Credits)+len(o.Approvals) != 0 {
		t.Errorf("credits %+v approvals %+v", o.Credits, o.Approvals)
	}
}

// While a takeback on the claim could not be placed, the second payment may be
// the one it takes back. Nobody is offered a refund yet.
func TestNoRefundWhileATakebackIsHeld(t *testing.T) {
	in := pair(plan, supplement)
	in.Claims[0].Coverages[1].SubmittedOn = "2026-02-12"
	answer(in, paidFirst)
	answer(in, paidSecond)
	odd := undo(paidSecond, "2026-04-14")
	odd.base, odd.baseWhy = -13900, "OA-23:86100" // not the payment it says it takes back
	again := paidSecond
	again.day = "2026-04-14"
	answer(in, odd, again)
	o := run(t, in)
	if len(o.Credits) != 1 || o.Credits[0].Status != "waiting_on_payer" {
		t.Errorf("credits %+v", o.Credits)
	}
	if p := approval(o, "C1", "refund"); p != nil {
		t.Errorf("a refund was proposed: %+v", p)
	}
}

func TestDenialAfterTheSecondPayerPaid(t *testing.T) {
	in := pair(plan, supplement)
	in.Claims[0].Coverages[1].SubmittedOn = "2026-02-12"
	answer(in, paidFirst)
	answer(in, paidSecond)
	answer(in, undo(paidFirst, "2026-04-14"), refused(paidFirst, "2026-04-14", "CO-50"))
	o := posted(t, in)
	a := account(o, "C1")
	// Charge 1,200.00. The second payer's 160.00 is in hand. The rest is denied.
	if a.PayerPaidCents != 16000 || a.OpenDeniedCents != 104000 || a.ContractualCents != 0 || a.Next != "work_denial" {
		t.Errorf("%+v", a)
	}
	if len(o.Denials) != 1 || o.Denials[0].PayerID != "ONE" || o.Denials[0].Action != "appeal" || o.Denials[0].Date != "2026-04-14" {
		t.Fatalf("denials %+v", o.Denials)
	}
	if len(o.NextPayerClaims) != 0 || len(o.Statements) != 0 {
		t.Error("nobody may be billed while the denial is open")
	}

	// A person approves the appeal and wins it: the same payment again.
	decide := func(o *payments.Output, kind string) {
		p := approval(o, "C1", kind)
		if p == nil {
			t.Fatalf("no %s to approve", kind)
		}
		in.State, in.PaymentFiles = o.State, nil
		in.Decisions = []payments.Decision{{ApprovalID: p.ApprovalID, Decision: "approve", Person: "A. Manager", Date: in.AsOf, AmountCents: p.AmountCents}}
	}
	decide(o, "appeal")
	won := paidFirst
	won.day = "2026-06-10"
	answer(in, won)
	if a := account(posted(t, in), "C1"); a.PayerPaidCents != 80000 || a.OpenDeniedCents != 0 || a.Next != "done" {
		t.Errorf("after the appeal: %+v", a)
	}
}

func TestDenialGivenUpAfterTheSecondPayerPaid(t *testing.T) {
	in := pair(plan, supplement)
	in.Claims[0].Coverages[1].SubmittedOn = "2026-02-12"
	in.Trips[0].Documents[0].Contradicts, in.Trips[0].Documents[0].Supports = []string{"medical_necessity"}, nil
	answer(in, paidFirst)
	answer(in, paidSecond)
	answer(in, undo(paidFirst, "2026-04-14"), refused(paidFirst, "2026-04-14", "CO-50"))
	o := posted(t, in)
	p := approval(o, "C1", "write_off")
	if p == nil || p.AmountCents != 104000 {
		t.Fatalf("write-off %+v", p)
	}
	in.State, in.PaymentFiles = o.State, nil
	in.Decisions = []payments.Decision{{ApprovalID: p.ApprovalID, Decision: "approve", Person: "A. Manager", Date: in.AsOf, AmountCents: p.AmountCents}}
	o = run(t, in)
	if a := account(o, "C1"); a.WrittenOffCents != 104000 || a.Next != "done" {
		t.Errorf("%+v", a)
	}
	if !flagged(o, "later_payer_out_of_date") {
		t.Error("nobody is told that the second payer paid on a claim the first one refused")
	}
}

func flagged(o *payments.Output, code string) bool {
	for _, x := range o.Exceptions {
		if x.Code == code {
			return true
		}
	}
	return false
}

// The first payer pays the base, denies the miles, and passes the claim on. The
// second looks only at the patient's share. The miles stay denied by the first.
func TestPartDeniedAndPassedOn(t *testing.T) {
	first := paidFirst
	first.status, first.miles, first.milesWhy = "19", 0, "CO-50:20000"
	second := paidSecond
	second.miles, second.milesWhy = 0, "OA-23:20000"
	in := pair(plan, supplement)
	answer(in, first)
	answer(in, second)
	o := posted(t, in)
	if a := account(o, "C1"); a.OpenDeniedCents != 20000 || a.ContractualCents != 30000 || a.Next != "work_denial" {
		t.Errorf("%+v", a)
	}
	if len(o.Denials) != 1 || o.Denials[0].PayerID != "ONE" || len(o.Denials[0].LineIDs) != 1 || o.Denials[0].LineIDs[0] != "2" {
		t.Errorf("denials %+v", o.Denials)
	}

	// When the second payer pays the miles itself, nothing is left to argue about.
	second.miles, second.milesWhy = 9000, "CO-45:11000"
	in = pair(plan, supplement)
	answer(in, first)
	answer(in, second)
	o = posted(t, in)
	if a := account(o, "C1"); a.OpenDeniedCents != 0 || a.ContractualCents != 41000 || a.Next != "done" {
		t.Errorf("%+v", a)
	}

	// When it denies them too, its own denial is the one to work.
	second.miles, second.milesWhy = 0, "CO-96:20000"
	in = pair(plan, supplement)
	answer(in, first)
	answer(in, second)
	o = posted(t, in)
	if len(o.Denials) != 1 || o.Denials[0].PayerID != "TWO" || account(o, "C1").OpenDeniedCents != 20000 {
		t.Errorf("denials %+v", o.Denials)
	}
}

// The first payer pays more after an appeal, which changes the patient's share.
// The second payer has to answer again on the new numbers.
func TestSecondPayerIsBilledAgain(t *testing.T) {
	more := paidFirst
	more.day, more.base, more.baseWhy = "2026-04-14", 64000, "CO-45:20000 PR-2:16000"
	setup := func(second payments.Payer) *payments.Input {
		in := pair(plan, second)
		in.Claims[0].Coverages[1].SubmittedOn = "2026-02-12"
		answer(in, paidFirst)
		answer(in, paidSecond)
		answer(in, undo(paidFirst, "2026-04-14"), more)
		return in
	}
	in := setup(supplement)
	o := posted(t, in)
	if len(o.NextPayerClaims) != 1 {
		t.Fatalf("next claims %+v", o.NextPayerClaims)
	}
	// The share is now 160.00 and 20.00. The second payer paid 160.00 of it.
	n := o.NextPayerClaims[0]
	if n.Submission != "replacement" || n.OriginalPayerNo != "TWO0000001" || n.RemainingCents != 18000 || len(n.PriorPayers) != 1 || n.PriorPayers[0].PaidCents != 72000 {
		t.Errorf("%+v", n)
	}
	if a := account(o, "C1"); a.OpenPatientCents != 2000 || a.Next != "bill_next_payer" || len(o.Statements) != 0 {
		t.Errorf("%+v", a)
	}
	if len(o.Underpayments) != 0 {
		t.Error("the second payer paid what it owed on the numbers it had")
	}

	// Sent again: wait, and after its usual time call it.
	in.Claims[0].Coverages[1].SubmittedOn = "2026-04-20"
	in.AsOf = "2026-05-01"
	o = posted(t, in)
	if a := account(o, "C1"); a.Next != "wait_for_payer" || len(o.NextPayerClaims)+len(o.Missing) != 0 {
		t.Errorf("%+v, missing %+v", a, o.Missing)
	}
	in.AsOf = "2026-06-30"
	if o = posted(t, in); len(o.Missing) != 1 || o.Missing[0].PayerID != "TWO" || o.Missing[0].AmountCents != 2000 || o.Missing[0].DaysOld != 71 {
		t.Errorf("missing %+v", o.Missing)
	}

	// It answers, and the claim is settled.
	fixed := paidSecond
	fixed.day, fixed.base, fixed.baseWhy = "2026-05-12", 16000, "OA-23:84000"
	answer(in, undo(paidSecond, "2026-05-12"), fixed)
	if a := account(posted(t, in), "C1"); a.PayerPaidCents != 90000 || a.Next != "done" {
		t.Errorf("%+v", a)
	}

	// A plan that takes no replacement claim needs a call.
	o = posted(t, setup(payments.Payer{Kind: "supplement"}))
	if a := account(o, "C1"); len(o.NextPayerClaims) != 0 || !flagged(o, "later_payer_out_of_date") || a.Next != "person_review" {
		t.Errorf("%+v", a)
	}

	// The first payer says it passed the new numbers on, so we do not.
	in = setup(supplement)
	in.PaymentFiles[2].Content = strings.Replace(in.PaymentFiles[2].Content, "CLP*C1*1*", "CLP*C1*19*", 1)
	if o = posted(t, in); len(o.NextPayerClaims) != 0 || account(o, "C1").Next != "wait_for_payer" {
		t.Errorf("next claims %+v", o.NextPayerClaims)
	}
}

// The first payer now pays more and leaves the patient less, so the second has
// paid too much. It is asked to answer again before any refund is offered.
func TestSecondPayerPaidTooMuch(t *testing.T) {
	more := paidFirst
	more.day, more.base, more.baseWhy = "2026-04-14", 65000, "CO-45:30000 PR-2:5000"
	in := pair(plan, supplement)
	in.Claims[0].Coverages[1].SubmittedOn = "2026-02-12"
	answer(in, paidFirst)
	answer(in, paidSecond)
	answer(in, undo(paidFirst, "2026-04-14"), more)
	o := posted(t, in)
	if len(o.Credits) != 1 || o.Credits[0].Owner != "TWO" || o.Credits[0].AmountCents != 9000 || o.Credits[0].Status != "waiting_on_payer" || approval(o, "C1", "refund") != nil {
		t.Errorf("credits %+v", o.Credits)
	}
	if len(o.NextPayerClaims) != 1 || o.NextPayerClaims[0].RemainingCents != 7000 {
		t.Errorf("next claims %+v", o.NextPayerClaims)
	}
	// It was told and stayed silent past its usual time. Now a person may refund it.
	in.Claims[0].Coverages[1].SubmittedOn = "2026-04-20"
	o = posted(t, in)
	if p := approval(o, "C1", "refund"); p == nil || p.Party != "TWO" || p.AmountCents != 9000 {
		t.Errorf("refund %+v", p)
	}
}

// The same new payment with the same patient's share changes nothing for a plan
// that pays the share. Medicaid also looks at what was paid.
func TestWhoCaresThatTheFirstPaymentChanged(t *testing.T) {
	short := paidFirst
	short.base, short.baseWhy = 50000, "CO-45:36000 PR-2:14000"
	full := paidFirst
	full.day = "2026-04-14"
	for kind, want := range map[string]int{"supplement": 0, "medicaid": 1} {
		in := pair(plan, payments.Payer{Kind: kind, AcceptsReplacement: true})
		in.Claims[0].Coverages[1].SubmittedOn = "2026-02-12"
		answer(in, short)
		answer(in, paidSecond)
		answer(in, undo(short, "2026-04-14"), full)
		if o := posted(t, in); len(o.NextPayerClaims) != want {
			t.Errorf("%s: %d claims to send again", kind, len(o.NextPayerClaims))
		}
	}
}

// The first payment is short by contract. The next payer waits while that is
// argued about, but not for ever and never past its own deadline.
func TestNextPayerWaitsForADispute(t *testing.T) {
	first := plan
	first.Contracts = []payments.Contract{{ContractID: "K1", From: "2026-01-01", Method: "fee_schedule", RatesCents: map[string]int64{"A0427": 80000, "A0425": 1000}, CoinsuranceBps: 2000}}
	in := pair(first, supplement)
	answer(in, paidFirst) // the contract gives 800.00 for the base, not 700.00
	next := func(day string) (int, string) {
		in.AsOf = day
		o := posted(t, in)
		if len(o.Underpayments) != 1 {
			t.Fatalf("underpayments %+v", o.Underpayments)
		}
		return len(o.NextPayerClaims), account(o, "C1").Next
	}
	if n, next := next("2026-02-20"); n != 0 || next != "wait_for_payer" {
		t.Error("billed the second payer in the middle of a dispute", n, next)
	}
	if n, _ := next("2026-04-20"); n != 1 {
		t.Error("still waiting after 60 days")
	}
	in.Payers[1].FilingDays = 45 // due 2026-03-27, so it goes out from 2026-02-25
	if n, _ := next("2026-02-24"); n != 0 {
		t.Error("did not wait")
	}
	if n, _ := next("2026-02-25"); n != 1 {
		t.Error("the next payer's deadline is near, and the claim still waits")
	}
}

func TestAuthorizationNobodyNeeded(t *testing.T) {
	yes, no := true, false
	setup := func(rule *bool, docs ...payments.Document) payments.Denial {
		first := plan
		first.Contracts = []payments.Contract{{ContractID: "K1", From: "2026-01-01", Method: "percent_of_charge", PercentBps: 7000, Authorization: rule}}
		in := pair(first, supplement)
		in.Trips[0].Emergency = false
		in.Trips[0].Documents = append(in.Trips[0].Documents, docs...)
		answer(in, refused(paidFirst, "2026-02-10", "CO-197"))
		o := posted(t, in)
		if len(o.Denials) != 1 {
			t.Fatalf("denials %+v", o.Denials)
		}
		if o.Denials[0].Action == "appeal" && (len(o.Appeals) != 1 || o.Appeals[0].Letter == "" || len(o.Appeals[0].Evidence) == 0) {
			t.Errorf("appeal %+v", o.Appeals)
		}
		if gave := approval(o, "C1", "write_off") != nil; gave != (o.Denials[0].Action == "write_off_review") {
			t.Errorf("%s with a write-off %v", o.Denials[0].Action, gave)
		}
		return o.Denials[0]
	}
	paper := payments.Document{DocumentID: "D9", Kind: "authorization_not_needed", Date: "2026-02-20", PayerID: "ONE", Reference: "Call 5511", Facts: []string{"The plan's agent said ground transport needs none"}}
	other := paper
	other.PayerID = "TWO"
	for name, c := range map[string]struct {
		got  payments.Denial
		want string
	}{
		"nothing on file":              {setup(nil), "person_review"},
		"the contract wants one":       {setup(&yes), "write_off_review"},
		"the contract wants none":      {setup(&no), "appeal"},
		"a paper says none was needed": {setup(nil, paper), "appeal"},
		"a paper beats the contract":   {setup(&yes, paper), "appeal"},
		"another payer's paper":        {setup(&yes, other), "write_off_review"},
	} {
		if c.got.Action != c.want {
			t.Errorf("%s: %s (%s)", name, c.got.Action, c.got.Why)
		}
	}
}

func TestRuralMiles(t *testing.T) {
	first := payments.Payer{Kind: "medicare"}
	first.Contracts = []payments.Contract{{ContractID: "K1", From: "2026-01-01", Method: "fee_schedule", RatesCents: map[string]int64{"A0427": 70000, "A0425": 900}, CoinsuranceBps: 2000,
		Areas: []payments.Area{{Zips: []string{"10001"}, RatesCents: map[string]int64{"A0425": 942}, FirstMilesTenth: 170, FirstMileCents: 1413}}}}
	try := func(miles, allowed int64, zip string) *payments.Output {
		in := pair(first, supplement)
		in.Trips[0].LoadedMilesTenth, in.Trips[0].PickupZip = miles, zip
		l := &in.Claims[0].Lines[1]
		l.UnitsTenths, l.UnitChargeCents, l.ChargeCents = miles, 2000, miles*200
		x := paidFirst
		share := (allowed*2000 + 5000) / 10000
		x.miles, x.milesWhy = allowed-share, fmt.Sprintf("CO-45:%d PR-2:%d", l.ChargeCents-allowed, share)
		answer(in, x)
		f := &in.PaymentFiles[0].Content
		*f = strings.ReplaceAll(*f, "RH*200.00*", "RH*"+usd(l.ChargeCents)+"*")
		*f = strings.ReplaceAll(*f, "*1200.00*", "*"+usd(100000+l.ChargeCents)+"*")
		return posted(t, in)
	}
	for _, c := range []struct {
		miles, allowed int64
		zip            string
		odd            string // the exception, or "short"
	}{
		{100, 14130, "10001-2222", ""},      // 10 miles at 14.13
		{170, 24021, "10001", ""},           // exactly 17
		{255, 24021 + 8007, "10001", ""},    // 17 at 14.13, then 8.5 at 9.42
		{255, 25 * 942, "10001", "short"},   // the plain rural price for all of them is too little
		{100, 9000, "10009", ""},            // another ZIP code keeps the contract's price
		{100, 14130, "10009", "paid_above"}, // and there the rural price is too much
	} {
		o := try(c.miles, c.allowed, c.zip)
		if short := len(o.Underpayments) > 0; short != (c.odd == "short") {
			t.Errorf("%+v: %+v", c, o.Underpayments)
		}
		if above := flagged(o, "paid_above_contract"); above != (c.odd == "paid_above") {
			t.Errorf("%+v: %+v", c, o.Exceptions)
		}
	}
}

func TestWaitingForTheDeposit(t *testing.T) {
	in, c := scene(t, "no-deposit")
	if a := account(run(t, in), c[0]); a.Next != "wait_for_deposit" || a.OpenPatientCents == 0 {
		t.Errorf("%+v", a)
	}
	in, c = scene(t, "one-cent-short") // the bank and the payer disagree, so a person looks
	if a := account(run(t, in), c[0]); a.Next != "person_review" {
		t.Errorf("%+v", a)
	}
	in, c = scene(t, "no-deposit")
	patientOf(in, c[0]).Deceased = true // a person has something to decide already
	if a := account(run(t, in), c[0]); a.Next != "person_review" {
		t.Errorf("%+v", a)
	}
}

// Two trips on one day cost the same. The payer lost both numbers, and the route
// tells them apart.
func TestSameDaySameChargeOtherRoute(t *testing.T) {
	in := pair(plan, supplement)
	t2, c2 := in.Trips[0], in.Claims[0]
	t2.TripID, t2.OriginType, t2.DestinationType, t2.Documents = "T2", "H", "R", nil
	c2.ClaimID = "C2"
	c2.Coverages = append([]payments.Coverage{}, c2.Coverages...)
	c2.Lines = append([]payments.ClaimLine{}, c2.Lines...)
	for i := range c2.Lines {
		c2.Lines[i].TripID, c2.Lines[i].Modifiers = "T2", []string{"HR"}
	}
	in.Trips, in.Claims = append(in.Trips, t2), append(in.Claims, c2)
	x := paidFirst
	x.number = "0"
	answer(in, x)
	if a := account(posted(t, in), "C1"); a.PayerPaidCents != 64000 {
		t.Errorf("%+v", a)
	}
	// Without a route in the answer, only one of them was ever sent.
	in.PaymentFiles[0].Content = strings.ReplaceAll(in.PaymentFiles[0].Content, ":RH*", "*")
	in.Claims[1].Coverages[0].SubmittedOn = ""
	if a := account(posted(t, in), "C1"); a.PayerPaidCents != 64000 {
		t.Errorf("%+v", a)
	}
	in.Claims[1].Coverages[0].SubmittedOn = "2026-01-12"
	if o := run(t, in); len(o.Payments[0].Held) != 1 || o.Payments[0].Held[0].Code != "several_claims" {
		t.Errorf("held %+v", o.Payments[0].Held)
	}
}

func TestClaimNumbersAreChecked(t *testing.T) {
	in := pair(plan, supplement)
	c2 := in.Claims[0]
	c2.ClaimID = "C2"
	in.Claims = append(in.Claims, c2)
	for name, set := range map[string][2][]string{"on two claims": {{"X"}, {"X"}}, "another claim's id": {{"C2"}, nil}, "empty": {{""}, nil}} {
		for i := range in.Claims {
			in.Claims[i].Coverages = []payments.Coverage{{PayerID: "ONE", MemberID: "M1"}, {PayerID: "TWO", MemberID: "M2", ClaimNumbers: set[i]}}
		}
		if _, err := payments.Run(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A rulebook prices this 10-mile trip at $133.44. One price per mile, $13.38,
// would make it $133.80 and accuse a payer that paid right.
func TestExactPriceOfALine(t *testing.T) {
	first := payments.Payer{Kind: "medicare"}
	first.Contracts = []payments.Contract{{ContractID: "K1", From: "2026-01-01", Method: "fee_schedule", RatesCents: map[string]int64{"A0427": 70000, "A0425": 1338}, CoinsuranceBps: 2000}}
	try := func(allowed int64, exact map[string]int64) *payments.Output {
		in := pair(first, supplement)
		in.Claims[0].Coverages[0].AllowedCents = exact
		x := paidFirst
		share := (allowed*2000 + 5000) / 10000
		x.miles, x.milesWhy = allowed-share, fmt.Sprintf("CO-45:%d PR-2:%d", 20000-allowed, share)
		answer(in, x)
		return posted(t, in)
	}
	price := map[string]int64{"2": 13344}
	for _, c := range []struct {
		name    string
		allowed int64
		exact   map[string]int64
		odd     string
	}{
		{"paid right, no exact price", 13344, nil, "short"}, // the false alarm this field is for
		{"paid right", 13344, price, ""},
		{"36 cents short", 13308, price, "short"},
		{"36 cents over", 13380, price, "paid_above"},
	} {
		o := try(c.allowed, c.exact)
		if short := len(o.Underpayments) > 0; short != (c.odd == "short") {
			t.Errorf("%s: %+v", c.name, o.Underpayments)
		}
		if above := flagged(o, "paid_above_contract"); above != (c.odd == "paid_above") {
			t.Errorf("%s: %+v", c.name, o.Exceptions)
		}
	}
	for name, exact := range map[string]map[string]int64{"a line that is not there": {"9": 100}, "below zero": {"2": -1}} {
		in := pair(first, supplement)
		in.Claims[0].Coverages[0].AllowedCents = exact
		if err := in.Validate(); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
}

// A claim went to a plan that had ended. The right plan gets it on a claim of its
// own with a new number, and the old plan stays on the list or leaves it.
func TestRightPlanAfterTheWrongOne(t *testing.T) {
	for _, keep := range []bool{true, false} {
		in := pair(payments.Payer{Kind: "commercial"}, payments.Payer{Kind: "commercial"})
		two := in.Claims[0].Coverages[1]
		in.Claims[0].Coverages = in.Claims[0].Coverages[:1]
		answer(in, said{payer: "ONE", day: "2026-02-01", status: "4", number: "C1", payerNo: "PLAN001", baseWhy: "CO-27:100000", milesWhy: "CO-27:20000"})
		o := posted(t, in)
		if len(o.Denials) != 1 || o.Denials[0].Cause != "eligibility" {
			t.Fatalf("%+v", o.Denials)
		}
		two.SubmittedOn, two.ClaimNumbers = "2026-02-03", []string{"C1-B"}
		list := []payments.Coverage{two}
		if keep {
			list = append(list, in.Claims[0].Coverages[0])
		}
		in.Claims[0].Coverages, in.State, in.PaymentFiles = list, o.State, nil
		answer(in, said{payer: "TWO", day: "2026-03-01", status: "1", number: "C1-B", payerNo: "OTHER01", base: 80000, miles: 16000, baseWhy: "CO-45:20000", milesWhy: "CO-45:4000"})
		o = posted(t, in)
		a := account(o, "C1")
		if a.PayerPaidCents != 96000 || a.OpenDeniedCents != 0 || a.OpenPayerCents != 0 || a.Next != "done" || len(o.Approvals) != 0 {
			t.Errorf("old plan kept %v: %+v; denials %+v; approvals %+v; exceptions %+v", keep, a, o.Denials, o.Approvals, o.Exceptions)
		}
	}
}
