package bill

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// ride is one of many trips of the same patient.
func (w *world) ride(trip string, change func(*Balance)) {
	w.t.Helper()
	w.take(trip, func(b *Balance) {
		b.Patient.FirstName, b.Patient.LastName = "Dia", "Lysis"
		b.DateOfService = w.now.AddDate(0, 0, -20).Format(time.DateOnly)
		b.AsOf = w.now.Format(time.DateOnly)
		if change != nil {
			change(b)
		}
	})
}

func (w *world) sent(kind, channel string) (n int) {
	return w.count("SELECT count(*) FROM messages WHERE agency_id=$1 AND kind=$2 AND channel=$3 AND status='test_sent'", kind, channel)
}

// Three rides a week for half a year. The person gets one envelope a month.
func TestOneEnvelopeAMonth(t *testing.T) {
	w := setup(t)
	n, days := 0, 182
	for d := range days {
		if d%7 == 0 || d%7 == 2 || d%7 == 4 {
			w.ride(fmt.Sprintf("R%03d", n), nil)
			n++
		}
		w.work()
		w.days(1)
	}
	envelopes := w.count("SELECT count(DISTINCT coalesce(envelope_id, message_id)) FROM messages WHERE agency_id=$1 AND channel='mail' AND kind='statement' AND status='test_sent'")
	if envelopes > days/30+1 {
		t.Errorf("%d envelopes for %d rides in %d days", envelopes, n, days)
	}
	if got := w.sent("statement", "email"); got != envelopes {
		t.Errorf("%d emails for %d envelopes", got, envelopes)
	}
	if got := w.sent("statement", "text"); got > envelopes {
		t.Errorf("%d texts for %d envelopes", got, envelopes)
	}
	// No ride waits longer than a month for its first statement, and each has its own.
	if late := w.count(`SELECT count(*) FROM accounts a WHERE agency_id=$1 AND (first_statement_on IS NULL AND created_at < $2::timestamptz - interval '31 days' OR first_statement_on > (created_at AT TIME ZONE 'America/Chicago')::date + 30)`, w.now); late != 0 {
		t.Errorf("%d rides were billed late", late)
	}
	// Every cover adds up what is in its envelope.
	var bad int
	w.ok(w.In(w.ctx, w.agency, func(t *Tx) error {
		return t.QueryRow(w.ctx, `SELECT count(*) FROM envelopes e WHERE agency_id=$1 AND (bills <> (SELECT count(*) FROM messages m WHERE m.envelope_id=e.envelope_id)
			OR EXISTS (SELECT 1 FROM messages m WHERE m.envelope_id=e.envelope_id AND position('Trip number: '||m.trip_id IN e.cover) = 0))`, w.agency).Scan(&bad)
	}))
	if bad != 0 {
		t.Errorf("%d covers do not list what is inside", bad)
	}
}

func TestEnvelopesKeepPeopleApart(t *testing.T) {
	w := setup(t)
	w.ride("A1", nil)
	w.ride("A2", func(b *Balance) { b.Amounts.Coinsurance = 12050 })
	w.ride("HELD", nil)
	w.ok(w.Dispute(w.ctx, w.agency, "HELD", Dispute{"wrong_amount", ""}))
	w.ride("MOVED", func(b *Balance) { b.Patient.Address.Line1 = "77 Other Street" })
	w.ride("NAMESAKE", func(b *Balance) { b.Patient.LastName = "Lysiss" })
	w.ride("BORN", func(b *Balance) { b.Patient.DateOfBirth = "1971-01-01" })
	w.work()
	got := map[string]int{}
	w.ok(w.In(w.ctx, w.agency, func(t *Tx) error {
		rows, err := t.Query(w.ctx, "SELECT trip_id, envelope_id IS NOT NULL FROM messages WHERE agency_id=$1 AND channel='mail' AND kind='statement' AND status='test_sent'", w.agency)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var trip string
			var in bool
			rows.Scan(&trip, &in)
			got[trip] = map[bool]int{true: 2, false: 1}[in]
		}
		return rows.Err()
	}))
	if want := map[string]int{"A1": 2, "A2": 2, "MOVED": 1, "NAMESAKE": 1, "BORN": 1}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%v, want %v", got, want)
	}
	h, err := w.History(w.ctx, w.agency, "A1")
	w.ok(err)
	var env string
	for _, m := range h.Messages {
		env += m.Envelope
	}
	cover, err := w.Letter(w.ctx, w.agency, "A2", env)
	w.ok(err)
	if !strings.Contains(cover, "This envelope has 2 letters") || !strings.Contains(cover, "$420.50") || strings.Contains(cover, "HELD") {
		t.Error(cover)
	}
	_, err = w.Letter(w.ctx, w.agency, "MOVED", env)
	w.wants(err, "not_found")
}

func TestAllBillsInOnePlace(t *testing.T) {
	w := setup(t)
	w.ride("A1", nil)
	w.ride("A2", func(b *Balance) { b.Amounts.Coinsurance = 12050 })
	w.ride("HELD", nil)
	w.ride("MOVED", func(b *Balance) { b.Patient.Address.Line1 = "77 Other Street" })
	w.take("ELSE", nil)
	w.work()
	w.ok(w.Dispute(w.ctx, w.agency, "HELD", Dispute{"wrong_amount", ""}))
	v, err := w.View(w.ctx, w.agency, "A1")
	w.ok(err)
	if len(v.Others) != 2 || v.All() != 42050 || !v.MoreToPay() {
		t.Fatalf("%+v %d", v.Others, v.All())
	}

	// Moving between them needs no second sign-in, and leads nowhere else.
	token, err := w.PatientSignIn(w.ctx, w.see("A1").Code, w.see("A1").BirthDate.Format(time.DateOnly))
	w.ok(err)
	for _, to := range []string{"MOVED", "ELSE", "A1", "nothing", ""} {
		_, err := w.OpenOther(w.ctx, w.agency, "A1", to, token)
		w.wants(err, "not_found")
	}
	next, err := w.OpenOther(w.ctx, w.agency, "A1", "A2", token)
	w.ok(err)
	if _, trip, err := w.PatientSession(w.ctx, next); err != nil || trip != "A2" {
		t.Fatal(trip, err)
	}
	_, _, err = w.PatientSession(w.ctx, token)
	w.wants(err, "sign_in")

	// Paying them all takes exactly what the page showed, once.
	pay := func(from string, cents int64, card, once string) error {
		return w.PayAll(w.ctx, w.agency, from, cents, card, once)
	}
	w.wants(pay("A1", 42049, TestCardOK, "once-1"), "total_changed")
	w.wants(pay("A1", 42050, TestCardDeclined, "once-1"), "declined")
	w.wants(pay("A1", 42050, "4111", "once-1"), "test_only")
	var both sync.WaitGroup
	for range 4 { // a double tap
		both.Go(func() {
			if err := pay("A1", 42050, TestCardOK, "once-1"); err != nil {
				t.Error(err)
			}
		})
	}
	both.Wait()
	if a, b, c, d := w.see("A1").Balance, w.see("A2").Balance, w.see("HELD").Balance, w.see("MOVED").Balance; a != 0 || b != 0 || c != 30000 || d != 30000 {
		t.Fatal(a, b, c, d)
	}
	if n := w.count("SELECT count(*) FROM ledger WHERE agency_id=$1 AND kind='payment'"); n != 2 {
		t.Fatalf("%d payments", n)
	}
	w.wants(pay("A1", 0, TestCardOK, "once-2"), "nothing_owed")

	// From a bill on hold, the others can be paid, also only once.
	w.ride("A3", nil)
	for range 2 {
		w.ok(pay("HELD", 30000, TestCardOK, "once-3"))
	}
	if w.see("A3").Balance != 0 || w.see("HELD").Balance != 30000 || w.count("SELECT count(*) FROM ledger WHERE agency_id=$1 AND kind='payment'") != 3 {
		t.Error("paying from a bill on hold went wrong")
	}

	// A new address given on one bill counts for all that the person sees here.
	w.ok(w.SetAddress(w.ctx, w.agency, "A1", newHome, false))
	if w.see("A2").Address != newHome || w.see("HELD").Address != newHome || w.see("MOVED").Address == newHome {
		t.Error("the new address went to the wrong bills")
	}
	// After a death nobody is shown the rest.
	w.ok(w.TakeNotice(w.ctx, w.agency, "patient", Notice{"A1", "death", "2026-12-15", ""}))
	if v, _ := w.View(w.ctx, w.agency, "A1"); len(v.Others) != 0 {
		t.Error("bills are listed to the family")
	}
}

// Two workers and a patient who disputes one bill while the envelope is made.
func TestEnvelopeAndPauseCannotCross(t *testing.T) {
	w := setup(t)
	for i := range 10 {
		w.ride(fmt.Sprintf("T%d", i), nil)
	}
	var all sync.WaitGroup
	for range 3 {
		all.Go(func() {
			if err := w.RunAgency(w.ctx, w.agency, &Counts{}); err != nil {
				t.Error(err)
			}
		})
	}
	for i := range 5 {
		all.Go(func() {
			if err := w.Dispute(w.ctx, w.agency, fmt.Sprintf("T%d", 2*i), Dispute{"other", ""}); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	w.work()
	if n := w.count("SELECT count(*) FROM (SELECT trip_id FROM messages WHERE agency_id=$1 AND channel='mail' AND status='test_sent' GROUP BY 1 HAVING count(*) > 1) x"); n != 0 {
		t.Errorf("%d bills were mailed twice", n)
	}
	if n := w.count("SELECT count(*) FROM messages WHERE agency_id=$1 AND status='queued' AND channel <> 'text'"); n != 0 {
		t.Errorf("%d are stuck", n)
	}
	if n := w.count("SELECT count(*) FROM envelopes e WHERE agency_id=$1 AND bills <> (SELECT count(*) FROM messages m WHERE m.envelope_id=e.envelope_id)"); n != 0 {
		t.Error("a cover counts wrong")
	}
}
