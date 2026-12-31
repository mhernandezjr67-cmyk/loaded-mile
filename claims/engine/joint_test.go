package engine

import "testing"

func TestHandedToAHelicopter(t *testing.T) {
	x := emergency()
	x.Destination = Place{Kind: "transfer_point", Name: "Pretend landing zone", Address: Address{"FM 1 at CR 2", "Exampleton", "TX", "77030"}}
	x.TransportReason = "specialized_care"
	stops(t, check(t, x), "origin_destination", "does not say whether an air ambulance")
	x.HandedToAir = F()
	stops(t, check(t, x), "origin_destination", "transfer point")
	x.HandedToAir, x.NearestAppropriate = T(), nil
	r := check(t, x)
	c := ready(t, r)
	if c.Lines[0].Modifiers[0] != "RI" || len(c.Lines) != 2 || !noted(r, "air ambulance bills its own part") {
		t.Errorf("%+v", c.Lines)
	}
}

func TestParamedicFromAnotherAgency(t *testing.T) {
	x := emergency()
	x.Crew = []CrewMember{{Name: "A. Bell", Level: "emt"}, {Name: "T. Lindqvist", Level: "emt"}, {Name: "J. Okafor", Level: "paramedic", FromAgency: "Pretend County ALS"}}
	x.Care = Care{ALSAssessmentBy: "J. Okafor", Procedures: []Procedure{{"Splinting", "T. Lindqvist"}, {"IV access", "J. Okafor"}}}
	x.Call.ALSAssessmentNeededByCall = T()
	before := len(x.Care.Procedures)
	r := check(t, x)
	if c := ready(t, r); c.Lines[0].HCPCS != "A0429" || !noted(r, "no written agreement") {
		t.Errorf("%+v", c.Lines)
	}
	if len(x.Care.Procedures) != before || x.Care.Procedures[1].Name != "IV access" {
		t.Error("the caller's record changed")
	}
	r = check(t, x, func(b *Batch) { b.Agencies[0].ALSAgreements = []string{" pretend county als "} })
	if c := ready(t, r); c.Lines[0].HCPCS != "A0427" || !noted(r, "ask to see the agreement") {
		t.Errorf("%+v", c.Lines)
	}
	x.Crew = x.Crew[1:] // a partner does not make up a crew
	stops(t, check(t, x), "record", "fewer than two crew members")
}
