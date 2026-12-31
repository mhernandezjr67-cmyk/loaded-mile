package engine

import (
	"slices"
	"testing"
)

func TestEmergencyConditionCodes(t *testing.T) {
	if len(emergencyCodes) != 198 || !slices.IsSorted(emergencyCodes) || !EmergencyCode("R079") || EmergencyCode("J9690") {
		t.Fatal(len(emergencyCodes))
	}
	for _, c := range emergencyCodes {
		if !icd10.MatchString(c) {
			t.Errorf("%q is no ICD-10 code", c)
		}
	}
	want := func(b *Batch) { b.WantEmergencyCodes = true }
	for name, x := range map[string]Trip{"state": medicaid(emergency()), "plan": star(emergency())} {
		x.Mileage = Mileage{Charted: q("9.3")}
		x.Diagnoses = []string{"J96.90"}
		r := check(t, x)
		if ready(t, r); !noted(r, "Expect a denial") || !noted(r, "J9600") {
			t.Errorf("%s: %+v", name, r.Notes)
		}
		r = check(t, x, want)
		stops(t, r, "claim_data", "J9690 is not among them")
		if a := r.Holds[0].Ask; a == nil || a.What != AskEmergencyCode {
			t.Errorf("%s: %+v", name, r.Holds)
		}
		x.EmergencyCode = "j96.9"
		stops(t, check(t, x), "claim_data", "is not one of")
		x.EmergencyCode = "R06.02"
		r = check(t, x, want)
		if c := ready(t, r); !slices.Equal(c.Diagnoses, []string{"J9690", "R0602"}) || noted(r, "Expect a denial") {
			t.Errorf("%s: %v", name, c.Diagnoses)
		}
		x.EmergencyCode, x.Diagnoses = "", []string{"J96.90", "R07.9"}
		if r = check(t, x, want); r.Status != Ready || noted(r, "Expect a denial") {
			t.Errorf("%s: %s", name, holds(r))
		}
	}
	other := emergency()
	other.Diagnoses = []string{"J96.90"}
	if r := check(t, other, want); r.Status != Ready || noted(r, "emergency condition") {
		t.Errorf("Medicare: %s", holds(r))
	}
	planned := star(discharge())
	planned.Diagnoses = []string{"J96.90"}
	if r := check(t, planned, want); noted(r, "emergency condition") {
		t.Error("a planned trip")
	}
}

// World's bug 71: what the crew found is used before anybody is asked.
func TestSymptomAsEmergencyCode(t *testing.T) {
	x := medicaid(emergency())
	x.Mileage, x.Diagnoses, x.Symptoms = Mileage{Charted: q("9.3")}, []string{"J96.90"}, []string{"R99", "r06.02", "R07.9"}
	r := check(t, x, func(b *Batch) { b.WantEmergencyCodes = true })
	if c := ready(t, r); !slices.Equal(c.Diagnoses, []string{"J9690", "R0602"}) || !noted(r, "charted the symptom R0602") {
		t.Errorf("%v %+v", c.Diagnoses, r.Notes)
	}
	x.Diagnoses = []string{"R07.9"}
	if c := ready(t, check(t, x)); len(c.Diagnoses) != 1 {
		t.Error(c.Diagnoses)
	}
	y := emergency()
	y.Symptoms = x.Symptoms
	if c := ready(t, check(t, y)); len(c.Diagnoses) != 1 {
		t.Error("Medicare got it too")
	}
}

// World's bug 69: two people from one crash.
func TestSharedRideForOtherPayers(t *testing.T) {
	x := commercial(emergency())
	x.PatientsOnBoard = 2
	r := check(t, x)
	stops(t, r, "modifiers", "wants GM")
	if a := r.Holds[0].Ask; a == nil || a.What != AskShared || a.PayerID != x.Payers[0].OfficeAllyID {
		t.Fatalf("%+v", r.Holds)
	}
	for says, gm := range map[string]bool{SharedGM: true, SharedNone: false} {
		c := *x.Payers[0].Contract
		c.SharedRide = says
		y := x
		y.Payers = []Payer{x.Payers[0]}
		y.Payers[0].Contract = &c
		if got := ready(t, check(t, y)); slices.Contains(got.Lines[0].Modifiers, "GM") != gm {
			t.Errorf("%s: %v", says, got.Lines[0].Modifiers)
		}
	}
	z := outside(emergency())
	z.PatientsOnBoard = 2
	if got := ready(t, check(t, z)); !slices.Contains(got.Lines[0].Modifiers, "GM") {
		t.Error("a plan without a contract follows Medicare")
	}
}
