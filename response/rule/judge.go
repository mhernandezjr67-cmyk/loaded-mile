package rule

import (
	"fmt"
	"slices"
	"time"
)

// Call is one emergency, whoever and however many went. A time that is not known is zero.
type Call struct {
	CallID     string
	Received   time.Time
	Complete   time.Time // address and complaint are known
	Dispatched time.Time
	Arrived    time.Time // the first ambulance that can carry a patient
	Cancelled  time.Time
	Category   string // when it came in
	Changes    []Change
	Zone       string
	Unit       string
	Doubt      string // why its times cannot be read one way only
}

type Change struct {
	At time.Time `json:"at"`
	To string    `json:"to"`
}

// Grant is what the city allowed for one call.
type Grant struct {
	LeaveOut bool
	Pause    int // seconds the clock stood still, as for a train across the only road
}

// What a call counts as.
const (
	OnTime  = "on_time"
	Late    = "late"
	Unclear = "unclear"  // counts as late until a person settles it
	LeftOut = "left_out" // by the contract or by the city's word
	Running = "running"  // nobody has arrived yet
	Outside = "outside"  // before or after the contract
)

// Verdict is what the contract says about one call.
type Verdict struct {
	Call     *Call
	State    string
	Why      string
	Line     int    // which limit, -1 when that is not clear
	Category string // the one it counts under in the end
	Start    time.Time
	Took     int  // seconds as the contract counts them
	Limit    int  // seconds, after changes of category
	Over     bool // longer than the contract ever allows
}

func (v *Verdict) Counts() bool { return v.State == OnTime || v.State == Late || v.State == Unclear }

// stillOut is how long a call without an arrival may simply be under way.
const stillOut = 6 * time.Hour

// tooLong is what no emergency takes. Such a time is a mistake in the file, not a late ambulance.
const tooLong = 48 * time.Hour

// Judge holds one call against the contract.
func (c *Contract) Judge(x *Call, g Grant, now time.Time) Verdict {
	v := Verdict{Call: x, Line: -1, Category: x.Category, Start: map[string]time.Time{"received": x.Received, "complete": x.Complete, "dispatched": x.Dispatched}[c.Clock]}
	unclear := func(format string, a ...any) Verdict {
		v.State, v.Why = Unclear, fmt.Sprintf(format, a...)
		if g.LeaveOut {
			v.State = LeftOut
		}
		return v
	}
	started := !v.Start.IsZero()
	if !started { // it still belongs to a month
		for _, t := range []time.Time{x.Received, x.Complete, x.Dispatched, x.Arrived, x.Cancelled} {
			if !t.IsZero() {
				v.Start = t
				break
			}
		}
	}
	if day := v.Start.In(c.zone).Format(time.DateOnly); day < c.From || c.Until != "" && day > c.Until {
		v.State, v.Why = Outside, "The contract does not cover this day."
		return v
	}
	if c.rank(x.Category) < 0 {
		return unclear("Its category %q is not in the contract.", x.Category)
	}
	zone := x.Zone
	if zone == "" && len(c.Zones) == 1 {
		zone = c.Zones[0].ZoneID
	}
	if !slices.ContainsFunc(c.Zones, func(z Zone) bool { return z.ZoneID == zone }) {
		return unclear("Its zone %q is not in the contract.", x.Zone)
	}
	v.Line = c.limit(x.Category, zone)
	if !started {
		return unclear("The time is missing at which the contract starts to count.")
	}
	if x.Doubt != "" {
		return unclear("%s", x.Doubt)
	}
	end, cancelled := x.Arrived, false
	if !x.Cancelled.IsZero() && (end.IsZero() || x.Cancelled.Before(end)) {
		end, cancelled = x.Cancelled, true
	}
	if end.IsZero() {
		if now.Sub(v.Start) < stillOut {
			v.State = Running
			return v
		}
		return unclear("No arrival was recorded.")
	}
	if end.Before(v.Start) {
		return unclear("It arrived before it began.")
	}
	if end.Sub(v.Start) > tooLong {
		return unclear("It ended more than two days after it began. One of the times must be wrong.")
	}
	// An upgrade gives the shorter of two limits: the time so far and the new limit, or the old limit. After a downgrade
	// the new limit counts, unless the old one had passed by then and the contract says so.
	v.Limit = c.Limits[v.Line].within
	changes := slices.Clone(x.Changes)
	slices.SortStableFunc(changes, func(a, b Change) int { return a.At.Compare(b.At) })
	for _, k := range changes {
		if !k.At.Before(end) {
			break
		}
		line := c.limit(k.To, zone)
		if line < 0 || k.At.Before(v.Start) && !k.At.Equal(v.Start) {
			return unclear("A change of its category cannot be placed.")
		}
		new, sofar := c.Limits[line].within, c.counted(k.At.Sub(v.Start))
		switch from, to := c.rank(v.Category), c.rank(k.To); {
		case to < from:
			v.Limit, v.Line, v.Category = min(sofar+new, v.Limit), line, k.To
		case to > from && (c.Down == "lower" || sofar <= v.Limit):
			v.Limit, v.Line, v.Category = new, line, k.To
		}
	}
	v.Took = c.counted(end.Sub(v.Start) - time.Duration(g.Pause)*time.Second)
	switch {
	case g.LeaveOut:
		v.State, v.Why = LeftOut, "The city left it out."
	case cancelled && c.Cancel == "leave_out":
		v.State, v.Why = LeftOut, "Cancelled before arrival."
	case v.Took > v.Limit:
		v.State = Late
	default:
		v.State = OnTime
	}
	if never := c.Limits[v.Line].never; never > 0 && !cancelled && v.State == Late && v.Took > never {
		v.Over = true
	}
	if cancelled && v.Why == "" {
		v.Why = "Cancelled before arrival."
	}
	if len(changes) > 0 && v.Category != x.Category && v.Why == "" {
		v.Why = "Its category changed on the way."
	}
	return v
}

// counted turns a time into seconds the way the contract counts.
func (c *Contract) counted(d time.Duration) int {
	n := int((max(d, 0) + time.Second - 1) / time.Second)
	if c.Round == "minutes" {
		n = (n + 59) / 60 * 60
	}
	return n
}

// Line is how one limit did in one period.
type Line struct {
	Line     int    `json:"line"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Within   string `json:"within"`

	Calls   int `json:"calls"` // in the period, without those left out
	OnTime  int `json:"on_time"`
	Late    int `json:"late"`
	Unclear int `json:"unclear"`
	LeftOut int `json:"left_out"`
	Over    int `json:"never_over"`

	Based       int  `json:"judged_calls"` // the calls the percentage is made of
	BasedOnTime int  `json:"judged_on_time"`
	Older       int  `json:"older_calls"`        // how many of them are from before the period
	Hundredths  int  `json:"percent_hundredths"` // 8999 is 89.99. Never rounded up
	Passed      bool `json:"passed"`
	Room        int  `json:"room"` // so many more late calls, and it still passes. -1: cannot be said
	Need        int  `json:"need"` // so many calls on time in a row, and it passes again
}

// Cost is one part of the damages.
type Cost struct {
	Line  int    `json:"line"`
	What  string `json:"what"`
	Count int    `json:"count"`
	Cents int64  `json:"cents"`
}

// Sum is one period under the contract.
type Sum struct {
	Period  string `json:"period"`
	Lines   []Line `json:"lines"`
	Running int    `json:"running"`
	NoLine  int    `json:"without_a_line"` // unclear calls whose category or zone is not known. They count as late in no line
	Outside int    `json:"outside"`
	Costs   []Cost `json:"damages"`
	Cents   int64  `json:"damages_cents"`
	Most    bool   `json:"damages_at_the_most"`
}

// Add makes the figures of a period out of every verdict up to its end.
func (c *Contract) Add(period string, all []Verdict) (*Sum, error) {
	from, to, err := c.Span(period)
	if err != nil {
		return nil, err
	}
	s := &Sum{Period: period, Lines: make([]Line, len(c.Limits)), Costs: []Cost{}}
	older := make([][]*Verdict, len(c.Limits)) // counted calls from before the period, in order
	inside := make([][]*Verdict, len(c.Limits))
	sorted := make([]*Verdict, 0, len(all))
	for i := range all {
		if all[i].Start.Before(to) {
			sorted = append(sorted, &all[i])
		}
	}
	slices.SortStableFunc(sorted, func(a, b *Verdict) int {
		if n := a.Start.Compare(b.Start); n != 0 {
			return n
		}
		if a.Call.CallID < b.Call.CallID {
			return -1
		}
		return 1
	})
	for _, v := range sorted {
		now := !v.Start.Before(from)
		switch {
		case v.State == Outside || v.State == Running:
			if now && v.State == Running {
				s.Running++
			} else if now {
				s.Outside++
			}
			continue
		case v.Line < 0:
			if now && v.State == Unclear {
				s.NoLine++
			}
			continue
		case !now:
			if v.Counts() {
				older[v.Line] = append(older[v.Line], v)
			}
			continue
		}
		l := &s.Lines[v.Line]
		switch v.State {
		case OnTime:
			l.OnTime++
		case Late:
			l.Late++
		case Unclear:
			l.Unclear++
		case LeftOut:
			l.LeftOut++
		}
		if v.Over {
			l.Over++
		}
		if v.Counts() {
			inside[v.Line] = append(inside[v.Line], v)
		}
	}
	for i := range s.Lines {
		l := &s.Lines[i]
		l.Line, l.Name, l.Category, l.Within = i, c.Line(i), c.Limits[i].Category, c.Limits[i].Within
		l.Calls = len(inside[i])
		base := inside[i]
		if c.Few != nil && l.Calls < c.Few.Under {
			l.Older = min(c.Few.UseLast-l.Calls, len(older[i]))
			base = append(slices.Clone(older[i][len(older[i])-l.Older:]), base...)
		}
		l.Based = len(base)
		for _, v := range base {
			if v.State == OnTime {
				l.BasedOnTime++
			}
		}
		p, n, ok := c.Percent, l.Based, l.BasedOnTime
		l.Passed = ok*100 >= p*n
		if n > 0 {
			l.Hundredths = ok * 10000 / n
		}
		if l.Older > 0 { // every new call pushes an old one out, so nobody can say
			l.Room, l.Need = -1, -1
		} else if l.Passed {
			l.Room = ok*100/p - n
		} else if p < 100 {
			l.Need = (p*n - ok*100 + 99 - p) / (100 - p)
		}
		s.Costs = append(s.Costs, c.cost(l, inside[i])...)
	}
	for _, x := range s.Costs {
		s.Cents += x.Cents
	}
	if m := c.Damages.Most; m > 0 && s.Cents > m {
		s.Cents, s.Most = m, true
	}
	return s, nil
}

func (c *Contract) cost(l *Line, calls []*Verdict) (out []Cost) {
	d := c.Damages
	add := func(what string, n int, cents int64) {
		if n > 0 && cents > 0 {
			out = append(out, Cost{l.Line, what, n, int64(n) * cents})
		}
	}
	if !l.Passed {
		var step *Step
		for i := range d.Steps {
			if x := &d.Steps[i]; l.BasedOnTime*100 < x.Under*l.Based && (step == nil || x.Under < step.Under) {
				step = x
			}
		}
		if step != nil {
			add(fmt.Sprintf("Below %d%%", step.Under), 1, step.Cents)
		}
		short := c.Percent*l.Based - l.BasedOnTime*100 // so many hundredths of a call short, in points of Based
		n := short / l.Based
		if d.PartPoint && short%l.Based > 0 {
			n++
		}
		add("Percentage points below", n, d.Point)
	}
	if l.Passed && d.OnlyMissed {
		return
	}
	late, minutes := 0, 0
	for _, v := range calls {
		if v.State == Late {
			late++
			minutes += (v.Took - v.Limit + 59) / 60
		}
	}
	add("Late calls", late, d.Late)
	add("Minutes late", minutes, d.LateMinute)
	add("Longer than ever allowed", l.Over, d.Over)
	return
}

// Broken says for one line which rule about missed periods is met. missed has the period itself first, then the ones before.
func (c *Contract) Broken(missed []bool) string {
	for _, b := range c.Breach {
		n := 0
		for _, m := range missed[:min(b.Of, len(missed))] {
			if m {
				n++
			}
		}
		if n >= b.Missed {
			if b.Missed == b.Of {
				return fmt.Sprintf("Missed %d times in a row", n)
			}
			return fmt.Sprintf("Missed %d of the last %d", n, b.Of)
		}
	}
	return ""
}

// Busy finds calls that came in while so many were open that the contract knows it as an overload. It only shows them: a
// person asks, and the city decides.
func (c *Contract) Busy(calls []*Call) map[string]bool {
	b := c.Exempt.Busy
	if b == nil {
		return nil
	}
	list := slices.Clone(calls)
	list = slices.DeleteFunc(list, func(x *Call) bool { return x.Received.IsZero() })
	slices.SortFunc(list, func(a, z *Call) int { return a.Received.Compare(z.Received) })
	out := map[string]bool{}
	for i := range list {
		// The calls within one stretch of so many minutes, ending with this one.
		j := i
		for j > 0 && list[i].Received.Sub(list[j-1].Received) < time.Duration(b.Minutes)*time.Minute {
			j--
		}
		if i-j+1 >= b.Calls {
			for _, x := range list[j+b.Calls-1 : i+1] {
				out[x.CallID] = true
			}
		}
	}
	return out
}

// Local reads a wall clock time. In the hour that comes twice in autumn there are two answers, and in the one that is
// skipped in spring none.
func Local(wall time.Time, zone *time.Location) []time.Time {
	var out []time.Time
	for _, h := range []int{-24, 24} {
		_, off := wall.Add(time.Duration(h) * time.Hour).In(zone).Zone()
		t := wall.Add(-time.Duration(off) * time.Second).In(zone)
		if t.Format(time.DateTime) == wall.Format(time.DateTime) && !slices.ContainsFunc(out, t.Equal) {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, time.Time.Compare)
	return out
}
