package rules

import (
	"math/rand/v2"
	"testing"
	"time"
)

// The hours again, minute by minute, by a second method written only for this test: random
// duties, hours at home and work periods of random length, over the change of the clocks.
func TestMinuteByMinute(t *testing.T) {
	z := zone("America/Chicago")
	for seed := range uint64(60) {
		r := rand.New(rand.NewPCG(seed, 4))
		start := time.Date(2026, 10, 20+r.IntN(12), r.IntN(24), r.IntN(60), 0, 0, z)
		end := start.Add(time.Duration(24*60*(2+r.IntN(16))+r.IntN(1400)) * time.Minute)
		b := &Book{Settings: Settings{OverAfter: 10 + r.IntN(60), PeriodDays: 7 + r.IntN(22), PeriodFirst: "2026-01-04"},
			Mission: Mission{From: "2026-10-01T00:00", Units: []Unit{{ID: "A", Kind: "als"}}, People: []Person{{ID: "P", Pay: "hourly", HourlyCents: 1, From: start.Format(Moment), Until: end.Format(Moment)}, {ID: "Q", Pay: "volunteer", Role: "emt", From: start.Format(Moment), Until: end.Format(Moment)}}},
			Diaries: map[string]*Diary{"P": {}, "Q": {}}}
		now := end.Add(100 * time.Hour)
		on := map[string]map[int64]bool{"P": {}, "Q": {}}
		for _, p := range []string{"P", "Q"} {
			for x := start.Add(-time.Duration(r.IntN(300)) * time.Minute); x.Before(end.Add(5 * time.Hour)); {
				y := x.Add(time.Duration(1+r.IntN(2500)) * time.Minute)
				a, c := x.Format(Moment), y.Format(Moment)
				b.Diaries[p].Spans = append(b.Diaries[p].Spans, Span{From: a, To: c, Unit: "A"})
				x, _ = parse(a, z) // an hour that comes twice is the first of the two in both ways
				y, _ = parse(c, z)
				for m := x; m.Before(y); m = m.Add(time.Minute) {
					if !m.Before(start) && m.Before(end) {
						on[p][m.Unix()/60] = true
					}
				}
				x = y.Add(time.Duration(61+r.IntN(1500)) * time.Minute)
			}
		}
		home := map[string]int{}
		for range r.IntN(8) {
			d := start.AddDate(0, 0, r.IntN(30)-12).Format(time.DateOnly)
			if home[d] == 0 {
				home[d] = r.IntN(900)
				b.Home = append(b.Home, Home{"P", d, home[d]})
			}
		}
		// Count: each minute of each day, in order.
		over := func(p string, limit, length int, first time.Time) (n int) {
			sum, left := 0, false
			for d := first; d.Before(end.AddDate(0, 0, 40)); d = d.AddDate(0, 0, 1) {
				if int(d.Sub(first).Hours()/24+.5)%length == 0 {
					sum = 0
				}
				day := d.Format(time.DateOnly)
				h := 0
				if p == "P" {
					h = home[day]
				}
				if day <= start.Format(time.DateOnly) {
					sum += h
				} else {
					left = true
				}
				for m := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, z); m.Format(time.DateOnly) == day; m = m.Add(time.Minute) {
					if on[p][m.Unix()/60] {
						if sum++; sum > limit {
							n++
						}
					}
				}
				if left {
					sum += h
				}
			}
			return n
		}
		f := time.Date(2026, 1, 4, 0, 0, 0, 0, z)
		want := map[string]int{"P": over("P", b.Settings.OverAfter*60, b.Settings.PeriodDays, f), "Q": over("Q", 2400, 7, time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, z))}
		got, all, unit := map[string]int{}, map[string]int{}, 0
		for _, l := range b.Lines(now) {
			switch l.Tab {
			case "labor":
				got[l.Person] += l.Over
				all[l.Person] += l.Min
			case "equipment":
				unit += l.Min
			}
		}
		either := map[int64]bool{}
		for p := range on {
			for m := range on[p] {
				either[m] = true
			}
			if all[p] != len(on[p]) || got[p] != want[p] {
				t.Fatalf("seed %d, %s: %d minutes, not %d; %d over, not %d", seed, p, all[p], len(on[p]), got[p], want[p])
			}
		}
		if unit != len(either) {
			t.Fatalf("seed %d: the vehicle has %d minutes, not %d", seed, unit, len(either))
		}
	}
}
