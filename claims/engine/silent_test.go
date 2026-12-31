package engine

import (
	"fmt"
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

// Rows of TMHP's own filing deadline calendars: a day of service, and the 95th day after
// it, moved past weekends and holidays.
func TestTheStatesOwnCalendar(t *testing.T) {
	for year, rows := range map[int]string{
		2024: "07/08 10/11,07/09 10/15,07/10 10/15,07/12 10/15,07/13 10/16,07/04 10/07,07/02 10/07",
		2025: "01/09 04/14,02/03 05/09,02/10 05/16,03/10 06/13,03/28 07/01,04/04 07/08,05/20 08/25,05/27 09/02,06/03 09/08,06/14 09/17,07/08 10/14,08/08 11/12,09/01 12/05,10/02 01/05,10/26 01/29",
		2026: "01/01 04/06,02/03 05/11,02/10 05/18,03/28 07/01,04/04 07/08,05/20 08/24,05/27 08/31,06/14 09/17,07/08 10/13,08/08 11/12,08/22 11/25,09/01 12/07,10/02 01/05,10/26 01/29",
		2027: "01/01 04/06,01/10 04/15,01/22 04/27,02/03 05/10,02/06 05/12,02/07 05/13,02/10 05/17,02/22 05/28,03/04 06/07,03/16 06/21,03/28 07/01,03/31 07/06,04/01 07/06,04/04 07/08,04/16 07/20,04/26 07/30,05/08 08/11,05/20 08/23,05/23 08/26,05/24 08/27,05/27 08/30,06/08 09/13,06/14 09/17,07/08 10/12,07/28 11/01,07/29 11/01,07/30 11/02,08/01 11/04,08/02 11/05,08/08 11/12,09/01 12/06,09/21 12/27,09/22 12/27,09/23 12/27,09/25 12/29,09/26 12/30,10/02 01/05,10/26 01/31,11/15 02/18,11/16 02/22,11/17 02/22",
	} {
		for _, row := range strings.Split(rows, ",") {
			from, to, _ := strings.Cut(row, " ")
			day := func(y int, s string) Date { return Date(fmt.Sprintf("%d-%s", y, strings.Replace(s, "/", "-", 1))) }
			want := day(year, to)
			if to < from {
				want = day(year+1, to)
			}
			if got := nextWorkday(day(year, from).Add(95), texasHoliday); got != want {
				t.Errorf("%d, %s: %s, the state says %s", year, from, got, want)
			}
		}
	}
}
