package engine

import (
	"strings"
	"testing"
)

// Cases that a run of small, deliberate mistakes in the rules showed no test for.

func TestEmployerAddressNeedsEveryPart(t *testing.T) {
	for part, change := range map[string]func(*Address){"street": func(a *Address) { a.Street = "" }, "city": func(a *Address) { a.City = " " }, "state": func(a *Address) { a.State = "Texas" }, "ZIP": func(a *Address) { a.Zip = "7701" }} {
		x := hurtAtWork(emergency())
		e := *x.Payers[0].Employer
		change(&e.Address)
		x.Payers[0].Employer = &e
		if r := check(t, x); r.Claim != nil {
			t.Errorf("went without the employer's %s", part)
		}
	}
}

// Silence counts only from a bill sent after the trip, and only while no answer came.
func TestSilenceBeforeMedicareIsReal(t *testing.T) {
	x := crash(AutoNoFault, "2026-06-30") // the day before the trip
	if c := check(t, x).Claim; c != nil && c.Payer.Kind == Medicare {
		t.Error("billed before the trip")
	}
	x = crash(AutoNoFault, "2026-07-01")
	if c := ready(t, check(t, x)); c.Payer.Kind != Medicare {
		t.Error("billed on the day of the trip")
	}
	x.Payers = append([]Payer(nil), x.Payers...)
	x.Payers[0].Adjudication = &Adjudication{Date: "2026-08-01", Lines: []AdjudicatedLine{{"A0429", 0, []Adjustment{{"PR", "96", 115000}}}, {"A0425", 0, []Adjustment{{"PR", "96", 20460}}}}}
	r := check(t, x)
	if c := ready(t, r); c.Payer.Kind != Medicare || c.OnCondition(&c.OtherPayers[0]) != "" || strings.Contains(c.Note, "NO ANSWER") || noted(r, "has not answered") {
		t.Errorf("an insurer that answered counts as silent: %q", c.Note)
	}
	// A liability insurer with nobody behind it, and one with another plan behind it.
	x = crash(Liability, "2026-08-20")
	x.Payers = x.Payers[:1]
	if r := check(t, x); noted(r, "Medicare may be billed now") {
		t.Error("there is no Medicare on the record")
	}
	if r := check(t, crash(Liability, "2026-08-21")); noted(r, "Medicare may be billed now") {
		t.Error("the insurer still has a day")
	}
}

// What a Medicare Advantage plan answers before Texas Medicaid.
func TestPlanAnswersBeforeTexasMedicaid(t *testing.T) {
	x := afterMedicare(MedicareAdvantage, denied("CO", "50")...)
	x.Mileage.Charted = q("10")
	if r := check(t, x); !strings.Contains(holds(r), "a judge has decided") {
		t.Errorf("the plan's denial is not Medicare's: %s", holds(r))
	}
	// What the contract takes off is no reason for a denial.
	both := denied("CO", "45")
	for i := range both {
		cut := both[i].Adjustments[0]
		both[i].Adjustments = []Adjustment{{"CO", "45", 1000}, {"PR", "204", cut.AmountCents - 1000}}
	}
	x = afterMedicare(MedicareAdvantage, both...)
	x.Mileage.Charted = q("10")
	if r := check(t, x); strings.Contains(holds(r), "a judge has decided") || !noted(r, "has no benefit for this trip") {
		t.Errorf("%s", holds(r))
	}
	for i := range both { // the same number from the patient's side is a reason
		both[i].Adjustments = []Adjustment{{"PR", "45", both[i].Adjustments[0].AmountCents + both[i].Adjustments[1].AmountCents}}
	}
	x = afterMedicare(MedicareAdvantage, both...)
	x.Mileage.Charted = q("10")
	if r := check(t, x); !strings.Contains(holds(r), "for reason 45") {
		t.Errorf("%s", holds(r))
	}
}

// The one-line list of rules shows a held rule as held, also when it is the only one.
func TestHeldRuleShowsAsHeld(t *testing.T) {
	x := emergency()
	x.Necessity.Reason = ""
	r := check(t, x)
	if len(r.Holds) != 1 {
		t.Fatalf("%+v", r.Holds)
	}
	for _, c := range r.Checks {
		if (c.Rule == r.Holds[0].Rule) != (c.Status == "held") {
			t.Errorf("%+v", c)
		}
	}
}

// Kidney failure: the first month counts, and so does the thirtieth.
func TestKidneyFailureMonths(t *testing.T) {
	for start, first := range map[Date]string{"2026-12-01": Commercial, "2024-07-01": Commercial, "2024-06-01": Medicare} {
		x := commercial(emergency())
		x.Payers = append(x.Payers, emergency().Payers...)
		x.Payers[0].GroupPlan = &GroupPlan{CurrentEmployment: F(), EmployerSize: n(5), MultiEmployer: F()}
		x.Patient.MedicareBasis, x.Patient.ESRDMedicareStart = "esrd", start
		if c := ready(t, check(t, x)); c.Payer.Kind != first {
			t.Errorf("Medicare since %s: %s went first", start, c.Payer.Kind)
		}
	}
	x := commercial(emergency())
	x.Payers = append(x.Payers, emergency().Payers...)
	x.Payers[0].GroupPlan = &GroupPlan{CurrentEmployment: F()}
	x.Patient.MedicareBasis, x.Patient.ESRDMedicareStart = "esrd", "2027-01-01"
	stops(t, check(t, x), "payer_order", "before the Medicare start month")
}

func TestNewbornWithoutANumber(t *testing.T) {
	for days, want := range map[int]string{90: "The baby has no Medicaid number", 91: "The member ID for"} {
		x := medicaid(emergency())
		x.Payers[0].MemberID = ""
		x.Patient.BirthDate = x.DateOfService.Add(-days)
		stops(t, check(t, x), "patient_identity", want)
	}
}

func TestPatientNeedsNameBirthDateAndSex(t *testing.T) {
	for what, change := range map[string]func(*Patient){"last name": func(p *Patient) { p.LastName = "" }, "first name": func(p *Patient) { p.FirstName = " " }, "birth date": func(p *Patient) { p.BirthDate = "" }, "sex": func(p *Patient) { p.Sex = "X" }} {
		x := emergency()
		for i := range x.Payers {
			x.Payers[i].Eligibility = nil
		}
		change(&x.Patient)
		if r := check(t, x); r.Claim != nil {
			t.Errorf("went without a %s", what)
		} else {
			stops(t, r, "patient_identity", "name, birth date or sex is missing")
		}
	}
}

// An insurer that said no by phone, or nothing at all, answered no lines. The next
// payer gets the claim it would have got alone.
func TestNoLinesWereAnswered(t *testing.T) {
	alone := medicaid(emergency())
	alone.Mileage = Mileage{Charted: q("9.3")}
	alone.Care.Medications = []Medication{{Name: "Oxygen", Route: "inhaled", Administrations: 1, DoneBy: "Ana Ruiz"}}
	alone.Extras = &Extras{AttendantReason: "Held the patient, who fought the crew", WaitingMinutes: 75, WaitingReason: "bridge out"}
	onPaper := func(b *Batch) { b.OnPaper = true }
	want := lineCodes(ready(t, check(t, alone, withPrices)))
	if want != "A0429 A0425 A0382 A0422 A0424 A0420" {
		t.Fatal(want)
	}
	after := alone
	after.Payers = append(commercial(emergency()).Payers, alone.Payers...)
	after.Payers[0].PhoneDenial = &PhoneDenial{On: "2026-12-10", SpokeWith: "Marla Dent", Reason: "coverage ended"}
	if c := ready(t, check(t, after, withPrices)); lineCodes(c) != want || c.Payer.Kind != TexasMedicaid {
		t.Errorf("after a no by phone: %s, want %s", lineCodes(c), want)
	}
	silent := jobPlanFirst()
	silent.Mileage, silent.Care, silent.Extras = alone.Mileage, alone.Care, alone.Extras
	silent.Payers[0].BilledOn = "2026-08-01"
	if c := ready(t, check(t, silent, withPrices, onPaper)); lineCodes(c) != want || c.Payer.Kind != TexasMedicaid {
		t.Errorf("after silence: %s, want %s", lineCodes(c), want)
	}
	// Two before it, and the first kept silent: the second one's lines count.
	auto := Payer{Kind: AutoNoFault, Name: "Pretend Auto", OfficeAllyID: "TESTACC", MemberID: "P1", Active: T(), CoversThisInjury: T(), FilingCode: "AM", PhoneDenial: after.Payers[0].PhoneDenial}
	both := after
	both.Payers = append([]Payer{auto}, after.Payers...)
	both.Accident = &Accident{Kind: "auto", Date: both.DateOfService, State: "TX"}
	both.Payers[1].PhoneDenial = nil
	both.Payers[1].Adjudication = &Adjudication{Date: "2026-12-10", Lines: []AdjudicatedLine{{"A0429", 0, []Adjustment{{"PR", "1", 115000}}}, {"A0425", 0, []Adjustment{{"PR", "1", 20460}}}}}
	x := &run{ordered: both.Payers, at: 2}
	if a, who := x.answer(); a != both.Payers[1].Adjudication || who != both.Payers[1].Name {
		t.Error(who)
	}

	// Miles past the nearest hospital: the state pays them only to the nearer one.
	far := after
	far.NearestAppropriate, far.TransportReason, far.Mileage = F(), "near_family", Mileage{Charted: q("18.4")}
	far.NearestFacility = &NearerPlace{Name: "Pretend General", LoadedMiles: *q("9.3"), AnsweredBy: "Pat Example", Basis: "map", AnsweredOn: "2026-12-05"}
	if c := check(t, far, withPrices).Claim; c != nil && c.Lines[1].Units.String() != "9.3" {
		t.Errorf("%s miles", c.Lines[1].Units)
	} else if c == nil {
		t.Errorf("%s", holds(check(t, far, withPrices)))
	}

	// Medicare in place of a silent accident insurer has its line for the miles past too.
	y := crash(AutoNoFault, "2026-08-20")
	y.NearestAppropriate, y.TransportReason, y.Mileage, y.NearestFacility = F(), "near_family", far.Mileage, far.NearestFacility
	if c := ready(t, check(t, y, func(b *Batch) { b.Agencies[0].PricesCents["A0888"] = 1500 })); lineCodes(c) != "A0429 A0425 A0888" || c.Payer.Kind != Medicare {
		t.Errorf("%s to %s", lineCodes(c), c.Payer.Name)
	}
}

func TestTreatmentInPlaceAfterANoByPhone(t *testing.T) {
	x := inPlace(medicaid(emergency()))
	first := commercial(emergency()).Payers[0]
	first.PhoneDenial = &PhoneDenial{On: "2026-12-10", SpokeWith: "Marla Dent", Reason: "coverage ended"}
	x.Payers = append([]Payer{first}, x.Payers...)
	if c := ready(t, check(t, x, withPrices)); lineCodes(c) != "A0429 A0382 A0422" || c.Payer.Kind != TexasMedicaid || c.OtherPayers[0].PhoneDenial == nil {
		t.Errorf("%s to %s", lineCodes(c), c.Payer.Name)
	}
}

// Medicare refused the whole ride, or the ride only as far as the nearer place. The
// next payer's claim has the same lines either way.
func TestSameMilesAfterARefusal(t *testing.T) {
	near := &NearerPlace{Name: "Pretend Clinic", LoadedMiles: *q("9.3"), AnsweredBy: "Pat Example", Basis: "map", AnsweredOn: "2026-12-05"}
	clinic := emergency()
	clinic.Destination = Place{Kind: "physician_office", Name: "Bay Heart Clinic", Address: clinic.Destination.Address}
	noReason := emergency()
	noReason.Necessity.Reason = ""
	for name, c := range map[string]struct {
		trip  Trip
		miles string
	}{"a route it never covers": {clinic, "18.4"}, "no reason charted": {noReason, "9.3"}} {
		x := c.trip
		x.NearestAppropriate, x.TransportReason, x.NearestFacility, x.Answers = F(), "near_family", near, said(BillForDenial)
		x.Mileage = Mileage{Charted: q("18.4")}
		first := ready(t, check(t, x))
		if got := first.Lines[1].Units.String(); got != c.miles || !strings.Contains(strings.Join(first.Lines[0].Modifiers, " "), "GY") {
			t.Fatalf("%s: Medicare got %s miles, %v", name, got, first.Lines[0].Modifiers)
		}
		a := &Adjudication{Date: "2026-12-14"}
		for _, l := range first.Lines {
			a.Lines = append(a.Lines, AdjudicatedLine{l.HCPCS, 0, []Adjustment{{"PR", "96", l.ChargeCents}}})
		}
		for _, next := range []Trip{commercial(emergency()), medicaid(emergency())} {
			y := x
			y.Payers = []Payer{x.Payers[0], next.Payers[0]}
			y.Payers[0].Adjudication = a
			y.Payers[1].GroupPlan = &GroupPlan{CurrentEmployment: F()}
			r := check(t, y, func(b *Batch) { b.OnPaper = true })
			if strings.Contains(holds(r), "add up to") || strings.Contains(holds(r), "same lines") {
				t.Errorf("%s, then %s: %s", name, next.Payers[0].Kind, holds(r))
			} else if r.Claim != nil && r.Claim.Lines[1].Units.String() != c.miles {
				t.Errorf("%s, then %s: %s miles", name, next.Payers[0].Kind, r.Claim.Lines[1].Units)
			} else if r.Claim == nil {
				t.Logf("%s, then %s: %s", name, next.Payers[0].Kind, holds(r))
			}
		}
	}
}

func TestRecordsThatCannotBeRight(t *testing.T) {
	x := medicaid(emergency())
	x.Mileage = Mileage{Charted: q("9.3")}
	second := x.Payers[0]
	second.MemberID, x.PayerOrderProof = "512345678", "a letter"
	x.Payers = append(x.Payers[:1:1], second)
	stops(t, check(t, x), "payer_order", "Texas Medicaid is on this trip 2 times (012345678, 512345678)")
	// A trip of an agency nobody described stops alone.
	b := &Batch{AsOf: "2026-12-18", TestData: true, Agencies: []Agency{sampleAgency()}, Trips: []Trip{emergency(), emergency()}}
	b.Trips[0].AgencyID, b.Trips[0].TripID = "GONE", "X1"
	rep := b.Check()
	stops(t, rep.Results[0], "record", `no record of the agency "GONE"`)
	ready(t, rep.Results[1])
}

func TestTheStateOrItsPlan(t *testing.T) {
	x := medicaid(emergency())
	x.Payers, x.PayerOrderProof = append(x.Payers[:1:1], star(emergency()).Payers[0]), "a letter"
	stops(t, check(t, x), "payer_order", "On one day only one of them pays")
}

// The map may differ by exactly the agency's limit, either way.
func TestMapLimit(t *testing.T) {
	for mapped, ok := range map[string]bool{"8": true, "10": true, "7.9": false, "14.4": true, "14.6": false} { // the chart says 10 and 25% of the map is the limit
		x := emergency()
		x.Mileage = Mileage{Charted: q("10"), Mapped: q(mapped)}
		if mapped[0] == '1' && len(mapped) > 2 {
			x.Mileage.Charted = q("10.8")
		}
		r := check(t, x, func(b *Batch) { b.Agencies[0].MapTolerancePct = n(25) })
		if got := !strings.Contains(holds(r), "limit of 25%"); got != ok {
			t.Errorf("map %s: passes %v, want %v", mapped, got, ok)
		}
	}
}

// Each exception to a nursing stay under Part A counts only for a ride of its kind.
func TestPartAExceptions(t *testing.T) {
	home, nursing, hospital := emergency().Origin, discharge().Destination, emergency().Destination
	nursing.Kind = "skilled_nursing"
	for _, c := range []struct {
		why      string
		from, to Place
		ok       bool
	}{
		{"admission_day", hospital, nursing, true}, {"admission_day", nursing, hospital, false},
		{"discharge_home", nursing, home, true}, {"discharge_home", nursing, hospital, false}, {"discharge_home", hospital, nursing, false},
		{"excluded_hospital_service", nursing, hospital, true}, {"excluded_hospital_service", hospital, nursing, true}, {"excluded_hospital_service", nursing, home, false},
		{"", nursing, hospital, false},
	} {
		x := emergency()
		x.Origin, x.Destination, x.SNFStay = c.from, c.to, &SNFStay{PartA: T(), Exclusion: c.why}
		x.Destination.IsPatientsHome, x.Origin.IsPatientsHome = T(), T()
		if got := !strings.Contains(holds(check(t, x)), "bill the facility"); got != c.ok {
			t.Errorf("%q from %s to %s: goes %v, want %v", c.why, c.from.Kind, c.to.Kind, got, c.ok)
		}
	}
}

// Medicare pays two of these a day without a look. The trip itself, one that never
// reached the payer, another patient's and another day's do not count.
func TestTooManyTripsThatDay(t *testing.T) {
	old := func(id string, change func(*PriorClaim)) PriorClaim {
		p := PriorClaim{ClaimID: "C" + id, AgencyID: "GUL", TripID: id, MemberID: emergency().Payers[0].MemberID, DateOfService: "2026-12-01", HCPCS: "A0429", RouteModifier: "PH", Status: "sent"}
		change(&p)
		return p
	}
	same := func(*PriorClaim) {}
	for name, c := range map[string]struct {
		second PriorClaim
		warns  bool
	}{
		"two others":      {old("2", same), true},
		"the same again":  {old("1", same), false},
		"rejected":        {old("2", func(p *PriorClaim) { p.Status = "rejected" }), false},
		"another day":     {old("2", func(p *PriorClaim) { p.DateOfService = "2026-12-02" }), false},
		"another patient": {old("2", func(p *PriorClaim) { p.MemberID = "0XX0XX0XX00" }), false},
		"another code":    {old("2", func(p *PriorClaim) { p.HCPCS = "A0427" }), false},
	} {
		r := check(t, emergency(), func(b *Batch) { b.History = []PriorClaim{old("1", same), c.second} })
		if got := noted(r, "on one day without a look"); got != c.warns {
			t.Errorf("%s: warns %v", name, got)
		}
	}
}

func TestMilesToThePickup(t *testing.T) {
	for miles, ok := range map[string]bool{"0": false, "0.1": true, "6.25": false, "9999": true, "9999.1": false} {
		x := medicaid(emergency())
		x.Outcome, x.Signature, x.Patient.DeathDate, x.Mileage = DiedBeforeLoading, &Signature{AssignsBenefits: T()}, x.DateOfService, Mileage{ToPickup: q(miles)}
		if got := !strings.Contains(holds(check(t, x)), "no usable miles_to_pickup"); got != ok {
			t.Errorf("%s miles: %v", miles, got)
		}
	}
}

// A whole week billed at once: the rides of the same batch show the pattern too.
func TestRepeatingRidesInOneBatch(t *testing.T) {
	ride := func(id string, day Date, at string) Trip {
		x := discharge()
		x.TripID, x.DateOfService, x.PickupTime, x.Call.Repetitive = id, day, at, F()
		if s := x.Signature; s != nil {
			signed := *s
			signed.SignedDate = day
			x.Signature = &signed
		}
		return x
	}
	b := &Batch{AsOf: "2026-12-18", TestData: true, Agencies: []Agency{sampleAgency()}}
	for i, day := range []Date{"2026-12-01", "2026-12-01", "2026-12-03", "2026-12-03", "2026-12-05", "2026-12-05"} {
		b.Trips = append(b.Trips, ride(string(rune('A'+i)), day, []string{"07:00", "12:00"}[i%2]))
	}
	flagged := func() string {
		out := ""
		for _, r := range b.Check().Results {
			if fixed(r, "call.repetitive") != nil {
				out += r.TripID
			}
		}
		return out
	}
	if got := flagged(); got != "EF" { // on the third day the sixth ride is on record for both
		t.Errorf("three round trips in five days: %q", got)
	}
	b.Trips[1].PickupTime = "07:00" // the same ride, written down twice
	if got := flagged(); got != "" {
		t.Errorf("five rides, one of them twice: %q", got)
	}
	b.Trips[1].PickupTime = "12:00"
	b.Trips[3].Call.EmergencyLine, b.Trips[3].Call.ImmediateResponse = T(), T()
	if got := flagged(); got != "" {
		t.Errorf("one of them was an emergency: %q", got)
	}
	b.Trips[3].Call.EmergencyLine = F()
	b.Trips[3].Payers = append([]Payer(nil), b.Trips[3].Payers...)
	b.Trips[3].Payers[0].MemberID = "0XX0XX0XX00"
	if got := flagged(); got != "" {
		t.Errorf("one was somebody else's: %q", got)
	}
}

// The crew counts four earlier trips, and seven are on record.
func TestEarlierTripsAreCounted(t *testing.T) {
	x := dialysis()
	x.Authorizations, x.RepetitiveBefore = nil, n(4)
	ready(t, check(t, x))
	add := func(days ...Date) func(*Batch) {
		return func(b *Batch) {
			for i, d := range days {
				b.History = append(b.History, PriorClaim{ClaimID: "C" + string(rune('A'+i)), AgencyID: "BAY", TripID: "OLD" + string(rune('A'+i)), MemberID: x.Payers[0].MemberID, DateOfService: d, HCPCS: "A0428", RouteModifier: "RJ", Status: "sent"})
			}
		}
	}
	five := []Date{"2026-11-20", "2026-11-20", "2026-11-23", "2026-11-23", "2026-11-25"}
	ready(t, check(t, x, add(five...)))
	stops(t, check(t, x, add(append(five, "2026-11-25")...)), "authorization", "show 6 in the last 30 days")
	ready(t, check(t, x, add(append(five, "2026-10-31")...))) // 31 days ago
}

// The certification's days, each at its last good one and the day after.
func TestCertificationDays(t *testing.T) {
	nurse := func(signed Date) Trip {
		x := discharge() // on 2026-12-01
		p := *x.PCS
		p.SignerName, p.SignerRole, p.SignerEmployer, p.KnowsPatient, p.PhysicianUnavailable, p.SignedDate = "Ana Bell", "registered_nurse", "treating_facility", T(), T(), signed
		x.PCS = &p
		return x
	}
	late := func(b *Batch) { b.AsOf = "2027-02-01" }
	ready(t, check(t, nurse("2026-12-22"), late))
	stops(t, check(t, nurse("2026-12-23"), late), "pcs", "22 days after the trip")
	doctor := func(day Date, off, at string) Trip {
		x := nurse(day)
		x.PCS.SignerRole, x.DropoffTime, x.PCS.SignedTime = "attending_physician", off, at
		return x
	}
	ready(t, check(t, doctor("2026-12-02", "", "")))
	ready(t, check(t, doctor("2026-12-03", "10:00", "10:00"))) // 48 hours to the minute
	stops(t, check(t, doctor("2026-12-03", "10:00", "10:01")), "pcs", "more than 48 hours")
	stops(t, check(t, doctor("2026-12-03", "10:00", "")), "pcs", "the times are missing")
	stops(t, check(t, doctor("2026-12-04", "", "")), "pcs", "more than 48 hours")

	// None came. Proof of asking counts from the trip to its 21st day.
	none := func(asked Date, proof string) Trip {
		x := discharge()
		x.PCS, x.PCSAttempts = nil, []PCSAttempt{{Date: asked, To: "Dr. Hale", Proof: proof}}
		return x
	}
	for _, c := range []struct {
		asked Date
		proof string
		asOf  Date
		ok    bool
	}{
		{"2026-12-01", "signed_return_receipt", "2026-12-23", true}, {"2026-12-22", "delivery_service_receipt", "2026-12-23", true},
		{"2026-12-02", "signed_return_receipt", "2026-12-22", false}, // day 21 is not over
		{"2026-11-30", "signed_return_receipt", "2026-12-23", false}, {"2026-12-23", "signed_return_receipt", "2026-12-23", false}, {"2026-12-02", "phone call", "2026-12-23", false},
	} {
		r := check(t, none(c.asked, c.proof), func(b *Batch) { b.AsOf = c.asOf })
		if got := r.Claim != nil; got != c.ok {
			t.Errorf("asked %s by %s, on %s: goes %v. %s", c.asked, c.proof, c.asOf, got, holds(r))
		}
	}
}

// Each missing piece of a signature stops the claim by itself.
func TestSignaturePieces(t *testing.T) {
	relative := Signature{Kind: "representative", SignerName: "Ruth Example", Relationship: "arranges_care", WhyPatientCouldNot: "confused", SignedDate: "2026-12-01", AuthorizesBilling: T(), AssignsBenefits: T(), ReleasesInformation: T()}
	for what, change := range map[string]func(*Signature){
		"": func(*Signature) {}, "a name": func(s *Signature) { s.SignerName = "" }, "a date": func(s *Signature) { s.SignedDate = "" }, "leave to bill": func(s *Signature) { s.AuthorizesBilling = F() },
		"a day after the trip": func(s *Signature) { s.SignedDate = "2026-11-30" },
	} {
		x := emergency()
		s := relative
		change(&s)
		x.Signature = &s
		if r := check(t, x); (r.Claim != nil) != (what == "") {
			t.Errorf("without %q: %s", what, holds(r))
		}
	}
}

// Several programs may check at once.
func TestCheckingAtOnce(t *testing.T) {
	b, _, _ := texasDay()
	done := make(chan int)
	for range 8 {
		go func() { done <- b.Check().Counts.Ready }()
	}
	for range 8 {
		if n := <-done; n != 2 {
			t.Errorf("%d ready", n)
		}
	}
}

// The liability insurer has the claim and keeps silent. A person may choose Medicare.
func TestLiabilityOrMedicareIsAsked(t *testing.T) {
	x := crash(Liability, "2026-08-20")
	first := ready(t, check(t, x))
	sent := func(b *Batch) {
		b.History = []PriorClaim{{ClaimID: first.ClaimID, AgencyID: x.AgencyID, TripID: x.TripID, MemberID: first.Payer.MemberID, DateOfService: x.DateOfService, HCPCS: "A0429", RouteModifier: "RH", Status: "sent"}}
	}
	r := check(t, x, sent)
	asked := 0
	for _, h := range r.Holds {
		if h.Ask != nil && h.Ask.What == LiabilityWithdrawn && strings.Contains(h.Reason, "2027-07-01") {
			asked++
		}
	}
	if asked != 1 {
		t.Errorf("asked %d times: %s", asked, holds(r))
	}
	x.Answers = []Answer{{Question: LiabilityWithdrawn, Basis: "letter to the insurer", AnsweredBy: "Pat Example", AnsweredOn: "2026-12-15"}}
	if c := ready(t, check(t, x, sent)); c.Payer.Kind != Medicare {
		t.Errorf("%+v", c.Payer)
	}
}

// A program may build its batch without the reader that refuses such records.
func TestTripsNeedTheirOwnNumber(t *testing.T) {
	b := &Batch{AsOf: "2026-12-18", TestData: true, Agencies: []Agency{sampleAgency()}, Trips: []Trip{emergency(), discharge(), dialysis(), dialysis()}}
	b.Trips[0].TripID = " "
	rep := b.Check()
	stops(t, rep.Results[0], "record", "no number")
	ready(t, rep.Results[1])
	stops(t, rep.Results[2], "record", "Two trips in this batch have the number 1003")
	stops(t, rep.Results[3], "record", "Two trips in this batch have the number 1003")
	b.AsOf = ""
	stops(t, b.Check().Results[1], "record", "what day it is")
}

// A policy listed twice counts once, and the copy with the payer's answer stays.
func TestOnePolicyListedTwice(t *testing.T) {
	x := commercial(emergency())
	x.Payers = append(x.Payers, medicaid(emergency()).Payers...)
	first := ready(t, check(t, x))
	a := &Adjudication{Date: "2026-12-10"}
	for _, l := range first.Lines {
		a.Lines = append(a.Lines, AdjudicatedLine{l.HCPCS, 0, []Adjustment{{"PR", "1", l.ChargeCents}}})
	}
	again := x.Payers[0]
	again.Adjudication, again.MemberID = a, strings.ToLower(again.MemberID)
	x.Payers = append(x.Payers, again)
	r := check(t, x)
	if c := ready(t, r); c.Payer.Kind != TexasMedicaid || len(c.OtherPayers) != 1 || c.OtherPayers[0].Adjudication == nil {
		t.Errorf("%+v", c.OtherPayers)
	}
	found := false
	for _, f := range r.Fixes {
		found = found || strings.Contains(f.Reason, "twice with the same number")
	}
	if !found {
		t.Errorf("%+v", r.Fixes)
	}
}

func TestTwoCommercialPlans(t *testing.T) {
	plan := func(name string, sub *Subscriber, works *bool) Payer {
		p := commercial(emergency()).Payers[0]
		p.Name, p.OfficeAllyID, p.MemberID, p.Subscriber = name, "T"+name, "0M"+name, sub
		if works != nil {
			p.GroupPlan = &GroupPlan{CurrentEmployment: works, EmployerSize: n(200), MultiEmployer: F()}
		} else {
			p.GroupPlan = nil
		}
		return p
	}
	holder := func(rel string, born Date) *Subscriber {
		return &Subscriber{Relationship: rel, LastName: "Calloway", FirstName: "Marten", BirthDate: born, Sex: "M", Address: tx}
	}
	for name, c := range map[string]struct {
		a, b  Payer
		first string
		says  string
	}{
		"own, then a spouse's":      {plan("Own", nil, T()), plan("Spouse", holder("01", "1950-01-02"), T()), "Own", "the patient's own plan"},
		"a spouse's listed first":   {plan("Spouse", holder("01", "1950-01-02"), T()), plan("Own", holder("18", "1948-03-09"), F()), "Own", "the patient's own plan"},
		"a retiree's listed first":  {plan("Retired", nil, F()), plan("Job", nil, T()), "Job", "from a current job"},
		"two jobs":                  {plan("Job", nil, T()), plan("Other", nil, T()), "", "do not show which pays first"},
		"nobody knows about a job":  {plan("One", nil, nil), plan("Two", nil, T()), "", "do not show which pays first"},
		"a child of two parents":    {plan("Father", holder("19", "1980-09-01"), T()), plan("Mother", holder("19", "1985-02-01"), T()), "", "Mother does, because that parent's birthday comes first in the year"},
		"parents born the same day": {plan("Father", holder("19", "1980-09-01"), T()), plan("Mother", holder("19", "1985-09-01"), T()), "", "do not show which pays first"},
	} {
		x := emergency()
		x.Mileage, x.Payers = Mileage{Charted: q("9.3")}, []Payer{c.a, c.b}
		r := check(t, x)
		if c.first == "" {
			stops(t, r, "payer_order", c.says)
			continue
		}
		if cl := ready(t, r); cl.Payer.Name != c.first || len(cl.OtherPayers) != 1 {
			t.Errorf("%s: %s first", name, cl.Payer.Name)
		}
		if why := r.Checks[1].Reason; !strings.Contains(why, c.says) {
			t.Errorf("%s: %s", name, why)
		}
	}
	// The patient's word on the order still wins.
	x := emergency()
	x.Mileage, x.PayerOrderProof = Mileage{Charted: q("9.3")}, "a court order"
	x.Payers = []Payer{plan("Father", holder("19", "1980-09-01"), T()), plan("Mother", holder("19", "1985-02-01"), T())}
	if c := ready(t, check(t, x)); c.Payer.Name != "Father" {
		t.Error(c.Payer.Name)
	}
}

func TestMemberNumberOfOneLetter(t *testing.T) {
	x := commercial(emergency())
	x.Payers[0].MemberID = "M"
	stops(t, check(t, x), "claim_data", "one character long")
	x.Payers[0].MemberID = "M1"
	ready(t, check(t, x))
}

// What the patient has paid goes on the claim, and back to a Medicaid patient.
func TestPatientHasPaid(t *testing.T) {
	x := commercial(emergency())
	x.PatientPaidCents = 5000
	c := ready(t, check(t, x))
	if c.PatientPaid != 5000 {
		t.Error(c.PatientPaid)
	}
	x.PatientPaidCents = c.TotalCents
	ready(t, check(t, x))
	x.PatientPaidCents++
	stops(t, check(t, x), "claim_data", "the whole claim is")
	x.PatientPaidCents = -1
	stops(t, check(t, x), "claim_data", "less than nothing")

	m := medicaid(emergency())
	m.PatientPaidCents, m.Mileage = 5000, Mileage{Charted: q("9.3")}
	r := check(t, m)
	if c := ready(t, r); c.PatientPaid != 0 || !noted(r, "$50.00") || !noted(r, "give the money back") {
		t.Error(c.PatientPaid, r.Notes)
	}
}

func TestDayOfAdmission(t *testing.T) {
	x := commercial(emergency())
	day := x.DateOfService
	for _, c := range []struct{ in, out, want Date }{{day, "", day}, {day.Add(-4), day, day.Add(-4)}, {day.Add(1), "", ""}, {day.Add(-9), day.Add(-2), ""}, {"", day, ""}} {
		x.InpatientStay = &InpatientStay{c.in, c.out}
		if got := ready(t, check(t, x)).AdmittedOn; got != c.want {
			t.Errorf("%s to %s: %q", c.in, c.out, got)
		}
	}
}

// The clock runs while a plan has not said whether it pays for care without a ride.
func TestDeadlineWhileAsking(t *testing.T) {
	limit := 100
	call := func(day Date, terms *Contract, more ...Payer) Trip {
		x := commercial(emergency())
		x.DateOfService, x.Outcome, x.NoTransportReason = day, NoTransport, "refused_after_care"
		x.Payers[0].Contract = terms
		x.Payers = append(x.Payers, more...)
		return x
	}
	known := func() *Contract { return &Contract{Source: "contract", FilingLimitDays: &limit} }
	r := check(t, call("2026-12-01", known()))
	stops(t, r, "record", "pays for that is not on file")
	if r.FilingDeadline != "2027-03-11" || len(r.Holds) != 1 || len(r.Notes) != 0 {
		t.Error(r.FilingDeadline, r.Holds, r.Notes)
	}
	r = check(t, call("2026-12-01", nil)) // the limit is asked once the plan pays
	if r.FilingDeadline != "" || len(r.Holds) != 1 {
		t.Error(r.FilingDeadline, r.Holds)
	}
	r = check(t, call("2026-08-01", known()))
	stops(t, r, "filing_deadline", "days ago")
	second := Payer{Kind: Commercial, Name: "Second Plan", OfficeAllyID: "T0099", MemberID: "S2", Active: T(), Contract: &Contract{Source: "contract", FilingLimitDays: new(int)}}
	*second.Contract.FilingLimitDays = 60
	r = check(t, call("2026-12-01", known(), second))
	if r.FilingDeadline != "2027-01-30" || len(r.Holds) != 2 {
		t.Error(r.FilingDeadline, r.Holds)
	}
}

// Miles that no ambulance could have driven in that time.
func TestMilesAgainstTheClock(t *testing.T) {
	for _, c := range []struct {
		miles, from, to string
		ok              bool
	}{{"9.4", "09:00", "09:12", true}, {"94", "09:00", "09:12", false}, {"94", "09:00", "10:15", true}, {"94", "23:30", "00:45", true}, {"94", "23:55", "00:05", false},
		{"1.4", "09:00", "09:01", true}, {"3", "09:00", "09:00", false}, {"94", "", "09:12", true}, {"94", "09:00", "", true}, {"940", "09:00", "17:00", false}} {
		x := commercial(emergency())
		x.Mileage = Mileage{Charted: q(c.miles)}
		x.PickupTime, x.DropoffTime = c.from, c.to
		r := check(t, x)
		if c.ok {
			ready(t, r)
		} else {
			stops(t, r, "mileage", "miles an hour")
		}
	}
}
