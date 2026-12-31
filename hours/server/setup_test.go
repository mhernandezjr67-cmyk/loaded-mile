package server_test

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"loadedmile/hours/server"
)

// approve approves the oldest open period, and says whether there was one.
func (r *rig) approve() (sheet *server.Sheet, more bool) {
	r.Helper()
	list, err := r.s.Periods(r.Context(), "A")
	r.ok(err)
	first, more := server.OldestOpen(list)
	if !more {
		return nil, false
	}
	sh, err := r.s.PeriodSheet(r.Context(), r.s.DB, "A", first)
	r.ok(err)
	if err := r.s.Approve(r.Context(), "A", "HR", first, sh.Cents); err != nil {
		r.Fatalf("%s: %v", first, err)
	}
	return sh, true
}

func (r *rig) setup(change func(*server.Settings)) {
	r.Helper()
	var set server.Settings
	var v int
	r.ok(r.s.DB.QueryRow(r.Context(), `SELECT settings, version FROM hours.agencies WHERE agency_id='A'`).Scan(&set, &v))
	change(&set)
	r.ok(r.s.SaveSettings(r.Context(), "A", "HR", v, set))
}

// What was approved was worked out by the setup of that day. A new setup counts from the
// first time that is not approved, and never makes corrections by itself.
func TestANewSetupDoesNotReachBack(t *testing.T) {
	r := start(t)
	duty := func(who, from, to string) string {
		z := r.at(to)
		id, err := r.s.NewDuty(r.Context(), "A", "HR", server.Change{StaffID: who, From: r.at(from), To: &z, Why: "test"})
		r.ok(err)
		return id
	}
	r.now = r.at("06-20 18:00")
	for d := 8; d <= 12; d++ {
		duty("P1", fmt.Sprintf("06-%02d 07:02", d), fmt.Sprintf("06-%02d 17:09", d))
	}
	first := duty("P2", "06-20 07:02", "06-20 17:09")
	r.now = r.at("07-03 12:00")
	duty("P1", "06-24 07:02", "06-24 17:09")
	r.want("POST", "/periods/2026-06-21/approve", j{"cents": 0}, 409, "not_over")
	r.now = r.at("07-06 12:00")
	next, err := r.s.PeriodSheet(r.Context(), r.s.DB, "A", "2026-06-21")
	r.ok(err)
	r.want("POST", "/periods/2026-06-21/approve", j{"cents": next.Cents}, 409, "older")
	sh, _ := r.approve()
	if sh.First != "2026-06-07" || sh.Slips[0].Minutes != 5*607 {
		t.Fatalf("%+v", sh.Slips[0])
	}

	r.setup(func(s *server.Settings) {
		s.Round, s.WeekDay, s.WeekStart, s.Period, s.Sleep = 15, 1, 7*60, "half_month", false
		s.Extras = nil
	})
	r.want("PUT", "/people/P1", j{"name": "Name P1", "active": true, "exempt": true}, 200, "")
	next, err = r.s.PeriodSheet(r.Context(), r.s.DB, "A", "2026-06-25")
	r.ok(err)
	// Half a month begins on the 16th, and what is approved goes to the 20th.
	if next.First != "2026-06-21" || next.Last != "2026-06-30" || len(next.Slips) != 1 || len(next.Slips[0].Issues) != 0 || len(next.Slips[0].Corrections) != 0 || next.Slips[0].Minutes != 600+15 {
		t.Fatalf("%+v %+v", next.Period, next.Slips[0])
	}
	list, err := r.s.Periods(r.Context(), "A")
	r.ok(err)
	if len(list) != 3 || list[0].First != "2026-07-01" || list[1].First != "2026-06-21" || list[2].First != "2026-06-07" {
		t.Fatalf("%+v", list)
	}
	// A time that is changed later is still counted by the rules it was approved with.
	z := r.at("06-20 17:19")
	r.ok(r.s.ChangeDuty(r.Context(), "A", "HR", first, server.Change{From: r.at("06-20 07:02"), To: &z, Why: "Ten minutes more"}))
	if next, err = r.s.PeriodSheet(r.Context(), r.s.DB, "A", "2026-06-25"); err != nil || len(next.Slips) != 2 || next.Slips[1].Corrections["2026-06-07"] != 333 && next.Slips[1].Corrections["2026-06-07"] != 334 {
		t.Fatalf("%v %+v", err, next.Slips)
	}
}

// However often the setup changes, every minute is on exactly one slip.
func TestNoMinuteIsLostOrPaidTwice(t *testing.T) {
	for seed := range uint64(25) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := start(t)
			n := rand.New(rand.NewPCG(seed, 3))
			r.setup(func(s *server.Settings) { s.Sleep = false })
			day := time.Date(2026, 6, 7, 0, 0, 0, 0, r.s.Zone)
			var want, got int64
			add := func(sh *server.Sheet) {
				for _, x := range sh.Slips {
					got += x.Minutes
					if len(x.Corrections) > 0 || len(x.Issues) > 0 {
						t.Fatalf("%s: %+v", sh.First, x.Issues)
					}
				}
			}
			for d := range 150 {
				at := day.AddDate(0, 0, d)
				if n.IntN(3) > 0 {
					a := at.Add(time.Duration(n.IntN(600)) * time.Minute)
					z := a.Add(time.Duration(1+n.IntN(13*60)) * time.Minute)
					r.now = z.Add(time.Minute)
					_, err := r.s.NewDuty(r.Context(), "A", "HR", server.Change{StaffID: "P1", From: a, To: &z, Why: "test"})
					r.ok(err)
					want += int64(z.Sub(a) / time.Minute)
				}
				r.now = at.Add(24 * time.Hour)
				if n.IntN(8) == 0 {
					for sh, more := r.approve(); more; sh, more = r.approve() {
						add(sh)
					}
				}
				if n.IntN(12) == 0 {
					r.setup(func(s *server.Settings) {
						s.WeekDay, s.WeekStart = n.IntN(7), []int{0, 0, 420, 1140}[n.IntN(4)]
						s.Period = []string{"week", "two_weeks", "half_month", "month"}[n.IntN(4)]
						s.PeriodFirst = day.AddDate(0, 0, s.WeekDay).Format(time.DateOnly)
					})
				}
			}
			r.now = day.AddDate(0, 0, 230)
			for sh, more := r.approve(); more; sh, more = r.approve() {
				add(sh)
			}
			if got != want {
				t.Fatalf("%d minutes are on slips, and %d were worked", got, want)
			}
			t.Logf("%d minutes", got)
		})
	}
}
