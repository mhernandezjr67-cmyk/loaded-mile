// Package law says who has to be told about an incident, and by when. It knows no database.
//
// The rules: 25 Texas Administrative Code 157.11 (EMS provider license), Texas Family Code
// 261.101 and Human Resources Code 48.051 (abuse), and 21 CFR 803 (medical devices). Where no
// rule gives a time the step says that it is a goal.
package law

import (
	"slices"
	"time"
)

// Kinds of incident.
var Kinds = [][2]string{
	{"complaint", "Somebody complained"},
	{"patient", "Something went wrong with a patient"},
	{"device", "A device failed, or may have harmed somebody"},
	{"vehicle", "A vehicle crashed or was damaged"},
	{"abuse", "A child, an older or a disabled person may be abused or neglected"},
	{"property", "Something was lost or broken"},
	{"other", "Something else went wrong"},
	{"praise", "Somebody said thank you"},
}

// Harm that came of it.
var Harm = [][2]string{{"", "Not known yet"}, {"none", "None"}, {"minor", "Some, and it passes"}, {"serious", "Serious: a danger to life, lasting harm, or an operation to prevent it"}, {"death", "Somebody died"}}

// Facts are what the steps depend on.
type Facts struct {
	Kind      string     `json:"kind"`
	At        time.Time  `json:"at"`
	Known     time.Time  `json:"known_at"` // when the agency heard of it
	Harm      string     `json:"harm"`
	Device    bool       `json:"device"`      // a medical device may have caused the harm or had a part in it, by a user's mistake too
	Injured   bool       `json:"injured"`     // a crash hurt or killed somebody
	Damaged   bool       `json:"damaged"`     // a crash damaged the vehicle or left it unable to drive, or a patient was aboard
	Replaced  *time.Time `json:"replaced_at"` // another vehicle took its place under the license
	Victim    string     `json:"victim"`      // child, adult: who may be abused
	Suspected *time.Time `json:"suspected_at"`
	Answer    bool       `json:"wants_answer"`    // whoever complained left a way to reach them
	Statement bool       `json:"wants_statement"` // they asked where else they can complain
	StateBy   string     `json:"state_by"`        // the day on which the state wants the findings
}

// Goals are the agency's own times, where no rule gives one.
type Goals struct {
	Thank  int `json:"thank_days"`  // business days to say that a complaint has arrived
	Answer int `json:"answer_days"` // days to answer it
	Review int `json:"review_days"` // days to find out what happened
}

// Step is one thing to do.
type Step struct {
	ID    string    `json:"step"`
	Title string    `json:"title"`
	Due   time.Time `json:"due_at"`
	Hour  bool      `json:"to_the_hour"` // the clock counts, not only the day
	Rule  bool      `json:"rule"`        // a rule gives this time; otherwise it is a goal
	Why   string    `json:"why"`
}

// Hotline is the state's for abuse and neglect, day and night.
const Hotline = "1-800-252-5400"

// Steps lists what an incident asks for, the most urgent first.
func Steps(f Facts, g Goals, zone *time.Location) []Step {
	out := []Step{}
	add := func(id, title string, due time.Time, hour, rule bool, why string) {
		if !hour {
			due = endOf(due, zone)
		}
		out = append(out, Step{id, title, due, hour, rule, why})
	}
	known := f.Known
	if f.Kind == "praise" {
		return out
	}
	bad := f.Harm == "serious" || f.Harm == "death"
	if f.Kind == "abuse" {
		from := known
		if f.Suspected != nil {
			from = *f.Suspected
		}
		if f.Victim == "child" {
			add("hotline", "Whoever suspects it calls the state: "+Hotline, from.Add(24*time.Hour), true, true, "Within 24 hours after they first had cause to believe it. Nobody else can do it for them (Texas Family Code 261.101(b), since June 2025). In danger, call 911 first.")
		} else {
			add("hotline", "Whoever suspects it calls the state: "+Hotline, from.Add(time.Hour), true, true, "At once, about anybody of 65 or more, or with a disability (Texas Human Resources Code 48.051). The hour here is only for the clock. In danger, call 911 first.")
		}
	}
	if f.Device {
		add("keep_device", "Take the device out of use, and keep it as it is", known.Add(time.Hour), true, false, "With its settings, its memory and everything that hung on it. Do not clean it, repair it or send it back before the findings are written.")
		switch f.Harm {
		case "death":
			add("fda", "Report it to the FDA and to the maker (form 3500A)", Business(known, 10, zone), false, true, "Within 10 work days, when a device may have had a part in a death. Ambulance services count as device user facilities (21 CFR 803.3(s), 803.30(a)(1)).")
		case "serious":
			add("fda", "Report it to the maker of the device (form 3500A)", Business(known, 10, zone), false, true, "Within 10 work days, when a device may have had a part in a serious injury. To the FDA when nobody knows the maker (21 CFR 803.30(a)(2)).")
		}
	}
	if f.Kind == "vehicle" {
		switch {
		case f.Injured || f.Harm == "death":
			add("crash", "Tell the state's EMS office about the crash", Business(known, 1, zone), false, true, "Within one business day, when it hurt or killed somebody (25 TAC 157.11(n)(30)).")
		case f.Damaged:
			add("crash", "Tell the state's EMS office about the crash", Business(known, 5, zone), false, true, "Within five business days, when the vehicle was damaged or could not drive on, or a patient was aboard (25 TAC 157.11(n)(29)).")
		}
	}
	if f.Replaced != nil {
		add("replaced", "Tell the state that another vehicle took its place", Business(*f.Replaced, 5, zone), false, true, "Within five business days (25 TAC 157.11(f)(1)).")
	}
	if bad {
		add("evidence", "Keep everything: chart, recordings, photos, data of the monitor", known.Add(24*time.Hour), true, false, "Recordings of calls and cameras are often written over after some weeks.")
		add("director", "Tell the medical director", known.Add(24*time.Hour), true, false, "They answer for the care that the crews give.")
		add("insurer", "Tell the liability insurer", Business(known, 1, zone), false, false, "Most policies want to hear of it at once. Yours says when.")
	}
	if f.Kind == "complaint" && f.Answer {
		add("thank", "Say that the complaint has arrived, and when they will hear more", Business(known, g.Thank, zone), false, false, "The agency's own goal, from the setup.")
		add("answer", "Answer whoever complained", known.AddDate(0, 0, g.Answer), false, false, "The agency's own goal, from the setup. A system for complaints is asked for, without times (25 TAC 157.11(n)(2)(B)).")
	}
	if f.Statement {
		add("statement", "Give them the state's statement on where to complain", Business(known, g.Thank, zone), false, true, "Whoever asks gets it in writing, as the state's EMS office hands it out (25 TAC 157.11(u)(1)). The rule names no time; the day here is the agency's goal.")
	}
	if f.StateBy != "" {
		if d, err := time.ParseInLocation(time.DateOnly, f.StateBy, zone); err == nil {
			add("state", "Send the findings to the state", d, false, true, "The state asked the agency to look into it (25 TAC 157.11(u)(5)).")
		}
	}
	add("review", "Find out what happened, and write it down", known.AddDate(0, 0, g.Review), false, false, "The agency's own goal, from the setup.")
	slices.SortStableFunc(out, func(a, b Step) int { return a.Due.Compare(b.Due) })
	return out
}

func endOf(t time.Time, zone *time.Location) time.Time {
	d := t.In(zone)
	return time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 0, 0, zone)
}

// Business goes some business days on: Monday to Friday without federal holidays (21 CFR
// 803.3(y)). The day of the event does not count.
func Business(t time.Time, days int, zone *time.Location) time.Time {
	d := t.In(zone)
	for n := 0; n < days; {
		d = d.AddDate(0, 0, 1)
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday && !Holiday(d) {
			n++
		}
	}
	return d
}

// Holiday says whether federal offices are closed on a weekday (5 U.S.C. 6103).
func Holiday(t time.Time) bool {
	y, m, d := t.Date()
	nth := func(month time.Month, w time.Weekday, n int) bool {
		return m == month && t.Weekday() == w && (d-1)/7+1 == n
	}
	fixed := func(month time.Month, day int) bool {
		h := time.Date(y, month, day, 0, 0, 0, 0, time.UTC)
		switch h.Weekday() {
		case time.Saturday:
			h = h.AddDate(0, 0, -1)
		case time.Sunday:
			h = h.AddDate(0, 0, 1)
		}
		return h.Month() == m && h.Day() == d
	}
	return fixed(1, 1) || m == 12 && d == 31 && t.Weekday() == time.Friday || nth(1, time.Monday, 3) || nth(2, time.Monday, 3) ||
		m == 5 && t.Weekday() == time.Monday && d > 24 || fixed(6, 19) || fixed(7, 4) || nth(9, time.Monday, 1) || nth(10, time.Monday, 2) || fixed(11, 11) || nth(11, time.Thursday, 4) || fixed(12, 25)
}

// Yearly is the report to the FDA about a year with device reports.
func Yearly(year int, zone *time.Location) []Step {
	return []Step{{"fda_year", "Send the year's report on devices to the FDA (form 3419)", time.Date(year+1, 1, 1, 23, 59, 0, 0, zone), false, true, "By January 1, after a year with at least one report of a death or a serious injury (21 CFR 803.33)."}}
}
