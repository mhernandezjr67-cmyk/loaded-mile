package engine

import (
	"strings"
	"testing"
)

// texasDay is a dialysis morning and the ride home, plus helpers to change it.
func texasDay() (*Batch, *Trip, *Trip) {
	out := medicaid(dialysis())
	out.Mileage.Charted, out.PickupTime, out.DropoffTime = q("9.3"), "07:10", "07:40"
	out.Authorizations = []Authorization{{Kind: "texas_medicaid", Number: "PAN1", Decision: "approved", ValidFrom: "2026-11-15", ValidTo: "2027-01-13", RequestedBy: "facility"}}
	home := out
	home.TripID, home.PickupTime, home.DropoffTime = "1003R", "12:15", "12:50"
	home.Origin, home.Destination = out.Destination, out.Origin
	home.Mileage.Charted = q("9.8")
	home.Diagnoses = []string{"N18.6", "M25.551"}
	home.TransportReason = "nearest_facility"
	b := &Batch{AsOf: "2026-12-18", TestData: true, JoinTexasDays: true, Agencies: []Agency{sampleAgency()}, Trips: []Trip{home, out}} // written down in the wrong order
	return b, &b.Trips[1], &b.Trips[0]
}

func TestTexasDayGoesOnOneClaim(t *testing.T) {
	b, _, _ := texasDay()
	rep := b.Check()
	home, out := rep.Results[0], rep.Results[1]
	c := ready(t, out)
	if rep.Counts.Ready != 2 || home.Claim != nil || home.BilledWith != "1003" || home.ClaimID != c.ClaimID || !noted(home, "on the claim of trip 1003") || !noted(out, "also carries trip 1003R") {
		t.Fatalf("%+v\n%+v", rep.Counts, home)
	}
	if len(c.Lines) != 4 || len(c.Trips) != 2 || strings.Join(c.TripIDs(), " ") != "1003 1003R" {
		t.Fatalf("%+v", c)
	}
	alone := int64(0)
	for _, trip := range b.Trips {
		alone += ready(t, check(t, trip)).TotalCents
	}
	sum := int64(0)
	for i, l := range c.Lines {
		sum += l.ChargeCents
		if want := []string{"1003", "1003", "1003R", "1003R"}[i]; l.TripID != want {
			t.Errorf("line %d is for %s", i, l.TripID)
		}
	}
	if c.TotalCents != alone || sum != alone {
		t.Errorf("total %d, lines %d, trips alone %d", c.TotalCents, sum, alone)
	}
	if c.Lines[3].Units.String() != "9.8" || c.Lines[2].Modifiers[0] != "JR" || c.Trips[1].Ambulance.Miles.String() != "9.8" {
		t.Errorf("%+v", c.Lines)
	}
	if strings.Join(c.Diagnoses, " ") != "M25551 N186" || len(c.Trips[1].Diagnoses) != 2 || c.Trips[1].Diagnoses[0] != 2 || c.Trips[1].Diagnoses[1] != 1 {
		t.Errorf("%v %+v", c.Diagnoses, c.Trips)
	}
	b.JoinTexasDays = false
	if r := b.Check(); r.Counts.Held != 2 {
		t.Errorf("without asking for it, the old way: %+v", r.Counts)
	}
}

func TestTexasDayWaitsForItsOtherTrip(t *testing.T) {
	b, out, _ := texasDay()
	out.Necessity.Reason = ""
	rep := b.Check()
	if h := holds(rep.Results[0]); rep.Counts.Held != 2 || !strings.Contains(h, "this trip waits. Trip 1003 of the same day is held: The chart does not say why") {
		t.Fatal(h)
	}
	b.AsOf = "2027-02-18" // the last day is 2027-03-08, still 18 days away
	if rep = b.Check(); rep.Counts.Ready != 0 {
		t.Errorf("%+v", rep.Counts)
	}
	b.AsOf = "2027-02-25" // 11 days
	rep = b.Check()
	if c := ready(t, rep.Results[0]); len(c.Trips) != 0 || !noted(rep.Results[0], "no longer waits") {
		t.Errorf("%+v", c)
	}
	// A trip that turned out to have nothing to bill holds nobody up.
	b.AsOf = "2026-12-18"
	out.Outcome = NoTransport
	if rep = b.Check(); rep.Counts.Ready != 1 || rep.Counts.NotBillable != 1 {
		t.Errorf("%+v %s", rep.Counts, holds(rep.Results[0]))
	}
}

func TestTexasDayTwins(t *testing.T) {
	b, out, home := texasDay()
	*home = *out
	home.TripID, home.PickupTime = "1003X", "07:15"
	rep := b.Check()
	h := rep.Results[0].Holds
	if rep.Counts.Held != 2 || len(h) != 1 || h[0].Ask == nil || h[0].Ask.What != SeparateTrips || strings.Join(h[0].Ask.TripIDs, " ") != "1003X 1003" {
		t.Fatalf("%+v", h)
	}
	home.Answers = []Answer{{Question: SeparateTrips, TripIDs: []string{"1003"}, Basis: "two run reports", AnsweredBy: "R. Quill", AnsweredOn: "2026-12-10"}}
	rep = b.Check()
	if c := rep.Results[1].Claim; c == nil || len(c.Trips) != 2 || !noted(rep.Results[0], "may need an appeal") {
		t.Errorf("%+v", rep.Results[1])
	}
	home.Answers[0].Question = CopyOf
	if rep = b.Check(); rep.Counts.Ready != 1 || rep.Counts.NotBillable != 1 || len(rep.Results[1].Claim.Trips) != 0 {
		t.Errorf("%+v", rep.Counts)
	}
}

func TestTexasDayThatDoesNotFit(t *testing.T) {
	for want, change := range map[string]func(*Trip){
		"a different patient name": func(x *Trip) { x.Patient.FirstName = "Denice" },
		"a different accident":     func(x *Trip) { x.Accident = &Accident{Kind: "other", Date: "2026-12-01"} },
		"a different assignment":   func(x *Trip) { s := *x.Signature; s.AssignsBenefits = F(); x.Signature = &s },
		"more than 12 diagnosis": func(x *Trip) {
			x.Diagnoses = strings.Fields("R07.9 R06.02 R50.9 R55 R42 R11.0 R10.9 R53.1 R41.82 R56.9 R00.2 R04.0")
		},
		"a different policy holder": func(x *Trip) { x.Payers = append(emergencyPaid(x), x.Payers...) },
	} {
		b, _, home := texasDay()
		change(home)
		rep := b.Check()
		if rep.Counts.Held != 2 || !strings.Contains(holds(rep.Results[0]), want) {
			t.Errorf("want %q: %+v %s", want, rep.Counts, holds(rep.Results[0]))
		}
	}
	// Too many lines.
	b, out, _ := texasDay()
	b.Trips = b.Trips[1:]
	kinds := []string{"residence", "custodial_facility", "hospital", "skilled_nursing", "dialysis_center", "diagnostic_site", "physician_office", "hospital_dialysis"}
	base := *out
	for i := range 16 {
		x := base
		x.TripID = "L" + string(rune('A'+i))
		x.Origin.Kind, x.Destination.Kind = kinds[i%8], kinds[(i/8+i+1)%8]
		b.Trips = append(b.Trips, x)
	}
	for _, r := range b.Check().Results {
		if r.Status == Ready {
			t.Fatalf("%s went", r.TripID)
		}
	}
}

func emergencyPaid(x *Trip) []Payer {
	c := commercial(*x).Payers[0]
	c.Adjudication = &Adjudication{Date: "2026-12-10", Lines: []AdjudicatedLine{{"A0428", 87500, nil}, {"A0425", 21560, nil}}}
	c.FilingCode = "CI"
	return []Payer{c}
}

// The same plan paid both rides on different days.
func TestTexasDayAfterAnotherPayer(t *testing.T) {
	b, out, home := texasDay()
	home.Payers = append(emergencyPaid(home), home.Payers...)
	first := emergencyPaid(out)
	first[0].Adjudication = &Adjudication{Date: "2026-12-14", Lines: []AdjudicatedLine{{"A0428", 87500, nil}, {"A0425", 20460, nil}}}
	out.Payers = append(first, out.Payers...)
	c := ready(t, b.Check().Results[1])
	a := c.OtherPayers[0].Adjudication
	if len(a.Lines) != 4 || len(a.Dates) != 4 || a.Dates[0] != "2026-12-14" || a.Dates[3] != "2026-12-10" || a.Date != "2026-12-14" {
		t.Errorf("%+v", a)
	}
}

func TestTexasDayInHistory(t *testing.T) {
	b, _, _ := texasDay()
	c := b.Check().Results[1].Claim
	for _, id := range c.TripIDs() {
		b.History = append(b.History, PriorClaim{ClaimID: c.ClaimID, AgencyID: "BAY", TripID: id, MemberID: "012345678", DateOfService: "2026-12-01", HCPCS: "A0428", RouteModifier: "RJ", Status: "sent"})
	}
	if rep := b.Check(); rep.Counts.Ready != 0 || !strings.Contains(holds(rep.Results[0]), "already sent on claim "+c.ClaimID) {
		t.Errorf("%+v %s", rep.Counts, holds(rep.Results[0]))
	}
	// Another agency's trip that day is its own affair.
	b.History = []PriorClaim{{ClaimID: "X", AgencyID: "GUL", TripID: "9", MemberID: "012345678", DateOfService: "2026-12-01", HCPCS: "A0427", RouteModifier: "SH", Status: "accepted"}}
	if rep := b.Check(); rep.Counts.Ready != 2 {
		t.Errorf("%+v %s", rep.Counts, holds(rep.Results[0]))
	}
}

// One ride is through with the first plan and the other is not. Alone, the second
// could never join: after a Medicare Advantage plan the second version of a claim
// goes only on paper.
func TestTexasDayWaitsForTheFirstPayer(t *testing.T) {
	b, out, home := texasDay()
	home.Payers = append(emergencyPaid(home), home.Payers...)
	first := emergencyPaid(out)
	first[0].Adjudication = nil
	out.Payers = append(first, out.Payers...)
	rep := b.Check()
	if c := ready(t, rep.Results[1]); c.Payer.Kind != Commercial {
		t.Error(c.Payer)
	}
	stops(t, rep.Results[0], "duplicate", "this trip waits. Trip 1003 of the same day goes to Meridian Health Plan first.")
	b.History = []PriorClaim{{ClaimID: rep.Results[1].ClaimID, AgencyID: out.AgencyID, TripID: out.TripID, MemberID: first[0].MemberID, DateOfService: out.DateOfService, HCPCS: "A0428", RouteModifier: "RJ", Status: "sent"}}
	stops(t, b.Check().Results[0], "duplicate", "goes to Meridian Health Plan first") // also while that claim is on its way
	b.AsOf = "2027-03-05"                                                             // 95 days after the plan's answer is 2027-03-15
	r := b.Check().Results[0]
	if c := ready(t, r); c.Payer.Kind != TexasMedicaid || !noted(r, "no longer waits") {
		t.Errorf("%+v", r.Notes)
	}
	b.AsOf, b.JoinTexasDays = "2026-12-18", false
	ready(t, b.Check().Results[0])
}

// The same facts, read from two records, are the same facts.
func TestTexasDaySameEarlierPayer(t *testing.T) {
	both := func(change func(*Payer, bool)) (*Batch, *Report) {
		b, out, home := texasDay()
		for i, x := range []*Trip{out, home} {
			p := commercial(*x).Payers[0]
			p.FilingCode, p.Phone, p.Address = "CI", "5125550143", &Address{Street: "12 Example Way", City: "Austin", State: "TX", Zip: "787010001"}
			change(&p, i == 0)
			medicaid := x.Payers[0]
			medicaid.Address = &Address{Street: "1 Example Road", City: "Austin", State: "TX", Zip: "787020001"}
			x.Payers = []Payer{p, medicaid}
		}
		return b, b.Check()
	}
	call := func(on Date) *PhoneDenial {
		return &PhoneDenial{On: on, SpokeWith: "Marla Dent", Reason: "coverage ended"}
	}
	_, rep := both(func(p *Payer, _ bool) { p.PhoneDenial = call("2026-12-10") })
	if c := ready(t, rep.Results[1]); len(c.Trips) != 2 || c.OtherPayers[0].PhoneDenial.On != "2026-12-10" {
		t.Errorf("%+v", c)
	}
	_, rep = both(func(p *Payer, first bool) {
		if p.PhoneDenial = call("2026-12-10"); first {
			p.PhoneDenial = call("2026-12-11")
		}
	})
	stops(t, rep.Results[0], "duplicate", "denied the trips in two calls")
	_, rep = both(func(p *Payer, first bool) {
		if p.PhoneDenial = call("2026-12-10"); first {
			p.PhoneDenial, p.Adjudication = nil, &Adjudication{Date: "2026-12-14", Lines: []AdjudicatedLine{{"A0428", 87500, nil}, {"A0425", 20460, nil}}}
		}
	})
	stops(t, rep.Results[0], "duplicate", "has answered one of the trips and not the other")
	// Billed on two days and silent since: the later day counts for both.
	b, _ := both(func(p *Payer, first bool) {
		if p.BilledOn = "2026-12-03"; first {
			p.BilledOn = "2026-12-05"
		}
	})
	b.AsOf, b.OnPaper = "2027-04-01", true
	rep = b.Check()
	if c := ready(t, rep.Results[1]); len(c.Trips) != 2 || c.OtherPayers[0].BilledOn != "2026-12-05" {
		t.Errorf("%+v", c)
	}
}

// Limits, each tried at its last good value and one past it.
func TestTexasDayLimits(t *testing.T) {
	joined := func(change func(b *Batch, out, home *Trip)) *Report {
		b, out, home := texasDay()
		change(b, out, home)
		return b.Check()
	}
	dx := strings.Fields("N18.6 R07.9 R06.02 R50.9 R55 R42 R11.0 R10.9 R53.1 R41.82 R56.9 R00.2")
	rep := joined(func(_ *Batch, _, home *Trip) { home.Diagnoses = dx[:11] }) // M25.551 is the other trip's own
	if c := ready(t, rep.Results[1]); len(c.Diagnoses) != 12 || len(c.Trips[1].Diagnoses) != 4 {
		t.Errorf("%v %v", c.Diagnoses, c.Trips[1].Diagnoses)
	}
	stops(t, joined(func(_ *Batch, _, home *Trip) { home.Diagnoses = dx }).Results[0], "duplicate", "more than 12 diagnosis codes")

	// The last day to file is 2027-03-08.
	for asOf, goes := range map[Date]bool{"2027-02-21": false, "2027-02-22": true} {
		rep := joined(func(b *Batch, out, _ *Trip) { b.AsOf, out.Necessity.Reason = asOf, "" })
		if got := rep.Results[0].Claim != nil; got != goes {
			t.Errorf("%s: goes %v, deadline %s", asOf, got, rep.Results[0].FilingDeadline)
		}
	}

	// Notes of both trips share the claim's one note, when they fit.
	note := func(a, b string) string { return joinedNote(a, b) }
	for _, x := range [][3]string{{"", "", ""}, {"A", "", "A"}, {"", "B", "B"}, {"A", "A", "A"}, {"A", "B", "A. B"}, {strings.Repeat("a", 10), strings.Repeat("b", tmhpNote-12), strings.Repeat("a", 10) + ". " + strings.Repeat("b", tmhpNote-12)}, {strings.Repeat("a", 10), strings.Repeat("b", tmhpNote-11), "Their notes do not fit"}} {
		if got := note(x[0], x[1]); !strings.HasPrefix(got, x[2]) || x[2] == "" && got != "" {
			t.Errorf("%q and %q: %q", x[0], x[1], got)
		}
	}

	// Two authorizations: each beside its trip, and a word about it.
	two := joined(func(_ *Batch, out, home *Trip) {
		home.Authorizations = append([]Authorization(nil), home.Authorizations...)
		home.Authorizations[0].Number = "PAN2"
	})
	if c := ready(t, two.Results[1]); c.Trips[0].Authorization != "PAN1" || c.Trips[1].Authorization != "PAN2" || !noted(two.Results[1], "different authorizations") {
		t.Errorf("%+v", c.Trips)
	}
	if one := joined(func(*Batch, *Trip, *Trip) {}); noted(one.Results[1], "different authorizations") {
		t.Error("the trips have the same number")
	}

	// The same minute: the trip numbers decide, whichever way the records came.
	for _, turn := range []bool{false, true} {
		rep := joined(func(b *Batch, out, home *Trip) {
			if home.PickupTime = out.PickupTime; turn {
				b.Trips[0], b.Trips[1] = b.Trips[1], b.Trips[0]
			}
		})
		for _, r := range rep.Results {
			if r.Claim != nil && strings.Join(r.Claim.TripIDs(), " ") != "1003 1003R" {
				t.Errorf("%v", r.Claim.TripIDs())
			}
		}
	}
}

func joinedNote(a, b string) string {
	c, o := &Claim{Note: a}, &Claim{Note: b}
	if why := c.add(o); why != "" {
		return why
	}
	return c.Note
}
