package cases

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"

	"loadedmile/audits/stat"
)

// Estimate is a projection over all claims.
type Estimate struct {
	PointCents int64   `json:"point_cents"`
	LowerCents int64   `json:"lower_cents"`
	ErrorCents int64   `json:"standard_error_cents"`
	Precision  float64 `json:"precision_pct"` // half the interval as a share of the middle estimate
}

// Worth is what a claim, or every claim denied for one reason, takes off the demand
// when it is won.
type Worth struct {
	ClaimID   string `json:"claim_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Claims    int    `json:"claims,omitempty"`
	OverCents int64  `json:"over_cents"`
	OffCents  int64  `json:"off_cents"`
}

// Check is a projection worked out again.
type Check struct {
	Units           int       `json:"units"`
	SampleOverCents int64     `json:"sample_over_cents"`
	ErrorRatePct    float64   `json:"error_rate_pct"`
	Method          string    `json:"method,omitempty"` // how the reviewer got the amount, when it can be told
	Found           bool      `json:"found"`            // the reviewer's amount can be got from the findings
	Stated          int64     `json:"stated_cents"`
	First           *Estimate `json:"first,omitempty"` // from the findings as they were
	Now             *Estimate `json:"now,omitempty"`   // after the decisions so far
	NowCents        int64     `json:"now_cents"`       // the demand the reviewer's own method gives now
	Claims          []Worth   `json:"claims"`
	Reasons         []Worth   `json:"reasons"`
}

func (l *looker) strata(s *Sample, over func(*Now) int64) []stat.Stratum {
	out := make([]stat.Stratum, len(s.Strata))
	at := map[string]int{}
	for i, p := range s.Strata {
		out[i] = stat.Stratum{Name: p.Name, Units: p.Units, PaidCents: p.PaidCents}
		at[p.Name] = i
	}
	for i := range l.v.Claims {
		k := &l.v.Claims[i]
		n, ok := at[k.Stratum]
		if !ok && len(out) == 1 {
			n, ok = 0, true
		}
		if ok && k.Outcome != "" {
			out[n].Sample = append(out[n].Sample, stat.Unit{ID: k.ClaimID, Stratum: k.Stratum, PaidCents: k.PaidCents, OverCents: over(k)})
		}
	}
	return out
}

func estimate(e *stat.Estimate) *Estimate {
	return &Estimate{PointCents: e.PointCents, LowerCents: e.LowerCents, ErrorCents: e.ErrorCents, Precision: math.Round(e.Precision*1000) / 10}
}

// checkSample works a projection out again from the findings. demand is what the
// reviewer asks for, or 0 when the agency drew the sample itself.
func (l *looker) checkSample(s *Sample, demand int64) *Check {
	if s == nil {
		return nil
	}
	c := &Check{Stated: demand, Claims: []Worth{}, Reasons: []Worth{}}
	first := func(k *Now) int64 { return k.FirstOver }
	now := func(k *Now) int64 { return k.OverCents }
	wrong, unpaid, open, astray := 0, []string{}, 0, []string{}
	names := map[string]bool{}
	for _, p := range s.Strata {
		names[p.Name] = true
	}
	under := int64(0)
	for _, k := range l.v.Claims {
		if k.Outcome == "" {
			open++
			continue
		}
		c.Units++
		c.SampleOverCents += k.FirstOver
		if k.FirstOver > 0 {
			wrong++
		} else {
			under += k.FirstOver
		}
		if k.PaidCents == 0 {
			unpaid = append(unpaid, k.ClaimID)
		}
		if len(s.Strata) > 1 && !names[k.Stratum] {
			astray = append(astray, k.ClaimID)
		}
	}
	c.ErrorRatePct = pct(int64(wrong), int64(c.Units))
	if open > 0 {
		l.say("act", "no_finding", "sample.papers", "%d claims in this case have no finding yet, so they are not in the arithmetic below.", open)
	}
	if len(astray) > 0 {
		l.say("act", "no_part", "", "These claims belong to no part of the list, so they are left out: %s.", some(astray))
	}
	if s.OverCents != 0 && s.OverCents != c.SampleOverCents {
		l.say("act", "sum_differs", "sample.papers", "The reviewer adds the sample up to %s. The findings add up to %s.", Dollars(s.OverCents), Dollars(c.SampleOverCents)).Cents = abs(s.OverCents - c.SampleOverCents)
	}
	if len(unpaid) > 0 {
		l.say("act", "unpaid_in_sample", "sample.unpaid", "%d claims in the sample were paid nothing: %s. They should not have been in the list.", len(unpaid), some(unpaid))
	}
	l.picks(s)
	list := l.strata(s, first)
	total := int64(0)
	for _, p := range list {
		total += p.PaidCents
	}
	if total > 0 && demand > total {
		l.say("act", "above_all_paid", "sample.cap", "The demand is %s, and only %s was paid for all the claims the sample stands for.", Dollars(demand), Dollars(total)).Cents = demand - total
	}
	e, err := stat.Work(list, stat.Manual)
	if err != nil {
		l.say("act", "can_not_project", "sample.papers", "The projection can not be worked out again: %s.", strings.TrimPrefix(err.Error(), stat.ErrSample.Error()+": "))
		return c
	}
	c.First = estimate(e)
	method, point := stat.Manual, false
	if demand > 0 {
		found := stat.Explain(list, demand)
		if c.Found = len(found) > 0; c.Found {
			method, point = found[0].Method, found[0].Point
			c.Method = method.String()
			if point {
				c.Method = "the middle estimate by the " + strings.SplitN(method.String(), ",", 2)[0]
			}
		}
		l.compare(s, list, e, demand, point, method, under, c)
	}
	amount := func(list []stat.Stratum) int64 {
		e, err := stat.Work(list, method)
		if err != nil {
			return 0
		}
		if point {
			return max(0, e.PointCents)
		}
		return max(0, e.LowerCents)
	}
	list = l.strata(s, now)
	if e, err := stat.Work(list, stat.Manual); err == nil {
		c.Now = estimate(e)
	}
	c.NowCents = amount(list)
	if l.brief {
		return c
	}

	// What each win is worth. Leaving a claim at zero changes the middle and the
	// spread, so it is worked out for each and not by a share.
	drop := func(won func(*Now) bool) int64 {
		return c.NowCents - amount(l.strata(s, func(k *Now) int64 {
			if won(k) {
				return 0
			}
			return k.OverCents
		}))
	}
	reasons := map[string]*Worth{}
	var order []string
	for i := range l.v.Claims {
		k := &l.v.Claims[i]
		if k.Outcome == "" || k.OverCents <= 0 {
			continue
		}
		if c.Units <= 2000 {
			c.Claims = append(c.Claims, Worth{ClaimID: k.ClaimID, Reason: k.Reason, OverCents: k.OverCents, OffCents: drop(func(x *Now) bool { return x.ClaimID == k.ClaimID })})
		}
		name := cmp.Or(k.Reason, "No reason given")
		w := reasons[name]
		if w == nil {
			w = &Worth{Reason: name}
			reasons[name] = w
			order = append(order, name)
		}
		w.Claims++
		w.OverCents += k.OverCents
	}
	for _, name := range order {
		w := reasons[name]
		w.OffCents = drop(func(x *Now) bool { return x.OverCents > 0 && cmp.Or(x.Reason, "No reason given") == name })
		c.Reasons = append(c.Reasons, *w)
	}
	most := func(a, b Worth) int { return cmp.Compare(b.OffCents, a.OffCents) }
	slices.SortStableFunc(c.Claims, most)
	slices.SortStableFunc(c.Reasons, most)
	return c
}

// compare holds the reviewer's amount against the method the manual names.
func (l *looker) compare(s *Sample, list []stat.Stratum, e *stat.Estimate, demand int64, point bool, m stat.Method, under int64, c *Check) {
	high := demand - max(0, e.LowerCents)
	near := max(100, demand/10_000)
	switch {
	case point:
		l.say("act", "middle_estimate", "sample.limit", "The demand is the middle estimate. The lower limit is %s, which is %s less.", Dollars(e.LowerCents), Dollars(high)).Cents = high
	case c.Found && high > near:
		l.say("act", "other_method", "sample.limit", "The demand comes from another way of working: %s. The mean for each claim, with the lower limit of a one-sided 90 percent interval, gives %s, which is %s less.", m, Dollars(e.LowerCents), Dollars(high)).Cents = high
	case c.Found && high < -near:
		l.say("know", "other_method_lower", "sample.limit", "The demand is %s below the lower limit that the usual method gives. The reviewer used: %s. An appeal of the arithmetic would not help.", Dollars(-high), m)
	case c.Found:
		l.say("know", "arithmetic_holds", "sample.limit", "The arithmetic holds: the findings give %s by the method in the manual.", Dollars(e.LowerCents))
	default:
		// Were claims that were paid too little left out?
		if under < 0 {
			zero := l.strata(s, func(k *Now) int64 { return max(0, k.FirstOver) })
			if f := stat.Explain(zero, demand); len(f) > 0 {
				l.say("act", "underpaid_left_out", "sample.under", "The amount only comes out when the claims that were paid %s too little are counted as zero. With them it is %s.", Dollars(-under), Dollars(e.LowerCents)).Cents = max(0, high)
				return
			}
		}
		if high >= 0 {
			l.say("act", "can_not_repeat", "sample.papers", "None of the usual ways of working gives %s from these findings. The method in the manual gives %s, which is %s less. Ask for the worksheet.", Dollars(demand), Dollars(max(0, e.LowerCents)), Dollars(high)).Cents = high
		} else {
			l.say("know", "can_not_repeat", "sample.papers", "None of the usual ways of working gives %s from these findings. The method in the manual gives %s, which is more. Ask for the worksheet before arguing about it.", Dollars(demand), Dollars(e.LowerCents))
		}
	}
	if s.LowerCents > 0 && s.LowerCents < demand-near && !point {
		l.say("act", "above_own_limit", "sample.limit", "The reviewer's own lower limit is %s, and the demand is above it.", Dollars(s.LowerCents)).Cents = demand - s.LowerCents
	}
}

// picks holds the rows the reviewer says were drawn against the claims reviewed.
func (l *looker) picks(s *Sample) {
	if len(s.RandomOrder) == 0 {
		return
	}
	drawn, twice := map[string]bool{}, []string{}
	type place struct {
		part string // each part of a list has rows of its own
		row  int
	}
	rows := map[place]bool{}
	units := 0
	for _, p := range s.Strata {
		units += p.Units
	}
	for _, p := range s.RandomOrder {
		at := place{row: p.Row}
		if k := l.at[p.ClaimID]; k != nil {
			at.part = k.Stratum
		}
		if drawn[p.ClaimID] || rows[at] {
			twice = append(twice, p.ClaimID)
		}
		drawn[p.ClaimID], rows[at] = true, true
		if p.Row < 1 || p.Row > units {
			l.say("act", "row_outside", "sample.papers", "Row %d was drawn, and the list has %d rows.", p.Row, units)
		}
	}
	var not, gone []string
	for _, k := range l.v.Claims {
		if !drawn[k.ClaimID] {
			not = append(not, k.ClaimID)
		}
	}
	for _, p := range s.RandomOrder {
		if l.at[p.ClaimID] == nil {
			gone = append(gone, p.ClaimID)
		}
	}
	if len(not) > 0 {
		l.say("act", "not_drawn", "sample.papers", "These claims were reviewed, and the random numbers did not pick them: %s.", some(not))
	}
	if len(gone) > 0 {
		l.say("act", "drawn_not_reviewed", "sample.papers", "The random numbers picked these claims, and they were not reviewed: %s. Claims may not be swapped out of a sample without a reason.", some(gone))
	}
	if len(twice) > 0 {
		l.say("act", "drawn_twice", "sample.papers", "Drawn more than once: %s.", some(twice))
	}
}

func some(ids []string) string {
	if n := len(ids); n > 8 {
		return strings.Join(ids[:8], ", ") + " and " + plural(n-8, "other")
	}
	return strings.Join(ids, ", ")
}

func plural(n int, w string) string {
	if n == 1 {
		return "1 " + w
	}
	return strconv.Itoa(n) + " " + w + "s"
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}
