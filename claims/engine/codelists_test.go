package engine

import (
	"strings"
	"testing"
)

func TestDiagnosesOnTheList(t *testing.T) {
	with := func(day Date, codes ...string) Trip {
		x := emergency()
		x.Diagnoses = codes
		if day != "" {
			x.DateOfService, x.Signature.SignedDate = day, day
		}
		return x
	}
	// Only the last letter is open, and an ambulance is first treatment.
	r := check(t, with("", "S79.911", "R07.9"))
	if c := ready(t, r); strings.Join(c.Diagnoses, " ") != "S79911A R079" || len(r.Fixes) == 0 || r.Fixes[len(r.Fixes)-1].After != "S79.911A" {
		t.Errorf("%v %+v", c.Diagnoses, r.Fixes)
	}
	for code, want := range map[string]string{
		"I21":      "is a heading, and a claim needs one of the exact codes under it. There are",
		"S72.001":  "is a heading", // open or closed is not ours to say
		"R07.90":   "is not on the official list",
		"S79.911X": "is not on the official list",
	} {
		stops(t, check(t, with("", code)), "claim_data", want)
	}
	// The lists do not reach back that far, so nothing is said.
	if r := check(t, with("2023-06-01", "I21")); strings.Contains(holds(r), "heading") {
		t.Error(holds(r))
	}
}

func TestPickupZIPOnTheList(t *testing.T) {
	x := emergency()
	x.Origin.Address.Zip = "77999"
	stops(t, check(t, x), "claim_data", "is not on Medicare's list")
	y := commercial(x)
	if r := check(t, y); r.Claim == nil || !noted(r, "is not on Medicare's list") {
		t.Errorf("%s", holds(r))
	}
	x.Origin.Address.Zip, x.Origin.Address.State = "77089", "LA"
	if r := check(t, x); r.Claim == nil || !noted(r, "is in TX, and the address says LA") {
		t.Errorf("%s %+v", holds(r), r.Notes)
	}
}
