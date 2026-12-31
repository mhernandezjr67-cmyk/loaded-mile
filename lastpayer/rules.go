package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Ride is a ride nobody insures, as the books or a person tell it.
type Ride struct {
	AgencyID    string `json:"agency_id"`
	TripID      string `json:"trip_id"`
	PatientID   string `json:"patient_id,omitempty"`
	PatientName string `json:"patient_name"`
	BirthDate   string `json:"birth_date,omitempty"`
	Phone       string `json:"phone,omitempty"`
	ServiceDate string `json:"service_date"`
	ChargeCents int64  `json:"charge_cents"`
	Emergency   bool   `json:"emergency"`
	From        string `json:"from,omitempty"` // the kind of place, in the chart's words
	Reason      string `json:"reason,omitempty"`
	HomeCity    string `json:"home_city,omitempty"`
	Died        bool   `json:"died,omitempty"`
	Settled     bool   `json:"settled,omitempty"` // an insurance was found meanwhile, or nothing is owed any more
}

// Facts are what a person found out. A yes or no is left out while nobody knows.
type Facts struct {
	Pregnant  *bool  `json:"pregnant,omitempty"`
	Disabled  *bool  `json:"disabled,omitempty"`
	Parent    *bool  `json:"cares_for_child,omitempty"`
	CannotPay *bool  `json:"cannot_pay,omitempty"`
	Custody   string `json:"custody,omitempty"` // none, county_jail, city_police, state_prison or federal
	Detained  *bool  `json:"emergency_detention,omitempty"`
	Agreement *bool  `json:"detention_agreement,omitempty"`
	Crime     string `json:"crime,omitempty"` // none, assault, drunk_driver, hit_and_run or other
	Police    *bool  `json:"reported_to_police,omitempty"`
	County    string `json:"county,omitempty"`          // where the patient lives
	CountyOn  string `json:"county_known_on,omitempty"` // the day we learned that; the 72 hours run from it
}

// Step is something a person did with one of the payers.
type Step struct {
	Source string `json:"source"`
	Kind   string `json:"kind"`
	Date   string `json:"date"`
	Cents  int64  `json:"cents,omitempty"`
	Note   string `json:"note,omitempty"`
}

// County is what an agency knows of a county's program for people without money.
type County struct {
	Name     string `json:"county"`
	PaysEMS  string `json:"pays_ambulances"` // yes, no, or empty while nobody has asked
	District bool   `json:"hospital_district,omitempty"`
	Phone    string `json:"phone,omitempty"`
}

// Option is one payer and how it stands with it.
type Option struct {
	Source  string   `json:"source"`
	State   string   `json:"state"` // no, unlikely, ask, do, wait, granted, refused or late
	Why     string   `json:"why"`
	Do      string   `json:"do,omitempty"`
	LastDay string   `json:"last_day,omitempty"`
	Ask     []string `json:"ask,omitempty"` // names of the facts somebody has to find out
}

// sources in the order they are asked: whoever owes it by law comes first, and the
// two that pay only when nobody else does come last.
var sources = []string{"custody", "emergency_detention", "medicaid", "county", "crime_victims"}

var kinds = map[string][]string{
	"custody":             {"billed", "granted", "refused"},
	"emergency_detention": {"billed", "granted", "refused"},
	"medicaid":            {"applied", "granted", "refused"},
	"county":              {"phoned", "written", "granted", "refused"},
	"crime_victims":       {"applied", "billed", "granted", "refused"},
}

func day(s string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, s)
	return t, err == nil && t.Year() >= 2000 && t.Year() < 2100
}

func plus(s string, years, days int) string {
	t, _ := day(s)
	x := t.AddDate(years, 0, days)
	if years != 0 && days == 0 && x.Day() != t.Day() { // February 29
		x = x.AddDate(0, 0, -1)
	}
	return x.Format(time.DateOnly)
}

// monthEnd is the last day of the month n months after the day's own.
func monthEnd(s string, n int) string {
	t, _ := day(s)
	return time.Date(t.Year(), t.Month()+time.Month(n)+1, 0, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}

// applyBy is the last day on which an application for Medicaid still reaches back
// to the ride. An application made in 2026 reaches back three months before its
// own, and one made from January 1, 2027, two (Public Law 119-21, section 71112).
func applyBy(ride string) string {
	last := monthEnd(ride, 2)
	if old := min(monthEnd(ride, 3), "2026-12-31"); old > last {
		return old
	}
	return last
}

// workdays counts working days after a day. Holidays are counted as working days,
// so the answer is never too late.
func workdays(s string, n int) string {
	t, _ := day(s)
	for n > 0 {
		t = t.AddDate(0, 0, 1)
		if w := t.Weekday(); w != time.Saturday && w != time.Sunday {
			n--
		}
	}
	return t.Format(time.DateOnly)
}

// age is how old somebody was on a day, or -1.
func age(birth, on string) int {
	b, ok := day2(birth)
	o, ok2 := day(on)
	if !ok || !ok2 || o.Before(b) {
		return -1
	}
	n := o.Year() - b.Year()
	if o.Month() < b.Month() || o.Month() == b.Month() && o.Day() < b.Day() {
		n--
	}
	return n
}

func day2(s string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, s)
	return t, err == nil && t.Year() >= 1880
}

// The chart's own words can point to a payer. They only make somebody ask.
var (
	jailWords      = regexp.MustCompile(`(?i)\b(jail|prison|correctional|inmate|in custody|under arrest|detention (?:center|facility))\b`)
	detentionWords = regexp.MustCompile(`(?i)\b(emergency detention|mental health warrant|suicid\w*|psychiatric|behavioral)\b`)
	crimeWords     = regexp.MustCompile(`(?i)\b(assault\w*|stab\w*|gunshot|gsw|shot|beaten|robbed|robbery|rape\w*|strangl\w*|domestic|abuse[d]?|hit[- ]and[- ]run|drunk driver)\b`)
	crashWords     = regexp.MustCompile(`(?i)\b(mvc|mva|motor vehicle|car crash|collision|struck by)\b`)
)

func is(b *bool) bool  { return b != nil && *b }
func not(b *bool) bool { return b != nil && !*b }

// Judge says for each payer how it stands today.
func (r *Ride) Judge(f *Facts, steps []Step, counties []County, today string) []Option {
	var out []Option
	for _, s := range sources {
		o := Option{Source: s}
		switch s {
		case "custody":
			r.custody(f, &o)
		case "emergency_detention":
			r.detention(f, &o)
		case "medicaid":
			r.medicaid(f, &o, today)
		case "county":
			r.county(f, &o, steps, counties, today)
		case "crime_victims":
			r.crime(f, &o, steps, today)
		}
		r.steps(&o, steps, today)
		if !one(o.State, "do", "ask") {
			o.LastDay = "" // a day that is over must not lead the list
		}
		out = append(out, o)
	}
	return out
}

func last(steps []Step, source, kind string) *Step {
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i].Source == source && steps[i].Kind == kind {
			return &steps[i]
		}
	}
	return nil
}

// steps lays what people did over what the facts say.
func (r *Ride) steps(o *Option, steps []Step, today string) {
	yes, no := last(steps, o.Source, "granted"), last(steps, o.Source, "refused")
	if yes != nil && (no == nil || yes.Date >= no.Date) {
		o.State, o.LastDay, o.Ask = "granted", "", nil
		o.Why = "It said yes on " + yes.Date + "."
		o.Do = "Do not bill the patient for what it pays."
		switch o.Source {
		case "medicaid":
			o.Do = "Enter the insurance in the billing program today, with the day the state added it. Texas Medicaid wants the claim within 95 days of that day."
		case "crime_victims":
			o.Do = "What the fund pays is payment in full. The patient owes nothing more."
		}
		return
	}
	if no != nil {
		o.State, o.LastDay, o.Do, o.Ask = "refused", "", "", nil
		o.Why = "It said no on " + no.Date + ": " + no.Note
		return
	}
	var sent *Step
	switch o.Source {
	case "custody", "emergency_detention":
		sent = last(steps, o.Source, "billed")
	case "medicaid":
		sent = last(steps, o.Source, "applied")
	}
	if sent == nil {
		return
	}
	o.State, o.LastDay, o.Ask = "wait", "", nil
	o.Why = "It was asked on " + sent.Date + "."
	o.Do = "Wait for the answer, and hold the patient's bill."
	if o.Source == "medicaid" && sent.Date > applyBy(r.ServiceDate) {
		o.State, o.Do = "late", ""
		o.Why = fmt.Sprintf("The application is from %s, and the last one that reaches back to this ride was that of %s.", sent.Date, applyBy(r.ServiceDate))
	} else if n := between(sent.Date, today); n > 45 {
		o.State, o.Do = "do", fmt.Sprintf("Nothing was heard for %d days. Ask.", n)
	}
}

func between(a, b string) int {
	x, _ := day(a)
	y, _ := day(b)
	return int(y.Sub(x).Hours() / 24)
}

func (r *Ride) custody(f *Facts, o *Option) {
	switch f.Custody {
	case "county_jail":
		o.State = "do"
		o.Why = "A county pays for the care of the people in its jail or under its guard (Code of Criminal Procedure 104.002)."
		o.Do = "Send the bill to the sheriff's office of the county that held the patient. Ask for a purchase order or a contact when there is no agreement."
	case "state_prison":
		o.State, o.Why = "do", "The patient was a prisoner of the state."
		o.Do = "Send the bill to the Texas Department of Criminal Justice, and ask the unit which office pays for ambulances."
	case "federal":
		o.State, o.Why = "do", "The patient was held for the federal government."
		o.Do = "Ask the jail or the officer which federal agency held the patient, and send the bill there."
	case "city_police":
		o.State = "do"
		o.Why = "The patient was under arrest and not in the county's jail yet. The law names the county for people in its jail or under its guard; for others it is not settled."
		o.Do = "Ask the police department first, then the county."
	case "none":
		o.State, o.Why = "no", "The patient was not in custody."
	default:
		if w := jailWords.FindString(r.From + " " + r.Reason); w != "" {
			o.State, o.Ask = "ask", []string{"custody"}
			o.Why = "The chart says \"" + w + "\". A county pays for the people in its jail."
			o.Do = "Find out who held the patient on that day."
		} else {
			o.State, o.Why = "unlikely", "Nothing in the chart speaks of custody."
		}
	}
}

func (r *Ride) detention(f *Facts, o *Option) {
	switch {
	case is(f.Detained) && is(f.Agreement):
		o.State = "do"
		o.Why = "When an ambulance takes somebody for the police under emergency detention, their written agreement has to say who pays (Health and Safety Code 573.005)."
		o.Do = "Look in the agreement with the police department, and bill whom it names."
	case is(f.Detained):
		o.State = "do"
		o.Why = "The county where an emergency detention begins pays its costs, among them the ride to the mental health facility: up to $50 inside the county, and a reasonable price to another one (Health and Safety Code 571.018)."
		o.Do = "Ask the county for that. Without an agreement with the police, make one for the next time: it has to say who pays."
		if f.Agreement == nil {
			o.Ask = []string{"detention_agreement"}
		}
	case not(f.Detained):
		o.State, o.Why = "no", "It was no emergency detention."
	default:
		if w := detentionWords.FindString(r.Reason); w != "" {
			o.State, o.Ask = "ask", []string{"emergency_detention"}
			o.Why = "The chart says \"" + strings.ToLower(w) + "\"."
			o.Do = "Find out whether a peace officer had the patient taken under emergency detention. Then others pay."
		} else {
			o.State, o.Why = "unlikely", "Nothing in the chart speaks of an emergency detention."
		}
	}
}

func (r *Ride) medicaid(f *Facts, o *Option, today string) {
	by := applyBy(r.ServiceDate)
	if one(f.Custody, "county_jail", "state_prison", "federal") {
		o.State = "unlikely"
		o.Why = "Medicaid does not pay for people in jail or prison, except while they stay in a hospital."
		return
	}
	old := age(r.BirthDate, r.ServiceDate)
	why := ""
	switch {
	case old >= 0 && old < 19:
		why = "The patient was a child."
	case old >= 65:
		why = "The patient was 65 or older."
	case is(f.Pregnant):
		why = "The patient was pregnant."
	case is(f.Disabled):
		why = "The patient has a disability."
	case is(f.Parent):
		why = "The patient cares for a child."
	case not(f.Pregnant) && not(f.Disabled) && not(f.Parent):
		o.State = "no"
		o.Why = "Texas Medicaid takes children, pregnant women, people of 65 or with a disability, and some who care for a child. The patient is none of these."
		return
	default:
		o.State, o.LastDay = "ask", by
		o.Why = "Texas Medicaid can pay for a ride before the application."
		o.Do = "Ask the patient. When one answer is yes, the patient should apply."
		for _, x := range []struct {
			name string
			v    *bool
		}{{"pregnant", f.Pregnant}, {"disabled", f.Disabled}, {"cares_for_child", f.Parent}} {
			if x.v == nil {
				o.Ask = append(o.Ask, x.name)
			}
		}
		if today > by {
			o.State, o.Ask, o.Do = "late", nil, ""
			o.Why = "An application would have had to be made by " + by + "."
		}
		return
	}
	o.Why, o.LastDay, o.State = why, by, "do"
	reach := "two months"
	if by <= "2026-12-31" {
		reach = "three months"
	}
	o.Do = "Help the patient apply, and ask for the months before (Form H1113). It reaches back " + reach + " before the month of the application."
	if r.ServiceDate >= "2026-09-01" && r.ServiceDate < "2026-11-01" {
		o.Do += " From January 1, 2027 it is one month less, so this ride needs an application by " + by + "."
	}
	if r.Died {
		o.Do += " Somebody who acts for a patient who died can apply too."
	}
	if today > by {
		o.State, o.Do = "late", ""
		o.Why += " An application would have had to be made by " + by + "."
	}
}

func (r *Ride) county(f *Facts, o *Option, steps []Step, counties []County, today string) {
	const law = "A county, or the hospital district where there is one, cares for its residents without money (Health and Safety Code, chapter 61)."
	if !r.Emergency {
		o.State, o.Why = "unlikely", law+" Rides that are no emergency need its approval first."
		return
	}
	if not(f.CannotPay) {
		o.State, o.Why = "no", "The patient can pay."
		return
	}
	var c *County
	for i := range counties {
		if strings.EqualFold(counties[i].Name, f.County) && f.County != "" {
			c = &counties[i]
		}
	}
	if c != nil && c.PaysEMS == "no" {
		o.State, o.Why = "no", c.Name+" County does not pay for ambulances. The law leaves that to each county (61.0285)."
		return
	}
	if f.County == "" && today > plus(r.ServiceDate, 0, 30) {
		o.State, o.Why = "unlikely", "The county has to be called within 72 hours of knowing where the patient lives, and the ride was more than 30 days ago. If the county was learned only now, write it down, and the days are counted from there."
		return
	}
	if f.CannotPay == nil || f.County == "" {
		o.State, o.Why = "ask", law+" The least it takes is an income of 21 percent of the poverty level."
		o.Do = "Ask which county the patient lives in, and whether the patient has so little. From the day you know the county, 72 hours run."
		if f.CannotPay == nil {
			o.Ask = append(o.Ask, "cannot_pay")
		}
		if f.County == "" {
			o.Ask = append(o.Ask, "county")
		}
		return
	}
	who, whom := f.County+" County", ""
	if c != nil && c.District {
		who = "the hospital district of " + f.County + " County"
	}
	if c != nil && c.Phone != "" {
		whom = " (" + c.Phone + ")"
	}
	since := f.CountyOn
	phoneBy, letterBy := plus(since, 0, 3), workdays(since, 5)
	phoned, written := last(steps, "county", "phoned"), last(steps, "county", "written")
	missed := phoned != nil && phoned.Date > phoneBy || written != nil && written.Date > letterBy || phoned == nil && today > phoneBy || written == nil && today > letterBy
	switch {
	case missed:
		o.State = "late"
		o.Why = fmt.Sprintf("Whoever carries an emergency has to call within 72 hours of knowing the county (%s) and write by the fifth working day (%s). Without both, the county can not be billed (61.032).", phoneBy, letterBy)
	case phoned == nil:
		o.State, o.LastDay = "do", plus(since, 0, 2) // the 72 hours end by the hour, so a day earlier is safe
		o.Why = law
		o.Do = "Call " + who + whom + " and say that emergency services were given to its resident. Then write, by " + letterBy + "."
	case written == nil:
		o.State, o.LastDay = "do", letterBy
		o.Why = "The call was made on " + phoned.Date + "."
		o.Do = "Write to " + who + " too. The postmark counts."
	default:
		o.State = "wait"
		decide := plus(written.Date, 0, 14)
		o.Why = "It was called and written to."
		o.Do = "It has 14 days from the day it has the notice and all it needs. Hold the patient's bill."
		if today > plus(decide, 0, 5) {
			o.State = "do"
			o.Do = "The 14 days are over. When it had all it needed, silence means that the patient counts as eligible (61.032). Send the bill and say so."
		}
	}
	if o.State == "do" && (c == nil || c.PaysEMS == "") {
		o.Do += " Ask at once whether it pays for ambulances: the law leaves that to each county. Write the answer on the page Counties."
	}
}

func (r *Ride) crime(f *Facts, o *Option, steps []Step, today string) {
	by := plus(r.ServiceDate, 3, 0)
	switch f.Crime {
	case "none":
		o.State, o.Why = "no", "The patient was not the victim of a crime."
		return
	case "":
		text := r.Reason
		if w := crimeWords.FindString(text); w != "" {
			o.State, o.Ask, o.LastDay = "ask", []string{"crime"}, by
			o.Why = "The chart says \"" + strings.ToLower(w) + "\". The state has a fund for victims of a crime."
			o.Do = "Find out what happened."
		} else if w := crashWords.FindString(text); w != "" {
			o.State, o.Ask, o.LastDay = "ask", []string{"crime"}, by
			o.Why = "It was a crash. The fund for crime victims pays when the driver was drunk, drove away, or meant it."
			o.Do = "Look in the police report. First comes the insurance of the cars (the accidents part)."
		} else {
			o.State, o.Why = "unlikely", "Nothing in the chart speaks of a crime."
		}
		return
	}
	o.Why = "The state's fund for crime victims pays for ambulances, when nobody else does (Code of Criminal Procedure, chapter 56B)."
	applied, billed := last(steps, "crime_victims", "applied"), last(steps, "crime_victims", "billed")
	switch {
	case applied == nil && today > by && !child(r):
		o.State = "late"
		o.Why += " The victim had to apply by " + by + ". Only the Attorney General can still allow it, for a good reason."
	case applied == nil:
		o.State, o.LastDay = "do", by
		if not(f.Police) {
			o.Do = "The crime has to be reported to the police first, and soon. "
		} else if f.Police == nil {
			o.Ask = []string{"reported_to_police"}
			o.Do = "The crime has to be reported to the police. "
		}
		o.Do += "Give the patient the application of the Attorney General. The victim has to apply; we can not. It can be refused when the victim had a part in it or does not help the police."
		if child(r) {
			o.LastDay = ""
			o.Do += " For a child other days count: three years from when it was learned, and not after the 21st birthday."
		}
	case billed == nil && today > by:
		o.State = "late"
		o.Why += " The bill had to be there by " + by + ". A later one needs a good reason in writing."
	case billed == nil:
		o.State, o.LastDay = "do", by
		o.Do = "The victim applied on " + applied.Date + ". Send the bill with the papers to the fund, best through its portal, and what every insurance answered."
	default:
		o.State = "wait"
		o.Do = "Wait for the fund, and hold the patient's bill. What it pays is payment in full."
		if between(max(billed.Date, applied.Date), today) > 90 {
			o.State, o.Do = "do", "Nothing was heard for 90 days. Ask the fund: 800-983-9933."
		}
	}
}

func child(r *Ride) bool { n := age(r.BirthDate, r.ServiceDate); return n >= 0 && n < 18 }

func one(s string, of ...string) bool { return slices.Contains(of, s) }
