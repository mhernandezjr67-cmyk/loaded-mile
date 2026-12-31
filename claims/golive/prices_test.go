package golive

import (
	"strings"
	"testing"

	"loadedmile/claims/engine"
	"loadedmile/claims/sample"
)

func TestLowPrices(t *testing.T) {
	a := sample.Batch().Agencies[0]
	if l := lowPrices(&a); len(l) != 0 {
		t.Errorf("%+v", l)
	}
	a.PricesCents = map[string]int64{"A0425": 1200, "A0428": 25000, "A0427": 165000, "A0433": 106251}
	l := lowPrices(&a)
	if len(l) != 1 || !strings.Contains(l[0].What, "A0425 at $12.00, where Medicare pays up to $14.49") || !strings.Contains(l[0].What, "A0428 at $250.00, where Medicare pays $280.01 to $386.37") || strings.Contains(l[0].What, "A0433") {
		t.Errorf("%+v", l)
	}
	a.Address.State = "OK"
	if l := lowPrices(&a); l != nil {
		t.Errorf("%+v", l)
	}
	b := sample.Batch() // dollars in place of cents
	for c := range b.Agencies[0].PricesCents {
		b.Agencies[0].PricesCents[c] /= 100
	}
	for _, r := range b.Check().Results {
		if r.Status == engine.Ready {
			t.Errorf("trip %s goes out for %d cents", r.TripID, r.Claim.TotalCents)
		}
	}
}
