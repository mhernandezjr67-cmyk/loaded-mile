package stand

import (
	"math"
	"slices"
	"time"
)

// Job is a trip with its places.
type Job struct {
	At        time.Time     // when it needed an ambulance
	Rest      time.Duration // from the arrival at the patient until free again
	From, To  Point
	Emergency bool
}

// Duty is one crew on one day. It begins at its base.
type Duty struct {
	From, To time.Time
	Base     Point
}

// How free ambulances behave.
type How int

const (
	Home How = iota // back to their own base
	Fill            // to the first empty place on the list, and then they stay there
	Move            // the same, and when an ambulance leaves its place, one that is further down the list moves up
)

type Rules struct {
	Spots   []Spot
	Parts   []Part
	Speed   Speed   // without lights
	Lights  float64 // with lights a way takes this part of the time
	Turnout float64 // minutes from the call until they roll
	Most    float64 // minutes from the call until they should be there
	Zone    *time.Location
}

type Result struct {
	Emergencies int
	Reached     int // in time
	NoneFree    int
	Middle      float64     // minutes: half of them had an ambulance by then
	Ninety      float64     // nine in ten
	Miles       float64     // driven to wait somewhere, in straight lines
	Moves       int         // a crew that waited was sent to another place
	Tail        [][]float64 // by part of the day, how much of the time more than k were free
	Never       int
}

type crew struct {
	Duty
	busy   bool
	until  time.Time // busy until then
	after  Point     // and is then here
	spot   int       // where it waits or is going, -1: its base
	a, b   Point     // on the way from here to there
	t0, t1 time.Time
}

func (c *crew) pos(now time.Time) Point {
	if !now.Before(c.t1) {
		return c.b
	}
	x := float64(now.Sub(c.t0)) / float64(c.t1.Sub(c.t0))
	return Point{c.a.Lat + (c.b.Lat-c.a.Lat)*x, c.a.Lon + (c.b.Lon-c.a.Lon)*x}
}

// whole seconds
func minutes(m float64) time.Duration { return time.Duration(math.Round(m*60)) * time.Second }

// Try gives the jobs to the crews: the nearest free one goes. Emergencies that find nobody free wait, and go first.
func Try(jobs []Job, duties []Duty, how How, r Rules) *Result {
	out := &Result{Tail: make([][]float64, max(1, len(r.Parts)))}
	jobs = slices.Clone(jobs)
	slices.SortStableFunc(jobs, func(a, b Job) int { return a.At.Compare(b.At) })
	duties = slices.Clone(duties)
	slices.SortStableFunc(duties, func(a, b Duty) int { return a.From.Compare(b.From) })
	var on []*crew // on duty or still busy
	var queue []Job
	var times []float64
	var now time.Time
	sums := make([]float64, len(out.Tail))

	free := func() (n int) {
		for _, c := range on {
			if !c.busy {
				n++
			}
		}
		return
	}
	send := func(c *crew, spot int) { // to wait
		to := c.Base
		if spot >= 0 {
			to = r.Spots[spot].Point
		}
		here := c.pos(now)
		c.spot, c.a, c.b, c.t0, c.t1 = spot, here, to, now, now.Add(minutes(r.Speed.Minutes(here, to)))
	}
	stop := func(c *crew) { out.Miles += Miles(c.a, c.pos(now)) } // counts the way so far
	start := func(j Job, c *crew) {
		at := c.pos(now)
		stop(c)
		way := r.Speed.Minutes(at, j.From)
		if j.Emergency {
			way = r.Turnout + way*r.Lights
			took := (now.Sub(j.At) + minutes(way)).Minutes()
			if took <= r.Most+1e-9 {
				out.Reached++
			}
			times = append(times, took)
		}
		c.busy, c.until, c.after = true, now.Add(minutes(way)+j.Rest), j.To
	}
	nearest := func(p Point) *crew {
		var best *crew
		far := 0.0
		for _, c := range on {
			if c.busy {
				continue
			}
			if d := Miles(c.pos(now), p); best == nil || d < far-1e-12 {
				best, far = c, d
			}
		}
		return best
	}
	// settle sends free crews to the places that the list wants.
	settle := func() {
		if how == Home || len(r.Parts) == 0 {
			for _, c := range on {
				if !c.busy && c.spot != -1 {
					send(c, -1)
				}
			}
			return
		}
		list := r.Parts[partOf(r.Parts, hourOf(now, r.Zone))].List
		want := list[:min(free(), len(list))]
		var idle []*crew // free, and at no wanted place
		var fresh []*crew
		open := slices.Clone(want)
		for _, c := range on {
			if c.busy {
				continue
			}
			if c.spot == -2 { // just came free or on duty
				fresh = append(fresh, c)
				continue
			}
			if i := slices.Index(open, c.spot); i >= 0 {
				open = slices.Delete(open, i, i+1)
			} else {
				idle = append(idle, c)
			}
		}
		near := func(list []*crew, p Point) int {
			best := 0
			for i, c := range list {
				if Miles(c.pos(now), p) < Miles(list[best].pos(now), p)-1e-12 {
					best = i
				}
			}
			return best
		}
		for len(fresh) > 0 {
			if len(open) == 0 { // more are free than the list has places, or others wait where the list does not want them yet
				send(fresh[0], -1)
				fresh = fresh[1:]
				continue
			}
			i := near(fresh, r.Spots[open[0]].Point)
			send(fresh[i], open[0])
			fresh, open = slices.Delete(fresh, i, i+1), open[1:]
		}
		if how == Move {
			for len(open) > 0 && len(idle) > 0 {
				i := near(idle, r.Spots[open[0]].Point)
				stop(idle[i])
				send(idle[i], open[0])
				out.Moves++
				idle, open = slices.Delete(idle, i, i+1), open[1:]
			}
		}
	}
	serve := func() {
		for len(queue) > 0 {
			c := nearest(queue[0].From)
			if c == nil {
				return
			}
			start(queue[0], c)
			queue = queue[1:]
		}
	}
	pass := func(to time.Time) { // time goes by with so many free
		if h := to.Sub(now).Hours(); h > 0 && !now.IsZero() && len(on) > 0 {
			p := 0
			if len(r.Parts) > 0 {
				p = partOf(r.Parts, hourOf(now, r.Zone))
			}
			sums[p] += h
			for k := range free() {
				if len(out.Tail[p]) <= k {
					out.Tail[p] = append(out.Tail[p], 0)
				}
				out.Tail[p][k] += h
			}
		}
		now = to
	}
	turn := func() time.Time { // when the next part of the day begins
		if how == Home || len(r.Parts) < 2 || now.IsZero() {
			return time.Time{}
		}
		t := now.In(r.Zone)
		for d := range 2 {
			for _, p := range r.Parts {
				if x := time.Date(t.Year(), t.Month(), t.Day()+d, p.From, 0, 0, 0, r.Zone); x.After(now) {
					return x
				}
			}
		}
		return time.Time{}
	}
	for d, j := 0, 0; ; {
		// The next thing that happens.
		var next time.Time
		see := func(t time.Time) {
			if next.IsZero() || t.Before(next) {
				next = t
			}
		}
		if d < len(duties) {
			see(duties[d].From)
		}
		if j < len(jobs) {
			see(jobs[j].At)
		}
		for _, c := range on {
			if c.busy {
				see(c.until)
			} else {
				see(c.To)
			}
		}
		if next.IsZero() {
			break
		}
		if t := turn(); len(on) > 0 && !t.IsZero() {
			see(t)
		}
		pass(next)
		// Who is done and past the end goes home. Who is done comes free. Who begins, begins.
		on = slices.DeleteFunc(on, func(c *crew) bool {
			if c.busy && !c.until.After(now) {
				c.busy, c.spot = false, -2
				c.a, c.b, c.t0, c.t1 = c.after, c.after, now, now
			}
			if !c.busy && !now.Before(c.To) {
				stop(c)
				return true
			}
			return false
		})
		for ; d < len(duties) && !duties[d].From.After(now); d++ {
			c := &crew{Duty: duties[d], spot: -2, a: duties[d].Base, b: duties[d].Base, t0: now, t1: now}
			if now.Before(c.To) {
				on = append(on, c)
			}
		}
		serve()
		for ; j < len(jobs) && !jobs[j].At.After(now); j++ {
			x := jobs[j]
			if x.Emergency {
				out.Emergencies++
				if free() == 0 {
					out.NoneFree++
				}
				k := slices.IndexFunc(queue, func(x Job) bool { return !x.Emergency })
				if k < 0 {
					k = len(queue)
				}
				queue = slices.Insert(queue, k, x)
			} else {
				queue = append(queue, x)
			}
			serve()
		}
		settle()
	}
	for _, j := range queue {
		if j.Emergency {
			times = append(times, math.Inf(1))
			out.Never++
		}
	}
	slices.Sort(times)
	at := func(part float64) float64 {
		if len(times) == 0 {
			return 0
		}
		if x := times[min(len(times)-1, int(math.Ceil(part*float64(len(times))))-1)]; !math.IsInf(x, 1) {
			return x
		}
		return -1
	}
	out.Middle, out.Ninety = at(.5), at(.9)
	for p := range out.Tail {
		for k := range out.Tail[p] {
			out.Tail[p][k] /= sums[p]
		}
	}
	return out
}
