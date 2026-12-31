package engine

import (
	"slices"
	"strings"
	"testing"
)

func withPrices(b *Batch) {
	for code, cents := range map[string]int64{"A0382": 4500, "A0398": 9000, "A0422": 6000, "A0424": 12000, "A0420": 5000} {
		b.Agencies[0].PricesCents[code] = cents
	}
	b.Agencies[0].BillsEveryoneForWaiting = T()
}

func lineCodes(c *Claim) string {
	out := []string{}
	for _, l := range c.Lines {
		out = append(out, l.HCPCS)
	}
	return strings.Join(out, " ")
}

func TestTexasMedicaidExtras(t *testing.T) {
	base := medicaid(emergency())
	base.Mileage = Mileage{Charted: q("9.3")}
	plain := ready(t, check(t, base, withPrices))
	if lineCodes(plain) != "A0429 A0425" {
		t.Fatal(lineCodes(plain)) // nothing charted
	}
	trip := base
	trip.Care.Medications = []Medication{{Name: "Oxygen", Route: "inhaled", Administrations: 1, DoneBy: "Ana Ruiz"}}
	c := ready(t, check(t, trip, withPrices))
	if lineCodes(c) != "A0429 A0425 A0382 A0422" || c.TotalCents != plain.TotalCents+4500+6000 {
		t.Fatalf("%s %d", lineCodes(c), c.TotalCents)
	}
	for _, l := range c.Lines {
		if !slices.Contains(l.Modifiers, "ET") || l.Route() == "" {
			t.Errorf("%s %v", l.HCPCS, l.Modifiers)
		}
	}
	// No price: the ride is still billed, and a note says what was left out.
	r := check(t, trip)
	if c = ready(t, r); lineCodes(c) != "A0429 A0425" || !noted(r, "no usable price") {
		t.Errorf("%s %+v", lineCodes(c), r.Notes)
	}
	// The crew's own word goes first.
	trip.Extras = &Extras{SuppliesUsed: F(), OxygenGiven: F()}
	if c = ready(t, check(t, trip, withPrices)); lineCodes(c) != "A0429 A0425" {
		t.Error(lineCodes(c))
	}
	trip.Extras = &Extras{SuppliesUsed: T(), AttendantReason: "Held the patient, who fought the crew", WaitingMinutes: 75, WaitingReason: "bridge out"}
	c = ready(t, check(t, trip, withPrices))
	if lineCodes(c) != "A0429 A0425 A0382 A0422 A0424 A0420" || c.Lines[5].Units != 2000 || c.Lines[5].ChargeCents != 10000 || c.Note != "WAIT 75 MIN bridge out" {
		t.Errorf("%s %+v %q", lineCodes(c), c.Lines[5], c.Note)
	}
	for want, change := range map[string]func(*Trip, *Batch){
		"charges every patient": func(_ *Trip, b *Batch) { b.Agencies[0].BillsEveryoneForWaiting = nil },
		"does not say why":      func(x *Trip, _ *Batch) { x.Extras.WaitingReason = "" },
		"characters":            func(x *Trip, _ *Batch) { x.Extras.WaitingReason = strings.Repeat("long story ", 5) },
		"higher than":           func(_ *Trip, b *Batch) { b.Agencies[0].PricesCents["A0420"] = 90000 },
	} {
		x := trip
		e := *trip.Extras
		x.Extras = &e
		r := check(t, x, withPrices, func(b *Batch) { change(&b.Trips[0], b) })
		if c := ready(t, r); strings.Contains(lineCodes(c), "A0420") || !noted(r, want) || c.Note != "" {
			t.Errorf("%s: %s %+v", want, lineCodes(c), r.Notes)
		}
	}
	x := trip
	x.Extras = &Extras{WaitingMinutes: 30, WaitingReason: "a train"}
	if c = ready(t, check(t, x, withPrices)); strings.Contains(lineCodes(c), "A0420") {
		t.Error("30 minutes is not a long wait")
	}
}

func TestExtrasForOthers(t *testing.T) {
	gave := []Medication{{Name: "Oxygen", Route: "inhaled", Administrations: 1, DoneBy: "Ana Ruiz"}}
	trip := emergency() // Medicare counts it in the ride
	trip.Care.Medications = gave
	if r := check(t, trip, withPrices); lineCodes(ready(t, r)) != "A0429 A0425" || noted(r, "A0422") {
		t.Errorf("%+v", r.Notes)
	}
	trip = commercial(emergency())
	trip.Care.Medications = gave
	if c := ready(t, check(t, trip, withPrices)); lineCodes(c) != "A0429 A0425" {
		t.Error(lineCodes(c))
	}
	terms := *trip.Payers[0].Contract
	terms.SeparateLines = []string{"A0422"}
	trip.Payers[0].Contract = &terms
	if c := ready(t, check(t, trip, withPrices)); lineCodes(c) != "A0429 A0425 A0422" {
		t.Error(lineCodes(c))
	}
	// The payer after it gets the same lines, even one that pays none of them.
	second := trip
	second.Payers = []Payer{trip.Payers[0], medicaid(emergency()).Payers[0]}
	second.Payers[0].Adjudication = &Adjudication{Date: "2026-12-10"}
	for _, l := range ready(t, check(t, trip, withPrices)).Lines {
		second.Payers[0].Adjudication.Lines = append(second.Payers[0].Adjudication.Lines, AdjudicatedLine{l.HCPCS, 0, []Adjustment{{"PR", "1", l.ChargeCents}}})
	}
	if c := ready(t, check(t, second, withPrices)); lineCodes(c) != "A0429 A0425 A0422" || c.Payer.Kind != TexasMedicaid {
		t.Error(lineCodes(c))
	}
	trip = star(emergency())
	trip.Care.Medications = gave
	if c := ready(t, check(t, trip, withPrices)); lineCodes(c) != "A0429 A0425 A0382 A0422" {
		t.Error(lineCodes(c))
	}

	// A planned trip: the approval must name the extra attendant.
	trip = star(discharge())
	trip.Extras = &Extras{AttendantReason: "The patient weighs 512 lb"}
	trip.Authorizations = []Authorization{{Kind: "plan", Number: "PA778", Decision: "approved", ValidFrom: "2026-11-01", ValidTo: "2026-12-31", RequestedBy: "physician"}}
	r := check(t, trip, withPrices)
	if c := ready(t, r); strings.Contains(lineCodes(c), "A0424") || !noted(r, "must cover the extra attendant") {
		t.Errorf("%s %+v", lineCodes(c), r.Notes)
	}
	trip.Authorizations[0].ExtraAttendant = T()
	if c := ready(t, check(t, trip, withPrices)); !strings.Contains(lineCodes(c), "A0424") {
		t.Error(lineCodes(c))
	}
}

// The patient chose a hospital farther away. Medicare pays the miles to the nearer
// one, and the rest go on a line of their own, for the patient.
func TestMilesPastTheNearest(t *testing.T) {
	sells := func(b *Batch) { b.Agencies[0].PricesCents["A0888"] = 1500 }
	x := emergency()
	x.NearestAppropriate, x.TransportReason, x.Mileage = F(), "near_family", Mileage{Charted: q("18.4")}
	x.NearestFacility = &NearerPlace{Name: "Pretend General", LoadedMiles: *q("9.3"), AnsweredBy: "Pat Example", Basis: "map", AnsweredOn: "2026-12-05"}
	r := check(t, x)
	if c := ready(t, r); lineCodes(c) != "A0429 A0425" || c.Lines[1].Units.String() != "9.3" || !noted(r, "give the agency a price for A0888") {
		t.Errorf("%s %+v", lineCodes(c), r.Notes)
	}
	r = check(t, x, sells)
	c := ready(t, r)
	if lineCodes(c) != "A0429 A0425 A0888" || !noted(r, "9.1 miles past it have a line") {
		t.Fatalf("%s %+v", lineCodes(c), r.Notes)
	}
	if l := c.Lines[2]; l.Units.String() != "9.1" || l.ChargeCents != 13650 || strings.Join(l.Modifiers, " ") != "RH GY" {
		t.Errorf("%+v", l)
	}
	if strings.Join(c.Lines[1].Modifiers, " ") != "RH" {
		t.Error(c.Lines[1].Modifiers)
	}
	if c = ready(t, check(t, x, sells, ownedByHospital)); strings.Join(c.Lines[2].Modifiers, " ") != "RH QN GY" {
		t.Error(c.Lines[2].Modifiers)
	}
	near := emergency() // nothing past the nearest, so no line
	if c = ready(t, check(t, near, sells)); lineCodes(c) != "A0429 A0425" {
		t.Error(lineCodes(c))
	}
	// The next payer gets the lines Medicare answered, with or without that one.
	for _, with := range []bool{true, false} {
		y := x
		y.Payers = append(slices.Clone(x.Payers), Payer{Kind: MedicareSupp, Name: "Pretend Supplement", OfficeAllyID: "TESTSUP", MemberID: "S1", Active: T(), FilingCode: "CI", Contract: &Contract{Source: "made up", FilingLimitDays: n(365)}})
		a := &Adjudication{Date: "2026-12-20"}
		first := ready(t, check(t, x, func(b *Batch) {
			if with {
				sells(b)
			}
		}))
		for _, l := range first.Lines {
			a.Lines = append(a.Lines, AdjudicatedLine{HCPCS: l.HCPCS, PaidCents: 0, Adjustments: []Adjustment{{"PR", "2", l.ChargeCents}}})
		}
		y.Payers[0].Adjudication = a
		r := check(t, y, sells, func(b *Batch) { b.AsOf = "2026-12-30" })
		if r.Claim == nil {
			t.Fatalf("%v: %+v", with, r.Holds)
		}
		if lineCodes(r.Claim) != lineCodes(first) || r.Claim.Payer.Kind != MedicareSupp {
			t.Errorf("%v: %s to %s", with, lineCodes(r.Claim), r.Claim.Payer.Name)
		}
	}
}
