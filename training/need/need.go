// Package need decides what each person has to hold to work on an ambulance, what is about
// to run out, and how far they are with their continuing education. It knows no database.
//
// The rules: 25 Texas Administrative Code 157.33, 157.34 and 157.38, the hours that the
// Texas Department of State Health Services lists for them, and 29 CFR 1910.
package need

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// Day is a date, YYYY-MM-DD. The empty one means there is none.
type Day string

const iso = time.DateOnly

func (d Day) t() time.Time {
	t, _ := time.Parse(iso, string(d))
	return t
}

// Valid says whether it is a real date in a sensible year.
func (d Day) Valid() bool {
	t, err := time.Parse(iso, string(d))
	return err == nil && t.Year() >= 1950 && t.Year() <= 2100
}

// Add gives the date some days later.
func (d Day) Add(days int) Day { return Day(d.t().AddDate(0, 0, days).Format(iso)) }

// Until counts the days from d to e.
func (d Day) Until(e Day) int { return int(e.t().Sub(d.t()).Hours() / 24) }

// Months gives the last day on which something good for some months still counts: a card
// of March 15, 2026 for 24 months counts through March 14, 2028.
func (d Day) Months(n int) Day {
	a := d.t()
	z := time.Date(a.Year(), a.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := time.Date(z.Year(), z.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if a.Day() > last {
		return Day(z.AddDate(0, 0, last-1).Format(iso)) // there is no February 30
	}
	return Day(z.AddDate(0, 0, a.Day()-2).Format(iso))
}

// Levels of the people on an ambulance, the lowest first.
var Levels = []string{"driver", "eca", "emt", "aemt", "paramedic"}

// Kind is something a person has to hold: a certificate, a card, a class, a vaccine offered.
type Kind struct {
	ID      string   `json:"kind_id"`
	Name    string   `json:"name"`
	Levels  []string `json:"levels"`  // who needs it; none means nobody has to
	Months  int      `json:"months"`  // how long it counts when nothing else is said; 0 means for good
	Grace   int      `json:"grace"`   // days a new person has for it
	Warn    int      `json:"warn"`    // days before the end that it is pointed out
	Stops   bool     `json:"stops"`   // without it a person may not work on an ambulance
	Private bool     `json:"private"` // about health: only those who manage people see more than whether it is in order
	Decline bool     `json:"decline"` // a person may say no in writing, such as to a vaccine
	Check   bool     `json:"check"`   // somebody looks it up with those who gave it
	Role    string   `json:"role"`    // state: the state's certificate; law: the state's test on its EMS rules; registry: the national one
	Why     string   `json:"why"`
	Active  bool     `json:"active"`
}

// Paper is one that a person holds.
type Paper struct {
	ID       string `json:"paper_id"`
	KindID   string `json:"kind_id"`
	Number   string `json:"number"`
	From     Day    `json:"from_date"` // none means that nobody knows; it counts for every day before the last
	To       Day    `json:"to_date"`   // the last day it counts; none means for good
	Level    string `json:"level"`     // of the state's certificate
	Declined bool   `json:"declined"`
	Checked  Day    `json:"checked_on"`
}

func (p Paper) on(d Day) bool { return p.From <= d && (p.To == "" || d <= p.To) }

// Person is somebody who works on an ambulance.
type Person struct {
	Level string `json:"level"`
	Hired Day    `json:"hired_on"`
}

// Needs says whether a person has to hold a kind.
func (p Person) Needs(k Kind) bool { return k.Active && slices.Contains(k.Levels, p.Level) }

// State is how one person stands with one kind on a day.
type State struct {
	KindID  string `json:"kind_id"`
	State   string `json:"state"` // ok, soon, ended, missing, due (a new person still has time), declined, unchecked, low (it is for a lower level)
	To      Day    `json:"to_date"`
	Days    int    `json:"days_left"`
	Stops   bool   `json:"stops"` // because of this they may not work on this day
	PaperID string `json:"paper_id"`
}

// Order is how much each state matters, the most first.
var Order = []string{"ended", "missing", "low", "soon", "due", "unchecked", "declined", "ok"}

// Look says how a person stands with a kind.
func Look(p Person, k Kind, held []Paper, today Day) State {
	s := State{KindID: k.ID, State: "missing"}
	enough := func(h Paper) bool {
		return k.Role != "state" || slices.Index(Levels, h.Level) >= slices.Index(Levels, p.Level)
	}
	// One for their level that counts today goes before a lower one that lasts longer.
	if slices.ContainsFunc(held, func(h Paper) bool { return h.KindID == k.ID && !h.Declined && h.on(today) && enough(h) }) {
		held = slices.DeleteFunc(slices.Clone(held), func(h Paper) bool { return h.KindID == k.ID && !enough(h) })
	}
	var best *Paper
	for i := range held {
		h := &held[i]
		if h.KindID != k.ID || h.From > today && !h.Declined {
			continue // one that begins later does not help today
		}
		if best == nil || later(*h, *best) {
			best = h
		}
	}
	if best == nil {
		if p.Hired != "" {
			if by := p.Hired.Add(k.Grace); today <= by && k.Grace > 0 {
				s.State, s.To, s.Days = "due", by, today.Until(by)
				return s
			}
		}
		s.Stops = k.Stops
		return s
	}
	s.PaperID, s.To = best.ID, best.To
	if best.Declined {
		s.State = "declined"
		return s
	}
	if !best.on(today) {
		s.State, s.Days, s.Stops = "ended", today.Until(best.To), k.Stops
		return s
	}
	if !enough(*best) {
		s.State, s.Stops = "low", k.Stops
		return s
	}
	s.State = "ok"
	if k.Check && best.Checked == "" {
		s.State = "unchecked"
	}
	if best.To != "" {
		if s.Days = today.Until(best.To); s.Days <= k.Warn {
			// Already renewed: the next one begins in time.
			next := slices.ContainsFunc(held, func(h Paper) bool {
				return h.KindID == k.ID && h.From > today && h.From <= best.To.Add(1) && (h.To == "" || h.To > best.To)
			})
			if !next {
				s.State = "soon"
			}
		}
	}
	return s
}

func later(a, b Paper) bool {
	if a.Declined != b.Declined {
		return b.Declined // something in hand counts more than an old no
	}
	if a.To == "" || b.To == "" {
		return a.To == "" && b.To != ""
	}
	return cmp.Or(strings.Compare(string(a.To), string(b.To)), strings.Compare(string(a.From), string(b.From))) > 0
}

// Gap is a stretch of days on which a person may not work.
type Gap struct {
	KindID string `json:"kind_id"`
	From   Day    `json:"from_date"`
	To     Day    `json:"to_date"`
}

// Stopped says which kinds keep a person from working on a day.
func Stopped(p Person, kinds []Kind, held []Paper, day Day) []State {
	out := []State{}
	for _, k := range kinds {
		if !k.Stops || !p.Needs(k) {
			continue
		}
		if s := Look(p, k, held, day); s.Stops {
			out = append(out, s)
		}
	}
	return out
}

// ---------- continuing education ----------

// Areas are the content areas that Texas counts, in its order.
var Areas = []Area{
	{"preparatory", "Preparatory"}, {"airway", "Airway and ventilation"}, {"assessment", "Patient assessment"}, {"trauma", "Trauma"}, {"medical", "Medical"},
	{"special", "Special considerations"}, {"operations", "Clinically related operations"}, {"pediatric", "Pediatric"},
}

// Area is one content area.
type Area struct {
	ID   string `json:"area"`
	Name string `json:"name"`
}

// Extra is the area for hours that count only toward the whole, such as teaching students.
const Extra = "additional"

// Hours that Texas wants in four years, by level: each area, then what is left to choose.
var hours = map[string][9]int{
	"eca":       {3, 3, 2, 3, 9, 3, 1, 3, 9},
	"emt":       {6, 6, 4, 6, 18, 6, 2, 6, 18},
	"aemt":      {9, 9, 6, 9, 27, 9, 3, 9, 27},
	"paramedic": {12, 12, 8, 12, 36, 12, 4, 12, 36},
}

// Registry hours in two years for the National Registry (its continued competency program).
var Registry = map[string]int{"eca": 16, "emt": 40, "aemt": 50, "paramedic": 60}

// ContactHour is how many minutes make one (25 TAC 157.38(d)).
const ContactHour = 50

// Credit is one class or course a person took.
type Credit struct {
	ID      string `json:"credit_id"`
	Title   string `json:"title"`
	On      Day    `json:"on_date"`
	Area    string `json:"area"`
	Minutes int    `json:"minutes"`
}

// Count is how far a person is.
type Count struct {
	From    Day       `json:"from_date"`
	To      Day       `json:"to_date"`
	Areas   []AreaSum `json:"areas"`
	Extra   int       `json:"extra_minutes"` // beyond what each area needs
	Need    int       `json:"need_minutes"`
	Have    int       `json:"have_minutes"` // that count, without what is over where nothing more is needed
	Taken   int       `json:"taken_minutes"`
	Repeats []string  `json:"repeats"` // credits that do not count: the same class for the third time
	Done    bool      `json:"done"`
	Left    int       `json:"left_minutes"`
	Behind  bool      `json:"behind"` // fewer than an even pace would have by now
}

// AreaSum is one area's.
type AreaSum struct {
	Area    string `json:"area"`
	Name    string `json:"name"`
	Need    int    `json:"need_minutes"`
	Have    int    `json:"have_minutes"`
	Missing int    `json:"missing_minutes"`
}

// Education counts a person's hours for the state from one renewal to the next.
func Education(level string, from, to, today Day, credits []Credit) (Count, bool) {
	need, ok := hours[level]
	if !ok || !from.Valid() || !to.Valid() {
		return Count{}, false
	}
	c := Count{From: from, To: to, Repeats: []string{}, Areas: make([]AreaSum, len(Areas))}
	list := slices.Clone(credits)
	slices.SortStableFunc(list, func(a, b Credit) int { return cmp.Compare(a.On, b.On) })
	have, times := map[string]int{}, map[string]int{}
	for _, x := range list {
		if x.On < from || x.On > to {
			continue
		}
		// The same one twice counts, and a third time does not (157.38(f)(8)).
		name := strings.Join(strings.Fields(strings.ToLower(x.Title)), " ") + "|" + x.Area
		if times[name+"|"+string(x.On)] == 0 {
			times[name]++
		}
		times[name+"|"+string(x.On)]++
		if times[name] > 2 {
			c.Repeats = append(c.Repeats, x.ID)
			continue
		}
		have[x.Area] += x.Minutes
		c.Taken += x.Minutes
	}
	c.Extra = have[Extra]
	for i, a := range Areas {
		n := need[i] * ContactHour
		c.Areas[i] = AreaSum{Area: a.ID, Name: a.Name, Need: n, Have: have[a.ID], Missing: max(0, n-have[a.ID])}
		c.Need += n
		c.Have += min(n, have[a.ID])
		c.Extra += max(0, have[a.ID]-n)
	}
	free := need[8] * ContactHour
	c.Need += free
	c.Have += min(free, c.Extra)
	c.Left = c.Need - c.Have
	c.Done = c.Left == 0
	if all := from.Until(to) + 1; all > 0 && !c.Done {
		gone := min(max(from.Until(today), 0), all)
		// Half a year of grace: nobody takes classes evenly.
		c.Behind = c.Have < c.Need*max(0, gone-182)/all
	}
	return c, true
}

// ---------- renewing the state's certificate ----------

// Renewal is how ready a person is to renew the state's certificate.
type Renewal struct {
	From    Day      `json:"from_date"`
	To      Day      `json:"to_date"`
	Begin   Day      `json:"begin_on"` // the state advises to begin three to four months before
	Now     bool     `json:"now"`      // it is time
	Way     string   `json:"way"`      // education, registry, course or exam
	WayDone bool     `json:"way_done"`
	Law     bool     `json:"law_done"` // the test on the state's EMS rules, passed in this period
	Ready   bool     `json:"ready"`
	Late    string   `json:"late"` // ended: up to 90 days ago "late", up to a year "very_late", then "over"
	Missing []string `json:"missing"`
}

// Ways are the ways to renew that somebody here can follow (25 TAC 157.34(b)).
var Ways = []string{"education", "registry", "course", "exam"}

// Renew looks at the certificate that ends last.
func Renew(way string, wayDone Day, kinds []Kind, held []Paper, credits []Credit, today Day) (Renewal, bool) {
	role := map[string]string{}
	for _, k := range kinds {
		if k.Role != "" && k.Active {
			role[k.ID] = k.Role
		}
	}
	var state *Paper
	for i := range held {
		if h := &held[i]; role[h.KindID] == "state" && h.To != "" && h.From <= today && (state == nil || h.To > state.To) {
			state = h
		}
	}
	if state == nil {
		return Renewal{}, false
	}
	r := Renewal{From: state.From, To: state.To, Way: cmp.Or(way, "education"), Missing: []string{}}
	begin := state.To.t()
	r.Begin = Day(time.Date(begin.Year(), begin.Month()-4, min(begin.Day(), 28), 0, 0, 0, 0, time.UTC).Format(iso))
	r.Now = today >= r.Begin
	switch over := state.To.Until(today); {
	case over > 365:
		r.Late = "over"
	case over > 90:
		r.Late = "very_late"
	case over > 0:
		r.Late = "late"
	}
	for _, h := range held {
		if role[h.KindID] == "law" && h.From > state.From && h.From <= today {
			r.Law = true
		}
		if r.Way == "registry" && role[h.KindID] == "registry" && h.on(today) {
			r.WayDone = true
		}
	}
	switch r.Way {
	case "education":
		// Hours count in the four years of the certificate, and for a late one until it is renewed.
		to := state.To
		if r.Late != "" {
			to = max(to, today)
		}
		c, ok := Education(state.Level, state.From, to, today, credits)
		r.WayDone = ok && c.Done
	case "course", "exam":
		r.WayDone = wayDone > state.From && wayDone <= today
	}
	if !r.WayDone {
		r.Missing = append(r.Missing, r.Way)
	}
	if !r.Law {
		r.Missing = append(r.Missing, "law")
	}
	r.Ready = len(r.Missing) == 0 && r.Late != "over"
	return r, true
}
