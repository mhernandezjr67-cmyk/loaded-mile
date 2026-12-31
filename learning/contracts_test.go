package learning_test

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	. "loadedmile/learning"
)

// The made-up prices behind the sample, in cents, so the answer is known.
var medicarePrice = map[string]int64{"A0428": 28000, "A0429": 45000, "A0426": 34000, "A0427": 54000}

func TestContractsAgainstMedicare(t *testing.T) {
	inside, all := 0, 0
	for s := uint64(1); s <= 5; s++ {
		b, _ := book(t, s, 9000)
		claims, trips := map[string]Claim{}, map[string]Trip{}
		for _, c := range b.Claims {
			claims[c.ClaimID] = c
		}
		for _, x := range b.Trips {
			trips[x.TripID] = x
		}
		for _, x := range CompareContracts(b) {
			// The true ratio, from the prices the payments were made with.
			got, want := map[string]float64{}, map[string]float64{}
			denied := map[string]bool{}
			for _, d := range b.Denials {
				denied[d.ClaimID] = true
			}
			for _, p := range b.Payments {
				if p.AgencyID == x.AgencyID && p.PaidOn >= x.From && !denied[p.ClaimID] {
					tr := trips[p.TripID]
					got[claims[p.ClaimID].PayerID] += float64(p.AllowedCents)
					want[claims[p.ClaimID].PayerID] += float64(medicarePrice[tr.BaseCode]) + 90*float64(tr.MilesTenths)
				}
			}
			for _, c := range x.Payers {
				if c.Kind == "medicare" || c.OfMedicare == nil {
					continue
				}
				truth := got[c.PayerID] / want[c.PayerID]
				if math.Abs(*c.OfMedicare-truth) > 0.02 {
					t.Errorf("year %d, %s, %s: %.3f, truly %.3f", s, x.AgencyID, c.PayerID, *c.OfMedicare, truth)
				}
				if all++; *c.Low <= truth && truth <= *c.High {
					inside++
				}
			}
		}
	}
	if t.Logf("%d of %d true ratios inside the range", inside, all); all < 40 || inside*100 < all*95 {
		t.Errorf("only %d of %d true ratios are inside the range", inside, all)
	}
}

func TestAPriceUnderWhatThePayerAllows(t *testing.T) {
	b, _ := book(t, 2, 6000)
	for _, x := range CompareContracts(b) {
		if len(x.Prices) != 0 {
			t.Fatalf("%s: %+v", x.AgencyID, x.Prices)
		}
	}
	c := *b
	c.Claims, c.Payments = append([]Claim{}, b.Claims...), append([]Payment{}, b.Payments...)
	code := map[string]string{}
	for _, x := range b.Trips {
		code[x.TripID] = x.BaseCode
	}
	low, lost, trips := map[string]int64{}, map[string]int64{}, map[string]int{}
	denied := map[string]bool{}
	for _, d := range b.Denials {
		denied[d.ClaimID] = true
	}
	for i := range c.Claims {
		if x := &c.Claims[i]; code[x.TripID] == "A0429" && x.ExpectedAllowedCents != nil {
			x.ChargeCents = *x.ExpectedAllowedCents - 7000 // the price list is $70 short
			low[x.ClaimID] = x.ChargeCents
		}
	}
	for i := range c.Payments {
		if x := &c.Payments[i]; low[x.ClaimID] > 0 {
			x.AllowedCents = low[x.ClaimID]
			x.PatientCents, x.SequestrationCents, x.PaidCents = 0, 0, x.AllowedCents
			if x.PaidOn >= AddDays(b.AsOf, -364) && !denied[x.ClaimID] {
				lost[x.AgencyID] += 7000
				trips[x.AgencyID]++
			}
		}
	}
	if err := c.Prepare(); err != nil {
		t.Fatal(err)
	}
	for _, x := range CompareContracts(&c) {
		if len(x.Prices) != 1 || x.Prices[0].Code != "A0429" || x.Prices[0].LostCents != lost[x.AgencyID] || x.Prices[0].Trips != trips[x.AgencyID] {
			t.Errorf("%s: %+v, really %d cents on %d trips", x.AgencyID, x.Prices, lost[x.AgencyID], trips[x.AgencyID])
		}
		if !strings.Contains(x.Markdown(), "Prices set too low") {
			t.Error("the page does not say so")
		}
	}
}

func TestContractsStayInsideOneAgency(t *testing.T) {
	b, _ := book(t, 4, 5000)
	c := *b
	c.Payments = nil
	for _, x := range b.Payments {
		if x.AgencyID != b.Agencies[0].AgencyID {
			x.AllowedCents, x.PaidCents = x.AllowedCents*2, x.PaidCents*2
		}
		c.Payments = append(c.Payments, x)
	}
	one, _ := json.Marshal(CompareContracts(b)[0])
	if err := c.Prepare(); err != nil {
		t.Fatal(err)
	}
	if two, _ := json.Marshal(CompareContracts(&c)[0]); string(one) != string(two) {
		t.Error("another agency's contract changed this agency's page")
	}
	// Too little to go on is said, not guessed.
	few, _ := book(t, 1, 120)
	for _, x := range CompareContracts(few) {
		for _, p := range x.Payers {
			if p.OfMedicare != nil && p.Compared < 20 {
				t.Errorf("a ratio from %d payments", p.Compared)
			}
		}
	}
}
