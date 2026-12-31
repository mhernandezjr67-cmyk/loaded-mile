package flow_test

import (
	"fmt"
	"testing"
	"time"

	. "loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
)

func TestDeskWork(t *testing.T) {
	w := setup(t, pretend.Faults{})
	noMiles := func(o obj) { delete(o, "mileage") }
	for i := range 3 {
		w.take(fmt.Sprint("M", i), "TEST-PAID", noMiles)
		w.idle()
		w.now = w.now.Add(time.Minute) // so the order is known
	}
	for i := range 4 {
		w.take(fmt.Sprint("R", i), "TEST-REJECT", nil)
		w.idle()
		w.now = w.now.Add(time.Minute)
	}
	w.at("M0", "qa/missing_facts")
	w.at("R3", "transmission/claim_rejected")
	reviewer, viewer := w.biller, w.biller
	reviewer.Role, viewer.Role = "reviewer", "viewer"
	list := func(f Filter) (ids string) {
		t.Helper()
		got, err := w.Waiting(w.ctx, w.agency, f, 200)
		w.ok(err)
		for _, k := range got {
			ids += k.TripID + " "
		}
		return
	}
	is := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}

	// Notes.
	w.wants(w.Note(w.ctx, w.agency, "M0", viewer, "hello"), "wrong_role")
	w.wants(w.Note(w.ctx, w.agency, "M0", w.biller, "  "), "need_words")
	w.wants(w.Note(w.ctx, w.agency, "NOPE", w.biller, "x"), "not_found")
	w.ok(w.Note(w.ctx, w.agency, "M0", w.biller, "Called the station"))
	w.ok(w.Note(w.ctx, w.agency, "M0", reviewer, "Ann will look: ref_123"))
	d, err := w.Detail(w.ctx, w.agency, "M0")
	w.ok(err)
	if len(d.Notes) != 2 || d.Task.Note != "Ann will look: ref_123" {
		t.Errorf("%+v %q", d.Notes, d.Task.Note)
	}

	// Put aside.
	aside := func(trip string, who User, until string) error {
		return w.PutAside(w.ctx, w.agency, trip, who, until, "a call back")
	}
	w.wants(aside("M0", viewer, "2027-01-05"), "wrong_role")
	w.wants(aside("R0", reviewer, "2027-01-05"), "wrong_role")
	for _, on := range []string{"2026-12-30", "2026-12-29", "2027-04-01", "soon"} {
		w.wants(aside("M0", w.biller, on), "bad_date")
	}
	w.ok(aside("M0", w.biller, "2027-01-05"))
	other := w.biller
	other.ID = w.manager.ID
	w.wants(aside("M0", other, "2027-01-06"), "taken")
	is("the list", list(Filter{Stage: QA}), "M1 M2 ")
	is("put aside", list(Filter{Aside: true}), "M0 ")
	is("mine", list(Filter{Mine: w.biller.ID}), "M0 ")
	b, err := w.Board(w.ctx, w.agency)
	w.ok(err)
	if b.Aside != 1 || b.Need != 6 {
		t.Errorf("the work page counts %d and %d aside", b.Need, b.Aside)
	}
	if all, _ := w.Queue(w.ctx, w.agency, "", "", 200); len(all) != 7 {
		t.Errorf("Queue gives %d, want everything", len(all))
	}
	w.now = w.now.AddDate(0, 0, 6)
	is("on that day", list(Filter{Stage: QA}), "M0 M1 M2 ")
	w.now = w.now.AddDate(0, 0, -6)
	w.ok(aside("M0", w.biller, ""))
	is("brought back", list(Filter{Stage: QA}), "M0 M1 M2 ")

	// Never past the day it stops helping.
	w.take("LATE", "TEST-PAID", func(o obj) { delete(o, "mileage"); o["date_of_service"] = "2026-01-10" })
	w.idle()
	w.wants(aside("LATE", w.biller, "2027-01-11"), "too_late")
	w.ok(aside("LATE", w.biller, "2027-01-10"))

	// The next one.
	next := func(who User, stage string) string {
		t.Helper()
		k, err := w.Next(w.ctx, w.agency, who, stage)
		w.ok(err)
		if k == nil {
			return ""
		}
		return k.TripID
	}
	w.ok(w.Take(w.ctx, w.agency, "M0", w.manager, true))
	is("next, same stage, not somebody else's", next(w.biller, QA), "M1")
	is("next in transmission", next(w.biller, Transmission), "R0")
	is("next for a reviewer who came from claims", next(reviewer, Transmission), "M1")
	is("next for a viewer", next(viewer, ""), "")

	// Many at once.
	kinds, err := w.Kinds(w.ctx, w.agency, "")
	w.ok(err)
	if len(kinds) != 2 || kinds[0] != (Kind{"claim_rejected", 4}) || kinds[1] != (Kind{"missing_facts", 3}) {
		t.Errorf("%+v", kinds)
	}
	_, _, err = w.StartAgain(w.ctx, w.agency, w.biller, "missing_facts", "")
	w.wants(err, "one_by_one")
	w.ok(w.Take(w.ctx, w.agency, "R1", w.manager, true))
	w.ok(aside("R2", w.biller, "2027-01-05"))
	again := func(who User) string {
		t.Helper()
		done, left, err := w.StartAgain(w.ctx, w.agency, who, "claim_rejected", "")
		w.ok(err)
		return fmt.Sprint(done, " ", left)
	}
	is("a reviewer", again(reviewer), "0 3")
	is("a biller", again(w.biller), "2 1")
	if st := w.see("R0"); st.Status != "moving" {
		t.Errorf("R0 did not start again: %+v", st)
	}
	w.at("R2", "transmission/claim_rejected")
}
