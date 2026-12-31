package bill

import (
	"testing"
)

func TestPhotos(t *testing.T) {
	w := setup(t)
	w.take("T1", nil)
	pic := func(n int) (out [][]byte) {
		for range n {
			out = append(out, []byte("a picture"))
		}
		return
	}
	add := func(what string, n int) error { return w.AddPhotos(w.ctx, w.agency, "T1", what, pic(n)) }
	w.wants(add("card", 0), "need_photo")
	w.wants(add("card", 5), "many_photos")
	w.wants(add("cat", 1), "bad_value")
	w.wants(add("income", 1), "ask_first")
	w.wants(w.AddPhotos(w.ctx, w.agency, "nothing", "card", pic(1)), "not_found")

	// Front and back in two goes is one question for the office.
	w.ok(add("card", 1))
	w.ok(add("card", 1))
	items, err := w.WorkPart(w.ctx, w.agency, "card", "", 10)
	w.ok(err)
	if len(items) != 1 {
		t.Fatalf("%+v", items)
	}
	h, err := w.History(w.ctx, w.agency, "T1")
	w.ok(err)
	if len(h.Photos) != 2 || h.Photos[0].Request != items[0].ID {
		t.Fatalf("%+v", h.Photos)
	}

	// Somebody reads it and enters the insurance. Billing never starts in between.
	_, err = w.AddInsurance(As(w.ctx, w.biller), w.agency, "T1", medicaid)
	w.ok(err)
	if a := w.see("T1"); a.PausedFor(PauseCard) || !a.PausedFor(PauseInsurance) {
		t.Fatalf("%+v", a.Pauses)
	}
	if n := w.count("SELECT count(*) FROM outbox WHERE agency_id=$1 AND type='billing.resumed'"); n != 0 {
		t.Error("billing started for a moment")
	}
	if items, _ := w.WorkPart(w.ctx, w.agency, "card", "", 10); len(items) != 0 {
		t.Error("the card still waits to be read")
	}

	// Looking at one is written down once a day.
	for range 3 {
		b, err := w.Photo(w.ctx, w.agency, "T1", h.Photos[0].ID, w.biller)
		w.ok(err)
		if string(b) != "a picture" {
			t.Fatal(b)
		}
	}
	w.days(2)
	_, err = w.Photo(w.ctx, w.agency, "T1", h.Photos[0].ID, w.biller)
	w.ok(err)
	if n := w.count("SELECT count(*) FROM audit_log WHERE agency_id=$1 AND action='photo.opened'"); n != 2 {
		t.Errorf("%d entries, want 2", n)
	}
	// Neither another trip nor another agency gets at it.
	w.take("T2", func(b *Balance) { b.Patient.LastName = "Other" })
	_, err = w.Photo(w.ctx, w.agency, "T2", h.Photos[0].ID, w.biller)
	w.wants(err, "not_found")
	other := "t-" + randomLetters(10)
	w.addAgency(other)
	_, err = w.Photo(w.ctx, other, "T1", h.Photos[0].ID, w.biller)
	w.wants(err, "not_found")

	// Proof of income goes with the request for help, and a bill has a limit.
	w.ok(w.AskForHelp(w.ctx, w.agency, "T2", Help{Household: 2, YearlyIncomeCents: 20_000_00}))
	for range 3 {
		w.ok(w.AddPhotos(w.ctx, w.agency, "T2", "income", pic(4)))
	}
	w.wants(w.AddPhotos(w.ctx, w.agency, "T2", "income", pic(1)), "enough_photos")
	if v, err := w.View(w.ctx, w.agency, "T2"); err != nil || v.Photos != 12 {
		t.Error(v.Photos, err)
	}
	if w.see("T2").PausedFor(PauseCard) {
		t.Error("proof of income is not a card")
	}
}
