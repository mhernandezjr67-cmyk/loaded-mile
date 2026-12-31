package world

// Texas Medicaid wants every trip a patient took on one day on one claim. Such a
// claim is read here as several rides, each with its own lines, place and
// authorization, and paid as the sum of them.

// ride is one trip on a claim, and which of the claim's lines are its own.
type ride struct {
	c        *Filed
	t        *Trip
	from, to int
}

// rides splits a claim at each line that is not mileage. A claim for one trip
// gives one ride.
func (c *Filed) rides() (out []ride) {
	for i, l := range c.Lines {
		if i == 0 || l.Code != "A0425" {
			out = append(out, ride{from: i})
		}
	}
	for i := range out {
		r := &out[i]
		r.to = len(c.Lines)
		if i+1 < len(out) {
			r.to = out[i+1].from
		}
		x := *c
		x.Lines, x.Total, x.Prior = c.Lines[r.from:r.to:r.to], 0, nil
		if len(c.Prior) == len(c.Lines) {
			x.Prior = c.Prior[r.from:r.to:r.to]
		}
		for _, l := range x.Lines {
			x.Total += l.Charge
		}
		if own := c.auths[r.from]; own != "" {
			x.Auth = own
		}
		if own := c.zips[r.from]; own != "" {
			x.PickupZip = own
		}
		r.c = &x
	}
	return
}

// matchAll finds a different trip for every ride, or nil.
func (h *House) matchAll(p *Payer, c *Filed) []ride {
	list := c.rides()
	used := map[*Trip]bool{}
	for i := range list {
		if list[i].t = h.matchBut(p, list[i].c, used); list[i].t == nil {
			return nil
		}
		used[list[i].t] = true
	}
	return list
}

// credit books money a payer sent (or took back) to the trips it was for.
func (h *House) credit(rides []ride, p *Payer, lines []Paid, sign int64, day string) {
	for _, r := range rides {
		k := r.t.TripID + "|" + p.PayerID
		n := total(lines)
		if len(rides) > 1 {
			n = total(lines[r.from:r.to])
		}
		h.Got[k] += sign * n
		if day != "" {
			if h.sentOut[k] == nil {
				h.sentOut[k] = map[string]int64{}
			}
			h.sentOut[k][day] += sign * n
		}
	}
}
