package desk

import (
	"cmp"
	"context"
	"encoding/csv"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"loadedmile/staffing/cover"
	"loadedmile/staffing/load"
)

// Row is one kind of shift, with the ambulances that start it on each day of the week, Sunday first.
type Row struct {
	Start string `json:"start"`
	End   string `json:"end"`
	Hours int    `json:"hours"`
	Each  [7]int `json:"each_day"`
}

// Tried is what would have happened in the weeks that the plan had not seen.
type Tried struct {
	Emergencies int     `json:"emergencies"`
	Waited      int     `json:"waited"` // no ambulance was free at once
	WaitedPart  int     `json:"waited_hundredths_percent"`
	Average     int     `json:"average_wait_seconds"` // of those that waited
	Longest     int     `json:"longest_wait_seconds"`
	Rides       int     `json:"booked_rides"`
	Late        int     `json:"rides_over_15_minutes_late"`
	Never       int     `json:"never_reached"`
	WeekHours   float64 `json:"crew_hours_a_week"`
	Overtime    float64 `json:"overtime_hours_a_week"`
	BusyPart    int     `json:"busy_percent"` // of the hours on duty
	Cents       int64   `json:"cost_a_week_cents"`
}

// Choice is one possible plan.
type Choice struct {
	Wait      int     `json:"wait_percent,omitempty"`
	Share     int     `json:"learned_wait_hundredths_percent"` // in the weeks it was made from
	Hours     int     `json:"crew_hours_a_week"`
	Paid      float64 `json:"paid_hours_a_week"`          // with the time to get ready
	Fewest    float64 `json:"fewest_paid_hours_possible"` // with any number of different shifts. No plan can do with less
	Shifts    int     `json:"shifts_a_week"`
	Rows      []Row   `json:"shifts"`
	Cents     int64   `json:"cost_a_week_cents"`
	Tried     *Tried  `json:"tried"` // a plan made in the same way from the older weeks only
	TriedPlan int     `json:"tried_crew_hours_a_week"`

	need, have []int
}

type Hour struct {
	Busy float64 `json:"busy"` // ambulances at work on average
	Need int     `json:"need"`
	Plan int     `json:"plan"`
	Now  float64 `json:"now"` // on duty on average in the last weeks
}

// Plan is the whole answer.
type Plan struct {
	AgencyID string   `json:"agency_id"`
	FleetID  string   `json:"fleet_id"`
	Rules    Rules    `json:"rules"`
	From     string   `json:"from"` // the weeks it learned from
	To       string   `json:"to"`
	Weeks    int      `json:"weeks"`
	TryFrom  string   `json:"tried_from"` // the weeks the older plan and today's shifts were tried on
	TryWeeks int      `json:"tried_weeks"`
	Trips    int      `json:"trips"`
	Gaps     int      `json:"trips_without_times"`
	Trend    int      `json:"trips_change_percent"` // the last weeks against the ones before
	Method   string   `json:"smoothing"`
	Hours    []Hour   `json:"hours"` // 168, from Sunday midnight
	Best     *Choice  `json:"plan"`
	Now      *Tried   `json:"now"`        // the shifts that were really there
	Same     *Choice  `json:"same_hours"` // the best with no more crew hours than now
	Others   []Choice `json:"others"`     // the same with other shares that may wait
	ReadAt   string   `json:"read_at"`
	MadeUp   bool     `json:"made_up"`
}

// Make works a plan out. The rules may differ from the setup, to see what would change.
func (d *Desk) Make(ctx context.Context, agency, fleet string, rules *Rules, again bool) (*Plan, error) {
	a, f, err := d.Set.fleet(agency, fleet)
	if err != nil {
		return nil, err
	}
	r := f.Rules
	if rules != nil {
		r = *rules
	}
	if err := r.check(); err != nil {
		return nil, no(400, "bad_rules", "%s.", err)
	}
	p, err := d.history(ctx, a, r.Weeks, again)
	if err != nil {
		return nil, err
	}
	end := p.from.AddDate(0, 0, 7*p.weeks)
	from := end.AddDate(0, 0, -7*r.Weeks)
	jobs, duties, gaps := p.of(f, from, end)
	// An agency that began later has fewer weeks. The empty ones, and the one it began in, say nothing.
	if len(jobs) > 0 {
		first := slices.MinFunc(jobs, func(a, b load.Job) int { return a.From.Compare(b.From) }).From
		for from.AddDate(0, 0, 1).Before(first) {
			from = from.AddDate(0, 0, 7)
			r.Weeks--
		}
	}
	if len(jobs) == 0 || r.Weeks < 8 {
		return nil, no(409, "too_little", "There are fewer than 8 whole weeks of finished trips for this fleet. That is too little to plan with.")
	}
	if r.Try = min(r.Try, r.Weeks/2); r.Try == 0 {
		r.Try = r.Weeks / 4
	}
	cut := end.AddDate(0, 0, -7*r.Try)
	date := func(t time.Time) string { return t.Format(time.DateOnly) }
	out := &Plan{AgencyID: agency, FleetID: fleet, Rules: r, From: date(from), To: date(end.AddDate(0, 0, -1)), Weeks: r.Weeks, TryFrom: date(cut), TryWeeks: r.Try,
		Trips: len(jobs), Gaps: gaps, ReadAt: p.read.UTC().Format(time.RFC3339), MadeUp: d.Set.Dispatch == ""}
	all, err := load.Measure(jobs, from, r.Weeks, a.zone)
	if err != nil {
		return nil, err
	}
	old, err := load.Measure(jobs, from, r.Weeks-r.Try, a.zone)
	if err != nil {
		return nil, err
	}
	out.Method = all.Method
	var late []load.Job
	before := 0
	for _, j := range jobs {
		if j.From.Before(from) {
			continue
		} else if j.From.Before(cut) {
			before++
		} else if j.From.Before(end) {
			late = append(late, j)
		}
	}
	if before > 0 {
		x, y := float64(before)/float64(r.Weeks-r.Try), float64(len(late))/float64(r.Try)
		out.Trend = int((y/x-1)*100+1000.5) - 1000
	}
	inside := func(list []load.Duty) (out []load.Duty) {
		for _, x := range list {
			if x.From.Before(cut) {
				x.From = cut
			}
			if x.From.Before(x.To) && x.From.Before(end) {
				out = append(out, x)
			}
		}
		return
	}
	now := inside(duties)
	out.Now = tried(late, now, r.Try, r, a.zone)

	// Many plans, from tight to generous, each tried on the weeks it was made from. The cheapest that keeps the promise there is
	// the plan. The other half does the same with the older weeks only, and is then tried on the later ones.
	whole, err := d.steps(all.Mean, r, jobs, from, end, a.zone)
	if err != nil {
		return nil, err
	}
	older, err := d.steps(old.Mean, r, jobs, from, cut, a.zone)
	if err != nil {
		return nil, err
	}
	test := func(c, o *Choice) *Choice {
		list, count := o.list()
		c.Tried, c.TriedPlan = tried(late, load.Duties(list, count, cut, end, a.zone), r.Try, r, a.zone), o.Hours
		return c
	}
	waits := []int{1, 2, 5, 10, 20}
	if !slices.Contains(waits, r.Wait) {
		waits = append(waits, r.Wait)
		slices.Sort(waits)
	}
	for _, w := range waits {
		promise := func(c *Choice) bool { return c.Share <= w*100 }
		c := test(pick(whole, promise, cheaper), pick(older, promise, cheaper))
		if c.Wait = w; w == r.Wait {
			out.Best = c
		} else {
			out.Others = append(out.Others, *c)
		}
	}
	if out.Now.WeekHours > 0 {
		pays := func(c *Choice) bool { return float64(c.Hours) <= out.Now.WeekHours+.5 }
		if slices.ContainsFunc(whole, pays) && slices.ContainsFunc(older, pays) {
			out.Same = test(pick(whole, pays, better), pick(older, pays, better))
		}
	}
	asJobs := make([]load.Job, 0, len(now))
	for _, x := range now {
		asJobs = append(asJobs, load.Job{From: x.From, To: x.To})
	}
	have := load.Count(asJobs, cut, r.Try, a.zone)
	for h := range load.Hours {
		out.Hours = append(out.Hours, Hour{round(all.Mean[h]), out.Best.need[h], out.Best.have[h], round(have[h])})
	}
	return out, nil
}

func round(x float64) float64 { return float64(int(x*100+.5)) / 100 }

var tight = []float64{.1, .25, .5, 1, 1.5, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 15, 17, 19, 21, 23, 26, 29, 32, 36, 40, 45, 50}

// steps draws a plan for each of these shares in the formula, and tries each on the weeks it was made from.
func (d *Desk) steps(busy []float64, r Rules, jobs []load.Job, from, to time.Time, zone *time.Location) ([]*Choice, error) {
	var seen []load.Job
	for _, j := range jobs {
		if !j.From.Before(from) && j.From.Before(to) {
			seen = append(seen, j)
		}
	}
	out, errs := make([]*Choice, len(tight)), make([]error, len(tight))
	var wg sync.WaitGroup
	for i, x := range tight {
		wg.Go(func() {
			if out[i], errs[i] = draw(busy, x, r); errs[i] == nil {
				list, count := out[i].list()
				t := load.Replay(seen, load.Duties(list, count, from, to, zone), zone)
				out[i].Share = max(part(t.Waited, t.Calls), part(t.Late, t.Rides))
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func part(n, of int) int {
	if of == 0 {
		return 0
	}
	return (n*10000 + of/2) / of
}

func cheaper(a, b *Choice) int { return cmp.Or(cmp.Compare(a.Paid, b.Paid), a.Share-b.Share) }
func better(a, b *Choice) int  { return cmp.Or(a.Share-b.Share, cmp.Compare(a.Paid, b.Paid)) }

// pick takes the first in an order of those that are good enough, or the most generous plan when none is.
func pick(list []*Choice, good func(*Choice) bool, order func(a, b *Choice) int) *Choice {
	best := list[0]
	for i, c := range list {
		if good(c) && (!good(best) || i > 0 && order(c, best) < 0) {
			best = c
		}
	}
	x := *best
	return &x
}

func tried(jobs []load.Job, duties []load.Duty, weeks int, rules Rules, zone *time.Location) *Tried {
	r := load.Replay(jobs, duties, zone)
	t := &Tried{Emergencies: r.Calls, Waited: r.Waited, Longest: int(r.Longest.Seconds()), Rides: r.Rides, Late: r.Late, Never: r.Never,
		WeekHours: round(r.DutyHours / float64(weeks)), Overtime: round(r.Overtime / float64(weeks))}
	t.Cents = int64((r.DutyHours*60 + float64(len(duties)*rules.Ready)) / float64(weeks) * float64(rules.HourPay) / 60)
	t.WaitedPart = part(r.Waited, r.Calls)
	if r.Waited > 0 {
		t.Average = int(r.Wait.Seconds()) / r.Waited
	}
	if r.DutyHours > 0 {
		t.BusyPart = int((r.Work-r.Overtime)/r.DutyHours*100 + .5)
	}
	return t
}

type kind struct{ start, long int }

const nodes = 60 // how long the solver may look for a better answer. It says how good the answer is

// draw finds the shifts for a share of calls that may wait.
func draw(busy []float64, wait float64, r Rules) (*Choice, error) {
	need := make([]int, load.Hours)
	for h, b := range busy {
		need[h] = load.Need(b, wait/100, r.Least)
	}
	var kinds []kind
	for _, s := range r.Starts {
		for _, l := range r.Long {
			kinds = append(kinds, kind{s, l})
		}
	}
	solve := func(kinds []kind, nodes int) (*cover.Plan, []cover.Shift, error) {
		var list []cover.Shift
		var cost []int
		for day := range 7 {
			for _, k := range kinds {
				list, cost = append(list, cover.Shift{Start: day*24 + k.start, Long: k.long}), append(cost, k.long*60+r.Ready)
			}
		}
		p, err := cover.Solve(need, list, cost, nodes)
		return p, list, err
	}
	p, list, err := solve(kinds, nodes)
	if err != nil {
		return nil, no(409, "no_plan", "These starts and lengths cannot put enough ambulances on every hour.")
	}
	free := p
	// Take away the kind that is missed least, again and again, until few enough are left.
	for {
		used := map[kind]int{}
		for i, n := range p.Count {
			if n > 0 {
				used[kinds[i%len(kinds)]] += n
			}
		}
		if len(used) <= r.Kinds {
			break
		}
		var left []kind
		for _, k := range kinds {
			if used[k] > 0 {
				left = append(left, k)
			}
		}
		var best *cover.Plan
		var bestList []cover.Shift
		var bestKinds []kind
		for i := range left {
			try := slices.Delete(slices.Clone(left), i, i+1)
			if q, l, err := solve(try, 3); err == nil && (best == nil || q.Cost < best.Cost) {
				best, bestList, bestKinds = q, l, try
			}
		}
		if best == nil { // every kind is needed for some hour
			break
		}
		p, list, kinds = best, bestList, bestKinds
	}
	if q, l, err := solve(kinds, nodes); err == nil && q.Cost < p.Cost {
		p, list = q, l
	}
	c := &Choice{need: need, have: cover.Have(list, p.Count)}
	rows := map[kind]*Row{}
	for i, n := range p.Count {
		if n == 0 {
			continue
		}
		s := list[i]
		k := kind{s.Start % 24, s.Long}
		if rows[k] == nil {
			rows[k] = &Row{Start: fmt.Sprintf("%02d:00", k.start), End: fmt.Sprintf("%02d:00", (k.start+k.long)%24), Hours: k.long}
		}
		rows[k].Each[s.Start/24] += n
		c.Shifts += n
		c.Hours += n * s.Long
	}
	c.Rows = []Row{}
	for _, x := range rows {
		c.Rows = append(c.Rows, *x)
	}
	slices.SortFunc(c.Rows, func(a, b Row) int { return cmp.Or(cmp.Compare(a.Start, b.Start), a.Hours-b.Hours) })
	c.Cents = int64(p.Cost) * r.HourPay / 60
	c.Paid, c.Fewest = round(float64(p.Cost)/60), round(float64(min(free.Bound, p.Cost))/60)
	return c, nil
}

func (c *Choice) list() (list []cover.Shift, count []int) {
	for _, r := range c.Rows {
		start, _ := strconv.Atoi(r.Start[:2])
		for day, n := range r.Each {
			list, count = append(list, cover.Shift{Start: day*24 + start, Long: r.Hours}), append(count, n)
		}
	}
	return
}

var days = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}

// File is the plan for a spreadsheet: one line for each shift of the week.
func (p *Plan) File() string {
	var b strings.Builder
	w := csv.NewWriter(&b)
	w.Write([]string{"day", "start", "end", "hours", "ambulances"})
	for day, name := range days {
		for _, r := range p.Best.Rows {
			if n := r.Each[day]; n > 0 {
				w.Write([]string{name, r.Start, r.End, strconv.Itoa(r.Hours), strconv.Itoa(n)})
			}
		}
	}
	w.Flush()
	return b.String()
}
