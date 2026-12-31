package flow_test

import (
	"testing"

	"loadedmile/core/internal/pretend"
)

func TestWhenThePatientDied(t *testing.T) {
	w := setup(t, pretend.Faults{})
	died := func(how string, payers ...any) func(obj) {
		return func(o obj) {
			o["outcome"] = how
			delete(o, "signature")
			if how != "died_after_loading" { // nobody was driven anywhere
				delete(o, "mileage")
				delete(o, "destination")
			} else {
				o["patient"].(obj)["death_date"] = "2026-12-28"
			}
			if len(payers) > 0 {
				o["payers"] = payers
			}
		}
	}
	medicare := obj{"kind": "medicare", "name": "Medicare Part B", "member_id": "TEST-PAID"}
	w.take("CALL", "TEST-PAID", died("died_before_dispatch"))
	w.take("SCENE", "TEST-PAID", died("died_before_loading"))
	w.take("PLANNED", "TEST-PAID", func(o obj) {
		died("died_before_loading")(o)
		o["call"] = obj{"immediate_response": false}
	})
	w.take("BOARD", "TEST-PAID", died("died_after_loading"))
	w.take("SUPP", "", died("died_before_loading", medicare, obj{"kind": "medicare_supplement", "name": "Example Supplement", "member_id": "TEST-PAID"}))
	w.take("PLAN", "", died("died_before_loading", obj{"kind": "commercial", "name": "Example Health", "member_id": "TEST-PAID"}))
	w.take("MEDICAID", "", died("died_before_dispatch", obj{"kind": "texas_medicaid", "name": "Texas Medicaid", "member_id": "TEST-PAID"}))
	w.take("MEDICAID2", "", died("died_before_loading", obj{"kind": "texas_medicaid", "name": "Texas Medicaid", "member_id": "TEST-PAID"}))
	w.idle()
	w.at("CALL", "finished/nobody_transported")
	w.at("PLAN", "received/check_outcome")
	w.at("MEDICAID", "finished/nobody_transported")
	w.at("MEDICAID2", "received/check_outcome")
	for id, charge := range map[string]int64{"SCENE": 115000, "PLANNED": 87500, "BOARD": 135680, "SUPP": 115000} {
		if c := w.at(id, "awaiting_payment").Claims[0]; c.ChargeCents != charge {
			t.Errorf("%s: billed %d, want %d", id, c.ChargeCents, charge)
		}
	}
	for _, r := range w.house.Received() {
		if r.AgencyID == w.agency && (r.TripID == "SCENE" || r.TripID == "PLANNED") {
			if len(r.Lines) != 1 || r.Lines[0].Modifiers != "QL" || r.Lines[0].Code != map[string]string{"SCENE": "A0429", "PLANNED": "A0428"}[r.TripID] {
				t.Errorf("%s: %+v", r.TripID, r.Lines)
			}
		}
	}
	w.days(30)
	// The date of death was never charted on SCENE. Patient billing must know all the same.
	for _, id := range []string{"SCENE", "BOARD"} {
		if b := w.patients.Balances()[w.agency+"/"+id]; b.Patient.DeceasedOn != "2026-12-28" {
			t.Errorf("%s: patient billing was not told of the death: %+v", id, b.Patient)
		}
	}
}
