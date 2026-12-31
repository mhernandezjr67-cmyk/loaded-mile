package plan

import (
	"fmt"
	"math/big"
	"slices"
)

// Trip is what has to be known about a ride to say what a membership takes off it.
type Trip struct {
	TripID      string `json:"trip_id"`
	ClaimID     string `json:"claim_id,omitempty"`
	PatientName string `json:"patient_name"`
	PatientDOB  string `json:"patient_dob"`
	TripDate    string `json:"trip_date"`
	Emergency   bool   `json:"emergency"`
	// Payer is who insures the patient: medicare, medicaid, other or none.
	Payer string `json:"payer"`
	// Decided is true when every insurer has answered, so that what is left is final.
	Decided bool `json:"insurance_decided"`
	// Need is yes, no or unknown: whether the ride was medically necessary.
	Need string `json:"medically_necessary"`
	// What is left for the patient, in parts.
	DeductibleCents  int64 `json:"deductible_cents"`
	CoinsuranceCents int64 `json:"coinsurance_cents"`
	CopayCents       int64 `json:"copay_cents"`
	NotCoveredCents  int64 `json:"not_covered_cents"` // what no insurance pays, such as extra miles
	ChargeCents      int64 `json:"charge_cents"`      // the whole bill, for a member nobody insures
}

// Answer is what a membership does for a trip.
type Answer struct {
	Outcome      string `json:"outcome"` // waive, bill, wait or person
	Code         string `json:"code"`
	WaiveCents   int64  `json:"waive_cents"`
	OweCents     int64  `json:"owe_cents"`
	MembershipID string `json:"membership_id,omitempty"`
	PersonID     string `json:"person_id,omitempty"`
	PeriodID     string `json:"period_id,omitempty"`
	Medicare     bool   `json:"medicare,omitempty"`
	Why          string `json:"why"`
}

// Held is a membership with the money that came for it.
type Held struct {
	Membership
	Paid []Paid `json:"paid"`
}

// PaidBy is what had come by a day, that day not counted.
func (h *Held) PaidBy(day string) (sum int64) {
	for _, p := range h.Paid {
		if p.On < day {
			sum += p.Cents
		}
	}
	return sum
}

// Sum is everything that came, less what went back.
func (h *Held) Sum() (sum int64) {
	for _, p := range h.Paid {
		sum += p.Cents
	}
	return sum
}

// Check holds a trip to what Decide relies on.
func (t *Trip) Check() error {
	if err := first(text("trip_id", t.TripID, 100, true), text("claim_id", t.ClaimID, 100, false), text("patient_name", t.PatientName, 200, true), day("patient_dob", t.PatientDOB, false), day("trip_date", t.TripDate, true)); err != nil {
		return err
	}
	if !slices.Contains([]string{"medicare", "medicaid", "other", "none"}, t.Payer) {
		return refuse("payer must be medicare, medicaid, other or none")
	}
	if !slices.Contains([]string{"yes", "no", "unknown"}, t.Need) {
		return refuse("medically_necessary must be yes, no or unknown")
	}
	for _, c := range []int64{t.DeductibleCents, t.CoinsuranceCents, t.CopayCents, t.NotCoveredCents, t.ChargeCents} {
		if c < 0 || c > most {
			return refuse("amounts must be whole cents, zero or more")
		}
	}
	return nil
}

// Decide says what the patient owes. maybe are the memberships with a person of that
// name; used is how many trips the person had taken off before in the same period.
func (p *Program) Decide(t *Trip, maybe []Held, used func(personID string) int) Answer {
	share := t.DeductibleCents + t.CoinsuranceCents + t.CopayCents
	all := share + t.NotCoveredCents
	if t.Payer == "none" {
		all = t.ChargeCents
	}
	bill := func(code, f string, a ...any) Answer {
		return Answer{Outcome: "bill", Code: code, OweCents: all, Why: fmt.Sprintf(f, a...)}
	}
	person := func(code, f string, a ...any) Answer {
		return Answer{Outcome: "person", Code: code, OweCents: all, Why: fmt.Sprintf(f, a...)}
	}
	if len(maybe) == 0 {
		return bill("not_a_member", "Nobody with this name is a member.")
	}
	if t.Payer == "medicaid" {
		return person("medicaid", "The patient has Medicaid and is in a membership. Medicaid's payment is payment in full, and people with Medicaid may not be members. End the membership for them and give the fee back.")
	}
	// The best one: running on the day, then the latest.
	type hit struct {
		h *Held
		q *Person
	}
	var on, off []hit
	same := false
	for i := range maybe {
		h := &maybe[i]
		for j := range h.People {
			q := &h.People[j]
			if t.PatientDOB == "" {
				if k, l := Key(q.Name, ""), Key(t.PatientName, ""); k == l {
					same = true
				}
				continue
			}
			if Key(q.Name, q.DOB) != Key(t.PatientName, t.PatientDOB) {
				if Key(q.Name, "") == Key(t.PatientName, "") {
					same = true
				}
				continue
			}
			last := h.CoverTo
			if h.EndedOn != "" {
				last = min(last, h.EndedOn)
			}
			if q.LeftOn != "" {
				last = min(last, q.LeftOn)
			}
			if t.TripDate >= h.CoverFrom && t.TripDate <= last {
				on = append(on, hit{h, q})
			} else {
				off = append(off, hit{h, q})
			}
		}
	}
	if len(on) == 0 {
		if len(off) > 0 {
			x := off[len(off)-1]
			a := bill("not_that_day", "The membership ran from %s to %s, and the ride was on %s.", x.h.CoverFrom, or(x.h.EndedOn, x.h.CoverTo), t.TripDate)
			a.MembershipID, a.PersonID = x.h.MembershipID, x.q.PersonID
			return a
		}
		if same {
			return person("birth_date", "A member has the same name. The birth date is missing or another one. Check whether it is the same person.")
		}
		return bill("not_a_member", "Nobody with this name is a member.")
	}
	x := on[0]
	for _, y := range on {
		if y.h.PaidBy(t.TripDate) >= y.h.FeeCents { // of two, take one that was paid
			x = y
			break
		}
	}
	fill := func(a Answer) Answer {
		a.MembershipID, a.PersonID, a.PeriodID, a.Medicare = x.h.MembershipID, x.q.PersonID, x.h.PeriodID, t.Payer == "medicare" || x.q.Medicare
		return a
	}
	if x.h.PaidBy(t.TripDate) < x.h.FeeCents {
		return fill(bill("fee_not_paid", "The fee had not been paid in full before the day of the ride."))
	}
	if t.Emergency && !p.Terms.Emergency || !t.Emergency && !p.Terms.NonEmergency {
		return fill(bill("kind_not_covered", "The membership does not cover this kind of ride."))
	}
	if t.Payer != "none" && !t.Decided {
		return fill(Answer{Outcome: "wait", Code: "insurance_first", OweCents: all, Why: "The insurance comes first. Ask again when every insurer has answered; do not bill the member meanwhile."})
	}
	switch t.Need {
	case "no":
		return fill(bill("not_needed", "The ride was not medically necessary, and the membership covers only rides that were."))
	case "unknown":
		return fill(person("need_unknown", "Nobody has said whether the ride was medically necessary. The membership covers only rides that were."))
	}
	if n := p.Terms.TripsPerYear; n > 0 && used(x.q.PersonID) >= n {
		return fill(bill("trips_used", "The membership covers %d rides a year for each person, and they are used.", n))
	}
	if t.Payer == "none" {
		off := new(big.Int).Mul(big.NewInt(t.ChargeCents), big.NewInt(int64(p.Terms.UninsuredOff)))
		w := off.Div(off, big.NewInt(100)).Int64()
		if w == 0 {
			return fill(bill("not_insured", "Nobody insures the patient, and the membership takes nothing off then."))
		}
		return fill(Answer{Outcome: "waive", Code: "uninsured", WaiveCents: w, OweCents: t.ChargeCents - w, Why: fmt.Sprintf("Nobody insures the patient. The membership takes %d percent off the bill.", p.Terms.UninsuredOff)})
	}
	a := Answer{Outcome: "waive", Code: "share", WaiveCents: share, OweCents: t.NotCoveredCents, Why: "The fee stands in the place of the deductible, the coinsurance and the copay."}
	switch {
	case share == 0 && t.NotCoveredCents == 0:
		a.Code, a.Why = "nothing_left", "The insurance left nothing for the patient."
	case t.NotCoveredCents > 0:
		a.Why += " What the insurance does not cover at all is still owed."
	}
	return fill(a)
}

// Use is a trip on which a membership took something off.
type Use struct {
	TripDate   string
	WaiveCents int64
	Medicare   bool
	Insured    bool
}

// Test is the federal question: do the fees, taken together, come near what the
// members would have paid in deductibles, coinsurance and copays?
type Test struct {
	PeriodID     string `json:"period_id"`
	Who          string `json:"who"` // everybody, or medicare
	Memberships  int    `json:"memberships"`
	FeesCents    int64  `json:"fees_cents"`
	WaivedCents  int64  `json:"waived_cents"`      // so far
	CountedTo    string `json:"counted_to"`        // rides after this day are too fresh to be decided
	ExpectCents  int64  `json:"expected_cents"`    // for the whole period, at the pace so far
	FeesPer100   int64  `json:"fees_for_each_100"` // fees for each 100 expected; 0 when nothing can be expected yet
	FairFeeCents int64  `json:"fair_fee_cents"`    // the expected share for each membership
	State        string `json:"state"`             // too_early, below or covered
	Text         string `json:"text"`
	Source       string `json:"source"`
}

// Tests works the federal test out for a period, for all members and for those with
// Medicare. uses are the trips waived in the period.
func Tests(x *Period, held []Held, uses []Use, today string, lag int) []Test {
	to := min(x.CoverTo, Add(today, -lag))
	out := []Test{}
	for _, who := range []string{"everybody", "medicare"} {
		t := Test{PeriodID: x.PeriodID, Who: who, CountedTo: to, State: "too_early", Source: federal}
		soFar, whole := int64(0), int64(0) // person-days
		for i := range held {
			h := &held[i]
			people, theirs := int64(0), int64(0)
			for _, q := range h.People {
				people++
				if who == "everybody" || q.Medicare {
					theirs++
					last := h.CoverTo
					for _, e := range []string{h.EndedOn, q.LeftOn} {
						if e != "" {
							last = min(last, e)
						}
					}
					if last >= h.CoverFrom {
						whole += int64(Days(h.CoverFrom, last))
						if to >= h.CoverFrom {
							soFar += int64(Days(h.CoverFrom, min(to, last)))
						}
					}
				}
			}
			if theirs == 0 {
				continue
			}
			t.Memberships++
			t.FeesCents += h.Sum() * theirs / people // a household's fee is split evenly between its people
		}
		counted := int64(0)
		for _, u := range uses {
			if !u.Insured || who == "medicare" && !u.Medicare {
				continue
			}
			t.WaivedCents += u.WaiveCents
			if u.TripDate <= to {
				counted += u.WaiveCents
			}
		}
		switch {
		case t.Memberships == 0:
			t.Text = "Nobody of these has a membership in this period."
		case soFar*4 < whole || counted == 0:
			t.Text = "Too little of the year has passed to tell."
		default:
			n := new(big.Int).Mul(big.NewInt(counted), big.NewInt(whole))
			t.ExpectCents = n.Div(n, big.NewInt(soFar)).Int64()
			t.FairFeeCents = t.ExpectCents / int64(t.Memberships)
			t.FeesPer100 = t.FeesCents * 100 / max(1, t.ExpectCents)
			if t.State = "covered"; t.FeesCents < t.ExpectCents {
				t.State = "below"
				t.Text = fmt.Sprintf("The fees bring in %s, and the members would have paid about %s. Fees below that can look like a hidden waiver of what Medicare patients must pay. Talk to a health care lawyer, and raise the fee for the next period to about %s.", Dollars(t.FeesCents), Dollars(t.ExpectCents), Dollars(t.FairFeeCents))
			} else {
				t.Text = fmt.Sprintf("The fees bring in %s, and the members would have paid about %s.", Dollars(t.FeesCents), Dollars(t.ExpectCents))
			}
		}
		out = append(out, t)
	}
	return out
}
