package rules

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// Packet is what was sent to the regional office. Its lines never change after that, but for a
// round of corrections, which replaces them.
type Packet struct {
	Number int    `json:"number"`
	Kind   string `json:"kind"` // whole, part, supplement
	From   string `json:"from"`
	Until  string `json:"until"`
	SentOn string `json:"sent_on"`
	Cents  int64  `json:"cents"`
	Lines  []Line `json:"lines"`
	SHA    string `json:"sha256"`
	News   []News `json:"news"`
}

// News is what the office or the state said about a packet.
type News struct {
	On    string `json:"on"`
	What  string `json:"what"` // returned, sent_again, approved, paid
	Cents int64  `json:"cents"`
	Text  string `json:"text"`
	By    string `json:"by"`
}

// Stand is where a packet is.
type Stand struct {
	Stage string `json:"stage"` // with_state, returned, approved, paid
	Next  string `json:"next"`
	By    string `json:"by"` // YYYY-MM-DD
	Round int    `json:"round"`
	Agree int64  `json:"approved_cents"`
	Paid  int64  `json:"paid_cents"`
}

// Stand says what comes next.
func (p *Packet) Stand() Stand {
	s := Stand{Stage: "with_state", Next: "The state looks at it within 30 days", By: plus(p.SentOn, reviewDays)}
	for _, n := range p.News {
		switch n.What {
		case "returned":
			s.Round++
			s.Stage, s.Next, s.By = "returned", "Correct it and send it again", plus(n.On, correctionDays)
			if s.Round == rounds {
				s.Next = "Correct it and send it again. This is the last round"
			}
		case "sent_again":
			s.Stage, s.Next, s.By = "with_state", "The state looks at it within 30 days", plus(n.On, reviewDays)
		case "approved":
			s.Agree = n.Cents
			s.Stage, s.Next, s.By = "approved", "The state pays the regional office within 45 days, and the office pays the agency", plus(n.On, payDays)
		case "paid":
			s.Paid += n.Cents
			if s.Paid >= s.Agree {
				s.Stage, s.Next, s.By = "paid", "", ""
			} else {
				s.Next = "The rest of " + Dollars(s.Agree-s.Paid) + " is still open"
			}
		}
	}
	return s
}

// Tell adds news and refuses what can not have happened.
func (p *Packet) Tell(n News, today string) error {
	if !isDay(n.On) || n.On > today || n.On < p.SentOn {
		return Refused("the day has to lie between the day it was sent and today")
	}
	if k := len(p.News); k > 0 && n.On < p.News[k-1].On {
		return Refused("something newer is already written down")
	}
	if err := words(4000, n.Text); err != nil {
		return err
	}
	s := p.Stand()
	ok := map[string][]string{"returned": {"with_state"}, "sent_again": {"returned"}, "approved": {"with_state", "returned"}, "paid": {"approved"}}[n.What]
	if !slices.Contains(ok, s.Stage) {
		return Refused("that does not fit to where the packet is")
	}
	if n.What == "returned" {
		if n.Text == "" {
			return Refused("write down what has to be corrected")
		}
		if s.Round >= rounds {
			return Refused("the state asks for corrections three times at most, and decides then")
		}
	}
	if (n.What == "approved" || n.What == "paid") && (n.Cents < 0 || n.Cents > p.Cents || n.What == "paid" && (n.Cents == 0 || s.Paid+n.Cents > s.Agree)) {
		return Refused("the amount is more than what was asked for or approved")
	}
	if n.What == "approved" && n.Cents < p.Cents && n.Text == "" {
		return Refused("write down what was left out, and why")
	}
	p.News = append(p.News, n)
	return nil
}

// Todo is something a person has to do.
type Todo struct {
	What string `json:"what"`
	By   string `json:"by,omitempty"`
	Late bool   `json:"late,omitempty"`
	Kind string `json:"kind"` // days, papers, packet, news, ask
}

// View is a mission as the page shows it.
type View struct {
	Stage   string           `json:"stage"` // planned, away, home, sent, done, off
	Called  string           `json:"called_on"`
	Home    string           `json:"home_on"` // when the last one was back
	Due     string           `json:"packet_due"`
	Ready   int64            `json:"ready_cents"`   // in no packet yet, and nothing is missing
	Waiting int64            `json:"waiting_cents"` // something is missing
	Asked   int64            `json:"asked_cents"`
	Agreed  int64            `json:"approved_cents"`
	Paid    int64            `json:"paid_cents"`
	Tabs    map[string]int64 `json:"tabs"` // everything, by tab
	Lines   []Line           `json:"lines"`
	Papers  []string         `json:"papers_missing"`
	Todo    []Todo           `json:"todo"`
	Stands  []Stand          `json:"stands"`
	Parts   []Part           `json:"parts"` // how it may be sent
}

// Part is a stretch of days for one packet.
type Part struct {
	From  string `json:"from"`
	Until string `json:"until"`
	Kind  string `json:"kind"`
	Cents int64  `json:"cents"`
}

// Left are the lines that are in no other packet.
func Left(lines []Line, packets []Packet, but int) []Line {
	in := map[string]bool{}
	for _, p := range packets {
		if p.Number != but {
			for _, l := range p.Lines {
				in[l.Key] = true
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(lines), func(l Line) bool { return in[l.Key] })
}

// Ready are the lines of these days that lack nothing.
func Ready(lines []Line, from, until string) []Line {
	return slices.DeleteFunc(slices.Clone(lines), func(l Line) bool {
		return len(l.Needs) > 0 || l.Cents == 0 || l.Day < from || l.Day > until
	})
}

// Sum adds up lines.
func Sum(l []Line) (n int64) {
	for _, x := range l {
		n += x.Cents
	}
	return n
}

// Look gives the whole picture of a mission.
func (b *Book) Look(packets []Packet, now time.Time) *View {
	m := &b.Mission
	today := b.Now(now)[:10]
	v := &View{Tabs: map[string]int64{}, Papers: []string{}, Todo: []Todo{}, Stands: []Stand{}, Parts: []Part{}}
	todo := func(kind, by, what string) {
		v.Todo = append(v.Todo, Todo{What: what, By: by, Late: by != "" && by < today, Kind: kind})
	}
	away := 0
	for _, p := range m.People {
		v.Called = earlier(v.Called, day(p.From))
		if p.Until == "" {
			away++
		} else {
			v.Home = later(v.Home, day(p.Until))
		}
	}
	if away > 0 {
		v.Home = ""
	}
	v.Lines = b.Lines(now)
	if v.Lines == nil {
		v.Lines = []Line{}
	}
	for _, l := range v.Lines {
		v.Tabs[l.Tab] += l.Cents
	}
	left := Left(v.Lines, packets, 0)
	for _, l := range left {
		if len(l.Needs) > 0 {
			v.Waiting += l.Cents
		} else {
			v.Ready += l.Cents
		}
	}
	for _, p := range packets {
		s := p.Stand()
		v.Stands = append(v.Stands, s)
		v.Asked += p.Cents
		v.Agreed += s.Agree
		v.Paid += s.Paid
	}
	paper := func(bad bool, s string) {
		if bad {
			v.Papers = append(v.Papers, s)
		}
	}
	paper(m.SMA == "", "The number of the State Mission Assignment")
	paper(m.SMAFile == "", "The State Mission Assignment itself (form 213)")
	paper(m.Tasking == "", "The mission tasking")
	paper(m.From == "", "The first day of the assignment")
	paper(m.Office.Name == "", "The regional office the packet goes to")
	paper(b.Settings.Name == "" || b.Settings.Address == "" || b.Settings.Contact == "", "The agency's name, address and contact")
	hired := slices.ContainsFunc(m.People, func(p Person) bool { return p.Pay == "hourly" || p.Pay == "salary" })
	paper(hired && b.Settings.PolicyFile == "", "The agency's written pay policy")

	switch {
	case m.Off != "":
		v.Stage = "off"
		return v
	case len(m.People) == 0 || v.Called > today:
		v.Stage = "planned"
	case away > 0:
		v.Stage = "away"
	case len(packets) == 0:
		v.Stage = "home"
	default:
		v.Stage = "sent"
		if !slices.ContainsFunc(v.Stands, func(s Stand) bool { return s.Stage != "paid" }) {
			v.Stage = "done"
		}
	}
	if v.Home != "" {
		v.Due = plus(v.Home, packetDays)
	}
	if len(m.People) > 0 && m.SMA == "" {
		todo("ask", v.Called, "Get the number of the State Mission Assignment. Without an assignment the state pays nothing")
	}
	if len(m.People) > 0 && m.Patients == "" {
		todo("ask", "", "Ask the regional office whether patients carried on this mission may be billed. Until then bill none of them")
	}
	for i := range m.People {
		p := &m.People[i]
		n, first := 0, ""
		for _, t := range b.Days(p, now) {
			if t.Day < today && t.Signed == nil && (t.Min > 0 || t.Changed) || t.Day < today && t.Min == 0 && t.Outside == 0 && len(t.Acts) == 0 && t.Day >= day(p.From) {
				if n++; first == "" {
					first = t.Day
				}
			}
		}
		if n > 0 {
			s := "days are"
			if n == 1 {
				s = "day is"
			}
			todo("days", plus(first, 1), fmt.Sprintf("%s: %d %s not signed or empty, the first is %s", p.Name, n, s, Short(first)))
		}
		if p.Until != "" {
			lost := map[string]bool{}
			for _, l := range v.Lines {
				if l.Tab == "labor" && l.Person == p.ID && slices.Contains(l.Needs, "No pay stub covers this day") {
					lost[l.Day] = true
				}
			}
			if len(lost) > 0 {
				todo("papers", v.Due, "Add the pay stubs of "+p.Name)
			}
		}
	}
	if m.From != "" {
		for _, p := range m.People {
			if day(p.From) < day(m.From) {
				todo("ask", "", p.Name+" left before the assignment began. The state does not pay for that time")
			}
			if m.Until != "" && p.Until > m.Until {
				todo("ask", "", p.Name+" came home after the assignment ended. Ask for a longer one, or that time is not paid")
			}
		}
	}
	if n := days(v.Called, cmp.Or(v.Home, today)) + 1; v.Called != "" && away == 0 && n > 0 {
		from, until := v.Called, v.Home
		for _, l := range left { // backfill and repairs may lie outside of the days away
			if l.Day != "" {
				from, until = min(from, l.Day), max(until, l.Day)
			}
		}
		kind := "whole"
		if len(packets) > 0 {
			kind = "supplement"
		}
		if c := Sum(Ready(left, from, until)); c > 0 {
			v.Parts = append(v.Parts, Part{from, until, kind, c})
		}
		if n > splitAfter && len(packets) == 0 {
			for a := from; a <= until; a = plus(a, splitAfter) {
				z := min(plus(a, splitAfter-1), until)
				v.Parts = append(v.Parts, Part{a, z, "part", Sum(Ready(left, a, z))})
			}
		}
	}
	if v.Home != "" && len(packets) == 0 {
		own := plus(v.Home, oursDays)
		todo("packet", own, fmt.Sprintf("Send the packet to %s. The state's last day is %s, and the office has to check it before", cmp.Or(m.Office.Name, "the regional office"), Short(v.Due)))
	}
	for i, s := range v.Stands {
		if s.Next != "" {
			todo("news", s.By, fmt.Sprintf("Packet %d: %s", packets[i].Number, s.Next))
		}
	}
	if v.Stage == "sent" && v.Ready > 0 {
		todo("packet", "", fmt.Sprintf("%s is in no packet yet. Ask the office whether it takes a supplement", Dollars(v.Ready)))
	}
	slices.SortStableFunc(v.Todo, func(a, b Todo) int {
		return cmp.Compare(cmp.Or(a.By, "9999"), cmp.Or(b.By, "9999"))
	})
	return v
}

// Rest gives the moment a person may go again: 24 hours after a mission of less than 14 days,
// and 48 after one of 14 to 21 (EMTF ambulance strike team guideline, April 2025).
func Rest(p *Person) (string, bool) {
	z, err := time.Parse(Moment, p.Until)
	if err != nil {
		return "", false
	}
	h := 24
	if days(day(p.From), day(p.Until))+1 >= 14 {
		h = 48
	}
	return z.Add(time.Duration(h) * time.Hour).Format(Moment), true
}
