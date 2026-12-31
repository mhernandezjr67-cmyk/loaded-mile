package calc

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func TestShare(t *testing.T) {
	for _, x := range []struct {
		cents  int64
		months int
		share  int
		want   []int64
	}{{-5, 1, 5000, []int64{-3}}, {5, 1, 5000, []int64{3}}, {-101, 2, 10000, []int64{-51, -50}}, {100, 0, 10000, []int64{100}}} {
		if got := ByMonth(x.cents, x.months, x.share); !slices.Equal(got, x.want) {
			t.Errorf("ByMonth(%d, %d, %d) = %v, not %v", x.cents, x.months, x.share, got, x.want)
		}
	}
	for _, x := range []struct {
		total   int64
		weights []int64
		want    []int64
	}{{100, []int64{1, 1, 1}, []int64{34, 33, 33}}, {100, []int64{0, 0}, []int64{50, 50}}, {-100, []int64{1, 1, 1}, []int64{-34, -33, -33}}, {5, []int64{0, 7}, []int64{0, 5}}, {7, nil, []int64{}}, {1, []int64{1, 2}, []int64{0, 1}},
		{9_000_000_000_000_000, []int64{4_000_000_000_000_000, 4_000_000_000_000_000}, []int64{4_500_000_000_000_000, 4_500_000_000_000_000}}} {
		if got := share(x.total, x.weights); !slices.Equal(got, x.want) {
			t.Errorf("share(%d, %v) = %v, not %v", x.total, x.weights, got, x.want)
		}
	}
}

// Random makes up a month. The other test package uses it, too.
func Random(r *rand.Rand) *Month {
	m := &Month{Duty: map[string]int64{}}
	pools := []string{"emergency", "planned", "event"}[:1+r.IntN(3)]
	for _, p := range pools {
		if r.IntN(8) > 0 {
			m.Duty[p] = r.Int64N(60000)
		}
	}
	for range r.IntN(30) {
		l := Line{Kind: Kinds[r.IntN(len(Kinds))].Key, Cents: r.Int64N(9_000_000)}
		if r.IntN(3) == 0 {
			l.Pool = pools[r.IntN(len(pools))]
		}
		if r.IntN(15) == 0 {
			l.Cents = -l.Cents / 10
		}
		m.Lines = append(m.Lines, l)
	}
	for i := range r.IntN(60) {
		c := Call{ID: string(rune('A'+i/26)) + string(rune('a'+i%26)), Pool: pools[r.IntN(len(pools))], Minutes: r.Int64N(200), Empty: r.Int64N(300)}
		if r.IntN(4) > 0 {
			c.Level, c.Miles, c.Charge = Levels[r.IntN(len(Levels))], r.Int64N(600), 50000+r.Int64N(200000)
		}
		if r.IntN(3) == 0 {
			c.Contract = []string{"H1", "H2"}[r.IntN(2)]
		}
		if r.IntN(2) == 0 {
			c.Paid = r.Int64N(100000)
		} else {
			c.Open = c.Charge
		}
		m.Calls = append(m.Calls, c)
	}
	return m
}

// The order things come in changes nothing.
func TestOrder(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 500 {
		m := Random(r)
		a := Work(m)
		m.Calls, m.Lines = slices.Clone(m.Calls), slices.Clone(m.Lines)
		r.Shuffle(len(m.Calls), func(i, j int) { m.Calls[i], m.Calls[j] = m.Calls[j], m.Calls[i] })
		r.Shuffle(len(m.Lines), func(i, j int) { m.Lines[i], m.Lines[j] = m.Lines[j], m.Lines[i] })
		b := Work(m)
		for id := range a.Of {
			if *a.Of[id] != *b.Of[id] {
				t.Fatalf("%s: %+v or %+v", id, a.Of[id], b.Of[id])
			}
		}
	}
}

// At the floor price every level brings back what it cost, and hardly more.
func TestFloor(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	n := 0
	for range 3000 {
		m := Random(r)
		d := Work(m)
		f := FloorOf(m.Calls, d.Of)
		cost, brings, rides := map[string]int64{}, map[string]int64{}, map[string]int64{}
		for _, c := range m.Calls {
			if c.Carried() {
				cost[c.Level] += d.Of[c.ID].All
				brings[c.Level] += f.Base[c.Level]*10 + f.Mile*c.Miles
				rides[c.Level]++
			}
		}
		for k := range cost {
			n++
			if f.Mile < 0 || f.Base[k] < 0 || brings[k] < cost[k]*10 || cost[k] > 0 && f.Base[k] > 0 && brings[k] > cost[k]*10+rides[k]*10 {
				t.Fatalf("%s: %d tenths come in for %d cents: %+v", k, brings[k], cost[k], f)
			}
		}
	}
	t.Logf("%d prices", n)
}

// The lowest price is the lowest: one cent less loses money, and it does not itself.
func TestWeigh(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	seen := map[string]int{}
	for range 200000 {
		o := &Offer{Rides: 1 + r.IntN(200), Miles: r.Int64N(500), Empty: r.Int64N(300), Minutes: 20 + r.Int64N(200), Base: r.Int64N(90000), Mile: r.Int64N(2000)}
		te := &Terms{MileTenths: r.Int64N(200000), Things: r.Int64N(5000), Call: r.Int64N(5000), ChargeBps: r.Int64N(900), EmptyCalls: r.Int64N(400), Duty: r.Int64N(90000), Hourly: r.Int64N(20000), PerMinute: r.Int64N(400000), OverheadBps: r.Int64N(4000)}
		te.Busy = r.Int64N(te.Duty + 1)
		if te.Duty > 0 {
			te.Best = min(10000, te.Busy*10000/te.Duty+r.Int64N(3000))
		}
		a := Weigh(o, te)
		seen[a.Verdict]++
		if a.Leaves != a.Brings-a.Adds-a.HoursCost || (a.Verdict == Loses) != (a.Leaves < 0) {
			t.Fatalf("%+v", a)
		}
		slack := int64(o.Rides) + 2 // a cent of rounding for each ride's fee
		p := *o
		p.Base = a.LowestBase
		if b := Weigh(&p, te); b.Leaves < -slack {
			t.Fatalf("the lowest price %d still loses %d: %+v %+v", a.LowestBase, b.Leaves, o, te)
		}
		if p.Base = a.LowestBase - 2; p.Base > 0 {
			if b := Weigh(&p, te); b.Leaves > slack {
				t.Fatalf("a lower price than %d still leaves %d: %+v", a.LowestBase, b.Leaves, o)
			}
		}
		p.Base = a.FullBase
		if b := Weigh(&p, te); b.AfterFull < -2*slack {
			t.Fatalf("the full price %d still loses %d: %+v %+v", a.FullBase, b.AfterFull, o, te)
		}
		if a.HoursCost == 0 && te.PerMinute > 0 && a.FullShare < a.Adds {
			t.Fatal("a full share under what the rides add")
		}
	}
	if len(seen) != 3 {
		t.Fatal(seen)
	}
	t.Log(seen)
}

func TestVerdicts(t *testing.T) {
	c := Cost{All: 50000, Gone: [GoneCount]int64{10000, 25000, 15000}}
	for _, x := range []struct {
		n    int
		paid int64
		want string
	}{{9, 1, TooFew}, {10, 9999, Loses}, {10, 10000, Helps}, {10, 49999, Helps}, {10, 50000, Earns}} {
		s := &Sum{}
		for range x.n {
			s.Add(&Call{Level: "A0428", Paid: x.paid}, &c)
		}
		s.Add(&Call{Level: "A0428", Open: 1}, &c)
		s.Add(&Call{}, nil)
		if s.Judge(); s.Verdict != x.want || s.Waiting != 1 || s.Empty != 1 {
			t.Errorf("%+v is %s", x, s.Verdict)
		}
	}
	// 100 rides bring $400 and add $100. $24,000 a month stay, so 80 rides are enough.
	s := &Sum{Rides: 100, Settled: 100, Got: 4_000_000, Cost: Cost{Gone: [GoneCount]int64{1_000_000, 2_000_000, 1_000_000}}, SettledCost: Cost{Gone: [GoneCount]int64{1_000_000}}}
	if e := EvenOf(s, 600_000, 1); e.Need != 80 || e.Rides != 100 || e.Hopeless {
		t.Errorf("%+v", e)
	}
	s.Got = 900_000
	if e := EvenOf(s, 600_000, 1); !e.Hopeless || e.Need != 0 {
		t.Errorf("%+v", e)
	}
}
