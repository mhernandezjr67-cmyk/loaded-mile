// Package sums turns facts into numbers. Every number is a cell with a name, and every cell can list its trips.
package sums

import (
	"slices"
	"strings"

	"loadedmile/reports/facts"
)

type Day = facts.Day

// Filter picks what a report is about.
type Filter struct {
	AsOf  Day    `json:"as_of"`           // nothing that happened later is counted
	From  Day    `json:"from"`            // first and last day of service
	To    Day    `json:"to"`              //
	Payer string `json:"payer,omitempty"` // the first payer; "none" for trips without insurance
	Level string `json:"level,omitempty"`
}

const NoPayer = "none"

// First is the payer that comes first, as the books know it today.
func First(t *facts.Trip) string {
	if len(t.Payers) == 0 {
		return NoPayer
	}
	return t.Payers[0]
}

func (f Filter) takes(t *facts.Trip) bool {
	return t.Service != facts.None && t.Service >= f.From && t.Service <= f.To && t.Service <= f.AsOf && (f.Payer == "" || First(t) == f.Payer) && (f.Level == "" || t.Level == f.Level)
}

// Ages are the groups for open money, by days since the trip.
var Ages = []string{"0-30", "31-60", "61-90", "91-120", "121+"}

func age(days int) string {
	switch {
	case days <= 30:
		return Ages[0]
	case days <= 60:
		return Ages[1]
	case days <= 90:
		return Ages[2]
	case days <= 120:
		return Ages[3]
	}
	return Ages[4]
}

// Window is how long after a trip its money is looked at when two months are compared. Without the same window for both,
// a new month would always look worse than an old one.
const Window = 60

// state is what a trip looked like on one day.
type state struct {
	owed   int64
	closed bool
	where  string // payer:MCR, patient, bank or us; empty when nothing is owed
}

func at(t *facts.Trip, d Day) (s state) {
	for _, m := range t.Money {
		if m.Day <= d {
			s.owed += m.Cents
		}
	}
	s.closed = t.Closed != facts.None && t.Closed <= d
	for _, x := range t.Reopened {
		if x.From <= d && d < x.To {
			s.closed = true
		}
	}
	if s.owed == 0 {
		return
	}
	s.where = "us"
	if t.Billed != facts.None && t.Billed <= d {
		s.where = "patient"
	}
	for _, c := range t.Claims {
		sent := c.Sent
		if c.Crossed { // nobody sent it: it went on with the first payer's answer
			for _, x := range t.Answers {
				if len(t.Payers) > 0 && x.Payer == t.Payers[0] && (sent == facts.None || x.Day < sent) {
					sent = x.Day
				}
			}
		}
		// A claim that was sent back stays with us until it is accepted, also under the same number.
		back := c.Refused != facts.None && c.Refused <= d && (c.Accepted == facts.None || c.Accepted > d || c.Accepted < c.Refused)
		if sent == facts.None || sent > d || c.Withdrawn != facts.None && c.Withdrawn <= d || back {
			continue
		}
		if silent(t, c.Payer, sent, d) {
			s.where = "payer:" + c.Payer
		}
	}
	for _, x := range t.Appeals {
		if x.Day <= d && x.Payer != "" && silent(t, x.Payer, x.Day, d) {
			s.where = "payer:" + x.Payer
		}
	}
	if s.where == "us" { // the payer said that it paid, and the next bill waits for that money
		for _, x := range t.Answers {
			if x.Day <= d && x.Paid > 0 && !x.Undone && (x.Banked == facts.None || x.Banked > d) {
				s.where = "bank"
			}
		}
	}
	return
}

// silent says whether a payer has said nothing since a day.
func silent(t *facts.Trip, payer string, since, d Day) bool {
	return !slices.ContainsFunc(t.Answers, func(x facts.Answer) bool { return x.Payer == payer && x.Day >= since && x.Day <= d })
}

// rode says whether the patient was carried, as far as was known on a day. Until a trip is closed as "no ride", it counts.
func rode(t *facts.Trip, d Day) bool { return !t.NoRide || t.Closed > d }

// first gives a payer's first answer up to a day.
func first(t *facts.Trip, payer string, d Day) *facts.Answer {
	for i := range t.Answers {
		if x := &t.Answers[i]; x.Payer == payer && x.Day <= d && !x.Undone {
			return x
		}
	}
	return nil
}

// Walk goes through all trips and names what each one adds to which cell.
func Walk(a *facts.Agency, f Filter, add func(cell string, t *facts.Trip, cents int64)) {
	for i := range a.Trips {
		t := &a.Trips[i]
		if !f.takes(t) {
			continue
		}
		month := t.Service.Month()
		ride := rode(t, f.AsOf)
		if !ride {
			add("no_ride", t, 0)
		} else {
			add("rides", t, 0)
			add("month/"+month+"/rides", t, 0)
		}

		// Money by the month it was booked, and by the month of the trip.
		sums := map[string]int64{}
		var paid, soon int64
		for _, m := range t.Money {
			if m.Day > f.AsOf {
				continue
			}
			sums[m.Kind] += m.Cents
			add("booked/"+m.Day.Month()+"/"+m.Kind, t, m.Cents)
			if m.Kind == facts.Payer {
				add("paid_by/"+m.Payer, t, -m.Cents)
			}
			if m.Kind == facts.Payer || m.Kind == facts.Patient {
				paid -= m.Cents
				if m.Day <= t.Service+Window {
					soon -= m.Cents
				}
			}
		}
		for _, k := range []string{facts.Charge, facts.Payer, facts.Patient, facts.Contractual, facts.WrittenOff, facts.Collections} {
			if v, ok := sums[k]; ok {
				add("month/"+month+"/"+k, t, v)
				add("total/"+k, t, v)
			}
		}
		s := at(t, f.AsOf)
		if s.owed > 0 {
			add("month/"+month+"/open", t, s.owed)
			add("open", t, s.owed)
			add("open/"+s.where, t, s.owed)
			add("open/"+s.where+"/"+age(int(f.AsOf-t.Service)), t, s.owed)
			add("age/"+age(int(f.AsOf-t.Service)), t, s.owed)
		} else if s.owed < 0 {
			add("credit", t, s.owed)
			add("month/"+month+"/credit", t, s.owed)
		}
		if t.Charged != facts.None && t.Charged <= f.AsOf {
			if s.closed {
				add("month/"+month+"/finished", t, paid)
			}
			// The last 90 days of charges, for the days that are open.
			if t.Charged > f.AsOf-90 {
				add("charged_90", t, sums[facts.Charge])
			}
		}

		if ride && !s.closed && t.Service+1 < f.AsOf {
			switch {
			case t.Chart == facts.None || t.Chart > f.AsOf:
				add("waits/chart", t, 0)
			case t.Charged == facts.None || t.Charged > f.AsOf:
				add("waits/charge", t, 0)
			case s.where == "us":
				add("waits/us", t, s.owed)
			}
		}
		for _, q := range t.Questions {
			if q.Opened <= f.AsOf && (q.Closed == facts.None || q.Closed > f.AsOf) {
				add("asked/"+q.Code, t, max(s.owed, 0))
			}
		}

		// Claims: did the first one get through, and was the first answer a payment?
		if p := First(t); p != NoPayer && len(t.Claims) > 0 {
			c := t.Claims[0]
			if c.Cover == 0 && c.Sent != facts.None && c.Sent <= f.AsOf {
				add("sent", t, 0)
				add("sent/"+p, t, 0)
				back := c.Refused != facts.None && c.Refused <= f.AsOf
				x := first(t, p, f.AsOf)
				if back {
					add("sent_back", t, 0)
					add("sent_back/"+p, t, 0)
				}
				if back || x != nil {
					add("decided", t, 0)
					add("decided/"+p, t, 0)
					if !back && !x.Denied {
						add("first_time", t, 0)
						add("first_time/"+p, t, 0)
					}
				}
			}
		}
		// What payers say they paid, and the bank has not seen.
		for _, x := range t.Answers {
			if x.Day <= f.AsOf && x.Paid > 0 && !x.Undone && (x.Banked == facts.None || x.Banked > f.AsOf) {
				add("announced", t, x.Paid)
				add("announced/"+x.Payer, t, x.Paid)
			}
		}
		// Denials: every payer's first answer.
		seen := map[string]bool{}
		for _, x := range t.Answers {
			if x.Day > f.AsOf || x.Undone || seen[x.Payer] {
				continue
			}
			seen[x.Payer] = true
			add("answered", t, 0)
			add("answered/"+x.Payer, t, 0)
			if !x.Denied {
				continue
			}
			var open int64 // what was owed when the payer said no
			for _, m := range t.Money {
				if m.Day <= x.Day {
					open += m.Cents
				}
			}
			add("denied", t, open)
			add("denied/"+x.Payer, t, open)
			for _, r := range x.Reasons {
				add("denied_for/"+r, t, open)
			}
			var won int64
			for _, m := range t.Money {
				if m.Kind == facts.Payer && m.Day >= x.Day && m.Day <= f.AsOf {
					won -= m.Cents
				}
			}
			switch {
			case won > 0:
				add("denied_then/paid", t, won)
			case s.closed || s.owed <= 0:
				add("denied_then/lost", t, 0)
			default:
				add("denied_then/open", t, s.owed)
			}
		}

		// What a trip brings, by payer and level, looked at for the same number of days.
		if ride && t.Level != "" && t.Service+Window <= f.AsOf {
			cell := "brings/" + month + "/" + First(t) + "/" + t.Level
			add(cell, t, soon)
			add("brings/"+month, t, soon)
		}
		// Papers that were missing, by who was on the crew.
		if ride && t.Chart != facts.None && t.Chart <= f.AsOf {
			missing := slices.ContainsFunc(t.Papers, func(p facts.Asked) bool { return p.Day <= f.AsOf })
			add("charts", t, 0)
			if missing {
				add("charts_missing", t, 0)
			}
			for _, c := range t.Crew {
				add("crew/"+c, t, 0)
				if missing {
					add("crew_missing/"+c, t, 0)
				}
			}
		}
	}
}

// Cell is one number: how many trips, and how many cents.
type Cell struct {
	Trips int
	Cents int64
}

type Cells map[string]Cell

func Count(a *facts.Agency, f Filter) Cells {
	out := Cells{}
	last := map[string]*facts.Trip{}
	Walk(a, f, func(cell string, t *facts.Trip, cents int64) {
		c := out[cell]
		if last[cell] != t { // a trip counts once in a cell, also when it adds money twice
			c.Trips++
			last[cell] = t
		}
		c.Cents += cents
		out[cell] = c
	})
	return out
}

// Behind is one trip behind a number.
type Behind struct {
	TripID  string `json:"trip_id"`
	Service Day    `json:"service_date"`
	Payer   string `json:"payer"`
	Level   string `json:"level"`
	Cents   int64  `json:"cents"`
	Owed    int64  `json:"owed_cents"`
	Where   string `json:"where"`
}

// Trips lists what is behind a cell.
func Trips(a *facts.Agency, f Filter, cell string) []Behind {
	out := []Behind{}
	var last *facts.Trip
	Walk(a, f, func(c string, t *facts.Trip, cents int64) {
		if c != cell {
			return
		}
		if last == t {
			out[len(out)-1].Cents += cents
			return
		}
		last = t
		s := at(t, f.AsOf)
		out = append(out, Behind{t.TripID, t.Service, a.Payer(strings.TrimPrefix(First(t), NoPayer)), t.Level, cents, s.owed, Where(a, s.where)})
	})
	return out
}

// Where says in words who has to act.
func Where(a *facts.Agency, w string) string {
	if id, ok := strings.CutPrefix(w, "payer:"); ok {
		return a.Payer(id)
	}
	return map[string]string{"patient": "The patient", "us": "The billing company", "bank": "The bank: a payer's money is on its way"}[w]
}

// Levels in words.
var Levels = map[string]string{"A0428": "BLS, planned", "A0429": "BLS, emergency", "A0426": "ALS, planned", "A0427": "ALS, emergency", "A0433": "ALS 2", "A0434": "Specialty care", "A0432": "Paramedic intercept"}

func Level(code string) string {
	if s := Levels[code]; s != "" {
		return s
	}
	if code == "" {
		return "Not charged yet"
	}
	return code
}
