// Package world makes up agencies, facilities and trips, and keeps its own answers
// to who owes what. It shares no rule and no sum with the program it checks.
package world

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"loadedmile/facilities/internal/desk"
	"loadedmile/facilities/internal/owes"
)

// Plan sizes a world.
type Plan struct {
	Seed     uint64
	Agencies int
	Months   int
	Trips    int    // for each agency in each month
	First    string // YYYY-MM; empty means 2026-01
}

// Told is what a person will answer on the trip's page.
type Told struct {
	Day  string
	Form map[string]string
}

// Truth is what really happened, and so what the program must come to.
type Truth struct {
	Agency, Trip, Kind, Day string
	Facility                string // who owes, or empty when the insurance does
	Stuck                   string // the state it stays in, because nobody ever answers
	Cents                   int64
	Ready                   string // the day the last piece arrives
	ByPerson                bool   // it arrives by a person, after 6 in the morning
	Told                    []Told
}

// Delivery is one message on one day.
type Delivery struct {
	Day    string
	Feed   desk.Feed
	Repeat bool
}

// World is everything made up.
type World struct {
	Plan       Plan
	Agencies   []desk.Agency
	Facilities map[string][]desk.Facility
	Lists      map[string]desk.Terms            // price lists
	Contracts  map[string]map[string]desk.Terms // by agency and facility
	Truths     []*Truth
	Deliveries []Delivery
	First      string // first day
	LastDay    string
}

var first = []string{"Pat", "Lee", "Robin", "Casey", "Jules", "Morgan", "Dana", "Alex"}
var last = []string{"Sampleton", "Fakenham", "Placeholt", "Testerman", "Pretendo", "Exampleton", "Dummond", "Mockridge"}

func add(day string, n int) string {
	d, _ := time.Parse(time.DateOnly, day)
	return d.AddDate(0, 0, n).Format(time.DateOnly)
}

func monthEnd(day string) string {
	d, _ := time.Parse(time.DateOnly, day)
	return time.Date(d.Year(), d.Month()+1, 0, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}

func ptr(b bool) *bool { return &b }

// New makes a world. The same plan gives the same world.
func New(p Plan) *World {
	if p.First == "" {
		p.First = "2026-01"
	}
	w := &World{Plan: p, Facilities: map[string][]desk.Facility{}, Lists: map[string]desk.Terms{}, Contracts: map[string]map[string]desk.Terms{}, First: p.First + "-01"}
	start, _ := time.Parse(time.DateOnly, w.First)
	w.LastDay = start.AddDate(0, p.Months, 0).Format(time.DateOnly)
	names := []string{"Bayline EMS", "Cedar Fork Fire & EMS", "Northline Medical Transport", "Juniper Valley EMS", "Two Mile Ambulance", "Sweetpine EMS"}
	ids := []string{"BAY", "CFA", "NLM", "JVA", "TMA", "SWP"}
	for i := range p.Agencies {
		id := ids[i%len(ids)]
		if i >= len(ids) {
			id = fmt.Sprintf("%s%d", id, i/len(ids)+1)
		}
		w.agency(rand.New(rand.NewPCG(p.Seed, uint64(i))), id, names[i%len(names)]+" (made up)", i)
	}
	slices.SortStableFunc(w.Deliveries, func(a, b Delivery) int {
		if a.Day < b.Day {
			return -1
		}
		if a.Day > b.Day {
			return 1
		}
		return 0
	})
	return w
}

func (w *World) agency(r *rand.Rand, id, name string, n int) {
	w.Agencies = append(w.Agencies, desk.Agency{ID: id, Name: name, Timezone: "America/Chicago", RemitTo: name + ", PO Box 10" + fmt.Sprint(n) + ", Sampleville, TX", Phone: "555-010-01" + fmt.Sprint(20+n), BilledThrough: add(w.First, -1)})
	fs := []desk.Facility{
		{FacilityID: "N1", Name: "Oak Meadow Nursing", Kind: "nursing_home"}, {FacilityID: "N2", Name: "Elm Court Care Center", Kind: "nursing_home"}, {FacilityID: "N3", Name: "Quiet Pines Nursing", Kind: "nursing_home"},
		{FacilityID: "H1", Name: "Sample County Hospital", Kind: "hospital", PublicEntity: true, MonthlyBoard: n%2 == 1}, {FacilityID: "H2", Name: "Mercy Pointe Hospital", Kind: "hospital"}, {FacilityID: "C1", Name: "Evening Light Hospice", Kind: "hospice"}}
	for i := range fs {
		fs[i].Version, fs[i].Name = 1, fs[i].Name+" (made up)"
		fs[i].Address, fs[i].Contact = fmt.Sprintf("%d Example Rd, Sampleville, TX", 100+i), "Accounts payable"
	}
	w.Facilities[id] = fs
	w.Lists[id] = desk.Terms{LevelCents: map[string]int64{"A0428": 95000, "A0429": 110000, "A0426": 125000, "A0427": 150000, "A0434": 240000}, MileCents: 2150 + int64(n)*7, DueDays: 30,
		CostCents: map[string]int64{"A0428": 31000, "A0429": 36000, "A0426": 42000, "A0427": 48000, "A0434": 90000}, CostMileCents: 650}
	w.Contracts[id] = map[string]desk.Terms{
		"N1": {LevelCents: map[string]int64{"A0428": 38500, "A0426": 52000}, MileCents: 1133, DueDays: 30, InterestBps: 1000},
		"H2": {LevelCents: map[string]int64{"A0428": 41000, "A0426": 56075, "A0434": 121050}, MileCents: 1299, DueDays: 45, InterestBps: 750},
		"C1": {LevelCents: map[string]int64{"A0428": 36025}, MileCents: 975, DueDays: 15},
	}
	w.Deliveries = append(w.Deliveries, Delivery{Day: w.First, Feed: desk.Feed{MessageID: "facilities", AgencyID: id, Facilities: fs}})
	start, _ := time.Parse(time.DateOnly, w.First)
	msg := 0
	for m := range w.Plan.Months {
		month := start.AddDate(0, m, 0)
		for i := range w.Plan.Trips {
			w.trip(r, id, fmt.Sprintf("%s-F%02d%04d", id, m+1, i+1), month.AddDate(0, 0, r.IntN(28)).Format(time.DateOnly), &msg)
		}
	}
}

// price is this world's own sum: whole cents for a mile, rounded half up on the total.
func (w *World) price(agency, facility, level string, tenths int64) int64 {
	t := w.Lists[agency]
	if c, ok := w.Contracts[agency][facility]; ok {
		t = c
		if t.LevelCents[level] == 0 {
			return 0 // the contract does not name this level: a person must price it
		}
	}
	whole := tenths * t.MileCents
	miles := whole / 10
	if whole%10 >= 5 {
		miles++
	}
	return t.LevelCents[level] + miles
}

func (w *World) trip(r *rand.Rand, agency, id, day string, msg *int) {
	home := []string{"N1", "N2", "N3"}[r.IntN(3)]
	other := map[string]string{"N1": "N2", "N2": "N3", "N3": "N1"}[home]
	hospital := []string{"H1", "H2"}[r.IntN(2)]
	t := desk.Trip{TripID: id, Version: 1, Patient: last[r.IntN(8)] + ", " + first[r.IntN(8)], Level: "A0428", MilesTenths: int64(10 + r.IntN(400)),
		Facts: owes.Facts{ServiceDate: day, PayerKind: "medicare", MedicallyNecessary: ptr(true), From: owes.Place{Kind: "nursing_home", FacilityID: home}, To: owes.Place{Kind: "doctor_office"}}}
	f := &t.Facts
	x := &Truth{Agency: agency, Trip: id, Day: day}
	partA := func() {
		f.Stays = []owes.Stay{{Kind: "snf_part_a", FacilityID: home, From: add(day, -5), To: add(day, 9)}}
	}
	inHospital := func(from, to string) {
		f.Stays = []owes.Stay{{Kind: "hospital_inpatient", FacilityID: hospital, From: from, To: to}}
		f.From = owes.Place{Kind: "hospital", FacilityID: hospital}
	}
	proof := "eligibility"
	var later []func() // facts that come with later messages, one message each
	tell := func(form map[string]string) { x.Told = append(x.Told, Told{Form: form}) }
	why := "Asked by phone, made up"
	switch k := r.IntN(24); k {
	case 0, 1, 2:
		x.Kind, x.Facility = "doctor visit in a Part A stay", home
		partA()
		f.Purpose = "doctor_visit"
	case 3:
		x.Kind, x.Facility = "imaging center in a Part A stay, and back", home
		partA()
		f.Purpose, f.ReturnLeg, f.To = "outside_site", true, f.From
		f.From = owes.Place{Kind: "outside_site"}
	case 4:
		x.Kind = "dialysis in a Part A stay"
		partA()
		f.Purpose, f.To = "dialysis", owes.Place{Kind: "dialysis_center"}
	case 5:
		x.Kind = "to a hospital bed from a Part A stay"
		partA()
		f.Stays[0].To = day
		f.Stays = append(f.Stays, owes.Stay{Kind: "hospital_inpatient", FacilityID: hospital, From: day})
		f.Purpose, f.To = "admission", owes.Place{Kind: "hospital", FacilityID: hospital}
	case 6:
		x.Kind, x.Facility = "from one nursing home to another", home
		partA()
		f.Stays[0].To = day
		f.Stays = append(f.Stays, owes.Stay{Kind: "snf_part_a", FacilityID: other, From: day})
		f.Purpose, f.To = "transfer", owes.Place{Kind: "nursing_home", FacilityID: other}
	case 7, 8, 9:
		x.Kind, x.Facility = "a test elsewhere during a hospital stay", hospital
		inHospital(add(day, -2), add(day, 3))
		f.Purpose, f.To = "test_during_stay", owes.Place{Kind: "outside_site"}
		t.Level = []string{"A0428", "A0426"}[r.IntN(2)]
	case 10:
		x.Kind = "home from the hospital"
		inHospital(add(day, -4), day)
		f.Purpose, f.To = "going_home", owes.Place{Kind: "home"}
	case 11:
		x.Kind, x.Facility = "hospice, for the illness; a person asks", "C1"
		f.Stays = []owes.Stay{{Kind: "hospice", FacilityID: "C1", From: add(day, -40)}}
		f.Purpose, f.From, f.To = "hospital_outpatient", owes.Place{Kind: "home"}, owes.Place{Kind: "hospital", FacilityID: hospital}
		tell(map[string]string{"field": "related", "value": "yes", "why": why})
	case 12:
		x.Kind = "hospice, for something else; a person asks"
		f.Stays = []owes.Stay{{Kind: "hospice", FacilityID: "C1", From: add(day, -40)}}
		f.Purpose, f.From, f.To = "hospital_outpatient", owes.Place{Kind: "home"}, owes.Place{Kind: "hospital", FacilityID: hospital}
		tell(map[string]string{"field": "related", "value": "no", "why": why})
	case 13, 14:
		x.Kind, x.Facility = "Texas Medicaid refused: no authorization", []string{home, hospital}[k-13]
		f.PayerKind, f.Purpose, f.RequestedBy = "medicaid", "doctor_visit", x.Facility
		proof = "denied_bill"
		bill := int64(70000 + r.IntN(50000))
		later = append(later, func() { f.Payer = owes.Payer{Status: "denied", Denial: "no_authorization", BillCents: bill} })
		if _, ok := w.Contracts[agency][x.Facility]; !ok {
			x.Cents = bill // the law gives the amount of the refused bill
		}
	case 15:
		x.Kind, x.Facility = "an ordinary ride of a Medicaid resident; a person asks", home
		f.PayerKind, f.Purpose, f.RequestedBy = "medicaid", "doctor_visit", home
		f.Stays = []owes.Stay{{Kind: "nursing_home", FacilityID: home, From: add(day, -300)}}
		tell(map[string]string{"field": "severely_disabled", "value": "no", "why": why})
	case 16:
		x.Kind = "a severely disabled Medicaid resident"
		f.PayerKind, f.Purpose, f.RequestedBy, f.SeverelyDisabled = "medicaid", "doctor_visit", home, ptr(true)
		f.Stays = []owes.Stay{{Kind: "nursing_home", FacilityID: home, From: add(day, -300)}}
	case 17:
		x.Kind, x.Facility = "nobody knew what for; a person asks", home
		partA()
		tell(map[string]string{"field": "purpose", "value": "doctor_visit", "why": why})
	case 18:
		x.Kind, x.Stuck = "nobody ever says what for", "question"
		partA()
	case 19:
		x.Kind, x.Facility = "Medicare had paid by mistake", hospital
		inHospital(add(day, -3), add(day, 1))
		f.Purpose, f.To = "test_during_stay", owes.Place{Kind: "outside_site"}
		f.Payer = owes.Payer{Status: "paid", PaidCents: 30000}
		later = append(later, func() { f.Payer = owes.Payer{Status: "denied", Denial: "bundled"} })
	case 20:
		x.Kind, x.Facility = "a Medicare plan says the nursing home pays; a person decides", home
		partA()
		f.PayerKind, f.Purpose = "medicare_advantage", "doctor_visit"
		tell(map[string]string{"field": "decision", "value": home, "why": why})
	case 21:
		x.Kind, x.Facility = "the payer said a facility owes; a person finds the stay", home
		f.Purpose = "doctor_visit"
		later = append(later, func() { f.Payer = owes.Payer{Status: "denied", Denial: "bundled"} })
		tell(map[string]string{"field": "stays", "kind": "snf_part_a", "facility": home, "from": add(day, -3), "to": "", "why": why})
	case 22:
		x.Kind, x.Facility = "no insurance, and a signed agreement", hospital
		f.PayerKind, f.Purpose, f.Agreement = "none", "other", &owes.Agreement{FacilityID: hospital, SignedBy: "A. Admin", SignedOn: add(day, -1)}
		proof = "agreement"
	default:
		x.Kind = "an ordinary trip"
		f.Purpose, f.From, f.To = "emergency_care", owes.Place{Kind: "scene"}, owes.Place{Kind: "hospital", FacilityID: hospital}
		f.Emergency, t.Level = true, "A0427"
	}
	if x.Facility != "" && x.Cents == 0 {
		x.Cents = w.price(agency, x.Facility, t.Level, t.MilesTenths)
		if x.Cents == 0 {
			t.Level = "A0428"
			x.Cents = w.price(agency, x.Facility, t.Level, t.MilesTenths)
		}
	}
	paperByPerson := x.Facility != "" && len(x.Told) == 0 && r.IntN(4) == 0
	if x.Facility != "" && !paperByPerson {
		later = append(later, func() { f.Documents = append(f.Documents, owes.Document{DocumentID: "doc-" + id, Kind: proof}) })
	}
	// Nothing may depend on the order in which stays are listed or facts arrive.
	r.Shuffle(len(f.Stays), func(i, j int) { f.Stays[i], f.Stays[j] = f.Stays[j], f.Stays[i] })
	r.Shuffle(len(later), func(i, j int) { later[i], later[j] = later[j], later[i] })
	// The trip's messages: the first a day or two after, the rest days or weeks later.
	at := add(day, 1+r.IntN(2))
	send := func() {
		*msg++
		copied := t
		copied.Facts.Stays = slices.Clone(t.Facts.Stays)
		copied.Facts.Documents = slices.Clone(t.Facts.Documents)
		d := Delivery{Day: at, Feed: desk.Feed{MessageID: fmt.Sprintf("msg-%d", *msg), AgencyID: agency, Trips: []desk.Trip{copied}}}
		w.Deliveries = append(w.Deliveries, d)
		if r.IntN(5) == 0 { // the same message once more, now or later
			d.Repeat, d.Day = true, add(at, r.IntN(12))
			w.Deliveries = append(w.Deliveries, d)
		}
	}
	send()
	for _, change := range later {
		at = add(at, 1+r.IntN(20))
		change()
		t.Version++
		send()
	}
	x.Ready = at
	for i := range x.Told {
		at = add(at, r.IntN(6))
		x.Told[i].Day = at
		x.Ready, x.ByPerson = at, true
	}
	if paperByPerson {
		at = add(at, r.IntN(9))
		x.Told = append(x.Told, Told{Day: at, Form: map[string]string{"field": "documents", "kind": proof, "document": "fax-" + id, "why": why}})
		x.Ready, x.ByPerson = at, true
	}
	if r.IntN(6) == 0 { // an old version straggles in after the newest
		w.Deliveries = append(w.Deliveries, w.straggler(id, add(at, 3)))
	}
	w.Truths = append(w.Truths, x)
}

// straggler repeats a trip's first message much later. It must change nothing.
func (w *World) straggler(trip, day string) Delivery {
	for _, d := range w.Deliveries {
		if len(d.Feed.Trips) == 1 && d.Feed.Trips[0].TripID == trip {
			d.Day, d.Repeat = day, true
			d.Feed.MessageID += "-late" // a new message that carries an old version
			return d
		}
	}
	panic("the trip was never sent")
}

// Cut is the invoice a trip belongs on: the first month end that is not before the trip,
// and by whose closing, at 6 the next morning, everything was in.
func (x *Truth) Cut() string {
	c := monthEnd(x.Day)
	for {
		if closes := add(c, 1); x.Ready < closes || x.Ready == closes && !x.ByPerson {
			return c
		}
		c = monthEnd(add(c, 1))
	}
}
