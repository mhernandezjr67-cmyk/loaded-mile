package learning

import (
	"fmt"
	"sort"
)

// The four places money gets lost. A trip appears under one of them only, so totals never count it twice.
const (
	Unbilled        = "unbilled_trip"
	MissedDeadline  = "missed_deadline"
	Underpaid       = "underpayment"
	UnworkedDenials = "unworked_denial"
)

const (
	billWithinDays = 3   // days after the chart is done before a trip counts as unbilled
	workWithinDays = 7   // days after a denial before it counts as unworked
	smallGapCents  = 100 // a payment gap this small is rounding
)

// LostItem is one trip that is losing money.
type LostItem struct {
	Kind        string  `json:"kind"`
	AgencyID    string  `json:"agency_id"`
	TripID      string  `json:"trip_id"`
	ClaimID     string  `json:"claim_id"`
	PayerID     string  `json:"payer_id"`
	AmountCents int64   `json:"amount_cents"`
	Estimated   bool    `json:"amount_is_estimate"`
	Collectible bool    `json:"still_collectible"`
	DueOn       *string `json:"due_on"`
	// Share is how much of the money came back when denials like this were worked. Null for anything else, or with too little history.
	Share *float64 `json:"share_that_usually_comes_back"`
	What  string   `json:"what"`
	Do    string   `json:"do"`
}

// LostAgency totals one agency.
type LostAgency struct {
	AgencyID         string           `json:"agency_id"`
	CollectibleCents int64            `json:"still_collectible_cents"`
	LikelyLostCents  int64            `json:"likely_lost_cents"`
	ByKind           map[string]int64 `json:"cents_by_kind"`
	CountByKind      map[string]int   `json:"count_by_kind"`
	Items            []LostItem       `json:"items"`
}

// LostMoney is the file the finder writes.
type LostMoney struct {
	AsOf         string       `json:"as_of"`
	Note         string       `json:"note"`
	NotChecked   int          `json:"paid_claims_without_expected_amount"`
	WithoutValue int          `json:"items_without_an_amount"`
	Agencies     []LostAgency `json:"agencies"`
}

// FindLost looks through every trip for money that never came in.
func FindLost(b *Book) LostMoney {
	out := LostMoney{AsOf: b.AsOf, Note: "Amounts are what the payer should allow, including the patient's share. They are not guaranteed."}
	value := b.values()
	disputed := map[string]bool{}
	for _, d := range b.Decisions {
		if d.Topic == "underpayment" && d.UndoneOn == nil {
			disputed[d.TripID] = true
		}
	}
	back := b.recoveries(value)
	at := map[string]int{}
	for _, a := range b.Agencies {
		at[a.AgencyID] = len(out.Agencies)
		out.Agencies = append(out.Agencies, LostAgency{AgencyID: a.AgencyID, ByKind: map[string]int64{Unbilled: 0, MissedDeadline: 0, Underpaid: 0, UnworkedDenials: 0},
			CountByKind: map[string]int{Unbilled: 0, MissedDeadline: 0, Underpaid: 0, UnworkedDenials: 0}, Items: []LostItem{}})
	}
	for i := range b.Trips {
		t := &b.Trips[i]
		it, unchecked := b.lostOn(t, value, back, disputed[t.TripID])
		if unchecked {
			out.NotChecked++
		}
		if it == nil {
			continue
		}
		if it.AmountCents == 0 {
			out.WithoutValue++
		}
		a := &out.Agencies[at[t.AgencyID]]
		a.Items = append(a.Items, *it)
		a.ByKind[it.Kind] += it.AmountCents
		a.CountByKind[it.Kind]++
		if it.Collectible {
			a.CollectibleCents += it.AmountCents
		} else {
			a.LikelyLostCents += it.AmountCents
		}
	}
	for i := range out.Agencies {
		l := out.Agencies[i].Items
		sort.SliceStable(l, func(x, y int) bool {
			if l[x].Collectible != l[y].Collectible {
				return l[x].Collectible
			}
			return l[x].AmountCents > l[y].AmountCents
		})
	}
	return out
}

// lostOn looks at one trip. unchecked is true when a paid claim had no expected amount to compare with.
func (b *Book) lostOn(t *Trip, value func(*Trip, *Claim) (int64, bool), back func(*Denial) (float64, bool), disputed bool) (it *LostItem, unchecked bool) {
	if t.NotBillableReason != "" {
		return nil, false
	}
	// The claim that counts is the newest one nobody has replaced.
	var c *Claim
	for _, x := range b.byTrip[t.TripID] {
		if !b.redone[x.ClaimID] && (c == nil || x.CreatedOn > c.CreatedOn || (x.CreatedOn == c.CreatedOn && x.ClaimID > c.ClaimID)) {
			c = x
		}
	}
	payer := b.payers[t.PayerID]
	if c != nil {
		payer = b.payers[c.PayerID]
	}
	if payer.Kind == "self_pay" {
		return nil, false
	}
	cents, est := value(t, c)
	item := func(kind string, amount int64, collect bool, due *string, what, do string) *LostItem {
		x := &LostItem{Kind: kind, AgencyID: t.AgencyID, TripID: t.TripID, PayerID: payer.PayerID, AmountCents: amount, Estimated: est, Collectible: collect, DueOn: due, What: what, Do: do}
		if c != nil {
			x.ClaimID = c.ClaimID
		}
		return x
	}
	limit := func(from string, days int) *string {
		if days == 0 {
			return nil
		}
		s := AddDays(from, days)
		return &s
	}
	paper := "No claim was ever made"
	if c != nil {
		paper = "The claim was made but never sent"
	}
	if c == nil || c.SentOn == nil {
		// A replacement that was never sent still depends on the denial it answers, but the filing limit is the date we can be sure of.
		due := limit(t.ServiceDate, payer.FilingLimitDays)
		if due != nil && *due < b.AsOf {
			return item(MissedDeadline, cents, false, due, fmt.Sprintf("%s, and the limit for %s passed on %s.", paper, payer.Name, *due),
				"Look for proof of an earlier filing or an exception in the payer's rules. Do not move it to the patient."), false
		}
		if t.ChartDoneOn == nil {
			if Days(t.ServiceDate, b.AsOf) <= billWithinDays {
				return nil, false
			}
			return item(Unbilled, cents, true, due, fmt.Sprintf("The chart is still open %s after the trip.", count(Days(t.ServiceDate, b.AsOf), "day")), "Ask the crew to finish the chart."), false
		}
		if wait := Days(*t.ChartDoneOn, b.AsOf); wait > billWithinDays {
			return item(Unbilled, cents, true, due, fmt.Sprintf("%s. The chart was done %s ago.", paper, count(wait, "day")), "Find out what is holding it, fix that and send it."), false
		}
		return nil, false
	}
	var allowed, paid, patient, seq int64
	pays := b.paid[c.ClaimID]
	for _, p := range pays {
		allowed, paid, patient, seq = allowed+p.AllowedCents, paid+p.PaidCents, patient+p.PatientCents, seq+p.SequestrationCents
	}
	var open *Denial
	for _, d := range b.denied[c.ClaimID] {
		later := len(pays) > 0 && pays[len(pays)-1].PaidOn > d.DeniedOn && allowed > 0
		if d.WorkedOn == nil && !later {
			open = d
		}
	}
	if open != nil {
		amount := cents - allowed
		if amount <= 0 {
			return nil, false
		}
		r, wait, due := reasonOf(open.ReasonCode), Days(open.DeniedOn, b.AsOf), limit(open.DeniedOn, payer.AppealLimitDays)
		what := fmt.Sprintf("Denied %s ago (%s: %s) and nobody has worked it", count(wait, "day"), open.ReasonCode, r.Words)
		if due != nil && *due < b.AsOf {
			return item(MissedDeadline, amount, false, due, what+fmt.Sprintf(". The time to appeal ran out on %s.", *due), "Check whether the payer takes late appeals for good cause."), false
		}
		if wait <= workWithinDays {
			return nil, false
		}
		x := item(UnworkedDenials, amount, true, due, what+".", "Work it: correct and resend, or appeal.")
		if s, ok := back(open); ok {
			x.Share = &s
		}
		return x, false
	}
	if allowed <= 0 || disputed {
		return nil, false
	}
	if est { // comparing a payment with a guess would invent underpayments
		return nil, true
	}
	if gap := cents - allowed; gap > smallGapCents {
		return item(Underpaid, gap, true, limit(pays[len(pays)-1].PaidOn, payer.AppealLimitDays), fmt.Sprintf("%s allowed %s. The expected price is %s.", payer.Name, dollars(allowed), dollars(cents)),
			"Check the price and the miles. If the expected price is right, dispute the difference."), false
	}
	if gap := allowed - patient - seq - paid; gap > smallGapCents {
		return item(Underpaid, gap, true, limit(pays[len(pays)-1].PaidOn, payer.AppealLimitDays), fmt.Sprintf("%s allowed %s but paid %s less than that leaves after the patient's share.", payer.Name, dollars(allowed), dollars(gap)),
			"Ask the payer where the rest went."), false
	}
	return nil, false
}
