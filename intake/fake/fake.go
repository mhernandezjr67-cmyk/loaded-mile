// Package fake makes care reports the way other charting products export them,
// with an answer key that the program never sees. Everything in it is made up.
package fake

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"time"
)

// Agency is a made-up agency and the product it charts in.
type Agency struct {
	ID, Name, Number, Style, Zone string
	Staff                         []Person
	Places                        []Place
	Units                         []string
}

type Person struct{ Number, First, Last, Level string }

type Place struct{ Code, Name, Street, Zip, Facility, Kind string }

// Trip is what really happened.
type Trip struct {
	Agency                   *Agency
	Number, UUID, Run, Unit  string
	TripID                   string // when our dispatch knows it
	Sent, Moving, Scene      time.Time
	Left, There              time.Time
	Last, First, Birth, Sex  string
	Street, Zip, Phone       string
	Service                  string // eResponse.05
	Outcome                  string // carried, refused, no_patient, tried, dead
	From, To                 *Place // nil is the patient's own home, or a scene
	Home                     bool   // picked up at home
	Crew                     []Person
	Odo, Miles               int // tenths of a mile
	Payer, Member, PayerType string
	Second, Second2          string
	Dx                       []string
	Meds                     []string // RxNorm codes, by IV
	Procs                    []string
	Sign                     string // patient, representative, crew or ""
	PCS                      bool
	Stretcher                bool
	Riders                   int
	Words                    string

	// What was done to the report on purpose, and what must come of it.
	Mess  string
	Twin  string // the report number of the other rider or the double
	Asks  []string
	Stops bool
	NoGo  bool // the report must be refused
}

// Set is one made-up export of several agencies.
type Set struct {
	Agencies []*Agency
	Trips    []*Trip
	Missing  []*Trip // on the run list, with no report
	Files    []File
	Later    []File // corrected reports and repeats, sent afterwards
	Fixed    map[string]string
}

// File is one export. Reports lists the numbers inside.
type File struct {
	Agency  *Agency
	Name    string
	Body    []byte
	Reports []string
}

// Styles are the ways the made-up products write their files.
var Styles = []string{"modern", "older", "restless", "batch", "blanks"}

var (
	lasts  = strings.Fields("Quillfeather Marrowby Ostrander Tamsin Vexler Wrenford Yarborough Zamudio Pickerel Halloway Bramblett Cordova Delacruz Eastwick Fennimore Garrity Huxtable Ibarra Jessop Kittredge Lombard Mendiola Norcross Oyelaran Pettibone Quiroga Rasmussen Sandoval Thibodeaux Underhill")
	firsts = strings.Fields("Agnes Bertram Celestino Dorothea Efren Florence Gideon Hortensia Ignatius Josefina Kermit Leocadia Mortimer Nadine Octavio Prudence Quentin Rosalinda Silas Theodora Ulises Verbena Wendell Ximena Yolanda Zebulon")
	sts    = strings.Fields("Pecan Mesquite Bluebonnet Juniper Caliche Windmill Pumpjack Cottonwood Dustdevil Ocotillo")
	zips   = []string{"79701", "79703", "79705", "79707", "77002", "77030", "77089", "76104", "79401", "78205"}
	dxs    = []string{"R07.9", "R55", "S72.001A", "I63.9", "J44.1", "R41.82", "E11.649", "M62.81", "Z74.01", "N18.6"}
)

func uuid(r *rand.Rand) string {
	b := make([]byte, 16)
	for i := range b {
		b[i] = byte(r.UintN(256))
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func one[T any](r *rand.Rand, l []T) T { return l[r.IntN(len(l))] }

// Make makes n calls for the made-up agencies. The same seed gives the same calls.
func Make(n int, seed uint64) *Set {
	r := rand.New(rand.NewPCG(seed, 7))
	s := &Set{Fixed: map[string]string{}}
	for i, style := range Styles {
		a := &Agency{ID: "AGY-" + strings.ToUpper(style), Name: "Sample " + strings.ToUpper(style[:1]) + style[1:] + " EMS", Number: fmt.Sprintf("9%05d", i+1), Style: style, Zone: "America/Chicago"}
		if style == "blanks" {
			a.Zone = "America/Denver"
		}
		for k := range 14 {
			a.Staff = append(a.Staff, Person{fmt.Sprintf("8%d%04d", i, k+1), firsts[(k*7+i*3)%len(firsts)], lasts[(k*11+i*5)%len(lasts)], []string{"9925007", "9925005", "9925001"}[k%3]})
		}
		for k := range 6 {
			a.Units = append(a.Units, fmt.Sprintf("M%d", k+1))
		}
		z := zips[i%5]
		a.Places = []Place{{"H1", "Sample Regional Hospital " + z, "100 Main St", z, "1701005", "hospital"}, {"H2", "Pretend Mercy Hospital " + z, "200 Oak Ave", z, "1701005", "hospital"},
			{"N1", "Shady Mesquite Skilled Care " + z, "300 Elm St", z, "1701035", "skilled_nursing"}, {"A1", "Bluebonnet Assisted Living " + z, "400 Ash St", z, "1701001", "custodial_facility"},
			{"D1", "Caliche Dialysis Center " + z, "500 Fir St", z, "1701017", "dialysis_center"}, {"N2", "Windmill Care Home " + z, "600 Yew St", z, "1701007", ""}}
		s.Agencies = append(s.Agencies, a)
	}
	for i := range n {
		a := s.Agencies[i%len(s.Agencies)]
		t := s.call(r, a, i)
		s.mess(r, t, i)
	}
	s.pack(r)
	return s
}

func (s *Set) call(r *rand.Rand, a *Agency, i int) *Trip {
	zone, err := time.LoadLocation(a.Zone)
	if err != nil {
		panic(err)
	}
	t := &Trip{Agency: a, Number: fmt.Sprintf("26-%06d", i+1), UUID: uuid(r), Run: fmt.Sprintf("%s%07d", a.ID[4:5], i+1), Unit: one(r, a.Units)}
	t.Sent = time.Date(2026, 1, 1, 0, 0, 0, 0, zone).Add(time.Duration(r.IntN(358*24*60)) * time.Minute)
	t.Moving = t.Sent.Add(time.Duration(1+r.IntN(4)) * time.Minute)
	t.Scene = t.Moving.Add(time.Duration(4+r.IntN(15)) * time.Minute)
	t.Left = t.Scene.Add(time.Duration(8+r.IntN(20)) * time.Minute)
	t.There = t.Left.Add(time.Duration(6+r.IntN(40)) * time.Minute)
	t.Last, t.First = one(r, lasts), one(r, firsts)
	t.Birth = time.Date(1931+r.IntN(75), time.Month(1+r.IntN(12)), 1+r.IntN(28), 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	t.Sex = one(r, []string{"M", "F"})
	t.Street, t.Zip = fmt.Sprintf("%d %s St", 100+r.IntN(9800), one(r, sts)), one(r, zips)
	t.Phone = fmt.Sprintf("432-555-%04d", r.IntN(10000))
	medic, emt := a.Staff[3*r.IntN(5)%12], a.Staff[1+3*r.IntN(4)]
	t.Crew = []Person{medic, emt}
	t.Odo, t.Miles = 100_000+r.IntN(900_000), 8+r.IntN(400)
	t.Dx = []string{one(r, dxs)}
	if x := one(r, dxs); x != t.Dx[0] {
		t.Dx = append(t.Dx, x)
	}
	t.Payer, t.PayerType, t.Member = "Medicare", "MB", fmt.Sprintf("1EG4TE5MK%02d", r.IntN(100))
	switch r.IntN(6) {
	case 0:
		t.Payer, t.PayerType, t.Member = "Texas Medicaid", "MC", fmt.Sprintf("5%08d", r.IntN(1e8))
	case 1:
		t.Payer, t.PayerType, t.Member = "Sample Star Health Plan", "CI", fmt.Sprintf("SSH%07d", r.IntN(1e7))
	case 2:
		t.Second, t.Second2 = "Texas Medicaid", fmt.Sprintf("5%08d", r.IntN(1e8))
	}
	t.Stretcher = r.IntN(10) > 0
	t.Riders = 1
	t.Outcome = "carried"
	t.Words = "Crew arrived to find the patient " + one(r, []string{"sitting in a chair", "in bed", "on the floor", "with staff"}) + "."
	if i%3 > 0 {
		t.Service, t.Home = "2205001", r.IntN(2) == 0
		t.To = &a.Places[r.IntN(2)]
		if r.IntN(3) == 0 {
			t.Procs = append(t.Procs, "268400002")
		}
		if r.IntN(5) == 0 {
			t.Meds = append(t.Meds, "703")
		}
		if r.IntN(25) == 0 {
			t.Procs = append(t.Procs, "450601000124103")
		}
		t.Sign = one(r, []string{"patient", "patient", "representative", "crew"})
		switch r.IntN(20) {
		case 0:
			t.Outcome, t.To, t.Sign = "refused", nil, ""
		case 1:
			t.Outcome, t.To, t.Sign = "no_patient", nil, ""
		case 2:
			if r.IntN(3) == 0 {
				t.Outcome, t.To, t.Sign = "tried", nil, ""
			}
		}
	} else {
		t.Service, t.PCS, t.Sign = "2205017", true, one(r, []string{"patient", "representative"})
		t.From, t.To = &a.Places[2+r.IntN(3)], &a.Places[r.IntN(5)]
		if t.From == t.To {
			t.To = &a.Places[0]
		}
		t.Service = map[bool]string{true: "2205019", false: "2205017"}[t.To.Kind == "hospital"]
	}
	return t
}

func (t *Trip) copyFor(r *rand.Rand) *Trip {
	x := *t
	x.UUID, x.Number = uuid(r), t.Number+"B"
	x.Crew, x.Dx, x.Procs, x.Meds = append([]Person{}, t.Crew...), append([]string{}, t.Dx...), append([]string{}, t.Procs...), append([]string{}, t.Meds...)
	return &x
}

// mess gives some reports the troubles real ones have.
func (s *Set) mess(r *rand.Rand, t *Trip, i int) {
	carried := t.Outcome == "carried"
	ask := func(stops bool, code string) { t.Asks, t.Stops = append(t.Asks, code), t.Stops || stops }
	add := func() { s.Trips = append(s.Trips, t) }
	switch k := r.IntN(100); {
	case k == 0:
		t.Mess = "no report"
		s.Missing = append(s.Missing, t)
		return
	case k == 1 && carried:
		t.Mess, t.Left = "times backwards", t.Scene.Add(-9*time.Minute)
		ask(true, "times_backwards")
	case k == 2 && carried:
		t.Mess = "unclear building"
		t.To = &t.Agency.Places[5]
		ask(true, "place_kind")
	case k == 3 && t.Outcome != "no_patient": // without a patient the file has no name to go by
		t.Mess, t.Last, t.First = "practice report", "Test", "Patient"
		ask(true, "test_report")
	case k == 4 && carried:
		t.Mess = "unknown crew"
		t.Crew[1] = Person{"777777", "Nobody", "Known", "9925005"}
		ask(true, "crew_unknown")
	case k == 5 && carried && t.Agency.Style != "batch":
		t.Mess, t.Miles = "odometer backwards", -t.Miles
		ask(true, "miles")
	case k == 6 && carried && t.Service == "2205001":
		t.Mess = "dead at the scene"
		t.Outcome, t.To, t.Sign = "dead", nil, ""
		ask(true, "when_pronounced")
	case (k == 7 || k == 8) && carried && t.Service == "2205001": // two patients in one ambulance
		x := t.copyFor(r)
		x.Last, x.First, x.Birth, x.Member = one(r, lasts), "Second", "1970-03-04", fmt.Sprintf("1EG4TE5MJ%02d", r.IntN(100))
		x.Payer, x.PayerType, x.Second = "Medicare", "MB", ""
		t.Riders, x.Riders = 2, 2
		t.Mess, x.Mess = "two patients", "two patients"
		t.Twin, x.Twin = x.Number, t.Number
		s.Trips = append(s.Trips, x)
	case k == 9 && carried: // the same trip charted on two tablets
		x := t.copyFor(r)
		t.Mess, x.Mess = "charted twice", "charted twice"
		t.Twin, x.Twin = x.Number, t.Number
		ask(true, "same_trip_twice")
		x.Asks, x.Stops = []string{"same_trip_twice"}, true
		s.Trips = append(s.Trips, x)
	case k == 10 && carried:
		t.Mess, t.Birth = "born after the trip", "2027-02-02"
		ask(true, "birth_date")
	case k == 11:
		t.Mess, t.Number, t.NoGo = "no report number", "", true
	case k == 12 && carried && t.Service == "2205001":
		t.Mess, t.Riders = "other report missing", 2
		ask(false, "other_report_missing")
	}
	add()
	_ = i
}

func (s *Set) pack(r *rand.Rand) {
	by := map[*Agency][]*Trip{}
	for _, t := range s.Trips {
		by[t.Agency] = append(by[t.Agency], t)
	}
	for _, a := range s.Agencies {
		l := by[a]
		sort.SliceStable(l, func(i, j int) bool { return l[i].Sent.Before(l[j].Sent) })
		size := map[string]int{"batch": 100, "older": 20, "blanks": 7}[a.Style]
		if size == 0 {
			size = 1
		}
		for i := 0; i < len(l); i += size {
			part := l[i:min(i+size, len(l))]
			f := File{Agency: a, Name: fmt.Sprintf("%s-%05d.xml", strings.ToLower(a.ID), i/size+1), Body: Write(a, part, r)}
			for _, t := range part {
				f.Reports = append(f.Reports, t.Number)
			}
			s.Files = append(s.Files, f)
			switch k := r.IntN(100); {
			case k < 6: // the product sends the same file again
				s.Later = append(s.Later, File{a, "again-" + f.Name, Write(a, part, r), f.Reports})
			case k < 14: // a corrected report
				t := part[r.IntN(len(part))]
				if t.NoGo || t.Number == "" || t.Mess != "" {
					continue
				}
				x := *t
				switch r.IntN(3) {
				case 0: // only the narrative
					x.Words += " Spelling corrected."
					s.Fixed[t.Agency.ID+"/"+t.Number] = "same"
				case 1:
					if x.Outcome == "no_patient" {
						continue
					}
					x.Member += "9"
					s.Fixed[t.Agency.ID+"/"+t.Number] = "changed"
				case 2:
					if x.Outcome != "carried" {
						continue
					}
					x.Miles += 7
					s.Fixed[t.Agency.ID+"/"+t.Number] = "changed"
				}
				s.Later = append(s.Later, File{a, "fixed-" + f.Name, Write(a, []*Trip{&x}, r), []string{t.Number}})
			}
		}
	}
}
