// Package stat does the arithmetic of a statistical sample of claims: the
// estimate, its lower limit, and the search for how somebody else got theirs.
//
// Money comes in as whole cents. The statistics use floating point, and a total is
// rounded to the cent only at the very end.
package stat

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// Unit is one thing that was drawn: usually a claim or a claim line.
type Unit struct {
	ID        string
	Stratum   string
	PaidCents int64
	OverCents int64 // paid too much; below zero when too little was paid
}

// Stratum is one part of the frame. A plain sample has one, with an empty name.
type Stratum struct {
	Name      string
	Units     int // in the frame
	PaidCents int64
	Sample    []Unit
}

// Method is one way to work out an estimate.
type Method struct {
	Ratio      bool    // overpaid share of the dollars paid, times all dollars paid; otherwise the mean for each unit
	Confidence float64 // one-sided: 0.90 is what the Medicare manual asks for
	Normal     bool    // the normal curve instead of Student's t
	NoFinite   bool    // leaves out the correction for drawing from a limited number
}

// Manual is the method of the Medicare Program Integrity Manual, chapter 8, 8.4.5:
// the lower limit of a one-sided 90 percent interval.
var Manual = Method{Confidence: 0.90}

func (m Method) String() string {
	s := "mean for each unit"
	if m.Ratio {
		s = "share of the dollars paid"
	}
	curve := "Student's t"
	if m.Normal {
		curve = "the normal curve"
	}
	s = fmt.Sprintf("%s, one-sided %.4g%% limit, %s", s, m.Confidence*100, curve)
	if m.Confidence == 0.95 {
		s += " (the same as a two-sided 90% interval)"
	}
	if m.NoFinite {
		s += ", without the correction for a limited number"
	}
	return s
}

// Estimate is what a sample says about the whole frame.
type Estimate struct {
	PointCents int64
	LowerCents int64
	UpperCents int64
	ErrorCents int64   // one standard error of the total
	Precision  float64 // half the interval as a share of the point estimate
	Factor     float64 // the t or z used
	Freedom    float64 // degrees of freedom; 0 for the normal curve
}

// ErrSample is a sample nothing can be worked out from.
var ErrSample = errors.New("the sample can not be used")

// Work estimates the total overpaid in the frame.
func Work(strata []Stratum, m Method) (*Estimate, error) {
	if m.Confidence <= 0.5 || m.Confidence >= 1 {
		return nil, fmt.Errorf("%w: the confidence must be between 50%% and 100%%", ErrSample)
	}
	total, variance := 0.0, 0.0
	var parts []part
	for _, s := range strata {
		n := len(s.Sample)
		if n == 0 {
			return nil, fmt.Errorf("%w: nothing was drawn from the part %q", ErrSample, s.Name)
		}
		if n > s.Units {
			return nil, fmt.Errorf("%w: %d units were drawn from the part %q, which has %d", ErrSample, n, s.Name, s.Units)
		}
		if n < 2 && n < s.Units {
			return nil, fmt.Errorf("%w: one unit from the part %q says nothing about how the others differ", ErrSample, s.Name)
		}
		N := float64(s.Units)
		var paid, over float64
		for _, u := range s.Sample {
			paid += float64(u.PaidCents)
			over += float64(u.OverCents)
		}
		mean, share := over/float64(n), 0.0
		if m.Ratio {
			if paid <= 0 || s.PaidCents <= 0 {
				return nil, fmt.Errorf("%w: a share needs the dollars paid, for the sample and for the whole part %q", ErrSample, s.Name)
			}
			share = over / paid
			total += share * float64(s.PaidCents)
		} else {
			total += N * mean
		}
		if n == s.Units { // everything was looked at, so nothing is unsure
			continue
		}
		sum := 0.0
		for _, u := range s.Sample {
			d := float64(u.OverCents) - mean
			if m.Ratio {
				d = float64(u.OverCents) - share*float64(u.PaidCents)
			}
			sum += d * d
		}
		v := N * N * sum / float64(n-1) / float64(n)
		if m.Ratio { // the usual linear approximation, scaled to the frame's own dollars
			x := float64(s.PaidCents) / (N * paid / float64(n))
			v *= x * x
		}
		if !m.NoFinite {
			v *= 1 - float64(n)/N
		}
		variance += v
		parts = append(parts, part{v, float64(n - 1)})
	}
	e := &Estimate{PointCents: cents(total)}
	se := math.Sqrt(variance)
	e.ErrorCents = cents(se)
	if m.Normal {
		e.Factor = Normal(m.Confidence)
	} else if len(parts) > 0 && variance > 0 {
		d := 0.0 // Satterthwaite's degrees of freedom; n-1 when there is one part
		for _, p := range parts {
			d += p.v * p.v / p.df
		}
		e.Freedom = variance * variance / d
		e.Factor = Student(m.Confidence, e.Freedom)
	}
	half := e.Factor * se
	e.LowerCents, e.UpperCents = cents(total-half), cents(total+half)
	if total != 0 {
		e.Precision = half / math.Abs(total)
	}
	return e, nil
}

type part struct{ v, df float64 }

func cents(f float64) int64 { return int64(math.Round(f)) }

// Match is a way of working that gives the figure somebody states.
type Match struct {
	Method Method
	Point  bool // the figure is the point estimate, not the lower limit
	Cents  int64
	Off    int64
}

// Explain looks for the way somebody got a figure. A match is within one dollar,
// or within a hundredth of a percent for large figures, as programs round
// differently on the way.
func Explain(strata []Stratum, stated int64) []Match {
	var out []Match
	near := max(100, abs(stated)/10_000)
	for _, ratio := range []bool{false, true} {
		for _, nofinite := range []bool{false, true} {
			for _, c := range []float64{0.90, 0.95, 0.975, 0.80} {
				for _, normal := range []bool{false, true} {
					m := Method{Ratio: ratio, Confidence: c, Normal: normal, NoFinite: nofinite}
					e, err := Work(strata, m)
					if err != nil {
						continue
					}
					if off := e.LowerCents - stated; abs(off) <= near {
						out = append(out, Match{m, false, e.LowerCents, off})
					}
					if off := e.PointCents - stated; abs(off) <= near && c == 0.90 && !normal && !nofinite {
						out = append(out, Match{m, true, e.PointCents, off})
					}
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return abs(out[i].Off) < abs(out[j].Off) })
	return out
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// Normal is the point of the normal curve with p of it to the left.
func Normal(p float64) float64 { return math.Sqrt2 * math.Erfinv(2*p-1) }

// Student is the point of Student's t with df degrees of freedom that has p of the
// curve to its left, for p above one half.
func Student(p, df float64) float64 {
	if df > 1e7 {
		return Normal(p)
	}
	lo, hi := 0.0, math.Inf(1)
	t := max(Normal(p), 0.1)
	la, _ := math.Lgamma((df + 1) / 2)
	lb, _ := math.Lgamma(df / 2)
	height := math.Exp(la-lb) / math.Sqrt(df*math.Pi)
	for range 200 { // Newton's steps, kept between the bounds found so far
		off := studentCDF(t, df) - p
		if off > 0 {
			hi = t
		} else {
			lo = t
		}
		next := t - off/(height*math.Pow(1+t*t/df, -(df+1)/2))
		if next <= lo || next >= hi {
			if next = (lo + hi) / 2; math.IsInf(hi, 1) {
				next = 2 * t
			}
		}
		if math.Abs(next-t) < 1e-13*t {
			return next
		}
		t = next
	}
	return t
}

func studentCDF(t, df float64) float64 { return 1 - incBeta(df/2, 0.5, df/(df+t*t))/2 }

// incBeta is the regularized incomplete beta function, by its continued fraction.
func incBeta(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	front := math.Exp(lab - la - lb + a*math.Log(x) + b*math.Log1p(-x))
	if x < (a+1)/(a+b+2) {
		return front * fraction(a, b, x) / a
	}
	return 1 - front*fraction(b, a, 1-x)/b
}

func fraction(a, b, x float64) float64 {
	const tiny = 1e-300
	c, d := 1.0, 1-(a+b)*x/(a+1)
	if math.Abs(d) < tiny {
		d = tiny
	}
	d = 1 / d
	h := d
	for m := 1.0; m < 10_000; m++ {
		for _, n := range []float64{m * (b - m) * x / ((a + 2*m - 1) * (a + 2*m)), -(a + m) * (a + b + m) * x / ((a + 2*m) * (a + 2*m + 1))} {
			if d = 1 + n*d; math.Abs(d) < tiny {
				d = tiny
			}
			if c = 1 + n/c; math.Abs(c) < tiny {
				c = tiny
			}
			d = 1 / d
			h *= d * c
		}
		if math.Abs(d*c-1) < 1e-15 {
			break
		}
	}
	return h
}
