package engine

import "testing"

func TestSlips(t *testing.T) {
	name := func(first, last string) func(*Trip) {
		return func(x *Trip) { x.Patient.FirstName, x.Patient.LastName = first, last }
	}
	for what, c := range map[string]struct {
		f          func(*Trip)
		rule, says string // empty when the claim goes
	}{
		"too old":  {func(x *Trip) { x.Patient.BirthDate = "1886-07-15" }, "patient_identity", "140 years old"},
		"very old": {func(x *Trip) { x.Patient.BirthDate = "1909-07-15" }, "", ""},
		"holder too old": {func(x *Trip) {
			x.Payers[0].Subscriber = &Subscriber{"01", "Pickering", "Marjorie", "1816-01-02", "F", x.Patient.Address}
		}, "patient_identity", "holds the policy would have been"},
		"dead before":  {func(x *Trip) { x.Patient.DeathDate = x.DateOfService.Add(-1) }, "patient_identity", "is before the trip"},
		"dead after":   {func(x *Trip) { x.Patient.DeathDate = x.DateOfService.Add(1) }, "", ""},
		"unknown":      {name("Unknown", "Doe"), "patient_identity", "stand-in"},
		"john doe":     {name("John", "Doe"), "patient_identity", "stand-in"},
		"a real doe":   {name("Harriet", "Doe"), "", ""},
		"test":         {name("Test", "Patient"), "patient_identity", "stand-in"},
		"a digit":      {name("Dale", "Pickering2"), "patient_identity", "has a number in it"},
		"the third":    {name("Dale", "Pickering 3rd"), "", ""},
		"tomorrow":     {func(x *Trip) { s := *x.Signature; s.SignedDate = "2027-06-01"; x.Signature = &s }, "patient_identity", "dated in the future"},
		"same address": {func(x *Trip) { x.Destination.Address = x.Origin.Address }, "mileage", "have the same address"},
		"one campus":   {func(x *Trip) { x.Destination.Address, x.Mileage = x.Origin.Address, Mileage{Charted: q("0.4")} }, "", ""},
	} {
		t.Run(what, func(t *testing.T) {
			x := commercial(emergency())
			c.f(&x)
			r := check(t, x)
			switch {
			case c.says == "":
				ready(t, r)
			default:
				stops(t, r, c.rule, c.says)
			}
		})
	}
	// The payer knows somebody of that name, so it is a name.
	x := commercial(emergency())
	name("Unknown", "Test")(&x)
	p := x.Patient
	x.Payers[0].Eligibility = &Eligibility{CheckedDate: x.DateOfService, MemberID: x.Payers[0].MemberID, LastName: p.LastName, FirstName: p.FirstName, BirthDate: p.BirthDate, Sex: p.Sex}
	ready(t, check(t, x))

	for _, c := range []struct {
		pounds int
		born   Date
		want   int
	}{{180, "1944-07-15", 180}, {1800, "1944-07-15", 0}, {-5, "1944-07-15", 0}, {18, "1944-07-15", 0}, {18, "2025-07-15", 18}, {0, "1944-07-15", 0}, {900, "1944-07-15", 900}} {
		x := commercial(emergency())
		x.Patient.WeightLb, x.Patient.BirthDate = c.pounds, c.born
		r := check(t, x)
		if got := ready(t, r).Ambulance.WeightLb; got != c.want || (got != c.pounds) != noted(r, "cannot be right for this patient") {
			t.Errorf("%d pounds: %d", c.pounds, got)
		}
	}
	x = commercial(emergency())
	x.Crew = append(x.Crew, x.Crew[0])
	if r := check(t, x); !noted(r, "on the crew twice") {
		t.Error(r.Notes)
	}
}
