package learning

import "math"

// Forecast is the money payers should send one agency over the next weeks.
type Forecast struct {
	AgencyID   string         `json:"agency_id"`
	AsOf       string         `json:"as_of"`
	Note       string         `json:"note"`
	Weeks      []ForecastWeek `json:"weeks"`
	TotalCents int64          `json:"total_cents"`
	LowCents   int64          `json:"low_cents"` // the total should land between low and high about 8 times in 10
	HighCents  int64          `json:"high_cents"`
	SentCents  int64          `json:"from_claims_already_sent_cents"`
	NewCents   int64          `json:"from_claims_not_sent_yet_cents"`
	PastMiss   *float64       `json:"usual_miss"` // how far the same forecast was off on past weeks; null when there is too little history
	PastTries  int            `json:"past_forecasts_checked"`
}

// ForecastWeek is seven days.
type ForecastWeek struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Cents int64  `json:"cents"`
}

const (
	forecastWeeks = 4
	forecastMin   = 100 // answered claims needed before anything is forecast
	forecastBack  = 56  // days of recent sending that stand for the coming weeks
)

// followDays is how long a claim is followed. Chased and resent claims can pay months later.
const followDays = 180

type grid [followDays + 1][followDays + 1]float64

// flow says how money follows a claim that has already waited some days: for each expected
// cent, how much is paid on each later day. A claim counts for every day it has been watched,
// so last week's claims already teach the first few days.
type flow struct {
	paid, worth, claims grid // [days waited][day], after sum
}

// add puts one claim in: it was watched for `seen` days and got its next answer on day `until`.
func (f *flow) add(worth float64, until, seen int, money map[int]float64) {
	until, seen = min(until, followDays), min(seen, followDays)
	f.worth[until][seen] += worth
	f.claims[until][seen]++
	for d, v := range money {
		f.paid[until][d] += v
	}
}

// sum turns "answered on day u, watched to day s" into "still waiting after day a, and watched to day d".
func (f *flow) sum() {
	for _, g := range []*grid{&f.paid, &f.worth, &f.claims} {
		for a := 0; a < followDays; a++ { // row a holds the claims whose answer came after day a
			g[a] = g[a+1]
		}
		g[followDays] = [followDays + 1]float64{}
		for a := followDays - 1; a >= 0; a-- {
			for d := range g[a] {
				g[a][d] += g[a+1][d]
			}
		}
		if g == &f.paid {
			continue
		}
		for a := range g {
			for d := followDays - 1; d >= 0; d-- {
				g[a][d] += g[a][d+1]
			}
		}
	}
}

// next is the money for each expected cent that comes `ahead` days from now. With too few
// claims like it from this payer it asks all, the flow for every payer.
func (f *flow) next(all *flow, waited, ahead int) float64 {
	d := waited + ahead
	if d > followDays {
		return 0
	}
	if f == nil || f.claims[waited][d] < 30 {
		f = all
	}
	if f.claims[waited][d] < 10 || f.worth[waited][d] == 0 {
		return 0
	}
	return f.paid[waited][d] / f.worth[waited][d]
}

type flows struct{ sent, denied map[string]*flow }

// flows learns from every sent claim. "" holds every payer together.
func (b *Book) flows(mine func(*Claim) bool, value func(*Trip, *Claim) (int64, bool)) flows {
	f := flows{map[string]*flow{"": {}}, map[string]*flow{"": {}}}
	put := func(m map[string]*flow, payer string, worth float64, until, seen int, money map[int]float64) {
		if m[payer] == nil {
			m[payer] = &flow{}
		}
		m[payer].add(worth, until, seen, money)
		m[""].add(worth, until, seen, money)
	}
	for i := range b.Claims {
		c := &b.Claims[i]
		if c.SentOn == nil || !mine(c) {
			continue
		}
		cents, _ := value(b.trips[c.TripID], c)
		if cents <= 0 {
			continue
		}
		money := func(from string) map[int]float64 {
			m := map[int]float64{}
			for _, p := range b.paid[c.ClaimID] {
				if d := Days(from, p.PaidOn); d >= 0 && d <= followDays {
					m[d] += float64(p.PaidCents)
				}
			}
			return m
		}
		until := func(from string, l ...string) int {
			first := followDays
			for _, s := range l {
				if s != "" {
					first = min(first, max(Days(from, s), 1))
				}
			}
			return first
		}
		var denied, paid string
		if d := b.firstDenial(c); d != nil {
			denied = d.DeniedOn
		}
		for _, p := range b.paid[c.ClaimID] {
			if paid == "" && p.PaidOn >= denied {
				paid = p.PaidOn
			}
		}
		put(f.sent, c.PayerID, float64(cents), until(*c.SentOn, denied, paid), Days(*c.SentOn, b.AsOf), money(*c.SentOn))
		if denied != "" {
			put(f.denied, c.PayerID, float64(cents), until(denied, paid), Days(denied, b.AsOf), money(denied))
		}
	}
	for _, m := range []map[string]*flow{f.sent, f.denied} {
		for _, x := range m {
			x.sum()
		}
	}
	return f
}

// expect returns the money for each coming day, from claims already sent and from those still to be sent.
func (b *Book) expect(agency string, days int) (sent, fresh []float64, ok bool) {
	mine := func(c *Claim) bool { return agency == "" || c.AgencyID == agency }
	value := b.values()
	sent, fresh = make([]float64, days), make([]float64, days)
	recent := map[string][]float64{} // value sent on each coming day, if sending goes on as it has, weekday by weekday
	first, answered := b.AsOf, 0
	for i := range b.Claims {
		c := &b.Claims[i]
		if c.SentOn != nil && mine(c) {
			first = min(first, *c.SentOn)
			if len(b.denied[c.ClaimID])+len(b.paid[c.ClaimID]) > 0 {
				answered++
			}
		}
	}
	weeks := min(forecastBack, Days(first, b.AsOf)+1) / 7
	if answered < forecastMin || weeks == 0 {
		return nil, nil, false
	}
	f := b.flows(mine, value)
	for i := range b.Claims {
		c := &b.Claims[i]
		if c.SentOn == nil || !mine(c) {
			continue
		}
		cents, _ := value(b.trips[c.TripID], c)
		waited, from, all := Days(*c.SentOn, b.AsOf), f.sent[c.PayerID], f.sent[""]
		if waited < weeks*7 {
			if recent[c.PayerID] == nil {
				recent[c.PayerID] = make([]float64, days)
			}
			for d := 6 - waited%7; d < days; d += 7 { // the same weekday, in each coming week
				recent[c.PayerID][d] += float64(cents) / float64(weeks)
			}
		}
		if b.redone[c.ClaimID] || len(b.paid[c.ClaimID]) > 0 {
			continue
		}
		if d := b.firstDenial(c); d != nil {
			waited, from, all = Days(d.DeniedOn, b.AsOf), f.denied[c.PayerID], f.denied[""]
		}
		for d := 1; d <= days; d++ {
			sent[d-1] += float64(cents) * from.next(all, waited, d)
		}
	}
	for _, p := range b.Payers {
		for s, cents := range recent[p.PayerID] {
			for d := s; d < days; d++ {
				fresh[d] += cents * f.sent[p.PayerID].next(f.sent[""], 0, d-s)
			}
		}
	}
	return sent, fresh, true
}

func total(l []float64) float64 {
	s := 0.0
	for _, v := range l {
		s += v
	}
	return s
}

func (b *Book) paidBetween(agency, after, to string) float64 {
	s := 0.0
	for _, p := range b.Payments {
		if (agency == "" || p.AgencyID == agency) && p.PaidOn > after && p.PaidOn <= to {
			s += float64(p.PaidCents)
		}
	}
	return s
}

// ForecastCash says what payers should send an agency over the next four weeks, or all agencies with "".
// The range comes from making the same forecast on past days and seeing how far off it was.
func ForecastCash(b *Book, agency string) *Forecast {
	days := forecastWeeks * 7
	f := &Forecast{AgencyID: agency, AsOf: b.AsOf, Weeks: []ForecastWeek{}, Note: "Payments from payers only, if they keep paying the way they have. It leaves out patient payments and money taken back."}
	sent, fresh, ok := b.expect(agency, days)
	if !ok {
		f.Note = "There are too few answered claims to forecast from."
		return f
	}
	var miss []float64
	for k := 0; k < 12; k++ {
		day := AddDays(b.AsOf, -days-14*k)
		then := b.At(day)
		s, n, ok := then.expect(agency, days)
		real := b.paidBetween(agency, day, AddDays(day, days))
		if !ok || real <= 0 {
			break
		}
		miss = append(miss, math.Log(math.Max(total(s)+total(n), 1)/real))
	}
	// If the past checks agree that it leans low or high, move it back. The less they agree, the less it moves.
	lean := 0.0
	if f.PastTries = len(miss); f.PastTries >= 4 {
		mean, spread := total(miss)/float64(len(miss)), 0.0
		for _, m := range miss {
			spread += (m - mean) * (m - mean)
		}
		doubt := spread / float64(len(miss)-1) / (float64(len(miss)) / 2) // each check overlaps the next, so they count half
		if mean*mean > doubt {
			lean = mean * (1 - doubt/(mean*mean))
		}
	}
	for i := range sent {
		sent[i], fresh[i] = sent[i]*math.Exp(-lean), fresh[i]*math.Exp(-lean)
	}
	for w := 0; w < forecastWeeks; w++ {
		v := total(sent[w*7:w*7+7]) + total(fresh[w*7:w*7+7])
		f.Weeks = append(f.Weeks, ForecastWeek{AddDays(b.AsOf, w*7+1), AddDays(b.AsOf, w*7+7), int64(math.Round(v))})
	}
	f.SentCents, f.NewCents = int64(math.Round(total(sent))), int64(math.Round(total(fresh)))
	f.TotalCents = f.SentCents + f.NewCents
	if f.PastTries < 4 {
		return f
	}
	sq := 0.0
	for _, m := range miss {
		sq += (m - lean) * (m - lean)
	}
	sd := math.Sqrt(sq / float64(len(miss)))
	usual := math.Round(sd*1000) / 1000
	f.PastMiss = &usual
	// 1.5 and not 1.28: the past checks overlap, so they look more alike than twelve separate months would.
	f.LowCents, f.HighCents = int64(float64(f.TotalCents)*math.Exp(-1.5*sd)), int64(float64(f.TotalCents)*math.Exp(1.5*sd))
	return f
}
