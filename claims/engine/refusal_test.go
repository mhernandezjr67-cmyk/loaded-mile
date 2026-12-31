package engine

import (
	"slices"
	"strings"
	"testing"
)

func said(question string) []Answer {
	return []Answer{{Question: question, Basis: "the run report: a visit to the doctor", AnsweredBy: "R. Quill", AnsweredOn: "2026-12-12"}}
}

// A ride to a doctor's office, which Medicare never covers.
func toTheDoctor() Trip {
	t := discharge()
	t.Origin = Place{Kind: "residence", Name: "Home", Address: t.Destination.Address, IsPatientsHome: T()}
	t.Destination = Place{Kind: "physician_office", Name: "Bay Heart Clinic", Address: emergency().Destination.Address}
	return t
}

func TestMedicareIsAskedToRefuse(t *testing.T) {
	trip := toTheDoctor()
	r := check(t, trip)
	stops(t, r, "origin_destination", "does not list")
	if a := r.Holds[0].Ask; a == nil || a.What != AskNotCovered || !slices.Equal(a.TripIDs, []string{trip.TripID}) {
		t.Fatalf("%+v", r.Holds)
	}

	// No certification or authorization stands in the way of a refusal.
	trip.PCS, trip.Answers = nil, said(BillForDenial)
	trip.Call.Repetitive = T()
	c := ready(t, check(t, trip))
	for _, l := range c.Lines {
		if !slices.Equal(l.Modifiers, []string{"RP", "GY"}) {
			t.Errorf("%s %v", l.HCPCS, l.Modifiers)
		}
	}
	if c.PCSNote != "" || c.Authorization != "" {
		t.Errorf("%+v", c)
	}

	// Its refusal opens the way to the next payer, for the same miles.
	refused := &Adjudication{Date: "2026-12-14"}
	for _, l := range c.Lines {
		refused.Lines = append(refused.Lines, AdjudicatedLine{l.HCPCS, 0, []Adjustment{{"PR", "96", l.ChargeCents}}})
	}
	trip.Payers = []Payer{trip.Payers[0], medicaid(discharge()).Payers[0]}
	trip.Payers[0].Adjudication = refused
	trip.Authorizations = medicaid(discharge()).Authorizations
	if r = check(t, trip); !strings.Contains(holds(r), "prior authorization number") || strings.Contains(holds(r), "a judge has decided") {
		t.Errorf("%s", holds(r))
	}

	// Closed for good, on a person's word.
	trip = toTheDoctor()
	trip.Answers = said(NoMedicareClaim)
	if r = check(t, trip); r.Status != NotBillable || r.Claim != nil || len(r.Holds) != 0 || !noted(r, "may charge the patient") {
		t.Errorf("%s %s", r.Status, holds(r))
	}

	// The record was wrong and is put right: the answer no longer counts.
	for _, q := range []string{BillForDenial, NoMedicareClaim} {
		fixed := emergency()
		fixed.Answers = said(q)
		r = check(t, fixed)
		if c := ready(t, r); slices.Contains(c.Lines[0].Modifiers, "GY") || !noted(r, "now shows a covered trip") {
			t.Errorf("%s: %v %+v", q, c.Lines[0].Modifiers, r.Notes)
		}
	}
}

// Nothing in the chart says that a wheelchair van would not have done.
func TestNoNeedForAnAmbulance(t *testing.T) {
	trip := emergency()
	trip.Necessity.Reason = ""
	stops(t, check(t, trip), "medical_necessity", "does not say why")
	trip.Answers = said(BillForDenial)
	if c := ready(t, check(t, trip)); !slices.Contains(c.Lines[1].Modifiers, "GY") {
		t.Errorf("%+v", c.Lines)
	}
	trip.Answers = said(NoMedicareClaim)
	if r := check(t, trip); r.Status != NotBillable {
		t.Errorf("%s %s", r.Status, holds(r))
	}
	trip.Answers[0].AnsweredBy = ""
	if r := check(t, trip); r.Status != Held {
		t.Error("an answer with no name behind it counted")
	}
	// Another payer has its own rules.
	other := commercial(emergency())
	other.Necessity.Reason, other.Answers = "", said(NoMedicareClaim)
	stops(t, check(t, other), "medical_necessity", "does not say why")
}

// The plan pays for care without a transport, once Medicare has refused.
func TestRefusalOfCareWithoutATransport(t *testing.T) {
	x := treatedOnly(commercial(emergency()), NoLetters)
	x.Payers = append(emergency().Payers, x.Payers...)
	x.Payers[1].GroupPlan = &GroupPlan{CurrentEmployment: F()}
	if c := ready(t, check(t, x, billsAll)); c.Payer.Kind == Medicare {
		t.Error("Medicare was billed and nobody asked for that")
	}
	terms := *x.Payers[1].Contract
	terms.DenialFirst = T()
	x.Payers[1].Contract = &terms
	c := ready(t, check(t, x, billsAll))
	if c.Payer.Kind != Medicare || len(c.Lines) != 1 || c.Lines[0].HCPCS != "A0998" || !slices.Equal(c.Lines[0].Modifiers, []string{"GY"}) {
		t.Fatalf("%+v", c)
	}
	x.Payers[0].Adjudication = &Adjudication{Date: "2026-12-14", Lines: []AdjudicatedLine{{"A0998", 0, []Adjustment{{"PR", "96", 35000}}}}}
	if c = ready(t, check(t, x, billsAll)); c.Payer.Kind != Commercial || c.Payer.Position != "S" || len(c.Lines[0].Modifiers) != 0 || len(c.OtherPayers) != 1 {
		t.Errorf("%+v", c)
	}
}

// A hospital asks for the refusal with one code for the whole claim.
func TestHospitalAsksForARefusal(t *testing.T) {
	trip := toTheDoctor()
	trip.PCS, trip.Answers = nil, said(BillForDenial)
	trip.Attending = &Attending{"Moreau", "Elise", "9000000031"}
	c := ready(t, check(t, trip, ownedByHospital))
	if c.Institutional.Asks() || hospitalCodes(c.Institutional) != "c21" || !slices.Equal(c.Lines[0].Modifiers, []string{"RP", "QN"}) {
		t.Errorf("%+v %v", c.Institutional, c.Lines[0].Modifiers)
	}
}
