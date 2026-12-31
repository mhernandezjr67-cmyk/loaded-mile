package golive

import (
	"strings"
	"testing"

	"loadedmile/claims/engine"
	"loadedmile/claims/sample"
)

func TestMixedPayers(t *testing.T) {
	b := sample.Batch()
	if l := mixedPayers(b); len(l) != 0 {
		t.Errorf("%+v", l)
	}
	like := b.Trips[0]
	b.Trips = nil
	for _, p := range [][2]string{{"Pretend Health", "T0050"}, {"PRETEND  HEALTH.", " t0050"}, {"Bayou Mutual", "T0050"}, {"Pretend Health", "T0051"}, {"Pretend Health", "T0050"}, {"Lone Plan", "T0060"}, {"", "T0050"}, {"No Number", ""}} {
		x := like
		x.Payers = []engine.Payer{{Kind: engine.Commercial, Name: p[0], OfficeAllyID: p[1]}}
		b.Trips = append(b.Trips, x)
	}
	l := mixedPayers(b)
	if len(l) != 2 || !strings.Contains(l[0].What, "T0050 stands under more than one name: Pretend Health (3 trips), Bayou Mutual (1 trip).") || !strings.Contains(l[1].What, "Pretend Health stands under more than one payer number: T0050 (3 trips), T0051 (1 trip).") || l[0].Trips != 4 {
		t.Errorf("%+v", l)
	}
}
