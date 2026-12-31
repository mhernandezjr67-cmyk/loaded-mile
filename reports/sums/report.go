package sums

import (
	"cmp"
	"math"
	"math/big"
	"slices"
	"strings"

	"loadedmile/reports/facts"
)

// Num is a number with the name of its cell, so that a page can open the trips behind it.
type Num struct {
	Cell  string `json:"cell"`
	Trips int    `json:"trips"`
	Cents int64  `json:"cents"`
}

type Report struct {
	AgencyID string `json:"agency_id"`
	Agency   string `json:"agency"`
	ReadOn   Day    `json:"read_on"`
	Filter   Filter `json:"filter"`

	Rides      int    `json:"rides"`
	Charged    Num    `json:"charged"`
	Taken      Num    `json:"taken_off"` // contracts and legal prices
	Collected  int64  `json:"collected_cents"`
	ByPayers   Num    `json:"paid_by_payers"`
	ByPatients Num    `json:"paid_by_patients"`
	WrittenOff Num    `json:"written_off"`
	Agencies   Num    `json:"to_collections"`
	Open       Num    `json:"open"`
	Credits    Num    `json:"credits"`   // more was paid than was owed
	Announced  Num    `json:"announced"` // payers say they paid it, and the bank has not seen it
	DaysOpen   *int   `json:"days_open"` // open money, counted in days of charging
	Decided    *Share `json:"collected_of_decided"`
	FirstTime  *Rate  `json:"paid_first_time"`
	SentBack   *Rate  `json:"sent_back"`
	Denied     *Rate  `json:"denied"`
	Speed      Speed  `json:"speed"`

	Months  []Month   `json:"months"` // by the month of the trip
	Booked  []Booked  `json:"booked"` // by the month the money came
	Ages    []Aged    `json:"ages"`   // open money, by who has to act and by age
	Payers  []ByPayer `json:"payers"`
	Reasons []Reason  `json:"denied_for"`
	After   []Num     `json:"after_denial"`
	Waiting []Wait    `json:"waiting"`
	Crew    []Member  `json:"crew"`
	Papers  *Rate     `json:"papers_missing"`
	Changed *Change   `json:"change"`
}

// Share is money of money.
type Share struct {
	Part int64   `json:"part_cents"`
	Of   int64   `json:"of_cents"`
	Pct  float64 `json:"percent"`
}

func share(part, of int64) *Share {
	if of <= 0 {
		return nil
	}
	return &Share{part, of, math.Round(float64(part)/float64(of)*1000) / 10}
}

type Month struct {
	Month      string `json:"month"`
	Rides      Num    `json:"rides"`
	Charged    Num    `json:"charged"`
	Taken      Num    `json:"taken_off"`
	Payers     Num    `json:"paid_by_payers"`
	Patients   Num    `json:"paid_by_patients"`
	WrittenOff Num    `json:"written_off"`
	Agencies   Num    `json:"to_collections"`
	Open       Num    `json:"open"`
	Credits    Num    `json:"credits"`
	Decided    *Share `json:"collected_of_decided"`
	Settled    *Share `json:"settled"` // how much of what can be collected is decided. Low means that it is too early to judge
}

type Booked struct {
	Month      string `json:"month"`
	Charged    Num    `json:"charged"`
	Taken      Num    `json:"taken_off"`
	Payers     Num    `json:"paid_by_payers"`
	Patients   Num    `json:"paid_by_patients"`
	WrittenOff Num    `json:"written_off"`
	Agencies   Num    `json:"to_collections"`
	OpenAfter  int64  `json:"open_after_cents"` // at the end of the month, credits taken off
}

type Aged struct {
	Who   string `json:"who"`
	Name  string `json:"name"`
	All   Num    `json:"all"`
	ByAge []Num  `json:"by_age"`
}

type ByPayer struct {
	PayerID   string  `json:"payer_id"`
	Name      string  `json:"name"`
	Sent      Num     `json:"sent"`
	Paid      Num     `json:"paid"`
	Denied    *Rate   `json:"denied"`
	FirstTime *Rate   `json:"paid_first_time"`
	SentBack  *Rate   `json:"sent_back"`
	Answer    *Spread `json:"claim_to_answer"`
	Open      Num     `json:"open"`
}

type Reason struct {
	Code string `json:"code"`
	Name string `json:"name"`
	Num
}

type Wait struct {
	Code string `json:"code"`
	Name string `json:"name"`
	Num
	Oldest int `json:"oldest_days"`
}

type Member struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	Trips  Num    `json:"trips"`
	Miss   Num    `json:"missing"`
	Rate   *Rate  `json:"rate"`
	Stands bool   `json:"stands_out"` // more than chance explains, compared with everyone else at the agency
}

// Reasons in our own words. The payers send only the number.
var reasons = map[string]string{"4": "A modifier does not fit", "11": "The diagnosis does not fit the service", "16": "Something is missing on the claim", "18": "Sent twice", "22": "Another payer comes first", "26": "Before the coverage began", "27": "After the coverage ended",
	"29": "Too late", "31": "The payer does not know this patient", "50": "Not seen as medically necessary", "96": "Not covered", "97": "Paid as part of something else", "109": "The wrong payer", "119": "The plan's limit is used up", "129": "What an earlier payer did is wrong or missing", "167": "The diagnosis is not covered",
	"197": "No authorization", "198": "More than was authorized", "204": "Not covered by this plan", "226": "Papers we were asked for did not come", "227": "The patient did not answer a question", "250": "The wrong papers came", "251": "The papers were not complete", "252": "Papers are needed", "256": "Not covered under the contract", "272": "Coverage rules were not met"}

func ReasonName(code string) string {
	if s := reasons[code]; s != "" {
		return s
	}
	return "Reason " + code
}

var questions = map[string]string{"paper_to_confirm": "A paper to confirm", "approve_appeal": "An appeal to approve", "claim_stopped": "A claim that was stopped", "approve_write_off": "A write-off to approve", "all_taken_back": "A payer took all its money back", "balance_left": "A small balance is left",
	"missing_facts": "Facts are missing", "payment_without_deposit": "A payment without money at the bank", "approve_refund": "A refund to approve", "compliance_question": "A question before the claim goes out", "compliance_sample": "A claim to read beside its chart", "compliance_exclusion": "A name on the exclusion list", "compliance_refund": "Money that may have to go back"}

func questionName(code string) string {
	if s := questions[code]; s != "" {
		return s
	}
	s := strings.ReplaceAll(code, "_", " ")
	return strings.ToUpper(s[:1]) + s[1:]
}

// Make puts one report together.
func Make(a *facts.Agency, f Filter) *Report {
	c := Count(a, f)
	n := func(cell string) Num { x := c[cell]; return Num{cell, x.Trips, x.Cents} }
	minus := func(cell string) Num { x := n(cell); x.Cents = -x.Cents; return x } // money that lowers what is owed is shown above zero
	r := &Report{AgencyID: a.AgencyID, Agency: a.Name, ReadOn: a.Read, Filter: f, Rides: c["rides"].Trips,
		Charged: n("total/charge"), Taken: minus("total/contractual"), ByPayers: minus("total/payer"), ByPatients: minus("total/patient"), WrittenOff: minus("total/written_off"), Agencies: minus("total/collections"),
		Open: n("open"), Credits: minus("credit"), Announced: n("announced"), FirstTime: rate(c["first_time"].Trips, c["decided"].Trips), SentBack: rate(c["sent_back"].Trips, c["sent"].Trips), Denied: rate(c["denied"].Trips, c["answered"].Trips), Papers: rate(c["charts_missing"].Trips, c["charts"].Trips),
		Months: []Month{}, Booked: []Booked{}, Ages: []Aged{}, Payers: []ByPayer{}, Reasons: []Reason{}, After: []Num{}, Waiting: []Wait{}, Crew: []Member{}}
	r.Collected = r.ByPayers.Cents + r.ByPatients.Cents
	r.Decided = share(r.Collected, r.Collected+r.WrittenOff.Cents+r.Agencies.Cents)
	if ch := c["charged_90"].Cents; ch > 0 {
		d := int(math.Round(float64(c["open"].Cents) / (float64(ch) / 90)))
		r.DaysOpen = &d
	}
	r.Speed = speed(a, f)

	keys := func(prefix string) (out []string) { // the next word after a prefix
		seen := map[string]bool{}
		for cell := range c {
			if s, ok := strings.CutPrefix(cell, prefix); ok {
				w, _, _ := strings.Cut(s, "/")
				if !seen[w] {
					seen[w] = true
					out = append(out, w)
				}
			}
		}
		slices.Sort(out)
		return
	}
	for _, m := range keys("month/") {
		p := "month/" + m + "/"
		x := Month{Month: m, Rides: n(p + "rides"), Charged: n(p + facts.Charge), Taken: minus(p + facts.Contractual), Payers: minus(p + facts.Payer), Patients: minus(p + facts.Patient), WrittenOff: minus(p + facts.WrittenOff), Agencies: minus(p + facts.Collections), Open: n(p + "open"), Credits: minus(p + "credit")}
		got := x.Payers.Cents + x.Patients.Cents
		decided := got + x.WrittenOff.Cents + x.Agencies.Cents
		x.Decided, x.Settled = share(got, decided), share(decided, decided+x.Open.Cents)
		r.Months = append(r.Months, x)
	}
	var open int64
	for _, m := range keys("booked/") {
		p := "booked/" + m + "/"
		x := Booked{Month: m, Charged: n(p + facts.Charge), Taken: minus(p + facts.Contractual), Payers: minus(p + facts.Payer), Patients: minus(p + facts.Patient), WrittenOff: minus(p + facts.WrittenOff), Agencies: minus(p + facts.Collections)}
		open += x.Charged.Cents - x.Taken.Cents - x.Payers.Cents - x.Patients.Cents - x.WrittenOff.Cents - x.Agencies.Cents
		x.OpenAfter = open
		r.Booked = append(r.Booked, x)
	}
	for _, w := range keys("open/") {
		x := Aged{Who: w, Name: Where(a, w), All: n("open/" + w)}
		for _, g := range Ages {
			x.ByAge = append(x.ByAge, n("open/"+w+"/"+g))
		}
		r.Ages = append(r.Ages, x)
	}
	slices.SortStableFunc(r.Ages, func(x, y Aged) int { return cmp.Compare(y.All.Cents, x.All.Cents) })
	ids := map[string]bool{}
	for _, p := range append(append(keys("sent/"), keys("answered/")...), keys("paid_by/")...) {
		ids[p] = true
	}
	for p := range ids {
		x := ByPayer{PayerID: p, Name: a.Payer(p), Sent: n("sent/" + p), Paid: n("paid_by/" + p), Denied: rate(c["denied/"+p].Trips, c["answered/"+p].Trips), FirstTime: rate(c["first_time/"+p].Trips, c["decided/"+p].Trips), SentBack: rate(c["sent_back/"+p].Trips, c["sent/"+p].Trips), Open: n("open/payer:" + p)}
		if s, ok := r.Speed.ToAnswer[p]; ok {
			x.Answer = &s
		}
		r.Payers = append(r.Payers, x)
	}
	slices.SortFunc(r.Payers, func(x, y ByPayer) int {
		return cmp.Or(cmp.Compare(y.Paid.Cents, x.Paid.Cents), strings.Compare(x.PayerID, y.PayerID))
	})
	for _, k := range keys("denied_for/") {
		r.Reasons = append(r.Reasons, Reason{k, ReasonName(k), n("denied_for/" + k)})
	}
	slices.SortFunc(r.Reasons, func(x, y Reason) int { return cmp.Or(cmp.Compare(y.Trips, x.Trips), strings.Compare(x.Code, y.Code)) })
	for _, k := range []string{"paid", "open", "lost"} {
		r.After = append(r.After, n("denied_then/"+k))
	}
	oldest := waited(a, f)
	for _, w := range []struct{ cell, name string }{{"waits/chart", "The crew's report is missing"}, {"waits/charge", "Not charged yet"}, {"waits/us", "The next step is ours"}} {
		if x := n(w.cell); x.Trips > 0 {
			r.Waiting = append(r.Waiting, Wait{strings.TrimPrefix(w.cell, "waits/"), w.name, x, oldest[w.cell]})
		}
	}
	for _, k := range keys("asked/") {
		r.Waiting = append(r.Waiting, Wait{k, questionName(k), n("asked/" + k), oldest["asked/"+k]})
	}
	slices.SortStableFunc(r.Waiting, func(x, y Wait) int { return cmp.Compare(y.Oldest, x.Oldest) })
	for _, id := range keys("crew/") {
		t, m := c["crew/"+id].Trips, c["crew_missing/"+id].Trips
		x := Member{UserID: id, Name: cmp.Or(a.Crew[id], id), Trips: n("crew/" + id), Miss: n("crew_missing/" + id), Rate: rate(m, t)}
		restOf, restMiss := c["charts"].Trips-t, c["charts_missing"].Trips-m
		if t >= 30 && restOf >= 30 {
			x.Stands = unlikely(m, t, restMiss, restOf, len(keys("crew/")))
		}
		r.Crew = append(r.Crew, x)
	}
	slices.SortStableFunc(r.Crew, func(x, y Member) int {
		return cmp.Or(cmp.Compare(y.Rate.Pct, x.Rate.Pct), cmp.Compare(y.Trips.Trips, x.Trips.Trips))
	})
	r.Changed = change(a, c, f)
	return r
}

// unlikely says whether one share is higher than the rest by more than chance explains. Many people are compared at
// once, so each one has to be that much clearer (one in twenty, divided by the number of people). Fisher's exact test.
func unlikely(m, t, restMiss, restOf, people int) bool {
	lf := func(n int) float64 { v, _ := math.Lgamma(float64(n + 1)); return v }
	pick := func(n, k int) float64 { return lf(n) - lf(k) - lf(n-k) }
	all, miss := t+restOf, m+restMiss
	p := 0.0
	for k := m; k <= min(t, miss); k++ {
		if miss-k <= restOf {
			p += math.Exp(pick(t, k) + pick(restOf, miss-k) - pick(all, miss))
		}
	}
	return p < 0.05/float64(max(people, 1))
}

func waited(a *facts.Agency, f Filter) map[string]int {
	out := map[string]int{}
	Walk(a, f, func(cell string, t *facts.Trip, _ int64) {
		since := facts.None
		switch {
		case cell == "waits/chart":
			since = t.Service
		case cell == "waits/charge":
			since = t.Chart
		case cell == "waits/us": // since the last thing that happened
			since = t.Charged
			last := func(d Day) {
				if d != facts.None && d <= f.AsOf {
					since = max(since, d)
				}
			}
			for _, c := range t.Claims {
				last(c.Sent)
				last(c.Refused)
				last(c.Accepted)
			}
			for _, x := range t.Answers {
				last(x.Day)
				last(x.Banked)
			}
			for _, x := range t.Appeals {
				last(x.Day)
			}
			for _, m := range t.Money {
				last(m.Day)
			}
		case strings.HasPrefix(cell, "asked/"):
			for _, q := range t.Questions {
				if "asked/"+q.Code == cell && q.Opened <= f.AsOf && (q.Closed == facts.None || q.Closed > f.AsOf) && (since == facts.None || q.Opened < since) {
					since = q.Opened
				}
			}
		default:
			return
		}
		out[cell] = max(out[cell], int(f.AsOf-since))
	})
	return out
}

// Change explains why one month of trips brought more or less money than the month before. The three parts add up to
// the difference, to the cent.
type Change struct {
	Before  string  `json:"before"`
	After   string  `json:"after"`
	Days    int     `json:"days"` // money that came within so many days of the trip, for both months
	Was     Num     `json:"was"`
	Is      Num     `json:"is"`
	Volume  int64   `json:"more_or_fewer_trips_cents"`
	Mix     int64   `json:"other_kinds_of_trips_cents"`
	Rate    int64   `json:"more_or_less_for_each_trip_cents"`
	Details []Piece `json:"details"`
}

// Piece is one payer and level in the comparison.
type Piece struct {
	Payer  string `json:"payer"`
	Level  string `json:"level"`
	Before Num    `json:"before"`
	After  Num    `json:"after"`
	Rate   int64  `json:"more_or_less_for_each_trip_cents"`
}

func change(a *facts.Agency, c Cells, f Filter) *Change {
	var months []string
	for cell := range c {
		if m, ok := strings.CutPrefix(cell, "brings/"); ok && !strings.Contains(m, "/") {
			// Only months whose last trip has had its days.
			t, err := facts.Date(m + "-01")
			if err != nil {
				continue
			}
			last := facts.Of(t.Time().AddDate(0, 1, -1))
			if last+Window <= f.AsOf && last <= f.To && t >= f.From {
				months = append(months, m)
			}
		}
	}
	slices.Sort(months)
	if len(months) < 2 {
		return nil
	}
	m0, m1 := months[len(months)-2], months[len(months)-1]
	all0, all1 := c["brings/"+m0], c["brings/"+m1]
	out := &Change{Before: m0, After: m1, Days: Window, Was: Num{"brings/" + m0, all0.Trips, all0.Cents}, Is: Num{"brings/" + m1, all1.Trips, all1.Cents}, Details: []Piece{}}
	// Fractions, so that nothing is lost by rounding before the end.
	r := func(x int64) *big.Rat { return new(big.Rat).SetInt64(x) }
	mean0 := new(big.Rat).Quo(r(all0.Cents), r(int64(all0.Trips)))
	volume := new(big.Rat).Mul(mean0, r(int64(all1.Trips-all0.Trips)))
	perTrip := new(big.Rat)
	kinds := map[string]bool{}
	for cell := range c {
		for _, m := range []string{m0, m1} {
			if k, ok := strings.CutPrefix(cell, "brings/"+m+"/"); ok {
				kinds[k] = true
			}
		}
	}
	for k := range kinds {
		x0, x1 := c["brings/"+m0+"/"+k], c["brings/"+m1+"/"+k]
		p, l, _ := strings.Cut(k, "/")
		piece := Piece{Payer: a.Payer(strings.TrimPrefix(p, NoPayer)), Level: Level(l), Before: Num{"brings/" + m0 + "/" + k, x0.Trips, x0.Cents}, After: Num{"brings/" + m1 + "/" + k, x1.Trips, x1.Cents}}
		if x0.Trips > 0 && x1.Trips > 0 { // only a kind of trip that both months had can bring more or less for each
			d := new(big.Rat).Sub(r(x1.Cents), new(big.Rat).Quo(new(big.Rat).Mul(r(x0.Cents), r(int64(x1.Trips))), r(int64(x0.Trips))))
			perTrip.Add(perTrip, d)
			piece.Rate = round(d)
		}
		out.Details = append(out.Details, piece)
	}
	slices.SortFunc(out.Details, func(x, y Piece) int {
		return cmp.Or(cmp.Compare(abs(y.Rate), abs(x.Rate)), strings.Compare(x.After.Cell, y.After.Cell))
	})
	out.Volume, out.Rate = round(volume), round(perTrip)
	out.Mix = all1.Cents - all0.Cents - out.Volume - out.Rate
	return out
}

func abs(x int64) int64 { return max(x, -x) }

func round(x *big.Rat) int64 {
	n := new(big.Int).Mul(x.Num(), big.NewInt(2))
	n.Add(n, x.Denom())
	d := new(big.Int).Mul(x.Denom(), big.NewInt(2))
	return new(big.Int).Div(n, d).Int64() // Div rounds down also below zero
}
