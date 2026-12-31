package stat

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
)

func TestStudent(t *testing.T) {
	for _, r := range studentRef {
		if got := Student(r[0], r[1]); math.Abs(got-r[2]) > 1e-8*math.Abs(r[2]) {
			t.Errorf("Student(%v, %v) = %.12f, want %.12f", r[0], r[1], got, r[2])
		}
	}
}

// By hand: four units drawn of 100, overpaid 0, 100, 200 and 300 dollars.
// Mean 150, variance 50000/3, so the total is 15,000 and its standard error is
// 100 * sqrt(16666.67/4 * 0.96) = 6324.56.
func TestByHand(t *testing.T) {
	s := Stratum{Units: 100, PaidCents: 100 * 40000}
	for i, o := range []int64{0, 10000, 20000, 30000} {
		s.Sample = append(s.Sample, Unit{ID: fmt.Sprint(i), PaidCents: 40000, OverCents: o})
	}
	e, err := Work([]Stratum{s}, Manual)
	if err != nil {
		t.Fatal(err)
	}
	if e.PointCents != 1500000 || e.ErrorCents != 632456 || e.Freedom != 3 {
		t.Fatalf("%+v", e)
	}
	if want := int64(math.Round(1500000 - 1.637744353696210*632455.532)); e.LowerCents != want {
		t.Fatalf("lower limit %d, want %d", e.LowerCents, want)
	}
	// Every claim paid the same, so the share of the dollars gives the same estimate.
	r, err := Work([]Stratum{s}, Method{Ratio: true, Confidence: .9})
	if err != nil || r.PointCents != e.PointCents || r.LowerCents != e.LowerCents {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestEverythingLookedAt(t *testing.T) {
	s := Stratum{Units: 2, Sample: []Unit{{OverCents: 5}, {OverCents: 8}}}
	e, err := Work([]Stratum{s}, Manual)
	if err != nil || e.PointCents != 13 || e.LowerCents != 13 {
		t.Fatalf("%+v %v", e, err)
	}
}

func TestRefuses(t *testing.T) {
	for _, s := range [][]Stratum{
		{{Units: 5}},
		{{Units: 1, Sample: make([]Unit, 2)}},
		{{Units: 5, Sample: make([]Unit, 1)}},
	} {
		if _, err := Work(s, Manual); err == nil {
			t.Errorf("%+v was accepted", s)
		}
	}
}

// The limit has to do what it promises: below the truth about nine times in ten.
// Overpayments on claims are mostly zero and otherwise the whole claim, which is
// far from a normal curve, so this is the honest check.
func TestCoverage(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	frame := make([]Unit, 2000)
	truth := int64(0)
	for i := range frame {
		frame[i] = Unit{ID: fmt.Sprint(i), PaidCents: 25000 + r.Int64N(40000)}
		if r.Float64() < .4 {
			frame[i].OverCents = frame[i].PaidCents
			truth += frame[i].OverCents
		}
	}
	below, rounds := 0, 4000
	for range rounds {
		s := Stratum{Units: len(frame)}
		for _, i := range r.Perm(len(frame))[:60] {
			s.Sample = append(s.Sample, frame[i])
		}
		e, err := Work([]Stratum{s}, Manual)
		if err != nil {
			t.Fatal(err)
		}
		if e.LowerCents <= truth {
			below++
		}
	}
	got := float64(below) / float64(rounds)
	t.Logf("below the truth %.1f%% of the time", got*100)
	if got < .88 || got > .93 {
		t.Fatalf("below the truth %.3f of the time, want about 0.90", got)
	}
}

func TestExplain(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	s := Stratum{Units: 1500, PaidCents: 1500 * 41000}
	for i := range 40 {
		u := Unit{ID: fmt.Sprint(i), PaidCents: 25000 + r.Int64N(40000)}
		if r.Float64() < .4 {
			u.OverCents = u.PaidCents
		}
		s.Sample = append(s.Sample, u)
	}
	for _, m := range []Method{Manual, {Confidence: .95}, {Ratio: true, Confidence: .9, Normal: true}} {
		e, _ := Work([]Stratum{s}, m)
		f := Explain([]Stratum{s}, e.LowerCents)
		if len(f) == 0 || f[0].Method != m || f[0].Point {
			t.Errorf("%v: found %v", m, f)
		}
	}
	e, _ := Work([]Stratum{s}, Manual)
	if f := Explain([]Stratum{s}, e.PointCents); len(f) == 0 || !f[0].Point {
		t.Errorf("the point estimate was not seen: %v", f)
	}
	if f := Explain([]Stratum{s}, e.PointCents*3); len(f) != 0 {
		t.Errorf("found a way to a figure that has none: %v", f)
	}
}

func TestDraw(t *testing.T) {
	var ids, back []string
	for i := range 500 {
		ids = append(ids, fmt.Sprintf("c-%03d", i))
	}
	for i := range ids {
		back = append(back, ids[len(ids)-1-i])
	}
	a, err := Draw(ids, 30, "2027-01-04 audits")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Draw(back, 30, "2027-01-04 audits")
	for i := range a {
		if a[i] != b[i] {
			t.Fatal("the order of the list changed the draw")
		}
	}
	hits := map[string]int{}
	for i := range 2000 {
		p, _ := Draw(ids[:50], 10, fmt.Sprint(i))
		for _, x := range p {
			hits[x.ID]++
		}
	}
	chi := 0.0
	for _, id := range ids[:50] {
		d := float64(hits[id]) - 400
		chi += d * d / 400
	}
	if chi > 85 { // 49 degrees of freedom, and drawing without putting back lowers it
		t.Fatalf("not even: %.1f", chi)
	}
	if _, err := Draw([]string{"a", "a"}, 1, "x"); err == nil {
		t.Error("the same unit twice was accepted")
	}
}
