// Package load works out how many ambulances are busy in each hour of the week, how many are needed so that a call seldom waits
// for one, and what would have happened to real calls with a given set of shifts.
package load

import (
	"errors"
	"math"
	"slices"
	"time"

	"loadedmile/staffing/cover"
)

const Hours = cover.Hours

// Job is one ambulance's work on one trip, from the moment it was sent until it was free again.
type Job struct {
	ID        string
	From, To  time.Time
	Emergency bool
}

// HourOf is the hour of the week on the clock on the wall: 0 is Sunday, midnight.
func HourOf(t time.Time, zone *time.Location) int {
	t = t.In(zone)
	return int(t.Weekday())*24 + t.Hour()
}

// slices of whole hours on the wall. The hour that comes twice in autumn counts twice, the one that is skipped in spring never.
func eachHour(from, to time.Time, zone *time.Location, f func(hour int, minutes float64)) {
	for from.Before(to) {
		t := from.In(zone)
		next := from.Add(time.Hour - time.Duration(t.Minute())*time.Minute - time.Duration(t.Second())*time.Second - time.Duration(t.Nanosecond()))
		if next.After(to) {
			next = to
		}
		f(HourOf(from, zone), next.Sub(from).Minutes())
		from = next
	}
}

// Busy is how many ambulances were busy on average in each hour of the week.
type Busy struct {
	Mean   []float64 // what to plan with
	Raw    []float64 // as counted
	Weeks  int
	Method string // how Mean came from Raw
}

var ErrShort = errors.New("too few weeks")

// week by week, the minutes of work and the minutes that there were in each hour.
func tally(jobs []Job, start time.Time, weeks int, zone *time.Location) (sum, seen [][]float64) {
	start = start.In(zone)
	sum, seen = make([][]float64, weeks), make([][]float64, weeks)
	begin := make([]time.Time, weeks+1)
	for w := range begin {
		begin[w] = start.AddDate(0, 0, 7*w)
	}
	for w := range weeks {
		sum[w], seen[w] = make([]float64, Hours), make([]float64, Hours)
		eachHour(begin[w], begin[w+1], zone, func(h int, m float64) { seen[w][h] += m })
	}
	for _, j := range jobs {
		for w := max(0, week(begin, j.From)); w < weeks && begin[w].Before(j.To); w++ {
			from, to := j.From, j.To
			if from.Before(begin[w]) {
				from = begin[w]
			}
			if to.After(begin[w+1]) {
				to = begin[w+1]
			}
			eachHour(from, to, zone, func(h int, m float64) { sum[w][h] += m })
		}
	}
	return
}

// Count is how many were at work on average in each hour of the week, as it was.
func Count(jobs []Job, start time.Time, weeks int, zone *time.Location) []float64 {
	sum, seen := tally(jobs, start, weeks, zone)
	return average(sum, seen, func(int) bool { return true })
}

func average(sum, seen [][]float64, use func(week int) bool) []float64 {
	out := make([]float64, Hours)
	for h := range out {
		a, b := 0.0, 0.0
		for w := range sum {
			if use(w) {
				a, b = a+sum[w][h], b+seen[w][h]
			}
		}
		if b > 0 {
			out[h] = a / b
		}
	}
	return out
}

// Measure looks at whole weeks from a start. Single hours of few weeks are full of chance, so they are also seen next to their
// neighbours and next to the same hour on other weekdays. How much of that helps is tried on weeks that were left out.
func Measure(jobs []Job, start time.Time, weeks int, zone *time.Location) (*Busy, error) {
	if weeks < 4 {
		return nil, ErrShort
	}
	sum, seen := tally(jobs, start, weeks, zone)
	mean := func(use func(w int) bool) []float64 { return average(sum, seen, use) }
	b := &Busy{Raw: mean(func(int) bool { return true }), Weeks: weeks}
	best := math.Inf(1)
	const folds = 4
	for _, way := range ways {
		miss := 0.0
		for f := range folds {
			guess := way.f(mean(func(w int) bool { return w%folds != f }))
			real := mean(func(w int) bool { return w%folds == f })
			for h := range guess {
				miss += (guess[h] - real[h]) * (guess[h] - real[h])
			}
		}
		if miss < best*(1-1e-9) {
			best, b.Method, b.Mean = miss, way.name, way.f(b.Raw)
		}
	}
	return b, nil
}

func week(begin []time.Time, t time.Time) int {
	n, exact := slices.BinarySearchFunc(begin, t, func(a, b time.Time) int { return a.Compare(b) })
	if exact {
		return n
	}
	return n - 1
}

type way struct {
	name string
	f    func([]float64) []float64
}

var ways = func() []way {
	mix := func(share float64, near bool) func([]float64) []float64 {
		return func(x []float64) []float64 {
			like := alike(x)
			out := make([]float64, Hours)
			for h := range out {
				out[h] = share*like[h] + (1-share)*x[h]
			}
			if near {
				in := slices.Clone(out)
				for h := range out {
					out[h] = in[(h+Hours-1)%Hours]/4 + in[h]/2 + in[(h+1)%Hours]/4
				}
			}
			return out
		}
	}
	return []way{
		{"each hour by itself", mix(0, false)}, {"each hour with the hours beside it", mix(0, true)},
		{"half by itself, half from the same hour on other weekdays", mix(.5, false)}, {"the same, with the hours beside it", mix(.5, true)},
		{"from the same hour on all weekdays", mix(1, false)}, {"from the same hour on all weekdays, with the hours beside it", mix(1, true)},
	}
}()

// alike gives Monday to Friday one common shape, at the height of each day. Saturday and Sunday stay as they are.
func alike(x []float64) []float64 {
	out := slices.Clone(x)
	shape, total := make([]float64, 24), 0.0
	for d := 1; d <= 5; d++ {
		for h := range 24 {
			shape[h] += x[d*24+h]
			total += x[d*24+h]
		}
	}
	if total == 0 {
		return out
	}
	for d := 1; d <= 5; d++ {
		day := 0.0
		for h := range 24 {
			day += x[d*24+h]
		}
		for h := range 24 {
			out[d*24+h] = shape[h] * day / total
		}
	}
	return out
}

// Waits is the chance that a call has to wait, because all n ambulances are busy, when on average so many are (Erlang's C).
func Waits(busy float64, n int) float64 {
	if busy <= 0 {
		return 0
	}
	if float64(n) <= busy {
		return 1
	}
	b := 1.0
	for k := 1; k <= n; k++ {
		b = busy * b / (float64(k) + busy*b)
	}
	return b / (1 - busy/float64(n)*(1-b))
}

// Need is the fewest ambulances with which at most this share of the calls has to wait.
func Need(busy, most float64, least int) int {
	n := least
	for Waits(busy, n) > most {
		n++
	}
	return n
}

// Duty is one crew on one day.
type Duty struct{ From, To time.Time }

// Duties puts a week of shifts on real days, from the start until the end. Shifts that began before the start count from there.
func Duties(shifts []cover.Shift, count []int, start, end time.Time, zone *time.Location) []Duty {
	var out []Duty
	start = start.In(zone)
	sunday := start.AddDate(0, 0, -int(start.Weekday())-7)
	for w := sunday; w.Before(end); w = w.AddDate(0, 0, 7) {
		for i, s := range shifts {
			from := time.Date(w.Year(), w.Month(), w.Day()+s.Start/24, s.Start%24, 0, 0, 0, zone)
			to := time.Date(w.Year(), w.Month(), w.Day()+(s.Start+s.Long)/24, (s.Start+s.Long)%24, 0, 0, 0, zone)
			if from.Before(start) {
				from = start
			}
			for range count[i] {
				if from.Before(to) && from.Before(end) {
					out = append(out, Duty{from, to})
				}
			}
		}
	}
	return out
}

// Result is what would have happened.
type Result struct {
	Calls     int           // emergencies
	Waited    int           // of these, no crew was free at once
	Longest   time.Duration // the longest wait of an emergency
	Wait      time.Duration // all waits of emergencies together
	Rides     int           // booked rides
	Late      int           // of these, no crew was free within 15 minutes
	Never     int           // no crew ever came: the shifts end too early
	DutyHours float64
	Overtime  float64 // hours after the end of a shift
	Work      float64 // hours of work
	ByHour    []Tally // emergencies by hour of the week
}

type Tally struct{ Calls, Waited int }

// Replay gives real work to crews on duty. An emergency takes any free crew. When none is free it waits, and goes before the
// rides that wait. A crew finishes what it began, also after the end of its shift. Each job takes as long as it took then: what
// other shifts would change about the way there is not known, and not guessed.
func Replay(jobs []Job, duties []Duty, zone *time.Location) *Result {
	r := &Result{ByHour: make([]Tally, Hours)}
	type crew struct {
		Duty
		free time.Time
	}
	crews := make([]*crew, len(duties))
	for i, d := range duties {
		crews[i] = &crew{d, d.From}
		r.DutyHours += d.To.Sub(d.From).Hours()
	}
	slices.SortFunc(crews, func(a, b *crew) int { return a.From.Compare(b.From) })
	jobs = slices.Clone(jobs)
	slices.SortStableFunc(jobs, func(a, b Job) int {
		if c := a.From.Compare(b.From); c != 0 || a.Emergency == b.Emergency {
			return c
		} else if a.Emergency {
			return -1
		}
		return 1
	})
	var wait []Job // emergencies first, each kind by time
	begin := func(j Job, c *crew, at time.Time) {
		long := j.To.Sub(j.From)
		c.free = at.Add(long)
		r.Work += long.Hours()
		if over := c.free.Sub(c.To); over > 0 {
			r.Overtime += min(over, long).Hours()
		}
		late := at.Sub(j.From)
		if !j.Emergency {
			if late > 15*time.Minute {
				r.Late++
			}
			return
		}
		if late > 0 {
			r.Waited++
			r.ByHour[HourOf(j.From, zone)].Waited++
			r.Wait += late
			r.Longest = max(r.Longest, late)
		}
	}
	// The crew that is free now. The one whose shift ends last, so that few finish late.
	pick := func(at time.Time) *crew {
		var best *crew
		for _, c := range crews {
			if c.From.After(at) {
				break
			}
			if at.Before(c.To) && !c.free.After(at) && (best == nil || c.To.After(best.To)) {
				best = c
			}
		}
		return best
	}
	// The next moment at which a crew comes free or on duty, after now.
	next := func(after time.Time) (t time.Time, ok bool) {
		for _, c := range crews {
			at := c.free
			if at.After(after) && at.Before(c.To) && (!ok || at.Before(t)) {
				t, ok = at, true
			}
			if ok && !c.From.Before(t) {
				break
			}
		}
		return
	}
	serve := func(at time.Time) {
		for len(wait) > 0 {
			c := pick(at)
			if c == nil {
				return
			}
			begin(wait[0], c, at)
			wait = wait[1:]
		}
	}
	now := time.Time{}
	until := func(end time.Time, open bool) {
		for len(wait) > 0 {
			t, ok := next(now)
			if !ok || !open && !t.Before(end) {
				return
			}
			now = t
			serve(now)
		}
	}
	for _, j := range jobs {
		until(j.From, false)
		if now = j.From; j.Emergency {
			r.Calls++
			r.ByHour[HourOf(j.From, zone)].Calls++
			k := slices.IndexFunc(wait, func(x Job) bool { return !x.Emergency })
			if k < 0 {
				k = len(wait)
			}
			wait = slices.Insert(wait, k, j)
		} else {
			r.Rides++
			wait = append(wait, j)
		}
		serve(now)
		// Crews that went home are not looked at again.
		if len(crews) > 64 && crews[0].To.Before(now) {
			k := 0
			for _, c := range crews {
				if !c.To.Before(now) {
					crews[k] = c
					k++
				}
			}
			crews = crews[:k]
		}
	}
	until(time.Time{}, true)
	r.Never = len(wait)
	for _, j := range wait {
		if j.Emergency {
			r.Waited++
			r.ByHour[HourOf(j.From, zone)].Waited++
		} else {
			r.Late++
		}
	}
	return r
}
