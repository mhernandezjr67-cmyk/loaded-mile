package sums

import (
	"math"
	"slices"

	"loadedmile/reports/facts"
)

// Spread says how many days something takes. Trips that still wait count too: leaving them out would make a slow payer
// look fast. This is the Kaplan-Meier estimate. A nil value means that so many have not got there yet.
type Spread struct {
	Trips  int  `json:"trips"`
	Done   int  `json:"done"`
	Median *int `json:"median_days"` // half are done by then
	Most   *int `json:"most_days"`   // nine in ten are done by then
}

type wait struct {
	days int
	done bool
}

func spread(list []wait) Spread {
	s := Spread{Trips: len(list)}
	slices.SortFunc(list, func(a, b wait) int {
		if a.days != b.days {
			return a.days - b.days
		}
		if a.done != b.done { // on one day, those that got there come before those we stop watching
			if a.done {
				return -1
			}
			return 1
		}
		return 0
	})
	left, risk := 1.0, len(list)
	for i := 0; i < len(list); {
		d, done, all := list[i].days, 0, 0
		for ; i < len(list) && list[i].days == d; i++ {
			all++
			if list[i].done {
				done++
			}
		}
		if done > 0 {
			left *= 1 - float64(done)/float64(risk)
			s.Done += done
			if s.Median == nil && left <= 0.5+1e-12 {
				s.Median = &d
			}
			if s.Most == nil && left <= 0.1+1e-12 {
				s.Most = &d
			}
		}
		risk -= all
	}
	return s
}

// Speed is how long the steps take for the trips of a filter.
type Speed struct {
	ToClaim  Spread            `json:"trip_to_claim"`
	ToMoney  Spread            `json:"trip_to_first_money"`
	ToAnswer map[string]Spread `json:"claim_to_answer"` // by payer
}

func speed(a *facts.Agency, f Filter) Speed {
	var claim, money []wait
	answer := map[string][]wait{}
	for i := range a.Trips {
		t := &a.Trips[i]
		if !f.takes(t) || !rode(t, f.AsOf) {
			continue
		}
		// We watch a trip until it is closed or until the day of the report.
		end := f.AsOf
		if t.Closed != facts.None && t.Closed < end {
			end = t.Closed
		}
		until := func(d Day) wait {
			if d != facts.None && d <= f.AsOf {
				return wait{int(max(d-t.Service, 0)), true}
			}
			return wait{int(max(end-t.Service, 0)), false}
		}
		if First(t) != NoPayer {
			sent := facts.None
			for _, c := range t.Claims {
				if c.Sent != facts.None && (sent == facts.None || c.Sent < sent) {
					sent = c.Sent
				}
			}
			claim = append(claim, until(sent))
		}
		got := facts.None
		for _, m := range t.Money {
			if (m.Kind == facts.Payer || m.Kind == facts.Patient) && m.Cents < 0 && (got == facts.None || m.Day < got) {
				got = m.Day
			}
		}
		money = append(money, until(got))
		// From sending a claim to the payer's first word on it.
		seen := map[string]bool{}
		for _, c := range t.Claims {
			if c.Crossed || c.Sent == facts.None || c.Sent > f.AsOf || seen[c.Payer] || c.Refused != facts.None && c.Refused <= f.AsOf {
				continue
			}
			seen[c.Payer] = true
			w := wait{int(max(end-c.Sent, 0)), false}
			for _, x := range t.Answers {
				if x.Payer == c.Payer && x.Day >= c.Sent && x.Day <= f.AsOf {
					w = wait{int(x.Day - c.Sent), true}
					break
				}
			}
			answer[c.Payer] = append(answer[c.Payer], w)
		}
	}
	s := Speed{ToClaim: spread(claim), ToMoney: spread(money), ToAnswer: map[string]Spread{}}
	for p, l := range answer {
		s.ToAnswer[p] = spread(l)
	}
	return s
}

// Rate is a share with the range that chance alone allows (Wilson, 95 in 100). With few trips the range is wide, and a
// reader sees that the share says little.
type Rate struct {
	Part int     `json:"part"`
	Of   int     `json:"of"`
	Pct  float64 `json:"percent"`
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

func rate(part, of int) *Rate {
	if of == 0 {
		return nil
	}
	const z = 1.959963984540054
	n, p := float64(of), float64(part)/float64(of)
	mid := (p + z*z/(2*n)) / (1 + z*z/n)
	half := z / (1 + z*z/n) * math.Sqrt(p*(1-p)/n+z*z/(4*n*n))
	r := func(x float64) float64 { return math.Round(x*1000) / 10 }
	return &Rate{part, of, r(p), r(max(0, mid-half)), r(min(1, mid+half))}
}
