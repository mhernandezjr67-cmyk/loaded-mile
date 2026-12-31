package engine

import (
	"strings"
	"testing"
)

// Tests for the problems found by the world folder (world/BUGS.md).

func advantage(t Trip) Trip {
	t.Payers = []Payer{{Kind: MedicareAdvantage, Name: "Mesquite Advantage", OfficeAllyID: "TESTMA", MemberID: "0MA5172048", Active: T(), FilingCode: "16",
		Contract: &Contract{Source: "Mesquite contract, section 7", FilingLimitDays: n(180), AuthForNonEmergency: F(), PCSForNonEmergency: T()}}}
	t.Mileage = Mileage{Charted: q("9.3")}
	return t
}

func noted(r Result, text string) bool {
	for _, n := range r.Notes {
		if strings.Contains(n.Text, text) && len(n.Sources) > 0 {
			return true
		}
	}
	return false
}

// Bug 6: a Medicare Advantage dialysis ride on a certification that ran out.
func TestPlanCertificationRunsOut(t *testing.T) {
	ride := advantage(dialysis()) // 2026-12-01
	ready(t, check(t, ride))
	for _, c := range []struct {
		name, signed, want string
		change             func(*Trip)
	}{
		{"60 days", "2026-10-02", "", func(*Trip) {}},
		{"61 days", "2026-10-01", "61 days before the trip. The limit is 60", func(*Trip) {}},
		{"contract gives 90", "2026-10-01", "", func(x *Trip) { x.Payers[0].Contract.PCSRepeatDays = n(90) }},
		{"contract gives 30", "2026-10-30", "The limit is 30", func(x *Trip) { x.Payers[0].Contract.PCSRepeatDays = n(30) }},
		{"nobody said it repeats", "2026-10-01", "does not say whether this was a repeating trip", func(x *Trip) { x.Call.Repetitive = nil }},
		{"nobody said, but it is fresh", "2026-11-20", "", func(x *Trip) { x.Call.Repetitive = nil }},
		{"one ride", "2026-10-01", "", func(x *Trip) { x.Call.Repetitive = F() }},
		{"nurse signed", "2026-11-20", "attending physician's own signature", func(x *Trip) { x.PCS.SignerRole = "registered_nurse" }},
		{"plan wants none", "2026-10-01", "", func(x *Trip) { x.Payers[0].Contract.PCSForNonEmergency = F() }},
	} {
		trip := advantage(dialysis())
		pcs := *trip.PCS
		pcs.SignedDate = Date(c.signed)
		trip.PCS = &pcs
		c.change(&trip)
		r := check(t, trip)
		if c.want == "" && r.Status != Ready || c.want != "" && !strings.Contains(holds(r), c.want) {
			t.Errorf("%s: %s %s", c.name, r.Status, holds(r))
		}
	}
	// The history can prove the schedule when the record says it was one ride.
	trip := advantage(dialysis())
	trip.Call.Repetitive = F()
	trip.PCS.SignedDate = "2026-09-01"
	r := check(t, trip, func(b *Batch) {
		for i, d := range []Date{"2026-11-23", "2026-11-23", "2026-11-25", "2026-11-25", "2026-11-28", "2026-11-28"} {
			b.History = append(b.History, PriorClaim{ClaimID: "H" + string(rune('0'+i)), AgencyID: "BAY", TripID: "h" + string(rune('0'+i)), MemberID: "0MA5172048", DateOfService: d, HCPCS: "A0428", RouteModifier: "RJ", Status: "accepted"})
		}
	})
	if f := fixed(r, "call.repetitive"); f == nil || f.Rule != "pcs" || !strings.Contains(holds(r), "The limit is 60") {
		t.Errorf("%+v %s", f, holds(r))
	}
	// A commercial plan has no such limit unless its contract gives one.
	other := commercial(dialysis())
	other.Payers[0].Contract.PCSForNonEmergency, other.PCS.SignedDate = T(), "2026-09-01"
	ready(t, check(t, other))
	other.Payers[0].Contract.PCSRepeatDays = n(60)
	if r := check(t, other); !strings.Contains(holds(r), "The limit is 60") {
		t.Error(holds(r))
	}
}

// Bug 12: calls without a transport.
func TestNoTransportByPayer(t *testing.T) {
	for _, o := range []string{NoTransport, DiedBeforeCall} {
		trip := medicaid(emergency())
		trip.Outcome = o
		if r := check(t, trip); r.Status != NotBillable || len(r.Notes) == 0 || r.Notes[0].Sources[0].ID != "tx-no-transport" {
			t.Errorf("texas %s: %s %s", o, r.Status, holds(r))
		} else if (o == NoTransport) != noted(r, "signed acknowledgment") {
			t.Errorf("texas %s: %+v", o, r.Notes)
		}
		plan := commercial(emergency())
		plan.Outcome = o
		if r := check(t, plan); r.Status != Held || !strings.Contains(holds(r), "Whether Meridian Health Plan pays for that is not on file") {
			t.Errorf("silent contract %s: %s", o, holds(r))
		}
		plan.Payers[0].Contract.PaysNoTransport = F()
		if r := check(t, plan); r.Status != NotBillable {
			t.Errorf("contract says no, %s: %s", o, holds(r))
		}
		plan.Payers[0].Contract.PaysNoTransport = T()
		if r := check(t, plan); r.Status != Held {
			t.Errorf("a plan that pays was closed, %s", o)
		}
		plan.Payers[0].Contract.PaysNoTransport, plan.Payers[0].Contract.Source = F(), ""
		if r := check(t, plan); r.Status != Held {
			t.Errorf("a term with no source was believed, %s", o)
		}
	}
	// One payer that may pay keeps the whole trip with a person.
	trip := medicaid(emergency())
	trip.Outcome = NoTransport
	trip.Payers = append(trip.Payers, commercial(emergency()).Payers...)
	if r := check(t, trip); r.Status != Held {
		t.Error(r.Status)
	}
}

// Bug 13, first half: a hospital transfer Texas Medicaid wants a reason for.
func TestTexasTransferSaysWhatWasLacking(t *testing.T) {
	trip := medicaid(discharge())
	trip.Destination.Kind, trip.Mileage.Charted = "hospital", q("9.3")
	trip.Authorizations = []Authorization{{Kind: "texas_medicaid", Number: "TESTPAN1", Decision: "approved", ValidFrom: "2026-11-15", ValidTo: "2027-01-13", RequestedBy: "facility"}}
	trip.ServiceLacked = " cardiac  catheterization "
	r := check(t, trip)
	if c := ready(t, r); c.Note != "1ST HOSP LACKED cardiac catheterization" || !noted(r, "Confirm with TMHP") {
		t.Errorf("%q %+v", c.Note, r.Notes)
	}
	trip.ServiceLacked = strings.Repeat("a long story ", 9)
	if r := check(t, trip); !strings.Contains(holds(r), "must fit in 24 characters") {
		t.Error(holds(r))
	}
	trip.Payers = discharge().Payers // nobody else gets the note
	trip.ServiceLacked = "cardiac catheterization"
	if c := ready(t, check(t, trip)); c.Note != "" {
		t.Error(c.Note)
	}
}

// Bug 16: Texas Medicaid pays only the share after a Medicare payer.
func TestMedicaidAfterMedicareNeedsNoAuthorization(t *testing.T) {
	base := func(kind string) Trip {
		trip := advantage(discharge())
		trip.Payers[0].Kind = kind
		if kind == Medicare {
			trip.Payers[0].FilingCode = "MB"
		}
		trip.Payers[0].Adjudication = &Adjudication{Date: "2026-12-10", Lines: []AdjudicatedLine{
			{"A0428", 70000, []Adjustment{{"PR", "2", 17500}}}, {"A0425", 0, []Adjustment{{"PR", "1", 20460}}}}}
		trip.Payers = append(trip.Payers, medicaid(discharge()).Payers...)
		return trip
	}
	for _, kind := range []string{Medicare, MedicareAdvantage} {
		r := check(t, base(kind), func(b *Batch) { b.OnPaper = kind == Medicare })
		if ready(t, r); !noted(r, "STAR+PLUS") {
			t.Errorf("%s: %+v", kind, r.Notes)
		}
	}
	for name, change := range map[string]func(*Trip){
		"star plus": func(x *Trip) { x.Payers[1].StarPlus = T() },
		"denied": func(x *Trip) {
			x.Payers[0].Adjudication.Lines[0] = AdjudicatedLine{"A0428", 0, []Adjustment{{"CO", "50", 87500}}}
		},
		"patient owes a noncovered line": func(x *Trip) {
			x.Payers[0].Adjudication.Lines[0] = AdjudicatedLine{"A0428", 0, []Adjustment{{"PR", "96", 87500}}}
		},
		"first payer is not medicare": func(x *Trip) {
			x.Payers[0].Kind, x.Payers[0].FilingCode = Commercial, "CI"
		},
	} {
		trip := base(MedicareAdvantage)
		change(&trip)
		if r := check(t, trip); !strings.Contains(holds(r), "needs a prior authorization number") {
			t.Errorf("%s: %s %s", name, r.Status, holds(r))
		}
	}
}

// Bug 18: a person's answer must settle the question for good.
func TestAnswersSettleTwinTrips(t *testing.T) {
	one := emergency()
	two := one
	two.TripID = "1001b"
	batch := func(trips ...Trip) *Batch {
		return &Batch{AsOf: "2026-12-18", TestData: true, Agencies: []Agency{sampleAgency()}, Trips: trips}
	}
	if r := batch(one, two).Check(); r.Counts.Held != 2 {
		t.Fatalf("%+v", r.Counts)
	}
	yes := Answer{Question: SeparateTrips, TripIDs: []string{"1001"}, Basis: "two run reports, 09:00 and 17:20", AnsweredBy: "R. Quill", AnsweredOn: "2026-12-10"}
	said := func(a Answer) Trip { x := two; x.Answers = []Answer{a}; return x }
	for _, order := range [][]Trip{{one, said(yes)}, {said(yes), one}} {
		rep := batch(order...).Check()
		if rep.Counts.Ready != 2 || !noted(rep.Results[0], "R. Quill confirmed") || !noted(rep.Results[1], "R. Quill confirmed") {
			t.Errorf("%+v %s", rep.Counts, holds(rep.Results[0]))
		}
	}
	for name, spoil := range map[string]func(*Answer){
		"no name": func(a *Answer) { a.AnsweredBy = " " }, "no reason": func(a *Answer) { a.Basis = "" }, "no day": func(a *Answer) { a.AnsweredOn = "" },
		"future": func(a *Answer) { a.AnsweredOn = "2027-01-01" }, "other trip": func(a *Answer) { a.TripIDs = []string{"77"} }, "other question": func(a *Answer) { a.Question = SignerIsNotCrew },
	} {
		a := yes
		spoil(&a)
		if r := batch(one, said(a)).Check(); r.Counts.Held != 2 {
			t.Errorf("%s was taken as an answer", name)
		}
	}
	// A third copy nobody spoke for still stops.
	three := one
	three.TripID = "1001c"
	if r := batch(one, said(yes), three).Check(); r.Results[2].Status != Held {
		t.Errorf("%+v", r.Counts)
	}
	// The same against a claim that already went.
	h := PriorClaim{ClaimID: "X", AgencyID: "BAY", TripID: "1001", MemberID: "0K41RT7WE29", DateOfService: "2026-12-01", HCPCS: "A0429", RouteModifier: "RH", Status: "accepted"}
	past := func(b *Batch) { b.History = []PriorClaim{h} }
	if r := check(t, two, past); r.Status != Held {
		t.Error("the copy went")
	}
	ready(t, check(t, said(yes), past))
	// No answer lets the very same claim go twice, or splits a Texas Medicaid day.
	again := said(yes)
	again.Answers[0].TripIDs = []string{"1001", "1001b"}
	h2 := h
	h2.TripID, h2.ClaimID = "1001b", check(t, again).ClaimID
	if r := check(t, again, func(b *Batch) { b.History = []PriorClaim{h2} }); !strings.Contains(holds(r), "already sent") {
		t.Error(holds(r))
	}
	tx1, tx2 := medicaid(one), medicaid(said(yes))
	tx1.Mileage.Charted, tx2.Mileage.Charted = q("9.3"), q("9.3")
	if r := batch(tx1, tx2).Check(); r.Counts.Held != 2 {
		t.Errorf("texas: %+v", r.Counts)
	}
}

// Bug 18: the miles stop at a nearer facility.
func TestMilesStopAtTheNearerFacility(t *testing.T) {
	near := NearerPlace{Name: "Bay Clinic Hospital", LoadedMiles: *q("4.21"), Basis: "map, main entrance", AnsweredBy: "R. Quill", AnsweredOn: "2026-12-10"}
	trip := emergency()
	trip.NearestAppropriate, trip.TransportReason = F(), "preferred_physician"
	if r := check(t, trip); !strings.Contains(holds(r), "Add its name and its loaded miles") {
		t.Fatal(holds(r))
	}
	trip.NearestFacility = &near
	r := check(t, trip)
	c := ready(t, r)
	if c.Ambulance.Miles.String() != "4.3" || c.Lines[1].Units.String() != "4.3" || c.Lines[1].ChargeCents != 9460 || !noted(r, "5.1 miles past it are not on this claim") {
		t.Errorf("%v %+v %+v", c.Ambulance.Miles, c.Lines, r.Notes)
	}
	texas := medicaid(trip)
	texas.Mileage.Charted = q("9.3")
	n42 := near
	n42.LoadedMiles = *q("4.2")
	texas.NearestFacility = nil
	if r := check(t, texas); !strings.Contains(holds(r), "Texas Medicaid pays the miles only to that one") {
		t.Error("Texas Medicaid was billed all the miles: ", holds(r))
	}
	texas.NearestFacility = &n42
	if c := ready(t, check(t, texas)); c.Lines[1].Units.String() != "4.2" {
		t.Errorf("%+v", c.Lines)
	}
	for want, change := range map[string]func(*Trip, *NearerPlace){
		"One of them is wrong":               func(_ *Trip, p *NearerPlace) { p.LoadedMiles = *q("9.31") },
		"what they are based on":             func(_ *Trip, p *NearerPlace) { p.Basis = "" },
		"who answered and when":              func(_ *Trip, p *NearerPlace) { p.AnsweredBy = "" },
		"needs its name, its loaded miles":   func(_ *Trip, p *NearerPlace) { p.LoadedMiles = 0 },
		"says it was the nearest facility":   func(x *Trip, _ *NearerPlace) { x.TransportReason = "nearest_facility" },
		"The claim needs a reason for this ": func(x *Trip, _ *NearerPlace) { x.TransportReason = "" },
	} {
		x, p := trip, near
		x.NearestFacility = &p
		change(&x, &p)
		if r := check(t, x); !strings.Contains(holds(r), want) {
			t.Errorf("want %q, got %s", want, holds(r))
		}
	}
	// The field does nothing when the ambulance did go to the nearest place.
	x := emergency()
	x.NearestFacility = &near
	if c := ready(t, check(t, x)); c.Ambulance.Miles.String() != "9.4" {
		t.Error(c.Ambulance.Miles)
	}
}

// Bug 23: the payer after Medicare gets the miles Medicare was billed.
func TestNextPayerGetsMedicaresMiles(t *testing.T) {
	near := &NearerPlace{Name: "Bay Clinic Hospital", LoadedMiles: *q("101.3"), Basis: "map", AnsweredBy: "R. Quill", AnsweredOn: "2026-12-10"}
	for _, c := range []struct{ charted, billed, near string }{{"100", "100", ""}, {"112.4", "113", ""}, {"9.31", "9.4", ""}, {"150", "102", "yes"}} {
		trip := emergency()
		trip.Mileage.Charted, trip.DropoffTime = q(c.charted), "12:00"
		if c.near != "" {
			trip.NearestAppropriate, trip.NearestFacility, trip.TransportReason = F(), near, "preferred_physician"
		}
		first := ready(t, check(t, trip))
		if got := first.Lines[1].Units.String(); got != c.billed {
			t.Fatalf("medicare %s: %s", c.charted, got)
		}
		trip.Payers[0].Adjudication = &Adjudication{Date: "2026-12-10", Lines: []AdjudicatedLine{{"A0429", first.Lines[0].ChargeCents, nil}, {"A0425", first.Lines[1].ChargeCents, nil}}}
		for _, next := range []Payer{{Kind: MedicareSupp, Name: "Plan G", OfficeAllyID: "TESTG", MemberID: "0G1", Active: T(), FilingCode: "MB", Contract: &Contract{Source: "x", FilingLimitDays: n(365)}}, medicaid(trip).Payers[0]} {
			x := trip
			x.Payers = append([]Payer{trip.Payers[0]}, next)
			if got := ready(t, check(t, x, func(b *Batch) { b.OnPaper = next.Kind == TexasMedicaid })); got.Lines[1].Units.String() != c.billed || got.TotalCents != first.TotalCents {
				t.Errorf("%s after medicare, %s miles: %+v", next.Kind, c.charted, got.Lines)
			}
		}
	}
}

// Bug 25: a nurse who only shares a name with the crew.
func TestSignerWhoSharesACrewName(t *testing.T) {
	trip := discharge()
	trip.PCS = &PCS{SignerName: "T. Lindqvist", SignerRole: "registered_nurse", SignerEmployer: "treating_facility", KnowsPatient: T(), PhysicianUnavailable: T(), SignedDate: "2026-12-02", CertifiesNecessity: T()}
	if r := check(t, trip); r.Status != Held {
		t.Fatal("not held")
	}
	trip.Answers = []Answer{{Question: SignerIsNotCrew, Basis: "called the ward", AnsweredBy: "R. Quill", AnsweredOn: "2026-12-10"}}
	ready(t, check(t, trip))
	trip.PCS.SignerEmployer = "ambulance_company"
	if r := check(t, trip); !strings.Contains(holds(r), "works for the ambulance company") {
		t.Error("the answer let the company sign: ", holds(r))
	}
}

func TestTexasSharedRide(t *testing.T) {
	trip := medicaid(emergency())
	trip.Mileage.Charted, trip.PatientsOnBoard = q("9.3"), 3
	other := OtherPatient{Name: "Ola  Brandt", MedicaidNumber: "012-345-670"}
	for want, others := range map[string][]OtherPatient{
		"3 were on board and names 0 others": nil, "3 were on board and names 1 others": {other},
		"needs a name and a nine-digit": {other, {Name: "Lee Moss"}},
		"needs a name and a nine-digi":  {other, {MedicaidNumber: "012345671"}},
		"needs a name and a nine-dig":   {other, {Name: "Lee Moss", MedicaidNumber: "012345671", NotMedicaid: true}},
		"has room for 65. A person":     {other, {Name: "Bartholomew Montgomery-Featherstonehaugh", MedicaidNumber: "012345671"}},
		"so print this claim":           {other, {Name: "Bartholomew Montgomery", MedicaidNumber: "012345671"}},
	} {
		trip.OtherPatients = others
		if r := check(t, trip); !strings.Contains(holds(r), want) {
			t.Errorf("want %q, got %s", want, holds(r))
		}
	}
	trip.OtherPatients = []OtherPatient{other, {NotMedicaid: true}}
	r := check(t, trip)
	if c := ready(t, r); c.Note != "ALSO Ola Brandt 012345670, NOT MEDICAID" || !has(c.Lines[0].Modifiers, "GM") {
		t.Errorf("%q %+v", c.Note, c.Lines)
	}
}

// together/FOUND.md 1: no payer may be told that the hospital was the nearest one
// when the chart says it was not.
func TestNeverSaysNearestWhenItWasNot(t *testing.T) {
	for name, trip := range map[string]Trip{"plan": commercial(emergency()), "Medicare": emergency(), "Texas Medicaid": func() Trip {
		x := emergency()
		x.Payers = []Payer{{Kind: TexasMedicaid, Name: "Texas Medicaid", OfficeAllyID: "TESTMCD", MemberID: "123456789", Active: T()}}
		return x
	}()} {
		trip.NearestAppropriate, trip.TransportReason = F(), "nearest_facility"
		trip.NearestFacility = &NearerPlace{Name: "Bay General", LoadedMiles: 5000, Basis: "road map", AnsweredBy: "Pat", AnsweredOn: "2026-12-10"}
		if r := check(t, trip); r.Claim != nil || !strings.Contains(r.Holds[0].Reason, "says it was the nearest facility") {
			t.Errorf("%s: %+v", name, r.Holds)
		}
		trip.TransportReason = "specialized_care"
		if r := check(t, trip); r.Claim == nil || r.Claim.Ambulance.TransportCode != "D" {
			t.Errorf("%s: %+v", name, r.Holds)
		}
	}
}

// stress/FINDINGS.md 6: a price as large as a computer can hold must not wrap round.
func TestAbsurdAmounts(t *testing.T) {
	for _, code := range []string{"A0429", "A0425"} {
		for _, v := range []int64{mostCents + 1, 1<<63 - 1, 1<<63 - 1000} {
			r := check(t, emergency(), func(b *Batch) { b.Agencies[0].PricesCents[code] = v })
			stops(t, r, "claim_data", "typed wrong")
		}
	}
	second := emergency()
	second.Payers = append(second.Payers, Payer{Kind: MedicareSupp, Name: "Pretend Supplement", OfficeAllyID: "TESTSUP", MemberID: "S1", Active: T(), FilingCode: "CI",
		Contract: &Contract{Source: "x", FilingLimitDays: n(365)}})
	first := ready(t, check(t, emergency()))
	big := int64(1 << 62)
	second.Payers[0].Adjudication = &Adjudication{Date: "2026-12-10"}
	for _, l := range first.Lines { // four times 2^62 is nothing at all
		second.Payers[0].Adjudication.Lines = append(second.Payers[0].Adjudication.Lines, AdjudicatedLine{l.HCPCS, l.ChargeCents, []Adjustment{{"CO", "45", big}, {"CO", "45", big}, {"CO", "45", big}, {"CO", "45", big}}})
	}
	stops(t, check(t, second), "claim_data", "too large to be right")
	for _, reason := range []string{"", "copayment", "45 ", "4*5"} {
		for i, l := range first.Lines {
			second.Payers[0].Adjudication.Lines[i].PaidCents = 0
			second.Payers[0].Adjudication.Lines[i].Adjustments = []Adjustment{{"PR", reason, l.ChargeCents}}
		}
		stops(t, check(t, second), "claim_data", "no usable group or reason code")
	}
}

// The paper form has room for what Texas Medicaid's system cuts off.
func TestLongerNoteOnPaper(t *testing.T) {
	trip := medicaid(emergency())
	trip.Mileage.Charted, trip.PatientsOnBoard = q("9.3"), 3
	trip.OtherPatients = []OtherPatient{{Name: "Ola Brandt", MedicaidNumber: "012345670"}, {Name: "Bartholomew Montgomery", MedicaidNumber: "012345671"}}
	if c := ready(t, check(t, trip, func(b *Batch) { b.OnPaper = true })); len(c.Note) > paperNote || len(c.Note) <= tmhpNote {
		t.Errorf("%d characters", len(c.Note))
	}
}

// Bug 52: a nearer hospital could have helped, and the first plan was billed all
// the miles. Texas Medicaid's claim has to repeat them.
func TestSecondClaimKeepsTheMiles(t *testing.T) {
	trip := medicaid(emergency())
	trip.Mileage.Charted = q("9.3")
	trip.NearestAppropriate, trip.TransportReason = F(), "specialized_care"
	trip.NearestFacility = &NearerPlace{Name: "Bay General", LoadedMiles: 5000, Basis: "road map", AnsweredBy: "Pat", AnsweredOn: "2026-12-10"}
	if c := ready(t, check(t, trip)); c.Lines[1].Units != 5000 { // alone, Texas Medicaid pays to the nearer one
		t.Error(c.Lines[1].Units)
	}
	plan := advantage(emergency())
	plan.NearestAppropriate, plan.TransportReason = trip.NearestAppropriate, trip.TransportReason
	first := ready(t, check(t, plan))
	paid := plan.Payers[0]
	paid.Adjudication = &Adjudication{Date: "2026-12-10"}
	for _, l := range first.Lines {
		paid.Adjudication.Lines = append(paid.Adjudication.Lines, AdjudicatedLine{l.HCPCS, l.ChargeCents, nil})
	}
	trip.Payers = append([]Payer{paid}, trip.Payers...)
	r := check(t, trip)
	c := ready(t, r)
	if c.Lines[1].Units != 9300 || c.TotalCents != first.TotalCents || !noted(r, "was billed for all the miles") || !noted(r, "electronic attachment") {
		t.Errorf("%+v", c.Lines)
	}
	trip.NearestFacility = nil // and nobody has to look for the nearer one
	ready(t, check(t, trip))
}

func TestTexasAsksWhoPaidFirst(t *testing.T) {
	trip := medicaid(emergency())
	trip.Mileage.Charted = q("9.3")
	paid := commercial(emergency()).Payers[0]
	first := ready(t, check(t, commercial(emergency())))
	paid.Adjudication = &Adjudication{Date: "2026-12-10"}
	for _, l := range first.Lines {
		paid.Adjudication.Lines = append(paid.Adjudication.Lines, AdjudicatedLine{l.HCPCS, l.ChargeCents, nil})
	}
	trip.Payers = append([]Payer{paid}, trip.Payers...)
	if r := check(t, trip); r.Claim == nil || !noted(r, "phone number and address") || !noted(r, "nine-digit ZIP code of the drop-off") && !noted(r, "nine-digit ZIP code of the pickup") {
		t.Errorf("%+v", r.Notes)
	}
	trip.Payers[0].Phone, trip.Payers[0].Address = "(555) 555-0144", &Address{"1 Pretend Plaza", "Exampleton", "TX", "75001"}
	if r := check(t, trip); r.Claim == nil || noted(r, "phone number and address") || r.Claim.OtherPayers[0].Phone == "" {
		t.Errorf("%+v", r.Notes)
	}
}

// Texas Medicaid pays the base rate and the miles to a patient who died before loading.
func TestTexasDeathBeforeLoading(t *testing.T) {
	trip := medicaid(emergency())
	trip.Outcome, trip.Signature, trip.Mileage = DiedBeforeLoading, nil, Mileage{}
	trip.Patient.DeathDate = "2026-12-01"
	stops(t, check(t, trip), "level_of_service", "day and time of death")
	trip.Patient.DeathTime = "09:05"
	stops(t, check(t, trip), "mileage", "miles_to_pickup")
	trip.Mileage.ToPickup = q("6.2")
	c := ready(t, check(t, trip))
	if c.Note != "DIED 12/01/2026 0905" || len(c.Lines) != 2 || c.Lines[1].Units != 6200 || strings.Join(c.Lines[1].Modifiers, " ") != "QL ET" || c.Ambulance.Transported {
		t.Errorf("%q %+v", c.Note, c.Lines)
	}
	trip = military(emergency())
	trip.Outcome, trip.Signature, trip.Patient.DeathDate, trip.Mileage.ToPickup = DiedBeforeLoading, &Signature{AssignsBenefits: T()}, "2026-12-01", q("6.2")
	if c = ready(t, check(t, trip)); len(c.Lines) != 1 || c.Lines[0].HCPCS != "A0429" || c.Lines[0].Modifiers[0] != "QL" {
		t.Errorf("%+v", c.Lines)
	}
}

// Medicare's computer denies what is over its own limits.
func TestMedicareLimits(t *testing.T) {
	far := emergency()
	far.Mileage.Charted, far.DropoffTime = q("250"), "14:00"
	ready(t, check(t, far))
	far.Mileage.Charted = q("250.2")
	stops(t, check(t, far), "mileage", "more than 250 miles")
	plan := commercial(far)
	plan.Mileage.Charted = q("250.2")
	ready(t, check(t, plan))

	third := func(b *Batch) {
		for _, id := range []string{"A", "B"} {
			b.History = append(b.History, PriorClaim{ClaimID: "C" + id, AgencyID: "OTHER", TripID: id, MemberID: "0K41RT7WE29", DateOfService: "2026-12-01", HCPCS: "A0429", RouteModifier: "SH", Status: "accepted"})
		}
	}
	if r := check(t, emergency(), third); r.Claim == nil || !noted(r, "Expect a denial") {
		t.Errorf("%+v", r.Notes)
	}
	if r := check(t, emergency(), third, func(b *Batch) { b.History = b.History[:1] }); r.Claim == nil || noted(r, "Expect a denial") {
		t.Errorf("%+v", r.Notes)
	}
}

// One signed statement on file covers later trips when it says so.
func TestSignatureOnFile(t *testing.T) {
	x := emergency()
	s := *x.Signature
	s.SignedDate = "2026-03-02"
	x.Signature = &s
	stops(t, check(t, x), "signature", "covers later trips")
	s.CoversLaterTrips = F()
	stops(t, check(t, x), "signature", "covers later trips")
	s.CoversLaterTrips = T()
	if r := check(t, x); r.Claim == nil || !noted(r, "Keep the signed form") {
		t.Errorf("%+v", r.Holds)
	}
	s.AuthorizesBilling = F()
	stops(t, check(t, x), "signature", "does not say that it lets the agency bill")
}
