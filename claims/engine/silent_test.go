package engine

import (
	"strings"
	"testing"
	"time"
)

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
	if c.Payer.Kind != TexasMedicaid || c.OtherPayers[0].PhoneDenial == nil || r.FilingDeadline != nextWorkday(Date("2026-12-01").Add(95), texasHoliday) || !noted(r, "denied the trip by phone") || !noted(r, "phone number and address") {
		t.Errorf("%s %+v %+v", r.FilingDeadline, c.OtherPayers, r.Notes)
	}
	x.Payers[0].PhoneDenial.SpokeWith = ""
	if r := check(t, x); r.Claim != nil && r.Claim.Payer.Kind == TexasMedicaid || !noted(r, "does not count yet") {
		t.Error("nobody said it")
	}
}

func TestOtherTexasDays(t *testing.T) {
	x := medicaid(emergency())
	x.Mileage = Mileage{Charted: q("9.3")}
	x.DateOfService, x.Signature.SignedDate = "2026-07-01", "2026-07-01"
	stops(t, check(t, x), "filing_deadline", "The filing deadline was")
	r := check(t, x, func(b *Batch) { b.Agencies[0].TexasMedicaidSince = "2026-11-02" })
	if ready(t, r); r.FilingDeadline != nextWorkday(Date("2026-11-02").Add(95), texasHoliday) {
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

// The days of 2026 in Texas Medicaid's manual (Section 6, 6.1.4), and no others.
func TestTexasHolidays(t *testing.T) {
	want := map[string]bool{}
	for _, d := range strings.Fields("01-01 01-19 02-16 05-25 06-19 07-04 09-07 10-12 11-11 11-26 11-27 12-24 12-25 12-26") {
		want[d] = true
	}
	for d := Date("2026-01-01"); d <= "2026-12-31"; d = d.Add(1) {
		if texasHoliday(d.Time()) != want[string(d[5:])] {
			t.Errorf("%s", d)
		}
	}
	for d := Date("2027-01-01"); d <= "2040-12-31"; d = d.Add(1) { // the Friday is always the day after the Thursday
		if x := d.Time(); x.Month() == time.November && x.Weekday() == time.Friday && texasHoliday(x) != (texasHoliday(d.Add(-1).Time()) && d[5:] != "11-12" || d[5:] == "11-11") {
			t.Errorf("%s", d)
		}
	}
	for from, to := range map[Date]Date{"2026-12-24": "2026-12-28", "2026-07-03": "2026-07-03", "2026-07-04": "2026-07-06", "2026-10-12": "2026-10-13", "2026-11-26": "2026-11-30"} {
		if got := nextWorkday(from, texasHoliday); got != to {
			t.Errorf("%s goes to %s, not %s", from, got, to)
		}
	}
}
