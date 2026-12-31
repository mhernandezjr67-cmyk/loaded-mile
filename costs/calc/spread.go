package calc

import (
	"cmp"
	"math/bits"
	"slices"
)

// share cuts total into parts in proportion to weights. The parts add up to total exactly:
// what rounding leaves goes, cent by cent, to the parts that lost most. Without any weight all parts are alike.
func share(total int64, weights []int64) []int64 {
	out := make([]int64, len(weights))
	if len(weights) == 0 || total == 0 {
		return out
	}
	var sum uint64
	for _, w := range weights {
		sum += uint64(max(w, 0))
	}
	if sum == 0 {
		weights = slices.Repeat([]int64{1}, len(weights))
		sum = uint64(len(weights))
	}
	sign := int64(1)
	if total < 0 {
		sign, total = -1, -total
	}
	type rest struct {
		i int
		r uint64
	}
	rests, left := make([]rest, 0, len(weights)), total
	for i, w := range weights {
		if w <= 0 {
			continue
		}
		hi, lo := bits.Mul64(uint64(total), uint64(w))
		q, r := bits.Div64(hi, lo, sum) // w is at most sum, so q is at most total
		out[i] = int64(q)
		left -= int64(q)
		rests = append(rests, rest{i, r})
	}
	slices.SortFunc(rests, func(a, b rest) int { return cmp.Or(cmp.Compare(b.r, a.r), cmp.Compare(a.i, b.i)) })
	for _, x := range rests[:left] {
		out[x.i]++
	}
	for i := range out {
		out[i] *= sign
	}
	return out
}

// ByMonth cuts a cost into equal months, and keeps of each what is for ambulances. The kept part of
// all months together is the kept part of the whole, to the nearest cent.
func ByMonth(cents int64, months, shareBps int) []int64 {
	return share(round(cents*int64(shareBps), 10000), slices.Repeat([]int64{1}, max(1, months)))
}

// Line is one cost of one month.
type Line struct {
	Kind  string
	Pool  string // the ambulances it is for; empty for all
	Cents int64
}

// Call is one time an ambulance went out.
type Call struct {
	ID       string
	Pool     string // the group of ambulances it came from, such as emergency or planned
	Level    string // the billing code; empty when nobody was carried
	Minutes  int64  // from the call to being free again
	Miles    int64  // with the patient, in tenths
	Empty    int64  // without one, in tenths
	Payer    string
	Contract string // the facility or city it was driven for
	Charge   int64
	Paid     int64
	Open     int64
}

// Carried says whether somebody was in the ambulance.
func (c *Call) Carried() bool { return c.Level != "" }

// The parts of what a ride cost, in the order people see them.
const (
	Busy     = iota // the ambulance and its crew while they were on this call
	Ready           // the same ambulances while they waited for a call
	Driving         // fuel, repairs
	Things          // supplies, drugs
	Handling        // dispatch and billing
	Overhead        // office, insurance, everything that serves all rides
	Empties         // calls where nobody was carried
	PartCount
)

// PartWords say them plainly.
var PartWords = [PartCount]string{"The ambulance and crew on the call", "The same ambulances standing ready", "Fuel and repairs", "Supplies and drugs", "Dispatch and billing", "Office, insurance and the like", "Calls where nobody was carried"}

// The same cost, by when it would go away.
const (
	Ride = iota
	Shift
	Fixed
	GoneCount
)

// Cost is what one ride cost, cut in two ways. Both add up to All.
type Cost struct {
	All  int64            `json:"all_cents"`
	Part [PartCount]int64 `json:"parts"`
	Gone [GoneCount]int64 `json:"gone"`
}

func (c *Cost) add(part, gone int, cents int64) {
	c.All += cents
	c.Part[part] += cents
	c.Gone[gone] += cents
}

// Add puts another cost on top.
func (c *Cost) Add(d *Cost) {
	c.All += d.All
	for i, x := range d.Part {
		c.Part[i] += x
	}
	for i, x := range d.Gone {
		c.Gone[i] += x
	}
}

// fine is a cost in millionths of a cent, by part and by when it goes away.
type fine [PartCount][GoneCount]int64

const million = 1_000_000

func (f *fine) sum() (n int64) {
	for _, p := range f {
		for _, x := range p {
			n += x
		}
	}
	return n
}

// whole rounds costs to cents once, at the very end. All of them add up to total, and each is
// less than a cent from what it was. The parts of each add up to it again.
func whole(costs []*fine, total int64) []*Cost {
	out := make([]*Cost, len(costs))
	sums := make([]int64, len(costs))
	for i, f := range costs {
		sums[i] = f.sum()
	}
	cents := nearest(sums, total)
	for i, f := range costs {
		var flat []int64
		for _, p := range f {
			flat = append(flat, p[:]...)
		}
		out[i] = &Cost{}
		for j, c := range nearest(flat, cents[i]) {
			out[i].add(j/GoneCount, j%GoneCount, c)
		}
	}
	return out
}

// nearest turns millionths into cents that add up to total, which is less than a cent an entry away.
func nearest(l []int64, total int64) []int64 {
	out, order := make([]int64, len(l)), make([]int, 0, len(l))
	left := total
	for i, x := range l {
		out[i] = x / million
		if x%million < 0 {
			out[i]--
		}
		left -= out[i]
		if x != 0 {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(l[b]-out[b]*million, l[a]-out[a]*million) })
	for n := 0; left != 0 && len(order) > 0; n++ {
		if left > 0 {
			out[order[n%len(order)]]++
			left--
		} else {
			out[order[len(order)-1-n%len(order)]]--
			left++
		}
	}
	return out
}

// Month is everything about one month that costs depend on.
type Month struct {
	Lines []Line
	Duty  map[string]int64 // minutes on duty, by pool
	Calls []Call
}

// Pool is how a group of ambulances was used.
type Pool struct {
	Name    string `json:"pool"`
	Duty    int64  `json:"duty_minutes"`
	Busy    int64  `json:"busy_minutes"`
	Calls   int    `json:"calls"`
	Rides   int    `json:"rides"`
	Hourly  int64  `json:"hour_cents"`  // what an hour on duty costs that would go away with it
	Hours   int64  `json:"hours_cents"` // everything that is spread by its hours
	Overrun bool   `json:"overrun"`     // busy for longer than on duty, so something is wrong
}

// Done is a month whose cost is spread.
type Done struct {
	Total int64            // all costs of the month
	Of    map[string]*Cost // every ride with a patient, by ID
	Pools []Pool
	// Left is what could not be given to any ride, because nobody was carried all month.
	Left int64
}

var goneIndex = map[string]int{WithRide: Ride, WithShift: Shift, Stays: Fixed}

// Work spreads the month. What all rides cost and Left add up to Total, always.
func Work(m *Month) *Done {
	calls := slices.Clone(m.Calls)
	slices.SortFunc(calls, func(a, b Call) int { return cmp.Compare(a.ID, b.ID) })
	d := &Done{Of: map[string]*Cost{}}
	cost := make([]fine, len(calls))
	names := map[string]int{}
	pool := func(n string) *Pool {
		i, ok := names[n]
		if !ok {
			i = len(d.Pools)
			names[n] = i
			d.Pools = append(d.Pools, Pool{Name: n})
		}
		return &d.Pools[i]
	}
	for _, n := range sorted(m.Duty) {
		pool(n).Duty = m.Duty[n]
	}
	in := map[string][]int{} // calls by pool
	for i := range calls {
		c := &calls[i]
		p := pool(c.Pool)
		p.Busy += c.Minutes
		p.Calls++
		if c.Carried() {
			p.Rides++
		}
		in[c.Pool] = append(in[c.Pool], i)
	}

	// From here on everything is in millionths of a cent. What is spread alike is added up first.
	type key struct {
		pool, by string
		part     int
		gone     int
	}
	sums, order := map[key]int64{}, []key{}
	put := func(k key, cents int64) {
		if _, ok := sums[k]; !ok {
			order = append(order, k)
		}
		sums[k] += cents
	}
	part := map[string]int{ByHours: Busy, ByMiles: Driving, ByRides: Things, ByCalls: Handling, ByCharge: Handling, Spread: Overhead}
	for _, l := range m.Lines {
		k := kinds[l.Kind]
		if k.Key == "" {
			k = kinds["other"]
		}
		d.Total += l.Cents
		put(key{l.Pool, k.By, part[k.By], goneIndex[k.Goes]}, l.Cents*million)
	}
	// Hours that belong to no group are cut by how long each group was on duty.
	for _, k := range slices.Clone(order) {
		if k.by != ByHours || k.pool != "" || len(d.Pools) == 0 {
			continue
		}
		w := make([]int64, len(d.Pools))
		for i, p := range d.Pools {
			w[i] = p.Duty
		}
		for i, c := range share(sums[k], w) {
			put(key{d.Pools[i].Name, "pool hours", k.part, k.gone}, c)
		}
		sums[k] = 0
	}
	slices.SortStableFunc(order, func(a, b key) int { // everything else before what is spread over everything else
		return cmp.Compare(b2i(a.by == Spread), b2i(b.by == Spread))
	})

	var stray [GoneCount]int64 // for ambulances that never went out
	over := func(who []int, weight func(int) int64, part, gone int, cents int64) {
		if len(who) == 0 {
			stray[gone] += cents
			return
		}
		w := make([]int64, len(who))
		for j, i := range who {
			w[j] = weight(i)
		}
		for j, c := range share(cents, w) {
			cost[who[j]][part][gone] += c
		}
	}
	one := func(int) int64 { return 1 }
	all := make([]int, len(calls))
	for i := range all {
		all[i] = i
	}
	carried := func(l []int) []int {
		return slices.DeleteFunc(slices.Clone(l), func(i int) bool { return !calls[i].Carried() })
	}
	overhead := [GoneCount]int64{}
	for _, k := range order {
		cents := sums[k]
		who := all
		if k.pool != "" {
			who = in[k.pool]
		}
		switch k.by {
		case ByHours, "pool hours":
			if k.pool == "" {
				continue // cut above, or there is no group at all
			}
			p := pool(k.pool)
			p.Hours += cents
			if k.gone == Shift {
				p.Hourly += cents // made an hourly amount at the end
			}
			used := cents
			if p.Duty > p.Busy {
				used = share(cents, []int64{p.Busy, p.Duty - p.Busy})[0]
			}
			over(who, func(i int) int64 { return calls[i].Minutes }, Busy, k.gone, used)
			over(who, one, Ready, k.gone, cents-used)
		case ByMiles:
			over(who, func(i int) int64 { return calls[i].Miles + calls[i].Empty }, k.part, k.gone, cents)
		case ByCalls:
			over(who, one, k.part, k.gone, cents)
		case ByRides:
			over(carried(who), one, k.part, k.gone, cents)
		case ByCharge:
			over(carried(who), func(i int) int64 { return calls[i].Charge }, k.part, k.gone, cents)
		default:
			if k.pool != "" { // the overhead of one group stays there
				base := make([]int64, len(calls))
				for _, i := range who {
					base[i] = max(cost[i].sum(), 0)
				}
				over(who, func(i int) int64 { return base[i] }, Overhead, k.gone, cents)
				continue
			}
			overhead[k.gone] += cents
		}
	}
	for i := range d.Pools {
		p := &d.Pools[i]
		p.Overrun = p.Busy > p.Duty
		p.Hours = round(p.Hours, million)
		if p.Duty > 0 {
			p.Hourly = round(p.Hourly/million*60+p.Hourly%million*60/million, p.Duty)
		} else {
			p.Hourly = 0
		}
	}
	// The hours of all groups are known here, but there may have been no group.
	for _, k := range order {
		if k.by == ByHours && k.pool == "" && len(d.Pools) == 0 {
			stray[k.gone] += sums[k]
		}
	}

	// A call where nobody was carried still cost money. The rides of the same contract carry it,
	// or else the rides of the same ambulances, or else all rides.
	some := carried(all)
	if len(some) == 0 {
		d.Left = d.Total
		return d
	}
	own, group := map[string][]int{}, map[string][]int{}
	for _, i := range some {
		c := &calls[i]
		own[c.Contract] = append(own[c.Contract], i)
		group[c.Pool] = append(group[c.Pool], i)
	}
	empty := map[string]*[GoneCount]int64{} // summed by who carries it
	who := map[string][]int{}
	for i := range calls {
		c := &calls[i]
		if c.Carried() {
			continue
		}
		at, l := "all", some
		if x := own[c.Contract]; c.Contract != "" && len(x) > 0 {
			at, l = "contract "+c.Contract, x
		} else if x := group[c.Pool]; len(x) > 0 {
			at, l = "pool "+c.Pool, x
		}
		if empty[at] == nil {
			empty[at], who[at] = &[GoneCount]int64{}, l
		}
		for _, p := range cost[i] {
			for g, x := range p {
				empty[at][g] += x
			}
		}
	}
	for _, at := range sorted(empty) {
		for g, cents := range empty[at] {
			over(who[at], one, Empties, g, cents)
		}
	}
	for g, cents := range stray {
		over(some, one, Ready, g, cents)
	}
	base := make([]int64, len(calls))
	for _, i := range some {
		base[i] = max(cost[i].sum(), 0)
	}
	for g, cents := range overhead {
		over(some, func(i int) int64 { return base[i] }, Overhead, g, cents)
	}
	costs := make([]*fine, len(some))
	for j, i := range some {
		costs[j] = &cost[i]
	}
	for j, x := range whole(costs, d.Total) {
		d.Of[calls[some[j]].ID] = x
	}
	return d
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func sorted[V any](m map[string]V) []string {
	l := make([]string, 0, len(m))
	for k := range m {
		l = append(l, k)
	}
	slices.Sort(l)
	return l
}
