package parts

import (
	"strings"
	"testing"

	"loadedmile/claims/engine"
)

func TestSetupDoubts(t *testing.T) {
	yes := true
	tx := engine.Agency{Address: engine.Address{State: "TX"}}
	s := &Setup{Agencies: []Agency{
		{AgencyID: "A", Billing: tx, Payers: []Payer{{PayerID: "STAR", Kind: engine.OtherMedicaid}, {PayerID: "KNOWN", Kind: engine.OtherMedicaid, TexasPlan: &yes}, {PayerID: "MCD", Kind: engine.TexasMedicaid}}},
		{AgencyID: "B", Billing: engine.Agency{Address: engine.Address{State: "OK"}}, Payers: []Payer{{PayerID: "SOONER", Kind: engine.OtherMedicaid}}},
	}}
	if d := s.Doubts(); len(d) != 1 || !strings.Contains(d[0], "STAR") {
		t.Errorf("%q", d)
	}
}
