package book

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"loadedmile/privacy/law"
)

// Person is one patient whose information was in it.
type Person struct {
	AgencyID string   `json:"agency_id"`
	Patient  Patient  `json:"patient"`
	State    string   `json:"state"` // where they live, such as TX
	Address  string   `json:"address"`
	TripIDs  []string `json:"trip_ids"`
	What     []string `json:"what"` // name, birth date, diagnosis and so on
	Kin      string   `json:"next_of_kin,omitempty"`
}

// Breach is one time something may have gone where it should not. Its people can be
// added to; its events only grow.
type Breach struct {
	BreachID   string        `json:"breach_id"`
	Title      string        `json:"title"`
	What       string        `json:"what_happened"`
	HappenedOn string        `json:"happened_on"` // empty: not known
	FoundOn    string        `json:"found_on"`    // the first day anyone here knew, or should have
	Computer   bool          `json:"on_a_computer"`
	Locked     bool          `json:"encrypted"` // and the key was not taken
	People     []Person      `json:"people"`
	Steps      string        `json:"what_they_can_do"`
	Doing      string        `json:"what_we_do"`
	Contact    string        `json:"contact"`
	Events     []BreachEvent `json:"events"`
}

// BreachEvent is one thing that was done about it.
type BreachEvent struct {
	Seq  int    `json:"seq"`
	On   string `json:"on"`
	By   string `json:"by"`
	Type string `json:"type"` // decided, wait, told, note, closed, reopened

	Result  string            `json:"result,omitempty"`  // decided: breach, low_chance or exception
	Except  string            `json:"which,omitempty"`   // decided: which exception
	Factors map[string]string `json:"factors,omitempty"` // decided: low_chance needs all four
	Who     string            `json:"who,omitempty"`     // told: agency, people, hhs, media, attorney_general or credit_bureaus
	Agency  string            `json:"agency_id,omitempty"`
	State   string            `json:"state,omitempty"`   // told media: which state
	Until   string            `json:"until,omitempty"`   // wait
	Written bool              `json:"written,omitempty"` // wait
	Text    string            `json:"text,omitempty"`    // note, proof, the official's name
}

func (b *Breach) last(f func(BreachEvent) bool) *BreachEvent {
	for i := len(b.Events) - 1; i >= 0; i-- {
		if f(b.Events[i]) {
			return &b.Events[i]
		}
	}
	return nil
}

func (b *Breach) kind(t string) *BreachEvent {
	return b.last(func(e BreachEvent) bool { return e.Type == t })
}

// Closed is the day it was closed, or empty.
func (b *Breach) Closed() string {
	if e := b.last(func(e BreachEvent) bool { return e.Type == "closed" || e.Type == "reopened" }); e != nil && e.Type == "closed" {
		return e.On
	}
	return ""
}

// told is the first day someone was told.
func (b *Breach) told(who, agency, state string) string {
	for _, e := range b.Events {
		if e.Type == "told" && e.Who == who && (e.Agency == agency || e.Agency == "") && e.State == state {
			return e.On
		}
	}
	return ""
}

// Agency is what a breach needs to know about one.
type Agency struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
	Address  string `json:"address"`
	State    string `json:"state"`
	Zone     string `json:"timezone"`
	Contact  string `json:"contact"`          // name or title and telephone, for letters (45 CFR 164.530(a)(1)(ii))
	TellDays int    `json:"tell_within_days"` // what the contract says about a breach. 0: the 60 days of the rule
	WeTell   bool   `json:"we_tell_people"`   // the contract has us write to the people
	Keeping  `json:"keeping"`
}

// BreachView is where it stands.
type BreachView struct {
	State   string         `json:"state"` // open, breach, no_breach or closed
	Closed  string         `json:"closed_on,omitempty"`
	Count   int            `json:"people"`
	ByState map[string]int `json:"by_state"`
	ByAg    map[string]int `json:"by_agency"`
	Due     []Due          `json:"due"`
	Next    string         `json:"next_due,omitempty"`
	Do      []string       `json:"to_do"`
	Know    []string       `json:"good_to_know"`
	Lacks   []string       `json:"letter_lacks"` // what the letter to the people still needs
}

// Look works out what is due. agencies are the ones on file.
func (b *Breach) Look(agencies map[string]Agency, today string) BreachView {
	v := BreachView{State: "open", Closed: b.Closed(), Count: len(b.People), ByState: map[string]int{}, ByAg: map[string]int{}, Due: []Due{}, Do: []string{}, Know: []string{}, Lacks: []string{}}
	for _, p := range b.People {
		v.ByAg[p.AgencyID]++
		v.ByState[cmp.Or(strings.ToUpper(p.State), "?")]++
	}
	dec := b.kind("decided")
	add := func(d Due) { v.Due = append(v.Due, d) }
	decided := ""
	if dec != nil {
		decided = dec.On
	}
	add(due(law.Add(b.FoundOn, soon), "Decide whether it is a breach", "ours", decided, today))
	switch {
	case dec == nil:
		v.Know = append(v.Know, "The clock has been running since "+b.FoundOn+", the day it was found, not since the decision. Until someone shows in writing that the chance of harm is low, it counts as a breach.")
	case dec.Result != "breach":
		v.State = "no_breach"
		v.Know = append(v.Know, "Keep this decision for six years. We have to be able to prove it.")
	default:
		v.State = "breach"
	}
	if b.Locked && dec == nil {
		v.Know = append(v.Know, "It was encrypted and the key was not taken. Then nobody has to be told, if the encryption was good enough. Have a security person say so in writing.")
	}
	if v.State != "no_breach" {
		b.owed(&v, agencies, decided, today)
	}
	if v.Closed != "" {
		v.State = "closed"
	}
	if v.State == "breach" {
		for name, s := range map[string]string{"What happened": b.What, "What they can do to protect themselves": b.Steps, "What we do about it": b.Doing, "Where they can ask, with a free number, email, site or address": b.Contact} {
			if strings.TrimSpace(s) == "" {
				v.Lacks = append(v.Lacks, name)
			}
		}
		if slices.ContainsFunc(b.People, func(p Person) bool { return len(p.What) == 0 }) {
			v.Lacks = append(v.Lacks, "What information it was, for each person")
		}
		slices.Sort(v.Lacks)
		b.reach(&v)
	}
	slices.SortStableFunc(v.Due, func(x, y Due) int { return cmp.Compare(x.On, y.On) })
	for _, d := range v.Due {
		if d.Open() && (v.Next == "" || d.On < v.Next) {
			v.Next = d.On
		}
	}
	return v
}

// owed lists who has to be told, and by when.
func (b *Breach) owed(v *BreachView, agencies map[string]Agency, decided, today string) {
	wait := ""
	if w := b.kind("wait"); w != nil {
		wait = w.Until
		if today <= wait {
			v.Know = append(v.Know, "Police asked to wait until "+wait+". Tell nobody outside before then.")
		}
	}
	day := func(on string) string { return max(on, wait) }
	most := law.Add(b.FoundOn, 60)
	texans := v.ByState["TX"]
	for _, id := range slices.Sorted(maps.Keys(v.ByAg)) {
		a, n := agencies[id], v.ByAg[id]
		name := cmp.Or(a.Name, id)
		first := most
		if a.TellDays > 0 {
			first = min(most, law.Add(b.FoundOn, a.TellDays))
		}
		add := func(on, what, source, who string) {
			v.Due = append(v.Due, due(day(on), what, source, b.told(who, id, ""), today))
		}
		add(first, "Tell "+name, "breach-agency", "agency")
		if a.WeTell {
			add(most, fmt.Sprintf("Write to the %s of %s", people(n), name), "breach-people", "people")
			if n >= 500 {
				add(most, "Tell the Secretary of Health for "+name+", on the HHS site", "breach-hhs", "hhs")
			} else {
				add(law.AfterYear(b.FoundOn), "Tell the Secretary of Health for "+name+", on the HHS site, with the other small ones of the year", "breach-hhs", "hhs")
			}
		} else {
			v.Know = append(v.Know, name+" writes to its own patients and to the Secretary, unless the contract gives that to us. Give them the names and all they need.")
		}
	}
	for _, st := range slices.Sorted(maps.Keys(v.ByState)) {
		n := v.ByState[st]
		if n > 500 && st != "?" {
			v.Due = append(v.Due, due(day(most), fmt.Sprintf("Tell the news media in %s: %s live there", st, people(n)), "breach-media", b.told("media", "", st), today))
		}
		if st != "TX" && st != "?" {
			v.Know = append(v.Know, fmt.Sprintf("%s in %s. That state has a law of its own, which is not in here. Ask a lawyer.", people(n), st))
		}
	}
	if v.ByState["?"] > 0 {
		v.Do = append(v.Do, "Find out where "+people(v.ByState["?"])+" live. Other people have to be told depending on the state.")
	}
	if b.Computer && texans > 0 {
		v.Know = append(v.Know, "Texas: whoever holds computerized records for someone else tells the owner immediately. That is the agency.")
		if decided != "" {
			if texans >= 250 {
				v.Due = append(v.Due, due(day(law.Add(decided, 30)), fmt.Sprintf("Tell the Texas attorney general, on the form on their site: %d Texans", texans), "texas-ag", b.told("attorney_general", "", ""), today))
			}
		} else if texans >= 250 {
			v.Know = append(v.Know, fmt.Sprintf("%d Texans: once it is decided, the attorney general has to know within 30 days.", texans))
		}
		if len(b.People) > 10_000 {
			v.Due = append(v.Due, due(day(most), "Tell the nationwide credit bureaus when and how the letters go out", "texas-bureaus", b.told("credit_bureaus", "", ""), today))
		}
	}
	if len(b.People) == 0 {
		v.Do = append(v.Do, "Find out whose information it was, and add them.")
	}
}

// reach says what to do about people a letter cannot reach.
func (b *Breach) reach(v *BreachView) {
	none, dead := 0, 0
	for _, p := range b.People {
		switch {
		case p.Patient.Died != "" && strings.TrimSpace(p.Kin) == "":
			dead++
		case p.Patient.Died == "" && strings.TrimSpace(p.Address) == "":
			none++
		}
	}
	if dead > 0 {
		v.Know = append(v.Know, people(dead)+" died and no next of kin is on file. Nothing more is asked for them.")
	}
	switch {
	case none >= 10:
		v.Do = append(v.Do, people(none)+" cannot be reached by letter. Put a notice on the first page of the site for 90 days, or in the main media where they live, with a free telephone number that works for 90 days.")
	case none > 0:
		v.Do = append(v.Do, people(none)+" cannot be reached by letter. Call them, or reach them another way.")
	}
}

func people(n int) string {
	if n == 1 {
		return "1 person"
	}
	return fmt.Sprintf("%d people", n)
}

// Check says whether a new entry can be taken.
func (b *Breach) Check(today string) error {
	if err := words("A short name for it", b.Title, true); err != nil {
		return err
	}
	if err := words("What happened", b.What, true); err != nil {
		return err
	}
	if _, err := law.Parse(b.FoundOn); err != nil || b.FoundOn > today {
		return no("found_on", "The day it was found is missing, or is not here yet.")
	}
	if b.HappenedOn != "" {
		if _, err := law.Parse(b.HappenedOn); err != nil || b.HappenedOn > b.FoundOn {
			return no("happened_on", "The day it happened is not a day, or is after the day it was found. Leave it empty if nobody knows.")
		}
	}
	for _, s := range []string{b.Steps, b.Doing, b.Contact} {
		if err := words("That text", s, false); err != nil {
			return err
		}
	}
	return CheckPeople(b.People)
}

// CheckPeople checks a list of people before it is added.
func CheckPeople(list []Person) error {
	for i, p := range list {
		if strings.TrimSpace(p.Patient.Name) == "" || p.AgencyID == "" {
			return no("people", "Person %d needs a name and an agency_id.", i+1)
		}
		if p.State != "" && (len(p.State) != 2 || strings.ToUpper(p.State) != p.State) {
			return no("people", "Person %d: write the state as two capital letters, such as TX.", i+1)
		}
		for _, d := range []string{p.Patient.DOB, p.Patient.Died} {
			if _, err := law.Parse(d); d != "" && err != nil {
				return no("people", "Person %d: %s.", i+1, err)
			}
		}
		if len(p.Address) > 500 || len(p.What) > 40 {
			return no("people", "Person %d: too long.", i+1)
		}
	}
	return nil
}

// Take adds an event, or says why it cannot be.
func (b *Breach) Take(e BreachEvent, agencies map[string]Agency, today string) error {
	if _, err := law.Parse(e.On); err != nil {
		return no("on", "The day: %s.", err)
	}
	if e.On > today || e.On < b.FoundOn {
		return no("on", "The day has to be from %s, when it was found, to today.", b.FoundOn)
	}
	if err := words("The name of who did it", e.By, true); err != nil {
		return err
	}
	if err := words("The text", e.Text, false); err != nil {
		return err
	}
	if b.Closed() != "" && e.Type != "reopened" && e.Type != "note" {
		return no("closed", "It is closed. Open it again first, and say why.")
	}
	switch e.Type {
	case "decided":
		switch e.Result {
		case "breach":
		case "exception":
			if law.Exceptions[e.Except] == "" {
				return no("which", "Say which of the three exceptions it is.")
			}
			if err := words("Why it fits", e.Text, true); err != nil {
				return err
			}
		case "low_chance":
			for _, f := range law.Factors {
				if len(strings.TrimSpace(e.Factors[f[0]])) < 10 {
					return no("factors", "All four have to be looked at in writing. Missing: %s.", strings.ToLower(f[1][:1])+f[1][1:])
				}
			}
		default:
			return no("result", "result has to be breach, low_chance or exception.")
		}
		if d := b.kind("decided"); d != nil && d.Result == "breach" && e.Result != "breach" && b.kind("told") != nil {
			return no("told", "People have been told that it is a breach. That cannot be taken back here.")
		}
	case "wait":
		if err := words("The official's name, title and office", e.Text, true); err != nil {
			return err
		}
		if !e.Written {
			most := law.Add(e.On, 30)
			if e.Until == "" {
				e.Until = most
			}
			if e.Until > most {
				return no("until", "Asked by word only, it holds until %s at most. For longer, get it in writing.", most)
			}
		}
		if _, err := law.Parse(e.Until); err != nil || e.Until < e.On {
			return no("until", "Say until when.")
		}
	case "told":
		if !slices.Contains([]string{"agency", "people", "hhs", "media", "attorney_general", "credit_bureaus"}, e.Who) {
			return no("who", "Say who was told.")
		}
		if d := b.kind("decided"); e.Who != "agency" && (d == nil || d.Result != "breach") {
			return no("not_decided", "Decide first that it is a breach.")
		}
		if w := b.kind("wait"); w != nil && e.On <= w.Until && e.Who != "agency" {
			return no("wait", "Police asked to wait until %s.", w.Until)
		}
		if err := words("The proof, such as the mailing list's number or the confirmation from the site", e.Text, true); err != nil {
			return err
		}
		if slices.Contains([]string{"agency", "people", "hhs"}, e.Who) && !slices.ContainsFunc(b.People, func(p Person) bool { return p.AgencyID == e.Agency }) {
			return no("agency_id", "Say for which agency. It has to be one with people in this.")
		}
		if e.Who == "media" && len(e.State) != 2 {
			return no("state", "Say in which state.")
		}
		if e.Who == "people" {
			if l := b.Look(agencies, today).Lacks; len(l) > 0 {
				return no("letter", "The letter is not complete. Missing: %s.", strings.ToLower(strings.Join(l, "; ")))
			}
		}
	case "closed":
		v := b.Look(agencies, today)
		if v.State == "open" {
			return no("not_decided", "Decide first whether it is a breach.")
		}
		for _, d := range v.Due {
			if d.Open() && d.Kind == "must" {
				return no("open", "Still to do by %s: %s.", d.On, d.What)
			}
		}
	case "reopened":
		if b.Closed() == "" {
			return no("open", "It is open.")
		}
		if err := words("Why", e.Text, true); err != nil {
			return err
		}
	case "note":
		if err := words("The note", e.Text, true); err != nil {
			return err
		}
	default:
		return no("type", "There is no event called %q.", e.Type)
	}
	e.Seq = len(b.Events) + 1
	b.Events = append(b.Events, e)
	return nil
}
