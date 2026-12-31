package rules

import (
	"slices"
	"time"
)

const Moment = "2006-01-02T15:04"

func parse(s string, z *time.Location) (time.Time, bool) {
	t, err := time.ParseInLocation(Moment, s, z)
	return t, err == nil
}

func day(s string) string {
	if len(s) < 10 {
		return ""
	}
	return s[:10]
}

func plus(d string, n int) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 0, n).Format(time.DateOnly)
}

func days(a, b string) int {
	x, e1 := time.Parse(time.DateOnly, a)
	y, e2 := time.Parse(time.DateOnly, b)
	if e1 != nil || e2 != nil {
		return 0
	}
	return int(y.Sub(x).Hours()/24 + 0.5)
}

func isDay(s string) bool {
	t, err := time.Parse(time.DateOnly, s)
	return err == nil && t.Year() > 2000 && t.Year() < 2100
}

func isMoment(s string) bool {
	t, err := time.Parse(Moment, s)
	return err == nil && t.Year() > 2000 && t.Year() < 2100
}

// piece is time worked within one day.
type piece struct {
	a, b time.Time
	unit string
}

// pieces cuts spans at midnight and gives them by day. An open span lasts until now. What lies
// outside a..b is left out and counted.
func pieces(spans []Span, a, b string, now time.Time, z *time.Location) (by map[string][]piece, outside map[string]int) {
	by, outside = map[string][]piece{}, map[string]int{}
	lo, okLo := parse(a, z)
	hi, okHi := parse(b, z)
	for _, s := range spans {
		x, ok := parse(s.From, z)
		if !ok {
			continue
		}
		y, ok := parse(s.To, z)
		if !ok {
			y = now
		}
		for x.Before(y) {
			next := time.Date(x.Year(), x.Month(), x.Day()+1, 0, 0, 0, 0, z)
			e := y
			if next.Before(e) {
				e = next
			}
			d := x.Format(time.DateOnly)
			p, q := x, e
			if okLo && p.Before(lo) {
				p = lo
			}
			if okHi && q.After(hi) {
				q = hi
			}
			if p.Before(q) {
				by[d] = append(by[d], piece{p, q, s.Unit})
				outside[d] += minutes(x, e) - minutes(p, q)
			} else {
				outside[d] += minutes(x, e)
			}
			x = e
		}
	}
	return by, outside
}

func minutes(a, b time.Time) int { return int(b.Sub(a) / time.Minute) }

// joined counts minutes once, however many pieces cover them.
func joined(l []piece) (n int) {
	l = slices.Clone(l)
	slices.SortFunc(l, func(a, b piece) int { return a.a.Compare(b.a) })
	var end time.Time
	for _, p := range l {
		if p.a.Before(end) {
			p.a = end
		}
		if p.b.After(p.a) {
			n += minutes(p.a, p.b)
			end = p.b
		}
	}
	return n
}
