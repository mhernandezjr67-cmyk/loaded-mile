package flow_test

import (
	"fmt"
	"testing"

	. "loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
)

// A patient rides every other day with a wrong member number. A biller fixes it once.
func TestOneFixForAllTripsOfAPatient(t *testing.T) {
	w := setup(t, pretend.Faults{})
	ride := func(id string, day int, member, last string) {
		w.take(id, "", func(o obj) {
			o["date_of_service"] = w.now.AddDate(0, 0, -day).Format("2006-01-02")
			p := o["patient"].(obj)
			p["first_name"], p["last_name"] = "Dia", last
			o["payers"] = []any{obj{"kind": "commercial", "name": "Example Health", "member_id": member}}
		})
	}
	for i := range 6 {
		ride(fmt.Sprint("R", i), 3+2*i, "TEST-REJECT", "Lysis")
	}
	ride("OTHERCARD", 30, "TEST-REJECT-2", "Lysis")
	ride("STRANGER", 3, "TEST-REJECT", "Else")
	w.take("PAPER", "", func(o obj) { // the same patient, another question
		o["date_of_service"] = w.now.AddDate(0, 0, -40).Format("2006-01-02")
		o["patient"].(obj)["first_name"], o["patient"].(obj)["last_name"] = "Dia", "Lysis"
		o["necessity"] = obj{}
	})
	w.idle()
	w.at("R0", "transmission/claim_rejected")
	other := User{ID: w.manager.ID, Name: "Ann", Role: "biller"}
	w.ok(w.Take(w.ctx, w.agency, "R5", other, true)) // somebody works on this one

	list, err := w.AlikeTrips(w.ctx, w.agency, "R0", w.biller)
	w.ok(err)
	if len(list) != 4 || list[0].TripID != "R4" { // oldest first; not R5, OTHERCARD, STRANGER or PAPER
		t.Fatalf("%+v", list)
	}
	right := Form{"kind": "commercial", "name": "Example Health", "member": "TEST-PAID-1"}
	_, _, err = w.ActAlike(w.ctx, w.agency, "R0", w.biller, "resend", right)
	w.wants(err, "one_by_one")
	_, _, err = w.ActAlike(w.ctx, w.agency, "R0", w.biller, "insurance", Form{"kind": "commercial"})
	w.wants(err, "need_payer") // a mistake on the first changes none
	if list, _ := w.AlikeTrips(w.ctx, w.agency, "R0", w.biller); len(list) != 4 {
		t.Fatal("something changed after a mistake")
	}
	viewer := w.biller
	viewer.Role = "viewer"
	_, _, err = w.ActAlike(w.ctx, w.agency, "R0", viewer, "insurance", right)
	w.wants(err, "wrong_role")
	n, left, err := w.ActAlike(w.ctx, w.agency, "R0", w.biller, "insurance", right)
	w.ok(err)
	if n != 5 || left != 0 {
		t.Fatal(n, left)
	}
	w.idle()
	for i := range 5 {
		s := w.see(fmt.Sprint("R", i))
		if s.Stage != "awaiting_payment" || len(s.Claims) == 0 {
			t.Errorf("%s: %+v", s.TripID, s)
		}
	}
	for _, id := range []string{"R5", "OTHERCARD", "STRANGER"} {
		w.at(id, "transmission/claim_rejected")
	}
	if n := w.count("SELECT count(DISTINCT trip_id) FROM audit_log WHERE agency_id=$1 AND action='person.insurance'"); n != 5 {
		t.Errorf("the log has %d decisions, want 5", n)
	}
}
