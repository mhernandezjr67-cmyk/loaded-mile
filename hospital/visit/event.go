// Package visit takes from a hospital's message what billing an ambulance trip needs, and
// puts the messages about one visit together into what the hospital says now.
//
// Everything else in a message is left behind when it is read: Social Security numbers,
// race, religion, relatives, allergies, results, notes. See What for the whole list.
package visit

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/hospital/hl7"
)

// Day is how a date is written.
const Day = "2006-01-02"

// Hospital is how one hospital sends.
type Hospital struct {
	HospitalID string   `json:"hospital_id"` // as the trips name it
	Name       string   `json:"name"`
	Zone       string   `json:"time_zone"` // where its clocks are; America/Chicago when empty
	Senders    []string `json:"senders"`   // what stands in MSH-4, or "MSH-3|MSH-4"
	// Where this hospital puts things that hospitals put in different places. Empty means the usual one.
	VisitNumber string   `json:"visit_number_in,omitempty"` // PV1-19 (usual) or PID-18
	MemberID    string   `json:"member_id_in,omitempty"`    // IN1-49, IN1-36 or IN1-2; when empty, 49 before 36
	Observation []string `json:"observation_codes,omitempty"`
	// Plans says what the hospital's own insurance codes mean.
	Plans map[string]Plan `json:"plans,omitempty"`
	// Quiet is how many hours without any message are odd for this hospital. 0 is 12.
	Quiet int `json:"quiet_hours,omitempty"`
	// Outcome is on when there is an agreement to share how the patient did, for the
	// agency's own quality work. Without it diagnoses are not read.
	Outcome bool `json:"outcome_agreed,omitempty"`
	// FHIR is where to ask, for a hospital that answers questions instead of sending news.
	FHIR *FHIR `json:"fhir,omitempty"`
}

// FHIR is a hospital's address for questions.
type FHIR struct {
	URL      string `json:"url"`
	ClientID string `json:"client_id"`
	Scope    string `json:"scope,omitempty"`
}

// Plan is an insurance as the rest of Loaded Mile names it.
type Plan struct {
	Name string `json:"payer_name"`
	Kind string `json:"kind"`
}

// Place is the hospital's time zone.
func (h *Hospital) Place() *time.Location {
	z := h.Zone
	if z == "" {
		z = "America/Chicago"
	}
	if l, err := time.LoadLocation(z); err == nil {
		return l
	}
	return time.UTC
}

// Address is where somebody gets mail.
type Address struct {
	Street string `json:"street"`
	City   string `json:"city"`
	State  string `json:"state"`
	ZIP    string `json:"zip"`
}

// Person is the patient. In an Event an empty text means nothing new, and "\"\"" that the
// old value goes away.
type Person struct {
	Last    string   `json:"last_name"`
	First   string   `json:"first_name"`
	Middle  string   `json:"middle_name"`
	Suffix  string   `json:"suffix"`
	DOB     string   `json:"birth_date"`
	Sex     string   `json:"sex"` // M, F or empty
	Phone   string   `json:"phone"`
	Address *Address `json:"address"`
	Died    string   `json:"died_at"` // a day or a time; "yes" when only that is known
	Private bool     `json:"private,omitempty"`
}

// Card is one insurance as the hospital has it.
type Card struct {
	Plan      string   `json:"plan_code,omitempty"`
	Payer     string   `json:"payer_name"`
	Kind      string   `json:"kind"`
	Member    string   `json:"member_id"`
	Group     string   `json:"group_number"`
	Holder    string   `json:"holder_name,omitempty"` // when it is not the patient
	HolderDOB string   `json:"holder_birth_date,omitempty"`
	Relation  string   `json:"relation_to_holder,omitempty"` // self, spouse, child or other
	From      string   `json:"valid_from,omitempty"`
	To        string   `json:"valid_to,omitempty"`
	Notes     []string `json:"notes,omitempty"`
	order     int
}

// Guarantor is who pays for a child.
type Guarantor struct {
	Name    string   `json:"name"`
	Address *Address `json:"address"`
	Phone   string   `json:"phone"`
}

// Accident is what the hospital wrote about one.
type Accident struct {
	On    string `json:"on"`
	Kind  string `json:"kind"` // auto, work or other
	State string `json:"state"`
}

// Diagnosis is one the hospital made.
type Diagnosis struct {
	Code string `json:"code"`
	Text string `json:"text"`
	When string `json:"when"` // admitting, working or final
}

// Event is what is kept of one message.
type Event struct {
	Type      string // A04 and so on
	Control   string
	Seq       int64 // the sender's own count, when it keeps one
	Sent      time.Time
	Happened  time.Time
	MRN       string
	Visit     string
	OldMRN    string // for a merge: the number that goes away
	OldVisit  string
	Person    Person
	Class     string // PV1-2 as sent
	Obs       bool
	Admit     string // RFC 3339, or a day
	Discharge string
	Left      string // the hospital's code for how the stay ended
	Cards     []Card
	HasCards  bool
	Guarantor *Guarantor
	Accident  *Accident
	Diagnoses []Diagnosis
}

// What is the list of fields that are kept, for people to read.
var What = []string{
	"MSH: who sent it, when, the kind of message and its number",
	"EVN: what happened and when",
	"PID: name, birth date, sex, address, phone, the hospital's numbers for the patient and the visit, death",
	"PD1 and PV2: whether the patient asked for privacy",
	"PV1: emergency, observation, inpatient or outpatient; admission, discharge and where to",
	"MRG: the numbers a merge takes away",
	"IN1: insurance, its order, numbers, holder and dates",
	"GT1: who pays, used for children only",
	"ACC: day, kind and state of an accident",
	"DG1: diagnoses, only for a hospital that agreed to share how patients did",
}

// Skip says why a message was not used. It is no fault.
type Skip string

func (s Skip) Error() string { return string(s) }

const (
	NotAboutVisits Skip = "not about who the patient is or how they are insured"
	OnlyATest      Skip = "a test message"
	TestPatient    Skip = "a made-up patient the hospital uses for tests"
)

// used are the events that say something here. The rest, such as a bed that is cleaned or
// a doctor who changed, is not read.
var used = func() map[string]bool {
	m := map[string]bool{}
	for _, e := range strings.Fields("A01 A02 A03 A04 A05 A06 A07 A08 A11 A13 A14 A16 A18 A23 A27 A28 A31 A34 A35 A36 A38 A40 A41 A42 P01 P03 P05") {
		m[e] = true
	}
	return m
}()

// From takes what is needed out of a message.
func From(m *hl7.Message, h *Hospital) (*Event, error) {
	zone := h.Place()
	head := m.Head(zone)
	switch {
	case head.Type != "ADT" && head.Type != "BAR" && head.Type != "DFT", !used[head.Event]:
		return nil, NotAboutVisits
	case head.Mode == "T" || head.Mode == "D":
		return nil, OnlyATest
	}
	e := &Event{Type: head.Event, Control: head.Control, Sent: head.Sent}
	e.Seq, _ = strconv.ParseInt(m.First("MSH").Get(13), 10, 64)
	if e.Sent.IsZero() {
		return nil, Bad("MSH-7 has no time, so nobody can tell which message is the newer one")
	}
	e.Happened = e.Sent
	evn := m.First("EVN")
	for _, f := range []int{6, 2} {
		if t, _, clock := hl7.Time(evn.Get(f), zone); clock && t.Before(e.Sent.Add(time.Hour)) {
			e.Happened = t
			break
		}
	}
	pid := m.First("PID")
	if !pid.Has() {
		return nil, Bad("there is no PID segment, so nobody knows who this is about")
	}
	e.MRN = number(pid.Reps(3), "MR")
	if e.MRN == "" {
		e.MRN = number(pid.Reps(2), "MR") // before version 2.3
	}
	pv1 := m.First("PV1")
	e.Visit = clean(pv1.Get(19))
	if a := clean(pid.Get(18)); h.VisitNumber == "PID-18" && a != "" || e.Visit == "" {
		e.Visit = a
	}
	if e.MRN == "" && e.Visit == "" {
		return nil, Bad("PID-3, PID-18 and PV1-19 are all empty, so the patient has no number")
	}
	if mrg := m.First("MRG"); mrg.Has() {
		e.OldMRN = number(mrg.Reps(1), "MR")
		if e.OldMRN == "" {
			e.OldMRN = number(mrg.Reps(4), "MR")
		}
		e.OldVisit = clean(mrg.Get(5))
		if a := clean(mrg.Get(3)); h.VisitNumber == "PID-18" && a != "" || e.OldVisit == "" {
			e.OldVisit = a
		}
	}
	e.Person = person(pid, zone)
	if testName.MatchString(e.Person.Last) || testName.MatchString(e.Person.First) {
		return nil, TestPatient
	}
	yes := func(s string) bool { s = strings.ToUpper(s); return s == "Y" || s == "YES" }
	e.Person.Private = yes(m.First("PD1").Get(12)) || yes(m.First("PV2").Get(22))
	if pv1.Has() {
		e.Class = strings.ToUpper(pv1.Get(2))
		for _, f := range []int{2, 10, 18} {
			if v := strings.ToUpper(pv1.Get(f)); v != "" && (v == "OBS" || v == "OBSERVATION" || slices.Contains(h.Observation, v)) {
				e.Obs = true
			}
		}
		e.Admit, e.Discharge = when(pv1.Get(44), zone), when(pv1.Get(45), zone)
		e.Left = strings.ToUpper(pv1.Get(36))
	}
	for _, s := range m.Segments {
		switch s.Name {
		case "IN1":
			e.HasCards = true
			if c := card(s, h, zone, e.Person); c != nil {
				e.Cards = append(e.Cards, *c)
			}
		case "DG1":
			if d := diagnosis(s); h.Outcome && d.Code != "" {
				e.Diagnoses = append(e.Diagnoses, d)
			}
		}
	}
	slices.SortStableFunc(e.Cards, func(a, b Card) int { return a.order - b.order })
	if g := m.First("GT1"); g.Has() {
		p := name(g.Reps(3))
		if p.Last != "" && p.Last != hl7.Null {
			e.Guarantor = &Guarantor{Name: strings.TrimSuffix(p.Last+", "+p.First, ", "), Address: address(g.Reps(5)), Phone: phone(g.Reps(6))}
		}
	}
	if a := m.First("ACC"); a.Has() {
		x := &Accident{Kind: "other", State: strings.ToUpper(a.Get(4))}
		t, day, _ := hl7.Time(a.Get(1), zone)
		if day {
			x.On = t.In(zone).Format(Day)
		}
		r := a.Reps(2)
		words := ""
		if len(r) > 0 {
			words = strings.ToLower(r[0].C(1) + " " + r[0].C(2))
		}
		switch {
		case yes(a.Get(5)) || strings.Contains(words, "work") || strings.Contains(words, "employ"):
			x.Kind = "work"
		case autoWords.MatchString(words):
			x.Kind = "auto"
		}
		if x.On != "" || words != " " && words != "" {
			e.Accident = x
		}
	}
	return e, nil
}

var (
	autoWords = regexp.MustCompile(`\b(?:auto|car|mva|mvc|motor|vehicle|traffic)`)
	testName  = regexp.MustCompile(`(?i)^z{2,}|^test$|^x{3,}|testpatient|^test[ ,-]`)
	badID     = regexp.MustCompile(`(?i)^(?:0+|9{5,}|1234567(?:89?0?)?|none|n/?a|unk.*|pend.*|self|tbd|x+|same|ssn|on file|see .*|no .*)$`)
)

// Bad is a message that can not be used because of what is in it.
type Bad string

func (b Bad) Error() string { return string(b) }

func clean(s string) string {
	if s == hl7.Null {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(s))
}

// number picks the hospital's own number among several, and never a Social Security number.
func number(r []hl7.Rep, want string) string {
	first := ""
	for _, x := range r {
		id, kind := clean(x.C(1)), strings.ToUpper(x.C(5))
		if id == "" || kind == "SS" || kind == "DL" || kind == "PPN" || strings.HasPrefix(kind, "MC") || kind == "MA" {
			continue
		}
		if kind == want {
			return id
		}
		if first == "" {
			first = id
		}
	}
	return first
}

func when(s string, zone *time.Location) string {
	if s == hl7.Null {
		return hl7.Null
	}
	t, day, clock := hl7.Time(s, zone)
	switch {
	case clock:
		return t.In(zone).Format(time.RFC3339)
	case day:
		return t.In(zone).Format(Day)
	}
	return ""
}

func name(r []hl7.Rep) (p Person) {
	if len(r) == 0 {
		return
	}
	best := r[0]
	for _, x := range r {
		if x.C(7) == "L" && x.C(1) != "" {
			best = x
			break
		}
	}
	p.Last, p.First, p.Middle, p.Suffix = best.C(1), best.C(2), best.C(3), best.C(4)
	if p.First == "" && strings.Contains(p.Last, ",") { // the whole name in one field
		p.Last, p.First, _ = strings.Cut(p.Last, ",")
		p.Last, p.First = strings.TrimSpace(p.Last), strings.TrimSpace(p.First)
	}
	return
}

func person(pid hl7.Segment, zone *time.Location) Person {
	p := name(pid.Reps(5))
	if t, day, _ := hl7.Time(pid.Get(7), zone); day {
		// A birthday has no zone. Midnight in another one would move it.
		p.DOB = t.Format(Day)
	} else if pid.Get(7) == hl7.Null {
		p.DOB = hl7.Null
	}
	if s := strings.ToUpper(pid.Get(8)); s == "M" || s == "F" || s == hl7.Null {
		p.Sex = s
	}
	p.Address = address(pid.Reps(11))
	p.Phone = phone(append(pid.Reps(13), pid.Reps(14)...))
	died, ind := when(pid.Get(29), zone), strings.ToUpper(pid.Get(30))
	switch {
	case died != "" && died != hl7.Null:
		p.Died = died
	case ind == "Y":
		p.Died = "yes"
	case ind == "N" || ind == hl7.Null || died == hl7.Null:
		p.Died = hl7.Null
	}
	return p
}

func address(r []hl7.Rep) *Address {
	var best *Address
	rank := 9
	for _, x := range r {
		a := &Address{Street: x.C(1), City: x.C(3), State: strings.ToUpper(x.C(4)), ZIP: x.C(5)}
		if s := x.C(2); s != "" && s != hl7.Null {
			a.Street = strings.TrimSpace(a.Street + ", " + s)
		}
		n := 2
		switch strings.ToUpper(x.C(7)) {
		case "M":
			n = 0
		case "H", "P", "L", "":
			n = 1
		case "BA", "N", "BDL", "BR", "F": // a bad address, or where the patient was born
			continue
		}
		if a.Street == hl7.Null {
			return &Address{}
		}
		if a.Street != "" && a.City != "" && n < rank && !homeless.MatchString(a.Street) {
			best, rank = a, n
		}
	}
	return best
}

var homeless = regexp.MustCompile(`(?i)^(?:unknown|homeless|unk|none|general delivery|no address|x+)$`)

func phone(r []hl7.Rep) string {
	for _, x := range r {
		if x.C(1) == hl7.Null {
			return hl7.Null
		}
		if k := strings.ToUpper(x.C(3)); k == "FX" || k == "INTERNET" || k == "BP" || strings.EqualFold(x.C(2), "NET") {
			continue
		}
		for _, s := range []string{x.C(1), x.C(6) + x.C(7), x.C(12)} {
			if d := Phone(s); d != "" {
				return d
			}
		}
	}
	return ""
}

// Phone writes an American phone number with dashes. It gives "" for anything else.
func Phone(s string) string {
	d := strings.Map(func(c rune) rune {
		if c >= '0' && c <= '9' {
			return c
		}
		return -1
	}, s)
	if len(d) == 11 && d[0] == '1' {
		d = d[1:]
	}
	if len(d) == 10 && d[0] >= '2' && d[3] >= '2' && strings.Trim(d, d[:1]) != "" {
		return d[:3] + "-" + d[3:6] + "-" + d[6:]
	}
	return ""
}

func diagnosis(s hl7.Segment) Diagnosis {
	d := Diagnosis{When: map[string]string{"A": "admitting", "F": "final"}[strings.ToUpper(s.Get(6))]}
	if d.When == "" {
		d.When = "working"
	}
	if r := s.Reps(3); len(r) > 0 {
		d.Code, d.Text = strings.ToUpper(r[0].C(1)), r[0].C(2)
	}
	if d.Text == "" {
		d.Text = s.Get(4)
	}
	if !icd.MatchString(d.Code) {
		d.Code = ""
	} else if len(d.Code) > 3 && d.Code[3] != '.' {
		d.Code = d.Code[:3] + "." + d.Code[3:]
	}
	return d
}

var icd = regexp.MustCompile(`^[A-TV-Z][0-9][0-9A-Z]\.?[0-9A-Z]{0,4}$`)
