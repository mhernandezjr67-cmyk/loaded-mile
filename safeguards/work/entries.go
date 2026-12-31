// Package work turns what was written down and what the program proved into what is done, what is missing and what
// comes next. It reads no clock and no database.
package work

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"loadedmile/safeguards/rule"
)

// Refusal is an answer for the person who sent something.
type Refusal struct {
	Status int
	Code   string
	Text   string
}

func (r Refusal) Error() string { return r.Text }

func no(code, f string, a ...any) error { return Refusal{400, code, fmt.Sprintf(f, a...)} }

// Settings of the company. There is one.
type Settings struct {
	Company  string            `json:"company"`
	Official string            `json:"official"` // the security official, by name (45 CFR 164.308(a)(2))
	Contact  string            `json:"contact"`
	Since    string            `json:"since"` // the day this began. Before it nothing can be late
	Every    map[string]int    `json:"every"` // days between two rounds of a duty, where the usual number does not fit
	Who      map[string]string `json:"who"`   // who does a duty
	Courses  []string          `json:"courses"`
	Again    int               `json:"again_days"` // days until a course has to be taken again
	New      int               `json:"new_days"`   // days a new person has for the first one
}

// Usual is what a new company starts with. The numbers are our choice. The rule says "periodic".
func Usual(today string) Settings {
	return Settings{Since: today, Every: map[string]int{}, Who: map[string]string{}, Courses: []string{"Patients' privacy", "Safe computers and passwords"}, Again: 365, New: 30}
}

// Contract with an agency we bill for, or with somebody who works for us and sees records.
type Contract struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"` // agency or helper
	AgencyID  string   `json:"agency_id"`
	Party     string   `json:"party"`
	What      string   `json:"what"` // which records, and what for
	SignedOn  string   `json:"signed_on"`
	EndsOn    string   `json:"ends_on"`          // empty: it runs on
	TellDays  int      `json:"tell_within_days"` // days to report a breach. 0: the contract names none
	Clauses   []string `json:"clauses"`
	Paper     string   `json:"paper"` // where the signed copy lies
	EndedOn   string   `json:"ended_on"`
	Records   string   `json:"records"` // after the end: returned or destroyed
	RecordsOn string   `json:"records_on"`
}

// Taught is one thing a person did once or does again: a course, a signed agreement, a check before the start.
type Taught struct {
	ID     string `json:"id"`
	UserID string `json:"user_id"`
	What   string `json:"what"` // course, agreement or clearance
	Course string `json:"course"`
	On     string `json:"on"`
	Paper  string `json:"paper"`
}

// Risk is one thing that could go wrong.
type Risk struct {
	ID     string `json:"id"`
	What   string `json:"what"`
	Where  string `json:"where"`
	Likely int    `json:"likely"` // 1 hardly ever, 2 now and then, 3 often
	Harm   int    `json:"harm"`   // 1 small, 2 some patients, 3 many patients
	Now    string `json:"now"`    // what is done about it already
	Plan   string `json:"plan"`   // what will be done
	Who    string `json:"who"`
	DueOn  string `json:"due_on"`
	State  string `json:"state"` // open, reduced or accepted
	Reason string `json:"reason"`
}

// Level of a risk.
func (r Risk) Level() string {
	switch n := r.Likely * r.Harm; {
	case n >= 6:
		return "high"
	case n >= 3:
		return "middle"
	}
	return "low"
}

// Device is a computer, a phone or a disk that can hold records.
type Device struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"` // laptop, desktop, phone, tablet, server, disk or other
	Name      string `json:"name"`
	Serial    string `json:"serial"`
	UserID    string `json:"user_id"` // who has it. Empty: the company
	Encrypted bool   `json:"encrypted"`
	CheckedOn string `json:"checked_on"` // when somebody looked
	GotOn     string `json:"got_on"`
	GoneOn    string `json:"gone_on"`
	Gone      string `json:"gone"` // wiped, shredded, returned or lost
	Proof     string `json:"proof"`
}

// Policy is one written rule of the company. Its text lies elsewhere.
type Policy struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Covers     []string `json:"covers"`
	Version    string   `json:"version"`
	Paper      string   `json:"paper"`
	ApprovedBy string   `json:"approved_by"`
	ApprovedOn string   `json:"approved_on"`
	ReadOn     string   `json:"read_on"` // when somebody last read it and found it still right
	ReplacedOn string   `json:"replaced_on"`
}

// Incident is anything that went wrong, or nearly.
type Incident struct {
	ID       string `json:"id"`
	On       string `json:"on"`
	FoundOn  string `json:"found_on"`
	What     string `json:"what"`
	Done     string `json:"done"`
	Records  string `json:"records"`   // did patients' records get out, or could they have? yes, no or unknown
	BreachID string `json:"breach_id"` // its number in the part privacy
	ClosedOn string `json:"closed_on"`
	Learned  string `json:"learned"`
}

// Round is one time that a duty was done.
type Round struct {
	ID   string `json:"id"`
	Duty string `json:"duty"`
	On   string `json:"on"`
	Note string `json:"note"` // what was found
}

// Decision about a point that is done in another way, or is not for this company.
type Decision struct {
	ID     string `json:"id"`     // the point's number, such as 164.308(a)(4)(ii)(A)
	Choice string `json:"choice"` // done, instead, not_us or open
	Words  string `json:"words"`
}

// Topics are what the policies have to cover between them.
var Topics = [][2]string{{"access", "Who may see what, and who decides"}, {"sanctions", "What happens to someone who breaks the rules"}, {"incidents", "Whom to tell when something goes wrong"}, {"emergency", "How work goes on without the program"}, {"workplace", "How people work in the office and at home"}, {"disposal", "How records and machines are destroyed"}, {"sending", "How records may be sent, and that email is not one of them"}}

func topic(id string) string {
	for _, t := range Topics {
		if t[0] == id {
			return t[1]
		}
	}
	return ""
}

// DeviceKinds and the like are the words a list takes.
var (
	DeviceKinds = []string{"laptop", "desktop", "phone", "tablet", "server", "disk", "other"}
	GoneKinds   = []string{"wiped", "shredded", "returned", "lost"}
)

// Day reads a date.
func Day(s string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, s)
	return t, err == nil && t.Year() >= 1990 && t.Year() <= 2200
}

// Add counts days on.
func Add(day string, n int) string {
	t, ok := Day(day)
	if !ok {
		return ""
	}
	return t.AddDate(0, 0, n).Format(time.DateOnly)
}

func past(name, day, today string, must bool) error {
	if day == "" && !must {
		return nil
	}
	if _, ok := Day(day); !ok {
		return no(name, "%s is not a day like 2026-12-31.", cmp.Or(day, "An empty field"))
	}
	if day > today {
		return no(name, "%s is still to come. Write it down when it has happened.", day)
	}
	return nil
}

func words(name, what, s string, must bool, most int) error {
	if must && strings.TrimSpace(s) == "" {
		return no(name, "%s is missing.", what)
	}
	if len(s) > most {
		return no(name, "%s is longer than %d letters.", what, most)
	}
	return nil
}

func oneOf(name, v string, list ...string) error {
	if !slices.Contains(list, v) {
		return no(name, "%q is not one of: %s.", v, strings.Join(list, ", "))
	}
	return nil
}

func first(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// Entry is anything that can be written down here.
type Entry interface {
	Key() string
	Check(today string) error
}

func (Settings) Key() string   { return "company" }
func (c Contract) Key() string { return c.ID }
func (t Taught) Key() string   { return t.ID }
func (r Risk) Key() string     { return r.ID }
func (d Device) Key() string   { return d.ID }
func (p Policy) Key() string   { return p.ID }
func (i Incident) Key() string { return i.ID }
func (r Round) Key() string    { return r.ID }
func (d Decision) Key() string { return d.ID }

// Check says whether the settings can be taken.
func (s Settings) Check(today string) error {
	for _, id := range slices.Sorted(maps.Keys(s.Every)) {
		d := duty(id)
		if d == nil {
			return no("every", "There is no duty %q.", id)
		}
		if n := s.Every[id]; n < 1 || n > 366 {
			return no("every", "%s: once in 1 to 366 days. Less than once a year is hard to call periodic.", d.Title)
		}
	}
	for id, w := range s.Who {
		if duty(id) == nil {
			return no("who", "There is no duty %q.", id)
		}
		if err := words("who", "The name", w, false, 200); err != nil {
			return err
		}
	}
	for _, c := range s.Courses {
		if err := words("courses", "The name of a course", c, true, 200); err != nil {
			return err
		}
	}
	if len(s.Courses) == 0 || len(s.Courses) > 20 || len(slices.Compact(slices.Sorted(slices.Values(s.Courses)))) != len(s.Courses) {
		return no("courses", "Name 1 to 20 courses, each once.")
	}
	if s.Again < 30 || s.Again > 731 {
		return no("again_days", "A course again after 30 to 731 days.")
	}
	if s.New < 1 || s.New > 90 {
		return no("new_days", "A new person has 1 to 90 days for the first course.")
	}
	return first(words("company", "The company's name", s.Company, true, 200), words("official", "The security official's name", s.Official, true, 200), words("contact", "How to reach them", s.Contact, false, 200), past("since", s.Since, today, true))
}

// Check says whether a contract can be taken.
func (c Contract) Check(today string) error {
	for _, x := range c.Clauses {
		if !slices.ContainsFunc(rule.Clauses, func(k rule.Clause) bool { return k.ID == x }) {
			return no("clauses", "There is no clause %q.", x)
		}
	}
	if c.Kind == "agency" && strings.TrimSpace(c.AgencyID) == "" {
		return no("agency_id", "Say which agency it is with.")
	}
	if _, ok := Day(c.EndsOn); c.EndsOn != "" && (!ok || c.SignedOn != "" && c.EndsOn < c.SignedOn) {
		return no("ends_on", "The last day is not a day, or lies before the first.")
	}
	if c.TellDays < 0 || c.TellDays > 60 {
		return no("tell_within_days", "A breach has to be reported within 60 days at the latest (45 CFR 164.410(b)).")
	}
	if c.SignedOn != "" && strings.TrimSpace(c.Paper) == "" {
		return no("paper", "Say where the signed copy lies.")
	}
	if c.EndedOn == "" && (c.Records != "" || c.RecordsOn != "") {
		return no("records", "The records go back when the contract has ended. Write that day down first.")
	}
	if (c.Records == "") != (c.RecordsOn == "") {
		return no("records_on", "Say both what became of the records and on which day.")
	}
	if c.Records != "" {
		if err := oneOf("records", c.Records, "returned", "destroyed"); err != nil {
			return err
		}
		if c.RecordsOn < c.EndedOn {
			return no("records_on", "The records went back before the contract ended. Check the days.")
		}
	}
	return first(oneOf("kind", c.Kind, "agency", "helper"), words("party", "Who it is with", c.Party, true, 200), words("what", "What they do for us, or we for them", c.What, true, 1000), words("paper", "Where it lies", c.Paper, false, 400), past("signed_on", c.SignedOn, today, false), past("ended_on", c.EndedOn, today, false), past("records_on", c.RecordsOn, today, false))
}

// Check says whether a course, agreement or check can be taken.
func (t Taught) Check(today string) error {
	if (t.What == "course") != (t.Course != "") {
		return no("course", "A course has a name, and nothing else has one.")
	}
	return first(oneOf("what", t.What, "course", "agreement", "clearance"), words("user_id", "The person", t.UserID, true, 64), words("course", "The course", t.Course, false, 200), past("on", t.On, today, true), words("paper", "Where the proof lies", t.Paper, false, 400))
}

// Check says whether a risk can be taken.
func (r Risk) Check(today string) error {
	if r.Likely < 1 || r.Likely > 3 || r.Harm < 1 || r.Harm > 3 {
		return no("likely", "Say how likely it is and how bad it would be, each from 1 to 3.")
	}
	if err := oneOf("state", r.State, "open", "reduced", "accepted"); err != nil {
		return err
	}
	if r.State == "open" {
		if err := first(words("plan", "What will be done about it", r.Plan, true, 2000), words("who", "Who does it", r.Who, true, 200)); err != nil {
			return err
		}
		if _, ok := Day(r.DueOn); !ok {
			return no("due_on", "Say by which day.")
		}
	}
	if r.State == "accepted" {
		if err := words("reason", "Why this can stay as it is", r.Reason, true, 2000); err != nil {
			return err
		}
	}
	if r.State == "reduced" {
		if err := words("now", "What was done about it", r.Now, true, 2000); err != nil {
			return err
		}
	}
	return first(words("what", "What could happen", r.What, true, 1000), words("where", "Where", r.Where, false, 200), words("now", "What is done already", r.Now, false, 2000), words("plan", "The plan", r.Plan, false, 2000), words("reason", "The reason", r.Reason, false, 2000), words("who", "Who does it", r.Who, false, 200))
}

// Check says whether a device can be taken.
func (d Device) Check(today string) error {
	if (d.GoneOn == "") != (d.Gone == "") {
		return no("gone", "Say both what became of it and on which day.")
	}
	if d.Gone != "" {
		if err := first(oneOf("gone", d.Gone, GoneKinds...), words("proof", "The proof, such as the number of the certificate, or the incident", d.Proof, true, 400)); err != nil {
			return err
		}
		if d.GotOn != "" && d.GoneOn < d.GotOn {
			return no("gone_on", "It was gone before it came. Check the days.")
		}
	}
	if d.Encrypted && d.CheckedOn == "" {
		return no("checked_on", "Say on which day somebody looked that it is encrypted.")
	}
	return first(oneOf("kind", d.Kind, DeviceKinds...), words("name", "What it is called", d.Name, true, 200), words("serial", "The serial number", d.Serial, false, 100), words("user_id", "Who has it", d.UserID, false, 64), past("got_on", d.GotOn, today, true), past("gone_on", d.GoneOn, today, false), past("checked_on", d.CheckedOn, today, false), words("proof", "The proof", d.Proof, false, 400))
}

// Check says whether a policy can be taken.
func (p Policy) Check(today string) error {
	if len(p.Covers) == 0 {
		return no("covers", "Tick what it covers.")
	}
	for _, c := range p.Covers {
		if topic(c) == "" {
			return no("covers", "There is no topic %q.", c)
		}
	}
	if p.ReadOn != "" && p.ReadOn < p.ApprovedOn {
		return no("read_on", "It was read before it was approved. Check the days.")
	}
	return first(words("title", "The title", p.Title, true, 200), words("version", "The version", p.Version, false, 40), words("paper", "Where its text lies", p.Paper, true, 400), words("approved_by", "Who approved it", p.ApprovedBy, true, 200), past("approved_on", p.ApprovedOn, today, true), past("read_on", p.ReadOn, today, false), past("replaced_on", p.ReplacedOn, today, false))
}

// Check says whether an incident can be taken.
func (i Incident) Check(today string) error {
	if i.FoundOn < i.On {
		return no("found_on", "It was found before it happened. Check the days.")
	}
	if i.ClosedOn != "" {
		if err := words("done", "What was done", i.Done, true, 4000); err != nil {
			return err
		}
		if i.Records == "unknown" {
			return no("records", "It cannot end while nobody knows whether records got out.")
		}
		if i.Records == "yes" && i.BreachID == "" {
			return no("breach_id", "Records got out. Open it as a breach in the part privacy, and write its number here.")
		}
		if i.ClosedOn < i.FoundOn {
			return no("closed_on", "It ended before it was found. Check the days.")
		}
	}
	return first(words("what", "What happened", i.What, true, 4000), words("done", "What was done", i.Done, false, 4000), words("learned", "What changes because of it", i.Learned, false, 4000), oneOf("records", i.Records, "yes", "no", "unknown"), words("breach_id", "The breach's number", i.BreachID, false, 64), past("on", i.On, today, true), past("found_on", i.FoundOn, today, true), past("closed_on", i.ClosedOn, today, false))
}

// Check says whether a round can be taken.
func (r Round) Check(today string) error {
	if duty(r.Duty) == nil {
		return no("duty", "There is no duty %q.", r.Duty)
	}
	return first(past("on", r.On, today, true), words("note", "What was found", r.Note, true, 4000))
}

// Check says whether a decision can be taken.
func (d Decision) Check(string) error {
	i := slices.IndexFunc(rule.Points, func(p rule.Point) bool { return p.Ref == d.ID })
	if i < 0 {
		return no("id", "There is no point %q.", d.ID)
	}
	if d.Choice == "instead" && rule.Points[i].Need != rule.Addressable {
		return no("choice", "This point has to be done. Only an addressable one can be done in another way (45 CFR 164.306(d)(3)).")
	}
	return first(oneOf("choice", d.Choice, "done", "instead", "not_us", "open"), words("words", "The reason, in full sentences", d.Words, d.Choice != "open", 4000))
}
