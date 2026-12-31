// Package books turns what the payments part keeps into cases for owed, and asks
// the rulebook what Medicare would pay where no local rate is published.
package books

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"loadedmile/owed"
	"loadedmile/rulebook"
)

// Plans says what the payments part does not know: who regulates each plan, and
// whether an agency has a contract with it.
type Plans struct {
	Plans []Plan `json:"plans"`
}

type Plan struct {
	PayerID  string            `json:"payer_id"`
	PlanKind string            `json:"plan_kind"`
	Network  string            `json:"network"`
	Agencies map[string]string `json:"agencies,omitempty"` // agency_id to network, where it differs
}

// Input is the part of the payments input that is read here. Everything else in
// it is left alone, so new fields there break nothing.
type Input struct {
	AsOf     string   `json:"as_of"`
	Agencies []Agency `json:"agencies"`
	Payers   []Payer  `json:"payers"`
	Trips    []Trip   `json:"trips"`
	Claims   []Claim  `json:"claims"`
}

type Agency struct {
	AgencyID string   `json:"agency_id"`
	PayeeIDs []string `json:"payee_ids"`
}

type Payer struct {
	PayerID   string     `json:"payer_id"`
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`
	Contracts []Contract `json:"contracts"`
}

type Contract struct {
	AgencyID   string           `json:"agency_id"`
	From       string           `json:"from"`
	To         string           `json:"to"`
	Method     string           `json:"method"`
	Rates      map[string]int64 `json:"rates_cents"`
	PercentBps int64            `json:"percent_bps"`
	Areas      []any            `json:"areas"`
}

type Trip struct {
	TripID      string     `json:"trip_id"`
	AgencyID    string     `json:"agency_id"`
	ServiceDate string     `json:"service_date"`
	Origin      string     `json:"origin_type"`
	Destination string     `json:"destination_type"`
	PickupZIP   string     `json:"pickup_zip"`
	Emergency   bool       `json:"emergency"`
	Documents   []Document `json:"documents"`
}

type Document struct {
	Kind    string `json:"kind"`
	Date    string `json:"date"`
	PayerID string `json:"payer_id"`
}

type Claim struct {
	ClaimID   string     `json:"claim_id"`
	AgencyID  string     `json:"agency_id"`
	Coverages []Coverage `json:"coverages"`
	Lines     []Line     `json:"lines"`
}

type Coverage struct {
	PayerID string           `json:"payer_id"`
	Sent    string           `json:"submitted_on"`
	Allowed map[string]int64 `json:"allowed_cents"`
}

type Line struct {
	LineID      string `json:"line_id"`
	TripID      string `json:"trip_id"`
	Code        string `json:"code"`
	UnitsTenths int64  `json:"units_tenths"`
	ChargeCents int64  `json:"charge_cents"`
}

// Output is the part of the payments output (or state) that is read here.
type Output struct {
	State struct {
		Postings []Posting `json:"postings"`
	} `json:"state"`
}

type Posting struct {
	AnswerID    string       `json:"answer_id"`
	Reverses    string       `json:"reverses_answer_id"`
	AgencyID    string       `json:"agency_id"`
	TripID      string       `json:"trip_id"`
	ClaimID     string       `json:"claim_id"`
	LineID      string       `json:"line_id"`
	PayerID     string       `json:"payer_id"`
	Date        string       `json:"date"`
	Status      string       `json:"claim_status"`
	PaidCents   int64        `json:"paid_cents"`
	Adjustments []Adjustment `json:"adjustments"`
}

type Adjustment struct {
	Group  string `json:"group"`
	Reason string `json:"reason"`
	Cents  int64  `json:"amount_cents"`
}

// LeftOut counts the claims that are no question for owed, by reason.
type LeftOut map[string]int

// Prices tells what Medicare allows for the lines of one trip, by line_id.
type Prices func(t Trip, npi string, lines []Line) (map[string]int64, error)

// kinds of payer the Texas law on private plans has nothing to do with.
var otherKinds = []string{"medicare", "medicare_advantage", "medicaid", "supplement", "auto", "workers_comp"}

// Cases makes one case for each trip on a claim that went to a private plan first.
func Cases(in *Input, out *Output, plans *Plans, medicare Prices) (*owed.Request, LeftOut, error) {
	q, left := &owed.Request{AsOf: in.AsOf, Cases: []owed.Case{}}, LeftOut{}
	plan := map[string]*Plan{}
	for i := range plans.Plans {
		p := &plans.Plans[i]
		if p.PayerID == "" || plan[p.PayerID] != nil {
			return nil, nil, fmt.Errorf("plans: payer_id %q is empty or used twice", p.PayerID)
		}
		plan[p.PayerID] = p
	}
	payers, trips, npis := map[string]*Payer{}, map[[2]string]*Trip{}, map[string]string{}
	for i := range in.Payers {
		payers[in.Payers[i].PayerID] = &in.Payers[i]
	}
	for i := range in.Trips {
		trips[[2]string{in.Trips[i].AgencyID, in.Trips[i].TripID}] = &in.Trips[i]
	}
	for _, a := range in.Agencies {
		for _, id := range a.PayeeIDs {
			if len(id) == 10 && npis[a.AgencyID] == "" {
				npis[a.AgencyID] = id
			}
		}
	}
	postings := once(out.State.Postings)
	posted := live(postings)
	byClaim := map[[2]string][]Posting{}
	for _, p := range postings {
		k := [2]string{p.AgencyID, p.ClaimID}
		byClaim[k] = append(byClaim[k], p)
	}
	for _, c := range in.Claims {
		if len(c.Coverages) == 0 {
			left["no insurance"]++
			continue
		}
		cover := c.Coverages[0]
		payer := payers[cover.PayerID]
		if payer == nil {
			return nil, nil, fmt.Errorf("claim %s: payer %q is not in the payments input", c.ClaimID, cover.PayerID)
		}
		if slices.Contains(otherKinds, payer.Kind) {
			left["first payer is "+payer.Kind]++
			continue
		}
		if cover.Sent == "" {
			left["not sent yet"]++
			continue
		}
		byTrip := map[string][]Line{}
		var order []string
		for _, l := range c.Lines {
			if byTrip[l.TripID] == nil {
				order = append(order, l.TripID)
			}
			byTrip[l.TripID] = append(byTrip[l.TripID], l)
		}
		for _, id := range order {
			t := trips[[2]string{c.AgencyID, id}]
			if t == nil {
				return nil, nil, fmt.Errorf("claim %s: trip %q is not in the payments input", c.ClaimID, id)
			}
			x := owed.Case{AgencyID: c.AgencyID, TripID: id, ClaimID: c.ClaimID, PayerID: payer.PayerID, PayerName: payer.Name, PlanKind: "unknown", Network: "unknown",
				ServiceDate: t.ServiceDate, PickupZIP: t.PickupZIP, PickupState: state(t.PickupZIP), NPI: npis[c.AgencyID], SentAs: "electronic", Emergency: &t.Emergency}
			if p := plan[payer.PayerID]; p != nil {
				x.PlanKind, x.Network = p.PlanKind, cmp.Or(p.Agencies[c.AgencyID], p.Network)
			}
			mine := func(p *Posting) bool {
				return slices.ContainsFunc(byTrip[id], func(l Line) bool { return l.LineID == p.LineID })
			}
			said := history(byClaim[[2]string{c.AgencyID, c.ClaimID}], payer.PayerID, mine)
			x.ReceivedDate = received(t, payer.PayerID, said)
			var refused int
			var lines []Line
			for _, l := range byTrip[id] {
				n, p := owed.Line{LineID: l.LineID, HCPCS: l.Code, Units: tenths(l.UnitsTenths), BilledCents: l.ChargeCents}, posted[key{c.AgencyID, c.ClaimID, l.LineID, payer.PayerID}]
				if p != nil {
					n.PaidCents, n.PatientCents = p.paid, p.patient
					n.AllowedCents = p.paid + p.patient
					x.PaidDate = later(x.PaidDate, p.first)
					if n.AllowedCents == 0 {
						refused++
					}
				}
				if x.Network == "in" {
					n.ContractedCents = contracted(payer, c.AgencyID, t.ServiceDate, cover.Allowed, l)
				}
				x.Lines = append(x.Lines, n)
				lines = append(lines, l)
			}
			if x.PaidDate != "" && len(said.new) > 0 && refused < len(x.Lines) {
				x.Payments, x.PaidDate = said.new, said.new[0].Date
			}
			if n := said.refused; x.PaidDate != "" && len(n) > 0 && refused < len(x.Lines) {
				for _, day := range n { // a no to an earlier claim, one the plan could not pay, says nothing about this one
					if day >= x.ReceivedDate && day <= x.PaidDate {
						x.Refused = day
						break
					}
				}
			}
			switch {
			case refused == len(x.Lines):
				x.Denied, x.PaidDate = true, ""
			case refused > 0:
				// Whether that line is covered is for the denial work. Its price is no question yet.
				var kept []owed.Line
				for _, n := range x.Lines {
					if n.AllowedCents > 0 {
						kept = append(kept, n)
					}
				}
				x.Lines = kept
				left["lines the plan refused, on claims it paid"] += refused
			}
			if x.Network == "out" && medicare != nil && !x.Denied {
				got, err := medicare(*t, x.NPI, lines)
				if err != nil {
					return nil, nil, fmt.Errorf("trip %s: %w", id, err)
				}
				for i := range x.Lines {
					x.Lines[i].MedicareCents = got[x.Lines[i].LineID]
				}
			}
			q.Cases = append(q.Cases, x)
		}
	}
	return q, left, nil
}

type key struct{ agency, claim, line, payer string }

type sum struct {
	paid, patient int64
	first         string
}

// once leaves out a line that a plan paid twice by mistake: two answers that both
// stand and say exactly the same. The second is money to give back, not late money.
func once(list []Posting) []Posting {
	gone, seen := map[string]bool{}, map[string]bool{}
	for _, p := range list {
		if p.Reverses != "" {
			gone[p.Reverses], gone[p.AnswerID] = true, true
		}
	}
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b Posting) int { return strings.Compare(a.Date, b.Date) })
	return slices.DeleteFunc(list, func(p Posting) bool {
		if gone[p.AnswerID] || p.PaidCents <= 0 {
			return false
		}
		k := fmt.Sprint(key{p.AgencyID, p.ClaimID, p.LineID, p.PayerID}, p.PaidCents, p.Adjustments)
		again := seen[k]
		seen[k] = true
		return again
	})
}

// Takebacks finds the money private plans took back and have not paid again. The
// books do not know whether a letter came first, so owed asks a person.
func Takebacks(in *Input, out *Output, plans *Plans) owed.TakebackRequest {
	q := owed.TakebackRequest{AsOf: in.AsOf, Takebacks: []owed.Takeback{}}
	kind, payers := map[string]string{}, map[string]*Payer{}
	for _, p := range plans.Plans {
		kind[p.PayerID] = p.PlanKind
	}
	for i := range in.Payers {
		payers[in.Payers[i].PayerID] = &in.Payers[i]
	}
	type k struct{ agency, claim, payer string }
	by := map[k][]Posting{}
	var order []k
	for _, p := range once(out.State.Postings) {
		if x := payers[p.PayerID]; x == nil || slices.Contains(otherKinds, x.Kind) {
			continue
		}
		id := k{p.AgencyID, p.ClaimID, p.PayerID}
		if by[id] == nil {
			order = append(order, id)
		}
		by[id] = append(by[id], p)
	}
	for _, id := range order {
		came, day := map[string]string{}, map[string]int64{} // answer: the day it was paid; day: money of that day
		reversed := map[string]string{}                      // day: when the newest payment taken back on it had come, so that no plan is called late too soon
		for _, p := range by[id] {
			if p.Reverses == "" && (came[p.AnswerID] == "" || p.Date < came[p.AnswerID]) {
				came[p.AnswerID] = p.Date
			}
		}
		for _, p := range by[id] {
			day[p.Date] += p.PaidCents
			if at := came[p.Reverses]; p.Reverses != "" && at != "" && p.PaidCents < 0 && (reversed[p.Date] == "" || at > reversed[p.Date]) {
				reversed[p.Date] = at
			}
		}
		var open []owed.Takeback
		for _, d := range slices.Sorted(maps.Keys(day)) {
			switch n := day[d]; {
			case n < 0 && reversed[d] != "":
				open = append(open, owed.Takeback{AgencyID: id.agency, ClaimID: id.claim, PayerID: id.payer, PayerName: payers[id.payer].Name, PlanKind: cmp.Or(kind[id.payer], "unknown"), MoneyCame: reversed[d], Taken: d, Cents: -n})
			case n > 0: // paid again: the newest takeback is made good first
				for n > 0 && len(open) > 0 {
					last := &open[len(open)-1]
					x := min(n, last.Cents)
					n, last.Cents = n-x, last.Cents-x
					if last.Cents == 0 {
						open = open[:len(open)-1]
					}
				}
			}
		}
		q.Takebacks = append(q.Takebacks, open...)
	}
	return q
}

// said is what a plan did with one trip over time.
type said struct {
	new     []owed.Payment // money it had not paid before, by day
	refused []string       // days it said no to all of it, before it paid anything
	others  []string       // days another plan answered, so the claim had gone there
}

func history(list []Posting, payer string, mine func(*Posting) bool) (out said) {
	byDay, answers := map[string]int64{}, map[string]*Posting{}
	allowed := map[string]int64{}
	for i := range list {
		p := &list[i]
		if !mine(p) {
			continue
		}
		if p.PayerID != payer {
			out.others = append(out.others, p.Date)
			continue
		}
		byDay[p.Date] += p.PaidCents
		if p.Reverses == "" {
			answers[p.AnswerID] = p
			allowed[p.AnswerID] += p.PaidCents + share(p)
		}
	}
	var now, most int64
	for _, day := range slices.Sorted(maps.Keys(byDay)) {
		if now += byDay[day]; now > most {
			out.new = append(out.new, owed.Payment{Date: day, Cents: now - most})
			most = now
		}
	}
	for id, p := range answers {
		if allowed[id] == 0 && (len(out.new) == 0 || p.Date < out.new[0].Date) {
			out.refused = append(out.refused, p.Date)
		}
	}
	slices.Sort(out.refused)
	return out
}

// received is the day the plan got the claim it could pay, from its own
// confirmation. The day we sent it proves nothing. When it said no, or the claim
// went to another plan, and then it confirmed a new one, its time began again.
func received(t *Trip, payer string, s said) string {
	first, breaks := "", append(slices.Clone(s.refused), s.others...)
	for _, d := range t.Documents {
		if d.Kind != "filing_acceptance" || d.PayerID != payer || d.Date < t.ServiceDate || len(s.new) > 0 && d.Date > s.new[0].Date {
			continue
		}
		again := first != "" && slices.ContainsFunc(breaks, func(no string) bool { return first <= no && no <= d.Date })
		if first == "" || again || d.Date < first && !slices.ContainsFunc(breaks, func(no string) bool { return d.Date <= no && no <= first }) {
			first = d.Date
		}
	}
	return first
}

// share is the patient's part of what the plan allows. PR 45 is the plan telling
// the agency to bill the patient the rest of the charge. It is no part of what
// the plan allows, and the law forbids it.
func share(p *Posting) (n int64) {
	for _, a := range p.Adjustments {
		if a.Group == "PR" && a.Reason != "45" && covered(a.Reason) {
			n += a.Cents
		}
	}
	return
}

// live adds up what still stands: an answer that was taken back does not count,
// and neither does the taking back.
func live(list []Posting) map[key]*sum {
	gone := map[string]bool{}
	for _, p := range list {
		if p.Reverses != "" {
			gone[p.Reverses], gone[p.AnswerID] = true, true
		}
	}
	out := map[key]*sum{}
	for _, p := range list {
		if gone[p.AnswerID] {
			continue
		}
		k := key{p.AgencyID, p.ClaimID, p.LineID, p.PayerID}
		if out[k] == nil {
			out[k] = &sum{}
		}
		s := out[k]
		s.paid += p.PaidCents
		if s.first == "" || p.Date < s.first {
			s.first = p.Date
		}
		s.patient += share(&p)
	}
	return out
}

// covered: only a deductible, coinsurance or copayment is a share of a covered
// trip. Other PR codes say the patient owes it because the plan does not cover it.
func covered(reason string) bool { return reason == "1" || reason == "2" || reason == "3" }

func later(a, b string) string { return max(a, b) }

func tenths(n int64) string {
	if n%10 == 0 {
		return strconv.FormatInt(n/10, 10)
	}
	return fmt.Sprintf("%d.%d", n/10, n%10)
}

// state is TX for a Texas ZIP code, and dashes for any other.
func state(zip string) string {
	if len(zip) == 5 && (zip >= "75000" && zip <= "79999" || zip[:3] == "733" || zip[:3] == "885") {
		return "TX"
	}
	return "--"
}

// contracted is the contract price of a line, where the books hold a plain one.
// Anything else stays empty, and owed asks a person.
func contracted(p *Payer, agency, date string, exact map[string]int64, l Line) int64 {
	if v := exact[l.LineID]; v > 0 {
		return v
	}
	for _, c := range p.Contracts {
		if c.AgencyID != "" && c.AgencyID != agency || date < c.From || c.To != "" && date > c.To || len(c.Areas) > 0 {
			continue
		}
		switch c.Method {
		case "percent_of_charge":
			return (l.ChargeCents*c.PercentBps + 5000) / 10000
		case "fee_schedule":
			return (c.Rates[l.Code]*l.UnitsTenths + 5) / 10
		}
	}
	return 0
}

// Rulebook answers with Medicare's fee schedule. It wants a folder for its state.
func Rulebook(dir string) (Prices, error) {
	store, err := rulebook.Open(dir, nil)
	if err != nil {
		return nil, err
	}
	return func(t Trip, _ string, lines []Line) (map[string]int64, error) {
		out := map[string]int64{}
		charges := map[string]int64{}
		base, miles := "", "0"
		for _, l := range lines {
			charges[l.Code] += l.ChargeCents
			if l.Code == "A0425" {
				miles = tenths(l.UnitsTenths)
			} else if base == "" {
				base = l.Code
			}
		}
		q, err := json.Marshal(map[string]any{"question": "price", "payer": "medicare", "trip_id": t.TripID, "trip_date": t.ServiceDate, "trip": map[string]any{
			"vehicle": "ground", "hcpcs": base, "loaded_miles": miles, "pickup_zip": t.PickupZIP, "origin": t.Origin, "destination": t.Destination, "patients_on_board": 1,
			"cms_data_penalty": false, "institution_based": false, "nearest_appropriate": true, "charges_cents": charges}})
		if err != nil {
			return nil, err
		}
		b, err := store.Call("ask", q)
		if err != nil {
			return nil, err
		}
		var a struct {
			Status string `json:"status"`
			Result struct {
				Lines []struct {
					HCPCS string `json:"hcpcs"`
					Fee   *int64 `json:"fee_schedule_cents"`
				} `json:"lines"`
			} `json:"result"`
		}
		if err := json.Unmarshal(b, &a); err != nil {
			return nil, err
		}
		if a.Status != "answered" {
			return out, nil // owed then asks a person for the price
		}
		for _, l := range lines {
			n := 0
			for _, o := range lines {
				if o.Code == l.Code {
					n++
				}
			}
			for _, r := range a.Result.Lines {
				if r.HCPCS == l.Code && r.Fee != nil && n == 1 {
					out[l.LineID] = *r.Fee
				}
			}
		}
		return out, nil
	}, nil
}

// Read reads one of the files. Unknown fields are allowed only where lax is set.
func Read(r io.Reader, v any, lax bool) error {
	d := json.NewDecoder(r)
	if !lax {
		d.DisallowUnknownFields()
	}
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("there is something after the JSON")
	}
	return nil
}

// Say writes what was left out, in words.
func (l LeftOut) Say() []string {
	var out []string
	for k, n := range l {
		out = append(out, fmt.Sprintf("%d: %s", n, k))
	}
	slices.SortFunc(out, func(a, b string) int { return strings.Compare(a[strings.Index(a, ":"):], b[strings.Index(b, ":"):]) })
	return out
}
