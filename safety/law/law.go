// Package law decides what an injury or an exposure at work asks of the employer: whether it
// goes on the OSHA log and in which column, how many days count, and what has to be done by
// when. It knows no database, and no names.
//
// The rules: 29 CFR 1904 (recording and reporting), 29 CFR 1910.1030 (blood), 42 U.S.C.
// 300ff-131 to 300ff-140 (emergency crews and infected patients), Texas Labor Code 409.005
// and 25 Texas Administrative Code 96.401.
package law

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

const iso = time.DateOnly

// Absence is a stretch of days on which somebody could not work, or not do all of their work.
type Absence struct {
	Kind string `json:"kind"` // away or limited
	From string `json:"from_date"`
	To   string `json:"to_date"` // the last such day; none while it goes on
}

// Facts are what is known about one case.
type Facts struct {
	Kind     string     `json:"kind"`     // injury, sharps, splash, airborne, illness, near
	At       time.Time  `json:"at"`       // when it happened
	Known    time.Time  `json:"known_at"` // when somebody in charge heard of it
	Work     string     `json:"work"`     // yes, no, or empty while nobody has said: did work cause it or make it worse?
	New      string     `json:"new_case"` // yes, no: not the same trouble as before
	Care     string     `json:"care"`     // none, first_aid, medical
	Died     *time.Time `json:"died_at"`
	Hospital *time.Time `json:"hospital_at"` // admitted for care, not only watched
	LostPart *time.Time `json:"lost_at"`     // an amputation or the loss of an eye
	Road     bool       `json:"road_crash"`  // on a public road, and not in a construction zone
	Fainted  bool       `json:"fainted"`     // lost consciousness
	Serious  bool       `json:"serious"`     // a broken bone, a punctured eardrum, cancer or another lasting disease
	Blood    bool       `json:"blood"`       // the sharp was contaminated with another person's blood
	Private  bool       `json:"private"`     // an intimate body part, a sexual assault, a mental illness, HIV, hepatitis or tuberculosis, or they asked for it with an illness
	Type     string     `json:"type"`        // injury, skin, breathing, poisoning, hearing, other
	Seen     string     `json:"seen_on"`     // the day a doctor finished the check after an exposure
	Absences []Absence  `json:"absences"`
}

// Exposed says whether another person's blood or breath may have reached them.
func (f Facts) Exposed() bool {
	return f.Kind == "splash" || f.Kind == "airborne" || f.Kind == "sharps" && f.Blood
}

// Employer is what the rules ask about the agency.
type Employer struct {
	Public  bool `json:"public"`  // a city, a county or a district
	Small   bool `json:"small"`   // ten people or fewer all last year, in the whole company
	Insured bool `json:"insured"` // it has workers' compensation insurance
}

// Decision says whether a case goes on the log, and why.
type Decision struct {
	Record  string `json:"record"` // yes, no, or ask while something is missing
	Why     string `json:"why"`
	Column  string `json:"column"` // death, away, limited, other: G, H, I and J of the 300 log
	Type    string `json:"type"`
	Away    int    `json:"days_away"`
	Limited int    `json:"days_limited"`
	Capped  bool   `json:"capped"`
	Private bool   `json:"private"` // the log says "privacy case" and no name
}

// Most is where the count of days may stop (1904.7(b)(3)(vii)).
const Most = 180

// Days counts calendar days, weekends too, from the day after it happened. A day that is both
// counts as away. Together they stop at 180. Days still to come do not count yet.
func Days(f Facts, zone *time.Location, today string) (away, limited int, capped bool) {
	first := f.At.In(zone).AddDate(0, 0, 1).Format(iso)
	day := map[string]string{}
	for _, a := range f.Absences {
		to := min(cmp.Or(a.To, today), today)
		d, err := time.Parse(iso, max(a.From, first))
		if err != nil {
			continue
		}
		for n := 0; n < 4000; n++ {
			t := d.AddDate(0, 0, n).Format(iso)
			if t > to {
				break
			}
			if day[t] != "away" {
				day[t] = a.Kind
			}
		}
	}
	list := make([]string, 0, len(day))
	for d := range day {
		list = append(list, d)
	}
	slices.Sort(list)
	for i, d := range list {
		if i == Most {
			return away, limited, true
		}
		if day[d] == "away" {
			away++
		} else {
			limited++
		}
	}
	return away, limited, false
}

// off says whether they were told to stay away, or to do less, on any day after it happened. That
// decides the column at once, also when the first such day is tomorrow.
func off(f Facts, kind string, zone *time.Location) bool {
	that := f.At.In(zone).Format(iso)
	return slices.ContainsFunc(f.Absences, func(a Absence) bool { return a.Kind == kind && (a.To == "" || a.To > that) })
}

// Decide says whether a case is recorded.
func Decide(f Facts, zone *time.Location, today string) Decision {
	d := Decision{Record: "no", Type: f.Type}
	if d.Type == "" {
		d.Type = map[string]string{"splash": "other", "airborne": "breathing", "illness": "other"}[f.Kind] // 1904.8(b)(4)
		d.Type = cmp.Or(d.Type, "injury")
	}
	sharp := f.Kind == "sharps" && f.Blood
	d.Private = f.Private || sharp
	d.Away, d.Limited, d.Capped = Days(f, zone, today)
	if f.Kind == "near" {
		d.Why = "Nobody was hurt. It is kept here to learn from."
		return d
	}
	switch {
	case f.Died != nil:
		d.Column = "death"
	case off(f, "away", zone):
		d.Column = "away"
	case off(f, "limited", zone):
		d.Column = "limited"
	default:
		d.Column = "other"
	}
	why := ""
	switch {
	case f.Died != nil:
		why = "Somebody died (1904.7(b)(2))."
	case d.Column == "away":
		why = "They could not work (1904.7(b)(3))."
	case d.Column == "limited":
		why = "They could not do all of their work (1904.7(b)(4))."
	case sharp:
		why = "A sharp with another person's blood on it is always recorded (1904.8)."
	case f.Care == "medical":
		why = "It took more than first aid (1904.7(b)(5))."
	case f.Fainted:
		why = "They lost consciousness (1904.7(b)(6))."
	case f.Serious:
		why = "A doctor found something serious (1904.7(b)(7))."
	case f.Hospital != nil || f.LostPart != nil:
		why = "It took more than first aid (1904.7(b)(5))."
	}
	if why == "" {
		d.Column = ""
		if f.Care == "" {
			d.Record, d.Why = "ask", "Say what care it took."
			return d
		}
		d.Why = "First aid or less, and no day lost (1904.7)."
		if f.Exposed() {
			d.Why = "So far nothing came of it. Record it when it leads to an illness, or to treatment beyond first aid (1904.8(b)(4))."
		}
		return d
	}
	switch {
	case f.Work == "no":
		d.Column, d.Why = "", "Work did not cause it or make it worse (1904.5)."
	case f.New == "no" && !sharp: // each stick is a case of its own
		d.Column, d.Why = "", "It is the same case as before. Bring that one up to date (1904.6)."
	case f.Work == "":
		d.Record, d.Why = "ask", "Say whether work caused it or made it worse. "+why
	case f.New == "" && !sharp:
		d.Record, d.Why = "ask", "Say whether it is a new case. "+why
	default:
		d.Record, d.Why = "yes", why
	}
	return d
}

// Step is one thing to do.
type Step struct {
	ID    string    `json:"step"`
	Title string    `json:"title"`
	Due   time.Time `json:"due_at"`
	Hour  bool      `json:"to_the_hour"` // the clock counts, not only the day
	Why   string    `json:"why"`
}

// Steps lists what a case asks for, the most urgent first.
func Steps(f Facts, e Employer, zone *time.Location, today string) []Step {
	out := []Step{}
	add := func(id, title string, due time.Time, hour bool, form string, a ...any) {
		if !hour { // by the end of that day
			d := due.In(zone)
			due = time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 0, 0, zone)
		}
		out = append(out, Step{id, title, due, hour, fmt.Sprintf(form, a...)})
	}
	if f.Kind == "near" || f.Work == "no" {
		return out
	}
	known := f.Known
	if f.Exposed() {
		if f.Kind != "airborne" {
			add("doctor", "Get them to a doctor now", known.Add(2*time.Hour), true, "The check after an exposure is free for them, private, and at once (29 CFR 1910.1030(f)(3)). Medicine against HIV works only when it starts within 72 hours, and every hour counts (CDC). Their doctor can call the PEPline, 1-888-448-4911. The 2 hours here are a goal, not a rule.")
			add("patient", "Ask the hospital to test the patient", known.Add(24*time.Hour), true, "The other person's blood is tested as soon as possible, when they agree or the law does not ask for that (29 CFR 1910.1030(f)(3)(ii)).")
		} else {
			add("doctor", "Have a doctor say whether they need a test or medicine", known.Add(24*time.Hour), true, "How soon depends on the disease. A day is a goal here, not a rule.")
		}
		add("officer", "Have the designated officer ask the hospital what the patient had", known.Add(48*time.Hour), true, "The hospital has 48 hours to answer (42 U.S.C. 300ff-133 and 300ff-134).")
		if f.Seen != "" && f.Kind != "airborne" {
			if d, err := time.ParseInLocation(iso, f.Seen, zone); err == nil {
				add("opinion", "Give them the doctor's written opinion", d.AddDate(0, 0, 15), false, "Within 15 days after the check is finished (29 CFR 1910.1030(f)(5)).")
			}
		}
	}
	if !e.Public {
		soon := func(t *time.Time) time.Time { // from when it happened, or from when they heard of it
			if t.After(known) {
				return *t
			}
			return known
		}
		if f.Died != nil && f.Died.Sub(f.At) <= 30*24*time.Hour && !f.Road {
			add("osha8", "Report the death to OSHA: 1-800-321-6742", soon(f.Died).Add(8*time.Hour), true, "Within 8 hours, when somebody dies within 30 days of what happened (29 CFR 1904.39).")
		}
		var worst *time.Time
		for _, t := range []*time.Time{f.Hospital, f.LostPart} {
			if t != nil && t.Sub(f.At) <= 24*time.Hour && (worst == nil || t.Before(*worst)) {
				worst = t
			}
		}
		if worst != nil && f.Died == nil && !f.Road {
			add("osha24", "Report it to OSHA: 1-800-321-6742", soon(worst).Add(24*time.Hour), true, "Within 24 hours, when somebody is admitted to a hospital, or loses a part of the body or an eye, within a day of what happened (29 CFR 1904.39).")
		}
	}
	d := Decide(f, zone, today)
	if d.Record != "no" && !e.Small && !e.Public {
		what := "Check its line on the log, and finish the report"
		if d.Record == "ask" {
			what = "Say whether it goes on the log"
		}
		add("log", what, known.AddDate(0, 0, 7), false, "The log (form 300) and the report (form 301) are due within 7 days (29 CFR 1904.29(b)(3)).")
	}
	if e.Insured {
		first := ""
		for _, a := range f.Absences {
			if a.Kind == "away" && (first == "" || a.From < first) {
				first = a.From
			}
		}
		switch {
		case f.Died != nil:
			add("insurer", "Send the first report to the insurer", soonest(known, *f.Died).AddDate(0, 0, 8), false, "Form DWC-1, within 8 days after a death (Texas Labor Code 409.005, 28 TAC 120.2). Give the family a copy.")
		case first != "" && d.Away > 1:
			t, _ := time.ParseInLocation(iso, first, zone)
			add("insurer", "Send the first report to the insurer", t.AddDate(0, 0, 8), false, "Form DWC-1, within 8 days when somebody misses more than a day (Texas Labor Code 409.005, 28 TAC 120.2). Give them a copy.")
		case f.Kind == "illness":
			add("insurer", "Send the first report to the insurer", known.AddDate(0, 0, 8), false, "Form DWC-1, within 8 days after you hear of an illness from work (Texas Labor Code 409.005, 28 TAC 120.2). Give them a copy.")
		}
	}
	if f.Kind == "sharps" && f.Blood && e.Public {
		add("sharps", "Send the sharps report to the local health authority", f.At.AddDate(0, 0, 30), false, "Cities, counties and districts in Texas, within 30 days (25 TAC 96.401).")
	}
	slices.SortStableFunc(out, func(a, b Step) int { return a.Due.Compare(b.Due) })
	return out
}

func soonest(known, t time.Time) time.Time {
	if t.After(known) {
		return t
	}
	return known
}

// ---------- the year ----------

// Year adds up one year's log for the 300A summary.
type Year struct {
	Death, Away, Limited, Other  int
	DaysAway, DaysLimited        int
	Injury, Skin, Breathing      int
	Poisoning, Hearing, AllOther int
}

// Add counts one recorded case.
func (y *Year) Add(d Decision) {
	*map[string]*int{"death": &y.Death, "away": &y.Away, "limited": &y.Limited, "other": &y.Other}[d.Column]++
	y.DaysAway += d.Away
	y.DaysLimited += d.Limited
	n := map[string]*int{"injury": &y.Injury, "skin": &y.Skin, "breathing": &y.Breathing, "poisoning": &y.Poisoning, "hearing": &y.Hearing}[d.Type]
	if n == nil {
		n = &y.AllOther
	}
	*n++
}

// Rate gives cases for each 100 people who work full time, in tenths: 200,000 hours are 100
// people for a year.
func Rate(cases int, hours int64) int64 {
	if hours <= 0 {
		return 0
	}
	return (int64(cases)*200000*10 + hours/2) / hours
}

// Yearly lists what has to be done with a year's log, and by when.
func Yearly(year int, e Employer, people int, zone *time.Location) []Step {
	if e.Public || e.Small {
		return []Step{}
	}
	at := func(m time.Month, d int) time.Time { return time.Date(year+1, m, d, 23, 59, 0, 0, zone) }
	out := []Step{
		{"certify", "Have an executive sign the summary", at(1, 31), false, "An owner, an officer, or the highest official there (29 CFR 1904.32(b)(4))."},
		{"post", "Hang the summary where notices go", at(2, 1), false, "From February 1 through April 30 (29 CFR 1904.32(b)(6))."},
	}
	if people >= 20 {
		why := "Ambulance services with 20 people or more send the summary once a year (29 CFR 1904.41, industry 6219)."
		if people >= 100 {
			why = "Ambulance services with 100 people or more send the summary, the log and the incident reports once a year (29 CFR 1904.41, industry 6219)."
		}
		out = append(out, Step{"send", "Send it to OSHA on its website", at(3, 2), false, why})
	}
	return out
}
