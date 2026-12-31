package engine

import (
	"slices"
	"testing"
)

func TestEmergencyConditionCodes(t *testing.T) {
	if len(emergencyCodes) != 198 || !slices.IsSorted(emergencyCodes) || !EmergencyCode("R079") || EmergencyCode("J969") {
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
		x.Diagnoses = []string{"J96.9"}
		r := check(t, x)
		if ready(t, r); !noted(r, "Expect a denial") || !noted(r, "J9600") {
			t.Errorf("%s: %+v", name, r.Notes)
		}
		r = check(t, x, want)
		stops(t, r, "claim_data", "J969 is not among them")
		if a := r.Holds[0].Ask; a == nil || a.What != AskEmergencyCode {
			t.Errorf("%s: %+v", name, r.Holds)
		}
		x.EmergencyCode = "j96.9"
		stops(t, check(t, x), "claim_data", "is not one of")
		x.EmergencyCode = "R06.02"
		r = check(t, x, want)
		if c := ready(t, r); !slices.Equal(c.Diagnoses, []string{"J969", "R0602"}) || noted(r, "Expect a denial") {
			t.Errorf("%s: %v", name, c.Diagnoses)
		}
		x.EmergencyCode, x.Diagnoses = "", []string{"J96.9", "R07.9"}
		if r = check(t, x, want); r.Status != Ready || noted(r, "Expect a denial") {
			t.Errorf("%s: %s", name, holds(r))
		}
	}
	other := emergency()
	other.Diagnoses = []string{"J96.9"}
	if r := check(t, other, want); r.Status != Ready || noted(r, "emergency condition") {
		t.Errorf("Medicare: %s", holds(r))
	}
	planned := star(discharge())
	planned.Diagnoses = []string{"J96.9"}
	if r := check(t, planned, want); noted(r, "emergency condition") {
		t.Error("a planned trip")
	}
}
