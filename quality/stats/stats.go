// Package stats has the little arithmetic that a quality report needs to not mislead:
// how sure a percent is, and whether a month is out of the ordinary.
package stats

import "math"

// Range gives the 95 percent range of a share that was met n times out of of (Wilson's
// method, which stays right for small numbers and near 0 and 100 percent).
func Range(met, of int) (low, high float64) {
	if of == 0 {
		return 0, 1
	}
	const z = 1.959963984540054
	n, p := float64(of), float64(met)/float64(of)
	mid := p + z*z/(2*n)
	half := z * math.Sqrt(p*(1-p)/n+z*z/(4*n*n))
	low, high = (mid-half)/(1+z*z/n), (mid+half)/(1+z*z/n)
	if met == 0 {
		low = 0
	}
	if met == of {
		high = 1
	}
	return low, high
}

// Tail gives the chance of met or fewer, and of met or more, out of of tries that each
// have the chance p.
func Tail(met, of int, p float64) (fewer, more float64) {
	switch {
	case of <= 0:
		return 1, 1
	case p <= 0:
		return 1, bit(met <= 0)
	case p >= 1:
		return bit(met >= of), 1
	}
	lf := func(k int) float64 { v, _ := math.Lgamma(float64(k) + 1); return v }
	all, lp, lq := lf(of), math.Log(p), math.Log1p(-p)
	for k := 0; k <= of; k++ {
		x := math.Exp(all - lf(k) - lf(of-k) + float64(k)*lp + float64(of-k)*lq)
		if k <= met {
			fewer += x
		}
		if k >= met {
			more += x
		}
	}
	return math.Min(fewer, 1), math.Min(more, 1)
}

func bit(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// Point is one month: how many charts counted, and how many met the measure.
type Point struct {
	Met int `json:"met"`
	Of  int `json:"of"`
}

// Rare is the chance on each side below which a month is called out of the ordinary:
// that of three standard deviations.
const Rare = 0.00135

// Usual gives the share over all the points together, and how many charts that is.
func Usual(points []Point) (share float64, of int) {
	met := 0
	for _, p := range points {
		met += p.Met
		of += p.Of
	}
	if of == 0 {
		return 0, 0
	}
	return float64(met) / float64(of), of
}

// Signal says whether the last point is out of the ordinary when set against the ones
// before it: "up", "down", or nothing. It takes a month too far from the usual share to
// be chance, or eight months in a row on one side of it. With fewer than 6 months or 30
// charts before it, it says nothing, because there is no usual yet.
func Signal(points []Point) string {
	if len(points) < 7 {
		return ""
	}
	last := points[len(points)-1]
	before := points[:len(points)-1]
	share, of := Usual(before)
	months := 0
	for _, p := range before {
		if p.Of > 0 {
			months++
		}
	}
	if of < 30 || months < 6 || last.Of == 0 {
		return ""
	}
	fewer, more := Tail(last.Met, last.Of, share)
	switch {
	case fewer < Rare:
		return "down"
	case more < Rare:
		return "up"
	}
	// Eight in a row are set against the months before those eight.
	const row = 8
	if len(points) < row+6 {
		return ""
	}
	run := points[len(points)-row:]
	share, of = Usual(points[:len(points)-row])
	if of < 30 {
		return ""
	}
	up, down := 0, 0
	for _, p := range run {
		if p.Of == 0 {
			return ""
		}
		s := float64(p.Met) / float64(p.Of)
		if s > share {
			up++
		} else if s < share {
			down++
		}
	}
	switch row {
	case up:
		return "up"
	case down:
		return "down"
	}
	return ""
}
