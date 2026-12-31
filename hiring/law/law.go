// Package law says what a new person, and one who leaves, asks of the agency, and by when. It
// knows no database.
//
// The rules: 8 CFR 274a.2 (form I-9), 15 U.S.C. 1681b (background checks), 26 U.S.C. 3402 (form
// W-4), 1 Texas Administrative Code 55.303 (new hires), Texas Labor Code 406.005 (workers'
// compensation) and 61.014 (last pay), 29 CFR 1910.134 and 1910.1030 (masks, blood), 45 CFR 164
// (privacy), 29 U.S.C. 1166 (health plan) and 29 CFR 1602.14 (how long papers are kept). Where
// no rule gives a time the step says that it is a goal.
package law

import (
	"cmp"
	"slices"
	"time"
)

// Jobs that people apply for.
var Jobs = [][2]string{{"paramedic", "Paramedic"}, {"aemt", "Advanced EMT"}, {"emt", "EMT"}, {"driver", "Wheelchair van driver"}, {"dispatcher", "Dispatcher"}, {"nurse", "Nurse"}, {"office", "Office"}, {"other", "Something else"}}

// Facts are what the steps depend on. Days are 2006-01-02, and empty while there is none.
type Facts struct {
	Job      string `json:"job"`
	Applied  string `json:"applied_on"`
	Talked   string `json:"talked_on"`
	Offered  string `json:"offered_on"`
	Start    string `json:"start_on"`      // the first day of work for pay
	Known    bool   `json:"worked_before"` // they worked here before this program did, so nothing is asked about how they began
	Short    bool   `json:"short"`         // hired for less than three business days
	Bad      string `json:"bad_on"`        // the first notice about a background report went out
	End      string `json:"end"`           // not_hired, declined: how it ended before the first day
	Ended    string `json:"ended_on"`      //
	Left     string `json:"left_on"`       // the last day of work
	How      string `json:"left_how"`      // quit, let_go
	Payday   string `json:"next_payday"`   // the next regular one after the last day
	Withheld bool   `json:"withholding"`   // child support is taken from the pay
	Insured  bool   `json:"health_plan"`   // they are in the agency's health plan
}

// Goals are the agency's own, from its setup.
type Goals struct {
	Answer     int   `json:"answer_days"` // days to answer an application
	Alone      int   `json:"alone_days"`  // days until somebody works without a trainer
	Talk       int   `json:"talk_days"`   // days until the first talk about how it goes
	Background bool  `json:"background"`  // a company looks into people's past
	Driving    bool  `json:"driving"`     // driving records are looked up
	Public     bool  `json:"public"`      // a city, a county or a district
	Twenty     bool  `json:"twenty"`      // 20 people or more, so that the health plan goes on for those who leave
	Own        []Own `json:"own"`         // steps of the agency's own
}

// Own is a step that the agency added.
type Own struct {
	OwnID string `json:"own_id"`
	Title string `json:"title"`
	Part  string `json:"part"` // one of Parts
	Days  int    `json:"days"` // after the application, the first day or the last day
	Stops bool   `json:"stops"`
	Field bool   `json:"field"` // only for those who go out
	Since string `json:"since"` // nobody is asked for it who applied, began or left earlier
}

// Parts of the way.
var Parts = [][2]string{{"before", "Before the first day"}, {"first", "The first weeks"}, {"leaving", "When they leave"}}

// Step is one thing to do.
type Step struct {
	ID    string `json:"step"`
	Part  string `json:"part"`
	Title string `json:"title"`
	Due   string `json:"due_on"` // empty while it waits for a day that nobody has set
	Rule  bool   `json:"rule"`   // a rule asks for it; otherwise the agency does
	Stops bool   `json:"stops"`  // nobody should go out before it is done
	Why   string `json:"why"`
}

// Field says whether a job goes out to patients.
func Field(job string) bool {
	return slices.Contains([]string{"paramedic", "aemt", "emt", "driver", "nurse"}, job)
}

// Stage says where somebody is on the way.
func Stage(f Facts, today string) string {
	switch {
	case f.End != "":
		return "ended"
	case f.Left != "" && f.Left < today:
		return "left"
	case f.Start != "" && f.Start <= today:
		return "here"
	case f.Start != "":
		return "starting"
	case f.Offered != "":
		return "offered"
	case f.Talked != "":
		return "talking"
	}
	return "applied"
}

// Steps lists what somebody asks for now, in the order in which it is due.
func Steps(f Facts, g Goals) []Step {
	out := []Step{}
	add := func(id, part, title, due string, rule, stops bool, why string) {
		out = append(out, Step{id, part, title, due, rule, stops, why})
	}
	field := Field(f.Job)
	if f.End != "" {
		if f.Bad != "" && f.End == "not_hired" {
			add("last_notice", "before", "Send the second notice about the background report", f.Ended, true, false, "With the name, address and phone of the company that wrote it, that the company did not decide, and their right to a free copy and to say that it is wrong (15 U.S.C. 1681m(a)).")
		} else if f.Bad == "" && f.End == "not_hired" {
			add("answer", "before", "Tell them that it is a no", days(f.Applied, g.Answer), false, false, "The agency's own goal, from the setup.")
		}
		return out
	}
	if f.Known {
		// How they began is in older papers.
	} else if f.Offered == "" && f.Start == "" && f.Talked != "" {
		add("decide", "before", "Tell them yes or no", days(f.Talked, g.Answer), false, false, "The agency's own goal, from the setup. Good people take the first offer.")
	} else if f.Offered == "" && f.Start == "" {
		add("answer", "before", "Answer them", days(f.Applied, g.Answer), false, false, "The agency's own goal, from the setup. Good people take the first offer.")
	} else {
		if f.Job != "office" && f.Job != "other" && f.Job != "driver" && f.Job != "dispatcher" {
			add("certificate", "before", "Look up their certificate with the state, and put it in Training", f.Start, true, true, "Nobody may work on an ambulance at a level that they do not hold. The Training part watches it from then on.")
		}
		add("exclusion", "before", "Look them up in the government's exclusion list", f.Start, false, true, "Federal programs pay nothing for the work of somebody on it, and there are fines. The inspector general asks to look before hiring and every month after (Special Advisory Bulletin of May 8, 2013). The Compliance part does the monthly look.")
		if g.Background {
			add("permission", "before", "Get their written permission for the background check", f.Start, true, true, "On a page of its own that says nothing else, before the company is asked (15 U.S.C. 1681b(b)(2)).")
			add("background", "before", "Read the background report", f.Start, false, true, "The agency's own rule, from the setup.")
		}
		if f.Bad != "" {
			add("wait", "before", "Decide about the background report", business(f.Bad, 5), false, true, "They have the report and their rights, and need time to say that it is wrong. The law gives no number of days; five business days are the usual ones (15 U.S.C. 1681b(b)(3)).")
		}
		if g.Driving && field {
			add("driving", "before", "Look up their driving record", f.Start, false, true, "The agency's own rule, from the setup. The insurer of the vehicles often wants it too.")
		}
		add("w4", "first", "Get their form W-4", f.Start, true, false, "On or before the first day (26 U.S.C. 3402(f)(2)(A)). Without it the tax is taken as for a single person.")
		add("i9_1", "first", "They fill in the first part of form I-9", f.Start, true, false, "On the first day of work at the latest, and not before they said yes to the offer (8 CFR 274a.2(b)(1)(i)).")
		due := business(f.Start, 3)
		why := "Within three business days after the first day of work (8 CFR 274a.2(b)(1)(ii)). They choose which papers of the form's list they show. Never ask for a certain one."
		if f.Short {
			due, why = f.Start, "On the first day, because the work lasts less than three business days (8 CFR 274a.2(b)(1)(iii)). They choose which papers of the form's list they show."
		}
		add("i9_2", "first", "See their papers and fill in the second part of form I-9", due, true, false, why)
		add("comp", "first", "Give them the notice about workers' compensation", f.Start, true, false, "In writing when they are hired, whether the agency has that insurance or not (Texas Labor Code 406.005, 28 TAC 110.101). They have five days to choose to keep their right to sue.")
		add("new_hire", "first", "Report them to the state as a new hire", days(f.Start, 20), true, false, "Within 20 days after the first day of work, to the Texas attorney general (1 TAC 55.303, 42 U.S.C. 653a). Whoever comes back is reported again.")
		add("privacy", "first", "Teach them the privacy rules", days(f.Start, 7), true, false, "Within a reasonable time after they join (45 CFR 164.530(b)(2)). The week here is a goal.")
		add("policies", "first", "They read the policies", days(f.Start, 14), false, false, "In the Protocols part, if the agency has it. The two weeks are a goal.")
		if field {
			add("blood", "first", "Teach them about blood and what it carries", f.Start, true, true, "Before the first work that can bring them near it, in working hours and at no cost to them (29 CFR 1910.1030(g)(2)).")
			add("hepatitis", "first", "Offer the hepatitis B vaccine", business(f.Start, 10), true, false, "Within 10 working days after they begin, at no cost to them (29 CFR 1910.1030(f)(2)). Whoever says no signs the words of the rule's Appendix A, and may change their mind.")
			add("mask", "first", "Test that their mask fits", f.Start, true, true, "A medical check and a fit test come before the first use of an N95, and a test every year after (29 CFR 1910.134(e) and (f)). A beard under the edge does not pass.")
			add("alone", "first", "Their trainer and the medical director say that they may work alone", days(f.Start, g.Alone), false, false, "The agency's own goal, from the setup.")
		}
		add("signins", "first", "Give them their sign-ins, in Access and in Dispatch", f.Start, false, false, "Each person has their own. Nobody works with somebody else's (45 CFR 164.312(a)(2)(i)).")
		add("talk", "first", "Sit down with them and ask how it goes", days(f.Start, g.Talk), false, false, "The agency's own goal, from the setup.")
	}
	if f.Left != "" {
		add("access_off", "leaving", "End their sign-ins", f.Left, true, false, "When the work ends (45 CFR 164.308(a)(3)(ii)(C)). Take them out of Access and Dispatch, and change every shared code that they knew: doors, drug safes, alarm.")
		add("things", "leaving", "Get back what is the agency's", f.Left, false, false, "Badge, keys, radio, phone, uniform. Ask before you take anything from the pay: Texas wants a written permission for that (Texas Labor Code 61.018).")
		if g.Public {
			add("last_pay", "leaving", "Pay everything they are owed", cmp.Or(f.Payday, days(f.Left, 6)), false, false, "The Texas payday law leaves out cities, counties and districts (Texas Labor Code 61.003). Pay as your own rules say, and not later than the next payday.")
		} else if f.How == "let_go" {
			add("last_pay", "leaving", "Pay everything they are owed", days(f.Left, 6), true, false, "Not later than the sixth day after they were let go (Texas Labor Code 61.014(a)).")
		} else {
			add("last_pay", "leaving", "Pay everything they are owed", f.Payday, true, false, "Not later than the next regular payday, because they left by themselves (Texas Labor Code 61.014(b)).")
		}
		if f.Withheld {
			add("support", "leaving", "Tell the attorney general that the child support stops here", days(f.Left, 7), true, false, "Within 7 days after the last day, with their last known address and the new employer if you know it (Texas Family Code 158.211).")
		}
		if f.Insured && g.Twenty {
			add("plan", "leaving", "Tell the health plan's administrator that they left", days(f.Left, 30), true, false, "Within 30 days (29 U.S.C. 1166(a)(2)). The administrator then offers them to stay in the plan at their own cost.")
		}
	}
	for _, o := range g.Own {
		from := map[string]string{"before": f.Applied, "first": f.Start, "leaving": f.Left}[o.Part]
		if from == "" || from < o.Since || f.Known && o.Part != "leaving" || o.Field && !field || o.Part == "before" && f.Offered == "" && f.Start == "" {
			continue
		}
		add("own:"+o.OwnID, o.Part, o.Title, days(from, o.Days), false, o.Stops && o.Part != "leaving", "The agency's own step, from the setup.")
	}
	slices.SortStableFunc(out, func(a, b Step) int { return cmp.Compare(cmp.Or(a.Due, "9"), cmp.Or(b.Due, "9")) })
	return out
}

// Keep says until which day the papers have to be kept, and why. Empty while they are here.
func Keep(f Facts, g Goals) (day, why string) {
	years, text := 1, "One year after the decision (29 CFR 1602.14)."
	if g.Public {
		years, text = 2, "Two years after the decision, because the agency is public (29 CFR 1602.31)."
	}
	switch {
	case f.End != "":
		return year(f.Ended, years), text
	case f.Left != "" && f.Start != "":
		a, b := year(f.Start, 3), year(f.Left, years)
		if a > b {
			return a, "Form I-9: three years after the first day of work, or one year after the last, whichever is later (8 CFR 274a.2(b)(2)). Pay records may have to be kept longer."
		}
		return b, "One year after the last day for form I-9 and, for whoever was let go, for the rest (8 CFR 274a.2(b)(2), 29 CFR 1602.14); two years for a public agency. Pay records may have to be kept longer."
	}
	return "", ""
}

func parse(d string) time.Time {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return time.Time{}
	}
	return t
}

func days(from string, n int) string {
	if t := parse(from); !t.IsZero() {
		return t.AddDate(0, 0, n).Format(time.DateOnly)
	}
	return ""
}

func year(from string, n int) string {
	if t := parse(from); !t.IsZero() {
		return t.AddDate(n, 0, 0).Format(time.DateOnly)
	}
	return ""
}

// business goes some business days on: Monday to Friday without federal holidays. The day
// itself does not count.
func business(from string, n int) string {
	t := parse(from)
	if t.IsZero() {
		return ""
	}
	for n > 0 {
		t = t.AddDate(0, 0, 1)
		if t.Weekday() != time.Saturday && t.Weekday() != time.Sunday && !holiday(t) {
			n--
		}
	}
	return t.Format(time.DateOnly)
}

// holiday says whether federal offices are closed on a weekday (5 U.S.C. 6103).
func holiday(t time.Time) bool {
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
