// Package way knows how VA pays for ambulance trips: which of its ways fits a trip, each
// way's last day, what is missing, and when the veteran may not be billed. It only looks at
// what it is given and the time; it keeps nothing.
package way

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Day is how days are written.
const Day = "2006-01-02"

// Refused says why something can not be kept.
type Refused string

func (r Refused) Error() string { return string(r) }

func refuse(f string, a ...any) error { return Refused(fmt.Sprintf(f, a...)) }

// Place is where a trip began or ended.
type Place struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"` // va, hospital, home, nursing, scene, other
	NPI    string `json:"npi,omitempty"`
	Phone  string `json:"phone,omitempty"`
	Street string `json:"street"`
	City   string `json:"city"`
	State  string `json:"state"`
	ZIP    string `json:"zip"`
}

// Payer is the patient's other coverage, and what became of its claim for this trip.
type Payer struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`  // medicare, medicaid, plan, workers, auto; va is taken as "a veteran"
	State      string `json:"state"` // open, paid, refused
	PaidCents  int64  `json:"paid_cents,omitempty"`
	RefusedWhy string `json:"refused_why,omitempty"` // not_covered, our_mistake, other
}

// Approval is VA's own number for a trip it asked for or approved before.
type Approval struct {
	Number string `json:"number"`
	From   string `json:"from"`
	To     string `json:"to"`
}

// Trip is what billing knows of a trip.
type Trip struct {
	AgencyID      string    `json:"agency_id"`
	TripID        string    `json:"trip_id"`
	PatientID     string    `json:"patient_id"`
	LastName      string    `json:"last_name"`
	FirstName     string    `json:"first_name"`
	BirthDate     string    `json:"birth_date"`
	Sex           string    `json:"sex,omitempty"`
	DiedOn        string    `json:"died_on,omitempty"`
	Veteran       string    `json:"veteran,omitempty"` // yes, no, or empty: nobody asked
	VANumber      string    `json:"va_number,omitempty"`
	PickedUpAt    string    `json:"picked_up_at"` // with the time zone
	From          Place     `json:"from"`
	To            Place     `json:"to"`
	Emergency     bool      `json:"emergency"`
	Reason        string    `json:"reason"`
	RequestedBy   string    `json:"requested_by,omitempty"` // who called for the ambulance
	WhyNotVA      string    `json:"why_not_va,omitempty"`   // why it did not go to a VA hospital
	Injury        string    `json:"injury,omitempty"`       // work, auto, other, or empty
	Crisis        bool      `json:"crisis,omitempty"`       // the chart speaks of a suicide crisis
	Report        bool      `json:"report"`                 // the trip report is there
	ChargeCents   int64     `json:"charge_cents"`
	MedicareCents int64     `json:"medicare_cents,omitempty"` // what Medicare's fee schedule gives
	Payers        []Payer   `json:"payers"`
	Approval      *Approval `json:"approval,omitempty"`
}

// Veteran is what is known of the person at VA. Empty means that nobody has asked.
type Veteran struct {
	Veteran   string `json:"veteran"`   // yes, no
	Enrolled  string `json:"enrolled"`  // yes, no: in VA health care
	SeenOn    string `json:"seen_on"`   // the last day of care by VA, before the trip
	Rating    *int   `json:"rating"`    // service-connected, percent
	Permanent string `json:"permanent"` // yes, no: totally and permanently disabled by service
	Pension   string `json:"pension"`   // yes, no: gets a VA pension
	LowIncome string `json:"low_income"`
	AwardOn   string `json:"award_on"` // the day VA told of an award of service connection
	VANumber  string `json:"va_number"`
}

// Stay is what is known of the care the trip went to.
type Stay struct {
	ServiceConnected string `json:"service_connected"` // yes, no: the emergency came from a service-connected condition, or made one worse
	Crisis           string `json:"crisis"`            // yes, no: a clinician says it was a suicide crisis
	HospitalTold     string `json:"hospital_told"`     // yes, no: the hospital told VA
	ToldAt           string `json:"told_at"`
	ToldNumber       string `json:"told_number"`
	VADecision       string `json:"va_decision"` // for the hospital's care: approved, service, other, refused
	OthersPaid       string `json:"others_paid"` // yes, no: another insurance paid the hospital in full
	LeftOn           string `json:"left_on"`     // the day the patient left the hospital
	OthersDone       string `json:"others_done"` // the day the last try to get the money from somebody else failed
}

// Event is one thing that happened with VA about a trip.
type Event struct {
	EventID   string `json:"event_id"`
	Kind      string `json:"kind"` // told, claim, asked, answered, paid, refused, refunded, review, stop
	On        string `json:"on"`   // the day; for told also the time
	Number    string `json:"number,omitempty"`
	Cents     int64  `json:"cents,omitempty"`
	Way       string `json:"way,omitempty"`    // for paid: under which law
	Why       string `json:"why,omitempty"`    // for refused: a code; for stop: the reason
	Review    string `json:"review,omitempty"` // supplemental, higher, board
	Text      string `json:"text,omitempty"`
	Bill      bool   `json:"bill,omitempty"` // for stop: the person decided that the veteran may be billed
	By        string `json:"by,omitempty"`
	WrittenAt string `json:"written_at,omitempty"`
}

var (
	ids      = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
	vaNumber = regexp.MustCompile(`^\d{10}V\d{6}$`)
	zips     = regexp.MustCompile(`^\d{5}(-\d{4})?$`)
	npis     = regexp.MustCompile(`^\d{10}$`)
)

func clean(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)), " ")
}

func text(what string, p *string, most int, need bool) error {
	if !utf8.ValidString(*p) {
		return refuse("%s has broken letters", what)
	}
	*p = clean(*p)
	if need && *p == "" {
		return refuse("%s is missing", what)
	}
	if utf8.RuneCountInString(*p) > most {
		return refuse("%s is longer than %d letters", what, most)
	}
	return nil
}

func day(what, s string, need bool) error {
	if s == "" && !need {
		return nil
	}
	t, err := time.Parse(Day, s)
	if err != nil || t.Year() < 1900 || t.Year() > 2100 {
		return refuse("%s has to be a day such as 2026-12-31", what)
	}
	return nil
}

func one(what, s string, of ...string) error {
	if slices.Contains(of, s) {
		return nil
	}
	of = slices.DeleteFunc(slices.Clone(of), func(x string) bool { return x == "" })
	return refuse("%s has to be %s", what, strings.Join(of, ", "))
}

func first(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

func (p *Place) check(what string) error {
	return first(text("the name of "+what, &p.Name, 200, false), one("the kind of "+what, p.Kind, "va", "hospital", "home", "nursing", "scene", "other"),
		text("the street of "+what, &p.Street, 200, false), text("the city of "+what, &p.City, 100, false), text("the phone of "+what, &p.Phone, 40, false),
		text("the state of "+what, &p.State, 2, false), func() error {
			if p.ZIP != "" && !zips.MatchString(p.ZIP) {
				return refuse("the ZIP code of %s has to be 5 or 9 digits", what)
			}
			if p.NPI != "" && !npis.MatchString(p.NPI) {
				return refuse("the NPI of %s has to be 10 digits", what)
			}
			return nil
		}())
}

func number(what string, p *string) error {
	*p = strings.ToUpper(clean(*p))
	if *p != "" && !vaNumber.MatchString(*p) {
		return refuse("%s has to be 10 digits, a V and 6 digits. A Social Security number is not kept here", what)
	}
	return nil
}

// Check looks a trip over before it is kept.
func (t *Trip) Check() error {
	if !ids.MatchString(t.TripID) {
		return refuse("trip_id has to be 1 to 64 letters, digits, points or dashes")
	}
	if !ids.MatchString(t.PatientID) {
		return refuse("patient_id has to be 1 to 64 letters, digits, points or dashes")
	}
	if slices.ContainsFunc(t.Payers, func(p Payer) bool { return p.Kind == "va" }) && t.Veteran == "" {
		t.Veteran = "yes"
	}
	t.Payers = slices.DeleteFunc(append([]Payer{}, t.Payers...), func(p Payer) bool { return p.Kind == "va" }) // VA is what this part is about
	if err := first(text("last_name", &t.LastName, 100, true), text("first_name", &t.FirstName, 100, false), day("birth_date", t.BirthDate, false), day("died_on", t.DiedOn, false),
		one("sex", t.Sex, "", "F", "M", "U"), one("veteran", t.Veteran, "", "yes", "no"), number("va_number", &t.VANumber), t.From.check("the pickup"), t.To.check("the destination"),
		text("reason", &t.Reason, 1000, false), text("requested_by", &t.RequestedBy, 200, false), text("why_not_va", &t.WhyNotVA, 1000, false),
		one("injury", t.Injury, "", "work", "auto", "other")); err != nil {
		return err
	}
	at, err := time.Parse(time.RFC3339, t.PickedUpAt)
	if err != nil || at.Year() < 1990 || at.Year() > 2100 {
		return refuse("picked_up_at has to be a time with its zone, such as 2026-12-31T08:15:00-06:00")
	}
	if t.DiedOn != "" && t.DiedOn < at.Format(Day) {
		return refuse("died_on is before the trip")
	}
	const most = 100_000_000
	if t.ChargeCents < 0 || t.ChargeCents > most || t.MedicareCents < 0 || t.MedicareCents > most {
		return refuse("an amount is below zero or above a million dollars")
	}
	if len(t.Payers) > 8 {
		return refuse("there are more than 8 payers")
	}
	for i := range t.Payers {
		p := &t.Payers[i]
		if err := first(text("the name of a payer", &p.Name, 200, true), one("the kind of a payer", p.Kind, "medicare", "medicaid", "plan", "workers", "auto"), one("the state of a payer", p.State, "open", "paid", "refused"),
			one("refused_why", p.RefusedWhy, "", "not_covered", "our_mistake", "other")); err != nil {
			return err
		}
		if p.PaidCents < 0 || p.PaidCents > most {
			return refuse("what a payer paid is below zero or above a million dollars")
		}
	}
	if a := t.Approval; a != nil {
		if err := first(text("the approval's number", &a.Number, 60, true), day("the approval's first day", a.From, true), day("the approval's last day", a.To, true)); err != nil {
			return err
		}
		if a.To < a.From {
			return refuse("the approval ends before it begins")
		}
	}
	return nil
}

// Check looks the facts about a veteran over.
func (v *Veteran) Check() error {
	if v.Rating != nil && (*v.Rating < 0 || *v.Rating > 100 || *v.Rating%10 != 0) {
		return refuse("rating has to be 0, 10, 20 and so on to 100")
	}
	return first(one("veteran", v.Veteran, "", "yes", "no"), one("enrolled", v.Enrolled, "", "yes", "no"), one("permanent", v.Permanent, "", "yes", "no"), one("pension", v.Pension, "", "yes", "no"),
		one("low_income", v.LowIncome, "", "yes", "no"), day("seen_on", v.SeenOn, false), day("award_on", v.AwardOn, false), number("va_number", &v.VANumber))
}

// Check looks the facts about the care over.
func (s *Stay) Check() error {
	if s.ToldAt != "" {
		if _, err := time.Parse(time.RFC3339, s.ToldAt); err != nil {
			return refuse("told_at has to be a time with its zone")
		}
	}
	return first(one("service_connected", s.ServiceConnected, "", "yes", "no"), one("crisis", s.Crisis, "", "yes", "no"), one("hospital_told", s.HospitalTold, "", "yes", "no"), one("others_paid", s.OthersPaid, "", "yes", "no"),
		one("va_decision", s.VADecision, "", "approved", "service", "other", "refused"), day("left_on", s.LeftOn, false), day("others_done", s.OthersDone, false), text("told_number", &s.ToldNumber, 60, false))
}

// Reasons are why VA refuses, as this part names them.
var Reasons = map[string]string{
	"papers":       "Papers were missing",
	"late":         "The claim came too late",
	"no_hospital":  "VA has no claim, or no approval, for the hospital's care",
	"not_enrolled": "Not enrolled, or no VA care in 24 months",
	"travel":       "Not eligible for VA's travel benefit",
	"no_emergency": "It was no emergency, or an ambulance was not needed",
	"va_near":      "A VA hospital could have been used",
	"other_cover":  "Another insurance has to pay",
	"other":        "Another reason",
}

// Check looks an event over.
func (e *Event) Check() error {
	if err := one("kind", e.Kind, "told", "claim", "asked", "answered", "paid", "refused", "refunded", "review", "stop"); err != nil {
		return err
	}
	if e.EventID != "" && !ids.MatchString(e.EventID) {
		return refuse("event_id has to be 1 to 64 letters, digits, points or dashes")
	}
	if e.Kind == "told" {
		if _, err := time.Parse(time.RFC3339, e.On); err != nil {
			return refuse("say when VA was told, with the time zone, such as 2026-12-31T08:15:00-06:00")
		}
	} else if err := day("on", e.On, true); err != nil {
		return err
	}
	if err := first(text("number", &e.Number, 60, false), text("text", &e.Text, 2000, false), text("why", &e.Why, 1000, e.Kind == "stop")); err != nil {
		return err
	}
	if e.Cents < 0 || e.Cents > 100_000_000 {
		return refuse("the amount is below zero or above a million dollars")
	}
	switch e.Kind {
	case "claim":
		if e.Cents == 0 {
			return refuse("say how much was asked for")
		}
	case "paid":
		if e.Cents == 0 {
			return refuse("say how much VA paid. Nothing paid is a refusal")
		}
		return one("way", e.Way, Approved, Crisis, Travel, Service, Other)
	case "refused":
		if Reasons[e.Why] == "" {
			return refuse("why has to be one of the listed reasons")
		}
	case "review":
		return one("review", e.Review, "supplemental", "higher", "board")
	}
	return nil
}

// at is the time of pickup, in the zone it was written in.
func (t *Trip) at() time.Time {
	x, _ := time.Parse(time.RFC3339, t.PickedUpAt)
	return x
}

// Day is the day of the trip.
func (t *Trip) Day() string { return t.at().Format(Day) }

// Add gives the day n days later.
func Add(d string, n int) string {
	t, err := time.Parse(Day, d)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 0, n).Format(Day)
}

// years gives the same day n years later. February 29 becomes February 28.
func years(d string, n int) string {
	t, err := time.Parse(Day, d)
	if err != nil {
		return ""
	}
	u := t.AddDate(n, 0, 0)
	if u.Day() != t.Day() {
		u = u.AddDate(0, 0, -u.Day())
	}
	return u.Format(Day)
}

// months gives the day n months earlier, at the end of a shorter month.
func monthsBack(d string, n int) string {
	t, err := time.Parse(Day, d)
	if err != nil {
		return ""
	}
	u := t.AddDate(0, -n, 0)
	if u.Day() != t.Day() {
		u = u.AddDate(0, 0, -u.Day())
	}
	return u.Format(Day)
}

// Dollars writes cents as an amount.
func Dollars(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	s := fmt.Sprint(c / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, s, c%100)
}

// Is gives yes, no or "" for whether the person is a veteran.
func Is(t *Trip, v *Veteran) string {
	if v.Veteran != "" {
		return v.Veteran
	}
	if t.VANumber != "" || v.VANumber != "" || v.Enrolled == "yes" || t.Approval != nil {
		return "yes"
	}
	return cmp.Or(t.Veteran, "")
}
