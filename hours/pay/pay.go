// Package pay works out time and money for one person: how much of the time on duty
// counts as work, and what a workweek comes to with overtime. It follows the federal
// Fair Labor Standards Act (29 U.S.C. 207) and the rules named beside each step. It knows
// no database and no clock.
package pay

import (
	"cmp"
	"fmt"
	"math/big"
	"slices"
	"time"
)

// Rules are one agency's.
type Rules struct {
	Zone      *time.Location
	WeekDay   time.Weekday // the workweek starts on this day, at this many minutes past midnight, and does not move (29 CFR 778.105)
	WeekStart int
	Round     int   // clock times to the nearest 5, 6 or 15 minutes, both ways (29 CFR 785.48(b)); 0 or 1 for none
	After     int64 // overtime after this many minutes in a workweek: 2400
	Sleep     Sleep
	Extras    []Extra
}

// Sleep is what the agency and its people agreed on for shifts of 24 hours and more
// (29 CFR 785.22).
type Sleep struct {
	On        bool
	From, To  int   // minutes past midnight, such as 1320 and 360; never more than 8 hours count
	Least     int64 // minutes of sleep that must be left, or all of it is work: 300
	OnePiece  bool  // the sleep that is left has to be in one piece, which some agreements promise
	AfterCall int64 // minutes after a call before a person can sleep again
}

// Extra is money on top for some hours, such as nights. It is part of the regular rate
// (29 CFR 778.207(b)).
type Extra struct {
	Name     string         `json:"name"`
	Cents    int64          `json:"cents"`    // for one hour
	From     int            `json:"from"`     // minutes past midnight
	To       int            `json:"to"`       // the same as From for the whole day
	Weekdays []time.Weekday `json:"weekdays"` // of the day it starts; empty for all
}

// Between is a stretch of time.
type Between struct{ From, To time.Time }

func (b Between) minutes() int64 { return int64(b.To.Sub(b.From) / time.Minute) }

// Duty is one time that a person was on duty.
type Duty struct {
	ID       string
	Kind     string // of work, which decides the rate
	From, To time.Time
	Planned  *Between  // the shift as it was planned, when there was one
	Long     bool      // a person said that this was a duty of 24 hours or more
	Agreed   bool      // the person had agreed to leave sleep out
	Calls    []Between // when the crew was busy
	Off      []Between // meals and other time when the person was fully off duty, 30 minutes or more (29 CFR 785.19)
}

// Part is a stretch that counts as work, or one that does not and why.
type Part struct {
	Duty  string
	Kind  string
	From  time.Time
	To    time.Time
	Work  bool
	Why   string // sleep, meal
	Extra int    // which extra, counted from 1; 0 for none
}

func (p Part) Minutes() int64 { return int64(p.To.Sub(p.From) / time.Minute) }

// Note is something a person should know about how a duty was counted.
type Note struct {
	Duty, Code, Words string
}

// Nearest rounds a clock time. A time in the middle goes up.
func Nearest(t time.Time, minutes int) time.Time {
	t = t.Truncate(time.Second)
	if minutes <= 1 {
		return t.Truncate(time.Minute)
	}
	step := time.Duration(minutes) * time.Minute
	_, off := t.Zone()
	shift := time.Duration(off%3600) * time.Second // a zone that is not on the hour
	return t.Add(shift + step/2).Truncate(step).Add(-shift)
}

// window gives the sleeping times that touch a stretch, one for each night, no longer
// than 8 hours also when the clocks change.
func (r Rules) nights(b Between) (out []Between) {
	z := r.zone()
	day := b.From.In(z).AddDate(0, 0, -1)
	for i := 0; ; i++ {
		d := time.Date(day.Year(), day.Month(), day.Day()+i, 0, 0, 0, 0, z)
		if d.After(b.To) {
			return out
		}
		from := time.Date(d.Year(), d.Month(), d.Day(), 0, r.Sleep.From, 0, 0, z)
		end := r.Sleep.To
		next := 0
		if end <= r.Sleep.From {
			next = 1
		}
		to := time.Date(d.Year(), d.Month(), d.Day()+next, 0, end, 0, 0, z)
		if to.Sub(from) > 8*time.Hour {
			to = from.Add(8 * time.Hour)
		}
		if w, ok := meet(Between{from, to}, b); ok {
			out = append(out, w)
		}
	}
}

func (r Rules) zone() *time.Location {
	if r.Zone == nil {
		return time.UTC
	}
	return r.Zone
}

func meet(a, b Between) (Between, bool) {
	c := Between{later(a.From, b.From), earlier(a.To, b.To)}
	return c, c.To.After(c.From)
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// without cuts pieces out of a stretch.
func without(b Between, cut []Between) []Between {
	left := []Between{b}
	for _, c := range cut {
		var next []Between
		for _, l := range left {
			if x, ok := meet(l, c); ok {
				if x.From.After(l.From) {
					next = append(next, Between{l.From, x.From})
				}
				if l.To.After(x.To) {
					next = append(next, Between{x.To, l.To})
				}
			} else {
				next = append(next, l)
			}
		}
		left = next
	}
	return left
}

// Count cuts one duty into time that is work and time that is not.
func (r Rules) Count(d Duty) (parts []Part, notes []Note) {
	on := Between{Nearest(d.From, r.Round), Nearest(d.To, r.Round)}
	if !on.To.After(on.From) {
		return nil, nil
	}
	note := func(code, form string, a ...any) { notes = append(notes, Note{d.ID, code, fmt.Sprintf(form, a...)}) }
	type off struct {
		Between
		why string
	}
	var offs []off
	// Phones send seconds, and time is counted in whole minutes. Whether a meal or a sleep is
	// long enough is asked of the seconds. Then the time off is cut to whole minutes, inward,
	// so that no piece of a minute of work gets lost.
	whole := func(b Between) Between {
		return Between{b.From.Add(time.Minute - 1).Truncate(time.Minute), b.To.Truncate(time.Minute)}
	}
	for _, m := range d.Off {
		if x, ok := meet(m, on); ok {
			if x.minutes() < 30 {
				note("short_meal", "A meal of %d minutes was counted as work. Only 30 minutes or more, fully off duty, may be left out (29 CFR 785.19).", x.minutes())
				continue
			}
			offs = append(offs, off{whole(x), "meal"})
		}
	}
	z := r.zone()
	if long := d.Long || d.Planned != nil && d.Planned.minutes() >= 24*60; long && r.Sleep.On {
		switch {
		case !d.Agreed:
			note("no_agreement", "Sleep was counted as work, because no agreement to leave it out is on file (29 CFR 785.22(a)).")
		case on.minutes() < 24*60-r.leeway():
			note("not_24", "Sleep was counted as work, because the duty was shorter than 24 hours (29 CFR 785.21).")
		default:
			for _, night := range r.nights(on) {
				var calls []Between
				for _, c := range d.Calls {
					c.To = c.To.Add(time.Duration(r.Sleep.AfterCall) * time.Minute)
					calls = append(calls, c)
				}
				left := without(night, calls)
				var all, longest int64
				for _, l := range left {
					all += l.minutes()
					longest = max(longest, l.minutes())
				}
				slept := all
				if r.Sleep.OnePiece {
					slept = longest
				}
				name := night.From.In(z).Format("January 2")
				if slept < r.Sleep.Least {
					note("little_sleep", "The night of %s was counted as work: calls left %s for sleep, and %s are needed (29 CFR 785.22(b)).", name, Clock(slept), Clock(r.Sleep.Least))
					continue
				}
				if all < night.minutes() {
					note("sleep_broken", "On the night of %s, %s of calls were counted as work.", name, Clock(night.minutes()-all))
				}
				for _, l := range left {
					if l = whole(l); l.To.After(l.From) {
						offs = append(offs, off{l, "sleep"})
					}
				}
			}
		}
	}
	// Cut the duty at every edge: time off, the start of a workweek, and extras.
	edges := []time.Time{on.From, on.To}
	edge := func(t time.Time) {
		if t.After(on.From) && t.Before(on.To) {
			edges = append(edges, t)
		}
	}
	for _, o := range offs {
		edge(o.From)
		edge(o.To)
	}
	for w := r.Week(on.From); w.Before(on.To); w = r.next(w) {
		edge(w)
	}
	type paid struct {
		Between
		n int
	}
	var more []paid
	for i, e := range r.Extras {
		day := on.From.In(z).AddDate(0, 0, -1)
		for k := 0; ; k++ {
			t := time.Date(day.Year(), day.Month(), day.Day()+k, 0, 0, 0, 0, z)
			if t.After(on.To) {
				break
			}
			if len(e.Weekdays) > 0 && !slices.Contains(e.Weekdays, t.Weekday()) {
				continue
			}
			next := 0
			if e.To <= e.From {
				next = 1
			}
			b := Between{time.Date(t.Year(), t.Month(), t.Day(), 0, e.From, 0, 0, z), time.Date(t.Year(), t.Month(), t.Day()+next, 0, e.To, 0, 0, z)}
			if x, ok := meet(b, on); ok {
				more = append(more, paid{x, i + 1})
				edge(x.From)
				edge(x.To)
			}
		}
	}
	slices.SortFunc(edges, func(a, b time.Time) int { return a.Compare(b) })
	for i := range len(edges) - 1 {
		p := Part{Duty: d.ID, Kind: d.Kind, From: edges[i], To: edges[i+1], Work: true}
		if !p.To.After(p.From) {
			continue
		}
		in := func(b Between) bool { return !p.From.Before(b.From) && !p.To.After(b.To) }
		for _, o := range offs {
			if in(o.Between) {
				p.Work, p.Why = false, o.why
			}
		}
		for _, m := range more { // the better one, when two fit
			if p.Work && in(m.Between) && (p.Extra == 0 || r.Extras[m.n-1].Cents > r.Extras[p.Extra-1].Cents) {
				p.Extra = m.n
			}
		}
		if n := len(parts); n > 0 && parts[n-1].To.Equal(p.From) && parts[n-1].Work == p.Work && parts[n-1].Why == p.Why && parts[n-1].Extra == p.Extra && !r.Week(p.From).Equal(p.From) {
			parts[n-1].To = p.To
			continue
		}
		parts = append(parts, p)
	}
	return parts, notes
}

// leeway is how much shorter than 24 hours a planned 24-hour duty may come out on the
// clock and still be one: a few minutes early or late at the change of shifts.
func (r Rules) leeway() int64 { return 15 }

// Week gives the start of the workweek that a moment is in.
func (r Rules) Week(t time.Time) time.Time {
	z := r.zone()
	l := t.In(z)
	back := (int(l.Weekday()) - int(r.WeekDay) + 7) % 7
	w := time.Date(l.Year(), l.Month(), l.Day()-back, 0, r.WeekStart, 0, 0, z)
	if w.After(t) {
		w = time.Date(l.Year(), l.Month(), l.Day()-back-7, 0, r.WeekStart, 0, 0, z)
	}
	return w
}

// Cut cuts parts where a workweek starts.
func (r Rules) Cut(parts []Part) (out []Part) {
	for _, p := range parts {
		for z := r.next(r.Week(p.From)); z.Before(p.To); z = r.next(z) {
			a := p
			a.To, p.From = z, z
			out = append(out, a)
		}
		out = append(out, p)
	}
	return out
}

func (r Rules) next(w time.Time) time.Time {
	l := w.In(r.zone())
	return time.Date(l.Year(), l.Month(), l.Day()+7, 0, r.WeekStart, 0, 0, r.zone())
}

// WeekEnd gives the start of the workweek after the one that begins at w.
func (r Rules) WeekEnd(w time.Time) time.Time { return r.next(w) }

// Line is one sum on a pay slip.
type Line struct {
	Code    string `json:"code"` // regular, extra, overtime, bonus_overtime, or an other kind of pay
	Kind    string `json:"kind"` // of work, or the name of the extra
	Minutes int64  `json:"minutes"`
	Rate    int64  `json:"rate_cents"` // for one hour; 0 where there is none
	Cents   int64  `json:"cents"`
	Why     string `json:"why"`
}

// WeekPay is one workweek of one person.
type WeekPay struct {
	Start    time.Time `json:"start"`
	Minutes  int64     `json:"minutes"`          // that are work
	Over     int64     `json:"overtime_minutes"` // after 40 hours
	Straight int64     `json:"straight_cents"`   // all the hours at their own rates, with extras
	Premium  int64     `json:"overtime_cents"`   // the half on top
	Regular  int64     `json:"regular_rate_hundredths"`
	Lines    []Line    `json:"lines"`
}

// Bonus is promised money that belongs to workweeks, such as for a month without a
// missed shift. It raises the regular rate (29 CFR 778.208 and 778.209).
type Bonus struct {
	Name  string
	Cents int64 // this workweek's share
}

// Week adds up one workweek: every hour at its own rate, and half the regular rate on top
// for each hour after 40. With several rates, the regular rate is all the pay of the week
// divided by all its hours (29 CFR 778.115), so nothing depends on which hours came last.
// rate gives cents an hour for a kind of work on a day.
func (r Rules) WeekPay(start time.Time, parts []Part, rate func(kind string, on time.Time) (int64, bool), bonus []Bonus, exempt bool) (WeekPay, error) {
	w := WeekPay{Start: start, Lines: []Line{}}
	type key struct {
		kind string
		rate int64
	}
	mins := map[key]int64{}
	extra := map[int]int64{}
	for _, p := range parts {
		if !p.Work {
			continue
		}
		c, ok := rate(p.Kind, p.From)
		if !ok {
			return w, fmt.Errorf("no rate for %s", p.Kind)
		}
		mins[key{p.Kind, c}] += p.Minutes()
		w.Minutes += p.Minutes()
		if p.Extra > 0 {
			extra[p.Extra] += p.Minutes()
		}
	}
	sum := new(big.Rat) // cents, exactly
	line := func(code, kind string, m, c int64, why string) {
		x := big.NewRat(m*c, 60)
		sum.Add(sum, x)
		l := Line{code, kind, m, c, cents(x), why}
		w.Lines = append(w.Lines, l)
		w.Straight += l.Cents
	}
	var ks []key
	for k := range mins {
		ks = append(ks, k)
	}
	slices.SortFunc(ks, func(a, b key) int { return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.rate, b.rate)) })
	for _, k := range ks {
		line("regular", k.kind, mins[k], k.rate, "")
	}
	for i, e := range r.Extras {
		if m := extra[i+1]; m > 0 {
			line("extra", e.Name, m, e.Cents, "")
		}
	}
	if w.Minutes == 0 {
		return w, nil
	}
	w.Regular = round(new(big.Rat).Mul(sum, big.NewRat(6000, w.Minutes)))
	if exempt || w.Minutes <= r.After {
		return w, nil
	}
	w.Over = w.Minutes - r.After
	// Half of the regular rate for each hour over: the pay of the week, divided by twice
	// its hours, times the hours over. Rounded up, so that rounding never takes a cent.
	half := new(big.Rat).Mul(sum, big.NewRat(w.Over, 2*w.Minutes))
	w.Premium = up(half)
	w.Lines = append(w.Lines, Line{"overtime", "", w.Over, round(new(big.Rat).Mul(sum, big.NewRat(30, w.Minutes))), w.Premium, fmt.Sprintf("%s after 40 hours, at half of the regular rate of $%s. The hours themselves are in the lines above.", Clock(w.Over), dollars(w.Regular))})
	for _, b := range bonus {
		if x := OnBonus(b.Cents, w.Over, w.Minutes); x > 0 {
			w.Premium += x
			w.Lines = append(w.Lines, Line{"bonus_overtime", b.Name, w.Over, 0, x, "A promised bonus raises the regular rate, so overtime is owed on it too (29 CFR 778.209)."})
		}
	}
	return w, nil
}

// OnBonus is the overtime owed on one workweek's share of a promised bonus: half of what
// it adds to each hour, for each hour over 40 (29 CFR 778.209(b)). Rounded up.
func OnBonus(cents, over, minutes int64) int64 {
	if cents <= 0 || over <= 0 || minutes <= 0 {
		return 0
	}
	return up(new(big.Rat).Mul(big.NewRat(cents, 1), big.NewRat(over, 2*minutes)))
}

func cents(x *big.Rat) int64 { return round(x) }

// round goes to the nearest whole number, and up from the middle.
func round(x *big.Rat) int64 {
	n := new(big.Int).Add(new(big.Int).Mul(x.Num(), big.NewInt(2)), x.Denom())
	return new(big.Int).Div(n, new(big.Int).Mul(x.Denom(), big.NewInt(2))).Int64()
}

func up(x *big.Rat) int64 {
	q, m := new(big.Int).DivMod(x.Num(), x.Denom(), new(big.Int))
	if m.Sign() > 0 {
		return q.Int64() + 1
	}
	return q.Int64()
}

// dollars writes hundredths of a cent as dollars with four places.
func dollars(h int64) string { return fmt.Sprintf("%d.%04d", h/10000, h%10000) }

// Clock writes minutes as hours and minutes.
func Clock(m int64) string {
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	if m%60 == 0 {
		return fmt.Sprintf("%d h", m/60)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}
