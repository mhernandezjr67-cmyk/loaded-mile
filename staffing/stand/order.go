// Package stand finds the places where free ambulances should wait, and tries them on real calls.
//
// The answer is a list. With two free ambulances they wait at the first two places on it, with three at the first three. So
// nobody has to look anything up, and when one leaves, at most one other has to move.
package stand

import (
	"math"
	"slices"
	"time"
)

type Point struct{ Lat, Lon float64 }

// Miles is the straight line.
func Miles(a, b Point) float64 {
	const r, rad = 3958.8, math.Pi / 180
	x := math.Pow(math.Sin((b.Lat-a.Lat)*rad/2), 2) + math.Cos(a.Lat*rad)*math.Cos(b.Lat*rad)*math.Pow(math.Sin((b.Lon-a.Lon)*rad/2), 2)
	return 2 * r * math.Asin(math.Min(1, math.Sqrt(x)))
}

// Speed says how long a way takes: something to get going, and something for each mile of the straight line.
type Speed struct {
	Fixed   float64 `json:"minutes_to_get_going"`
	PerMile float64 `json:"minutes_a_mile"` // of the straight line, so roads are in it
	Rides   int     `json:"rides"`          // that it was learned from. 0: assumed
}

func (s Speed) Minutes(a, b Point) float64 {
	m := Miles(a, b)
	if m < .02 { // it is there
		return 0
	}
	return s.Fixed + s.PerMile*m
}

// Assumed is town driving at 32 miles an hour on roads that are 1.3 times as long as the straight line.
var Assumed = Speed{Fixed: 1, PerMile: 1.3 * 60 / 32}

// Way is a ride whose length and time are known.
type Way struct{ Miles, Minutes float64 }

// Learn draws a line through real rides: through the middle of the short ones and the middle of the long ones, so that a few
// wrong times change nothing.
func Learn(ways []Way) Speed {
	ways = slices.DeleteFunc(slices.Clone(ways), func(w Way) bool { return w.Miles < .2 || w.Minutes <= 0 || w.Minutes > 180 })
	if len(ways) < 60 {
		return Assumed
	}
	slices.SortFunc(ways, func(a, b Way) int { return cmpf(a.Miles, b.Miles) })
	third := len(ways) / 3
	low, high := ways[:third], ways[len(ways)-third:]
	mid := func(list []Way, f func(Way) float64) float64 {
		x := make([]float64, len(list))
		for i, w := range list {
			x[i] = f(w)
		}
		slices.Sort(x)
		return x[len(x)/2]
	}
	miles := func(w Way) float64 { return w.Miles }
	a, b := mid(low, miles), mid(high, miles)
	if b-a < 1 { // all ways are as long as each other
		return Assumed
	}
	s := Speed{Rides: len(ways)}
	for range 20 { // Tukey's line, until it stands still
		left := func(w Way) float64 { return w.Minutes - s.Fixed - s.PerMile*w.Miles }
		more := (mid(high, left) - mid(low, left)) / (b - a)
		s.PerMile += more
		s.Fixed += mid(ways, func(w Way) float64 { return w.Minutes - s.Fixed - s.PerMile*w.Miles })
		if math.Abs(more) < 1e-6 {
			break
		}
	}
	if s.PerMile < .5 || s.PerMile > 10 || s.Fixed < -5 || s.Fixed > 20 { // faster than 120 or slower than 6 miles an hour
		return Assumed
	}
	s.Fixed = max(s.Fixed, 0)
	return s
}

func cmpf(a, b float64) int {
	if a < b {
		return -1
	} else if a > b {
		return 1
	}
	return 0
}

// Spot is a place where an ambulance can wait.
type Spot struct {
	ID    string `json:"place_id"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Point `json:"-"`
}

// Map says from which spot which call can be reached in time.
type Map struct {
	In    [][]bool // spot, call
	Calls int
}

func Reach(spots []Spot, calls []Point, s Speed, most float64) *Map {
	m := &Map{Calls: len(calls)}
	for _, p := range spots {
		in := make([]bool, len(calls))
		for i, c := range calls {
			in[i] = s.Minutes(p.Point, c) <= most
		}
		m.In = append(m.In, in)
	}
	return m
}

// Share is the part of the calls that somebody at one of these spots reaches in time.
func (m *Map) Share(list []int) float64 {
	if m.Calls == 0 {
		return 0
	}
	n := 0
	for c := range m.Calls {
		if slices.ContainsFunc(list, func(s int) bool { return m.In[s][c] }) {
			n++
		}
	}
	return float64(n) / float64(m.Calls)
}

// a second ambulance near a call is worth a little, a third even less: it is for the call after this one.
var worth = []float64{1, .1, .01}

// score is the share of calls reached in time, over all numbers of free ambulances as often as they happen. tail[k] is how often
// more than k are free.
func (m *Map) score(list []int, tail []float64) float64 {
	sum := 0.0
	for c := range m.Calls {
		k := 0
		for i, s := range list {
			if m.In[s][c] {
				sum += worth[k] * tail[i]
				if k++; k == len(worth) {
					break
				}
			}
		}
	}
	return sum
}

// Order makes the list for so many ambulances. It takes the best next spot again and again, and then changes and swaps entries
// for as long as that helps. It does so from a few beginnings, because the best first spot is not always part of the best list.
func (m *Map) Order(tail []float64) []int {
	if len(m.In) == 0 || len(tail) == 0 || m.Calls == 0 {
		return nil
	}
	first := make([]int, len(m.In))
	alone := make([]float64, len(m.In))
	for s := range first {
		first[s], alone[s] = s, m.score([]int{s}, tail[:1])
	}
	slices.SortStableFunc(first, func(a, b int) int { return cmpf(alone[b], alone[a]) })
	var best []int
	top := math.Inf(-1)
	for _, s := range first[:min(5, len(first))] {
		if list, x := m.from(s, tail); x > top+1e-9 {
			best, top = list, x
		}
	}
	return best
}

func (m *Map) from(first int, tail []float64) ([]int, float64) {
	list := []int{first}
	for i := 1; i < len(tail); i++ {
		best, top := 0, math.Inf(-1)
		for s := range m.In {
			if x := m.score(append(list, s), tail[:i+1]); x > top+1e-9 {
				best, top = s, x
			}
		}
		list = append(list, best)
	}
	top := m.score(list, tail)
	for better := true; better; {
		better = false
		try := func() bool {
			if x := m.score(list, tail); x > top+1e-9 {
				top, better = x, true
				return true
			}
			return false
		}
		for i := range list {
			for s := range m.In {
				if old := list[i]; s != old {
					if list[i] = s; !try() {
						list[i] = old
					}
				}
			}
			for j := range i {
				if list[i] != list[j] {
					if list[i], list[j] = list[j], list[i]; !try() {
						list[i], list[j] = list[j], list[i]
					}
				}
			}
		}
	}
	return list, top
}

// Part is a part of the day with a list of its own.
type Part struct {
	From int // hour of the day
	List []int
}

// partOf finds the part an hour belongs to. The first part also holds the hours before it began, from the day before.
func partOf(parts []Part, hour int) int {
	at := len(parts) - 1
	for i, p := range parts {
		if hour >= p.From {
			at = i
		}
	}
	return at
}

func hourOf(t time.Time, zone *time.Location) int { return t.In(zone).Hour() }
