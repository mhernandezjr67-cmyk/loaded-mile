package cover

import (
	"math/rand/v2"
	"testing"
	"time"
)

func week(f func(h int) int) []int {
	out := make([]int, Hours)
	for h := range out {
		out[h] = f(h)
	}
	return out
}

func all(starts []int, long ...int) (list []Shift, cost []int) {
	for d := range 7 {
		for _, s := range starts {
			for _, l := range long {
				list = append(list, Shift{d*24 + s, l})
				cost = append(cost, l)
			}
		}
	}
	return
}

func TestPlansThatAPersonCanCheck(t *testing.T) {
	list, cost := all([]int{0, 6, 7, 12, 18, 19}, 12, 24)
	for what, x := range map[string]struct {
		need []int
		cost int
	}{
		"nothing":                       {week(func(int) int { return 0 }), 0},
		"one, always":                   {week(func(int) int { return 1 }), 168},
		"two by day, one by night":      {week(func(h int) int { return map[bool]int{true: 2, false: 1}[h%24 >= 7 && h%24 < 19] }), 252},
		"one hour on Saturday at 23":    {week(func(h int) int { return map[bool]int{true: 1}[h == 167] }), 12},
		"from Saturday to Sunday night": {week(func(h int) int { return map[bool]int{true: 1}[h >= 163 || h < 7] }), 12}, // over the end of the week
	} {
		p, err := Solve(x.need, list, cost, 2000)
		if err != nil || p.Cost != x.cost || !p.Best || !covered(x.need, list, p.Count) {
			t.Errorf("%s: %+v %v, want %d", what, p, err, x.cost)
		}
	}
	if _, err := Solve(week(func(int) int { return 1 }), []Shift{{0, 12}}, []int{12}, 10); err != ErrNone {
		t.Error(err)
	}
}

// Small cases are also tried in every possible way. Half of them have long shifts that need two and three around the week, where
// the program without whole numbers answers with halves.
func TestNobodyCanDoBetter(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	halves, stopped := 0, 0
	for round := range 1500 {
		var list []Shift
		var cost []int
		for range 3 + r.IntN(5) {
			s := Shift{r.IntN(Hours), 20 + r.IntN(100)}
			if round%2 == 0 {
				s.Long = 60 + r.IntN(90)
			}
			list, cost = append(list, s), append(cost, 6+r.IntN(6))
		}
		need := make([]int, Hours)
		if round%3 == 0 { // each stretch of the week is reached by two or three of an odd number of shifts
			k, off := 3+2*r.IntN(3), r.IntN(Hours)
			list, cost = nil, nil
			for i := range k {
				list, cost = append(list, Shift{(off + i*Hours/k) % Hours, (2+k/7*r.IntN(2))*Hours/k + 1}), append(cost, 10+r.IntN(3))
			}
			for h := range need {
				need[h] = 1 + round%2*2
			}
		}
		for h := range need { // only hours that some shift reaches
			for _, s := range list {
				if s.Covers(h) && r.IntN(3) == 0 {
					need[h] = 1 + r.IntN(2)
				}
			}
		}
		best, x := 1<<30, make([]int, len(list))
		var try func(i, sum int)
		try = func(i, sum int) {
			if sum >= best {
				return
			}
			if i == len(list) {
				if covered(need, list, x) {
					best = sum
				}
				return
			}
			for x[i] = 0; x[i] <= 4; x[i]++ {
				try(i+1, sum+x[i]*cost[i])
			}
			x[i] = 0
		}
		try(0, 0)
		p, err := Solve(need, list, cost, 5000)
		if err != nil || p.Cost != best || !p.Best || p.Bound != best || !covered(need, list, p.Count) {
			t.Fatalf("%+v %v, and the best is %d. need %v shifts %v cost %v", p, err, best, need, list, cost)
		}
		if p.Nodes > 1 {
			halves++
		}
		// Stopped early, it still covers everything, holds no shift for nothing, and knows how good it is.
		q, err := Solve(need, list, cost, 1)
		if err != nil || !covered(need, list, q.Count) || q.Cost < best || q.Bound > best || q.Best && q.Cost != best {
			t.Fatalf("%+v %v, and the best is %d", q, err, best)
		}
		if !q.Best {
			stopped++
		}
		for i := range q.Count {
			if q.Count[i]--; q.Count[i] >= 0 && covered(need, list, q.Count) {
				t.Fatalf("shift %d is not needed", i)
			}
			q.Count[i]++
		}
	}
	if halves < 100 || stopped < 50 {
		t.Error("the cases are too easy:", halves, stopped)
	}
}

func TestARealWeek(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	list, cost := all([]int{5, 6, 7, 8, 9, 10, 11, 12, 14, 15, 16, 17, 18, 19, 20, 22}, 8, 10, 12)
	for range 6 {
		need := week(func(h int) int {
			d := h % 24
			n := 2
			if d >= 8 && d < 22 {
				n = 5
			}
			if d >= 11 && d < 18 {
				n = 7
			}
			return n + r.IntN(2)
		})
		sum := 0
		for _, n := range need {
			sum += n
		}
		from := time.Now()
		p, err := Solve(need, list, cost, 400)
		if err != nil || !covered(need, list, p.Count) || p.Bound < sum || float64(p.Cost) > 1.02*float64(p.Bound) {
			t.Fatalf("%+v %v", p, err)
		}
		t.Logf("%d hours needed, %d planned, bound %d, best %v, %d nodes, %s", sum, p.Cost, p.Bound, p.Best, p.Nodes, time.Since(from).Round(time.Millisecond))
	}
}
