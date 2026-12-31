package engine

import (
	"slices"
	"strings"
	"testing"
)

func inPlace(t Trip) Trip {
	t.Outcome, t.NoTransportReason, t.Destination, t.Mileage = NoTransport, "stable_after_care", Place{}, Mileage{}
	t.Origin = Place{Kind: "residence", Name: "Home", Address: t.Patient.Address, IsPatientsHome: T()}
	t.Care.Medications = []Medication{{Name: "Oxygen", Route: "inhaled", Administrations: 1, DoneBy: "Ana Ruiz"}}
	t.InPlace = &InPlace{SupervisedBy: "Dr. L. Moreno", SupervisorRole: "physician", ByTelehealth: F()}
	return t
}

func TestTreatmentInPlace(t *testing.T) {
	for name, trip := range map[string]Trip{"state": inPlace(medicaid(emergency())), "plan": inPlace(star(emergency()))} {
		r := check(t, trip, withPrices)
		c := ready(t, r)
		if lineCodes(c) != "A0429 A0382 A0422" || c.Ambulance.Transported || c.Ambulance.Miles != 0 {
			t.Errorf("%s: %s %+v", name, lineCodes(c), c.Ambulance)
		}
		for _, l := range c.Lines {
			if !slices.Equal(l.Modifiers, []string{"RW", "ET"}) {
				t.Errorf("%s: %s %v", name, l.HCPCS, l.Modifiers)
			}
		}
		trip.InPlace.ByTelehealth = T()
		if c = ready(t, check(t, trip, withPrices)); lineCodes(c) != "A0429 A0382 A0422 Q3014" || c.Lines[3].ChargeCents != 0 {
			t.Errorf("%s: %s", name, lineCodes(c))
		}
	}
	for want, change := range map[string]func(*Trip){
		"does not name one":         func(x *Trip) { x.InPlace.SupervisedBy = "" },
		"under a physician":         func(x *Trip) { x.InPlace.SupervisorRole = "paramedic" },
		"by telehealth":             func(x *Trip) { x.InPlace.ByTelehealth = nil },
		"the chart shows no care":   func(x *Trip) { x.Care = Care{} },
		"answered at once":          func(x *Trip) { x.Call.EmergencyLine = nil },
		"no treatment in place at ": func(x *Trip) { x.Origin.Kind = "skilled_nursing" },
	} {
		x := inPlace(medicaid(emergency()))
		change(&x)
		r := check(t, x)
		if r.Status != Held || !strings.Contains(holds(r), want) {
			t.Errorf("%s: %s %s", want, r.Status, holds(r))
		}
	}
}

// The word alone changes nothing for a payer without the benefit, or a planned call.
func TestInPlaceElsewhere(t *testing.T) {
	if r := check(t, inPlace(emergency())); r.Status != NotBillable {
		t.Errorf("Medicare: %s %s", r.Status, holds(r))
	}
	x := inPlace(medicaid(emergency()))
	x.Call.EmergencyLine = F()
	if r := check(t, x); r.Status != NotBillable {
		t.Errorf("planned: %s %s", r.Status, holds(r))
	}
	x = treatedOnly(inPlace(commercial(emergency())), NoLetters)
	if c := ready(t, check(t, x, billsAll)); lineCodes(c) != "A0998" {
		t.Errorf("plan: %s", lineCodes(c))
	}
	x = inPlace(medicaid(emergency()))
	x.InPlace = nil
	if r := check(t, x); r.Status != NotBillable || !noted(r, "treatment_in_place") {
		t.Errorf("%s %+v", r.Status, r.Notes)
	}
}

// A 911 call that ends at a clinic, not at an emergency room.
func TestTexasAlternativeDestinations(t *testing.T) {
	for kind, letter := range map[string]string{"urgent_care": "U", "community_mental_health": "C", "federally_qualified_health_center": "F", "physician_office": "O"} {
		x := star(emergency())
		x.Destination.Kind = kind
		r := check(t, x)
		if c := ready(t, r); c.Lines[1].Modifiers[0][1:] != letter || !noted(r, "arrangement") {
			t.Errorf("%s: %v", kind, c.Lines[1].Modifiers)
		}
		y := emergency()
		y.Destination.Kind = kind
		if r := check(t, y); r.Status != Held {
			t.Errorf("Medicare paid for %s", kind)
		}
		z := medicaid(discharge())
		z.Origin.Kind, z.Destination.Kind = "residence", kind
		if r := check(t, z); r.Status != Held {
			t.Errorf("a planned trip to %s", kind)
		}
	}
}
