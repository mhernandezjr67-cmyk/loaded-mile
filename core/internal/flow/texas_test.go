package flow_test

import (
	"testing"

	. "loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
)

func TestTexasMedicaidRules(t *testing.T) {
	w := setup(t, pretend.Faults{})
	home := obj{"street": "1 Example St", "city": "Pecan", "state": "TX", "zip": "75000"}
	hospital := obj{"kind": "hospital", "address": home}
	plan := obj{"kind": "other_medicaid", "name": "Example Star Plan", "member_id": "TEST-NOAUTH", "texas_medicaid_plan": true}
	moved := func(lacked string, payer obj) func(obj) {
		return func(o obj) {
			o["origin"], o["destination"], o["call"], o["payers"] = hospital, hospital, obj{"immediate_response": false}, []any{payer}
			o["service_first_hospital_lacked"] = lacked
		}
	}
	w.take("LACKED", "", moved("cardiac surgery", plan))
	w.take("PLANNED", "", moved("", plan))
	w.take("OTHER", "", moved("cardiac surgery", obj{"kind": "commercial", "name": "Example Health", "member_id": "TEST-NOAUTH"}))
	w.take("FAR", "", func(o obj) {
		o["nearest_appropriate"], o["payers"] = false, []any{obj{"kind": "texas_medicaid", "name": "Texas Medicaid", "member_id": "TEST-PAID"}}
	})
	w.take("MATCH", "", func(o obj) { // the first plan has answered for all the miles
		o["nearest_appropriate"], o["payers"] = false, []any{obj{"kind": "commercial", "name": "Example Health", "member_id": "TEST-PAID"}, obj{"kind": "texas_medicaid", "name": "Texas Medicaid", "member_id": "TEST-PAID2"}}
	})
	w.idle()
	w.at("LACKED", "awaiting_payment")
	w.at("PLANNED", "authorization/authorization_denied")
	w.at("OTHER", "authorization/authorization_denied")
	w.wants(w.act("OTHER", w.biller, "lacked", Form{"lacked": "a burn unit"}), "not_a_move")
	w.wants(w.act("PLANNED", w.biller, "lacked", Form{"lacked": " "}), "need_words")
	w.ok(w.act("PLANNED", w.biller, "lacked", Form{"lacked": "a burn unit"}))
	w.idle()
	w.at("PLANNED", "awaiting_payment")
	w.at("FAR", "coding/miles_disagree")
	w.ok(w.act("FAR", w.biller, "miles", Form{"miles": "4"}))
	w.idle()
	if c := w.at("FAR", "awaiting_payment").Claims[0]; c.ChargeCents != 115000+8800 {
		t.Errorf("billed %d", c.ChargeCents)
	}
	w.days(40)
	if c := w.at("MATCH", "finished/paid_by_insurance").Claims; len(c) != 2 || c[0].ChargeCents != c[1].ChargeCents {
		t.Errorf("%+v", c)
	}
}
