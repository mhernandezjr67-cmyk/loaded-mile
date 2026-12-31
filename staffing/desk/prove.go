package desk

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"time"

	"loadedmile/staffing/cover"
	"loadedmile/staffing/load"
	"loadedmile/staffing/pretend"
)

// Report says how the plans did in cities whose truth is known.
type Report struct {
	Cities   int       `json:"cities"`
	Trips    int       `json:"trips_learned_from"`
	Later    int       `json:"emergencies_later"`
	Promises []Promise `json:"promises"`
	Same     struct {
		Cities int     `json:"cities"`
		Hours  float64 `json:"crew_hours_against_before"` // 1: the same
		Before float64 `json:"waited_percent_before"`
		After  float64 `json:"waited_percent_after"`
		Better int     `json:"cities_where_fewer_waited"`
	} `json:"same_hours_at_better_times"`
	Places Towns   `json:"places_to_wait"`
	OffBy  float64 `json:"busy_ambulances_off_by"` // against the truth, the usual size of a mistake in one hour
	Gap    float64 `json:"paid_hours_above_the_fewest_possible_percent"`
}

// Towns says how the lists of waiting places did on 20 weeks they had not seen, made from the 20 before.
type Towns struct {
	Towns  int     `json:"towns"`
	Home   float64 `json:"reached_percent_from_the_bases"`
	Fill   float64 `json:"reached_percent_first_empty_place"`
	Move   float64 `json:"reached_percent_others_move_up"`
	Better int     `json:"towns_where_first_empty_place_is_better"`
	Best   int     `json:"towns_where_moving_up_is_better_still"`
	Known  float64 `json:"reached_percent_if_the_future_had_been_known"` // first empty place, with the list of the weeks it is tried on
	Slower float64 `json:"minutes_a_mile_off_by_percent"`
}

type Promise struct {
	May     int     `json:"may_wait_percent"`
	Learned float64 `json:"waited_percent_in_the_weeks_learned_from"`
	Waited  float64 `json:"waited_percent_later"`
	Worst   float64 `json:"worst_city_percent"`
	Kept    int     `json:"cities_within_one_and_a_half_times"`
	Hours   float64 `json:"crew_hours_a_week"`
}

// Prove makes cities, plans for each from 26 weeks, and lets a year of new calls from the same city meet the plan.
func Prove(ctx context.Context, cities int) (*Report, error) {
	set, err := Parse([]byte(Sample))
	if err != nil {
		return nil, err
	}
	a, f := &set.Agencies[0], &set.Agencies[0].Fleets[0]
	rep := &Report{Cities: cities, Promises: []Promise{{May: 1}, {May: 2}, {May: 5}, {May: 10}, {May: 20}}}
	start := time.Date(2025, 6, 1, 0, 0, 0, 0, a.zone)
	later := start.AddDate(0, 0, 26*7)
	const year = 52
	off, hours := 0.0, 0.0
	for i := range cities {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r := rand.New(rand.NewPCG(uint64(i), 9))
		city := pretend.New(uint64(1000+i), 150+r.Float64()*650, a.zone)
		jobs, next := city.Work(start, 26), city.Work(later, year)
		busy, err := load.Measure(jobs, start, 26, a.zone)
		if err != nil {
			return nil, err
		}
		for h, want := range city.Truth() {
			off += (busy.Mean[h] - want) * (busy.Mean[h] - want)
		}
		d := &Desk{Set: set}
		plans, err := d.steps(busy.Mean, f.Rules, jobs, start, later, a.zone)
		if err != nil {
			return nil, err
		}
		meet := func(c *Choice) *Tried {
			list, count := c.list()
			return tried(next, load.Duties(list, count, later, later.AddDate(0, 0, 7*year), a.zone), year, f.Rules, a.zone)
		}
		for k := range rep.Promises {
			p := &rep.Promises[k]
			c := pick(plans, func(c *Choice) bool { return c.Share <= p.May*100 }, cheaper)
			t := meet(c)
			got := float64(max(t.WaitedPart, part(t.Late, t.Rides))) / 100
			p.Learned += float64(c.Share) / 100 / float64(cities)
			p.Waited += got / float64(cities)
			p.Worst = max(p.Worst, got)
			p.Hours += float64(c.Hours) / float64(cities)
			if got <= 1.5*float64(p.May) {
				p.Kept++
			}
			if p.May == 5 {
				rep.Gap += (c.Paid/c.Fewest - 1) * 100 / float64(cities)
				rep.Trips += len(jobs)
				rep.Later += t.Emergencies
			}
		}
		// What a manager does by feel: the same every day, enough for the day and for the night on average.
		day, night := 0.0, 0.0
		for h, b := range busy.Raw {
			if h%24 >= 7 && h%24 < 19 {
				day += b / 84
			} else {
				night += b / 84
			}
		}
		var list []cover.Shift
		var count []int
		week := 0
		for d := range 7 {
			for k, b := range []float64{day, night} {
				n := load.Need(b, .1, 2)
				list, count = append(list, cover.Shift{Start: d*24 + 7 + 12*k, Long: 12}), append(count, n)
				week += 12 * n
			}
		}
		before := tried(next, load.Duties(list, count, later, later.AddDate(0, 0, 7*year), a.zone), year, f.Rules, a.zone)
		pays := func(c *Choice) bool { return c.Hours <= week }
		c := pick(plans, pays, better)
		if !pays(c) {
			continue
		}
		after := meet(c)
		rep.Same.Cities++
		hours += float64(c.Hours) / float64(week)
		rep.Same.Before += float64(before.WaitedPart) / 100
		rep.Same.After += float64(after.WaitedPart) / 100
		if after.WaitedPart < before.WaitedPart {
			rep.Same.Better++
		}
	}
	if err := rep.Places.prove(ctx, cities); err != nil {
		return nil, err
	}
	two := func(x *float64) { *x = math.Round(*x*100) / 100 }
	if n := float64(rep.Same.Cities); n > 0 {
		rep.Same.Hours, rep.Same.Before, rep.Same.After = hours/n, rep.Same.Before/n, rep.Same.After/n
	}
	rep.OffBy = math.Sqrt(off / float64(cities) / load.Hours)
	for _, x := range []*float64{&rep.Same.Hours, &rep.Same.Before, &rep.Same.After, &rep.OffBy, &rep.Gap, &rep.Places.Home, &rep.Places.Fill, &rep.Places.Move, &rep.Places.Known, &rep.Places.Slower} {
		two(x)
	}
	for i := range rep.Promises {
		p := &rep.Promises[i]
		two(&p.Learned)
		two(&p.Waited)
		two(&p.Hours)
		if p.Waited > 1.2*float64(p.May)+.2 {
			return rep, fmt.Errorf("%d%% may wait, and %.2f%% did", p.May, p.Waited)
		}
	}
	return rep, nil
}

func (r *Towns) prove(ctx context.Context, towns int) error {
	r.Towns = towns
	n := float64(towns)
	for i := range towns {
		set, err := Parse([]byte(Sample))
		if err != nil {
			return err
		}
		id := fmt.Sprintf("TOWN%d", i)
		set.Agencies[0].AgencyID = id
		set.Agencies[0].Fleets[0].Weeks, set.Agencies[0].Fleets[0].Try = 40, 20
		d := &Desk{Set: set, Now: func() time.Time { return time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC) }}
		p, err := d.Stand(ctx, id, "AMB", nil, false)
		if err != nil {
			return err
		}
		// The same trial, with a list that was made from the very weeks it is tried on.
		x := d.past[id]
		cut := x.from.AddDate(0, 0, 7*20)
		later := *x
		later.work, later.duty = nil, nil
		for _, w := range x.work {
			if !w.From.Before(cut) {
				later.work = append(later.work, w)
				w.From, w.To = w.From.AddDate(0, 0, -140), w.To.AddDate(0, 0, -140)
				later.work = append(later.work, w)
			}
		}
		later.duty = x.duty
		d.past[id] = &later
		q, err := d.Stand(ctx, id, "AMB", nil, false)
		if err != nil {
			return err
		}
		home, fill, move := float64(p.Now.ReachedPart)/100, float64(p.Fill.ReachedPart)/100, float64(p.Move.ReachedPart)/100
		r.Home, r.Fill, r.Move, r.Known = r.Home+home/n, r.Fill+fill/n, r.Move+move/n, r.Known+float64(q.Fill.ReachedPart)/100/n
		if fill > home {
			r.Better++
		}
		if move > fill {
			r.Best++
		}
		r.Slower += math.Abs(p.Speed.PerMile/x.truth.PerMile-1) * 100 / n
	}
	return nil
}
