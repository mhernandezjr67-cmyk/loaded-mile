package stand

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
	_ "time/tzdata"
)

var zone, _ = time.LoadLocation("America/Chicago")

func TestLearnSpeed(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 1))
	var ways []Way
	for range 3000 {
		m := .3 + r.Float64()*12
		ways = append(ways, Way{m, 2.5 + 2.1*m + r.NormFloat64()*2})
	}
	for i := range 300 { // one in ten is nonsense
		ways[i*10].Minutes = r.Float64() * 170
	}
	s := Learn(ways)
	if math.Abs(s.PerMile-2.1) > .08 || math.Abs(s.Fixed-2.5) > .5 || s.Rides < 2900 {
		t.Errorf("%+v", s)
	}
	same := make([]Way, 500)
	for i := range same {
		same[i] = Way{3, 9}
	}
	for what, x := range map[string][]Way{"few": ways[:50], "none": nil, "all alike": same} {
		if got := Learn(x); got != Assumed {
			t.Errorf("%s: %+v", what, got)
		}
	}
	for i := range ways {
		ways[i].Minutes = 100 - 5*ways[i].Miles
	}
	if got := Learn(ways); got != Assumed {
		t.Errorf("longer ways that take less time: %+v", got)
	}
	if s.Minutes(Point{31, -98}, Point{31, -98}) != 0 || math.Abs(Miles(Point{31, -98}, Point{32, -98})-69.09) > .05 { // a degree is 69 miles
		t.Error("miles")
	}
}

// Small maps are also tried in every possible way.
func TestTheListIsTheBest(t *testing.T) {
	r := rand.New(rand.NewPCG(2, 2))
	worst, exact := 1.0, 0
	const rounds = 400
	for range rounds {
		m := &Map{Calls: 40}
		n, k := 3+r.IntN(4), 2+r.IntN(3)
		for range n {
			in := make([]bool, m.Calls)
			for c := range in {
				in[c] = r.IntN(3) == 0
			}
			m.In = append(m.In, in)
		}
		tail := []float64{1}
		for len(tail) < k {
			tail = append(tail, tail[len(tail)-1]*r.Float64())
		}
		best, list := 0.0, make([]int, k)
		var try func(i int)
		try = func(i int) {
			if i == k {
				best = max(best, m.score(list, tail))
				return
			}
			for list[i] = range n {
				try(i + 1)
			}
		}
		try(0)
		got := m.score(m.Order(tail), tail)
		if got > best+1e-9 {
			t.Fatal("better than the best")
		}
		if got > best-1e-9 {
			exact++
		}
		worst = min(worst, got/best)
	}
	t.Logf("%d of %d are the best there is, the worst has %.3f of it", exact, rounds, worst)
	if exact < rounds*9/10 || worst < .97 {
		t.Error("the search is not good enough")
	}
	m := &Map{Calls: 4, In: [][]bool{{true, true, false, false}, {false, true, true, false}, {false, false, false, true}}}
	if got := m.Share([]int{0, 1}); got != .75 {
		t.Error(got)
	}
	if got := m.score([]int{0, 1}, []float64{1, .5}); math.Abs(got-(2+.5+.05)) > 1e-12 { // the second reaches one new call and one again
		t.Error(got)
	}
	if (&Map{Calls: 3}).Order([]float64{1}) != nil || (&Map{In: [][]bool{{}}}).Order([]float64{1}) != nil || (&Map{}).Share(nil) != 0 {
		t.Error("nothing to choose from")
	}
	if p := []Part{{From: 7}, {From: 19}}; partOf(p, 3) != 1 || partOf(p, 7) != 0 || partOf(p, 18) != 0 || partOf(p, 19) != 1 {
		t.Error("parts of the day")
	}
}

// plainTry is the same trial again, second by second, with nothing left out for speed.
func plainTry(jobs []Job, duties []Duty, how How, r Rules, start time.Time, seconds int) (reached, none, never, moves int, miles float64, took []float64) {
	type unit struct {
		busyTo, there int // seconds
		left          int
		from, to      Point
		spot          int
		drove         bool // its way is counted
	}
	units := make([]*unit, len(duties)) // nil: not on duty
	sec := func(t time.Time) int { return int(t.Sub(start).Seconds()) }
	waits := make([]bool, len(jobs))
	done := make([]bool, len(jobs))
	where := func(u *unit, now int) Point {
		if now >= u.there {
			return u.to
		}
		x := float64(now-u.left) / float64(u.there-u.left)
		return Point{u.from.Lat + x*(u.to.Lat-u.from.Lat), u.from.Lon + x*(u.to.Lon-u.from.Lon)}
	}
	hour := -1
	for now := range seconds {
		changed := false
		clock := start.Add(time.Duration(now) * time.Second)
		for i, d := range duties {
			if u := units[i]; u != nil {
				if u.busyTo == now {
					u.busyTo, u.spot, u.from, u.left, u.there, changed = 0, -2, u.to, now, now, true
				}
				if u.busyTo == 0 && now >= sec(d.To) {
					miles += Miles(u.from, where(u, now))
					units[i], changed = nil, true
				}
			} else if sec(d.From) == now {
				units[i], changed = &unit{spot: -2, from: d.Base, to: d.Base, left: now, there: now}, true
			}
		}
		give := func(i int) bool {
			j := jobs[i]
			best := -1
			for k, u := range units {
				if u != nil && u.busyTo == 0 && (best < 0 || Miles(where(u, now), j.From) < Miles(where(units[best], now), j.From)-1e-12) {
					best = k
				}
			}
			if best < 0 {
				return false
			}
			u := units[best]
			at := where(u, now)
			miles += Miles(u.from, at)
			way := r.Speed.Minutes(at, j.From)
			if j.Emergency {
				way = r.Turnout + r.Lights*way
			}
			s := int(math.Round(way * 60))
			if j.Emergency {
				x := float64(now-sec(j.At)+s) / 60
				if took = append(took, x); x <= r.Most {
					reached++
				}
			}
			u.busyTo, u.to = now+s+int(j.Rest.Seconds()), j.To
			done[i], waits[i] = true, false
			return true
		}
		queue := func() {
			for _, first := range []bool{true, false} {
				for i := range jobs {
					if waits[i] && jobs[i].Emergency == first && !give(i) {
						return
					}
				}
			}
		}
		if changed {
			queue()
		}
		for i, j := range jobs {
			if sec(j.At) == now {
				changed = true
				if j.Emergency && !slices.ContainsFunc(units, func(u *unit) bool { return u != nil && u.busyTo == 0 }) {
					none++
				}
				waits[i] = true
				queue()
			}
		}
		if h := clock.In(r.Zone).Hour(); h != hour {
			hour, changed = h, true
		}
		if !changed {
			continue
		}
		var free []*unit
		for _, u := range units {
			if u != nil && u.busyTo == 0 {
				free = append(free, u)
			}
		}
		go_ := func(u *unit, spot int, base Point) {
			to := base
			if spot >= 0 {
				to = r.Spots[spot].Point
			}
			at := where(u, now)
			u.from, u.to, u.left, u.there, u.spot = at, to, now, now+int(math.Round(60*r.Speed.Minutes(at, to))), spot
		}
		if how == Home {
			for i, u := range units {
				if u != nil && u.busyTo == 0 && u.spot == -2 {
					go_(u, -1, duties[i].Base)
				}
			}
			continue
		}
		var list []int
		for _, p := range r.Parts {
			if hour >= p.From {
				list = p.List
			}
		}
		if list == nil {
			list = r.Parts[len(r.Parts)-1].List
		}
		taken := make([]bool, len(free))
		var holes []int
		for _, s := range list[:min(len(free), len(list))] {
			k := -1
			for i, u := range free {
				if k < 0 && !taken[i] && u.spot == s {
					k = i
				}
			}
			if k >= 0 {
				taken[k] = true
			} else {
				holes = append(holes, s)
			}
		}
		fill := func(new bool) {
			for len(holes) > 0 {
				k := -1
				p := r.Spots[holes[0]].Point
				for i, u := range free {
					if !taken[i] && (u.spot == -2) == new && (k < 0 || Miles(where(u, now), p) < Miles(where(free[k], now), p)-1e-12) {
						k = i
					}
				}
				if k < 0 {
					return
				}
				if !new {
					miles += Miles(free[k].from, where(free[k], now))
					moves++
				}
				go_(free[k], holes[0], Point{})
				taken[k], holes = true, holes[1:]
			}
		}
		fill(true)
		for i, u := range units {
			if u != nil && u.busyTo == 0 && u.spot == -2 {
				go_(u, -1, duties[i].Base)
			}
		}
		if how == Move {
			fill(false)
		}
	}
	for i, j := range jobs {
		if waits[i] && j.Emergency {
			never++
		}
	}
	slices.Sort(took)
	return
}

func TestTheTrialAgainstAPlainOne(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 3))
	start := time.Date(2026, 6, 3, 0, 0, 0, 0, zone)
	point := func() Point { return Point{31 + r.Float64()*.15, -98 + r.Float64()*.15} }
	var reached, moves, none, never int
	for round := range 240 {
		x := Rules{Speed: Speed{Fixed: 1, PerMile: 2}, Lights: .8, Turnout: 1, Most: 9, Zone: zone, Parts: []Part{{From: 5}, {From: 13}}}
		for range 6 {
			x.Spots = append(x.Spots, Spot{Point: point()})
		}
		for p := range x.Parts {
			for range r.IntN(5) + 1 {
				x.Parts[p].List = append(x.Parts[p].List, r.IntN(6))
			}
		}
		used := map[int]bool{}
		at := func(most int) time.Time { // never two things in the same second
			for {
				if s := r.IntN(most); !used[s] {
					used[s] = true
					return start.Add(time.Duration(s) * time.Second)
				}
			}
		}
		var jobs []Job
		var duties []Duty
		for range 5 + r.IntN(40) {
			jobs = append(jobs, Job{At: at(20 * 3600), Rest: time.Duration(300+r.IntN(4000)) * time.Second, From: point(), To: point(), Emergency: r.IntN(4) > 0})
		}
		for range 3 + r.IntN(8) {
			from := at(18 * 3600)
			duties = append(duties, Duty{From: from, To: from.Add(time.Duration(3600+r.IntN(12*3600)) * time.Second), Base: x.Spots[r.IntN(6)].Point})
		}
		slices.SortFunc(jobs, func(a, b Job) int { return a.At.Compare(b.At) })
		slices.SortFunc(duties, func(a, b Duty) int { return a.From.Compare(b.From) }) // of two at one place the one that began first goes
		how := How(round % 3)
		mixed := slices.Clone(jobs)
		slices.Reverse(mixed)
		got := Try(mixed, duties, how, x)
		a, b, c, d, miles, took := plainTry(jobs, duties, how, x, start, 40*3600)
		mid := 0.0
		if n := len(took); n > 0 && c == 0 {
			mid = took[(n+1)/2-1]
			if math.Abs(got.Middle-mid) > 1e-9 {
				t.Fatalf("round %d: half within %v, plainly %v", round, got.Middle, mid)
			}
		}
		if got.Reached != a || got.NoneFree != b || got.Never != c || got.Moves != d || math.Abs(got.Miles-miles) > 1e-6 {
			t.Fatalf("round %d, %d: %+v, and plainly reached %d, none free %d, never %d, moves %d, miles %f", round, how, got, a, b, c, d, miles)
		}
		reached, none, never, moves = reached+a, none+b, never+c, moves+d
	}
	if reached < 500 || none < 300 || never < 50 || moves < 200 {
		t.Error("the cases are too easy", reached, none, never, moves)
	}
}

func TestHowOftenSoManyAreFree(t *testing.T) {
	day := time.Date(2026, 6, 3, 0, 0, 0, 0, zone)
	h := func(x float64) time.Time { return day.Add(time.Duration(x * float64(time.Hour))) }
	p := Point{31, -98}
	x := Rules{Spots: []Spot{{Point: p}}, Parts: []Part{{From: 6, List: []int{0}}, {From: 18, List: []int{0}}}, Speed: Assumed, Lights: 1, Most: 9, Zone: zone}
	r := Try([]Job{{At: h(8), Rest: 3 * time.Hour, From: p, To: p, Emergency: true}}, []Duty{{h(6), h(18), p}, {h(6), h(24), p}}, Fill, x)
	// From six to eighteen two are there, three hours of twelve one of them is out. Then one, until midnight.
	if len(r.Tail) != 2 || len(r.Tail[0]) != 2 || r.Tail[0][0] != 1 || math.Abs(r.Tail[0][1]-.75) > 1e-9 || len(r.Tail[1]) != 1 || r.Tail[1][0] != 1 || r.Reached != 1 || r.Middle != 0 {
		t.Errorf("%+v", r)
	}
}
