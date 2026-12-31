package rule

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// city is a contract much like those of Texas cities: three categories, one zone, 90 in 100, a month.
func city(change func(c *Contract)) *Contract {
	c := &Contract{ContractID: "PALM", Name: "City of Palm Bend", From: "2026-01-01", Percent: 90, Due: Due{Day: 20},
		Categories: []Category{{Code: "P1", Name: "Life-threatening"}, {Code: "P2", Name: "Not life-threatening"}, {Code: "P3", Name: "No emergency"}},
		Zones:      []Zone{{ZoneID: "CITY", Name: "The city"}},
		Limits:     []Limit{{Category: "P1", Within: "8:59", Never: "14:59"}, {Category: "P2", Within: "12:59", Never: "17:59"}, {Category: "P3", Within: "19:59", Never: "24:59"}},
		Exempt:     Exempt{Days: 10, Busy: &Busy{4, 60}}, Damages: Damages{Steps: []Step{{90, 200000}}}, Breach: []Breach{{3, 3}, {3, 6}}}
	if change != nil {
		change(c)
	}
	if err := c.Check(); err != nil {
		panic(err)
	}
	return c
}

func at(s string) time.Time {
	zone, _ := time.LoadLocation("America/Chicago")
	t, err := time.ParseInLocation("2006-01-02 15:04:05", "2026-07-10 "+s, zone)
	if err != nil {
		panic(err)
	}
	return t
}

func TestOneCall(t *testing.T) {
	seconds, minutes := city(nil), city(func(c *Contract) {
		c.Round = "minutes"
		c.Limits[0].Within, c.Limits[1].Within = "10:00", "15:00"
		c.Down = "lower"
		c.Limits[0].Never = ""
	})
	base := Call{CallID: "1", Received: at("12:00:00"), Complete: at("12:00:30"), Dispatched: at("12:01:00"), Category: "P1", Zone: "CITY"}
	arrives := func(s string) func(x *Call) { return func(x *Call) { x.Arrived = at(s) } }
	for _, x := range []struct {
		what   string
		c      *Contract
		change func(x *Call)
		grant  Grant
		state  string
		line   int
		took   string
		limit  string
		over   bool
	}{
		{"on the second", seconds, arrives("12:08:59"), Grant{}, OnTime, 0, "8:59", "8:59", false},
		{"one second late", seconds, arrives("12:09:00"), Grant{}, Late, 0, "9:00", "8:59", false},
		{"longer than ever allowed", seconds, arrives("12:15:00"), Grant{}, Late, 0, "15:00", "8:59", true},
		{"not yet longer", seconds, arrives("12:14:59"), Grant{}, Late, 0, "14:59", "8:59", false},
		{"counted from a complete call", city(func(c *Contract) { c.Clock = "complete" }), arrives("12:09:29"), Grant{}, OnTime, 0, "8:59", "8:59", false},
		{"counted from the dispatch", city(func(c *Contract) { c.Clock = "dispatched" }), arrives("12:10:00"), Grant{}, Late, 0, "9:00", "8:59", false},
		{"10:01 is eleven minutes", minutes, arrives("12:10:01"), Grant{}, Late, 0, "11:00", "10:00", false},
		{"10:00 is ten", minutes, arrives("12:10:00"), Grant{}, OnTime, 0, "10:00", "10:00", false},
		// Upgrades: the shorter of the time so far and the higher standard, or the lower standard.
		{"upgraded early", seconds, func(x *Call) {
			x.Category, x.Changes, x.Arrived = "P2", []Change{{at("12:02:00"), "P1"}}, at("12:10:59")
		}, Grant{}, OnTime, 0, "10:59", "10:59", false},
		{"upgraded early, late", seconds, func(x *Call) {
			x.Category, x.Changes, x.Arrived = "P2", []Change{{at("12:02:00"), "P1"}}, at("12:11:00")
		}, Grant{}, Late, 0, "11:00", "10:59", false},
		{"upgraded late", seconds, func(x *Call) {
			x.Category, x.Changes, x.Arrived = "P2", []Change{{at("12:09:00"), "P1"}}, at("12:13:00")
		}, Grant{}, Late, 0, "13:00", "12:59", false},
		// Downgrades: the lower standard, unless the higher one had passed already.
		{"downgraded in time", seconds, func(x *Call) { x.Changes, x.Arrived = []Change{{at("12:08:59"), "P2"}}, at("12:12:59") }, Grant{}, OnTime, 1, "12:59", "12:59", false},
		{"downgraded too late", seconds, func(x *Call) { x.Changes, x.Arrived = []Change{{at("12:09:00"), "P2"}}, at("12:10:00") }, Grant{}, Late, 0, "10:00", "8:59", false},
		{"downgraded, any time", minutes, func(x *Call) { x.Changes, x.Arrived = []Change{{at("12:11:00"), "P2"}}, at("12:14:00") }, Grant{}, OnTime, 1, "14:00", "15:00", false},
		{"down and up again", seconds, func(x *Call) {
			x.Changes, x.Arrived = []Change{{at("12:04:00"), "P1"}, {at("12:02:00"), "P3"}}, at("12:12:59")
		}, Grant{}, OnTime, 0, "12:59", "12:59", false},
		{"changed after arrival", seconds, func(x *Call) { x.Changes, x.Arrived = []Change{{at("12:09:30"), "P3"}}, at("12:09:20") }, Grant{}, Late, 0, "9:20", "8:59", false},
		{"cancelled in time", seconds, func(x *Call) { x.Cancelled = at("12:08:00") }, Grant{}, OnTime, 0, "8:00", "8:59", false},
		{"cancelled too late", seconds, func(x *Call) { x.Cancelled = at("12:20:00") }, Grant{}, Late, 0, "20:00", "8:59", false},
		{"cancelled, not counted", city(func(c *Contract) { c.Cancel = "leave_out" }), func(x *Call) { x.Cancelled = at("12:20:00") }, Grant{}, LeftOut, 0, "20:00", "8:59", false},
		{"cancelled after arrival", seconds, func(x *Call) { x.Arrived, x.Cancelled = at("12:05:00"), at("12:30:00") }, Grant{}, OnTime, 0, "5:00", "8:59", false},
		{"left out by the city", seconds, arrives("12:20:00"), Grant{LeaveOut: true}, LeftOut, 0, "20:00", "8:59", false},
		{"a train for four minutes", seconds, arrives("12:12:00"), Grant{Pause: 240}, OnTime, 0, "8:00", "8:59", false},
		{"nobody arrived", seconds, func(x *Call) {}, Grant{}, Unclear, 0, "0:00", "0:00", false},
		{"nobody arrived, left out", seconds, func(x *Call) {}, Grant{LeaveOut: true}, LeftOut, 0, "0:00", "0:00", false},
		{"arrived before it began", seconds, arrives("11:59:59"), Grant{}, Unclear, 0, "0:00", "0:00", false},
		{"arrived in the year 9999", seconds, func(x *Call) { x.Arrived = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC) }, Grant{}, Unclear, 0, "0:00", "0:00", false},
		{"arrived three days later", seconds, func(x *Call) { x.Arrived = at("12:00:00").AddDate(0, 0, 3) }, Grant{}, Unclear, 0, "0:00", "0:00", false},
		{"two ways to read it", seconds, func(x *Call) { x.Arrived, x.Doubt = at("12:05:00"), "The clocks changed." }, Grant{}, Unclear, 0, "0:00", "0:00", false},
		{"no such category", seconds, func(x *Call) { x.Arrived, x.Category = at("12:05:00"), "P9" }, Grant{}, Unclear, -1, "0:00", "0:00", false},
		{"no such zone", seconds, func(x *Call) { x.Arrived, x.Zone = at("12:05:00"), "X" }, Grant{}, Unclear, -1, "0:00", "0:00", false},
		{"one zone needs no name", seconds, func(x *Call) { x.Arrived, x.Zone = at("12:05:00"), "" }, Grant{}, OnTime, 0, "5:00", "8:59", false},
		{"changed to nothing we know", seconds, func(x *Call) { x.Changes, x.Arrived = []Change{{at("12:02:00"), "P9"}}, at("12:05:00") }, Grant{}, Unclear, 0, "0:00", "8:59", false},
		{"no start", city(func(c *Contract) { c.Clock = "complete" }), func(x *Call) { x.Complete, x.Arrived = time.Time{}, at("12:05:00") }, Grant{}, Unclear, 0, "0:00", "0:00", false},
		{"after the contract", city(func(c *Contract) { c.Until = "2026-07-09" }), arrives("12:20:00"), Grant{}, Outside, -1, "0:00", "0:00", false},
	} {
		call := base
		x.change(&call)
		v := x.c.Judge(&call, x.grant, at("23:00:00"))
		if v.State != x.state || v.Line != x.line || Length(v.Took) != x.took || Length(v.Limit) != x.limit || v.Over != x.over {
			t.Errorf("%s: %s, line %d, %s of %s, over %v (%s)", x.what, v.State, v.Line, Length(v.Took), Length(v.Limit), v.Over, v.Why)
		}
	}
	if v := seconds.Judge(&base, Grant{}, at("12:30:00")); v.State != Running {
		t.Error("still under way:", v.State)
	}
}

// many makes calls of one line: so many on time, then so many late.
func many(c *Contract, day string, onTime, late int, category string) (out []Verdict) {
	start := at("00:00:00")
	if d, err := time.ParseInLocation(time.DateOnly, day, c.zone); err == nil {
		start = d
	}
	for i := range onTime + late {
		s := start.Add(time.Duration(i) * time.Minute)
		took := 5 * time.Minute
		if i >= onTime {
			took = 21*time.Minute + 30*time.Second
		}
		out = append(out, c.Judge(&Call{CallID: fmt.Sprintf("%s-%s-%05d", day, category, i), Received: s, Arrived: s.Add(took), Category: category, Zone: "CITY"}, Grant{}, s.AddDate(1, 0, 0)))
	}
	return
}

func add(t *testing.T, c *Contract, period string, v ...[]Verdict) *Sum {
	t.Helper()
	var all []Verdict
	for _, x := range v {
		all = append(all, x...)
	}
	s, err := c.Add(period, all)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAMonth(t *testing.T) {
	c := city(nil)
	for _, x := range []struct {
		on, late, hundredths, room, need int
		passed                           bool
	}{{90, 10, 9000, 0, 0, true}, {899, 101, 8990, 0, 10, false}, {8999, 1001, 8999, 0, 10, false}, {95, 5, 9500, 5, 0, true}, {0, 0, 0, 0, 0, true}, {0, 1, 0, 0, 9, false}, {89, 10, 8989, 0, 1, false}} {
		s := add(t, c, "2026-07", many(c, "2026-07-01", x.on, x.late, "P1"))
		if l := s.Lines[0]; l.Hundredths != x.hundredths || l.Passed != x.passed || l.Room != x.room || l.Need != x.need || (s.Cents != 0) == x.passed {
			t.Errorf("%d and %d: %+v, %d cents", x.on, x.late, l, s.Cents)
		}
	}
	// Room and need are exactly that many.
	for on := range 60 {
		for late := range 12 {
			l := add(t, c, "2026-07", many(c, "2026-07-01", on, late, "P1")).Lines[0]
			pass := func(on, late int) bool {
				return add(t, c, "2026-07", many(c, "2026-07-01", on, late, "P1")).Lines[0].Passed
			}
			if l.Passed && (!pass(on, late+l.Room) || pass(on, late+l.Room+1)) || !l.Passed && (!pass(on+l.Need, late) || pass(on+l.Need-1, late)) {
				t.Fatalf("%d and %d: room %d, need %d", on, late, l.Room, l.Need)
			}
		}
	}
	if _, err := c.Add("2026-13", nil); err == nil {
		t.Error("a thirteenth month")
	}
}

func TestFewCalls(t *testing.T) {
	c := city(func(c *Contract) { c.Few = &Few{Under: 100, UseLast: 100} })
	june := many(c, "2026-06-01", 85, 15, "P1") // the late ones are the newest
	july := many(c, "2026-07-01", 95, 0, "P1")
	if l := add(t, c, "2026-07", june, july).Lines[0]; l.Older != 5 || l.Based != 100 || l.BasedOnTime != 95 || l.Room != -1 {
		t.Errorf("%+v", l)
	}
	if l := add(t, c, "2026-07", june, many(c, "2026-07-01", 80, 0, "P1")).Lines[0]; l.Older != 20 || l.BasedOnTime != 85 || l.Passed {
		t.Errorf("%+v", l)
	}
	if l := add(t, c, "2026-07", june, many(c, "2026-07-01", 100, 0, "P1")).Lines[0]; l.Older != 0 || l.Based != 100 {
		t.Errorf("%+v", l)
	}
	half := city(func(c *Contract) { c.Few = &Few{Under: 50, UseLast: 100} })
	if l := add(t, half, "2026-07", june, many(half, "2026-07-01", 50, 0, "P1")).Lines[0]; l.Older != 0 {
		t.Errorf("fifty are not fewer than fifty: %+v", l)
	}
	if l := add(t, half, "2026-07", june, many(half, "2026-07-01", 49, 0, "P1")).Lines[0]; l.Older != 51 {
		t.Errorf("%+v", l)
	}
	if l := add(t, c, "2026-07", many(c, "2026-07-01", 10, 0, "P1"), many(c, "2026-08-01", 0, 50, "P1")).Lines[0]; l.Based != 10 || !l.Passed {
		t.Errorf("later calls were used: %+v", l)
	}
}

func TestDamages(t *testing.T) {
	for _, x := range []struct {
		what     string
		d        Damages
		on, late int
		cents    int64
	}{
		{"one sum", Damages{Steps: []Step{{90, 200000}}}, 80, 20, 200000},
		{"the lowest step only", Damages{Steps: []Step{{90, 100000}, {80, 300000}, {85, 200000}}}, 84, 16, 200000},
		{"exactly on a step", Damages{Steps: []Step{{90, 100000}, {85, 200000}, {80, 300000}}}, 85, 15, 100000},
		{"on time", Damages{Steps: []Step{{90, 100000}}, Point: 5}, 90, 10, 0},
		{"full points", Damages{Point: 100000}, 171, 29, 400000},                          // 85.5 percent: 4.5 points
		{"started points", Damages{Point: 100000, PartPoint: true}, 171, 29, 500000},      //
		{"no part of a point", Damages{Point: 100000, PartPoint: true}, 170, 30, 500000},  // exactly 85 percent
		{"a tenth of a point", Damages{Point: 100000, PartPoint: true}, 899, 101, 100000}, //
		{"each late call", Damages{Late: 50000}, 95, 5, 250000},
		{"only when missed", Damages{Late: 50000, OnlyMissed: true}, 95, 5, 0},
		{"minutes late", Damages{LateMinute: 1000}, 95, 5, 5 * 13 * 1000}, // 21:30 for 8:59 is 12:31, so 13 minutes begun
		{"over the longest", Damages{Over: 7}, 95, 5, 35},
		{"no more than", Damages{Late: 50000, Steps: []Step{{90, 200000}}, Most: 300000}, 80, 20, 300000},
	} {
		c := city(func(c *Contract) { c.Damages = x.d })
		if s := add(t, c, "2026-07", many(c, "2026-07-01", x.on, x.late, "P1")); s.Cents != x.cents || s.Most != (x.d.Most > 0) {
			t.Errorf("%s: %d, want %d. %+v", x.what, s.Cents, x.cents, s.Costs)
		}
	}
}

func TestMissedPeriodsAndDates(t *testing.T) {
	c := city(nil)
	for s, want := range map[string]string{"": "", "x": "", "xx": "", "xxx": "Missed 3 times in a row", "x.x.x": "Missed 3 of the last 6", "x..x..x": "", ".xxx": "Missed 3 of the last 6"} {
		var missed []bool
		for _, r := range s {
			missed = append(missed, r == 'x')
		}
		if got := c.Broken(missed); got != want {
			t.Errorf("%s: %q", s, got)
		}
	}
	if d := c.ReportDay("2026-12"); d != "2027-01-20" {
		t.Error(d)
	}
	b := city(func(c *Contract) { c.Due = Due{BusinessDay: 7, Holidays: []string{"2027-01-01"}}; c.Exempt.Days = 0 })
	if d := b.ReportDay("2026-12"); d != "2027-01-12" { // January 1 is a holiday, 2 and 3 a weekend, 9 and 10 too
		t.Error(d)
	}
	if c.AskBy(at("23:30:00")) != "2026-07-20" || b.AskBy(at("23:30:00")) != "2026-08-11" {
		t.Error(c.AskBy(at("23:30:00")), b.AskBy(at("23:30:00")))
	}
	q := city(func(c *Contract) { c.Period = "quarter" })
	from, to, err := q.Span("2026-Q4")
	if err != nil || from.Format(time.DateOnly) != "2026-10-01" || to.Format(time.DateOnly) != "2027-01-01" || q.PeriodOf(to) != "2027-Q1" || q.Before("2026-Q1", 1) != "2025-Q4" || q.PeriodOf(to.Add(-1)) != "2026-Q4" {
		t.Error(from, to, err)
	}
	if _, _, err := q.Span("2026-10"); err == nil {
		t.Error("a month in a contract with quarters")
	}
	if c.Before("2026-01", 1) != "2025-12" {
		t.Error(c.Before("2026-01", 1))
	}
}

func TestBusyHours(t *testing.T) {
	c := city(nil)
	var calls []*Call
	for i, s := range []string{"10:00:00", "10:20:00", "10:40:00", "10:59:59", "11:05:00", "11:40:00", "15:00:00"} {
		calls = append(calls, &Call{CallID: fmt.Sprint(i), Received: at(s)})
	}
	got := c.Busy(calls)
	if len(got) != 2 || !got["3"] || !got["4"] { // the fourth within an hour, and the fifth. At 11:40 only three
		t.Error(got)
	}
}

func TestZonesAndClocks(t *testing.T) {
	c := city(func(c *Contract) {
		c.Zones = []Zone{{"IN", "Center", [][2]float64{{30, -98}, {30, -97}, {31, -97}, {31, -98}}}, {"OUT", "Around", [][2]float64{{29, -99}, {29, -96}, {32, -96}, {32, -99}}}}
	})
	for p, want := range map[[2]float64]string{{30.5, -97.5}: "IN", {31.5, -97.5}: "OUT", {40, -97}: "", {30.5, -96.5}: "OUT"} {
		if got := c.ZoneOf(p[0], p[1]); got != want {
			t.Error(p, got)
		}
	}
	wall := func(s string) time.Time { x, _ := time.Parse(time.DateTime, s); return x }
	for s, n := range map[string]int{"2026-07-01 12:00:00": 1, "2026-11-01 01:30:00": 2, "2026-11-01 02:00:00": 1, "2026-11-01 00:59:59": 1, "2027-03-14 02:30:00": 0, "2027-03-14 03:00:00": 1} {
		if got := Local(wall(s), c.zone); len(got) != n || n == 2 && got[1].Sub(got[0]) != time.Hour {
			t.Error(s, got)
		}
	}
}

func TestContractsThatContradictThemselves(t *testing.T) {
	for what, change := range map[string]func(c *Contract){
		"has 0 limits":     func(c *Contract) { c.Limits = c.Limits[:2] },
		"has 2 limits":     func(c *Contract) { c.Limits = append(c.Limits, Limit{Category: "P1", Within: "9:00"}) },
		"not a length":     func(c *Contract) { c.Limits[0].Within = "9" },
		"shorter than":     func(c *Contract) { c.Limits[0].Never = "5:00" },
		"percent is":       func(c *Contract) { c.Percent = 0 },
		"clock_from is":    func(c *Contract) { c.Clock = "whenever" },
		"report_due":       func(c *Contract) { c.Due = Due{} },
		"before it starts": func(c *Contract) { c.Until = "2025-01-01" },
		"not a date":       func(c *Contract) { c.From = "" },
		"asks for 90":      func(c *Contract) { c.Damages.Steps = []Step{{95, 1}} },
		"names zone":       func(c *Contract) { c.Limits[0].Zones = []string{"X"} },
		"two categories": func(c *Contract) {
			c.Categories[0].Dispatch, c.Categories[1].Dispatch = []string{"urgent"}, []string{"urgent"}
		},
		"use_last must":      func(c *Contract) { c.Few = &Few{100, 50} },
		"three corners":      func(c *Contract) { c.Zones[0].Shape = [][2]float64{{1, 2}} },
		"is there twice":     func(c *Contract) { c.Categories[1].Code = "P1" },
		"is not one of":      func(c *Contract) { c.Columns = map[string]string{"colour": "x"} },
		"missed is at most":  func(c *Contract) { c.Breach = []Breach{{3, 2}} },
		"name the city":      func(c *Contract) { c.Name = "" },
		"unknown time zone":  func(c *Contract) { c.TimeZone = "Mars/Base" },
		"are not below zero": func(c *Contract) { c.Damages.Late = -1 },
	} {
		c := city(nil)
		change(c)
		if err := c.Check(); err == nil || !strings.Contains(err.Error(), what) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// The order in which calls arrive here changes nothing.
func TestOrderDoesNotMatter(t *testing.T) {
	c := city(func(c *Contract) { c.Few = &Few{100, 100} })
	all := append(many(c, "2026-06-01", 70, 9, "P1"), many(c, "2026-07-01", 60, 8, "P1")...)
	want := fmt.Sprint(*add(t, c, "2026-07", all))
	r := rand.New(rand.NewPCG(3, 4))
	for range 50 {
		r.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
		if got := fmt.Sprint(*add(t, c, "2026-07", all)); got != want {
			t.Fatal(got, want)
		}
	}
}
