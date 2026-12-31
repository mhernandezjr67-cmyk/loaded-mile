package load_test

import (
	"math"
	"testing"
	"time"
	_ "time/tzdata"

	"loadedmile/staffing/cover"
	"loadedmile/staffing/load"
	"loadedmile/staffing/pretend"
)

var zone, _ = time.LoadLocation("America/Chicago")

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, zone)
	if err != nil {
		panic(err)
	}
	return t
}

func TestTheFormulaOfErlang(t *testing.T) {
	for _, x := range []struct {
		busy float64
		n    int
		want float64
	}{{1, 1, 1}, {1, 2, 1. / 3}, {2, 3, 4. / 9}, {2, 2, 1}, {0, 0, 0}, {8, 10, .4092}, {3, 0, 1}} { // 1/3, 4/9 and .4092 stand in textbooks
		if got := load.Waits(x.busy, x.n); math.Abs(got-x.want) > 5e-5 {
			t.Errorf("%v busy, %d there: %v, want %v", x.busy, x.n, got, x.want)
		}
	}
	if load.Need(0, .1, 0) != 0 || load.Need(0, .1, 2) != 2 || load.Need(1, .34, 0) != 2 || load.Need(1, .33, 0) != 3 || load.Need(1, .34, 5) != 5 {
		t.Error("the need")
	}
}

func TestHoursOnTheWall(t *testing.T) {
	// The second Sunday of March 2026 has no hour from two to three, the first of November has the hour from one twice.
	var jobs []load.Job
	start := at("2026-03-01 00:00")
	for w := range 4 {
		d := start.AddDate(0, 0, 7*w)
		jobs = append(jobs, load.Job{From: d.Add(90 * time.Minute), To: d.Add(150 * time.Minute)}) // an hour from half past one
	}
	b, err := load.Measure(jobs, start, 4, zone)
	if err != nil {
		t.Fatal(err)
	}
	// On the 8th the second half is from three to half past three.
	if b.Raw[1] != .5 || b.Raw[2] != .5 || b.Raw[3] != .125 || b.Raw[0] != 0 {
		t.Error(b.Raw[:5])
	}
	jobs = []load.Job{{From: at("2026-11-01 00:30"), To: at("2026-11-01 02:30")}} // three hours
	if b, err = load.Measure(jobs, at("2026-11-01 00:00"), 4, zone); err != nil || b.Raw[0] != .125 || b.Raw[1] != .4 || b.Raw[2] != .125 {
		t.Error(b.Raw[:5], err) // the hour from one was there five times, and twice of these they were out
	}
	// Work over the edge of the time counts only inside, and over midnight on Saturday on both sides.
	jobs = []load.Job{{From: at("2026-05-30 23:00"), To: at("2026-05-31 01:00")}, {From: at("2026-06-06 23:30"), To: at("2026-06-07 00:30")}, {From: at("2026-06-27 23:00"), To: at("2026-06-28 01:00")}, {From: at("2026-07-10 23:00"), To: at("2026-07-11 01:00")}}
	if b, err = load.Measure(jobs, at("2026-05-31 00:00"), 4, zone); err != nil || b.Raw[0] != .375 || b.Raw[167] != .375 || b.Raw[1] != 0 {
		t.Error(b.Raw[0], b.Raw[167], err)
	}
	if load.HourOf(at("2026-06-06 23:30").UTC(), zone) != 167 || load.HourOf(at("2026-06-07 00:30").UTC(), zone) != 0 {
		t.Error("the hour of a time from elsewhere")
	}
	if _, err := load.Measure(nil, start, 3, zone); err != load.ErrShort {
		t.Error(err)
	}
}

func TestReplayByHand(t *testing.T) {
	day := at("2026-06-01 00:00")
	h := func(x float64) time.Time { return day.Add(time.Duration(x * float64(time.Hour))) }
	jobs := []load.Job{
		{ID: "a", From: h(8), To: h(10), Emergency: true},
		{ID: "b", From: h(8.5), To: h(9.5)},                      // a ride: waits until nine for the second crew
		{ID: "c", From: h(8.75), To: h(9.75), Emergency: true},   // goes before the ride, waits a quarter of an hour
		{ID: "d", From: h(15.5), To: h(17.5), Emergency: true},   // the crew that ends at 17 is off at 16, so the later one goes
		{ID: "e", From: h(16.75), To: h(17.75), Emergency: true}, // nobody until six the next morning
	}
	duties := []load.Duty{{h(7), h(16)}, {h(9), h(17)}, {h(30), h(38)}}
	r := load.Replay(jobs, duties, zone)
	// a: crew 1 at 8. c at 9: crew 2, until 10. b at 10: free is crew 2 (ends last). d at 15:30: crew 2, until 17:30, half an hour over.
	if r.Calls != 4 || r.Waited != 2 || r.Wait != 13*time.Hour+30*time.Minute || r.Longest != 13*time.Hour+15*time.Minute || r.Rides != 1 || r.Late != 1 || r.Never != 0 || r.Overtime != .5 || r.Work != 7 || r.DutyHours != 25 {
		t.Errorf("%+v", r)
	}
	if r = load.Replay(jobs, duties[:2], zone); r.Never != 1 || r.Waited != 2 || r.ByHour[24+16] != (load.Tally{Calls: 1, Waited: 1}) || r.ByHour[24+15] != (load.Tally{Calls: 1}) {
		t.Errorf("%+v", r)
	}
	if r = load.Replay(jobs, nil, zone); r.Never != 5 || r.Waited != 4 || r.Late != 1 {
		t.Errorf("%+v", r)
	}
}

func TestShiftsOnRealDays(t *testing.T) {
	// Saturday 19:00 for twelve hours, twice, over the night on which the clocks go forward: eleven hours.
	d := load.Duties([]cover.Shift{{Start: 6*24 + 19, Long: 12}, {Start: 30, Long: 24}}, []int{2, 0}, at("2026-03-07 00:00"), at("2026-03-14 00:00"), zone)
	if len(d) != 2 || !d[0].From.Equal(at("2026-03-07 19:00")) || !d[1].To.Equal(at("2026-03-08 07:00")) || d[0].To.Sub(d[0].From) != 11*time.Hour {
		t.Errorf("%v", d)
	}
	// The one that began the evening before counts from the start.
	if d = load.Duties([]cover.Shift{{Start: 6*24 + 19, Long: 12}}, []int{1}, at("2026-03-15 00:00"), at("2026-03-21 00:00"), zone); len(d) != 1 || d[0].To.Sub(d[0].From) != 7*time.Hour {
		t.Errorf("%v", d)
	}
}

// The replay keeps its promises on a large mix: no crew does two things at once, and the formula agrees with it.
func TestReplayAgreesWithTheFormula(t *testing.T) {
	c := pretend.New(5, 1, zone)
	for h := range c.Calls {
		c.Calls[h], c.Rides[h] = 4, 0
	}
	start := at("2025-01-05 00:00")
	const weeks = 300
	jobs := c.Work(start, weeks)
	busy := 4 * c.Mean / 60
	for _, n := range []int{6, 7, 8, 10} {
		r := load.Replay(jobs, load.Duties([]cover.Shift{{Start: 0, Long: 168}}, []int{n}, start, start.AddDate(0, 0, 7*weeks), zone), zone)
		got, want := float64(r.Waited)/float64(r.Calls), load.Waits(busy, n)
		if math.Abs(got-want) > .1*want+.002 { // the formula is exact for calls of any length only with no waiting, so a tenth is fine
			t.Errorf("%d crews: %.4f of the calls wait, the formula says %.4f", n, got, want)
		}
	}
}

// With a known truth, the estimate must be close, closer than plain counting, and never miss a real shape.
func TestTheEstimateIsNearTheTruth(t *testing.T) {
	var plain, ours float64
	for seed := range uint64(20) {
		c := pretend.New(seed, 150+float64(seed)*50, zone)
		start := at("2026-01-04 00:00")
		b, err := load.Measure(c.Work(start, 26), start, 26, zone)
		if err != nil {
			t.Fatal(err)
		}
		for h, want := range c.Truth() {
			plain += (b.Raw[h] - want) * (b.Raw[h] - want)
			ours += (b.Mean[h] - want) * (b.Mean[h] - want)
			if math.Abs(b.Mean[h]-want) > 5*math.Sqrt(want/26)+.35 {
				t.Errorf("city %d hour %d: %.2f, truly %.2f (%s)", seed, h, b.Mean[h], want, b.Method)
			}
		}
	}
	t.Logf("off by %.3f on average, %.3f when only counted", math.Sqrt(ours/20/168), math.Sqrt(plain/20/168))
	if ours > plain*.8 {
		t.Error("the smoothing does not help")
	}
}
