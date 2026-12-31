// Package vial tells the story of one container of a controlled drug from what people wrote down about it. It has no
// database and no clock, so every rule can be tested alone.
//
// Records arrive late and in the wrong order, because ambulances work where there is no signal. So nothing is ever
// decided when a record comes in. The whole story is told again from the beginning, in the order things happened, and
// what does not fit is the list of problems.
package vial

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Event is what one record says about one container.
type Event struct {
	Seq     int64 // the order in which records came in. It decides between two of the same moment
	ID      string
	Type    string // receive, move, count, give, waste, send, finding
	At      time.Time
	By      string
	Witness string
	Place   string // where it happened
	To      string // move: where it went
	Listed  bool   // count: this container was seen
	Trip    string
	Amount  int64  // give, waste: thousandths of the unit
	Order   string // give: who ordered it. Empty: nobody
	Barred  string // give: why this person may not give it. Empty: they may
	Manner  string // waste, send: how
	Finding string // finding: theft, loss, error
}

// Facts are what is printed on the container.
type Facts struct {
	Holds   int64 // thousandths of the unit. Zero: nobody knows
	Unit    string
	Expires string // YYYY-MM-DD
	Zone    *time.Location
}

// Where a container can be.
const (
	Unknown = "unknown" // nobody wrote down where it came from
	Stock   = "stock"   // closed, in its place
	Open    = "open"    // a dose was given and the rest is not wasted yet
	Used    = "used"    // given, wasted, or both, to the last drop
	Gone    = "gone"    // sent back or destroyed
	Missing = "missing" // a count did not find it
	Lost    = "lost"    // a person looked into it and it is gone
)

// Problem is something a person must look at. Its key stays the same however often the story is told.
type Problem struct {
	Code string
	Key  string
	At   time.Time
	Text string
}

// State is where the story ends.
type State struct {
	Status   string
	Place    string
	Left     int64 // thousandths of the unit
	Given    int64
	Wasted   int64
	SeenAt   time.Time // the last time somebody had it in their hands
	SeenBy   string
	Missed   time.Time // the count that did not find it
	OpenedAt time.Time
	EndedAt  time.Time // when it was used up, sent away or lost
	Trip     string
	Problems []Problem
}

func (s *State) in() bool { return s.Status == Stock || s.Status == Open }

// Tell tells the story. now is only used for what a person has not done in time.
func Tell(f Facts, list []Event, now time.Time) State {
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b Event) int { return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.Seq, b.Seq)) })
	s := State{Status: Unknown}
	wrong := func(code string, e Event, format string, a ...any) {
		s.Problems = append(s.Problems, Problem{code, code + ":" + e.ID, e.At, fmt.Sprintf(format, a...)})
	}
	asked := map[string]bool{} // two doses for one patient are one question
	once := func(code string, e Event, format string, a ...any) {
		if !asked[code+e.Trip] {
			asked[code+e.Trip] = true
			wrong(code, e, format, a...)
		}
	}
	drop := func(codes ...string) {
		s.Problems = slices.DeleteFunc(s.Problems, func(p Problem) bool { return slices.Contains(codes, p.Code) })
	}
	see := func(e Event) { s.SeenAt, s.SeenBy = e.At, e.By }
	// here makes the story go on at a place, and says so when the records do not lead there.
	here := func(e Event, place, what string) {
		switch {
		case s.Status == Unknown:
			wrong("never_received", e, "%s at %s, and no record says where it came from.", what, place)
			s.Status, s.Left = Stock, f.Holds
		case s.Status == Missing || s.Status == Lost:
			if s.Status == Lost {
				wrong("found_again", e, "It turned up at %s after it was written off as lost. If the DEA was told, tell them.", place)
			}
			drop("missing")
			s.Status, s.Missed, s.EndedAt = Stock, time.Time{}, time.Time{}
			if s.Given+s.Wasted > 0 {
				s.Status = Open
			}
			if s.Place != place {
				wrong("moved", e, "%s at %s. The last record had it at %s, and nobody wrote down how it got there.", what, place, s.Place)
			}
		case s.in() && s.Place != place && place != "":
			wrong("moved", e, "%s at %s. The records had it at %s, and nobody wrote down how it got there.", what, place, s.Place)
		}
		if place != "" {
			s.Place = place
		}
	}
	ended := func(e Event, what string) bool { // it cannot be here any more
		if s.Status == Used || s.Status == Gone {
			wrong("after_end", e, "%s on %s, but it was already %s on %s.", what, day(e.At, f), map[string]string{Used: "used up", Gone: "sent away"}[s.Status], day(s.EndedAt, f))
			return true
		}
		return false
	}
	received := false
	for _, e := range list {
		switch e.Type {
		case "receive":
			if received || s.Status != Unknown {
				wrong("received_twice", e, "It was received twice. Two containers may carry one number.")
				continue
			}
			received = true
			s.Status, s.Place, s.Left = Stock, e.Place, f.Holds
			see(e)
		case "move":
			if ended(e, "It was moved") {
				continue
			}
			here(e, e.Place, "It was taken")
			s.Place = e.To
			see(e)
		case "count":
			if e.Listed {
				if ended(e, "It was counted") {
					continue
				}
				here(e, e.Place, "It was counted")
				see(e)
			} else if s.in() && s.Place == e.Place {
				s.Status, s.Missed = Missing, e.At
				wrong("missing", e, "The count of %s on %s did not find it. It was last seen on %s by %s.", e.Place, stamp(e.At, f), stamp(s.SeenAt, f), s.SeenBy)
			}
		case "give":
			if ended(e, "A dose of it was given") {
				continue
			}
			here(e, e.Place, "It was used")
			see(e)
			if s.Trip != "" && s.Trip != e.Trip {
				wrong("two_patients", e, "It was used for trip %s and for trip %s.", s.Trip, e.Trip)
			}
			s.Trip = cmp.Or(s.Trip, e.Trip)
			if e.Trip == "" {
				once("no_patient", e, "A dose was given and no trip is named.")
			}
			if e.Order == "" {
				once("no_order", e, "A dose was given on %s and no standing or verbal order covers it.", day(e.At, f))
			}
			if e.Barred != "" {
				once("may_not_give", e, "%s", e.Barred)
			}
			if f.Expires != "" && e.At.In(zone(f)).Format(time.DateOnly) > f.Expires {
				once("expired_given", e, "A dose was given on %s, after it had expired on %s.", day(e.At, f), f.Expires)
			}
			s.take(e, e.Amount, 0, f, wrong)
		case "waste":
			if ended(e, "Some of it was wasted") {
				continue
			}
			here(e, e.Place, "It was wasted")
			see(e)
			switch {
			case strings.TrimSpace(e.Witness) == "":
				wrong("no_witness", e, "%s %s was wasted on %s and nobody watched.", Amount(e.Amount), f.Unit, stamp(e.At, f))
			case strings.EqualFold(strings.TrimSpace(e.Witness), strings.TrimSpace(e.By)):
				wrong("own_witness", e, "%s wasted %s %s and is also the witness.", e.By, Amount(e.Amount), f.Unit)
			}
			s.take(e, 0, e.Amount, f, wrong)
		case "send":
			if ended(e, "It was sent away") {
				continue
			}
			here(e, e.Place, "It was sent away")
			see(e)
			s.Status, s.EndedAt = Gone, e.At
			drop("left_over")
		case "finding":
			if s.Status == Missing {
				drop("missing")
				s.Status, s.EndedAt = Lost, e.At
			}
		}
	}
	if s.Status == Open && now.Sub(s.OpenedAt) > 12*time.Hour {
		e := Event{ID: s.OpenedAt.UTC().Format(time.RFC3339), At: s.OpenedAt}
		wrong("left_over", e, "It was opened on %s. %s %s was given, %s wasted, and nobody wrote down what became of the other %s %s.", stamp(s.OpenedAt, f), Amount(s.Given), f.Unit, Amount(s.Wasted), Amount(s.Left), f.Unit)
	}
	return s
}

func (s *State) take(e Event, given, wasted int64, f Facts, wrong func(string, Event, string, ...any)) {
	n := given + wasted
	if n > s.Left && f.Holds > 0 { // without a record of what it is, nobody knows what it holds
		wrong("too_much", e, "%s %s was taken from it and only %s %s was left.", Amount(n), f.Unit, Amount(s.Left), f.Unit)
		if n = s.Left; given > 0 {
			given = n
		} else {
			wasted = n
		}
	}
	if s.OpenedAt.IsZero() {
		s.OpenedAt = e.At
	}
	s.Left = max(0, s.Left-n)
	s.Given += given
	s.Wasted += wasted
	s.Status = Open
	if s.Left == 0 {
		s.Status, s.EndedAt = Used, e.At
	}
}

func zone(f Facts) *time.Location {
	if f.Zone == nil {
		return time.UTC
	}
	return f.Zone
}

func day(t time.Time, f Facts) string { return t.In(zone(f)).Format("January 2, 2006") }

func stamp(t time.Time, f Facts) string {
	if t.IsZero() {
		return "a day nobody wrote down"
	}
	return t.In(zone(f)).Format("January 2, 2006 at 3:04 PM")
}

// Amount writes thousandths as people write them.
func Amount(n int64) string {
	sign := ""
	if n < 0 {
		sign, n = "-", -n
	}
	s := fmt.Sprintf("%s%d", sign, n/1000)
	if n%1000 != 0 {
		s += strings.TrimRight(fmt.Sprintf(".%03d", n%1000), "0")
	}
	return s
}

// ReadAmount reads an amount such as 62.5 without ever passing through a floating point number.
func ReadAmount(s string) (int64, error) {
	whole, part, _ := strings.Cut(strings.TrimSpace(s), ".")
	if whole == "" || len(whole) > 7 || len(strings.TrimRight(part, "0")) > 3 {
		return 0, fmt.Errorf("%q is not an amount with up to three decimals", s)
	}
	part = (part + "000")[:3]
	var n int64
	for _, c := range whole + part {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("%q is not an amount with up to three decimals", s)
		}
		n = n*10 + int64(c-'0')
	}
	return n, nil
}
