package learning

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

const (
	yardstickMin = 20   // Medicare payments for a code before it can measure others
	contractMin  = 20   // payments from a payer before its contract is judged
	clearlyLow   = 0.97 // under this, even at the top of the range, a contract is called low
)

// PayerCard is one payer as one agency knows it.
type PayerCard struct {
	PayerID      string   `json:"payer_id"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	Paid         int      `json:"claims_paid"`
	Denied       int      `json:"claims_denied_first"` // of the claims it answered
	AllowedCents int64    `json:"allowed_cents"`
	DaysToPay    int      `json:"middle_days_to_pay"`
	OfMedicare   *float64 `json:"of_medicare"` // 1.25 means it allows a quarter more than Medicare for the same trips
	Low          *float64 `json:"of_medicare_low"`
	High         *float64 `json:"of_medicare_high"` // a fresh set of the same number of trips would land between these 19 times in 20
	Compared     int      `json:"payments_compared"`
	OnePercent   int64    `json:"one_percent_more_is_cents_a_year"`
}

// LowPrice is a code whose own price is under what a payer would have allowed.
type LowPrice struct {
	Code      string `json:"base_code"`
	Trips     int    `json:"trips"`
	LostCents int64  `json:"lost_cents"`
	What      string `json:"what"`
}

// Contracts is one agency's payers side by side.
type Contracts struct {
	AgencyID string      `json:"agency_id"`
	Name     string      `json:"name"`
	From     string      `json:"from"`
	To       string      `json:"to"`
	Note     string      `json:"note"`
	Payers   []PayerCard `json:"payers"`
	Prices   []LowPrice  `json:"prices_set_too_low"`
}

// yardstick is what Medicare allows an agency for a code: a base and an amount for each mile.
type yardstick struct{ base, mile float64 }

func (y yardstick) value(tenths int) float64 { return y.base + y.mile*float64(tenths) }

// fitLine finds the line through Medicare's payments that is off by the least in the middle, so
// a few short payments do not bend it.
func fitLine(x, y []float64) yardstick {
	w := make([]float64, len(x))
	for i := range w {
		w[i] = 1
	}
	var l yardstick
	for step := 0; step < 30; step++ {
		var n, sx, sy, sxx, sxy float64
		for i := range x {
			n, sx, sy, sxx, sxy = n+w[i], sx+w[i]*x[i], sy+w[i]*y[i], sxx+w[i]*x[i]*x[i], sxy+w[i]*x[i]*y[i]
		}
		l = yardstick{base: sy / n}
		if d := n*sxx - sx*sx; d > 1e-9*n*n {
			l.mile = (n*sxy - sx*sy) / d
			l.base = (sy - l.mile*sx) / n
		}
		for i := range x {
			w[i] = 1 / math.Max(math.Abs(y[i]-l.base-l.mile*x[i]), 100)
		}
	}
	return l
}

// CompareContracts puts each agency's payers next to Medicare for the year up to the book's date.
func CompareContracts(b *Book) []Contracts {
	from := AddDays(b.AsOf, -364)
	type pay struct {
		c       *Claim
		t       *Trip
		allowed int64
	}
	var out []Contracts
	for _, a := range b.Agencies {
		x := Contracts{AgencyID: a.AgencyID, Name: a.Name, From: from, To: b.AsOf, Payers: []PayerCard{}, Prices: []LowPrice{},
			Note: "Measured from this agency's own payments. The trips are matched by level of service and miles, and by nothing else."}
		by, denied, wait := map[string][]pay{}, map[string]int{}, map[string][]int{}
		first := b.AsOf
		for i := range b.Claims {
			c := &b.Claims[i]
			if c.AgencyID != a.AgencyID || c.SentOn == nil {
				continue
			}
			if d := b.firstDenial(c); d != nil {
				if d.DeniedOn >= from {
					denied[c.PayerID]++
				}
				continue // money after a denial says more about the fight than about the contract
			}
			l := b.paid[c.ClaimID]
			if len(l) == 0 || l[0].PaidOn < from || l[0].AllowedCents <= 0 {
				continue
			}
			first = min(first, l[0].PaidOn)
			by[c.PayerID] = append(by[c.PayerID], pay{c, b.trips[c.TripID], l[0].AllowedCents})
			wait[c.PayerID] = append(wait[c.PayerID], Days(*c.SentOn, l[0].PaidOn))
		}
		xs, ys := map[string][]float64{}, map[string][]float64{}
		for id, l := range by {
			if b.payers[id].Kind != "medicare" {
				continue
			}
			for _, p := range l {
				xs[p.t.BaseCode] = append(xs[p.t.BaseCode], float64(p.t.MilesTenths))
				ys[p.t.BaseCode] = append(ys[p.t.BaseCode], float64(p.allowed))
			}
		}
		rule := map[string]yardstick{}
		for code, l := range xs {
			if len(l) >= yardstickMin && code != "" {
				rule[code] = fitLine(l, ys[code])
			}
		}
		year := 365 / math.Max(float64(Days(first, b.AsOf)+1), 30)
		low := map[string]*LowPrice{}
		for _, p := range b.Payers {
			l := by[p.PayerID]
			if len(l)+denied[p.PayerID] == 0 {
				continue
			}
			card := PayerCard{PayerID: p.PayerID, Name: p.Name, Kind: p.Kind, Paid: len(l), Denied: denied[p.PayerID]}
			if w := wait[p.PayerID]; len(w) > 0 {
				sort.Ints(w)
				card.DaysToPay = w[len(w)/2]
			}
			var got, want []float64
			for _, x := range l {
				card.AllowedCents += x.allowed
				if y, ok := rule[x.t.BaseCode]; ok && y.value(x.t.MilesTenths) > 0 {
					got, want = append(got, float64(x.allowed)), append(want, y.value(x.t.MilesTenths))
				}
				// A payer that allows the whole charge would often have allowed more.
				if e := x.c.ExpectedAllowedCents; e != nil && x.c.ChargeCents > 0 && *e-x.c.ChargeCents > smallGapCents && x.c.ChargeCents-x.allowed <= smallGapCents {
					if low[x.t.BaseCode] == nil {
						low[x.t.BaseCode] = &LowPrice{Code: x.t.BaseCode}
					}
					low[x.t.BaseCode].Trips++
					low[x.t.BaseCode].LostCents += *e - x.c.ChargeCents
				}
			}
			card.OnePercent = int64(math.Round(float64(card.AllowedCents) / 100 * year))
			if card.Compared = len(got); card.Compared >= contractMin {
				r := total(got) / total(want)
				sq := 0.0
				for i := range got {
					d := got[i] - r*want[i]
					sq += d * d
				}
				half := 1.96 * math.Sqrt(sq) / total(want)
				round := func(v float64) *float64 { v = math.Round(v*1000) / 1000; return &v }
				card.OfMedicare, card.Low, card.High = round(r), round(math.Max(r-half, 0)), round(r+half)
			}
			x.Payers = append(x.Payers, card)
		}
		sort.SliceStable(x.Payers, func(i, j int) bool { return x.Payers[i].AllowedCents > x.Payers[j].AllowedCents })
		for _, v := range low {
			v.What = fmt.Sprintf("On %s the price of %s was under what the payer would have allowed. It pays the smaller of the two, so %s was never asked for.", count(v.Trips, "trip"), v.Code, dollars(v.LostCents))
			x.Prices = append(x.Prices, *v)
		}
		sort.Slice(x.Prices, func(i, j int) bool { return x.Prices[i].LostCents > x.Prices[j].LostCents })
		out = append(out, x)
	}
	return out
}

// Markdown is the comparison as a page to take into a contract talk.
func (x Contracts) Markdown() string {
	var s strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&s, f, a...) }
	p("# %s: what each payer's contract is worth\n\nPayments from %s to %s.\n\n", x.Name, toTime(x.From).Format("January 2, 2006"), toTime(x.To).Format("January 2, 2006"))
	p("| Payer | Against Medicare | Denied first | Days to pay | Allowed | 1%% more is worth, a year |\n|---|---:|---:|---:|---:|---:|\n")
	for _, c := range x.Payers {
		of := "too few to say"
		if c.Kind == "medicare" {
			of = "the yardstick"
		} else if c.OfMedicare != nil {
			of = fmt.Sprintf("%.0f%% (%.0f to %.0f)", *c.OfMedicare*100, *c.Low*100, *c.High*100)
		}
		p("| %s | %s | %s | %d | %s | %s |\n", c.Name, of, share(c.Denied, c.Denied+c.Paid), c.DaysToPay, dollars(c.AllowedCents), rough(c.OnePercent))
	}
	p("\n%s 100%% means the payer allows the same as Medicare for the same trips. Denied claims are not in the comparison.\n", x.Note)
	var worst *PayerCard
	for i := range x.Payers {
		c := &x.Payers[i]
		if c.OfMedicare != nil && (c.Kind == "commercial" || c.Kind == "medicare_advantage") && *c.High < clearlyLow && (worst == nil || c.OnePercent > worst.OnePercent) {
			worst = c
		}
	}
	if worst != nil {
		p("\n**%s allows less than Medicare for the same trips.** Bring these numbers to the next contract talk.\n", worst.Name)
	}
	if len(x.Prices) > 0 {
		p("\n## Prices set too low\n\n")
		for _, l := range x.Prices {
			p("- %s\n", l.What)
		}
		p("\nWhoever sets the agency's prices should look at these. A higher price can also raise what uninsured patients are billed, so look at the financial help policy too.\n")
	}
	return s.String()
}
