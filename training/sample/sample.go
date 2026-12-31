// Package sample makes a made-up agency: people, two years of classes, cards that are about
// to run out, and one that already has.
package sample

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"loadedmile/training/need"
	"loadedmile/training/server"
)

// Agency is the made-up agency's ID.
const Agency = "AGY-CEDAR"

type person struct {
	id, name, level string
	way             string
}

var people = []person{
	{"CRW-CEDAR-01", "Emery Testwood", "paramedic", "education"}, {"CRW-CEDAR-02", "Casey Placeholder", "emt", "education"},
	{"CRW-CEDAR-03", "Jules Exampleton", "paramedic", "registry"}, {"CRW-CEDAR-04", "Finley Draft", "emt", "education"},
	{"CRW-CEDAR-05", "Harper Trial", "paramedic", "education"}, {"CRW-CEDAR-06", "Kai Pattern", "aemt", "education"},
	{"CRW-CEDAR-07", "Devon Mockup", "paramedic", "registry"}, {"CRW-CEDAR-08", "Gray Demo", "emt", "education"},
	{"CRW-CEDAR-09", "Indigo Specimen", "paramedic", "education"}, {"CRW-CEDAR-10", "Lane Model", "emt", "education"},
	{"CRW-CEDAR-11", "Blair Example", "emt", "exam"}, {"CRW-CEDAR-12", "Avery Sample", "paramedic", "education"},
	{"CRW-CEDAR-13", "Quinn Standin", "driver", "education"}, {"CRW-CEDAR-14", "Rowan Standby", "emt", "education"},
}

// Count says what was made.
type Count struct{ People, Papers, Classes, Shifts int }

type topic struct {
	title string
	areas map[string]int
	kinds []string
}

var topics = []topic{
	{"Bloodborne pathogens and hazardous materials", map[string]int{"preparatory": 100, "operations": 50}, []string{"bloodborne", "hazmat"}},
	{"Airway management and ventilation", map[string]int{"airway": 200}, nil},
	{"Cardiac arrest and stroke", map[string]int{"medical": 300, "assessment": 50}, nil},
	{"Bleeding control and trauma triage", map[string]int{"trauma": 200}, nil},
	{"Children: assessment and breathing trouble", map[string]int{"pediatric": 200, "assessment": 50}, nil},
	{"Older patients, births and disabilities", map[string]int{"special": 200}, nil},
	{"Diabetes, overdose and sepsis", map[string]int{"medical": 350}, nil},
	{"Patient privacy, year review", map[string]int{"preparatory": 50}, []string{"privacy"}},
	{"Medication safety", map[string]int{"preparatory": 100, "medical": 100}, nil},
}

// Fill makes the agency as it stands now. The same seed makes the same one.
func Fill(ctx context.Context, s *server.Server, seed uint64) (c Count, err error) {
	r := rand.New(rand.NewPCG(seed, 7))
	real := s.Now
	defer func() { s.Now = real }()
	now := real().In(s.Zone)
	today := need.Day(now.Format(time.DateOnly))
	const who = "HR-1"
	at := func(d need.Day) { // the clock as it was on that day
		t, _ := time.ParseInLocation(time.DateOnly, string(d), s.Zone)
		s.Now = func() time.Time { return t.Add(15 * time.Hour) }
	}
	if err := s.AddAgency(ctx, Agency, "Cedar Fork EMS (sample)", s.Zone.String()); err != nil {
		return c, err
	}
	months := map[string]int{}
	for _, k := range server.Usual() {
		months[k.ID] = k.Months
	}
	add := func(staff, kind string, to need.Day, number string, checked bool) error {
		p := server.Paper{Paper: need.Paper{KindID: kind, To: to, Number: number}}
		if checked {
			p.Checked = need.Day(s.Now().In(s.Zone).Format(time.DateOnly))
		}
		_, err := s.NewPaper(ctx, Agency, who, staff, p)
		c.Papers++
		return err
	}
	begun := today.Add(-1100)
	at(begun)
	for i, p := range people {
		hired := begun.Add(-r.IntN(2000))
		if i == 13 {
			hired = today.Add(-6) // the newest
		}
		in := server.Person{StaffID: p.id, Name: p.name, Level: p.level, Hired: hired, Active: true, Way: p.way}
		if _, err := s.SavePerson(ctx, Agency, who, in); err != nil {
			return c, err
		}
		c.People++
	}
	at(today.Add(-40))
	for i, p := range people {
		// The state's certificate: one has ended, one ends in five weeks, one in three months.
		left := []int{430, 36, 700, -3, 95, 610, 1200, 260, 900, 340, 75, 1010, 0, 1380}[i]
		if p.level != "driver" {
			if err := add(p.id, "state", today.Add(left), fmt.Sprintf("SMP%06d", 100200+i*37), i != 9); err != nil {
				return c, err
			}
		}
		if p.way == "registry" {
			if err := add(p.id, "registry", today.Add([]int{0, 0, 455, 0, 0, 0, 90}[i]), fmt.Sprintf("M%07d", 5000100+i), true); err != nil {
				return c, err
			}
		}
		for _, k := range []struct {
			id    string
			spare int
		}{{"license", 900}, {"cpr", 620}, {"clearance", 300}} {
			d := 25 + r.IntN(k.spare)
			switch {
			case k.id == "cpr" && i == 7:
				d = 11
			case k.id == "cpr" && i == 0:
				d = 34
			case k.id == "clearance" && i == 5:
				d = 9
			case i == 13 && k.id == "clearance":
				d = 359
			}
			if err := add(p.id, k.id, today.Add(d), "", true); err != nil {
				return c, err
			}
		}
		if p.level == "paramedic" {
			for _, k := range []string{"acls", "pals"} {
				if err := add(p.id, k, today.Add(40+r.IntN(600)), "", false); err != nil {
					return c, err
				}
			}
		}
		if i < 12 {
			if err := add(p.id, "driving", today.Add(30+r.IntN(650)), "", false); err != nil {
				return c, err
			}
			if err := add(p.id, "mask", today.Add(15+r.IntN(340)), "", false); err != nil {
				return c, err
			}
			v := server.Paper{Paper: need.Paper{KindID: "hepatitis", From: today.Add(-900 + i), Declined: i == 9}}
			if _, err := s.NewPaper(ctx, Agency, who, p.id, v); err != nil {
				return c, err
			}
			c.Papers++
		}
	}
	// A class about every five weeks for three years.
	for n, d := 0, begun.Add(20); d < today; n, d = n+1, d.Add(35) {
		at(d)
		t := topics[n%len(topics)]
		var invited, came []string
		for i, p := range people[:13] {
			invited = append(invited, p.id)
			if i == 1 && n%3 != 0 || i == 4 && n%6 == 5 || r.Float64() < .12 {
				continue // the second one seldom comes
			}
			came = append(came, p.id)
		}
		id, err := s.SaveClass(ctx, Agency, who, server.Class{Title: t.title, On: d, Starts: "09:00", Lasts: 240, Place: "Station 1", Teacher: "Sam Trainer", Approval: "TX-SMP-600", Kinds: t.kinds, Areas: t.areas, Invited: invited})
		if err != nil {
			return c, err
		}
		if _, err := s.Hold(ctx, Agency, who, id, came); err != nil {
			return c, err
		}
		c.Classes++
	}
	// Someone passed the test on the state's rules in time, and someone else has not.
	at(today.Add(-20))
	for _, i := range []int{3, 4} {
		if _, err := s.NewPaper(ctx, Agency, who, people[i].id, server.Paper{Paper: need.Paper{KindID: "law", From: today.Add(-20)}}); err != nil {
			return c, err
		}
		c.Papers++
	}
	s.Now = real
	if _, err := s.SaveClass(ctx, Agency, who, server.Class{Title: "CPR renewal", On: today.Add(8), Starts: "18:00", Lasts: 180, Place: "Station 1", Teacher: "Sam Trainer", Kinds: []string{"cpr"}, Areas: map[string]int{}, Invited: []string{people[7].id, people[0].id}}); err != nil {
		return c, err
	}
	c.Classes++
	for i := -70; i <= 21; i++ {
		d := today.Add(i)
		t, _ := time.ParseInLocation(time.DateOnly, string(d), s.Zone)
		k := ((i%3 + 3) % 3) * 2
		units := []server.Unit{
			{ShiftID: fmt.Sprintf("SHF-L%03d", i+70), Vehicle: "Cedar 1", Date: string(d), Start: t.Add(7 * time.Hour), End: t.Add(31 * time.Hour), Status: "ready", Crew: crew(k, k+1)},
			{ShiftID: fmt.Sprintf("SHF-D%03d", i+70), Vehicle: "Cedar 2", Date: string(d), Start: t.Add(7 * time.Hour), End: t.Add(19 * time.Hour), Status: "ready", Crew: crew(6+k, 7+k)},
		}
		if err := s.TakeShifts(ctx, Agency, string(d), units); err != nil {
			return c, err
		}
		c.Shifts += 2
	}
	return c, nil
}

func crew(l ...int) (out []server.Member) {
	for _, i := range l {
		p := people[i]
		out = append(out, server.Member{StaffID: p.id, Name: p.name, Cert: map[string]string{"paramedic": "PARAMEDIC", "driver": "DRIVER"}[p.level]})
		if out[len(out)-1].Cert == "" {
			out[len(out)-1].Cert = "EMT"
		}
	}
	return out
}
