package engine

import (
	"slices"
	"testing"
)

// crash is a Medicare patient in a car crash. The auto insurer was billed on a day.
func crash(kind string, billed Date) Trip {
	x := emergency()
	x.DateOfService, x.Signature.SignedDate = "2026-07-01", "2026-07-01"
	x.Accident, x.Mileage = &Accident{Kind: "auto", Date: "2026-07-01", State: "TX"}, Mileage{Charted: q("9.3")}
	if kind == WorkersComp {
		x.Accident.Kind = "work"
	}
	p := commercial(emergency()).Payers[0]
	p.Kind, p.Name, p.OfficeAllyID, p.CoversThisInjury, p.BilledOn, p.GroupPlan = kind, "Pretend Accident Insurer", "TESTACC", T(), billed, nil
	p.FilingCode = map[string]string{AutoNoFault: "AM", Liability: "LM", WorkersComp: "WC"}[kind]
	p.Employer = &Employer{"Example Mill", emergency().Patient.Address}
	x.Payers = append([]Payer{p}, x.Payers...)
	return x
}

func TestMedicarePaysOnCondition(t *testing.T) {
	// The batch's day is 2026-12-18, and 120 days before it is 2026-08-20.
	for _, kind := range []string{AutoNoFault, WorkersComp} {
		if r := check(t, crash(kind, "2026-08-21")); r.Claim == nil || r.Claim.Payer.Kind != kind {
			t.Errorf("%s: the insurer still has a day: %+v", kind, r.Holds)
		}
		r := check(t, crash(kind, "2026-08-20"))
		c := ready(t, r)
		if c.Payer.Kind != Medicare || c.Payer.Position != "S" || c.Payer.InsuranceType != map[string]string{AutoNoFault: "14", WorkersComp: "15"}[kind] ||
			c.OnCondition(&c.OtherPayers[0]) != "2026-12-18" || c.Note != "NO ANSWER FROM ACCIDENT INSURER IN 120 DAYS, BILLED 2026-08-20" || !noted(r, "repaid within 60 days") {
			t.Errorf("%s: %+v %q", kind, c.Payer, c.Note)
		}
		x := crash(kind, "2026-08-20")
		x.Accident = nil
		if r := check(t, x); r.Claim != nil {
			t.Errorf("%s: went without the day of the accident", kind)
		}
	}
	// A claim against somebody's liability insurance has to be withdrawn first.
	x := crash(Liability, "2026-08-20")
	r := check(t, x)
	if c := ready(t, r); c.Payer.Kind != Liability || !noted(r, "only if the agency withdraws") {
		t.Errorf("%+v", r.Notes)
	}
	x.Answers = []Answer{{Question: LiabilityWithdrawn, Basis: "letter to the insurer", AnsweredBy: "Pat Example", AnsweredOn: "2026-12-15"}}
	if c := ready(t, check(t, x)); c.Payer.Kind != Medicare || c.Payer.InsuranceType != "47" {
		t.Errorf("%+v", c.Payer)
	}
	// A job's health plan gets no such day.
	x = crash(Commercial, "2026-07-02")
	x.Payers[0].GroupPlan, x.Accident = &GroupPlan{CurrentEmployment: T(), EmployerSize: n(500), MultiEmployer: F()}, nil
	if c := check(t, x).Claim; c != nil && c.Payer.Kind == Medicare {
		t.Error("a health plan's silence opened Medicare")
	}
	// The same on a hospital's claim.
	for kind, want := range map[string]string{AutoNoFault: "v14=0 o02=2026-07-01 o24=2026-12-18 DA 120 days since the insurer was billed", WorkersComp: "v15=0 o04=2026-07-01 o24=2026-12-18 c02 DA 120 days since the insurer was billed"} {
		if got := hospitalCodes(ready(t, check(t, crash(kind, "2026-08-20"), ownedByHospital)).Institutional); got != want {
			t.Errorf("%s: %s, want %s", kind, got, want)
		}
	}
}

func TestAfterTwoInsurersMedicareWantsPaper(t *testing.T) {
	x := answered(t, atWork(30000, 0, 5000))
	auto := x.Payers[0]
	auto.Kind, auto.Name, auto.CoversThisInjury, auto.GroupPlan, auto.FilingCode, auto.OfficeAllyID = AutoNoFault, "Pretend Auto", T(), nil, "AM", "TESTACC"
	x.Accident = &Accident{Kind: "auto", Date: x.DateOfService, State: "TX"}
	x.Payers = append([]Payer{auto}, x.Payers...)
	r := check(t, x)
	if !r.PaperOnly || !noted(r, "address of the insurer") {
		t.Fatalf("%+v", r.Holds)
	}
	if c := ready(t, check(t, x, func(b *Batch) { b.OnPaper = true })); c.Payer.Kind != Medicare || c.Payer.Position != "T" {
		t.Errorf("%+v", c.Payer)
	}
}

func TestReasonsMedicareRefuses(t *testing.T) {
	x := answered(t, atWork(30000, 0, 5000))
	x.Payers = slices.Clone(x.Payers)
	x.Payers[0].Adjudication.Lines[0].Adjustments[0].Reason = "18"
	stops(t, check(t, x), "claim_data", "Medicare refuses a claim after an insurer's answer with that reason")
	x.Payers[0].Adjudication.Lines[0].Adjustments[0].Reason = "242"
	if r := check(t, x); r.Claim == nil || !noted(r, "takes longer") {
		t.Errorf("%+v", r.Holds)
	}
}
