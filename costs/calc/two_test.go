package calc_test

import (
	"math/rand/v2"
	"os"
	"testing"

	"loadedmile/costs/calc"
	"loadedmile/costs/check"
)

// The fast way and the slow way agree on every ride, and nothing is lost or made up.
func TestTwoWays(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	rides, most, worst := 0, 0.0, 0.0
	months := 6000
	if os.Getenv("LONG") != "" {
		months = 30000
	}
	for n := range months {
		m := calc.Random(r)
		d := calc.Work(m)
		sum, total := d.Left, int64(0)
		for _, l := range m.Lines {
			total += l.Cents
		}
		carried := 0
		for _, c := range m.Calls {
			if !c.Carried() {
				if d.Of[c.ID] != nil {
					t.Fatal("a call without a patient has a cost of its own")
				}
				continue
			}
			carried++
			x := d.Of[c.ID]
			sum += x.All
			var a, b int64
			for _, v := range x.Part {
				a += v
			}
			for _, v := range x.Gone {
				b += v
			}
			if a != x.All || b != x.All {
				t.Fatalf("month %d: ride %s costs %d, its parts %d and %d", n, c.ID, x.All, a, b)
			}
		}
		if total != d.Total || sum != total || carried > 0 && d.Left != 0 {
			t.Fatalf("month %d: %d were spent, %d came out, %d left", n, total, sum, d.Left)
		}
		if n%3 > 0 {
			continue
		}
		cost, parts := check.Slow(m)
		for id, x := range d.Of {
			rides++
			most = max(most, check.Far(check.All(cost[id]), x.All))
			for g := range x.Gone {
				worst = max(worst, check.Far(cost[id][g], x.Gone[g]))
			}
			for p := range x.Part {
				worst = max(worst, check.Far(parts[id][p], x.Part[p]))
			}
			if most > 1 || worst > 3 {
				t.Fatalf("month %d, ride %s: %v\n%v\n%v\n%+v", n, id, x, cost[id], parts[id], m)
			}
		}
	}
	t.Logf("%d rides, at most %.4f cents apart, and their parts %.4f", rides, most, worst)
}
