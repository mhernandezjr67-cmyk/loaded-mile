package engine

import (
	"strings"
	"testing"
)

func TestTheHospitalsNPI(t *testing.T) {
	x := medicaid(emergency())
	x.Mileage = Mileage{Charted: q("9.3")}
	if r := check(t, x); !noted(r, "asks for the hospital's NPI") {
		t.Errorf("%+v", r.Notes)
	}
	x.Destination.NPI = "9999999999"
	if r := check(t, x); !noted(r, "fails its check digit") {
		t.Errorf("%+v", r.Notes)
	}
	x.Destination.NPI, x.Destination.Address.Zip = sampleAgency().NPI, "77034"
	if r := check(t, x); !noted(r, "nine-digit ZIP") {
		t.Errorf("%+v", r.Notes)
	}
	if r := check(t, emergency()); noted(r, "hospital's NPI") {
		t.Error("Medicare does not ask")
	}
	x.Necessity.Restrained = T()
	if r := check(t, x); !noted(r, "what kind of restraint") {
		t.Errorf("%+v", r.Notes)
	}
}

// The hospital pays for rides in the middle of a stay, and the nursing facility for
// a ride it ordered without approval.
func TestWhoElseOwesInTexas(t *testing.T) {
	for name, make := range map[string]func(Trip) Trip{"state": medicaid, "plan": star} {
		x := make(emergency())
		x.Mileage = Mileage{Charted: q("9.3")}
		x.InpatientStay = &InpatientStay{Admitted: x.DateOfService.Add(-2), Discharged: x.DateOfService.Add(3)}
		stops(t, check(t, x), "origin_destination", "The hospital pays")
		x.InpatientStay.Discharged = x.DateOfService
		if r := check(t, x); r.Status != Ready {
			t.Errorf("%s: the day of discharge: %s", name, holds(r))
		}
		y := make(discharge())
		y.Origin.Kind, y.Destination.Kind = "skilled_nursing", "physician_office"
		stops(t, check(t, y), "authorization", "bill the nursing facility")
	}
}

func TestTexasMedicaidNumbers(t *testing.T) {
	base := medicaid(emergency())
	base.Mileage = Mileage{Charted: q("9.3")}
	for id, want := range map[string]string{"12345678": "nine digits", "12345678A": "nine digits", "123-456-789": "", "": "is missing"} {
		x := base
		x.Payers = append([]Payer{}, base.Payers...)
		x.Payers[0].MemberID = id
		r := check(t, x)
		if want == "" {
			ready(t, r)
			continue
		}
		stops(t, r, "patient_identity", want)
	}
	stops(t, check(t, base, func(b *Batch) { b.TestData = false }), "patient_identity", "start with 1 to 7")
	baby := base
	baby.Payers = append([]Payer{}, base.Payers...)
	baby.Payers[0].MemberID, baby.Patient.BirthDate = "", baby.DateOfService.Add(-3)
	stops(t, check(t, baby), "patient_identity", "under the mother's number")
	if r := check(t, base, func(b *Batch) { b.Agencies[0].Taxonomy = "" }); !noted(r, "taxonomy code is not on file") {
		t.Errorf("%+v", r.Notes)
	}
	if r := check(t, base, func(b *Batch) { b.Agencies[0].Taxonomy = "341600000X" }); noted(r, "taxonomy") {
		t.Error("it is on file")
	}
}

func TestExternalCauseIsNeverFirst(t *testing.T) {
	x := emergency()
	x.Diagnoses = []string{"W19.XXXA", "Y92.009", "S79.911A"}
	r := check(t, x)
	if c := ready(t, r); strings.Join(c.Diagnoses, " ") != "S79911A W19XXXA Y92009" || fixed(r, "diagnoses") == nil {
		t.Errorf("%v %+v", c.Diagnoses, r.Fixes)
	}
	x.Diagnoses = []string{"V43.52XA"}
	stops(t, check(t, x), "claim_data", "how it happened")
	x.Diagnoses = []string{"S79.911A", "W19.XXXA"}
	if r := check(t, x); fixed(r, "diagnoses") != nil {
		t.Error("nothing to fix")
	}
}
