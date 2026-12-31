package calc

import (
	"cmp"
	"math"
	"math/big"
	"slices"
)

// Sum is many rides together.
type Sum struct {
	Name    string `json:"name"`
	Rides   int    `json:"rides"`
	Empty   int    `json:"empty_calls"` // nobody was carried
	Miles   int64  `json:"miles_tenths"`
	Minutes int64  `json:"minutes"`
	Cost    Cost   `json:"cost"`
	// Only rides whose money is settled are compared with their cost. The rest is counted.
	Settled     int    `json:"settled"`
	SettledCost Cost   `json:"settled_cost"`
	Got         int64  `json:"got_cents"` // for the settled ones
	Waiting     int    `json:"waiting"`
	SoFar       int64  `json:"so_far_cents"` // already paid on the ones that wait
	Open        int64  `json:"open_cents"`
	Verdict     string `json:"verdict"`
}

// Add counts one call.
func (s *Sum) Add(c *Call, x *Cost) {
	if !c.Carried() {
		s.Empty++
		return
	}
	s.Rides++
	s.Miles += c.Miles
	s.Minutes += c.Minutes
	s.Cost.Add(x)
	if c.Open == 0 {
		s.Settled++
		s.Got += c.Paid
		s.SettledCost.Add(x)
	} else {
		s.Waiting++
		s.SoFar += c.Paid
		s.Open += c.Open
	}
}

// What a contract, a payer or a kind of ride does for the agency.
const (
	Loses  = "loses"   // the money does not even cover what the ride itself adds
	Helps  = "helps"   // it covers that and a part of the ambulance, not its full share
	Earns  = "earns"   // it covers its full share
	TooFew = "too_few" // under ten settled rides say little
)

// Few is how many settled rides it takes to say something.
const Few = 10

// Judge fills in the verdict.
func (s *Sum) Judge() {
	switch {
	case s.Settled < Few:
		s.Verdict = TooFew
	case s.Got < s.SettledCost.Gone[Ride]:
		s.Verdict = Loses
	case s.Got < s.SettledCost.All:
		s.Verdict = Helps
	default:
		s.Verdict = Earns
	}
}

// Avg is cents a ride, to the nearest cent.
func Avg(cents int64, n int) int64 { return round(cents, int64(n)) }

func round(a, b int64) int64 {
	if b == 0 {
		return 0
	}
	if a < 0 {
		return -((-a + b/2) / b)
	}
	return (a + b/2) / b
}

// up divides and rounds away from the agency's loss.
func up(a, b int64) int64 {
	if a <= 0 {
		return 0
	}
	return (a + b - 1) / b
}

// Floor is the lowest price that brings back what rides cost.
type Floor struct {
	Mile  int64            `json:"cost_mile_cents"`
	Base  map[string]int64 `json:"cost_cents"`
	Rides map[string]int   `json:"rides"`
}

// FloorOf finds one price for a mile and one for each level, so that the rides of every level
// together bring in at least what they cost. The price for a mile is how much more a longer ride
// cost than a shorter one of the same level, and never less than the driving itself.
func FloorOf(calls []Call, of map[string]*Cost) *Floor {
	type level struct {
		n, miles, cost int64
	}
	l, driving, miles := map[string]*level{}, int64(0), int64(0)
	for i := range calls {
		c := &calls[i]
		x := of[c.ID]
		if !c.Carried() || x == nil {
			continue
		}
		if l[c.Level] == nil {
			l[c.Level] = &level{}
		}
		v := l[c.Level]
		v.n++
		v.miles += c.Miles
		v.cost += x.All
		driving += x.Part[Driving]
		miles += c.Miles
	}
	f := &Floor{Base: map[string]int64{}, Rides: map[string]int{}}
	if len(l) == 0 {
		return f
	}
	var up2, down float64
	for i := range calls {
		c := &calls[i]
		x := of[c.ID]
		if !c.Carried() || x == nil {
			continue
		}
		v := l[c.Level]
		dm := float64(c.Miles)/10 - float64(v.miles)/10/float64(v.n)
		up2 += dm * (float64(x.All) - float64(v.cost)/float64(v.n))
		down += dm * dm
	}
	if miles > 0 {
		f.Mile = max(0, up(driving*10, miles))
	}
	if down > 0 {
		f.Mile = max(f.Mile, int64(math.Ceil(up2/down)))
	}
	// A mile may not cost so much that a level needs no price of its own.
	for _, v := range l {
		if v.miles > 0 {
			f.Mile = min(f.Mile, max(0, v.cost*10/v.miles))
		}
	}
	for k, v := range l {
		f.Rides[k] = int(v.n)
		f.Base[k] = up(v.cost*10-f.Mile*v.miles, v.n*10)
	}
	return f
}

// Even says how many rides a month it takes for nothing to be lost.
type Even struct {
	Rides    int   `json:"rides"`     // as many as there are, a month
	Need     int   `json:"need"`      // 0 when no number is enough
	Got      int64 `json:"got_cents"` // a ride brings
	Adds     int64 `json:"adds_cents"`
	Steady   int64 `json:"steady_cents"` // costs a month that stay, less other income
	Hopeless bool  `json:"hopeless"`     // a ride brings less than it adds
}

// EvenOf works it out from settled rides and the average month.
func EvenOf(all *Sum, income int64, months int) Even {
	e := Even{}
	if months < 1 || all.Settled < Few {
		return e
	}
	e.Rides = int(round(int64(all.Rides), int64(months)))
	e.Got = Avg(all.Got, all.Settled)
	e.Adds = Avg(all.SettledCost.Gone[Ride], all.Settled)
	e.Steady = max(0, round(all.Cost.Gone[Shift]+all.Cost.Gone[Fixed]-income, int64(months)))
	switch {
	case e.Got <= e.Adds:
		e.Hopeless = e.Steady > 0
	default:
		e.Need = int(up(e.Steady, e.Got-e.Adds))
	}
	return e
}

// Offer is a contract somebody thinks about.
type Offer struct {
	Rides   int    `json:"rides_a_month"`
	Level   string `json:"level"`
	Pool    string `json:"pool"`
	Miles   int64  `json:"miles_tenths"` // of one ride, with the patient
	Empty   int64  `json:"empty_tenths"` // and without
	Minutes int64  `json:"minutes"`
	Base    int64  `json:"base_cents"`
	Mile    int64  `json:"mile_cents"`
}

// Terms is what the agency's own months say about any ride. All per month or per piece, in cents.
type Terms struct {
	MileTenths  int64 // what driving costs, for 1,000 tenths of a mile, all miles
	Things      int64 // supplies and drugs for a ride
	Call        int64 // handling that comes with a ride, in cents
	ChargeBps   int64 // a billing fee as a share of the charge, in hundredths of a percent
	EmptyCalls  int64 // calls without a patient for 1,000 rides
	Duty, Busy  int64 // minutes a month in this group
	Best        int64 // the busiest this group ever was, in hundredths of a percent
	Hourly      int64 // an hour on duty more
	PerMinute   int64 // the ambulance and its crew, for 1,000 minutes, waiting included
	OverheadBps int64 // office and the like, on top of everything else
}

// Answer is what an offer would do in a month.
type Answer struct {
	Brings     int64  `json:"brings_cents"`
	Adds       int64  `json:"adds_cents"`        // because of the rides alone
	MoreHours  int64  `json:"more_minutes"`      // on duty, when the ambulances there are cannot take it
	HoursCost  int64  `json:"more_hours_cents"`  //
	Leaves     int64  `json:"leaves_cents"`      // brings, less both
	FullShare  int64  `json:"full_share_cents"`  // what these rides would cost with everything
	AfterFull  int64  `json:"after_full_cents"`  // brings, less that
	BusyBefore int64  `json:"busy_before_bps"`   //
	BusyAfter  int64  `json:"busy_after_bps"`    //
	BestBps    int64  `json:"busiest_ever_bps"`  //
	LowestBase int64  `json:"lowest_base_cents"` // so that nothing is lost, with the same price a mile
	FullBase   int64  `json:"full_base_cents"`   // so that the full share is paid
	Verdict    string `json:"verdict"`
}

// Weigh works an offer out.
func Weigh(o *Offer, t *Terms) *Answer {
	n := int64(o.Rides)
	a := &Answer{BestBps: t.Best}
	price := o.Base + round(o.Mile*o.Miles, 10)
	a.Brings = n * price
	calls := n*1000 + n*t.EmptyCalls // in thousandths
	ride := t.Things + t.Call + round(price*t.ChargeBps, 10000)
	driving := up(up((o.Miles+o.Empty)*t.MileTenths, 1000)*calls, 1000)
	a.Adds = n*ride + driving
	minutes := up(calls*o.Minutes, 1000)
	if t.Duty > 0 {
		a.BusyBefore = t.Busy * 10000 / t.Duty
		a.BusyAfter = (t.Busy + minutes) * 10000 / t.Duty
	}
	if t.Best > 0 {
		if need := up((t.Busy+minutes)*10000, t.Best); need > t.Duty {
			a.MoreHours = need - t.Duty
			a.BusyAfter = t.Best
		}
	} else {
		a.MoreHours = minutes
	}
	a.HoursCost = up(a.MoreHours*t.Hourly, 60)
	a.Leaves = a.Brings - a.Adds - a.HoursCost
	a.FullShare = a.Adds + up(minutes*t.PerMinute, 1000)
	a.FullShare += up(a.FullShare*t.OverheadBps, 10000)
	a.AfterFull = a.Brings - a.FullShare
	if n > 0 {
		// The billing fee grows with the price, so a price has to bring a little more than what is missing.
		keep := max(1, 10000-t.ChargeBps)
		a.LowestBase = max(0, o.Base-floorOf(a.Leaves, 10000, n*keep))
		over := max(1, 1e8-t.ChargeBps*(10000+t.OverheadBps))
		a.FullBase = max(0, o.Base-floorOf(a.AfterFull, 1e8, n*over))
	}
	switch {
	case a.Leaves < 0:
		a.Verdict = Loses
	case a.AfterFull < 0:
		a.Verdict = Helps
	default:
		a.Verdict = Earns
	}
	return a
}

// floorOf is a times b divided by c, rounded down, however large a times b is.
func floorOf(a, b, c int64) int64 {
	x := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	return x.Div(x, big.NewInt(c)).Int64() // c is positive, so this rounds down
}

// By adds calls up by any name.
func By(calls []Call, of map[string]*Cost, name func(*Call) string) []*Sum {
	m := map[string]*Sum{}
	for i := range calls {
		c := &calls[i]
		n := name(c)
		if m[n] == nil {
			m[n] = &Sum{Name: n}
		}
		m[n].Add(c, of[c.ID])
	}
	out := make([]*Sum, 0, len(m))
	for _, s := range m {
		s.Judge()
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b *Sum) int { return cmp.Or(cmp.Compare(b.Rides, a.Rides), cmp.Compare(a.Name, b.Name)) })
	return out
}
