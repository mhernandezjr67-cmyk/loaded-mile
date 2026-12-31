package learning

import "math"

// recoverDays is how long worked denials get to pay before their result counts.
const recoverDays = 90

// recovery is what working a kind of denial has brought back: cents that came in for each cent expected.
type recovery struct{ got, want, n float64 }

// recoveries learns, from denials people worked, how much of the money came back. The result
// gives the share to expect for a denial, and false when there is too little history to say.
func (b *Book) recoveries(value func(*Trip, *Claim) (int64, bool)) func(d *Denial) (float64, bool) {
	next := map[string]*Claim{}
	for i := range b.Claims {
		if c := &b.Claims[i]; c.ReplacesClaimID != "" {
			next[c.ReplacesClaimID] = c
		}
	}
	by := map[string]*recovery{}
	add := func(k string, got, want float64) {
		if by[k] == nil {
			by[k] = &recovery{}
		}
		by[k].got, by[k].want, by[k].n = by[k].got+got, by[k].want+want, by[k].n+1
	}
	for i := range b.Denials {
		d := &b.Denials[i]
		if d.WorkedOn == nil || Days(*d.WorkedOn, b.AsOf) < recoverDays {
			continue
		}
		c := b.claims[d.ClaimID]
		want, _ := value(b.trips[d.TripID], c)
		if want <= 0 {
			continue
		}
		got, end := int64(0), AddDays(*d.WorkedOn, recoverDays) // the same window for all, or old denials would look better
		for x, steps := c, 0; x != nil && steps < 20; x, steps = next[x.ClaimID], steps+1 {
			for _, p := range b.paid[x.ClaimID] {
				if p.PaidOn >= d.DeniedOn && p.PaidOn <= end {
					got += p.AllowedCents
				}
			}
		}
		g, r := float64(min(max(got, 0), want)), reasonOf(d.ReasonCode).Key
		again := "first"
		if c.ReplacesClaimID != "" {
			again = "again"
		}
		for _, k := range []string{"", again, again + " " + r, again + " " + r + " " + c.PayerID} {
			add(k, g, float64(want))
		}
	}
	return func(d *Denial) (float64, bool) {
		if by[""] == nil || by[""].n < 40 {
			return 0, false
		}
		c, again := b.claims[d.ClaimID], "first"
		if c.ReplacesClaimID != "" {
			again = "again"
		}
		r := reasonOf(d.ReasonCode).Key
		share := by[""].got / by[""].want
		// Start with every denial, then lean on closer and closer matches as far as there are enough of them.
		for _, k := range []string{again, again + " " + r, again + " " + r + " " + c.PayerID} {
			if x := by[k]; x != nil {
				trust := x.n / (x.n + 15)
				share += trust * (x.got/x.want - share)
			}
		}
		return math.Round(share*100) / 100, true
	}
}
