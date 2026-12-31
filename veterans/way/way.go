package way

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// VA's ways to pay for an ambulance.
const (
	Approved = "approved" // VA asked for the trip, or approved it before
	Crisis   = "crisis"   // care in a suicide crisis, 38 CFR 17.1230
	Travel   = "travel"   // the travel benefit, 38 CFR part 70
	Service  = "service"  // an emergency from a service-connected condition, 38 U.S.C. 1728
	Other    = "other"    // any other emergency, 38 U.S.C. 1725
)

// Titles are the ways in words.
var Titles = map[string]string{
	Approved: "Approved by VA before the trip",
	Crisis:   "Care in a suicide crisis",
	Travel:   "VA's travel benefit",
	Service:  "Emergency from a service-connected condition",
	Other:    "Any other emergency",
}

var sources = map[string]string{
	Approved: "VA, Types of Veteran care; 38 U.S.C. 1703D(b)",
	Crisis:   "38 CFR 17.1230",
	Travel:   "38 CFR 70.4(d), 70.10, 70.20(c), 70.30(a)(4)",
	Service:  "38 U.S.C. 1728; 38 CFR 17.120, 17.126",
	Other:    "38 U.S.C. 1725; 38 CFR 17.1002 to 17.1005",
}

// Questions are the facts a way can wait for, and how to ask.
var Questions = map[string]string{
	"veteran":           "Did the patient serve in the armed forces?",
	"enrolled":          "Is the veteran enrolled in VA health care?",
	"seen_on":           "When was the veteran last treated by VA?",
	"rating":            "What is the veteran's service-connected rating, in percent?",
	"permanent":         "Does VA rate the veteran as totally and permanently disabled, or unable to work, because of service?",
	"pension":           "Does the veteran get a VA pension?",
	"low_income":        "Is the veteran's income at or below VA's pension rate, on file with VA?",
	"service_connected": "Does VA already treat this condition as service-connected?",
	"crisis":            "Did a clinician say that this was a suicide crisis?",
	"hospital_told":     "Did the hospital tell VA of the emergency within 72 hours? When?",
	"va_decision":       "What did VA decide about the hospital's own bill?",
	"others_done":       "Has everybody else who may owe this trip been asked, and refused for good? On which day?",
	"left_on":           "On which day did the patient leave the hospital?",
}

// Way is one way VA may pay, held against a trip.
type Way struct {
	Way     string   `json:"way"`
	Title   string   `json:"title"`
	Verdict string   `json:"verdict"` // fits, open, no
	Why     []string `json:"why"`
	Ask     []string `json:"ask"`      // facts it waits for
	LastDay string   `json:"last_day"` // to send VA the claim; empty when it has not begun to run
	Counted string   `json:"counted"`  // how the last day was counted
	Passed  bool     `json:"passed"`
	Expect  int64    `json:"expect_cents"` // about what VA pays, 0 when not known
	Source  string   `json:"source"`
}

func (w *Way) no(f string, a ...any) { w.Verdict = "no"; w.Why = append(w.Why, fmt.Sprintf(f, a...)) }
func (w *Way) ok(f string, a ...any) { w.Why = append(w.Why, fmt.Sprintf(f, a...)) }
func (w *Way) open(f string, ask ...string) {
	if w.Verdict != "no" {
		w.Verdict = "open"
	}
	if f != "" {
		w.Why = append(w.Why, f)
	}
	for _, a := range ask {
		if !slices.Contains(w.Ask, a) {
			w.Ask = append(w.Ask, a)
		}
	}
}

// newRates is the day from which VA pays no more than Medicare's fee schedule for a trip
// under the travel benefit (89 FR 88888).
const newRates = "2029-02-16"

// told is when VA heard of the emergency, by the hospital or by us.
func told(s *Stay, es []Event) (time.Time, bool) {
	var at time.Time
	if s.HospitalTold == "yes" {
		at, _ = time.Parse(time.RFC3339, s.ToldAt)
		if at.IsZero() {
			return at, true
		}
	}
	for _, e := range es {
		if e.Kind == "told" {
			if x, err := time.Parse(time.RFC3339, e.On); err == nil && (at.IsZero() || x.Before(at)) {
				at = x
			}
		}
	}
	return at, !at.IsZero()
}

// Hours VA gives to be told of an emergency.
const Hours = 72 * time.Hour

func seventy(t *Trip) int64 {
	if t.MedicareCents == 0 {
		return 0
	}
	return min(t.ChargeCents, (t.MedicareCents*70+50)/100)
}

// Ways holds every way VA has against a trip.
func Ways(t *Trip, v *Veteran, s *Stay, es []Event, now time.Time) []Way {
	d := t.Day()
	today := now.In(t.at().Location()).Format(Day)
	begin := func(n string) *Way {
		return &Way{Way: n, Title: Titles[n], Verdict: "fits", Why: []string{}, Ask: []string{}, Source: sources[n]}
	}
	last := func(w *Way, on, how string) { w.LastDay, w.Counted, w.Passed = on, how, on != "" && today > on }
	toVA := t.To.Kind == "va"
	heard, any := told(s, es)
	inTime := any && (heard.IsZero() || !heard.After(t.at().Add(Hours)))
	var out []Way

	// 1. VA approved it before.
	w := begin(Approved)
	switch a := t.Approval; {
	case a == nil:
		w.no("There is no approval from before the trip.")
	case d < a.From || d > a.To:
		w.no("The approval %s is for %s to %s, and the trip was on %s.", a.Number, a.From, a.To, d)
	default:
		w.ok("VA approved it under %s.", a.Number)
	}
	last(w, Add(d, 180), "180 days after the trip. Whether they hold for ambulances is not confirmed, so send it soon")
	w.Expect = t.ChargeCents
	out = append(out, *w)

	// 2. A suicide crisis: anybody who served, enrolled or not.
	w = begin(Crisis)
	switch {
	case s.Crisis == "yes" && t.Emergency:
		w.ok("A clinician says it was a suicide crisis. The veteran needs no enrollment, and may not be charged.")
	case s.Crisis == "yes":
		w.no("It is not written down as an emergency.")
	case t.Crisis && s.Crisis == "":
		w.open("The chart speaks of a crisis. The hospital's clinician has to say so.", "crisis")
	default:
		w.no("Nobody says that it was a suicide crisis.")
	}
	last(w, Add(d, 180), "180 days after the trip")
	w.Expect = seventy(t)
	out = append(out, *w)

	// 3. The travel benefit.
	w = begin(Travel)
	rated := v.Rating != nil && *v.Rating >= 30
	switch {
	case rated:
		w.ok("The service-connected rating is %d percent; 30 is enough for any condition.", *v.Rating)
	case s.ServiceConnected == "yes":
		w.ok("The trip was for a service-connected condition.")
	case v.Pension == "yes":
		w.ok("The veteran gets a VA pension.")
	case v.LowIncome == "yes":
		w.ok("The income is at or below VA's pension rate.")
	default:
		var ask []string
		if v.Rating == nil {
			ask = append(ask, "rating")
		}
		if s.ServiceConnected == "" && (v.Rating == nil || *v.Rating > 0) {
			ask = append(ask, "service_connected")
		}
		if v.Pension == "" {
			ask = append(ask, "pension")
		}
		if v.LowIncome == "" {
			ask = append(ask, "low_income")
		}
		if len(ask) == 0 {
			w.no("The veteran has no rating of 30 percent, no pension and no low income on file, and the condition is not service-connected.")
		} else {
			w.open("It takes a rating of 30 percent, a service-connected condition, a VA pension or a low income.", ask...)
		}
	}
	if !t.Emergency {
		w.no("It was no emergency, and VA did not approve it before.")
	}
	switch {
	case toVA:
		w.ok("It went to VA itself.")
	case s.VADecision == "approved" || s.VADecision == "service":
		w.ok("VA pays the hospital's care.")
	case s.VADecision == "refused" || s.VADecision == "other":
		w.no("VA did not approve the hospital's care in a way that brings the travel benefit with it.")
	case inTime || now.Before(t.at().Add(Hours)) || s.ServiceConnected != "no":
		w.open("VA has to pay the hospital's care first.", "va_decision")
	case !any && s.HospitalTold == "":
		w.open("VA has to pay the hospital's care first, and for that it had to be told within 72 hours.", "hospital_told")
	default:
		w.no("Nobody told VA of the emergency within 72 hours, and the condition is not service-connected, so VA can not approve the hospital's care.")
	}
	last(w, Add(d, 30), "30 days after the trip")
	w.Expect = t.ChargeCents
	if d >= newRates && t.MedicareCents > 0 {
		w.Expect = min(t.ChargeCents, t.MedicareCents)
	}
	out = append(out, *w)

	// 4. An emergency from a service-connected condition.
	w = begin(Service)
	switch {
	case !t.Emergency:
		w.no("It was no emergency.")
	case toVA:
		w.no("It went to VA itself. This way is for care elsewhere.")
	case v.Permanent == "yes":
		w.ok("The veteran is totally and permanently disabled by service, so any condition counts.")
	case s.ServiceConnected == "yes":
		w.ok("The emergency came from a service-connected condition, or made one worse.")
	case v.Rating != nil && *v.Rating == 0 && v.AwardOn == "":
		w.no("Nothing is service-connected.")
	case s.ServiceConnected == "no" && (v.Permanent == "no" || v.Rating != nil && *v.Rating < 60):
		w.no("The condition is not service-connected.")
	case s.ServiceConnected == "no" && v.Rating == nil:
		w.open("The condition is not service-connected. Any condition counts when the veteran is totally and permanently disabled by service.", "rating")
	case s.ServiceConnected == "no":
		w.open("The condition is not service-connected. Any condition counts when the veteran is totally and permanently disabled by service.", "permanent")
	default:
		w.open("It takes a service-connected condition.", "service_connected")
	}
	if s.VADecision == "refused" {
		w.no("VA refused the hospital's care.")
	}
	if v.AwardOn > d {
		last(w, years(v.AwardOn, 2), "two years after VA told of the award of service connection on "+v.AwardOn)
	} else {
		last(w, years(d, 2), "two years after the trip")
	}
	w.Expect = t.ChargeCents
	out = append(out, *w)

	// 5. Any other emergency.
	w = begin(Other)
	w.Expect = seventy(t)
	from, how := d, "90 days, counted from the trip because nobody wrote down when the patient left the hospital"
	if s.LeftOn >= d {
		from, how = s.LeftOn, "90 days after the patient left the hospital on "+s.LeftOn
	}
	if t.DiedOn != "" && t.DiedOn >= from && (s.LeftOn == "" || t.DiedOn <= s.LeftOn) {
		from, how = t.DiedOn, "90 days after the death on "+t.DiedOn
	}
	if s.OthersDone > from {
		from, how = s.OthersDone, "90 days after the last try with somebody else failed on "+s.OthersDone
	}
	if t.Injury != "" && s.OthersDone == "" {
		last(w, "", "90 days, which begin when the last try with somebody else has failed")
	} else {
		last(w, Add(from, 90), how)
	}
	switch {
	case !t.Emergency:
		w.no("It was no emergency.")
	case toVA:
		w.no("It went to VA itself. This way is for care elsewhere.")
	case s.ServiceConnected == "yes" || v.Permanent == "yes":
		w.no("The way for service-connected conditions comes first.")
	}
	switch {
	case v.Enrolled == "no":
		w.no("The veteran is not enrolled in VA health care.")
	case v.Enrolled == "":
		w.open("The veteran has to be enrolled in VA health care.", "enrolled")
	}
	since := monthsBack(d, 24)
	switch {
	case v.SeenOn == "":
		w.open("VA has to have treated the veteran in the 24 months before.", "seen_on")
	case v.SeenOn < since:
		w.no("VA last treated the veteran on %s, more than 24 months before the trip.", v.SeenOn)
	case v.SeenOn > d:
		w.open("The care on "+v.SeenOn+" was after the trip. There has to be care before it.", "seen_on")
	default:
		w.ok("VA treated the veteran on %s, within 24 months.", v.SeenOn)
	}
	died := t.DiedOn == d
	switch {
	case s.VADecision == "other":
		w.ok("VA pays the hospital's care this way.")
	case s.VADecision == "approved":
		w.ok("VA pays the hospital itself, which leaves the ambulance (38 CFR 17.1003(a)(1)).")
	case s.VADecision == "service":
		w.no("VA pays the hospital's care as service-connected, and that way comes first.")
	case s.OthersPaid == "yes":
		w.ok("Another insurance paid the hospital, which leaves the ambulance.")
	case died:
		w.ok("The patient died that day; VA can pay the trip even if there was no care.")
	case s.VADecision == "refused":
		w.no("VA refused the hospital's care, and no other insurance paid it.")
	default:
		w.open("VA has to get the hospital's claim and pay it.", "va_decision")
	}
	for _, p := range t.Payers {
		switch {
		case p.Kind == "workers" || p.Kind == "auto":
			if p.State == "paid" {
				w.no("%s paid.", p.Name)
			} else if p.State == "open" {
				w.open(p.Name + " comes first.")
			}
		case p.Kind == "medicaid" && p.State != "refused":
			w.no("Medicaid leaves the veteran nothing to pay.")
		case p.State == "paid":
			w.no("%s paid. What it leaves is a deductible or a copayment, and VA does not pay those.", p.Name)
		case p.State == "open":
			w.open(p.Name + " comes first. VA pays only when it does not cover the trip.")
		case p.RefusedWhy == "our_mistake":
			w.no("%s refused because its rules were not followed. VA counts that as insurance.", p.Name)
		}
	}
	if t.Injury != "" && s.OthersDone == "" && w.Verdict != "no" {
		w.open("It was an accident or a work injury. Everybody else who may owe it comes first.", "others_done")
	}
	out = append(out, *w)

	for i := range out {
		if out[i].Verdict == "no" { // what it waits for does not matter any more
			out[i].Ask, out[i].Expect = []string{}, 0
		}
	}
	return out
}

// Task is one thing a person should do.
type Task struct {
	Code   string `json:"code"`
	Text   string `json:"text"`
	By     string `json:"by"` // a day, or a time for the 72 hours
	Late   bool   `json:"late"`
	Source string `json:"source,omitempty"`
}

// Bill says whether the veteran may be billed.
type Bill struct {
	May string `json:"may"` // yes, no, never, ask
	Why string `json:"why"`
}

// Order says whom to bill first.
type Order struct {
	First string `json:"first"` // va, others, ask, or empty when VA has nothing to do with it
	Why   string `json:"why"`
}

// Paper is one thing VA wants with a claim.
type Paper struct {
	Paper string `json:"paper"`
	Have  bool   `json:"have"`
	Text  string `json:"text"`
}

// Answer is everything about one trip today.
type Answer struct {
	Veteran string   `json:"veteran"` // yes, no, or empty
	Stage   string   `json:"stage"`
	Ways    []Way    `json:"ways"`
	Tasks   []Task   `json:"tasks"`
	Papers  []Paper  `json:"papers"`
	Bill    Bill     `json:"bill"`
	Order   Order    `json:"order"`
	Notes   []string `json:"notes"`
	By      string   `json:"by"` // the first task's day or time, for sorting
	Expect  int64    `json:"expect_cents"`
}

// Stages in the order a trip goes through them.
var Stages = map[string]string{
	"none":     "VA has nothing to do with it",
	"unasked":  "Nobody asked about service",
	"find":     "Somebody has to ask",
	"open":     "Before the claim",
	"wait":     "VA has the claim",
	"refused":  "VA refused",
	"review":   "VA looks again",
	"paid":     "VA paid",
	"finished": "Finished",
}

func papers(t *Trip, v *Veteran) []Paper {
	whole := func(p Place) bool { return p.Street != "" && p.City != "" && p.State != "" && p.ZIP != "" }
	return []Paper{
		{"va_number", cmp.Or(t.VANumber, v.VANumber) != "", "VA's own number for the veteran, or the Social Security number on the claim itself"},
		{"pickup", whole(t.From), "The whole pickup address, as the post office knows it"},
		{"destination", whole(t.To), "The whole address it went to"},
		{"report", t.Report, "The trip report"},
		{"why", t.Reason != "", "Why the ambulance was needed"},
		{"requested_by", t.RequestedBy != "", "Who called for the ambulance"},
		{"why_not_va", t.To.Kind == "va" || t.WhyNotVA != "", "Why it did not go to a VA hospital"},
		{"charge", t.ChargeCents > 0, "What the trip costs"},
	}
}

// history is what the events say, in order.
type history struct {
	claim, asked, paid, refused, refunded, review, stop *Event
	higher, board                                       bool
}

func read(es []Event) (h history) {
	for i := range es {
		e := &es[i]
		switch e.Kind {
		case "claim":
			h.claim, h.asked, h.refused = e, nil, nil
		case "asked":
			h.asked = e
		case "answered":
			h.asked = nil
		case "paid":
			h.paid, h.refunded, h.refused, h.asked, h.review = e, nil, nil, nil, nil
		case "refused":
			h.refused, h.asked, h.review = e, nil, nil
		case "refunded":
			h.refunded = e
		case "review":
			h.review = e
			h.higher = h.higher || e.Review == "higher"
			h.board = h.board || e.Review == "board"
		case "stop":
			h.stop = e
		}
	}
	return h
}

// VAWaits is how long to wait for VA's answer before asking. The law gives VA 30 days for
// electronic claims and 45 for paper, for care it approved.
const VAWaits = 45

// Look works out where a trip stands.
func Look(t *Trip, v *Veteran, s *Stay, es []Event, now time.Time) (a Answer) {
	es = slices.Clone(es)
	slices.SortStableFunc(es, func(a, b Event) int { return cmp.Compare(a.On[:min(10, len(a.On))], b.On[:min(10, len(b.On))]) })
	today := now.In(t.at().Location()).Format(Day)
	a = Answer{Veteran: Is(t, v), Ways: []Way{}, Tasks: []Task{}, Papers: []Paper{}, Notes: []string{}}
	task := func(code, by, source, f string, x ...any) {
		late := by != "" && by < today
		if len(by) > 10 {
			end, _ := time.Parse(time.RFC3339, by)
			late = now.After(end)
		}
		a.Tasks = append(a.Tasks, Task{code, fmt.Sprintf(f, x...), by, late, source})
	}
	defer func() {
		slices.SortStableFunc(a.Tasks, func(p, q Task) int { return cmp.Compare(cmp.Or(p.By, "9"), cmp.Or(q.By, "9")) })
		if len(a.Tasks) > 0 {
			a.By = a.Tasks[0].By
		}
	}()
	h := read(es)

	if a.Veteran == "no" {
		a.Stage, a.Bill = "none", Bill{"yes", "The patient is no veteran."}
		return a
	}
	if a.Veteran == "" {
		a.Stage, a.Bill = "unasked", Bill{"yes", "Nobody has asked whether the patient is a veteran."}
		pays := slices.ContainsFunc(t.Payers, func(p Payer) bool { return p.State != "refused" })
		if (!pays || t.Crisis) && today <= years(t.Day(), 2) { // after that VA's longest last day has passed
			a.Stage = "find"
			a.Bill = Bill{"no", "No insurance pays this trip, and nobody has asked whether the patient is a veteran."}
			why := "No insurance pays this trip, and VA might."
			if t.Crisis {
				a.Bill.Why = "The chart speaks of a crisis. VA pays such care for anybody who served, who may then not be billed."
				why = "VA pays care in a suicide crisis for anybody who served, enrolled or not."
			}
			if end := t.at().Add(Hours); t.Emergency && t.To.Kind != "va" && now.Before(end) {
				task("ask_veteran", end.Add(-24*time.Hour).Format(time.RFC3339), "38 CFR 17.4020(c)", "Ask the patient or %s whether the patient served in the armed forces. %s VA has to hear of the emergency by %s.", cmp.Or(t.To.Name, "the hospital"), why, end.Format("January 2, 15:04"))
			} else {
				task("ask_veteran", Add(t.Day(), 14), "", "Ask whether the patient served in the armed forces. %s Its shortest last day is %s.", why, Add(t.Day(), 30))
			}
		}
		return a
	}

	a.Ways = Ways(t, v, s, es, now)
	a.Papers = papers(t, v)
	alive := slices.DeleteFunc(slices.Clone(a.Ways), func(w Way) bool { return w.Verdict == "no" })
	inTime := slices.DeleteFunc(slices.Clone(alive), func(w Way) bool { return w.Passed })
	for _, w := range alive {
		a.Expect = max(a.Expect, w.Expect)
	}
	a.Order = order(t, alive)

	// Telling VA of an emergency, once, within 72 hours.
	end := t.at().Add(Hours)
	heard, any := told(s, es)
	if t.Emergency && t.To.Kind != "va" && t.Approval == nil && h.stop == nil && h.paid == nil {
		by := end.Format(time.RFC3339)
		const from = "38 CFR 17.4020(c)"
		where := cmp.Or(t.To.Name, "the hospital")
		switch {
		case any && !heard.IsZero() && heard.After(end):
			a.Notes = append(a.Notes, "VA was told after the 72 hours, so it may refuse to approve the hospital's care. The other ways stay open.")
		case any:
		case now.After(end):
			if s.HospitalTold == "no" {
				a.Notes = append(a.Notes, "Nobody told VA within the 72 hours. The ways for service-connected conditions and for other emergencies do not need it.")
			}
		case s.HospitalTold == "no" || now.After(end.Add(-24*time.Hour)):
			task("tell_va", by, from, "Tell VA of the emergency: 844-724-7842 or emergencycarereporting.communitycare.va.gov. Write down its number.")
		default:
			task("ask_hospital", end.Add(-24*time.Hour).Format(time.RFC3339), from, "Ask %s whether it told VA of the emergency. VA wants to hear it once, and from the hospital if possible.", where)
		}
	}

	switch {
	case h.stop != nil:
		a.Stage = "finished"
		a.Bill = Bill{"no", "Closed by " + cmp.Or(h.stop.By, "a person") + ": " + h.stop.Why}
		if h.stop.Bill {
			a.Bill.May = "yes"
		}
		if h.paid != nil && h.refunded == nil {
			a.Bill = paidBill(h.paid)
		}
		return a
	case h.paid != nil && h.refunded == nil:
		a.Stage, a.Bill = "paid", paidBill(h.paid)
		paid := h.paid
		var expect int64
		for _, w := range a.Ways {
			if w.Way == paid.Way {
				expect = w.Expect
			}
		}
		if expect == 0 && (paid.Way == Other || paid.Way == Crisis) {
			expect = seventy(t)
		} else if expect == 0 {
			expect = t.ChargeCents
		}
		if paid.Cents+100 < expect && h.review == nil {
			task("paid_low", years(paid.On, 1), "VA, Decision reviews and appeals for Veteran care", "VA paid %s. About %s was to be expected. Look why, and ask for a review if it is wrong.", Dollars(paid.Cents), Dollars(expect))
		}
		if (paid.Way == Other || paid.Way == Crisis) && today <= Add(paid.On, 30) {
			a.Notes = append(a.Notes, "Keeping this payment ends the veteran's debt for the trip. Only a refund by "+Add(paid.On, 30)+" would undo that.")
		}
		return a
	case h.refunded != nil:
		a.Stage = "finished"
		a.Bill = Bill{"yes", "The payment went back to VA on " + h.refunded.On + "."}
		if h.refunded.On > Add(h.paid.On, 30) {
			a.Bill = Bill{"never", "The payment went back to VA on " + h.refunded.On + ", more than 30 days after it came. The veteran's debt had ended."}
		}
		return a
	case h.asked != nil:
		a.Stage = "wait"
		a.Bill = Bill{"no", "VA has the claim."}
		task("answer_va", Add(h.asked.On, 30), "38 CFR 17.1004(e)", "Send VA what it asked for%s. After the 30 days it counts the claim as given up. More time has to be asked for in writing before that.", prefixed(": ", strings.TrimSuffix(h.asked.Text, ".")))
		return a
	case h.review != nil:
		a.Stage = "review"
		a.Bill = Bill{"no", "VA looks at its refusal again."}
		return a
	case h.refused != nil:
		a.Stage = "refused"
		a.Bill = Bill{"no", "VA refused, and nobody has decided yet whether to go on."}
		a.refusal(t, h, inTime, task)
		return a
	case h.claim != nil:
		a.Stage = "wait"
		a.Bill = Bill{"no", "VA has the claim."}
		if d := Add(h.claim.On, VAWaits); today >= d {
			task("chase", d, "", "Ask VA about the claim of %s: 877-881-7618. There is no answer yet.", h.claim.On)
		}
		return a
	}

	a.Stage = "open"
	switch {
	case len(alive) == 0:
		a.Stage = "none"
		a.Bill = Bill{"yes", "None of VA's ways fits this trip."}
		a.Tasks = slices.DeleteFunc(a.Tasks, func(t Task) bool { return t.Code != "tell_va" && t.Code != "ask_hospital" })
		return a
	case len(inTime) == 0:
		a.Bill = Bill{"ask", "VA might have paid, and nobody sent it a claim in time. A person has to decide."}
		task("decide_late", today, "", "Every last day has passed without a claim. Decide what becomes of this trip, and close it.")
		return a
	}
	a.Bill = Bill{"no", "VA may pay this trip."}
	soon := slices.MinFunc(inTime, func(x, y Way) int { return cmp.Compare(cmp.Or(x.LastDay, "9"), cmp.Or(y.LastDay, "9")) })
	find(inTime, soon.LastDay, task)
	if soon.LastDay == "" {
		a.Notes = append(a.Notes, "VA pays only after everybody else who may owe this trip has refused for good. The 90 days begin then.")
		return a
	}
	for _, p := range a.Papers {
		if !p.Have && p.Paper != "why_not_va" || !p.Have && t.Emergency {
			task("paper", soon.LastDay, "", "Missing for the claim: %s.", lower(p.Text))
		}
	}
	first := a.Order.First == "others" && slices.ContainsFunc(t.Payers, func(p Payer) bool { return p.State == "open" })
	if first {
		a.Notes = append(a.Notes, "The other insurance answers first. If it does not cover the trip, the claim goes to VA by "+soon.LastDay+".")
	} else {
		task("send_claim", soon.LastDay, soon.Source, "Send VA the claim. The first last day is for \"%s\": %s.", soon.Title, soon.Counted)
	}
	return a
}

// find asks for the facts that ways wait for, once each.
func find(ways []Way, by string, task func(code, by, source, f string, x ...any)) {
	var asked []string
	for _, w := range ways {
		for _, q := range w.Ask {
			if q == "va_decision" || slices.Contains(asked, q) { // VA itself tells that in time
				continue
			}
			asked = append(asked, q)
			task("find_out", by, "", "%s", Questions[q])
		}
	}
}

func lower(s string) string {
	if strings.HasPrefix(s, "VA") {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func prefixed(p, s string) string {
	if s == "" {
		return ""
	}
	return p + s
}

func paidBill(e *Event) Bill {
	switch e.Way {
	case Other:
		return Bill{"never", "VA paid. Its payment is payment in full (38 CFR 17.1005(a)(4), 17.1008)."}
	case Crisis:
		return Bill{"never", "VA paid care in a crisis. The veteran owes nothing (38 CFR 17.1230)."}
	}
	return Bill{"never", "VA paid. The veteran is not billed for the rest."}
}

// order says whether VA or the other insurance is billed first.
func order(t *Trip, alive []Way) Order {
	others := slices.DeleteFunc(slices.Clone(t.Payers), func(p Payer) bool { return p.State == "refused" })
	var names []string
	for _, p := range others {
		names = append(names, p.Name)
	}
	if len(alive) == 0 {
		return Order{}
	}
	for _, w := range alive {
		if w.Verdict == "fits" && w.Way != Other {
			return Order{"va", w.Title + ": VA pays, and the others do not. " + strings.Join(w.Why, " ")}
		}
	}
	if len(others) == 0 {
		return Order{"va", "There is no other insurance."}
	}
	if slices.ContainsFunc(alive, func(w Way) bool { return w.Way != Other }) {
		return Order{"ask", "It depends on the open questions whether VA or " + strings.Join(names, " and ") + " comes first."}
	}
	return Order{"others", strings.Join(names, " and ") + " comes first. VA pays here only what no other insurance covers."}
}

// refusal says what can be done after VA said no.
func (a *Answer) refusal(t *Trip, h history, inTime []Way, task func(code, by, source, f string, x ...any)) {
	r := h.refused
	end := years(r.On, 1)
	const src = "VA, Decision reviews and appeals for Veteran care"
	var again []string
	var left []Way
	for _, w := range inTime {
		if w.Way != r.Way {
			left = append(left, w)
			if w.LastDay != "" {
				again = append(again, fmt.Sprintf("\"%s\" until %s", w.Title, w.LastDay))
			}
		}
	}
	way := func() string {
		s := "New papers go with a supplemental claim (VA Form 20-0995)."
		if !h.higher && !h.board {
			s += " Without new papers, a higher-level review (20-0996)."
		}
		return s + " The Board of Veterans' Appeals takes VA Form 10182."
	}
	switch r.Why {
	case "papers":
		task("review", end, src, "VA refused for missing papers. Send them with a supplemental claim (VA Form 20-0995).")
	case "no_hospital":
		task("review", end, src, "VA has nothing from the hospital. Ask the hospital to send VA its claim, or for proof that another insurance paid it, then ask VA again. %s", way())
	case "late":
		task("review", end, src, "VA says the claim came late. Look at the day it was sent and the way VA used. %s", way())
	case "other_cover":
		task("review", end, src, "VA says another insurance has to pay. Bill it, or send VA its refusal. %s", way())
	default:
		task("review", end, src, "Decide whether the refusal is right (%s). %s", lower(Reasons[r.Why]), way())
	}
	if len(again) > 0 {
		a.Notes = append(a.Notes, "Still in time: "+strings.Join(again, "; ")+".")
	}
	if len(left) > 0 {
		find(left, slices.MinFunc(left, func(x, y Way) int { return cmp.Compare(cmp.Or(x.LastDay, "9"), cmp.Or(y.LastDay, "9")) }).LastDay, task)
	}
}

// Notice is what to tell VA of an emergency, ready to read out or type in. The veteran's
// Social Security number is not kept here; VA takes its own number or the last four digits.
func Notice(t *Trip, v *Veteran) string {
	var b strings.Builder
	line := func(k, x string) {
		if x != "" {
			fmt.Fprintf(&b, "%s: %s\n", k, x)
		} else {
			fmt.Fprintf(&b, "%s: NOT KNOWN, ask\n", k)
		}
	}
	line("Veteran", strings.TrimSuffix(t.LastName+", "+t.FirstName, ", "))
	line("Born", t.BirthDate)
	line("Sex", map[string]string{"F": "female", "M": "male"}[t.Sex])
	n := cmp.Or(t.VANumber, v.VANumber)
	if n == "" {
		n = "ask the veteran or the hospital, or give the last 4 digits of the Social Security number"
	}
	line("VA number", n)
	line("Taken to", strings.Join(slices.DeleteFunc([]string{t.To.Name, t.To.Street, strings.TrimSpace(t.To.City + " " + t.To.State + " " + t.To.ZIP)}, func(s string) bool { return s == "" }), ", "))
	line("NPI of the hospital", t.To.NPI)
	line("Phone of the hospital", t.To.Phone)
	line("Care began", t.at().Format("2006-01-02 15:04 -07:00")+" (ambulance pickup)")
	line("Reason", t.Reason)
	b.WriteString("We are the ambulance service and tell VA for the veteran. Please give us your number for this report.\n")
	return b.String()
}

// Statement is the signed paper VA wants with an ambulance claim under 38 U.S.C. 1725
// (38 CFR 17.1004(c)). What nobody knows stays a gap.
func Statement(t *Trip) string {
	gap := func(s string) string { return cmp.Or(s, "[NOT KNOWN: fill in]") }
	end := func(s string) string { return strings.TrimSuffix(s, ".") }
	place := func(p Place) string {
		return gap(strings.Join(slices.DeleteFunc([]string{p.Name, p.Street, strings.TrimSpace(p.City + ", " + p.State + " " + p.ZIP)}, func(s string) bool { return strings.Trim(s, ", ") == "" }), ", "))
	}
	s := fmt.Sprintf("To the Department of Veterans Affairs\n\nWe ask for payment of an ambulance trip, number %s.\n\nPatient: %s %s, born %s\nDay: %s\nFrom: %s\nTo: %s\nCharge: %s\n\nWho asked for the ambulance: %s\nWhy it was needed: %s\n",
		t.TripID, t.FirstName, t.LastName, gap(t.BirthDate), t.Day(), place(t.From), place(t.To), Dollars(t.ChargeCents), end(gap(t.RequestedBy)), end(gap(t.Reason)))
	if t.To.Kind != "va" {
		s += "Why it did not go to a VA hospital: " + end(gap(t.WhyNotVA)) + "\n"
	}
	return s + "\nThe trip report and an itemized bill are with this letter.\n\nSigned: ______________________   Date: ______________\n"
}
