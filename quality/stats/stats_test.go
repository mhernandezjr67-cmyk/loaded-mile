package stats

import (
	"math"
	"math/rand/v2"
	"testing"
)

func near(t *testing.T, what string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("%s: %.12f, want %.12f", what, got, want)
	}
}

// The numbers wanted come from R: prop.test(x, n, correct=FALSE)$conf.int and pbinom.
func TestAgainstR(t *testing.T) {
	for _, c := range []struct {
		met, of                int
		low, high, p, few, big float64
	}{
		{0, 5, 0.000000000000, 0.434482464783, 0.3, 0.168070000000, 1.000000000000},
		{5, 5, 0.565517535217, 1.000000000000, 0.9, 1.000000000000, 0.590490000000},
		{3, 10, 0.107791267406, 0.603221852539, 0.5, 0.171875000000, 0.945312500000},
		{47, 120, 0.308991969723, 0.481062183001, 0.55, 0.000352868722, 0.999822506191},
		{299, 300, 0.981363306305, 0.999411342278, 0.9, 1.000000000000, 0.000000000001},
		{1, 1, 0.206549314377, 1.000000000000, 0.2, 1.000000000000, 0.200000000000},
		{812, 1000, 0.786606812589, 0.835005290116, 0.8, 0.838451106585, 0.181984590566},
	} {
		l, h := Range(c.met, c.of)
		near(t, "low", l, c.low)
		near(t, "high", h, c.high)
		f, m := Tail(c.met, c.of, c.p)
		near(t, "fewer", f, c.few)
		near(t, "more", m, c.big)
	}
}

// With nothing going on, a false alarm has to be rare.
func TestFalseAlarms(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 1))
	draw := func(n int, p float64) Point {
		m := 0
		for range n {
			if r.Float64() < p {
				m++
			}
		}
		return Point{m, n}
	}
	runs, false_, seen := 20000, 0, 0
	for range runs {
		p, n := 0.3+0.6*r.Float64(), 5+r.IntN(60)
		var a []Point
		for range 13 {
			a = append(a, draw(n, p))
		}
		if Signal(a) != "" {
			false_++
		}
		a[12] = draw(n+20, p-0.28)
		if Signal(a) == "down" {
			seen++
		}
	}
	if share := float64(false_) / float64(runs); share > 0.02 {
		t.Errorf("%.2f%% false alarms", share*100)
	}
	if share := float64(seen) / float64(runs); share < 0.4 {
		t.Errorf("a fall of 28 points was seen %.0f%% of the time", share*100)
	}
	t.Logf("false alarms %.2f%%, falls seen %.0f%%", float64(false_)/float64(runs)*100, float64(seen)/float64(runs)*100)
}
