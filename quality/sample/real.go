package sample

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"loadedmile/quality/measure"
	"loadedmile/state/nemsis"
)

// Person is one of the made-up crew.
type Person struct {
	ID, Name, Level string
	Medic           bool
}

// Crew is the made-up agency's.
var Crew = []Person{
	{"BAY-101", "Avery Sample", "9925007", true}, {"BAY-102", "Blair Example", "9925005", false}, {"BAY-103", "Casey Placeholder", "9925007", true}, {"BAY-104", "Devon Mockup", "9925005", false},
	{"BAY-105", "Emery Testwood", "9925007", true}, {"BAY-106", "Finley Draft", "9925005", false}, {"BAY-107", "Gray Demo", "9925007", true}, {"BAY-108", "Harper Trial", "9925005", false},
	{"BAY-109", "Indigo Specimen", "9925007", true}, {"BAY-110", "Jules Dummy", "9925005", false}, {"BAY-111", "Kai Pattern", "9925007", true}, {"BAY-112", "Lane Model", "9925005", false},
}

var (
	firsts = []string{"Alex", "Bailey", "Cameron", "Dana", "Ellis", "Frankie", "Georgie", "Hollis", "Jamie", "Kendall", "Logan", "Morgan", "Parker", "Quinn", "Reese", "Skyler"}
	lasts  = []string{"Testwood", "Samplesen", "Mockington", "Exampler", "Placehold", "Demoson", "Fakenham", "Trialby"}
)

// teller builds one likely call.
type teller struct {
	r     *rand.Rand
	f     *measure.Facts
	x     Extra
	t     time.Time // the clock of the story
	month int       // months since the first one, for what changes over time
	medic Person
	mate  Person
	say   []string
}

func (s *teller) p(chance float64) bool { return s.r.Float64() < chance }
func (s *teller) n(low, high int) *float64 {
	v := float64(low + s.r.IntN(high-low+1))
	return &v
}
func (s *teller) tell(form string, a ...any) { s.say = append(s.say, fmt.Sprintf(form, a...)) }
func (s *teller) wait(low, high int) {
	s.t = s.t.Add(time.Duration(low+s.r.IntN(high-low+1)) * time.Minute)
}

// carefulness is how often a person writes the smaller things down.
func (s *teller) careful(base float64) bool {
	n := int(s.medic.ID[len(s.medic.ID)-1] - '0')
	return s.p(base + []float64{0, 0.04, 0, -0.03, 0, 0.02, 0, 0.05, 0, -0.22}[n])
}

type normal struct{ sbp, hr, rr, spo2, gcs float64 }

func (s *teller) vital(b normal) *measure.Vital {
	near := func(v, by float64) *float64 { x := math.Round(v + (s.r.Float64()*2-1)*by); return &x }
	v := measure.Vital{At: s.t, SBP: near(b.sbp, 9), HR: near(b.hr, 7), RR: near(b.rr, 2), SpO2: near(b.spo2, 1), GCS: ptr(b.gcs)}
	v.DBP = near(*v.SBP*0.6, 6)
	v.SpO2 = ptr(math.Min(100, *v.SpO2))
	v.Motor = "6"
	v.AVPU = "3326001"
	if b.gcs < 15 {
		v.AVPU = "3326003"
	}
	if b.gcs < 10 {
		v.AVPU, v.Motor = "3326005", "5"
	}
	if b.gcs < 5 {
		v.AVPU, v.Motor = "3326007", "1"
	}
	s.f.Vitals = append(s.f.Vitals, v)
	return &s.f.Vitals[len(s.f.Vitals)-1]
}

func (s *teller) give(code, route string, dose float64, units string) {
	s.f.Meds = append(s.f.Meds, measure.Med{At: s.t, Code: code, Route: route, Dose: &dose, Units: units, By: s.medic.ID})
}

func (s *teller) do(code string, attempts float64, worked bool) {
	p := measure.Proc{At: s.t, Code: code, Attempts: &attempts, Success: "yes", By: s.medic.ID}
	if !worked {
		p.Success = "no"
	}
	s.f.Procs = append(s.f.Procs, p)
}

const (
	iv, im, nasal, inhaled, byMouth, bone = "9927023", "9927017", "9927031", "9927009", "9927035", "9927021"
	mg, mcg, lpm, ml, grams               = "3706021", "3706015", "3706013", "3706019", "3706001"
)

// Likely makes one likely chart of a call at a time. month is how many months the
// made-up agency has kept charts by then.
func Likely(r *rand.Rand, n, month int, start time.Time) (*measure.Facts, Extra) {
	pair := r.IntN(len(Crew) / 2)
	s := &teller{r: r, t: start, month: month, medic: Crew[pair*2], mate: Crew[pair*2+1]}
	if s.p(0.25) { // somebody else rides along
		s.mate = Crew[r.IntN(len(Crew)/2)*2+1]
	}
	f := &measure.Facts{UUID: nemsis.NewUUID(), Number: fmt.Sprintf("%s-%04d", start.Format("060102"), n%10000), Agency: "000101", Unit: fmt.Sprintf("Medic %d", pair%4+1), Start: start,
		Crew: []string{s.medic.ID, s.mate.ID}, Service: "2205001", Mode: []string{"2223001"}, Contact: "4227001", Eval: "4228001", Transport: "4230001", Arrest: "3001001", Injured: "no", Times: map[string]time.Time{}}
	s.f = f
	s.x = Extra{CrewLevel: []string{s.medic.Level, s.mate.Level}, First: pick(r, firsts...), Last: pick(r, lasts...), Place: "Y92.0"}
	f.Sex = pick(r, "male", "female")
	f.AgeYears = s.n(24, 91)
	at := func(name string) { f.Times[name] = s.t }
	at("eTimes.01")
	s.wait(1, 2)
	at("eTimes.03")
	f.Start = s.t
	s.wait(1, 3)
	at("eTimes.05")
	// Fewer drives with lights and siren since a change of the dispatch rules.
	quiet := 0.24
	if month >= 9 {
		quiet = 0.47
	}
	if s.p(quiet) {
		f.ToScene, f.Mode = []string{"2224019"}, []string{"2223005"}
	} else {
		f.ToScene = []string{"2224015"}
	}
	s.wait(4, 11)
	at("eTimes.06")
	s.wait(1, 2)
	at("eTimes.07")

	kinds := []struct {
		weight int
		tell   func(*teller)
	}{{13, chest}, {14, breath}, {6, stroke}, {4, sugar}, {5, seizure}, {15, fall}, {9, crash}, {7, faint}, {9, belly}, {4, overdose}, {2, arrest}, {5, childFever}, {3, childAsthma}, {2, childHurt}, {12, transfer}, {4, mind}, {5, noNeed}, {1, birth}}
	total := 0
	for _, k := range kinds {
		total += k.weight
	}
	at0 := r.IntN(total)
	for _, k := range kinds {
		if at0 -= k.weight; at0 < 0 {
			k.tell(s)
			break
		}
	}
	if f.Transport == "4230001" {
		s.wait(3, 7)
		at("eTimes.09")
		urgent := slices.ContainsFunc(f.Alert, func(a string) bool { return a != "4224001" })
		if urgent || s.p(0.12) {
			f.TransportMode = []string{"4218011"}
		} else {
			f.TransportMode = []string{"4218015"}
		}
		s.wait(9, 24)
		if !strings.HasPrefix(f.Service, "2205005") && s.careful(0.9) && len(f.Vitals) > 0 {
			v := *last(f.Vitals)
			v.At, v.Before = s.t.Add(-4*time.Minute), false
			v.Pain, v.Glucose, v.ECG, v.Rhythm = nil, nil, nil, nil
			better := func(p *float64, to, by float64) *float64 {
				if p == nil {
					return nil
				}
				x := *p
				if x < to {
					x = math.Min(to, x+by)
				}
				return &x
			}
			v.SpO2 = better(v.SpO2, 97, 4)
			f.Vitals = append(f.Vitals, v)
			s.pain(v.At)
		}
		at("eTimes.11")
		s.wait(4, 12)
		at("eTimes.12")
		if f.Destination == "" {
			f.Destination, f.Designation = "Sample General Hospital", []string{"9908007"}
		}
		s.tell("Taken to %s. Report given to the nurse.", f.Destination)
	}
	s.wait(8, 20)
	at("eTimes.13")
	if f.Alert == nil {
		f.Alert = []string{"4224001"}
	}
	if s.p(0.006) {
		f.Asked = true
		s.tell("Crew asks for a review of this call.")
	}
	s.x.Narrative = strings.Join(s.say, " ")
	return f, s.x
}

func last[T any](l []T) *T { return &l[len(l)-1] }

// pain asks again how much it hurts, when it hurt before. This got better over time.
func (s *teller) pain(at time.Time) {
	for _, v := range s.f.Vitals {
		if v.Pain != nil && *v.Pain > 0 {
			if s.careful(0.55 + 0.02*float64(min(s.month, 12))) {
				got := s.n(1, 3)
				if s.p(0.2) {
					*got = 0
				}
				last(s.f.Vitals).Pain = ptr(math.Max(0, *v.Pain-*got))
			}
			return
		}
	}
}

func (s *teller) patient() string {
	who := map[string]string{"male": "man", "female": "woman"}[s.f.Sex]
	if s.f.Minor() {
		who = map[string]string{"male": "boy", "female": "girl"}[s.f.Sex]
	}
	return fmt.Sprintf("%s %s, a %s old %s,", s.x.First, s.x.Last, strings.TrimSuffix(s.f.Age(), "s"), who)
}

func (s *teller) twelveLead(chance float64) {
	if s.careful(chance) {
		v := last(s.f.Vitals)
		v.ECG, v.Rhythm = []string{"3304007"}, []string{"9901047"}
		s.do("268400002", 1, true)
		s.tell("12-lead done.")
	}
}

func (s *teller) line() {
	s.do("392230005", pick(s.r, 1.0, 1, 1, 2), true)
}

func chest(s *teller) {
	f := s.f
	f.Complaint, f.Symptoms, f.Impressions = "Chest pain", []string{"R07.9"}, []string{"R07.9"}
	s.tell("Found %s sitting up, with chest pain for %d minutes.", s.patient(), 10+s.r.IntN(110))
	v := s.vital(normal{142, 88, 18, 97, 15})
	v.Pain = s.n(3, 8)
	s.wait(2, 4)
	bad := s.p(0.09)
	s.twelveLead(0.97)
	s.line()
	s.give("1191", byMouth, 324, mg)
	if bad {
		last(f.Vitals).Rhythm = []string{pick(s.r, "9901051", "9901053", "9901055")}
		f.Impressions = []string{"I21.3"}
		f.Destination, f.Designation = "Sample Heart Center", []string{"9908033"}
		if s.p(0.93) {
			f.Alert = []string{"4224013"}
			s.tell("ST elevation seen. Alert called to the hospital.")
		}
		s.give("4337", iv, 50, mcg)
	} else if s.p(0.5) {
		s.give("4917", "9927049", 0.4, mg)
		s.tell("Nitroglycerin given, with some relief.")
	}
	s.wait(4, 9)
}

func breath(s *teller) {
	f := s.f
	code := pick(s.r, "J45", "J98.01", "J44.1", "J44.1", "I50.9", "R06.02", "J18.9")
	f.Complaint, f.Symptoms, f.Impressions = "Trouble breathing", []string{"R06.02"}, []string{code}
	low := s.p(0.4)
	b := normal{148, 104, 25, 93, 15}
	if low {
		b.spo2 = 85
	}
	s.tell("Found %s short of breath, speaking in short sentences.", s.patient())
	v := s.vital(b)
	v.Effort = "3315003"
	f.Lungs = []string{map[bool]string{true: "3523029", false: "3523017"}[strings.HasPrefix(code, "J")]}
	s.wait(1, 3)
	if low && s.careful(0.95) || !low && s.p(0.4) {
		s.give("7806", inhaled, 4, lpm)
		s.tell("Oxygen given.")
	}
	if strings.HasPrefix(code, "J45") || strings.HasPrefix(code, "J98") || code == "J44.1" {
		if s.careful(0.93) {
			s.give("435", inhaled, 2.5, mg)
			s.tell("Albuterol by nebulizer.")
		}
	}
	if code == "I50.9" && s.p(0.5) {
		s.do("47545007", 1, true)
		s.tell("CPAP put on.")
	}
	if s.p(0.02) { // tires out
		s.wait(5, 8)
		f.Vitals = append(f.Vitals, measure.Vital{})
		f.Vitals = f.Vitals[:len(f.Vitals)-1]
		s.vital(normal{96, 122, 7, 84, 8})
		s.wait(1, 2)
		s.tube()
	}
	s.wait(3, 8)
}

// tube places a breathing tube, or an easier airway when that does not work.
func (s *teller) tube() {
	f := s.f
	s.vital(normal{118, 110, 12, 95, 6})
	s.give("6130", iv, 100, mg)
	s.give("68139", iv, 80, mg)
	s.wait(1, 2)
	good := s.p(0.8)
	s.do("112798008", map[bool]float64{true: 1, false: 2}[good], good)
	if good {
		s.tell("Breathing tube placed on the first try.")
	} else {
		s.wait(1, 2)
		s.do("424979004", 1, true)
		s.tell("Two tries at a breathing tube did not work. A laryngeal mask was placed.")
	}
	s.wait(1, 2)
	v := s.vital(normal{116, 112, 12, 96, 3})
	if s.p(0.92) {
		v.ETCO2 = s.n(34, 44)
		f.Airways = append(f.Airways, measure.Airway{At: s.t, How: []string{"4004019"}})
		s.tell("Waveform end-tidal CO2 seen.")
	}
	s.wait(2, 3)
	s.vital(normal{112, 108, 12, 97, 3}).ETCO2 = s.n(34, 42)
}

func stroke(s *teller) {
	f := s.f
	f.AgeYears = s.n(52, 90)
	f.Complaint, f.Symptoms, f.Impressions = "Weakness on one side", []string{"R53.1"}, []string{pick(s.r, "I63.9", "I63.9", "G45.9")}
	s.tell("Found %s with weakness on one side and slurred words, last seen well %d minutes before.", s.patient(), 20+s.r.IntN(300))
	v := s.vital(normal{168, 82, 16, 97, 14})
	if s.careful(0.95) {
		v.Glucose = s.n(88, 160)
	}
	// Training on the stroke scale took place in the eighth month.
	chance := 0.74
	if s.month >= 8 {
		chance = 0.95
	}
	if s.careful(chance) {
		v.StrokeScale, v.StrokeResult = "3330001", pick(s.r, "3329005", "3329005", "3329001")
		s.tell("Cincinnati scale done.")
	}
	s.line()
	f.Destination, f.Designation = "Sample Stroke Center", []string{"9908039"}
	if s.careful(0.9) {
		f.Alert = []string{"4224015"}
		s.tell("Stroke alert called.")
	}
	s.wait(6, 14)
}

func sugar(s *teller) {
	f := s.f
	f.Complaint, f.Impressions, f.Symptoms = "Confused", []string{"E16.2"}, []string{"R41.82"}
	s.tell("Found %s confused and sweating.", s.patient())
	v := s.vital(normal{138, 96, 16, 98, float64(9 + s.r.IntN(5))})
	v.Glucose = s.n(24, 57)
	s.wait(2, 5)
	if s.careful(0.97) {
		s.line()
		s.give("4850", iv, 25, grams)
		s.tell("Blood sugar %g. Dextrose given.", *v.Glucose)
		s.wait(5, 8)
		w := s.vital(normal{132, 84, 16, 98, 15})
		w.Glucose = s.n(110, 210)
	}
	if s.p(0.45) {
		f.Transport, f.Reason = "4230009", []string{"4231001"}
		s.tell("Now awake. Does not want to go to the hospital. Will eat with family.")
	}
}

func seizure(s *teller) {
	f := s.f
	f.AgeYears = s.n(6, 70)
	still := s.p(0.35)
	f.Complaint, f.Impressions = "Seizure", []string{map[bool]string{true: "G40.901", false: "G40.909"}[still]}
	s.tell("Called for %s after a seizure.", s.patient())
	v := s.vital(normal{136, 108, 18, 95, 11})
	v.Glucose = s.n(80, 150)
	if still {
		if s.careful(0.95) {
			s.give("6960", im, 10, mg)
			s.tell("Still seizing. Midazolam given.")
		}
	}
	s.kilos(0.8)
	s.wait(4, 9)
	s.vital(normal{128, 94, 16, 97, 14})
}

func (s *teller) kilos(chance float64) {
	if s.f.Minor() && s.careful(chance) {
		s.f.WeightKG = ptr(math.Round(8 + 2.6**s.f.AgeYears))
	}
}

func fall(s *teller) {
	f := s.f
	f.AgeYears = s.n(58, 96)
	f.Injured, f.Complaint = "yes", "Fell"
	head := s.p(0.25)
	f.Impressions = []string{pick(s.r, "S79.91", "S59.91", "T14.90")}
	f.Causes, f.FallFeet = []string{"W18.30"}, ptr(0)
	s.tell("Found %s on the floor after a fall.", s.patient())
	b := normal{146, 84, 16, 97, 15}
	if head {
		f.Impressions = []string{"S09.90"}
		b.gcs = 14
	}
	v := s.vital(b)
	if s.careful(0.93) {
		v.Pain = s.n(2, 9)
	}
	if head && s.careful(0.6) {
		v.ETCO2 = s.n(33, 42)
	}
	s.wait(3, 6)
	if v.Pain != nil && *v.Pain >= 6 && s.p(0.7) {
		s.line()
		s.give("4337", iv, 50, mcg)
		s.tell("Fentanyl given for pain.")
	}
	if f.Impressions[0] == "S79.91" {
		s.do("302488007", 1, true)
	}
	if !head && f.Impressions[0] == "T14.90" && s.p(0.3) {
		f.Transport, f.Reason = "4230009", []string{"4231001"}
		s.tell("Helped up. Walks as usual. Does not want to go.")
	}
	s.wait(4, 9)
}

func crash(s *teller) {
	f := s.f
	f.AgeYears = s.n(17, 78)
	s.x.Place = "Y92.4"
	f.Injured, f.Complaint, f.Causes, f.Impressions = "yes", "Car crash", []string{"V43.52"}, []string{pick(s.r, "T14.90", "S19.9", "S29.9")}
	bad := s.p(0.16)
	s.tell("Car crash. Found %s in the driver's seat.", s.patient())
	b := normal{132, 92, 18, 98, 15}
	if bad {
		b = normal{92, 124, 26, 93, 13}
		f.Impressions = []string{"T07"}
		f.High = []string{pick(s.r, "2903013", "2903005", "2903021")}
	}
	v := s.vital(b)
	if s.careful(0.92) {
		v.Pain = s.n(3, 9)
	}
	if bad {
		s.line()
		s.give("7806", inhaled, 10, lpm)
		s.give("4337", iv, 50, mcg)
		if s.p(0.94) {
			f.Destination, f.Designation = "Sample Trauma Center", []string{pick(s.r, "9908021", "9908023")}
		}
		if s.careful(0.9) {
			f.Alert = []string{"4224003"}
			s.tell("Trauma alert called.")
		}
		s.wait(4, 13)
		s.vital(normal{98, 118, 22, 96, 13})
	} else if s.p(0.35) {
		f.Transport, f.Reason = "4230009", []string{"4231001"}
		s.tell("No pain when pressed on the neck. Does not want to go.")
	}
	s.wait(4, 10)
}

func faint(s *teller) {
	s.f.Complaint, s.f.Impressions, s.f.Symptoms = "Fainted", []string{"R55"}, []string{"R55"}
	s.tell("Found %s awake after fainting.", s.patient())
	v := s.vital(normal{122, 76, 16, 97, 15})
	v.Glucose = s.n(85, 160)
	s.wait(2, 4)
	s.twelveLead(0.86)
	if s.p(0.2) {
		s.f.Transport, s.f.Reason = "4230009", []string{"4231001"}
		s.tell("Feels well now and does not want to go. Risks explained.")
	}
	s.wait(4, 9)
}

func belly(s *teller) {
	s.f.Complaint, s.f.Impressions, s.f.Symptoms = "Belly pain", []string{pick(s.r, "R10.84", "R11.1", "R53.1")}, []string{"R10.84"}
	s.tell("Found %s with belly pain since the morning.", s.patient())
	s.vital(normal{134, 86, 17, 98, 15}).Pain = s.n(2, 8)
	if s.p(0.4) {
		s.line()
		s.give("26225", iv, 4, mg)
	}
	s.wait(5, 11)
}

func overdose(s *teller) {
	f := s.f
	f.AgeYears = s.n(19, 58)
	f.Complaint, f.Impressions = "Not waking up", []string{"F11"}
	s.tell("Found %s hard to wake, breathing slowly.", s.patient())
	s.vital(normal{112, 92, 6, 86, 6})
	s.give("7806", inhaled, 10, lpm)
	s.wait(1, 3)
	s.give("7242", nasal, 4, mg)
	s.tell("Naloxone given. Breathing better.")
	s.wait(4, 7)
	s.vital(normal{124, 96, 14, 97, 15})
	if s.p(0.35) {
		f.Transport, f.Reason = "4230009", []string{"4231001"}
		s.tell("Awake and does not want to go.")
	}
}

func arrest(s *teller) {
	f := s.f
	f.AgeYears = s.n(44, 88)
	f.Complaint, f.Impressions, f.Arrest = "Not breathing", []string{"I46.9"}, pick(s.r, "3001003", "3001003", "3001003", "3001005")
	s.tell("Found %s without a pulse. CPR started.", s.patient())
	f.Vitals = append(f.Vitals, measure.Vital{At: s.t, HR: ptr(0), RR: ptr(0), GCS: ptr(3), AVPU: "3326007", Motor: "1", Rhythm: []string{pick(s.r, "9901003", "9901035", "9901067")}, ECG: []string{"3304001"}})
	s.do("89666000", 1, true)
	if last(f.Vitals).Rhythm[0] == "9901067" {
		s.do("426220008", 2, true)
		s.tell("Shocked twice.")
	}
	s.wait(1, 2)
	s.do("430824005", 1, true)
	s.give("317361", bone, 1, mg)
	s.wait(3, 4)
	s.do("424979004", 1, true)
	s.wait(1, 2)
	f.Vitals = append(f.Vitals, measure.Vital{At: s.t, HR: ptr(0), RR: ptr(10), ETCO2: s.n(9, 24), GCS: ptr(3), AVPU: "3326007", Motor: "1"})
	f.Airways = append(f.Airways, measure.Airway{At: s.t, How: []string{"4004019"}})
	s.give("317361", bone, 1, mg)
	s.wait(8, 16)
	if s.p(0.4) {
		s.vital(normal{104, 96, 10, 95, 3}).ETCO2 = s.n(32, 44)
		f.Alert = []string{"4224005"}
		s.tell("Pulse came back after %d minutes.", 9+s.r.IntN(14))
	} else {
		f.Transport = "4230013"
		s.tell("No pulse after all steps. Stopped on the doctor's order.")
	}
}

func childFever(s *teller) {
	f := s.f
	months := float64(3 + s.r.IntN(50))
	f.AgeYears = ptr(months / 12)
	s.x.AgeUnit, s.x.Age = "2516007", fmt.Sprintf("%.0f", months)
	f.Complaint, f.Impressions = "Fever", []string{"R50.9"}
	s.tell("Found %s warm and crying, in a parent's arms.", s.patient())
	s.vital(normal{94, 138, 30, 98, 15})
	if s.careful(0.7) {
		s.give("161", byMouth, math.Round(15*(8+2.6*months/12)), mg)
	}
	s.kilos(0.86)
	s.seat()
	s.wait(4, 9)
}

func (s *teller) seat() {
	if s.careful(0.84) {
		s.f.Position = []string{pick(s.r, "4214021", "4214025", "4214001")}
	} else {
		s.f.Position = []string{"4214015"}
	}
}

func childAsthma(s *teller) {
	f := s.f
	f.AgeYears = s.n(3, 14)
	f.Complaint, f.Impressions, f.Symptoms = "Trouble breathing", []string{"J45"}, []string{"R06.2"}
	s.tell("Found %s wheezing.", s.patient())
	v := s.vital(normal{104, 124, 32, 91, 15})
	v.Effort = "3315003"
	f.Lungs = []string{"3523029"}
	if s.careful(0.95) {
		s.give("435", inhaled, 2.5, mg)
		s.tell("Albuterol by nebulizer.")
	}
	s.kilos(0.85)
	if *f.AgeYears < 8 {
		s.seat()
	}
	s.wait(4, 9)
	s.vital(normal{106, 118, 26, 96, 15})
}

func childHurt(s *teller) {
	f := s.f
	f.AgeYears = s.n(4, 16)
	f.Injured, f.Complaint, f.Impressions, f.Causes, f.FallFeet = "yes", "Fell from a swing", []string{"S59.91"}, []string{"W09.1"}, ptr(4)
	s.tell("Found %s holding one arm.", s.patient())
	v := s.vital(normal{110, 104, 20, 99, 15})
	v.Pain = s.n(4, 9)
	if s.p(0.6) {
		s.give("4337", nasal, 40, mcg)
		s.tell("Fentanyl given in the nose.")
	}
	s.kilos(0.88)
	if *f.AgeYears < 8 {
		s.seat()
	}
	s.wait(5, 9)
}

func transfer(s *teller) {
	f := s.f
	f.Service, f.Mode, f.ToScene = "2205005", []string{"2223005"}, []string{"2224019"}
	f.AgeYears = s.n(48, 90)
	s.x.Place = "Y92.23"
	f.Complaint, f.Impressions = "Transfer for a higher level of care", []string{pick(s.r, "I50.9", "J18.9", "N39.0", "S79.91")}
	s.tell("Transfer of %s from Sample General Hospital.", s.patient())
	s.vital(normal{132, 80, 17, 96, 15})
	f.Destination, f.Designation = "Sample Regional Hospital", []string{"9908007"}
	s.wait(8, 15)
	s.vital(normal{130, 80, 17, 96, 15})
}

func mind(s *teller) {
	f := s.f
	f.AgeYears = s.n(17, 66)
	f.Complaint, f.Impressions = "Upset and confused", []string{"R41.0"}
	s.tell("Found %s pacing and shouting.", s.patient())
	s.vital(normal{142, 112, 20, 98, 14})
	if s.p(0.35) {
		s.give("6960", im, 5, mg)
		s.tell("Midazolam given to keep everyone safe.")
		if s.p(0.5) {
			s.do("386423001", 1, true)
			s.tell("Soft restraints used, checked every 5 minutes.")
		}
		s.wait(5, 8)
		s.vital(normal{128, 96, 16, 96, 14})
	}
	s.wait(4, 9)
}

func noNeed(s *teller) {
	f := s.f
	f.Complaint, f.Impressions = "Wants to be checked", []string{"Z00.00"}
	f.Transport, f.Reason = "4230009", []string{"4231001"}
	s.tell("Checked %s at their own wish. No complaint.", s.patient())
	v := s.vital(normal{128, 78, 15, 98, 15})
	if !s.careful(0.8) {
		v.SpO2 = nil
	}
	s.wait(4, 8)
}

func birth(s *teller) {
	f := s.f
	f.Sex, f.AgeYears = "female", s.n(19, 40)
	f.Complaint, f.Impressions = "In labor", []string{"O80"}
	s.tell("Found %s in labor. Baby born at home, crying at once.", s.patient())
	s.vital(normal{122, 98, 20, 98, 15})
	s.do("22633006", 1, true)
	f.Alert = []string{"4224007"}
	s.wait(8, 15)
	s.vital(normal{118, 92, 18, 98, 15})
}
