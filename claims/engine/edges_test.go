package engine

import (
	"strings"
	"testing"
)

// Cases that a run of small, deliberate mistakes in the rules showed no test for.

func TestEmployerAddressNeedsEveryPart(t *testing.T) {
	for part, change := range map[string]func(*Address){"street": func(a *Address) { a.Street = "" }, "city": func(a *Address) { a.City = " " }, "state": func(a *Address) { a.State = "Texas" }, "ZIP": func(a *Address) { a.Zip = "7701" }} {
		x := hurtAtWork(emergency())
		e := *x.Payers[0].Employer
		change(&e.Address)
		x.Payers[0].Employer = &e
		if r := check(t, x); r.Claim != nil {
			t.Errorf("went without the employer's %s", part)
		}
	}
}

// Silence counts only from a bill sent after the trip, and only while no answer came.
func TestSilenceBeforeMedicareIsReal(t *testing.T) {
	x := crash(AutoNoFault, "2026-06-30") // the day before the trip
	if c := check(t, x).Claim; c != nil && c.Payer.Kind == Medicare {
		t.Error("billed before the trip")
	}
	x = crash(AutoNoFault, "2026-07-01")
	if c := ready(t, check(t, x)); c.Payer.Kind != Medicare {
		t.Error("billed on the day of the trip")
	}
	x.Payers = append([]Payer(nil), x.Payers...)
	x.Payers[0].Adjudication = &Adjudication{Date: "2026-08-01", Lines: []AdjudicatedLine{{"A0429", 0, []Adjustment{{"PR", "96", 115000}}}, {"A0425", 0, []Adjustment{{"PR", "96", 20460}}}}}
	r := check(t, x)
	if c := ready(t, r); c.Payer.Kind != Medicare || c.OnCondition(&c.OtherPayers[0]) != "" || strings.Contains(c.Note, "NO ANSWER") || noted(r, "has not answered") {
		t.Errorf("an insurer that answered counts as silent: %q", c.Note)
	}
	// A liability insurer with nobody behind it, and one with another plan behind it.
	x = crash(Liability, "2026-08-20")
	x.Payers = x.Payers[:1]
	if r := check(t, x); noted(r, "Medicare may be billed now") {
		t.Error("there is no Medicare on the record")
	}
	if r := check(t, crash(Liability, "2026-08-21")); noted(r, "Medicare may be billed now") {
		t.Error("the insurer still has a day")
	}
}

// What a Medicare Advantage plan answers before Texas Medicaid.
func TestPlanAnswersBeforeTexasMedicaid(t *testing.T) {
	x := afterMedicare(MedicareAdvantage, denied("CO", "50")...)
	x.Mileage.Charted = q("10")
	if r := check(t, x); !strings.Contains(holds(r), "a judge has decided") {
		t.Errorf("the plan's denial is not Medicare's: %s", holds(r))
	}
	// What the contract takes off is no reason for a denial.
	both := denied("CO", "45")
	for i := range both {
		cut := both[i].Adjustments[0]
		both[i].Adjustments = []Adjustment{{"CO", "45", 1000}, {"PR", "204", cut.AmountCents - 1000}}
	}
	x = afterMedicare(MedicareAdvantage, both...)
	x.Mileage.Charted = q("10")
	if r := check(t, x); strings.Contains(holds(r), "a judge has decided") || !noted(r, "has no benefit for this trip") {
		t.Errorf("%s", holds(r))
	}
	for i := range both { // the same number from the patient's side is a reason
		both[i].Adjustments = []Adjustment{{"PR", "45", both[i].Adjustments[0].AmountCents + both[i].Adjustments[1].AmountCents}}
	}
	x = afterMedicare(MedicareAdvantage, both...)
	x.Mileage.Charted = q("10")
	if r := check(t, x); !strings.Contains(holds(r), "for reason 45") {
		t.Errorf("%s", holds(r))
	}
}

// The one-line list of rules shows a held rule as held, also when it is the only one.
func TestHeldRuleShowsAsHeld(t *testing.T) {
	x := emergency()
	x.Necessity.Reason = ""
	r := check(t, x)
	if len(r.Holds) != 1 {
		t.Fatalf("%+v", r.Holds)
	}
	for _, c := range r.Checks {
		if (c.Rule == r.Holds[0].Rule) != (c.Status == "held") {
			t.Errorf("%+v", c)
		}
	}
}
