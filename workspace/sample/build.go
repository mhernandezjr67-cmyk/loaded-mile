// Package sample makes up a billing company's book: 24 ambulance agencies and as
// many trips as asked for. The same number always gives the same trip, so nothing
// has to be stored. Every person, agency and place is invented. Medicare numbers
// start with 0, which no real one does.
package sample

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"loadedmile/workspace/records"
)

// AsOf is the day the sample book is read on.
const AsOf = "2026-12-30"

const firstTrip = 700001

// Book is a sample source with N trips.
type Book struct{ N int }

var agencies = []records.Agency{
	{AgencyID: "BAY", Name: "Bayline EMS"}, {AgencyID: "CFA", Name: "Cedar Fork Fire & EMS"}, {AgencyID: "NLM", Name: "Northline Medical Transport"}, {AgencyID: "GUL", Name: "Gullwing Ambulance"},
	{AgencyID: "PRX", Name: "Prairie Cross EMS"}, {AgencyID: "SAL", Name: "Saltgrass Mobile Care"}, {AgencyID: "TWO", Name: "Two Rivers Ambulance"}, {AgencyID: "HRN", Name: "Heron Point EMS"},
	{AgencyID: "MES", Name: "Mesquite County EMS"}, {AgencyID: "LAN", Name: "Lantern Medical Transport"}, {AgencyID: "PIN", Name: "Pinecrest Volunteer EMS"}, {AgencyID: "COP", Name: "Copperline Ambulance"},
	{AgencyID: "BLU", Name: "Bluestem EMS"}, {AgencyID: "RDG", Name: "Ridgeline Transport"}, {AgencyID: "OAK", Name: "Oak Hollow Fire & EMS"}, {AgencyID: "TID", Name: "Tidewater Ambulance"},
	{AgencyID: "WIL", Name: "Willow Bend EMS"}, {AgencyID: "KES", Name: "Kestrel Medical Transport"}, {AgencyID: "FEN", Name: "Fenner Valley EMS"}, {AgencyID: "JUN", Name: "Juniper Pass Ambulance"},
	{AgencyID: "LRK", Name: "Larkmoor EMS"}, {AgencyID: "MAG", Name: "Magnolia City EMS"}, {AgencyID: "CUT", Name: "Cutwater Rescue"}, {AgencyID: "STB", Name: "Stillbrook Medical Transport"},
}

var users = []records.User{{UserID: "msalinas", Name: "M. Salinas"}, {UserID: "dreyes", Name: "D. Reyes"}, {UserID: "kpham", Name: "K. Pham"}, {UserID: "jwhitcomb", Name: "J. Whitcomb"}}

var (
	lasts     = strings.Fields("Abernathy Boudreaux Calloway Dinh Escamilla Fontenot Galindo Hargrove Ibarra Jessup Kowalczyk Landry Montemayor Nwosu Ostrander Pickering Quintanilla Rutledge Sandoval Thibodeaux Underhill Villarreal Whitmire Yarbrough Zeller Ashworth Broussard Castaneda Delacroix Eubanks Farrow Guidry Holloway Iverson Jaramillo Kessler Lockhart Maldonado Nesbitt Okonkwo Pruett Quarles Renfro Saldivar Trammell Urbina Vance Wexler Ybarra Zamora Arceneaux Blackwell Cantrell Dorsett Ellison Fairbanks Grantham Hinojosa Ingram Joubert Kimbrough Lattimore Mireles Navarro Overstreet Pham Radcliffe Stovall Tolliver Upchurch Vasquez Winslow")
	womens    = strings.Fields("Denise Marjorie Anh Gloria Teresa Beatrice Lorraine Yolanda Sylvia Nadine Ruthanne Priscilla Carmen Imelda Geneva Maxine Delphine Juanita Opal Corinne Adele Bernice Constance Doreen Estela Frieda Graciela Harriet Inez Josefina Lucille Mavis Nettie Odessa Pearl Rosalind Selma Tamsin Verna Winifred")
	mens      = strings.Fields("Harold Luis Curtis Wendell Otis Ramon Clifford Emmett Dale Hector Alton Vernon Leland Roscoe Tomas Floyd Ernest Stuart Desmond Abel Amos Burton Cecil Dewey Elmer Forrest Gilbert Horace Isidro Jerome Kermit Lyle Milton Norbert Orville Percy Quentin Rufus Sherman Thaddeus")
	streets   = strings.Split("Heron Bay Ln,Cutwater Dr,Old Mill Rd,Saltgrass Ct,Fenner St,Larkmoor Ave,Tidewater Blvd,Post Oak Run,Juniper Pass,Kestrel Way,Stillbrook Dr,Bluestem Ct", ",")
	towns     = strings.Split("Houston TX 77089,Houston TX 77034,Webster TX 77598,Houston TX 77060,Alvin TX 77511,Pearland TX 77578,Pasadena TX 77504,League City TX 77573", ",")
	hospitals = strings.Split("St. Brendan Medical Center,Lakeshore General Hospital,Harbor Point Heart Hospital,Coastal Trauma Center", ",")
	nursing   = strings.Split("Willow Bend Nursing & Rehab,Ridgeline Skilled Nursing,Fenner Street Care Center", ",")
	dialysis  = strings.Split("Clearwater Dialysis Center,Pinecrest Kidney Center", ",")
	medics    = strings.Split("J. Okafor,R. Amador,K. Dawes,C. Whitlow,A. Brandt,L. Oyelaran", ",")
	emts      = strings.Split("T. Lindqvist,S. Pruitt,M. Trevino,D. Castellan,P. Nakagawa,H. Osei", ",")
)

type payer struct {
	id, name, short string
	kind            string // medicare, advantage, medicaid, commercial, self
	allow           float64
	days            int // usual days to pay
	appeal          int
	appealWhy       string
}

var payers = map[string]payer{
	"medicare":   {"medicare", "Medicare Part B", "Medicare", "medicare", 0, 16, 125, "Medicare allows 120 days from the day you get the notice, and counts 5 days for the mail."},
	"advantage":  {"advantage", "Gulfstar Advantage", "Gulfstar", "advantage", 0, 28, 180, "The sample Gulfstar contract allows 180 days."},
	"medicaid":   {"medicaid", "Texas Medicaid", "Medicaid", "medicaid", 0, 21, 120, "Texas Medicaid allows 120 days from the denial."},
	"commercial": {"commercial", "Meridian Health Plan", "Meridian", "commercial", .62, 33, 180, "The sample Meridian contract allows 180 days."},
	"self":       {"self", "Patient, no coverage found", "Patient", "self", 1, 0, 0, ""},
}

// Sample amounts in cents: allowed by Medicare and Texas Medicaid, and the
// agencies' own prices. They only need to look right.
var (
	medicareCents = map[string]int64{"A0428": 28883, "A0426": 34659, "A0429": 46213, "A0427": 54877, "A0425": 933}
	medicaidCents = map[string]int64{"A0428": 22803, "A0426": 27364, "A0429": 36485, "A0427": 43326, "A0425": 778}
	priceCents    = map[string]int64{"A0428": 87500, "A0426": 110000, "A0429": 115000, "A0427": 165000, "A0425": 2200}
	serviceText   = map[string]string{"A0428": "BLS, non-emergency", "A0426": "ALS 1, non-emergency", "A0429": "BLS, emergency", "A0427": "ALS 1, emergency", "A0425": "Ground mileage, loaded"}
)

type call struct {
	key, what, dx, dxText, dx2, dx2Text string
	emergency, als                      bool
	dispatch, story                     string
	care                                []string
	from, to                            string // kinds of place
}

var calls = []call{
	{"chest", "chest pain", "R07.9", "Chest pain, unspecified", "", "", true, true, "Dispatched as a 911 call for chest pain. Caller reports the pain started 30 minutes ago.", "Chest pain while walking, 7 out of 10, no history. 12-lead shows no ST elevation. IV established in the left arm. Aspirin 324 mg given by mouth.", []string{"12-lead ECG", "IV access", "Aspirin 324 mg by mouth"}, "home", "hospital"},
	{"breath", "shortness of breath", "R06.02", "Shortness of breath", "", "", true, true, "Dispatched as a 911 call for trouble breathing. Caller reports the patient cannot finish a sentence.", "Shortness of breath worsening overnight, wheezing in all fields. Albuterol nebulizer given with improvement. IV established.", []string{"Cardiac monitor", "Albuterol nebulizer", "IV access"}, "home", "hospital"},
	{"ams", "altered mental status", "R41.82", "Altered mental status, unspecified", "", "", true, true, "Dispatched as a 911 call for a person who is not making sense.", "Patient confused, does not know the day. Blood glucose 104. IV established, monitor shows sinus rhythm.", []string{"Blood glucose check", "Cardiac monitor", "IV access"}, "home", "hospital"},
	{"fall", "a fall with hip pain", "M25.551", "Pain in right hip", "", "", true, false, "Dispatched as a 911 call for a fall. Caller reports the patient cannot stand.", "Fall from standing, right hip pain 7 out of 10, no shortening or rotation. Hip splinted. Two-person lift to the stretcher.", []string{"Splinting", "Vital signs every 5 minutes"}, "home", "hospital"},
	{"belly", "abdominal pain", "R10.9", "Unspecified abdominal pain", "", "", true, false, "Dispatched as a 911 call for abdominal pain.", "Abdominal pain for six hours, tender in the lower right. Unable to walk because of the pain. Transported in position of comfort.", []string{"Position of comfort", "Vital signs every 10 minutes"}, "home", "hospital"},
	{"faint", "fainting", "R55", "Syncope and collapse", "", "", true, true, "Dispatched as a 911 call for a person who fainted.", "Fainted while standing at a counter, no injury. 12-lead shows sinus bradycardia. IV established. Blood pressure 88/50 when sitting up.", []string{"12-lead ECG", "IV access"}, "scene", "hospital"},
	{"dialysis", "dialysis, bed-confined", "N18.6", "End stage renal disease", "Z74.01", "Bed confinement status", false, false, "Scheduled dialysis ride, part of a standing order three days a week.", "Patient is bed-confined: unable to get up without help, unable to walk and unable to sit in a chair, because of contractures of both legs. Moved by two-person sheet lift.", []string{"Two-person sheet lift", "Oxygen by cannula"}, "nursing", "dialysis"},
	{"discharge", "a hospital discharge, bed-confined", "Z74.01", "Bed confinement status", "", "", false, false, "Scheduled discharge from the hospital.", "Patient is bed-confined: unable to get up without help, unable to walk and unable to sit in a chair, because of a stage 4 sacral wound. Remained lying flat for the whole trip.", []string{"Two-person sheet lift", "Vital signs"}, "hospital", "nursing"},
}

func callNamed(k string) call {
	for _, c := range calls {
		if c.key == k {
			return c
		}
	}
	panic(k)
}

// build is one trip while it is being made.
type build struct {
	t     *records.Trip
	r     *rand.Rand
	n     int // which trip, counting from 0
	age   int // days since the trip
	call  call
	pay   payer
	miles int64 // tenths
	code  string
	hold  *kind
	seq   int
	owes  int64
}

var (
	asOf       = mustDay(AsOf)
	recentFrom = ago(14)
)

func mustDay(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}
func ago(n int) string             { return asOf.AddDate(0, 0, -n).Format("2006-01-02") }
func after(d string, n int) string { return mustDay(d).AddDate(0, 0, n).Format("2006-01-02") }
func pretty(d string) string       { return mustDay(d).Format("Jan 2") }

func pick[T any](b *build, l []T) T    { return l[b.r.IntN(len(l))] }
func (b *build) chance(p float64) bool { return b.r.Float64() < p }

func (b Book) About() records.About {
	return records.About{AsOf: AsOf, MadeUp: true, Agencies: agencies, Users: users}
}

func (b Book) Trip(agencyID, tripID string) (*records.Trip, error) {
	n, err := strconv.Atoi(tripID)
	if err != nil || n < firstTrip || n >= firstTrip+b.N || strconv.Itoa(n) != tripID {
		return nil, records.ErrNotFound
	}
	t := b.make(n - firstTrip)
	if t.AgencyID != agencyID {
		return nil, records.ErrNotFound
	}
	return t, nil
}

func (b Book) Each(f func(records.Summary) error) error {
	const chunk = 512
	work := runtime.GOMAXPROCS(0)
	parts := make([]chan []records.Summary, (b.N+chunk-1)/chunk)
	for i := range parts {
		parts[i] = make(chan []records.Summary, 1)
	}
	var next sync.Mutex
	at := 0
	for range work {
		go func() {
			for {
				next.Lock()
				p := at
				at++
				next.Unlock()
				if p >= len(parts) {
					return
				}
				out := make([]records.Summary, 0, chunk)
				for i := p * chunk; i < min(b.N, (p+1)*chunk); i++ {
					out = append(out, b.make(i).Summary)
				}
				parts[p] <- out
			}
		}()
	}
	for _, c := range parts {
		for _, s := range <-c {
			if err := f(s); err != nil {
				return err
			}
		}
	}
	return nil
}

// make builds trip n from nothing but its number.
func (bk Book) make(n int) *records.Trip {
	b := &build{r: rand.New(rand.NewPCG(uint64(n), 20261230)), n: n, t: &records.Trip{}}
	t := b.t
	// Oldest first, spread over a year, a little busier lately.
	b.age = int(365 * pow(1-float64(n+1)/float64(bk.N+1), 1.1))
	t.TripID = strconv.Itoa(firstTrip + n)
	t.AgencyID = agencies[min(b.r.IntN(len(agencies)), b.r.IntN(len(agencies)+6))%len(agencies)].AgencyID
	t.DateOfService = ago(b.age)
	t.Items, t.Payments, t.Papers, t.History = []records.Item{}, []records.Payment{}, []records.Paper{}, []records.Event{}
	t.Claim.Checks, t.Claim.Replies = []records.Check{}, []records.Reply{}

	b.hold = b.chooseKind()
	b.choosePeople()
	b.writeChart()
	b.code = map[[2]bool]string{{true, true}: "A0427", {true, false}: "A0429", {false, true}: "A0426", {false, false}: "A0428"}[[2]bool{b.call.emergency, b.call.als}]
	b.writePapers()
	if b.hold != nil && b.hold.before != nil {
		b.hold.before(b)
	}
	b.writeClaim()
	b.live()
	t.Service = b.code
	if len(t.Items) > 0 {
		t.Status = "needs_person"
		t.StatusText = t.Items[0].Title
	}
	t.Recent = []records.Did{}
	for _, e := range t.History {
		if e.UserID == records.Autopilot && e.At[:10] > recentFrom {
			t.Recent = append(t.Recent, records.Did{RecordID: e.RecordID, At: e.At, Kind: e.Kind, Did: e.Did})
		}
	}
	return t
}

func pow(x, p float64) float64 {
	// x is between 0 and 1. Good enough, and the same on every machine.
	y := x
	for f := p - 1; f > 0.001; f -= 0.1 {
		y *= 0.9 + 0.1*x
	}
	return y
}

func (b *build) choosePeople() {
	t := b.t
	key := pick(b, []string{"chest", "breath", "ams", "fall", "fall", "belly", "faint", "dialysis", "dialysis", "discharge", "discharge"})
	pay := pick(b, []string{"medicare", "medicare", "medicare", "medicare", "medicare", "advantage", "advantage", "medicaid", "medicaid", "commercial", "commercial", "self"})
	if h := b.hold; h != nil {
		if len(h.calls) > 0 {
			key = pick(b, h.calls)
		}
		if len(h.payers) > 0 {
			pay = pick(b, h.payers)
		}
	}
	if key == "dialysis" && (pay == "self" || pay == "commercial") {
		pay = "medicare"
	}
	b.call, b.pay = callNamed(key), payers[pay]
	first, sex := pick(b, womens), "F"
	if b.chance(.48) {
		first, sex = pick(b, mens), "M"
	}
	t.PatientName = pick(b, lasts) + ", " + first
	birth := 1932 + b.r.IntN(28)
	if pay == "medicaid" || pay == "commercial" || pay == "self" {
		birth = 1964 + b.r.IntN(40)
	}
	t.BirthDate = fmt.Sprintf("%d-%02d-%02d", birth, 1+b.r.IntN(12), 1+b.r.IntN(28))
	town := strings.Fields(pick(b, towns))
	z := len(town)
	t.Patient = records.Patient{Sex: sex, Phone: fmt.Sprintf("(555) 555-0%03d", 100+b.r.IntN(100)), Address: fmt.Sprintf("%d %s, %s, %s %s", 100+b.r.IntN(8900), pick(b, streets), strings.Join(town[:z-2], " "), town[z-2], town[z-1])}
	const L = "ACDEFGHJKMNPQRTUVWXY"
	d := func() string { return strconv.Itoa(b.r.IntN(10)) }
	l := func() string { return string(L[b.r.IntN(len(L))]) }
	switch pay {
	case "medicare":
		t.MemberID = "0" + l() + d() + d() + "-" + l() + l() + d() + "-" + l() + l() + d() + d()
	case "medicaid":
		t.MemberID = fmt.Sprintf("0%08d", b.r.IntN(100000000))
	case "self":
	default:
		t.MemberID = "0" + l() + l() + fmt.Sprintf("%08d", b.r.IntN(100000000))
	}
	t.Payer = b.pay.name
}

func (b *build) place(kind string) string {
	switch kind {
	case "home":
		return "Home"
	case "scene":
		return "Scene, " + pick(b, streets)
	case "nursing":
		return pick(b, nursing)
	case "dialysis":
		return pick(b, dialysis)
	}
	return pick(b, hospitals)
}

var letter = map[string]string{"home": "R", "scene": "S", "nursing": "N", "dialysis": "J", "hospital": "H"}

func (b *build) writeChart() {
	t, c := b.t, b.call
	b.miles = int64(21 + b.r.IntN(180))
	t.Chart.Unit = pick(b, []string{"Medic ", "Ambulance ", "Unit "}) + strconv.Itoa(2+b.r.IntN(40))
	t.Chart.Crew = []string{pick(b, emts) + ", EMT", pick(b, emts) + ", EMT"}
	if c.als {
		t.Chart.Crew[0] = pick(b, medics) + ", paramedic"
	}
	if t.Chart.Crew[0] == t.Chart.Crew[1] {
		t.Chart.Crew[1] = "B. Ferris, EMT"
	}
	t.Chart.From, t.Chart.To = b.place(c.from), b.place(c.to)
	hour, min := 6+b.r.IntN(15), b.r.IntN(60)
	at := func(add int) string { m := hour*60 + min + add; return fmt.Sprintf("%02d:%02d", m/60%24, m%60) }
	odo := int64(200000 + b.r.IntN(700000))
	t.Chart.Sections = []records.Section{
		{RecordID: "chart-dispatch", Title: "Dispatch", Text: c.dispatch + " Call received " + at(0) + ", unit on the way " + at(2) + "."},
		{RecordID: "chart-story", Title: "What the crew wrote", Text: c.story + " " + pick(b, []string{"No change on the way.", "Report given to the receiving nurse.", "Transported without incident."})},
		{RecordID: "chart-care", Title: "Care given", Text: strings.Join(c.care, ". ") + "."},
		{RecordID: "chart-vitals", Title: "Vital signs", Text: fmt.Sprintf("%s: blood pressure %d/%d, pulse %d, breathing %d, oxygen %d%%.", at(14), 104+b.r.IntN(50), 60+b.r.IntN(30), 62+b.r.IntN(44), 14+b.r.IntN(8), 92+b.r.IntN(7))},
		{RecordID: "chart-miles", Title: "Miles and times", Text: fmt.Sprintf("Left the pickup %s, arrived %s. Odometer %s at pickup and %s at arrival: %s loaded miles.", at(24), at(24+int(b.miles/8)), tenths(odo), tenths(odo+b.miles), tenths(b.miles))},
	}
}

func tenths(n int64) string { return fmt.Sprintf("%d.%d", n/10, n%10) }

func (b *build) section(id string) *records.Section {
	for i := range b.t.Chart.Sections {
		if b.t.Chart.Sections[i].RecordID == id {
			return &b.t.Chart.Sections[i]
		}
	}
	panic(id)
}

func (b *build) paper(kind, title, state, on, text string) {
	b.t.Papers = append(b.t.Papers, records.Paper{RecordID: "paper-" + kind, Kind: kind, Title: title, On: on, State: state, Text: text})
}

// dropPaper takes a paper back out, for trips where it is the problem.
func (b *build) dropPaper(kind string) {
	for i, p := range b.t.Papers {
		if p.Kind == kind {
			b.t.Papers = append(b.t.Papers[:i], b.t.Papers[i+1:]...)
			return
		}
	}
}

func (b *build) writePapers() {
	t, dos := b.t, b.t.DateOfService
	switch {
	case b.pay.id == "self":
		b.paper("eligibility", "Eligibility answer", "problem", dos, "Checked Medicare, Texas Medicaid and 40 plans. No active coverage found for this name and birth date.")
	default:
		b.paper("eligibility", "Eligibility answer", "on_file", dos, fmt.Sprintf("%s says the patient was active on %s. Member %s. No other coverage reported.", t.Payer, dos, t.MemberID))
	}
	if b.pay.id != "self" {
		b.paper("signature", "Signature", "on_file", dos, "The patient signed on "+dos+" and agreed to billing.")
	}
	if !b.call.emergency && (b.pay.id == "medicare" || b.pay.id == "advantage") {
		signed, who := after(dos, -b.r.IntN(2)), "Dr. "+pick(b, lasts)
		if b.call.key == "dialysis" {
			signed = after(dos, -(3 + b.r.IntN(50)))
		}
		b.paper("pcs", "Physician certification (PCS)", "on_file", signed, "Signed by "+who+", the attending physician, on "+signed+". Says the patient is bed-confined and cannot travel any other way.")
	}
	if !b.call.emergency && b.pay.id != "self" && (b.call.key == "dialysis" || b.pay.id != "medicare") {
		b.paper("auth", "Prior authorization", "on_file", after(dos, -5), fmt.Sprintf("%s approved the ride. Number SAMPLE%06d, good from %s to %s.", t.Payer, b.r.IntN(1000000), after(dos, -5), after(dos, 40)))
	}
}

func (b *build) allowed(code string) int64 {
	switch b.pay.id {
	case "medicaid":
		return medicaidCents[code]
	case "commercial":
		return priceCents[code] * 62 / 100
	case "self":
		return priceCents[code]
	}
	return medicareCents[code]
}

// expect is what the payer should send, after the patient's share.
func (b *build) expect() (plan, share int64) {
	all := b.allowed(b.code) + b.allowed("A0425")*b.miles/10
	switch b.pay.id {
	case "medicaid":
		return all, 0
	case "self":
		return 0, all
	}
	return all - all/5, all / 5
}

func (b *build) writeClaim() {
	t, c := b.t, b.call
	c1 := &t.Claim
	c1.RecordID = "claim"
	t.ClaimID = "LM" + strings.ToUpper(strconv.FormatInt(int64(b.n)*7919+60466176*36, 36))
	c1.Diagnoses = []records.Code{{Code: c.dx, Text: c.dxText}}
	if c.dx2 != "" {
		c1.Diagnoses = append(c1.Diagnoses, records.Code{Code: c.dx2, Text: c.dx2Text})
	}
	mods := []string{letter[c.from] + letter[c.to]}
	if b.pay.id == "medicaid" && c.emergency {
		mods = append(mods, "ET")
	}
	c1.Lines = []records.Line{
		{RecordID: "line-1", HCPCS: b.code, Text: serviceText[b.code], Modifiers: mods, Units: "1", ChargeCents: priceCents[b.code]},
		{RecordID: "line-2", HCPCS: "A0425", Text: serviceText["A0425"], Modifiers: mods, Units: tenths(b.miles), ChargeCents: priceCents["A0425"] * b.miles / 10},
	}
	t.ChargeCents = c1.Lines[0].ChargeCents + c1.Lines[1].ChargeCents
	t.BalanceCents = t.ChargeCents
}

func (b *build) check(id, name, result, text string) {
	b.t.Claim.Checks = append(b.t.Claim.Checks, records.Check{RecordID: "check-" + id, Name: name, Result: result, Text: text})
}

func (b *build) reply(on, from, text string) string {
	id := fmt.Sprintf("reply-%d", len(b.t.Claim.Replies)+1)
	b.t.Claim.Replies = append(b.t.Claim.Replies, records.Reply{RecordID: id, On: on, From: from, Text: text})
	return id
}

func (b *build) money(on, kind, from string, cents int64, code, text string) string {
	id := fmt.Sprintf("pay-%d", len(b.t.Payments)+1)
	b.t.Payments = append(b.t.Payments, records.Payment{RecordID: id, On: on, Kind: kind, From: from, AmountCents: cents, Code: code, Text: text})
	return id
}

func p(id, label, quote string) records.Proof {
	return records.Proof{RecordID: id, Label: label, Quote: quote}
}

func (b *build) did(on, kind, did, reason string, proof ...records.Proof) {
	b.seq++
	m := 5*60 + b.seq*3 + b.n%40
	b.t.History = append(b.t.History, records.Event{RecordID: fmt.Sprintf("event-%d", b.seq), At: fmt.Sprintf("%sT%02d:%02d:00-06:00", on, m/60, m%60), UserID: records.Autopilot, Kind: kind, Did: did, Reason: reason, Proof: proof})
}

func (b *build) person(on, user, kind, did, reason string) {
	b.seq++
	b.t.History = append(b.t.History, records.Event{RecordID: fmt.Sprintf("event-%d", b.seq), At: fmt.Sprintf("%sT%02d:%02d:00-06:00", on, 9+b.n%7, b.n%60), UserID: user, Kind: kind, Did: did, Reason: reason, Proof: []records.Proof{}})
}
