// Package check says the rules for spreading costs a second time, in fractions and one call at a time.
// Tests and the proof hold the real program against it. Nothing else uses it.
package check

import (
	"math/big"

	"loadedmile/costs/calc"
)

func Q(a, b int64) *big.Rat { return big.NewRat(a, b) }

// Slow is the same thing said again, one call at a time and in fractions, without rounding.
func Slow(m *calc.Month) (cost map[string][calc.GoneCount]*big.Rat, parts map[string][calc.PartCount]*big.Rat) {
	cost, parts = map[string][calc.GoneCount]*big.Rat{}, map[string][calc.PartCount]*big.Rat{}
	for _, c := range m.Calls {
		var g [calc.GoneCount]*big.Rat
		var p [calc.PartCount]*big.Rat
		for i := range g {
			g[i] = new(big.Rat)
		}
		for i := range p {
			p[i] = new(big.Rat)
		}
		cost[c.ID], parts[c.ID] = g, p
	}
	give := func(id string, part, gone int, x *big.Rat) {
		cost[id][gone].Add(cost[id][gone], x)
		parts[id][part].Add(parts[id][part], x)
	}
	pools := map[string]bool{}
	duty := int64(0)
	for p, d := range m.Duty {
		pools[p] = true
		duty += d
	}
	for _, c := range m.Calls {
		pools[c.Pool] = true
	}
	count := func(ok func(*calc.Call) bool, w func(*calc.Call) int64) int64 {
		n := int64(0)
		for i := range m.Calls {
			if ok(&m.Calls[i]) {
				n += w(&m.Calls[i])
			}
		}
		return n
	}
	one := func(*calc.Call) int64 { return 1 }
	stray := [calc.GoneCount]*big.Rat{new(big.Rat), new(big.Rat), new(big.Rat)}
	hand := func(x *big.Rat, part, gone int, ok func(*calc.Call) bool, w func(*calc.Call) int64) {
		if count(ok, one) == 0 {
			stray[gone].Add(stray[gone], x)
			return
		}
		if count(ok, w) == 0 {
			w = one
		}
		n := count(ok, w)
		for i := range m.Calls {
			if c := &m.Calls[i]; ok(c) {
				give(c.ID, part, gone, new(big.Rat).Mul(x, Q(w(c), n)))
			}
		}
	}
	gone := map[string]int{calc.WithRide: calc.Ride, calc.WithShift: calc.Shift, calc.Stays: calc.Fixed}
	var last []calc.Line
	for _, l := range m.Lines {
		k, _ := calc.KindOf(l.Kind)
		in := func(c *calc.Call) bool { return l.Pool == "" || c.Pool == l.Pool }
		carried := func(c *calc.Call) bool { return in(c) && c.Carried() }
		x, g := Q(l.Cents, 1), gone[k.Goes]
		switch k.By {
		case calc.ByHours:
			for p := range pools {
				part := new(big.Rat)
				switch {
				case l.Pool == p:
					part.Set(x)
				case l.Pool != "":
				case duty > 0:
					part.Mul(x, Q(m.Duty[p], duty))
				default:
					part.Mul(x, Q(1, int64(len(pools))))
				}
				here := func(c *calc.Call) bool { return c.Pool == p }
				minutes := func(c *calc.Call) int64 { return c.Minutes }
				used := count(here, minutes)
				busy := new(big.Rat).Set(part)
				if m.Duty[p] > used {
					busy.Mul(part, Q(used, m.Duty[p]))
				}
				hand(busy, calc.Busy, g, here, minutes)
				hand(new(big.Rat).Sub(part, busy), calc.Ready, g, here, one)
			}
			if len(pools) == 0 || l.Pool != "" && !pools[l.Pool] {
				stray[g].Add(stray[g], x)
			}
		case calc.ByMiles:
			hand(x, calc.Driving, g, in, func(c *calc.Call) int64 { return c.Miles + c.Empty })
		case calc.ByRides:
			hand(x, calc.Things, g, carried, one)
		case calc.ByCalls:
			hand(x, calc.Handling, g, in, one)
		case calc.ByCharge:
			hand(x, calc.Handling, g, carried, func(c *calc.Call) int64 { return c.Charge })
		case calc.Spread:
			last = append(last, l)
		}
	}
	spread := func(only func(calc.Line) bool, ok func(calc.Line) func(*calc.Call) bool) {
		sum := new(big.Rat)
		before := map[string]*big.Rat{}
		for id, g := range cost {
			before[id] = new(big.Rat).Add(g[0], new(big.Rat).Add(g[1], g[2]))
			if before[id].Sign() < 0 {
				before[id].SetInt64(0)
			}
		}
		for _, l := range last {
			if !only(l) {
				continue
			}
			k, _ := calc.KindOf(l.Kind)
			f := ok(l)
			sum.SetInt64(0)
			n := int64(0)
			for i := range m.Calls {
				if f(&m.Calls[i]) {
					n++
					sum.Add(sum, before[m.Calls[i].ID])
				}
			}
			if n == 0 {
				stray[gone[k.Goes]].Add(stray[gone[k.Goes]], Q(l.Cents, 1))
				continue
			}
			for i := range m.Calls {
				if c := &m.Calls[i]; f(c) {
					w := Q(1, n)
					if sum.Sign() > 0 {
						w = new(big.Rat).Quo(before[c.ID], sum)
					}
					give(c.ID, calc.Overhead, gone[k.Goes], w.Mul(w, Q(l.Cents, 1)))
				}
			}
		}
	}
	spread(func(l calc.Line) bool { return l.Pool != "" }, func(l calc.Line) func(*calc.Call) bool { return func(c *calc.Call) bool { return c.Pool == l.Pool } })
	// Calls without a patient.
	for i := range m.Calls {
		c := &m.Calls[i]
		if c.Carried() {
			continue
		}
		who := func(d *calc.Call) bool { return d.Carried() && c.Contract != "" && d.Contract == c.Contract }
		if count(who, one) == 0 {
			who = func(d *calc.Call) bool { return d.Carried() && d.Pool == c.Pool }
		}
		if count(who, one) == 0 {
			who = (*calc.Call).Carried
		}
		if count(who, one) == 0 {
			continue
		}
		for g, x := range cost[c.ID] {
			hand(new(big.Rat).Set(x), calc.Empties, g, who, one)
		}
		for g := range cost[c.ID] {
			cost[c.ID][g].SetInt64(0)
		}
	}
	for g, x := range stray {
		hand(new(big.Rat).Set(x), calc.Ready, g, (*calc.Call).Carried, one)
	}
	spread(func(l calc.Line) bool { return l.Pool == "" }, func(calc.Line) func(*calc.Call) bool { return (*calc.Call).Carried })
	return cost, parts
}

// All is what a ride cost, in exact cents.
func All(c [calc.GoneCount]*big.Rat) *big.Rat {
	return new(big.Rat).Add(c[0], new(big.Rat).Add(c[1], c[2]))
}

// Far is how many cents a whole number is away from a fraction.
func Far(a *big.Rat, b int64) float64 {
	f, _ := new(big.Rat).Sub(a, Q(b, 1)).Float64()
	return max(f, -f)
}
