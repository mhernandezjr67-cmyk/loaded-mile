package payments_test

import (
	"fmt"
	"strings"
	"testing"

	"loadedmile/demo/payments"
)

// remit writes a payment file with one claim on one line.
func remit(payer, trace, day, ref, status, payerNo, last, member, trip string, charge, paid int64, cas ...string) payments.PaymentFile {
	d := func(s string) string { return strings.ReplaceAll(s, "-", "") }
	usd := func(n int64) string {
		if n < 0 {
			return "-" + dollar(-n)
		}
		return dollar(n)
	}
	s := []string{
		"ISA*00*          *00*          *ZZ*SAMPLEPAYER    *ZZ*LOADEDMILE     *261228*0900*^*00501*000000001*0*T*:",
		"GS*HP*SAMPLEPAYER*LOADEDMILE*20261228*0900*1*X*005010X221A1", "ST*835*0001",
		fmt.Sprintf("BPR*I*%s*C*ACH*CCP*01*999999999*DA*000000001*%s**01*999999999*DA*000000002*%s", usd(max(paid, 0)), payer, d(day)),
		fmt.Sprintf("TRN*1*%s*%s", trace, payer), "N1*PR*SAMPLE", "N3*1 PLAZA", "N4*HOUSTON*TX*77000", "N1*PE*SAMPLE EMS*XX*1999999901", "LX*1",
		fmt.Sprintf("CLP*%s*%s*%s*%s**MB*%s*41*1", ref, status, usd(charge), usd(paid), payerNo),
		fmt.Sprintf("NM1*QC*1*%s*ADA****MI*%s", last, member), "DTM*232*" + d(trip),
		fmt.Sprintf("SVC*HC:A0429:RH*%s*%s**1", usd(charge), usd(paid)), "DTM*472*" + d(trip),
	}
	s = append(s, cas...)
	if paid < 0 { // a file that only takes money back carries the debt forward
		s = append(s, fmt.Sprintf("PLB*1999999901*20261231*FB:%s*%s", trace, usd(paid)))
	}
	s = append(s, fmt.Sprintf("SE*%d*0001", len(s)-1), "GE*1*1", "IEA*1*000000001")
	return payments.PaymentFile{FileName: trace + ".835", Content: strings.Join(s, "~") + "~"}
}

// twoPayers is one $1,000 trip with Medicare first and Texas Medicaid second.
func twoPayers() *payments.Input {
	in := &payments.Input{AsOf: "2026-12-30",
		Agencies: []payments.Agency{{AgencyID: "BAY", Name: "Bayline EMS (sample)", PayeeIDs: []string{"1999999901"}}},
		Payers: []payments.Payer{
			{PayerID: "MCR", Name: "Medicare", Kind: "medicare", RemitIDs: []string{"1900000001"}, PayDays: 30, AppealDays: 120, FilingDays: 365, TakebackDisputeDays: 41},
			{PayerID: "MCD", Name: "Texas Medicaid", Kind: "medicaid", RemitIDs: []string{"1900000002"}, PayDays: 45, AppealDays: 120, FilingDays: 95}},
		Patients: []payments.Patient{{PatientID: "P1", LastName: "ALDERMAN", FirstName: "ADA", BirthDate: "1950-01-01", CoverageCheckedOn: "2026-12-30"}},
		Trips: []payments.Trip{{TripID: "T1", AgencyID: "BAY", PatientID: "P1", ServiceDate: "2026-09-01", OriginType: "R", DestinationType: "H", PickupZip: "77034", LoadedMilesTenth: 50, Emergency: true,
			Documents: []payments.Document{
				{DocumentID: "D1", Kind: "run_report", Date: "2026-09-01", LevelCode: "A0429", Supports: []string{"medical_necessity"}, Facts: []string{"Could not sit up"}},
				{DocumentID: "D2", Kind: "dispatch_record", Date: "2026-09-01"}}}},
		Claims: []payments.Claim{{ClaimID: "C1", AgencyID: "BAY", PatientID: "P1", PickupZip: "77034",
			Coverages: []payments.Coverage{{PayerID: "MCR", MemberID: "1EG4", SubmittedOn: "2026-09-03"}, {PayerID: "MCD", MemberID: "900", SubmittedOn: "2026-10-01"}},
			Lines:     []payments.ClaimLine{{LineID: "1", TripID: "T1", Code: "A0429", Modifiers: []string{"RH"}, UnitsTenths: 10, UnitChargeCents: 100000, ChargeCents: 100000}}}},
		PatientPayments: []payments.PatientPayment{}, Approvers: []payments.Approver{{Person: "D. Biller", May: []string{"appeal", "refund", "write_off"}}},
	}
	in.PaymentFiles = []payments.PaymentFile{
		remit("1900000001", "M1", "2026-09-20", "C1", "1", "MCRNO1", "ALDERMAN", "1EG4", "2026-09-01", 100000, 40000, "CAS*CO*45*500", "CAS*PR*2*100"),
	}
	return in
}

// The second payer writes its own number, X9, on everything.
func second(trace, day, status string, charge, paid int64, cas ...string) payments.PaymentFile {
	return remit("1900000002", trace, day, "X9", status, "MCDNO7", "ALDERMAN", "900", "2026-09-01", charge, paid, cas...)
}

func banked(in *payments.Input) {
	in.Deposits = nil
	for _, d := range []struct {
		trace string
		cents int64
	}{{"M1", 40000}, {"S1", 8000}, {"S3", 5000}} {
		in.Deposits = append(in.Deposits, payments.Deposit{DepositID: "DEP" + d.trace, AgencyID: "BAY", Date: "2026-12-28", AmountCents: d.cents, Trace: d.trace})
	}
}

// A takeback under the payer's own number must reach the claim, and the
// corrected payment after it must not look like a second payment.
func TestSecondPayerTakesMoneyBackUnderItsOwnNumber(t *testing.T) {
	in := twoPayers()
	in.PaymentFiles = append(in.PaymentFiles,
		second("S1", "2026-10-20", "2", 100000, 8000, "CAS*OA*23*900", "CAS*CO*45*20"),
		second("S2", "2026-11-20", "22", -100000, -8000, "CAS*OA*23*-900", "CAS*CO*45*-20"),
		second("S3", "2026-11-21", "2", 100000, 5000, "CAS*OA*23*900", "CAS*CO*45*50"))
	banked(in)
	o := run(t, in)
	a := account(o, "C1")
	if a.PayerPaidCents != 45000 || a.PayerCreditCents != 0 {
		t.Fatalf("Medicare paid $400 and Medicaid kept $50: %+v\n%+v", a, o.Exceptions)
	}
	if p := approval(o, "C1", "refund"); p != nil {
		t.Fatalf("proposed a refund nobody is owed: %+v", p)
	}
	if a.Next != "done" {
		t.Errorf("next is %s", a.Next)
	}
}

func TestClaimRefsSettleWhichClaim(t *testing.T) {
	in := twoPayers()
	twin := in.Claims[0]
	twin.ClaimID = "C2"
	twin.Coverages = append([]payments.Coverage{}, twin.Coverages...)
	in.Claims = append(in.Claims, twin)
	in.PaymentFiles = append(in.PaymentFiles, second("S1", "2026-10-20", "2", 100000, 8000, "CAS*OA*23*900", "CAS*CO*45*20"))
	banked(in)
	if o := run(t, in); o.Payments[1].Held[0].Code != "several_claims" {
		t.Fatalf("two equal claims should wait for a person: %+v", o.Payments[1].Held)
	}
	in.Claims[1].Coverages[1].ClaimRefs = []string{"X9"}
	o := run(t, in)
	if len(o.Payments[1].Held) != 0 || account(o, "C2").PayerPaidCents != 8000 {
		t.Fatalf("the number we sent names the claim: %+v", account(o, "C2"))
	}
	in.Claims[0].Coverages[1].ClaimRefs = []string{"X9"}
	if _, err := payments.Run(in); err == nil {
		t.Error("one number on two claims must be refused")
	}
	in.Claims[0].Coverages[1].ClaimRefs = []string{"C2"}
	in.Claims[1].Coverages[1].ClaimRefs = nil
	if _, err := payments.Run(in); err == nil {
		t.Error("another claim's own number must be refused")
	}
}

// Medicare pays, Medicaid pays, then Medicare takes its money back and denies.
// Before, the claim was done and the money was called a contract reduction.
func TestDenialAfterATakebackIsWorked(t *testing.T) {
	in := twoPayers()
	in.PaymentFiles = append(in.PaymentFiles,
		second("S1", "2026-10-20", "2", 100000, 8000, "CAS*OA*23*900", "CAS*CO*45*20"),
		remit("1900000001", "M2", "2026-12-01", "C1", "22", "MCRNO1", "ALDERMAN", "1EG4", "2026-09-01", -100000, -40000, "CAS*CO*45*-500", "CAS*PR*2*-100"),
		remit("1900000001", "M3", "2026-12-02", "C1", "4", "MCRNO2", "ALDERMAN", "1EG4", "2026-09-01", 100000, 0, "CAS*CO*50*1000"))
	banked(in)
	o := run(t, in)
	a := account(o, "C1")
	if a.Next != "work_denial" || a.OpenDeniedCents != 40000 || a.PayerPaidCents != 8000 {
		t.Fatalf("$400 was lost and nobody is told: %+v", a)
	}
	if len(o.Denials) != 1 || o.Denials[0].PayerID != "MCR" || o.Denials[0].Cause != "medical_necessity" || o.Denials[0].Action != "appeal" {
		t.Fatalf("%+v", o.Denials)
	}
	if len(o.Appeals) != 1 || !strings.Contains(o.Appeals[0].Letter, "MCRNO2") || o.Appeals[0].AmountCents != 40000 {
		t.Fatalf("%+v", o.Appeals)
	}
	if len(o.Statements) != 0 {
		t.Error("the patient must not be billed")
	}
	// A person writes it off, and it leaves the books as a write-off.
	in.PaymentFiles[3] = remit("1900000001", "M3", "2026-12-02", "C1", "4", "MCRNO2", "ALDERMAN", "1EG4", "2026-09-01", 100000, 0, "CAS*CO*29*1000")
	o = run(t, in)
	p := approval(o, "C1", "write_off")
	if p == nil {
		t.Fatalf("%+v", o.Denials)
	}
	in.State, in.PaymentFiles = o.State, nil
	in.Decisions = []payments.Decision{{ApprovalID: p.ApprovalID, Decision: "approve", Person: "D. Biller", Date: "2026-12-30", AmountCents: p.AmountCents}}
	if a := account(run(t, in), "C1"); a.WrittenOffCents != 40000 || a.OpenDeniedCents != 0 || a.Next != "done" {
		t.Errorf("%+v", a)
	}
}

// Medicare that never paid and a later payer that did: nothing was lost.
func TestAnOrdinaryFirstDenialIsNotReopened(t *testing.T) {
	in := twoPayers()
	in.PaymentFiles = []payments.PaymentFile{
		remit("1900000001", "M1", "2026-09-20", "C1", "4", "MCRNO1", "ALDERMAN", "1EG4", "2026-09-01", 100000, 0, "CAS*CO*50*1000"),
		second("S1", "2026-10-20", "2", 100000, 8000, "CAS*CO*45*920")}
	banked(in)
	in.Deposits = in.Deposits[1:2]
	if o := run(t, in); len(o.Denials) != 0 || account(o, "C1").Next != "done" {
		t.Errorf("%+v %+v", account(o, "C1"), o.Denials)
	}
}

func TestAuthorizationNotRequired(t *testing.T) {
	in := twoPayers()
	in.Trips[0].Emergency = false
	in.Claims[0].Coverages = in.Claims[0].Coverages[:1]
	in.PaymentFiles = []payments.PaymentFile{remit("1900000001", "M1", "2026-09-20", "C1", "4", "MCRNO1", "ALDERMAN", "1EG4", "2026-09-01", 100000, 0, "CAS*CO*197*1000")}
	if o := run(t, in); o.Denials[0].Action != "write_off_review" {
		t.Fatalf("%+v", o.Denials)
	}
	in.Trips[0].Documents = append(in.Trips[0].Documents, payments.Document{DocumentID: "D9", Kind: "authorization_not_required", Date: "2026-08-30", PayerID: "MCR", Reference: "CALL-771", From: "2026-01-01", Facts: []string{"No authorization is needed for this service"}})
	o := run(t, in)
	if o.Denials[0].Action != "appeal" || len(o.Appeals) != 1 || !strings.Contains(o.Appeals[0].Letter, "No authorization is needed") {
		t.Fatalf("%+v %+v", o.Denials, o.Appeals)
	}
	for name, change := range map[string]func(*payments.Document){
		"another payer": func(d *payments.Document) { d.PayerID = "MCD" }, "over before the trip": func(d *payments.Document) { d.To = "2026-08-31" }} {
		d := in.Trips[0].Documents[len(in.Trips[0].Documents)-1]
		keep := d
		change(&d)
		in.Trips[0].Documents[len(in.Trips[0].Documents)-1] = d
		if o := run(t, in); o.Denials[0].Action != "write_off_review" {
			t.Errorf("%s: %+v", name, o.Denials[0])
		}
		in.Trips[0].Documents[len(in.Trips[0].Documents)-1] = keep
	}
}

// Medicare pays more for the first 17 rural miles.
func TestRuralMilesAreNotAnOverpayment(t *testing.T) {
	in := twoPayers()
	in.Claims[0].Coverages = in.Claims[0].Coverages[:1]
	l := &in.Claims[0].Lines[0]
	l.Code, l.UnitsTenths, l.UnitChargeCents = "A0425", 200, 5000 // 20 miles
	in.Payers[0].Contracts = []payments.Contract{{ContractID: "K", From: "2026-01-01", Method: "fee_schedule", RatesCents: map[string]int64{"A0425": 900},
		Areas: map[string]payments.AreaRates{"rural": {RatesCents: map[string]int64{"A0425": 910}, FirstMilesTenths: 170, FirstMileCents: 1365}}}}
	want := int64(17*1365 + 3*910)
	in.PaymentFiles[0] = remit("1900000001", "M1", "2026-09-20", "C1", "1", "MCRNO1", "ALDERMAN", "1EG4", "2026-09-01", 100000, want, "CAS*CO*45*"+dollar(100000-want))
	in.PaymentFiles[0].Content = strings.ReplaceAll(in.PaymentFiles[0].Content, "A0429", "A0425")
	in.Deposits = []payments.Deposit{{DepositID: "D", AgencyID: "BAY", Date: "2026-09-21", AmountCents: want, Trace: "M1"}}
	flagged := func() bool {
		o := run(t, in)
		for _, x := range o.Exceptions {
			if x.Code == "paid_above_contract" {
				return true
			}
		}
		return len(o.Underpayments) > 0
	}
	if !flagged() {
		t.Fatal("without the area, the city price should not fit")
	}
	in.Trips[0].PickupArea = "rural"
	if flagged() {
		t.Error("the rural price was paid exactly")
	}
}

func TestWaitingForTheBankNeedsNoPerson(t *testing.T) {
	in := twoPayers()
	in.Claims[0].Coverages = in.Claims[0].Coverages[:1]
	in.AsOf, in.Patients[0].CoverageCheckedOn = "2026-09-22", "2026-09-22"
	if a := account(run(t, in), "C1"); a.Next != "wait_for_deposit" {
		t.Errorf("two days after the payment: %+v", a)
	}
	in.AsOf = "2026-12-30"
	if a := account(run(t, in), "C1"); a.Next != "person_review" {
		t.Errorf("three months without a deposit: %+v", a)
	}
}
