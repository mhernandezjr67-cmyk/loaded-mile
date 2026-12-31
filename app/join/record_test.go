package join

import (
	"testing"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
)

func TestApprovedInDispatch(t *testing.T) {
	b := &parts.Booking{PayerName: ptr("Harbor Plan"), AuthNumber: ptr("A-77"), AuthFrom: ptr("2026-03-01"), AuthTo: ptr("2026-04-30")}
	plan, state := engine.Payer{Name: "Harbor Plan", Kind: engine.Commercial}, engine.Payer{Name: "Texas Medicaid", Kind: engine.TexasMedicaid}

	x := &engine.Trip{Payers: []engine.Payer{state, plan}}
	approvedInDispatch(x, b)
	if len(x.Authorizations) != 1 || x.Authorizations[0] != (engine.Authorization{Kind: "plan", Number: "A-77", Decision: "approved", ValidFrom: "2026-03-01", ValidTo: "2026-04-30"}) {
		t.Errorf("the approval did not come over as it is: %+v", x.Authorizations)
	}
	approvedInDispatch(x, b)
	if len(x.Authorizations) != 1 {
		t.Error("an approval the coverage check showed was doubled")
	}
	for _, none := range []*parts.Booking{nil, {PayerName: ptr("Harbor Plan")}, {AuthNumber: ptr("A-77")}, {PayerName: ptr("Another Plan"), AuthNumber: ptr("A-77")}} {
		x := &engine.Trip{Payers: []engine.Payer{state, plan}}
		if approvedInDispatch(x, none); len(x.Authorizations) != 0 {
			t.Errorf("%+v gave %+v", none, x.Authorizations)
		}
	}
}
