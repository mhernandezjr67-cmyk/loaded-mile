// Package sample makes a made-up agency with two made-up years of people who came and went.
package sample

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"loadedmile/hiring/law"
	"loadedmile/hiring/server"
)

// Agency is the made-up agency's ID.
const Agency = "AGY-CEDAR"

var first = []string{"Avery", "Blake", "Cameron", "Dakota", "Elliot", "Frankie", "Greer", "Hollis", "Indigo", "Jamie", "Kendall", "Lane", "Marlow", "Noel", "Oakley", "Peyton", "Quinn", "Reese", "Sage", "Tatum"}
var last = []string{"Samplewood", "Testerman", "Mockingham", "Placeholt", "Demonte", "Draftley", "Trialsen", "Exampleby", "Fakewell", "Patternak"}

// Count says what was made.
type Count struct{ People, Here, Open int }

// Fill makes it. The same seed makes the same one.
func Fill(ctx context.Context, s *server.Server, seed uint64) (c Count, err error) {
	r := rand.New(rand.NewPCG(seed, 11))
	clock := s.Now
	defer func() { s.Now = clock }()
	now := clock().In(s.Zone)
	today := time.Date(now.Year(), now.Month(), now.Day(), 9, 30, 0, 0, s.Zone)
	const who = "HR-1"
	day := func(t time.Time) string { return t.Format(time.DateOnly) }
	set := func(t time.Time) { // the program's own clock follows the story, and never passes now
		if t.After(now) {
			t = now
		}
		s.Now = func() time.Time { return t }
	}
	if err := s.AddAgency(ctx, Agency, "Cedar Fork EMS (sample)", s.Zone.String()); err != nil {
		return c, err
	}
	g := server.First
	g.Own = []law.Own{{Title: "Order the uniform and the badge", Part: "first", Days: 0, Field: true, Since: "2020-01-01"}, {Title: "A day riding along with a supervisor", Part: "first", Days: 5, Field: true, Since: "2020-01-01"}}
	if err := s.SaveSettings(ctx, Agency, who, 0, g); err != nil {
		return c, err
	}
	var open [3]string
	for i, o := range []server.Opening{{Title: "Paramedics for the night shift", Job: "paramedic", Wanted: 2, Words: "Twelve hours, 19:00 to 07:00. Texas license, two years on an ambulance."}, {Title: "EMTs, also part time", Job: "emt", Wanted: 3, Words: "Day shifts, mostly planned rides."}, {Title: "Dispatcher", Job: "dispatcher", Wanted: 1}} {
		o.Since = day(today.AddDate(0, 0, -60+10*i))
		if open[i], err = s.SaveOpening(ctx, Agency, who, o); err != nil {
			return c, err
		}
	}
	n := 0
	name := func() string {
		n++
		return first[(n*7)%len(first)] + " " + last[(n*3+n/20)%len(last)]
	}
	mail := func(name string) string { return strings.ToLower(strings.ReplaceAll(name, " ", ".")) + "@example.com" }
	// put adds somebody and marks the steps that were due before their story stops.
	put := func(name, opening string, f law.Facts, m server.Form, leave func(law.Step) bool) error {
		applied, _ := time.ParseInLocation(time.DateOnly, f.Applied, s.Zone)
		set(applied.Add(10 * time.Hour))
		m.Phone, m.Email = fmt.Sprintf("555-01%02d", n%100), mail(name)
		id, err := s.Add(ctx, Agency, who, name, opening, law.Facts{Job: f.Job, Applied: f.Applied}, server.Form{Phone: m.Phone, Email: m.Email, Source: m.Source})
		if err != nil {
			return err
		}
		set(now)
		if err := s.Save(ctx, Agency, who, id, 0, name, opening, f, m); err != nil {
			return err
		}
		c.People++
		if law.Stage(f, day(today)) == "here" {
			c.Here++
		}
		for _, x := range law.Steps(f, g.Goals) {
			if x.Due == "" || x.Due > day(today) || leave != nil && leave(x) {
				if x.Due != "" {
					c.Open++
				}
				continue
			}
			due, _ := time.ParseInLocation(time.DateOnly, x.Due, s.Zone)
			on := due.AddDate(0, 0, -r.IntN(3))
			if f.Start != "" && x.Part == "first" && day(on) < f.Start {
				on = due
			}
			if day(on) < f.Applied {
				on = applied
			}
			if err := s.Did(ctx, Agency, who, id, x.ID, day(on), true, ""); err != nil {
				return err
			}
		}
		return nil
	}
	jobs := []string{"emt", "emt", "emt", "paramedic", "paramedic", "aemt", "driver", "dispatcher"}
	from := []string{"A friend who works here", "The college's job fair", "The website", "They came by", "A job board"}
	for d := today.AddDate(0, 0, -720); d.Before(today.AddDate(0, 0, -75)); d = d.AddDate(0, 0, 5+r.IntN(13)) {
		f := law.Facts{Job: jobs[r.IntN(len(jobs))], Applied: day(d)}
		m := server.Form{Source: from[r.IntN(len(from))]}
		switch k := r.IntN(10); {
		case k < 3:
			f.End, f.Ended, m.Reason = "not_hired", day(d.AddDate(0, 0, 4)), "No Texas certificate yet."
		case k < 5:
			f.Talked, f.Offered, f.End, f.Ended, m.Reason = day(d.AddDate(0, 0, 5)), day(d.AddDate(0, 0, 9)), "declined", day(d.AddDate(0, 0, 12)), "Took a job closer to home."
		default:
			start := d.AddDate(0, 0, 18+r.IntN(25))
			f.Talked, f.Offered, f.Start = day(d.AddDate(0, 0, 4)), day(d.AddDate(0, 0, 8)), day(start)
			m.Trainer, m.Offer = "Emery Testwood", "Full time, as in the pay table."
			if gone := start.AddDate(0, 0, 40+r.IntN(500)); r.IntN(2) == 0 && gone.Before(today.AddDate(0, 0, -35)) {
				f.Left, f.How, f.Payday, f.Insured = day(gone), "quit", day(gone.AddDate(0, 0, 9)), true
				m.Reason = "Moved away."
				if r.IntN(4) == 0 {
					f.How, m.Reason = "let_go", "Did not come to three shifts."
				}
			}
		}
		if err := put(name(), "", f, m, nil); err != nil {
			return c, err
		}
	}
	at := func(n int) string { return day(today.AddDate(0, 0, n)) }
	type story struct {
		opening int
		f       law.Facts
		m       server.Form
		leave   func(law.Step) bool
		note    string
	}
	late := func(ids ...string) func(law.Step) bool {
		return func(x law.Step) bool { return strings.Contains(strings.Join(ids, " ")+" ", x.ID+" ") }
	}
	for _, x := range []story{
		{0, law.Facts{Job: "paramedic", Applied: at(-3)}, server.Form{Source: from[0]}, late("answer"), ""},
		{0, law.Facts{Job: "paramedic", Applied: at(-9)}, server.Form{Source: from[4]}, late("answer"), ""},
		{1, law.Facts{Job: "emt", Applied: at(-2)}, server.Form{Source: from[1]}, late("answer"), ""},
		{2, law.Facts{Job: "dispatcher", Applied: at(-12), Talked: at(-4)}, server.Form{Source: from[2]}, late("decide"), "Six years in a 911 center. Can begin after two weeks' notice."},
		{1, law.Facts{Job: "emt", Applied: at(-21), Talked: at(-15), Offered: at(-6)}, server.Form{Source: from[3], Offer: "Part time, three days a week."}, late("permission", "answer"), ""},
		{0, law.Facts{Job: "paramedic", Applied: at(-30), Talked: at(-24), Offered: at(-14), Start: at(6)}, server.Form{Source: from[0], Offer: "Full time, nights.", Trainer: "Emery Testwood"}, nil, ""},
		{1, law.Facts{Job: "emt", Applied: at(-35), Talked: at(-28), Offered: at(-20), Start: at(-1)}, server.Form{Source: from[1], Offer: "Full time, days.", Trainer: "Jules Exampleton"}, late("i9_2", "mask", "hepatitis", "signins"), ""},
		{1, law.Facts{Job: "emt", Applied: at(-70), Talked: at(-62), Offered: at(-55), Start: at(-41)}, server.Form{Source: from[2], Offer: "Full time, days.", Trainer: "Jules Exampleton"}, late("talk"), ""},
		{0, law.Facts{Job: "paramedic", Applied: at(-400), Talked: at(-390), Offered: at(-380), Start: at(-365), Left: at(-3), How: "let_go", Insured: true, Withheld: true}, server.Form{Source: from[4], Reason: "Drove without a seat belt three times, after two written warnings."}, late("last_pay", "support", "plan", "things"), ""},
		{1, law.Facts{Job: "emt", Applied: at(-500), Offered: at(-490), Start: at(-470), Left: at(9), How: "quit", Payday: at(15)}, server.Form{Reason: "Goes to nursing school."}, nil, ""},
	} {
		if err := put(name(), open[x.opening], x.f, x.m, x.leave); err != nil {
			return c, err
		}
		if x.note != "" {
			l, err := s.People(ctx, Agency)
			if err != nil {
				return c, err
			}
			for _, p := range l["people"].([]server.Person) {
				if p.Facts == x.f {
					if _, err := s.Note(ctx, Agency, who, p.PersonID, x.note); err != nil {
						return c, err
					}
				}
			}
		}
	}
	return c, nil
}
