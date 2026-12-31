package engine

import (
	"strings"
	"testing"
)

func treatedOnly(t Trip, letters string) Trip {
	t.Outcome, t.NoTransportReason, t.Destination, t.Mileage = NoTransport, "refused_after_care", Place{}, Mileage{}
	c := *t.Payers[len(t.Payers)-1].Contract
	c.PaysNoTransport, c.LettersNoTransport = T(), letters
	t.Payers[len(t.Payers)-1].Contract = &c
	return t
}

func billsAll(b *Batch) {
	b.Agencies[0].BillsEveryoneForCare = T()
	b.Agencies[0].PricesCents["A0998"] = 35000
}

func TestCareWithoutATransport(t *testing.T) {
	r := check(t, treatedOnly(commercial(emergency()), NoLetters), billsAll)
	c := ready(t, r)
	if len(c.Lines) != 1 || c.Lines[0].HCPCS != "A0998" || len(c.Lines[0].Modifiers) != 0 || c.TotalCents != 35000 || c.Ambulance.Transported || c.Ambulance.TransportCode != "" || r.FilingDeadline == "" {
		t.Errorf("%+v %+v", c.Lines, c.Ambulance)
	}
	c = ready(t, check(t, treatedOnly(commercial(emergency()), PickupTwice), billsAll))
	if m := c.Lines[0].Modifiers; len(m) != 1 || m[0] != "RR" {
		t.Error(m)
	}
	r = check(t, treatedOnly(commercial(emergency()), ""), billsAll)
	stops(t, r, "modifiers", "Which one Meridian Health Plan wants")
	if len(r.Holds) != 1 || r.Holds[0].Ask == nil || r.Holds[0].Ask.What != AskLetters {
		t.Errorf("%+v", r.Holds)
	}
}

func TestCareWithoutATransportNeeds(t *testing.T) {
	for name, c := range map[string]struct {
		rule, text string
		change     func(*Trip, *Batch)
	}{
		"no reason":    {"level_of_service", "does not say whether the patient refused", func(x *Trip, _ *Batch) { x.NoTransportReason = "" }},
		"cancelled":    {"level_of_service", "does not say whether the patient refused", func(x *Trip, _ *Batch) { x.NoTransportReason = "cancelled" }},
		"no price":     {"claim_data", "no price for A0998", func(_ *Trip, b *Batch) { delete(b.Agencies[0].PricesCents, "A0998") }},
		"no signature": {"claim_data", "release information", func(x *Trip, _ *Batch) { x.Signature = nil }},
		"odd place":    {"modifiers", "No confirmed letter", func(x *Trip, _ *Batch) { x.Origin.Kind = "helipad" }},
		"too late":     {"filing_deadline", "filing deadline was", func(_ *Trip, b *Batch) { b.AsOf = "2027-12-01" }},
		"not active":   {"payer_order", "Nobody has confirmed", func(x *Trip, _ *Batch) { x.Payers[0].Active = nil }},
		"sent": {"duplicate", "already sent", func(x *Trip, b *Batch) {
			b.History = []PriorClaim{{ClaimID: ClaimID("BAY", "1001", "commercial/TESTMER/0"), AgencyID: "BAY", TripID: "1001", MemberID: "0RP51720486", DateOfService: "2026-12-01", HCPCS: "A0998", Status: "sent"}}
		}},
	} {
		x := treatedOnly(commercial(emergency()), PickupTwice)
		r := check(t, x, billsAll, func(b *Batch) { c.change(&b.Trips[0], b) })
		if r.Claim != nil {
			t.Errorf("%s: billed", name)
		}
		stops(t, r, c.rule, c.text)
	}
}

func TestNoCareNoBill(t *testing.T) {
	x := treatedOnly(commercial(emergency()), NoLetters)
	x.Care = Care{}
	if r := check(t, x, billsAll); r.Status != NotBillable {
		t.Errorf("%+v", r)
	}
}

func TestTricareCareWithoutATransport(t *testing.T) {
	x := treatedOnly(military(emergency()), NoLetters)
	c := ready(t, check(t, x, billsAll))
	if c.Payer.Kind != Tricare || c.Lines[0].HCPCS != "A0998" {
		t.Errorf("%+v", c)
	}
	stops(t, check(t, x), "level_of_service", "bills every patient")

	// Medicare pays for rides only, so TRICARE is billed without it.
	x.Payers = append(emergency().Payers, x.Payers...)
	r := check(t, x, billsAll)
	c = ready(t, r)
	if c.Payer.Kind != Tricare || c.Payer.Position != "P" || len(c.OtherPayers) != 0 || c.ClaimID != r.ClaimID || !noted(r, "Medicare Part B pays only for a transport") {
		t.Errorf("%+v", c)
	}
}

func TestAnotherPlanInFront(t *testing.T) {
	x := treatedOnly(military(emergency()), NoLetters)
	first := commercial(emergency()).Payers[0]
	first.Contract.PaysNoTransport = F()
	x.Payers = append(x.Payers, first)
	stops(t, check(t, x, billsAll), "payer_order", "comes first and does not pay")
	first.Contract.PaysNoTransport = T()
	first.Contract.LettersNoTransport = NoLetters
	first.Adjudication = &Adjudication{Date: "2026-12-10", Lines: []AdjudicatedLine{{"A0998", 35000, nil}}}
	x.Payers[1] = first
	stops(t, check(t, x, billsAll), "payer_order", "An earlier payer has answered")
}

func TestLettersAreChecked(t *testing.T) {
	raw := `{"as_of":"2026-12-18","agencies":[{"agency_id":"A"}],"trips":[{"agency_id":"A","trip_id":"1","payers":[{"contract":{"letters_without_transport":"RR"}}]}]}`
	if _, err := ReadBatch(strings.NewReader(raw)); err == nil || !strings.Contains(err.Error(), "pickup_twice") {
		t.Error(err)
	}
}
