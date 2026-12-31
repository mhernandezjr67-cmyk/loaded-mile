package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"loadedmile/demo/payments"
	"loadedmile/world"
)

// owedScore holds what the owed part says private plans still owe against what
// the world's plans did.
type owedScore struct {
	Asked    int     `json:"trips_judged"`
	Short    int     `json:"trips_a_plan_paid_too_little_for"`
	Found    int     `json:"of_those_found"`
	False    int     `json:"said_a_plan_owes_and_it_does_not"`
	Cents    int64   `json:"missing_cents"`
	Late     int     `json:"trips_paid_late"`
	LateHit  int     `json:"of_those_the_right_penalty"`
	Lawyer   int     `json:"penalties_it_leaves_to_a_lawyer_with_the_right_sum"`
	LateNot  int     `json:"penalty_and_the_plan_paid_in_time"`
	Fine     int64   `json:"penalties_by_our_count_cents"`
	FineSaid int64   `json:"penalties_it_counts_cents"`
	Astray   int     `json:"trips_whose_payment_file_went_astray"`
	NoPaper  int     `json:"trips_with_no_receipt_from_the_plan"`
	Person   int     `json:"left_to_a_person"`
	Why      []Count `json:"left_to_a_person_for"`
	Mistakes []Count `json:"mistakes"`
}

// planShot is what the payments part knew about private plans on one day.
type planShot struct {
	in   payments.Input
	post []payments.Posting
	paid map[string]map[string]int64 // trip: what the plan had sent by then, by day
}

func (o *office) shoot() *planShot {
	s := &planShot{in: *o.pay, paid: map[string]map[string]int64{}}
	s.in.AsOf, s.in.Claims, s.in.Trips, s.in.PaymentFiles, s.in.Deposits, s.in.Patients, s.in.PatientPayments = o.day, nil, nil, nil, nil, nil, nil
	private, mine := map[string]bool{}, map[string]bool{}
	for _, p := range o.w.Payers {
		private[p.PayerID] = p.Kind == "commercial"
	}
	trips := map[string]bool{}
	for _, c := range o.pay.Claims {
		if len(c.Coverages) > 0 && private[c.Coverages[0].PayerID] {
			s.in.Claims, mine[c.ClaimID] = append(s.in.Claims, c), true
			for _, l := range c.Lines {
				trips[l.TripID] = true
			}
		}
	}
	for _, t := range o.pay.Trips {
		if trips[t.TripID] {
			t.Documents = append([]payments.Document{}, t.Documents...)
			s.in.Trips = append(s.in.Trips, t)
			if f := o.byID[t.TripID]; f != nil {
				s.paid[t.TripID] = o.h.PaidBy(f.t, f.t.Covers[0].Payer.PayerID)
			}
		}
	}
	for _, p := range o.last.State.Postings {
		if mine[p.ClaimID] {
			s.post = append(s.post, p)
		}
	}
	return s
}

// lawful asks the owed part's own program about every trip that went to a
// private plan first, as the books stood in October and at the end.
func lawful(ctx context.Context, repo, work string, offices []*office) (*owedScore, error) {
	dir := filepath.Join(work, "owed")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	bin := filepath.Join(dir, "owed-program")
	if out, err := command(filepath.Join(repo, "owed"), nil, "go", "build", "-o", bin, "./cmd/owed"); err != nil {
		return nil, fmt.Errorf("the owed part does not build: %s", lastLines(out, 3))
	}
	kinds := []string{"texas_ppo", "texas_hmo"}
	plans := []world.M{}
	for _, p := range offices[0].w.Payers {
		if p.Kind == "commercial" {
			plans = append(plans, world.M{"payer_id": p.PayerID, "plan_kind": kinds[len(plans)%2], "network": "in"})
		}
	}
	at := func(n string) string { return filepath.Join(dir, n+".json") }
	plansAt := at("plans")
	if err := save(plansAt, world.M{"plans": plans}); err != nil {
		return nil, err
	}
	r, why, bad := &owedScore{}, newList(), newList()
	for _, o := range offices {
		for _, s := range []*planShot{o.october, o.shoot()} {
			if s == nil {
				continue
			}
			at := func(n string) string { return at(o.id + "-" + s.in.AsOf + "-" + n) }
			if err := save(at("in"), s.in); err != nil {
				return nil, err
			}
			if err := save(at("out"), world.M{"state": world.M{"postings": s.post}}); err != nil {
				return nil, err
			}
			out, err := commandContext(ctx, filepath.Join(repo, "owed"), nil, bin, "books", "-input", at("in"), "-output", at("out"), "-plans", plansAt)
			if err != nil {
				return nil, fmt.Errorf("owed books: %s", lastLines(out, 2))
			}
			if err := os.WriteFile(at("answer"), []byte(out), 0o600); err != nil {
				return nil, err
			}
			if err := o.weigh(r, s, []byte(out), why, bad); err != nil {
				return nil, err
			}
		}
	}
	r.Why, r.Mistakes = why.list(), bad.list()
	return r, nil
}

func (o *office) weigh(r *owedScore, s *planShot, out []byte, why, bad moveList) error {
	var a struct {
		Results []struct {
			Trip    string   `json:"trip_id"`
			Payer   string   `json:"payer_id"`
			Lawful  int64    `json:"lawful_cents"`
			Claim   string   `json:"claim_id"`
			Result  string   `json:"result"`
			Short   int64    `json:"short_cents"`
			Late    int      `json:"days_late"`
			Why     []string `json:"why"`
			Penalty *struct {
				Cents int64 `json:"cents"`
			} `json:"penalty"`
			Ask []struct {
				Code string `json:"code"`
			} `json:"ask"`
		} `json:"results"`
		Not []struct {
			Claim string `json:"claim_id"`
			Error string `json:"error"`
		} `json:"not_judged"`
	}
	if err := json.Unmarshal(out, &a); err != nil {
		return err
	}
	booked := map[string]int64{}
	for _, p := range s.post {
		booked[p.TripID] += p.PaidCents
	}
	for _, x := range a.Not {
		bad.add("not judged: "+x.Error, x.Claim)
	}
	for _, x := range a.Results {
		f := o.byID[x.Trip]
		if f == nil || !f.t.Key.Payable {
			continue
		}
		r.Asked++
		plan := f.t.Covers[0].Payer
		due, got, first := int64(0), int64(0), ""
		for _, d := range f.t.Key.Due {
			if d.PayerID == plan.PayerID {
				due += d.Cents
			}
		}
		if x.Payer != plan.PayerID { // the office first billed a plan that had ended
			continue
		}
		days := s.paid[x.Trip]
		received, known := o.h.First[x.Trip+"|"+plan.PayerID], false
		for _, t := range s.in.Trips {
			for _, d := range t.Documents {
				known = known || t.TripID == x.Trip && d.Kind == "filing_acceptance" && d.PayerID == plan.PayerID
			}
		}
		if received == "" { // it never got the claim
			if x.Short > 0 && x.Result == "owed" {
				bad.add("an underpayment of a claim the plan never got", x.Trip)
			}
			continue
		}
		by, road := world.AddDays(received, 30), false
		for day := range days {
			road = road || day > world.AddDays(s.in.AsOf, -14)
		}
		if road || received > world.AddDays(s.in.AsOf, -14) { // its last file may still be on the way to the office
			continue
		}
		// The penalty by our own count: each part of the plan's money, the first time
		// it paid that part. Money taken back and paid again was not late the first time.
		var charge, had, fine int64
		for _, l := range f.t.Billed() {
			charge += l.Charge
		}
		late := func(cents int64, day string) {
			n := world.DaysBetween(by, day)
			if n > 0 && cents > 0 && x.Lawful > 0 {
				p := max(0, charge-x.Lawful) * cents / x.Lawful
				if n <= 45 {
					p /= 2
				}
				fine += p
			}
		}
		for _, day := range sortedKeys(days) {
			if days[day] > 0 && first == "" {
				first = day
			}
			if got += days[day]; min(got, due) > had { // a payment sent twice is late only once
				late(min(got, due)-had, day)
				had = min(got, due)
			}
		}
		if booked[x.Trip] != got { // a file went astray, so the books cannot know
			r.Astray++
			continue
		}
		where := fmt.Sprintf("%s on %s, %s: due %s, paid %v; says %s, short %s, %d days late", x.Trip, s.in.AsOf, plan.PayerID, dollars(due), days, x.Result, dollars(x.Short), x.Late)
		if len(x.Ask) > 0 {
			r.Person++
			for _, q := range x.Ask {
				why.add(q.Code, where)
			}
			continue
		}
		short := due - got
		if got <= 0 {
			switch {
			case due == 0 || x.Result == "denied" || x.Result == "waiting" || x.Result == "person" || x.Lawful == 0:
			case x.Result == "owed" && s.in.AsOf > by: // no answer, and its time is over
			default:
				bad.add("nothing was paid, and it says "+x.Result, where)
			}
			continue
		}
		switch {
		case short > 0:
			r.Short, r.Cents = r.Short+1, r.Cents+short
			if x.Short >= short { // it counts what the plan should allow, before the patient's share
				r.Found++
			} else {
				bad.add("another amount is missing than it says", where)
			}
		case x.Short > 0:
			r.False++
			bad.add("says money is missing, and all is paid", where)
		}
		if !known { // our office has no receipt, so it can not know the day
			r.NoPaper++
			continue
		}
		if short > 0 { // still growing, and it counts the patient's share of the missing part too
			continue
		}
		said := int64(0)
		if x.Penalty != nil {
			said = x.Penalty.Cents
		}
		r.Fine, r.FineSaid = r.Fine+fine, r.FineSaid+said
		where += fmt.Sprintf(", received %s; penalty %s, by our count %s", received, dollars(said), dollars(fine))
		if fine > 0 {
			r.Late++
		}
		switch d := said - fine; {
		case d <= 2 && d >= -2:
			if fine > 0 {
				r.LateHit++
			}
		case fine <= 2:
			r.LateNot++
			bad.add("a penalty, and the plan paid in time", where)
		case said == 0 && names(x.Why, fine): // refused in time and paid later: it names the sum and leaves the law to a lawyer
			r.Lawyer++
		case said == 0:
			bad.add("paid late, and no penalty is counted", where)
		case d > 0:
			bad.add("the penalty is too high", where)
		default:
			bad.add("the penalty is too low", where)
		}
	}
	return nil
}

// names says whether a sum is written there, give or take the rounding.
func names(why []string, cents int64) bool {
	for d := int64(-2); d <= 2; d++ {
		if strings.Contains(strings.Join(why, " "), dollars(cents+d)) {
			return true
		}
	}
	return false
}
