package load_test

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"loadedmile/staffing/load"
)

// The same rules once more, written in the plainest way: every minute is looked at by itself.
func plain(jobs []load.Job, duties []load.Duty, start time.Time, minutes int) (waited, late, never int, wait, longest time.Duration, over float64) {
	free := make([]time.Time, len(duties))
	order := make([]int, len(jobs))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return jobs[a].From.Compare(jobs[b].From) })
	done := make([]bool, len(jobs))
	for m := range minutes {
		now := start.Add(time.Duration(m) * time.Minute)
		for _, first := range []bool{true, false} {
			for _, i := range order {
				j := jobs[i]
				if done[i] || j.Emergency != first || j.From.After(now) {
					continue
				}
				crew := -1
				for c, d := range duties {
					if !d.From.After(now) && now.Before(d.To) && !free[c].After(now) && (crew < 0 || d.To.After(duties[crew].To)) {
						crew = c
					}
				}
				if crew < 0 {
					break
				}
				done[i] = true
				end := now.Add(j.To.Sub(j.From))
				free[crew] = end
				if end.After(duties[crew].To) {
					over += end.Sub(duties[crew].To).Hours()
				}
				if w := now.Sub(j.From); j.Emergency && w > 0 {
					waited, wait, longest = waited+1, wait+w, max(longest, w)
				} else if !j.Emergency && w > 15*time.Minute {
					late++
				}
			}
		}
	}
	for i := range jobs {
		if !done[i] {
			never++
			if jobs[i].Emergency {
				waited++
			} else {
				late++
			}
		}
	}
	return
}

func TestReplayAgainstAPlainOne(t *testing.T) {
	r := rand.New(rand.NewPCG(8, 8))
	start := at("2026-06-07 00:00")
	busy, some := 0, 0
	for round := range 3000 {
		var jobs []load.Job
		var duties []load.Duty
		at := func(most int) time.Time { return start.Add(time.Duration(r.IntN(most)) * time.Minute) }
		for range 1 + r.IntN(100) {
			from := at(3 * 24 * 60)
			jobs = append(jobs, load.Job{From: from, To: from.Add(time.Duration(1+r.IntN(150)) * time.Minute), Emergency: r.IntN(3) > 0})
		}
		for range r.IntN(90) {
			from := at(3 * 24 * 60).Truncate(time.Hour)
			// Two shifts never end in the same second, because then either crew may go.
			duties = append(duties, load.Duty{From: from, To: from.Add(time.Duration(1+r.IntN(12))*time.Hour + time.Duration(len(duties))*time.Second)})
		}
		got := load.Replay(jobs, duties, zone)
		waited, late, never, wait, longest, over := plain(jobs, duties, start, 5*24*60)
		if got.Waited != waited || got.Late != late || got.Never != never || got.Wait != wait || got.Longest != longest || got.Overtime-over > 1e-6 || over-got.Overtime > 1e-6 {
			t.Fatalf("round %d: %.200v, and plainly waited %d late %d never %d wait %s longest %s over %f", round, got, waited, late, never, wait, longest, over)
		}
		busy, some = busy+waited, some+never
	}
	if busy < 1000 || some < 100 {
		t.Error("the cases are too easy", busy, some)
	}
}
