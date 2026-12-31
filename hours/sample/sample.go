// Package sample makes a made-up agency by sending the program what dispatch and the
// crews' phones would send, mistakes included.
package sample

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"loadedmile/hours/pay"
	"loadedmile/hours/server"
)

// Agency is the made-up agency's ID.
const Agency = "AGY-CEDAR"

type person struct {
	id, name string
	cents    int64
	long     bool // works 24 hours on, 48 off
	agreed   bool
	exempt   bool
}

var people = []person{
	{"CRW-CEDAR-01", "Emery Testwood", 2450, true, true, false}, {"CRW-CEDAR-02", "Casey Placeholder", 1725, true, true, false},
	{"CRW-CEDAR-03", "Jules Exampleton", 2380, true, true, false}, {"CRW-CEDAR-04", "Finley Draft", 1690, true, false, false},
	{"CRW-CEDAR-05", "Harper Trial", 2510, true, true, false}, {"CRW-CEDAR-06", "Kai Pattern", 1750, true, true, false},
	{"CRW-CEDAR-07", "Devon Mockup", 2290, false, false, false}, {"CRW-CEDAR-08", "Gray Demo", 1660, false, false, false},
	{"CRW-CEDAR-09", "Indigo Specimen", 2340, false, false, false}, {"CRW-CEDAR-10", "Lane Model", 1700, false, false, false},
	{"CRW-CEDAR-11", "Blair Example", 1640, false, false, false}, {"CRW-CEDAR-12", "Avery Sample", 2420, false, false, false},
	{"OFF-CEDAR-01", "Robin Sample", 2100, false, false, false}, {"OFF-CEDAR-02", "Morgan Fakewell", 0, false, false, true},
}

// Count says what was made.
type Count struct{ Shifts, Duties, Calls, Fixed, Approved, Open int }

// Fill makes the weeks before now. The same seed makes the same ones.
func Fill(ctx context.Context, s *server.Server, weeks int, seed uint64) (c Count, err error) {
	r := rand.New(rand.NewPCG(seed, 9))
	real := s.Now
	defer func() { s.Now = real }()
	now := real().In(s.Zone)
	const who = "HR-1"
	if err := s.AddAgency(ctx, Agency, "Cedar Fork EMS (sample)", s.Zone.String()); err != nil {
		return c, err
	}
	set := server.Usual()
	set.Sleep, set.Round = true, 1
	set.Extras = []pay.Extra{{Name: "Nights", Cents: 125, From: 19 * 60, To: 7 * 60, Weekdays: []time.Weekday{}}}
	if err := s.SaveSettings(ctx, Agency, who, 0, set); err != nil {
		return c, err
	}
	sunday := time.Date(now.Year(), now.Month(), now.Day()-int(now.Weekday())-7*weeks, 0, 0, 0, 0, s.Zone)
	for i, p := range people {
		in := server.Person{StaffID: p.id, Name: p.name, Active: true, Exempt: p.exempt, PayrollID: fmt.Sprintf("%04d", 1001+i)}
		if p.agreed {
			d := sunday.AddDate(-1, 0, 0).Format(time.DateOnly)
			in.AgreedOn = &d
		}
		if i >= 12 {
			in.Kind = "office"
		}
		if _, err := s.SavePerson(ctx, Agency, who, in); err != nil {
			return c, err
		}
		if p.cents == 0 {
			continue
		}
		kind := set.Kinds[0].Key
		if i >= 12 {
			kind = "office"
		}
		if err := s.SaveRate(ctx, Agency, who, p.id, server.Rate{Kind: kind, From: sunday.AddDate(-1, 0, 0).Format(time.DateOnly), Cents: p.cents}); err != nil {
			return c, err
		}
		if i < 12 {
			if err := s.SaveRate(ctx, Agency, who, p.id, server.Rate{Kind: "training", From: sunday.AddDate(-1, 0, 0).Format(time.DateOnly), Cents: 1600}); err != nil {
				return c, err
			}
		}
	}
	var clocks []server.Clocked
	var calls []server.Called
	trip := 0
	send := func() error {
		err := s.TakeTimes(ctx, clocks, calls)
		clocks, calls = nil, nil
		return err
	}
	for d := range 7*(weeks+1) + 7 {
		day := sunday.AddDate(0, 0, d)
		at := func(h float64) time.Time {
			return time.Date(day.Year(), day.Month(), day.Day(), 0, int(h*60), 0, 0, s.Zone)
		}
		type crew struct {
			id, vehicle string
			from, to    time.Time
			who         []string
		}
		var list []crew
		k := d % 3 * 2 // three crews take turns with the 24 hours
		list = append(list, crew{fmt.Sprintf("SHF-L%03d", d), "Cedar 1", at(7), at(31), []string{people[k].id, people[k+1].id}})
		if wd := day.Weekday(); wd != time.Sunday {
			a := []int{6, 8, 10}[int(wd)%3]
			list = append(list, crew{fmt.Sprintf("SHF-D%03d", d), "Cedar 2", at(7), at(19), []string{people[a].id, people[a+1].id}})
			b := []int{8, 10, 6}[int(wd)%3]
			if wd != time.Saturday {
				list = append(list, crew{fmt.Sprintf("SHF-N%03d", d), "Cedar 3", at(11), at(23), []string{people[b].id, people[b+1].id}})
			}
		}
		units := []server.Unit{}
		for _, x := range list {
			units = append(units, server.MakeUnit(x.id, x.vehicle, day.Format(time.DateOnly), x.from, x.to, x.who))
			c.Shifts++
		}
		if err := s.TakeShifts(ctx, Agency, day.Format(time.DateOnly), units); err != nil {
			return c, err
		}
		for _, x := range list {
			if x.from.After(now) {
				continue
			}
			hours := x.to.Sub(x.from).Hours()
			end := x.to
			for t := x.from.Add(time.Duration(20+r.IntN(90)) * time.Minute); t.Before(x.to.Add(-20*time.Minute)) && t.Before(now); {
				busy := time.Duration(45+r.IntN(70)) * time.Minute
				trip++
				z := t.Add(busy)
				cl := server.Called{AgencyID: Agency, ShiftID: x.id, TripID: fmt.Sprintf("TRP-H%05d", trip), From: t, To: &z}
				if z.After(now) {
					cl.To = nil
				}
				calls = append(calls, cl)
				c.Calls++
				if z.After(end) {
					end = z // the last call went over the end
				}
				gap := 60 + r.IntN(200)
				if h := z.Hour(); hours > 20 && (h >= 22 || h < 6) {
					gap = 150 + r.IntN(420)
				}
				t = z.Add(time.Duration(gap) * time.Minute)
			}
			ago := int(now.Sub(x.from).Hours()) / 24
			for n, id := range x.who {
				if x.vehicle == "Cedar 2" && (ago == 3 || ago == 4) && n == 1 { // nothing was said yet about why
					continue
				}
				if r.Float64() < .012 && x.to.Before(now.AddDate(0, 0, -8)) { // sick, and nobody told dispatch
					if err := s.NotWorked(ctx, Agency, who, x.id, id); err != nil {
						return c, err
					}
					continue
				}
				in, out := x.from.Add(time.Duration(r.IntN(14)-9)*time.Minute), end.Add(time.Duration(r.IntN(16)-3)*time.Minute)
				cl := server.Clocked{AgencyID: Agency, StaffID: id, ShiftID: x.id, In: in, Out: &out}
				if in.After(now) {
					continue
				}
				if out.After(now) {
					cl.Out = nil
				} else if r.Float64() < .02 || x.vehicle == "Cedar 2" && ago == 1 && n == 0 { // forgot to clock out
					cl.Out = nil
					c.Open++
				} else if r.Float64() < .01 || x.vehicle == "Cedar 2" && ago == 2 && n == 1 {
					out = out.Add(time.Duration(70+r.IntN(60)) * time.Minute) // forgot, and did it at home
				}
				clocks = append(clocks, cl)
				c.Duties++
			}
		}
		if err := send(); err != nil {
			return c, err
		}
		office := at(8)
		if wd := day.Weekday(); wd != time.Sunday && wd != time.Saturday && office.Add(9*time.Hour).Before(now) {
			z := office.Add(8*time.Hour + 30*time.Minute)
			if _, err := s.NewDuty(ctx, Agency, who, server.Change{StaffID: "OFF-CEDAR-01", Kind: "office", From: office, To: &z, Off: []server.Break{{From: at(12), To: at(12.5)}}, Why: "Office hours"}); err != nil {
				return c, err
			}
		}
		if d%14 == 9 && at(14).Before(now) { // four hours of training for some
			for _, i := range []int{8, 9} {
				z := at(23.75)
				a := at(19.5)
				if _, err := s.NewDuty(ctx, Agency, who, server.Change{StaffID: people[i].id, Kind: "training", From: a, To: &z, Why: "Airway class, sign-in sheet"}); err != nil {
					return c, err
				}
			}
		}
	}
	// Everything but the last pay period was put right and approved.
	for {
		m, err := s.Periods(ctx, Agency)
		if err != nil {
			return c, err
		}
		first, more := server.OldestOpen(m)
		if !more {
			break
		}
		if first == "" {
			break
		}
		if n, err := settle(ctx, s, first, who); err != nil {
			return c, err
		} else {
			c.Fixed += n
		}
		if c.Approved == weeks/2-1 {
			break
		}
		sh, err := s.PeriodSheet(ctx, s.DB, Agency, first)
		if err != nil {
			return c, err
		}
		if err := s.Approve(ctx, Agency, who, first, sh.Cents); err != nil {
			return c, fmt.Errorf("approving %s: %w", first, err)
		}
		c.Approved++
	}
	// Two came to a class last week, and nobody wrote their time down.
	c0 := time.Date(now.Year(), now.Month(), now.Day()-4, 20, 0, 0, 0, s.Zone)
	if err := s.TakeClasses(ctx, c0, []server.Attended{{AgencyID: Agency, ClassID: "CLS-SAMPLE", Title: "Stroke scales", From: c0, To: c0.Add(2 * time.Hour), Came: []string{"OFF-CEDAR-01", "CRW-CEDAR-08"}}}); err != nil {
		return c, err
	}
	if _, err := s.NewOther(ctx, Agency, who, server.Other{StaffID: "CRW-CEDAR-08", OnDate: now.AddDate(0, 0, -9).Format(time.DateOnly), Kind: "leave", Minutes: 720, Note: "Asked for on paper"}); err != nil {
		return c, err
	}
	if _, err := s.NewOther(ctx, Agency, who, server.Other{StaffID: "CRW-CEDAR-01", OnDate: now.AddDate(0, 0, -9).Format(time.DateOnly), Kind: "bonus", Cents: 15000, From: now.AddDate(0, 0, -37).Format(time.DateOnly), To: now.AddDate(0, 0, -10).Format(time.DateOnly), Note: "Four weeks without a missed shift"}); err != nil {
		return c, err
	}
	return c, nil
}

// settle does what a manager would do with each open question of a period.
func settle(ctx context.Context, s *server.Server, first, who string) (n int, err error) {
	sh, err := s.PeriodSheet(ctx, s.DB, Agency, first)
	if err != nil {
		return 0, err
	}
	for _, x := range sh.Slips {
		for _, i := range x.Issues {
			if !i.Block {
				continue
			}
			n++
			switch i.Code {
			case "open":
				d, err := s.OneDuty(ctx, Agency, i.DutyID)
				if err != nil {
					return n, err
				}
				if err := s.ChangeDuty(ctx, Agency, who, i.DutyID, server.Change{Kind: d.Kind, From: d.From, To: d.End, Off: d.Off, Why: "The next crew says they left on time"}); err != nil {
					return n, err
				}
			case "late_out", "early_in":
				if err := s.Okay(ctx, Agency, who, i.DutyID, i.Code); err != nil {
					return n, err
				}
			case "missed":
				if err := s.NotWorked(ctx, Agency, who, i.ShiftID, i.StaffID); err != nil {
					return n, err
				}
			default:
				return n, fmt.Errorf("%s: %s", x.Name, i.Words)
			}
		}
	}
	return n, nil
}
