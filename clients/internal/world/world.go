// Package world makes up agencies, trips and money, and works out by itself what
// every statement and invoice must say. It shares no arithmetic with the books.
package world

import (
	"fmt"
	"math/big"
	"math/rand/v2"
	"slices"
	"time"

	"loadedmile/clients/internal/books"
)

// Plan is what to make up.
type Plan struct {
	Seed     uint64
	Agencies int
	Months   int    // full months
	First    string // YYYY-MM; empty means 2026-01
	Trips    int    // for each agency and month
}

// Delivery is one message and the day it reaches us, before 6 in the morning.
type Delivery struct {
	Day    string
	Feed   books.Feed
	Repeat bool // an exact copy of an earlier message
}

// World is everything made up for one plan.
type World struct {
	Plan       Plan
	Agencies   []books.Agency
	Contracts  map[string][]books.Contract
	Deliveries []Delivery // in order
	First      string     // the first month
	LastDay    string     // the day the last month closes
}

var names = []string{"Bayline EMS", "Cedar Fork Fire & EMS", "Northline Medical Transport", "Stillwater Point EMS", "Juniper Valley Ambulance", "Tidewater Medical Transport",
	"Mesquite Ridge Fire Rescue", "Old Mill Community EMS", "Kestrel Ambulance Service", "Larkmoor Mobile Care", "Heron Bay Volunteer EMS", "Cutwater Transfer Service"}
var ids = []string{"BAY", "CFA", "NLM", "SWP", "JVA", "TMT", "MRF", "OMC", "KAS", "LMC", "HBV", "CTS"}
var last = []string{"Fakenham", "Sampleton", "Inventado", "Mockridge", "Testerman", "Pretendo", "Madeup", "Exampleton", "Fictor", "Placeholt", "Dummond", "Imagini"}
var first = []string{"Ada", "Blair", "Cleo", "Dorian", "Etta", "Finn", "Greta", "Hollis", "Ira", "Juno", "Kit", "Lena", "Milo", "Nell", "Otto", "Pia"}
var payers = []struct {
	name, kind string
	pay        float64 // of the charge
	share      int
}{{"Medicare Part B", "medicare", 0.36, 40}, {"Live Oak Advantage", "medicare_advantage", 0.34, 14}, {"Texas Medicaid", "medicaid", 0.22, 16}, {"Meridian Health Plan", "commercial", 0.55, 17},
	{"Lone Pine Auto", "auto", 0.9, 4}, {"Patient", "patient", 0, 9}}

func add(day string, n int) string {
	d, _ := time.Parse(time.DateOnly, day)
	return d.AddDate(0, 0, n).Format(time.DateOnly)
}
func nextMonth(m string) string {
	d, _ := time.Parse("2006-01", m)
	return d.AddDate(0, 1, 0).Format("2006-01")
}

// Terms gives each agency a different kind of contract, so every rule is used.
func terms(i int) books.Terms {
	all := books.Kinds
	pct := func(bps int64) []books.Fee { return []books.Fee{{PayerKinds: all, Type: "percent", Bps: bps}} }
	switch i % 6 {
	case 1:
		return books.Terms{MoneyGoesTo: "agency", Fees: pct(625), DueDays: 15}
	case 2: // payers pay the billing company, so no percentage for Medicare and Medicaid
		return books.Terms{MoneyGoesTo: "billing_company", MinimumCents: 50000, DueDays: 30, Fees: []books.Fee{{PayerKinds: []string{"medicare", "medicaid"}, Type: "per_trip", Cents: 2850},
			{PayerKinds: []string{"medicare_advantage", "commercial", "auto", "workers_comp", "other"}, Type: "percent", Bps: 700}, {PayerKinds: []string{"patient"}, Type: "none"}}}
	case 3:
		return books.Terms{MoneyGoesTo: "agency", Fees: []books.Fee{{PayerKinds: all, Type: "per_trip", Cents: 3200}}, DueDays: 30}
	case 4: // a small agency that pays the minimum in most months
		return books.Terms{MoneyGoesTo: "agency", Fees: pct(550), MinimumCents: 250000, DueDays: 20}
	case 5:
		return books.Terms{MoneyGoesTo: "agency", Fees: []books.Fee{{PayerKinds: []string{"medicare", "medicare_advantage", "medicaid", "commercial", "auto", "workers_comp", "other"}, Type: "percent", Bps: 533}, {PayerKinds: []string{"patient"}, Type: "percent", Bps: 1500}}, DueDays: 30}
	}
	return books.Terms{MoneyGoesTo: "agency", Fees: pct(600), DueDays: 30}
}

// New makes up a world. The same plan always gives the same one.
func New(p Plan) *World {
	r := rand.New(rand.NewPCG(p.Seed, 77))
	if p.First == "" {
		p.First = "2026-01"
	}
	w := &World{Plan: p, Contracts: map[string][]books.Contract{}, First: p.First}
	end := w.First
	for range p.Months {
		end = nextMonth(end)
	}
	w.LastDay = end + "-05"
	type event struct {
		day  string
		what any
	}
	for i := range p.Agencies {
		ag := books.Agency{ID: ids[i], Name: names[i] + " (made up)", Contact: "Sample contact", Email: "billing@" + fmt.Sprint(ids[i]) + ".example", Timezone: "America/Chicago", CloseDay: 5}
		w.Agencies = append(w.Agencies, ag)
		start := w.First
		if i%6 == 5 { // this one signs in its second month
			start = nextMonth(start)
		}
		w.Contracts[ag.ID] = []books.Contract{{StartsOn: start, Terms: terms(i)}}
		if i%6 == 1 && p.Months > 3 { // and this one changes its price
			t := terms(i)
			t.Fees = []books.Fee{{PayerKinds: books.Kinds, Type: "percent", Bps: 575}}
			w.Contracts[ag.ID] = append(w.Contracts[ag.ID], books.Contract{StartsOn: nextMonth(nextMonth(w.First)), Terms: t})
		}
		var ev []event
		n, day := 0, w.First+"-01"
		entry := func(on string, late int, trip, kind string, py int, cents int64) {
			if cents == 0 {
				return
			}
			n++
			ev = append(ev, event{add(on, late), books.Entry{EntryID: fmt.Sprintf("%s:%s:%d", ag.ID, kind, n), TripID: trip, Date: on, Kind: kind, Payer: payers[py].name, PayerKind: payers[py].kind, Cents: cents}})
		}
		total := p.Trips * p.Months
		if i%6 == 4 {
			total /= 5
		}
		days := int(must(w.LastDay).Sub(must(day)).Hours() / 24)
		for k := range total {
			on := add(day, r.IntN(days-4))
			trip, run := fmt.Sprintf("%s-T%05d", ag.ID, k+1), fmt.Sprintf("%s-R%05d", ag.ID, k+1)
			unit, call := fmt.Sprintf("Medic %d", 1+r.IntN(4)), []string{"Fall", "Chest pain", "Shortness of breath", "Hospital discharge", "Dialysis", "Crash"}[r.IntN(6)]
			rn := books.Run{RunID: run, Version: 1, ServiceDate: on, Time: fmt.Sprintf("%02d:%02d", r.IntN(24), r.IntN(60)), Unit: unit, Call: call, Outcome: "transported", TripID: trip}
			if x := r.Float64(); x < 0.12 {
				rn.Outcome, rn.TripID = []string{"cancelled", "refused", "no_patient", "standby", "other_unit"}[r.IntN(5)], ""
				ev = append(ev, event{add(on, 1), rn})
				continue
			} else if x < 0.135 { // the chart never came
				ev = append(ev, event{add(on, 1), rn}, event{add(on, 4), books.Request{RequestID: "Q" + run, RunID: run, Kind: "chart", Why: "Dispatch shows a transport and no chart has come.", AskedOn: add(on, 4), DueOn: add(on, 9), Status: "open"}})
				continue
			}
			ev = append(ev, event{add(on, 1), rn})
			py := 0
			for x := r.IntN(100); x >= payers[py].share; py++ {
				x -= payers[py].share
			}
			t := books.Trip{TripID: trip, Version: 1, ServiceDate: on, Patient: last[r.IntN(len(last))] + ", " + first[r.IntN(len(first))], Unit: unit, From: "Residence", To: "Mercy Pointe Hospital (made up)", Payer: payers[py].name, PayerKind: payers[py].kind, Status: "waiting_for_chart"}
			say := func(late int, status, reason string) {
				ev = append(ev, event{add(on, late), t})
				t.Version, t.Status, t.Reason = t.Version+1, status, reason
			}
			say(1, "checking", "")
			lag := 2 + r.IntN(6)
			switch x := r.Float64(); {
			case x < 0.03:
				say(2, "not_billed", "Membership covers this trip")
				say(4, "", "")
				continue
			case x < 0.06: // waits long for a signature
				ev = append(ev, event{add(on, 3), books.Request{RequestID: "Q" + trip, TripID: trip, Kind: "signature", Why: "Nobody signed for the patient.", AskedOn: add(on, 3), DueOn: add(on, 8), Status: "open"}})
				say(2, "waiting_for_paper", "")
				lag = 25 + r.IntN(20)
				say(3, "sent", "")
			case x < 0.065: // says it was billed, and no charge ever comes
				say(2, "sent", "")
				say(5, "", "")
				continue
			default:
				say(2, "sent", "")
			}
			say(lag, "closed", "")
			charge := int64(80000 + r.IntN(140000))
			billed := add(on, lag)
			entry(billed, 0, trip, "charge", py, charge)
			if r.Float64() < 0.02 { // the level was corrected downward
				entry(add(billed, 9), 0, trip, "charge", py, -21000)
				charge -= 21000
			}
			left := charge
			if payers[py].kind == "patient" {
				if r.Float64() < 0.35 {
					x := left * int64(20+r.IntN(80)) / 100
					entry(add(billed, 20+r.IntN(60)), 0, trip, "patient_payment", 5, x)
					left -= x
				} else if r.Float64() < 0.5 {
					entry(add(billed, 120), 0, trip, "collections", 5, left)
					left = 0
				}
				say(lag+100, "", "")
				continue
			}
			if r.Float64() < 0.08 {
				continue // the payer never answers
			}
			paid := int64(float64(charge)*payers[py].pay) + int64(r.IntN(99))
			on2 := add(billed, 14+r.IntN(45))
			late := r.IntN(13) // the payment is dated days before its file reaches us
			entry(on2, late, trip, "payer_payment", py, paid)
			rest := left - paid
			patient := rest / 9
			entry(on2, late, trip, "contractual", py, rest-patient)
			left = patient
			if r.Float64() < 0.03 {
				entry(on2, late, trip, "payer_adjustment", py, int64(1+r.IntN(900)))
			}
			if r.Float64() < 0.05 { // taken back whole, and the discount with it
				back := add(on2, 20+r.IntN(70))
				entry(back, r.IntN(30), trip, "payer_payment", py, -paid)
				entry(back, r.IntN(30), trip, "contractual", py, -(rest - patient))
				continue
			}
			if r.Float64() < 0.4 {
				entry(add(on2, 15+r.IntN(60)), 0, trip, "patient_payment", 5, left)
			} else if r.Float64() < 0.3 {
				entry(add(on2, 95), 0, trip, "written_off", 5, left)
			}
			say(lag+60, "", "")
		}
		// One very bad month: the smallest payer takes back more than came in, so a credit is carried.
		if i%6 == 0 && p.Months > 2 {
			m := nextMonth(w.First)
			big := ag.ID + "-T00000"
			ev = append(ev, event{m + "-02", books.Trip{TripID: big, Version: 1, ServiceDate: m + "-01", Patient: "Testerman, Max", Payer: payers[3].name, PayerKind: payers[3].kind, Status: "closed"}})
			entry(m+"-20", 0, big, "payer_payment", 3, -int64(p.Trips)*90000)
			entry(m+"-20", 0, big, "contractual", 3, int64(p.Trips)*90000)
		}
		slices.SortStableFunc(ev, func(a, b event) int { return cmpDay(a.day, b.day) })
		var past []books.Feed
		for at := 0; at < len(ev) && ev[at].day <= w.LastDay; {
			d := ev[at].day
			f := books.Feed{MessageID: "D-" + ag.ID + "-" + d, AgencyID: ag.ID, Trips: []books.Trip{}, Runs: []books.Run{}, Entries: []books.Entry{}, Requests: []books.Request{}}
			for ; at < len(ev) && ev[at].day == d; at++ {
				switch x := ev[at].what.(type) {
				case books.Trip:
					if x.Status != "" {
						f.Trips = append(f.Trips, x)
					}
				case books.Run:
					f.Runs = append(f.Runs, x)
				case books.Entry:
					f.Entries = append(f.Entries, x)
				case books.Request:
					f.Requests = append(f.Requests, x)
				}
			}
			w.Deliveries = append(w.Deliveries, Delivery{Day: d, Feed: f})
			if len(past) > 0 && r.Float64() < 0.25 { // an old message comes again, exactly
				w.Deliveries = append(w.Deliveries, Delivery{Day: d, Feed: past[r.IntN(len(past))], Repeat: true})
			}
			if len(past) > 0 && r.Float64() < 0.15 { // old news under a new name: every fact in it is known
				o := past[r.IntN(len(past))]
				o.MessageID = fmt.Sprintf("%s-again-%s", o.MessageID, d)
				o.Requests = []books.Request{}
				w.Deliveries = append(w.Deliveries, Delivery{Day: d, Feed: o, Repeat: true})
			}
			past = append(past, f)
		}
	}
	slices.SortStableFunc(w.Deliveries, func(a, b Delivery) int { return cmpDay(a.Day, b.Day) })
	return w
}

func cmpDay(a, b string) int {
	if a < b {
		return -1
	} else if a > b {
		return 1
	}
	return 0
}

func must(d string) time.Time { t, _ := time.Parse(time.DateOnly, d); return t }

// Expected is what one statement and its invoice must say.
type Expected struct {
	Agency, Month               string
	Opening, Closing, Collected int64
	Moves                       map[string]int64
	Aging                       [4]int64
	Runs                        map[string]int
	Late                        int
	ByPayer                     map[string][3]int64 // trips billed, charged, collected
	HasInvoice                  bool
	Total, Carried              int64
}

// Expect works out every closed month from the deliveries alone.
func (w *World) Expect() []Expected {
	var out []Expected
	for _, ag := range w.Agencies {
		var mine []Delivery
		for _, d := range w.Deliveries {
			if d.Feed.AgencyID == ag.ID && !d.Repeat {
				mine = append(mine, d)
			}
		}
		type money struct {
			books.Entry
			month string
		}
		var all []money
		for _, d := range mine {
			for _, e := range d.Feed.Entries {
				m := e.Date[:7]
				for d.Day > nextMonth(m)+"-05" { // that month had closed when this came
					m = nextMonth(m)
				}
				all = append(all, money{e, m})
			}
		}
		carried := int64(0)
		billedBefore := map[string]bool{}
		opening := int64(0)
		m := w.First
		for range w.Plan.Months {
			x := Expected{Agency: ag.ID, Month: m, Opening: opening, Moves: map[string]int64{}, Runs: map[string]int{}, ByPayer: map[string][3]int64{}}
			closing := nextMonth(m) + "-05"
			trips, dates, runs := map[string]books.Trip{}, map[string]string{}, []books.Run{}
			for _, d := range mine {
				if d.Day > closing {
					break
				}
				for _, t := range d.Feed.Trips {
					if t.Version > trips[t.TripID].Version {
						trips[t.TripID] = t
					}
					dates[t.TripID] = t.ServiceDate
				}
				for _, r := range d.Feed.Runs {
					if r.ServiceDate[:7] == m {
						runs = append(runs, r)
					}
				}
			}
			owed, charged := map[string]int64{}, map[string]bool{}
			for _, e := range all {
				if e.month > m {
					// already here by the closing day of m only when it is dated in m+1; its charge counts for the run check
					if e.Kind == "charge" && e.Date <= closing {
						charged[e.TripID] = true
					}
					continue
				}
				sign := int64(-1)
				if e.Kind == "charge" {
					sign = 1
					charged[e.TripID] = true
				}
				if e.Kind == "payer_adjustment" {
					sign = 0
				}
				owed[e.TripID] += sign * e.Cents
				if e.month != m {
					continue
				}
				x.Moves[e.Kind] += e.Cents
				if e.Date[:7] < m {
					x.Late++
				}
				l := x.ByPayer[e.PayerKind]
				switch e.Kind {
				case "charge":
					if !billedBefore[e.TripID] {
						billedBefore[e.TripID] = true
						l[0]++
					}
					l[1] += e.Cents
				case "payer_payment", "patient_payment":
					l[2] += e.Cents
					x.Collected += e.Cents
				default:
					continue
				}
				x.ByPayer[e.PayerKind] = l
			}
			end := add(nextMonth(m)+"-01", -1)
			for id, c := range owed {
				x.Closing += c
				age := int(must(end).Sub(must(dates[id])).Hours() / 24)
				switch {
				case age <= 30:
					x.Aging[0] += c
				case age <= 60:
					x.Aging[1] += c
				case age <= 90:
					x.Aging[2] += c
				default:
					x.Aging[3] += c
				}
			}
			for _, r := range runs {
				t, known := trips[r.TripID]
				switch {
				case r.Outcome != "transported" || known && t.Status == "not_billed":
					x.Runs["reason"]++
				case known && charged[r.TripID]:
					x.Runs["billed"]++
				case known && (t.Status == "checking" || t.Status == "waiting_for_paper"):
					x.Runs["working"]++
				default:
					x.Runs["missing"]++
				}
			}
			for _, c := range w.Contracts[ag.ID] {
				if c.StartsOn <= m {
					x.HasInvoice = true
					x.Total, x.Carried = bill(c.Terms, x.ByPayer, carried)
				}
			}
			if x.HasInvoice {
				carried = x.Carried
			}
			out = append(out, x)
			opening = x.Closing
			m = nextMonth(m)
		}
	}
	return out
}

// bill works the fee out with exact fractions, rounded half away from zero for each fee.
func bill(t books.Terms, by map[string][3]int64, carried int64) (total, carry int64) {
	sum := carried
	for _, f := range t.Fees {
		var got, trips int64
		for _, k := range f.PayerKinds {
			trips += by[k][0]
			got += by[k][2]
		}
		switch f.Type {
		case "per_trip":
			sum += trips * f.Cents
		case "percent":
			x := big.NewRat(got*f.Bps, 10000)
			s, _ := new(big.Int).SetString(x.FloatString(0), 10) // FloatString rounds halves away from zero
			sum += s.Int64()
		}
	}
	if sum < 0 {
		return t.MinimumCents, sum
	}
	return max(sum, t.MinimumCents), 0
}
