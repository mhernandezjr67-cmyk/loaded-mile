package engine

import "testing"

func jobPlanFirst() Trip {
	x := commercial(emergency())
	x.Payers = append(x.Payers, medicaid(emergency()).Payers...)
	x.DateOfService, x.Signature.SignedDate = "2026-07-01", "2026-07-01"
	return x
}

func TestInsurerSilentFor110Days(t *testing.T) {
	onPaper := func(b *Batch) { b.OnPaper = true }
	x := jobPlanFirst()
	x.Payers[0].BilledOn = "2026-08-31" // 109 days before the batch's day
	if c := ready(t, check(t, x)); c.Payer.Kind != Commercial {
		t.Error("the plan still has a day")
	}
	x.Payers[0].BilledOn = "2026-08-30"
	r := check(t, x)
	if !r.PaperOnly || r.FilingDeadline != "2027-07-01" || r.Holds[0].Sources[0].ID != "tx-110-days" {
		t.Fatalf("%s %+v", r.FilingDeadline, r.Holds)
	}
	c := ready(t, check(t, x, onPaper))
	if c.Payer.Kind != TexasMedicaid || c.Payer.Position != "S" || c.OtherPayers[0].BilledOn != "2026-08-30" {
		t.Errorf("%+v", c)
	}
	// Silence opens no other door.
	for name, change := range map[string]func(*Trip){
		"the next payer is another plan": func(x *Trip) { x.Payers[1] = star(emergency()).Payers[0] },
		"Medicare always answers":        func(x *Trip) { x.Payers[0] = emergency().Payers[0]; x.Payers[0].BilledOn = "2026-07-02" },
	} {
		y := jobPlanFirst()
		y.Payers[0].BilledOn = "2026-07-02"
		change(&y)
		if r := check(t, y, onPaper); r.Claim != nil && r.Claim.Payer.Position != "P" {
			t.Errorf("%s: %+v", name, r.Claim.Payer)
		}
	}
}

func TestDenialByPhone(t *testing.T) {
	x := jobPlanFirst()
	x.Payers[0].PhoneDenial = &PhoneDenial{On: "2026-12-01", SpokeWith: "Marla Dent", Reason: "coverage ended 5/31"}
	r := check(t, x)
	c := ready(t, r)
	if c.Payer.Kind != TexasMedicaid || c.OtherPayers[0].PhoneDenial == nil || r.FilingDeadline != nextWorkday(Date("2026-12-01").Add(95), false) || !noted(r, "denied the trip by phone") || !noted(r, "phone number and address") {
		t.Errorf("%s %+v %+v", r.FilingDeadline, c.OtherPayers, r.Notes)
	}
	x.Payers[0].PhoneDenial.SpokeWith = ""
	if r := check(t, x); r.Claim != nil && r.Claim.Payer.Kind == TexasMedicaid {
		t.Error("nobody said it")
	}
}

func TestOtherTexasDays(t *testing.T) {
	x := medicaid(emergency())
	x.Mileage = Mileage{Charted: q("9.3")}
	x.DateOfService, x.Signature.SignedDate = "2026-07-01", "2026-07-01"
	stops(t, check(t, x), "filing_deadline", "The filing deadline was")
	r := check(t, x, func(b *Batch) { b.Agencies[0].TexasMedicaidSince = "2026-11-02" })
	if ready(t, r); r.FilingDeadline != nextWorkday(Date("2026-11-02").Add(95), false) {
		t.Error(r.FilingDeadline)
	}
	r = check(t, x, func(b *Batch) { b.Agencies[0].TexasMedicaidSince = "2025-11-02" })
	if r.Status != Held {
		t.Error("an old enrollment moved the day")
	}
	r = check(t, x, func(b *Batch) { b.Agencies[0].Address.State = "LA" })
	if r.FilingDeadline != "2027-07-01" || !noted(r, "outside Texas 365 days") {
		t.Errorf("%s %+v", r.FilingDeadline, r.Holds)
	}
}
