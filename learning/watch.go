package learning

import (
	"fmt"
	"math"
	"sort"
)

// What a payer can start doing differently.
const (
	MoreDenials = "more_denials"
	SlowAnswers = "slower_answers"
	PaysShort   = "pays_short"
)

const (
	watchDays   = 90  // a change has to show in the last 90 days
	watchBack   = 180 // once one shows, how far back its first day is looked for
	watchBefore = 270 // days before a change that it is compared with
	watchWarmup = 60  // days of history needed before anything can be called a change
	minProof    = 9.0 // how much better "it changed" must explain the numbers than "it did not" (log likelihood)
	minEvents   = 6
)

// PayerChange is one thing a payer seems to do differently, and since about when.
type PayerChange struct {
	AgencyID string  `json:"agency_id"` // empty when every agency's claims were counted together
	PayerID  string  `json:"payer_id"`
	Kind     string  `json:"kind"`   // more_denials, slower_answers, pays_short
	Reason   string  `json:"reason"` // for more_denials
	Since    string  `json:"since_about"`
	Before   float64 `json:"rate_before"`
	Now      float64 `json:"rate_now"`
	Claims   int     `json:"claims_since"`
	Events   int     `json:"events_since"`
	Expected float64 `json:"events_expected"`
	Proof    float64 `json:"proof"`
	Cents    int64   `json:"amount_cents"` // denied, waiting or short since the change
	What     string  `json:"what"`
	Do       string  `json:"do"`
}

// Watch is the file the payer watch writes.
type Watch struct {
	AsOf    string        `json:"as_of"`
	Note    string        `json:"note"`
	Changes []PayerChange `json:"changes"`
}

// seenEvent is one claim as the watch sees it: how much of an event it had time for, and whether one came.
type seenEvent struct {
	day   string
	could float64
	hit   bool
	cents int64
	claim *Claim
}

// WatchPayers looks for changes in how payers answer, for one agency or, with "", for all of them together.
func WatchPayers(b *Book, agency string) Watch {
	w := Watch{AsOf: b.AsOf, Note: "A change in the numbers, not proof of a new rule. It has to show in the last 90 days.", Changes: []PayerChange{}}
	by, first := map[string][]*Claim{}, b.AsOf
	for i := range b.Claims {
		c := &b.Claims[i]
		if c.SentOn == nil || *c.SentOn > b.AsOf || agency != "" && c.AgencyID != agency || b.payers[c.PayerID].Kind == "self_pay" {
			continue
		}
		by[c.PayerID] = append(by[c.PayerID], c)
		first = min(first, *c.SentOn)
	}
	for _, p := range b.Payers {
		l := by[p.PayerID]
		if len(l) == 0 {
			continue
		}
		anyDelay, denyDelay := b.delays(l, false), b.delays(l, true)
		look := func(kind, reason string, ev []seenEvent, down bool) {
			if c := findChange(ev, b.AsOf, first, down); c != nil {
				c.AgencyID, c.PayerID, c.Kind, c.Reason = agency, p.PayerID, kind, reason
				b.explain(c, &p, ev)
				w.Changes = append(w.Changes, *c)
			}
		}
		for _, r := range Reasons {
			var ev []seenEvent
			for _, c := range l {
				if !ready(c.Facts, r.Key) { // our own missing paper says nothing about the payer
					continue
				}
				d := b.firstDenial(c)
				ev = append(ev, seenEvent{*c.SentOn, denyDelay(Days(*c.SentOn, b.AsOf)), d != nil && reasonOf(d.ReasonCode).Key == r.Key, b.worth(c), c})
			}
			look(MoreDenials, r.Key, ev, false)
		}
		var slow, short []seenEvent
		for _, c := range l {
			slow = append(slow, seenEvent{*c.SentOn, anyDelay(Days(*c.SentOn, b.AsOf)), len(b.denied[c.ClaimID])+len(b.paid[c.ClaimID]) > 0, b.worth(c), c})
			if pays := b.paid[c.ClaimID]; len(pays) > 0 && c.ExpectedAllowedCents != nil && pays[0].AllowedCents > 0 {
				gap := *c.ExpectedAllowedCents - pays[0].AllowedCents
				short = append(short, seenEvent{pays[0].PaidOn, 1, gap > smallGapCents, max(gap, 0), c})
			}
		}
		look(SlowAnswers, "", slow, true)
		look(PaysShort, "", short, false)
	}
	sort.SliceStable(w.Changes, func(i, j int) bool { return w.Changes[i].Cents > w.Changes[j].Cents })
	return w
}

// ready is true when the paper this reason asks about was in order, so a denial is the payer's doing.
func ready(f Facts, reason string) bool {
	switch reason {
	case "authorization":
		return f.Authorization != "missing"
	case "coverage":
		return f.Eligibility == "active"
	case "information":
		return f.PickupAddress == "complete"
	case "necessity":
		return f.Certification != "missing"
	}
	return true
}

func (b *Book) worth(c *Claim) int64 {
	if c.ExpectedAllowedCents != nil {
		return *c.ExpectedAllowedCents
	}
	return 0
}

// firstDenial is the denial that came before any payment.
func (b *Book) firstDenial(c *Claim) *Denial {
	d, p := b.denied[c.ClaimID], b.paid[c.ClaimID]
	if len(d) == 0 || len(p) > 0 && p[0].PaidOn < d[0].DeniedOn {
		return nil
	}
	return d[0]
}

// delays learns how long this payer takes. The result gives, for a claim of some age, the
// share of its answers (or denials) that would usually be in by now.
func (b *Book) delays(l []*Claim, denials bool) func(age int) float64 {
	var n [watchDays + 1]float64
	total := 0.0
	add := func(old bool) {
		n, total = [watchDays + 1]float64{}, 0
		for _, c := range l {
			// Only claims with a full window count, or quick answers would look typical.
			if age := Days(*c.SentOn, b.AsOf); old && age < watchDays {
				continue
			}
			on := ""
			if d := b.firstDenial(c); d != nil {
				on = d.DeniedOn
			} else if p := b.paid[c.ClaimID]; len(p) > 0 && !denials {
				on = p[0].PaidOn
			}
			if on != "" {
				n[min(max(Days(*c.SentOn, on), 0), watchDays)]++
				total++
			}
		}
	}
	if add(true); total < 20 {
		return func(int) float64 { return 0 } // too little to know what is usual
	}
	for i := 1; i < len(n); i++ {
		n[i] += n[i-1]
	}
	return func(age int) float64 { return n[min(max(age, 0), watchDays)] / total }
}

// findChange looks for a change in the last 90 days. If there is one, it looks further back for the day it began.
func findChange(ev []seenEvent, asOf, first string, down bool) *PayerChange {
	c := bestSplit(ev, AddDays(asOf, -watchDays), first, down)
	if c == nil {
		return nil
	}
	if older := bestSplit(ev, AddDays(asOf, -watchBack), first, down); older != nil {
		return older
	}
	return c
}

// bestSplit tries every day since `from` as the day things changed and keeps the one that explains the numbers best.
func bestSplit(ev []seenEvent, from, first string, down bool) *PayerChange {
	sort.SliceStable(ev, func(i, j int) bool { return ev[i].day < ev[j].day })
	start := AddDays(first, watchWarmup)
	var best *PayerChange
	for i := 1; i < len(ev); i++ {
		day := ev[i].day
		if day == ev[i-1].day || day < from || day < start {
			continue
		}
		old := AddDays(day, -watchBefore)
		var o0, e0, o1, e1 float64
		n := 0
		for j, x := range ev {
			if x.day < old {
				continue
			}
			h := 0.0
			if x.hit {
				h = 1
			}
			if j < i {
				o0, e0 = o0+h, e0+x.could
			} else {
				o1, e1, n = o1+h, e1+x.could, n+1
			}
		}
		if e0 < 30 || e1 < 1 {
			continue
		}
		r0, r1, r := o0/e0, o1/e1, (o0+o1)/(e0+e1)
		if down {
			if r1 > 0.75*r0 || r0*e1-o1 < minEvents {
				continue
			}
		} else if o1 < minEvents || r1 < 2*r0 || r1 < r0+0.04 {
			continue
		}
		proof := xlog(o0, r0/r) + xlog(o1, r1/r)
		if proof >= minProof && (best == nil || proof > best.Proof) {
			best = &PayerChange{Since: day, Before: round4(r0), Now: round4(r1), Claims: n, Events: int(o1), Expected: math.Round(r0*e1*10) / 10, Proof: math.Round(proof*10) / 10}
		}
	}
	return best
}

func xlog(n, ratio float64) float64 {
	if n == 0 {
		return 0
	}
	return n * math.Log(ratio)
}

func (b *Book) explain(c *PayerChange, p *Payer, ev []seenEvent) {
	since := []seenEvent{}
	for _, x := range ev {
		if x.day >= c.Since {
			since = append(since, x)
			if x.hit != (c.Kind == SlowAnswers) {
				c.Cents += x.cents
			}
		}
	}
	when := showDate(c.Since)
	switch c.Kind {
	case MoreDenials:
		r := reasonByKey(c.Reason)
		c.What = fmt.Sprintf("%s denies more since about %s: %s. %d claims so far, where %s would be usual.", p.Name, when, lower(r.Words), c.Events, around(c.Expected))
		c.Do = "Read a few of these denials and the payer's latest notices. " + r.Fix
		if c.Reason == "document" { // the one case where we can see whether sending the paper helps
			var with, without, hitWith, hitWithout int
			for _, x := range since {
				if x.claim.Facts.RunReport == "attached" {
					with++
					if x.hit {
						hitWith++
					}
				} else {
					without++
					if x.hit {
						hitWithout++
					}
				}
			}
			if with >= 10 {
				c.What += fmt.Sprintf(" With the run report attached, %d of %d were denied for this. Without it, %d of %d.", hitWith, with, hitWithout, without)
			} else {
				c.What += " Almost none of these claims had the run report attached."
			}
		}
	case SlowAnswers:
		c.What = fmt.Sprintf("%s answers slower since about %s. %d of the claims sent since then are answered, where %s would be usual by now.", p.Name, when, c.Events, around(c.Expected))
		c.Do = "Check that the payer has these claims before you wait any longer: lost files look the same."
	case PaysShort:
		c.What = fmt.Sprintf("%s pays below the expected price more often since about %s: %d of %d payments, where %s would be usual.", p.Name, when, c.Events, c.Claims, around(c.Expected))
		c.Do = "Check whether the price list changed. If it did not, dispute them together."
	}
}

func lower(s string) string {
	if s == "" {
		return s
	}
	return string(s[0]|0x20) + s[1:]
}

func around(v float64) string {
	if v < 1 {
		return "one or none"
	}
	return fmt.Sprintf("about %.0f", v)
}
