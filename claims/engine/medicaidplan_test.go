package engine

import (
	"slices"
	"testing"
)

func star(t Trip) Trip {
	t.Mileage = Mileage{Charted: q("9.3")}
	t.Payers = []Payer{{Kind: OtherMedicaid, TexasPlan: T(), Name: "Gulf Star Health", OfficeAllyID: "TESTSTAR", MemberID: "512345678", Active: T()}}
	return t
}

// Nobody has to type in a contract: the state's own rules bind every plan.
func TestMedicaidPlanEmergency(t *testing.T) {
	r := check(t, star(emergency()))
	c := ready(t, r)
	if !slices.Contains(c.Lines[0].Modifiers, "ET") || r.FilingDeadline != emergency().DateOfService.Add(95) || c.AssignmentCode != "A" || c.Payer.FilingCode != "MC" {
		t.Errorf("%s %+v", r.FilingDeadline, c)
	}
	// Without the mark it is some other Medicaid, whose terms nobody knows.
	x := star(emergency())
	x.Payers[0].TexasPlan = nil
	stops(t, check(t, x), "filing_deadline", "is not on file")
	// The contract may give more days.
	x = star(emergency())
	x.Payers[0].Contract = &Contract{Source: "amendment 3", FilingLimitDays: n(120)}
	if r = check(t, x); r.FilingDeadline != x.DateOfService.Add(120) {
		t.Error(r.FilingDeadline)
	}
	// The patient got Medicaid later, for days gone by.
	x = star(emergency())
	x.Payers[0].AddedDate = "2026-12-15"
	if r = check(t, x); r.FilingDeadline != Date("2026-12-15").Add(95) {
		t.Error(r.FilingDeadline)
	}
	x.PatientsOnBoard = 2
	stops(t, check(t, x), "modifiers", "every other patient")
	x.OtherPatients = []OtherPatient{{Name: "Ada Finch", MedicaidNumber: "523456789"}}
	if c = ready(t, check(t, x)); !slices.Contains(c.Lines[0].Modifiers, "GM") {
		t.Error(c.Lines[0].Modifiers)
	}
}

func TestMedicaidPlanPlannedTrip(t *testing.T) {
	x := star(discharge())
	x.PCS = nil
	stops(t, check(t, x), "authorization", "needs an authorization for a planned trip")
	yes := Authorization{Kind: "plan", Number: "PA778", Decision: "approved", ValidFrom: "2026-11-01", ValidTo: "2026-12-31", RequestedBy: "physician"}
	x.Authorizations = []Authorization{yes}
	if c := ready(t, check(t, x)); c.Authorization != "PA778" || slices.Contains(c.Lines[0].Modifiers, "ET") {
		t.Errorf("%+v", c)
	}
	x.Authorizations[0].RequestedBy = "ambulance_company"
	stops(t, check(t, x), "authorization", "has to ask")

	// From one hospital to another.
	x.Authorizations = nil
	x.Origin.Kind, x.Destination.Kind = "hospital", "hospital"
	r := check(t, x)
	stops(t, r, "authorization", "lacked a service")
	if a := r.Holds[0].Ask; a == nil || a.What != AskLacked {
		t.Errorf("%+v", r.Holds)
	}
	x.ServiceLacked = "cardiac catheterization"
	r = check(t, x)
	if c := ready(t, r); c.Authorization != "" || c.Note != transferNote+x.ServiceLacked || !noted(r, "353.4") {
		t.Errorf("%+v", c)
	}
	x.ServiceLacked, x.Payers[0].Contract = "", &Contract{Source: "amendment 3", AuthForNonEmergency: F()}
	ready(t, check(t, x))
}

// With Medicare, the state's own program pays the ambulance share.
func TestMedicaidPlanAfterMedicare(t *testing.T) {
	x := star(emergency())
	x.Payers = append(emergency().Payers, x.Payers...)
	if c := ready(t, check(t, x)); c.Payer.Kind != Medicare {
		t.Errorf("%+v", c.Payer)
	}
	alone := x
	alone.Payers = x.Payers[:1]
	first := ready(t, check(t, alone))
	x.Payers[0].Adjudication = &Adjudication{Date: "2026-12-10"}
	for _, l := range first.Lines {
		x.Payers[0].Adjudication.Lines = append(x.Payers[0].Adjudication.Lines, AdjudicatedLine{l.HCPCS, l.ChargeCents, nil})
	}
	stops(t, check(t, x), "payer_order", "Texas Medicaid itself pays")
}
