// Package law knows what happens to money a patient owes when the patient dies or goes
// bankrupt: who may still be asked, which claim has to be filed where and by when, and what
// silence or a refusal means. Estates follow Texas law, bankruptcies federal law. It only
// looks at what it is given and the day; it keeps nothing.
package law

import (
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

// Settings are an agency's own.
type Settings struct {
	Name       string `json:"name"`
	Address    string `json:"address"`
	Phone      string `json:"phone"`
	Government bool   `json:"government"`  // a city, county or district: it has 180 days in a bankruptcy
	SmallCents int64  `json:"small_cents"` // below this an estate is looked for only twice
}

// Debt is what a patient owes for one trip.
type Debt struct {
	TripID       string `json:"trip_id"`
	ClaimID      string `json:"claim_id,omitempty"`
	Day          string `json:"day"`
	ChargeCents  int64  `json:"charge_cents"`
	BalanceCents int64  `json:"balance_cents"` // what the patient owes now
	Insurance    string `json:"insurance"`     // open, or done when every insurer has answered
	LastIllness  string `json:"last_illness,omitempty"`
}

// Estate is what is known after a death.
type Estate struct {
	DiedOn         string `json:"died_on"`
	Proof          string `json:"proof"` // certificate, hospital, family, obituary, other
	County         string `json:"county"`
	State          string `json:"state"`
	Found          string `json:"found"` // what the court has: "", none, open, small, muniment, closed
	CaseNumber     string `json:"case_number"`
	Court          string `json:"court"`
	Administration string `json:"administration"` // "", independent, dependent
	LettersOn      string `json:"letters_on"`
	NoticeOn       string `json:"notice_on"` // the day we got the representative's notice to creditors
	Representative string `json:"representative"`
	RepAddress     string `json:"representative_address"`
	Lawyer         string `json:"lawyer"`
	LawyerAddress  string `json:"lawyer_address"`
	ClosedOn       string `json:"closed_on"`
}

// Bankruptcy is what is known of a case.
type Bankruptcy struct {
	Chapter       int    `json:"chapter"` // 7, 11, 12, 13, or 0 while nobody knows
	Involuntary   bool   `json:"involuntary"`
	FiledOn       string `json:"filed_on"`
	LearnedOn     string `json:"learned_on"`
	CaseNumber    string `json:"case_number"`
	Court         string `json:"court"`
	Assets        string `json:"assets"`       // chapter 7: "", none (the court says not to file), yes
	BarOn         string `json:"bar_on"`       // the last day for claims, as the court's notice prints it
	ConvertedOn   string `json:"converted_on"` // into the chapter it has now
	Listed        string `json:"listed"`       // yes, no: are we on the list of creditors
	Trustee       string `json:"trustee"`
	Lawyer        string `json:"lawyer"`
	LawyerAddress string `json:"lawyer_address"`
	DischargedOn  string `json:"discharged_on"`
	DismissedOn   string `json:"dismissed_on"`
}

// Matter is one death or one bankruptcy of one patient, with all the patient owes.
type Matter struct {
	MatterID   string      `json:"matter_id"`
	Kind       string      `json:"kind"` // estate, bankruptcy
	PatientID  string      `json:"patient_id"`
	LastName   string      `json:"last_name"`
	FirstName  string      `json:"first_name"`
	BeganOn    string      `json:"began_on"` // the day it was written down here
	Estate     *Estate     `json:"estate,omitempty"`
	Bankruptcy *Bankruptcy `json:"bankruptcy,omitempty"`
}

// Event is one thing that was done or came.
type Event struct {
	EventID   string `json:"event_id"`
	Kind      string `json:"kind"` // looked, claim, allowed, rejected, sued, paid, close
	On        string `json:"on"`
	Cents     int64  `json:"cents,omitempty"`
	How       string `json:"how,omitempty"` // claim: representative, court, trustee
	Why       string `json:"why,omitempty"` // close
	Text      string `json:"text,omitempty"`
	By        string `json:"by,omitempty"`
	WrittenAt string `json:"written_at,omitempty"`
}

// Closings are why a matter ends.
var Closings = map[string]string{
	"paid":       "Everything that will come has come",
	"nothing":    "There is no estate, or nothing in it",
	"small":      "Too little to go on",
	"barred":     "The last day has passed",
	"discharged": "The court ended the debt",
	"dismissed":  "The bankruptcy was dismissed; the patient owes again",
	"mistake":    "It was not true, or another person",
	"lawyer":     "The lawyer said to stop",
}

var ids = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

func text(what string, p *string, most int, need bool) error {
	if !utf8.ValidString(*p) {
		return refuse("%s has broken letters", what)
	}
	*p = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, *p)), " ")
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
	if t, err := time.Parse(Day, s); err != nil || t.Year() < 1900 || t.Year() > 2100 {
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

func money(what string, c int64) error {
	if c < 0 || c > 1_000_000_00 {
		return refuse("%s is below zero or above a million dollars", what)
	}
	return nil
}

// Check looks an agency's settings over.
func (s *Settings) Check() error {
	return first(text("name", &s.Name, 200, true), text("address", &s.Address, 300, true), text("phone", &s.Phone, 40, false), money("small_cents", s.SmallCents))
}

// Check looks a debt over.
func (d *Debt) Check() error {
	if !ids.MatchString(d.TripID) || d.ClaimID != "" && !ids.MatchString(d.ClaimID) {
		return refuse("trip_id and claim_id have to be 1 to 64 letters, digits, points or dashes")
	}
	return first(day("day", d.Day, true), money("charge_cents", d.ChargeCents), money("balance_cents", d.BalanceCents), one("insurance", d.Insurance, "open", "done"), one("last_illness", d.LastIllness, "", "yes", "no"))
}

// Check looks a matter over.
func (m *Matter) Check() error {
	if !ids.MatchString(m.PatientID) {
		return refuse("patient_id has to be 1 to 64 letters, digits, points or dashes")
	}
	if err := first(text("last_name", &m.LastName, 100, true), text("first_name", &m.FirstName, 100, false), one("kind", m.Kind, "estate", "bankruptcy")); err != nil {
		return err
	}
	if (m.Kind == "estate") != (m.Estate != nil) || (m.Kind == "bankruptcy") != (m.Bankruptcy != nil) {
		return refuse("a matter of the kind %s needs %s, and only that", m.Kind, m.Kind)
	}
	if e := m.Estate; e != nil {
		e.State = strings.ToUpper(e.State)
		if err := first(day("died_on", e.DiedOn, true), one("proof", e.Proof, "certificate", "hospital", "family", "obituary", "other"), text("county", &e.County, 100, false), one("found", e.Found, "", "none", "open", "small", "muniment", "closed"),
			text("case_number", &e.CaseNumber, 60, false), text("court", &e.Court, 200, false), one("administration", e.Administration, "", "independent", "dependent"), day("letters_on", e.LettersOn, false), day("notice_on", e.NoticeOn, false), day("closed_on", e.ClosedOn, false),
			text("representative", &e.Representative, 200, false), text("representative_address", &e.RepAddress, 300, false), text("lawyer", &e.Lawyer, 200, false), text("lawyer_address", &e.LawyerAddress, 300, false)); err != nil {
			return err
		}
		if len(e.State) != 2 {
			return refuse("state has to be two letters, such as TX")
		}
		for n, d := range map[string]string{"letters_on": e.LettersOn, "notice_on": e.NoticeOn, "closed_on": e.ClosedOn} {
			if d != "" && d < e.DiedOn {
				return refuse("%s is before the death", n)
			}
		}
		if e.NoticeOn != "" && e.Found != "open" && e.Found != "closed" {
			return refuse("a notice to creditors comes from an open estate. Say what the court has")
		}
	}
	if b := m.Bankruptcy; b != nil {
		if !slices.Contains([]int{0, 7, 11, 12, 13}, b.Chapter) {
			return refuse("chapter has to be 7, 11, 12 or 13, or 0 while nobody knows")
		}
		if err := first(day("filed_on", b.FiledOn, true), day("learned_on", b.LearnedOn, false), text("case_number", &b.CaseNumber, 60, false), text("court", &b.Court, 200, false), one("assets", b.Assets, "", "none", "yes"), day("bar_on", b.BarOn, false), day("converted_on", b.ConvertedOn, false),
			one("listed", b.Listed, "", "yes", "no"), text("trustee", &b.Trustee, 200, false), text("lawyer", &b.Lawyer, 200, false), text("lawyer_address", &b.LawyerAddress, 300, false), day("discharged_on", b.DischargedOn, false), day("dismissed_on", b.DismissedOn, false)); err != nil {
			return err
		}
		for n, d := range map[string]string{"learned_on": b.LearnedOn, "bar_on": b.BarOn, "converted_on": b.ConvertedOn, "discharged_on": b.DischargedOn, "dismissed_on": b.DismissedOn} {
			if d != "" && d < b.FiledOn {
				return refuse("%s is before the day the case was filed", n)
			}
		}
		if b.DischargedOn != "" && b.DismissedOn != "" {
			return refuse("a case is discharged or dismissed, not both")
		}
	}
	return nil
}

// Check looks an event over, for the kind of matter it belongs to.
func (e *Event) Check(m *Matter) error {
	if e.EventID != "" && !ids.MatchString(e.EventID) {
		return refuse("event_id has to be 1 to 64 letters, digits, points or dashes")
	}
	if err := first(one("kind", e.Kind, "looked", "claim", "allowed", "rejected", "sued", "paid", "close"), day("on", e.On, true), money("cents", e.Cents), text("text", &e.Text, 2000, false)); err != nil {
		return err
	}
	switch e.Kind {
	case "looked":
		if m.Kind != "estate" {
			return refuse("looking for an estate belongs to a death")
		}
	case "claim":
		if e.Cents == 0 {
			return refuse("say how much was claimed")
		}
		if m.Kind == "estate" {
			return one("how", e.How, "representative", "court")
		}
		return one("how", e.How, "court")
	case "allowed", "paid":
		if e.Cents == 0 {
			return refuse("say how much")
		}
	case "close":
		if Closings[e.Why] == "" {
			return refuse("why has to be one of the listed reasons")
		}
		if e.Why == "dismissed" && (m.Bankruptcy == nil || m.Bankruptcy.DismissedOn == "") || e.Why == "discharged" && (m.Bankruptcy == nil || m.Bankruptcy.DischargedOn == "") {
			return refuse("write down first on which day the court did that")
		}
	}
	return nil
}

// Add gives the day n days later.
func Add(d string, n int) string {
	t, err := time.Parse(Day, d)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 0, n).Format(Day)
}

// Years gives the same day n years later. February 29 becomes February 28.
func Years(d string, n int) string {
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

// workday moves a last day that falls on a weekend back to the Friday before. Courts often
// allow the next Monday; the earlier day is safe under every rule.
func workday(d string) string {
	t, err := time.Parse(Day, d)
	if err != nil {
		return ""
	}
	switch t.Weekday() {
	case time.Saturday:
		t = t.AddDate(0, 0, -1)
	case time.Sunday:
		t = t.AddDate(0, 0, -2)
	}
	return t.Format(Day)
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
