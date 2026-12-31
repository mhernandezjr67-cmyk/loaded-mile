// Package cover finds the shifts that give every hour of the week the crews it needs, with the least crew time.
//
// It is an integer program: so many of each possible shift, every hour covered, the smallest sum. The linear program is
// solved through its dual by the simplex method, and branch and bound makes the numbers whole. The answer is checked with whole
// numbers afterwards, so a rounding error can never give a plan with a hole in it.
package cover

import (
	"errors"
	"math"
	"slices"
)

// Hours is one week.
const Hours = 168

// Shift is a kind of shift: it starts at an hour of the week (0 is Sunday, midnight) and runs so many hours, over the end of
// the week when it has to.
type Shift struct {
	Start int `json:"start"`
	Long  int `json:"hours"`
}

func (s Shift) Covers(h int) bool { return ((h-s.Start)%Hours+Hours)%Hours < s.Long }

// Plan is an answer: how many of each shift.
type Plan struct {
	Count []int // for each shift that was offered
	Cost  int   // in the units of the caller
	Bound int   // no plan can cost less than this
	Best  bool  // Cost == Bound: nobody can do better
	Nodes int
}

var ErrNone = errors.New("no mix of these shifts covers every hour that needs a crew")

// Solve covers need[h] crews in each hour. cost[i] is the price of one shift i, above zero.
func Solve(need []int, shifts []Shift, cost []int, nodes int) (*Plan, error) {
	for h, n := range need {
		if n > 0 && !slices.ContainsFunc(shifts, func(s Shift) bool { return s.Covers(h) }) {
			return nil, ErrNone
		}
	}
	step := 0 // every sum is a multiple of this, which makes the bound sharper
	for _, c := range cost {
		step = gcd(step, c)
	}
	best := &Plan{Cost: math.MaxInt}
	take := func(x []int) {
		x = slices.Clone(x)
		trim(need, shifts, cost, x)
		sum := 0
		for i, n := range x {
			sum += n * cost[i]
		}
		if covered(need, shifts, x) && sum < best.Cost {
			best.Count, best.Cost = x, sum
		}
	}
	type node struct {
		low, high []int // so many at least, at most (-1: no end)
		bound     int
	}
	free := make([]int, len(shifts))
	for i := range free {
		free[i] = -1
	}
	open := []node{{make([]int, len(shifts)), free, 0}}
	root, seen := 0, 0
	for len(open) > 0 && seen < nodes {
		// The node with the smallest bound first, so that the bound of the whole search rises as fast as it can.
		k := 0
		for i := range open {
			if open[i].bound < open[k].bound {
				k = i
			}
		}
		n := open[k]
		open = slices.Delete(open, k, k+1)
		if n.bound >= best.Cost {
			continue
		}
		seen++
		x, value, ok := relax(need, shifts, cost, n.low, n.high)
		if !ok {
			continue
		}
		bound := int(math.Ceil((value-1e-6)/float64(step))) * step
		if seen == 1 {
			root = bound
		}
		if bound >= best.Cost {
			continue
		}
		up := make([]int, len(x))
		split, far := -1, 1e-6
		for i, v := range x {
			up[i] = int(math.Ceil(v - 1e-6))
			if d := math.Abs(v - math.Round(v)); d > far {
				split, far = i, d
			}
		}
		take(up)
		if split < 0 {
			continue
		}
		for _, more := range []bool{true, false} {
			c := node{slices.Clone(n.low), slices.Clone(n.high), bound}
			if more {
				c.low[split] = int(math.Floor(x[split])) + 1
			} else {
				c.high[split] = int(math.Floor(x[split]))
			}
			open = append(open, c)
		}
	}
	if best.Cost == math.MaxInt {
		return nil, ErrNone
	}
	best.Bound, best.Nodes = best.Cost, seen
	for _, n := range open {
		best.Bound = min(best.Bound, max(n.bound, root))
	}
	best.Best = best.Bound == best.Cost
	return best, nil
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func covered(need []int, shifts []Shift, x []int) bool {
	for h, n := range need {
		for i, s := range shifts {
			if s.Covers(h) {
				n -= x[i]
			}
		}
		if n > 0 {
			return false
		}
	}
	return true
}

// Have counts the crews of each hour.
func Have(shifts []Shift, x []int) []int {
	out := make([]int, Hours)
	for i, s := range shifts {
		for k := range s.Long {
			out[(s.Start+k)%Hours] += x[i]
		}
	}
	return out
}

// trim takes shifts away that nobody needs, the dearest first.
func trim(need []int, shifts []Shift, cost, x []int) {
	have := Have(shifts, x)
	order := make([]int, len(shifts))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cost[b] - cost[a] })
	for _, i := range order {
		for x[i] > 0 {
			spare := true
			for k := range shifts[i].Long {
				h := (shifts[i].Start + k) % Hours
				spare = spare && have[h] > need[h]
			}
			if !spare {
				break
			}
			x[i]--
			for k := range shifts[i].Long {
				have[(shifts[i].Start+k)%Hours]--
			}
		}
	}
}

// relax solves the program without asking for whole numbers. The dual is feasible at zero, so the simplex method can start
// there: a row for each shift, a column for each hour, and one more column for each shift with a most.
func relax(need []int, shifts []Shift, cost, low, high []int) (x []float64, value float64, ok bool) {
	base := 0.0
	rest := make([]float64, Hours)
	for h := range rest {
		rest[h] = float64(need[h])
	}
	for i, n := range low {
		if high[i] >= 0 && high[i] < n {
			return nil, 0, false
		}
		base += float64(n * cost[i])
		for k := range shifts[i].Long {
			rest[(shifts[i].Start+k)%Hours] -= float64(n)
		}
	}
	var most []int
	for i, n := range high {
		if n >= 0 {
			most = append(most, i)
		}
	}
	m, n := len(shifts), Hours+len(most)
	// The table holds the columns of the dual, then one slack for each shift, then the right side.
	t := make([][]float64, m+1)
	for i := range t {
		t[i] = make([]float64, n+m+1)
	}
	for i, s := range shifts {
		for k := range s.Long {
			t[i][(s.Start+k)%Hours] = 1
		}
		t[i][n+i], t[i][n+m] = 1, float64(cost[i])
	}
	for h := range Hours {
		t[m][h] = -rest[h]
	}
	for k, i := range most {
		t[i][Hours+k] = -1
		t[m][Hours+k] = float64(high[i] - low[i])
	}
	in := make([]int, m)
	for i := range in {
		in[i] = n + i
	}
	const eps = 1e-9
	for round := 0; ; round++ {
		if round > 50000 {
			return nil, 0, false
		}
		col := -1
		if round < 5000 { // the steepest column, and after many rounds the first one, which cannot go in a circle
			for j := range n + m {
				if t[m][j] < -eps && (col < 0 || t[m][j] < t[m][col]) {
					col = j
				}
			}
		} else {
			for j := range n + m {
				if t[m][j] < -eps {
					col = j
					break
				}
			}
		}
		if col < 0 {
			break
		}
		row := -1
		for i := range m {
			if t[i][col] > eps {
				if row < 0 {
					row = i
					continue
				}
				a, b := t[i][n+m]/t[i][col], t[row][n+m]/t[row][col]
				if a < b-eps || a < b+eps && in[i] < in[row] {
					row = i
				}
			}
		}
		if row < 0 { // the dual has no end, so nothing covers the need
			return nil, 0, false
		}
		p := t[row][col]
		for j := range t[row] {
			t[row][j] /= p
		}
		for i := range t {
			if f := t[i][col]; i != row && (f > eps || f < -eps) {
				for j, v := range t[row] {
					t[i][j] -= f * v
				}
			}
		}
		in[row] = col
	}
	x = make([]float64, m)
	for i := range x {
		x[i] = math.Max(t[m][n+i], 0) + float64(low[i])
	}
	return x, t[m][n+m] + base, true
}
