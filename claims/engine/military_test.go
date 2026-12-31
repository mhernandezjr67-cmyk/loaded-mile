package engine

import (
	"strings"
	"testing"
)

func veteran(t Trip) Trip {
	t.Payers = []Payer{{Kind: VA, Name: "Veterans Affairs", OfficeAllyID: "TESTVA", MemberID: "0012345678V123456", Active: T()}}
	t.Mileage = Mileage{Charted: q("9.3")}
	return t
}

func military(t Trip) Trip {
	t.Payers = []Payer{{Kind: Tricare, Name: "TRICARE West", OfficeAllyID: "TESTTRI", MemberID: "00123456789", Active: T(),
		Contract: &Contract{Source: "TriWest authorization list", AuthForNonEmergency: F(), PCSForNonEmergency: F()}}}
	return t
}

func approvedByVA(t Trip) Trip {
	t.Authorizations = []Authorization{{Kind: "va", Number: "VA0001234567", Decision: "approved", ValidFrom: "2026-11-01", ValidTo: "2027-01-31"}}
	return t
}

func stops(t *testing.T, r Result, rule, part string) {
	t.Helper()
	for _, h := range r.Holds {
		if h.Rule == rule && strings.Contains(h.Reason, part) {
			if len(h.Sources) == 0 {
				t.Error("no source:", h.Reason)
			}
			return
		}
	}
	t.Errorf("not held on %s for %q: %s %+v", rule, part, r.Status, r.Holds)
}

func TestVAEmergency(t *testing.T) {
	r := check(t, veteran(emergency()))
	c := ready(t, r)
	if c.Payer.FilingCode != "VA" || c.Payer.MemberID != "0012345678V123456" || c.Authorization != "" || r.FilingDeadline != "2026-12-31" {
		t.Errorf("%+v %s", c.Payer, r.FilingDeadline)
	}
	for _, s := range []string{"within 72 hours", "trip report"} {
		if !noted(r, s) {
			t.Errorf("does not say %q", s)
		}
	}
	x := veteran(emergency())
	x.Payers[0].MemberID = "V12"
	stops(t, check(t, x), "claim_data", "10 digits, a V and 6 digits")
}

func TestVADeadlines(t *testing.T) {
	for _, c := range []struct{ asOf, last, note string }{
		{"2026-12-31", "2026-12-31", "Only 0 days"}, {"2027-01-01", "2027-03-01", "30 days for a trip under its travel rules have passed"}, {"2027-03-01", "2027-03-01", "Only 0 days"},
	} {
		r := check(t, veteran(emergency()), func(b *Batch) { b.AsOf = Date(c.asOf) })
		if r.Claim == nil || string(r.FilingDeadline) != c.last || !noted(r, c.note) {
			t.Errorf("on %s: %s %s %+v", c.asOf, r.Status, r.FilingDeadline, r.Holds)
		}
	}
	late := func(b *Batch) { b.AsOf = "2027-03-02" }
	r := check(t, veteran(emergency()), late)
	stops(t, r, "filing_deadline", "2027-03-01")
	if !noted(r, "two years") {
		t.Error("does not mention the two years")
	}
	x := veteran(emergency())
	x.Payers[0].Contract = &Contract{Source: "VA rating letter, 38 CFR 17.126", FilingLimitDays: n(730)}
	ready(t, check(t, x, late))
	r = check(t, approvedByVA(veteran(discharge())), late)
	ready(t, r)
	if r.FilingDeadline != "2027-05-30" {
		t.Error(r.FilingDeadline)
	}
}

func TestVAPlannedTrip(t *testing.T) {
	ride := veteran(discharge())
	ride.PCS = nil
	stops(t, check(t, ride), "authorization", "VA must approve")
	c := ready(t, check(t, approvedByVA(ride)))
	if c.Authorization != "VA0001234567" {
		t.Error(c.Authorization)
	}
	old := approvedByVA(ride)
	old.Authorizations[0].ValidTo = "2026-11-30"
	stops(t, check(t, old), "authorization", "The trip is outside that")
}

func TestVAWithOtherCoverage(t *testing.T) {
	both := veteran(emergency())
	both.Payers = append(emergency().Payers, both.Payers...)
	stops(t, check(t, both), "payer_order", "The patient has VA and also Medicare Part B")

	both.PayerOrderProof = "VA rating letter: hip is service-connected"
	if c := ready(t, check(t, both)); c.Payer.Kind != Medicare { // the one listed first
		t.Error(c.Payer.Kind)
	}
	both.Payers[0], both.Payers[1] = both.Payers[1], both.Payers[0]
	if c := ready(t, check(t, both)); c.Payer.Kind != VA {
		t.Error(c.Payer.Kind)
	}

	both.PayerOrderProof = ""
	r := check(t, approvedByVA(both))
	c := ready(t, r)
	if c.Payer.Kind != VA || len(c.OtherPayers) != 0 || len(r.Fixes) == 0 {
		t.Errorf("Medicare is on a claim for a trip that VA approved: %+v", c.OtherPayers)
	}
}

func TestTricare(t *testing.T) {
	r := check(t, military(emergency())) // 9.31 miles
	c := ready(t, r)
	if c.Payer.FilingCode != "CH" || c.Lines[1].Units.String() != "9.4" || r.FilingDeadline != "2027-12-01" {
		t.Errorf("%+v %+v %s", c.Payer, c.Lines, r.FilingDeadline)
	}
	leap := Date("2028-02-29")
	if d := yearAfter(leap); d != "2029-02-28" {
		t.Error(d)
	}
	x := military(emergency())
	x.NearestAppropriate = nil
	stops(t, check(t, x), "origin_destination", "nearest facility")
	x.NearestAppropriate, x.TransportReason = F(), "specialized_care"
	stops(t, check(t, x), "origin_destination", "A nearer facility")
	x.Destination.MilitaryHospital = T()
	if r := check(t, x); r.Claim == nil || !noted(r, "military hospital") {
		t.Errorf("%+v", r.Holds)
	}
}

func TestTricareComesLast(t *testing.T) {
	x := military(emergency())
	x.Payers = append(x.Payers, emergency().Payers...)
	if c := ready(t, check(t, x)); c.Payer.Kind != Medicare || c.OtherPayers[0].Kind != Tricare {
		t.Error("Medicare must come before TRICARE")
	}
	x = military(emergency())
	x.Payers = append(x.Payers, Payer{Kind: TexasMedicaid, Name: "Texas Medicaid", OfficeAllyID: "TESTMCD", MemberID: "123456789", Active: T()})
	x.Payers[0], x.Payers[1] = x.Payers[1], x.Payers[0]
	if c := ready(t, check(t, x)); c.Payer.Kind != Tricare || c.OtherPayers[0].Kind != TexasMedicaid {
		t.Error("TRICARE must come before Medicaid")
	}
	x = military(emergency())
	x.Mileage = Mileage{Charted: q("9.3")}
	plan := commercial(emergency()).Payers[0]
	x.Payers = append(x.Payers, plan)
	if c := ready(t, check(t, x)); c.Payer.Kind != Commercial {
		t.Error("an insurance must come before TRICARE")
	}
	work := plan
	work.Kind, work.Name, work.CoversThisInjury = WorkersComp, "Pretend Comp", T()
	x.Payers = []Payer{x.Payers[0], work}
	if c := ready(t, check(t, x)); c.Payer.Kind != WorkersComp || len(c.OtherPayers) != 0 {
		t.Errorf("TRICARE is on a work injury claim: %+v", c.OtherPayers)
	}
}

func TestMilitaryWithoutATransport(t *testing.T) {
	x := military(emergency())
	x.Outcome = NoTransport
	r := check(t, x)
	stops(t, r, "level_of_service", "refused the ride")
	x.Care = Care{}
	if r = check(t, x); r.Status != NotBillable || !strings.Contains(r.Notes[0].Text, "TRICARE West does not pay for that") {
		t.Errorf("%+v", r)
	}
	x.Care, x.Outcome = emergency().Care, DiedBeforeCall
	if r = check(t, x); r.Status != NotBillable {
		t.Errorf("%+v", r)
	}
	v := veteran(emergency())
	v.Outcome = NoTransport
	if r = check(t, v); r.Status != NotBillable || r.Notes[0].Sources[0].ID != "va-emergency" {
		t.Errorf("%+v", r)
	}
}
