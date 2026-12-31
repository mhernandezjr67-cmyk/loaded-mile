package bill

import (
	"fmt"
	"testing"
	"time"
)

func (w *world) rides(n int) {
	w.t.Helper()
	for i := range n {
		w.ride(fmt.Sprint("R", i), func(b *Balance) {
			b.DateOfService = w.now.AddDate(0, 0, -20-i).Format(time.DateOnly)
			b.Amounts.Coinsurance = 10000 + int64(i)
		})
	}
	w.work()
}

func (w *world) paused(reason string) int {
	w.t.Helper()
	return w.count("SELECT count(*) FROM pauses WHERE agency_id=$1 AND reason=$2 AND closed_on IS NULL", reason)
}

func TestHelpForAllBills(t *testing.T) {
	w := setup(t)
	w.rides(5)
	w.take("STRANGER", nil)
	w.ok(w.Dispute(w.ctx, w.agency, "R4", Dispute{"other", ""})) // on hold: left alone
	n, err := w.AskForHelpWithAll(w.ctx, w.agency, "R0", Help{Household: 2, YearlyIncomeCents: 30_000_00})
	w.ok(err)
	if n != 4 || w.paused(PauseHelp) != 4 || w.see("STRANGER").Paused() {
		t.Fatal(n, w.paused(PauseHelp))
	}
	items, err := w.WorkPart(w.ctx, w.agency, "help", "", 100)
	w.ok(err)
	if len(items) != 4 || items[0].Alike != 4 || items[0].AlikeCents != 40006 {
		t.Fatalf("%+v", items)
	}

	// Half of each, then an approver who may not be the one who asked.
	w.wants(w.ForgiveAll(w.ctx, w.agency, "R1", w.biller, 0, "x"), "bad_amount")
	w.wants(w.ForgiveAll(w.ctx, w.agency, "R1", w.biller, 101, "x"), "bad_amount")
	both := w.approver
	w.ok(w.ForgiveAll(w.ctx, w.agency, "R1", w.biller, 50, "Income is under the limit."))
	w.wants(w.ForgiveAll(w.ctx, w.agency, "R1", w.biller, 50, "Again"), "already_waiting")
	id, cents := w.approval("R1", "write_off")
	if cents != 5001 { // half of 100.01, in the patient's favor
		t.Error(cents)
	}
	w.wants(w.DecideAll(w.ctx, w.agency, id, Staff{ID: w.biller.ID, Role: "approver"}, true, ""), "own_request")
	w.wants(w.DecideAll(w.ctx, w.agency, id, w.biller, true, ""), "not_approver")

	// No, once; then yes. Every bill has its own approval, with its own amount.
	w.ok(w.DecideAll(w.ctx, w.agency, id, both, false, "Ask for more"))
	if w.count("SELECT count(*) FROM requests WHERE agency_id=$1 AND status='open' AND kind='help'") != 4 || w.paused(PauseHelp) != 4 {
		t.Fatal("a no must bring them all back to staff, on hold")
	}
	w.ok(w.ForgiveAll(w.ctx, w.agency, "R0", w.biller, 100, "Income is under the limit."))
	id, _ = w.approval("R3", "write_off")
	w.ok(w.DecideAll(w.ctx, w.agency, id, both, true, ""))
	for i := range 4 {
		if a := w.see(fmt.Sprint("R", i)); a.Balance != 0 || a.Status != "closed" || a.Paused() {
			t.Errorf("%s: %d %s", a.TripID, a.Balance, a.Status)
		}
	}
	if w.see("R4").Balance != 10004 || w.see("STRANGER").Balance != 30000 {
		t.Error("a bill that was not part of it changed")
	}
	if n := w.count("SELECT count(*) FROM ledger l JOIN approvals p USING (approval_id) WHERE l.agency_id=$1 AND l.kind='write_off' AND p.trip_id=l.trip_id AND p.amount_cents=-l.amount_cents AND p.decided_by<>p.asked_by"); n != 4 {
		t.Errorf("%d proper write-offs, want 4", n)
	}
	// One envelope and one email with the good news.
	w.work()
	if e, m := w.count("SELECT count(DISTINCT envelope_id) FROM messages WHERE agency_id=$1 AND kind='answer' AND channel='mail' AND status='test_sent'"), w.sent("answer", "email"); e != 1 || m != 1 {
		t.Errorf("%d envelopes, %d emails", e, m)
	}
}

func TestInsuranceForAllBills(t *testing.T) {
	w := setup(t)
	w.rides(5) // 20 to 24 days ago
	in := medicaid
	in.StartedOn = w.now.AddDate(0, 0, -23).Format(time.DateOnly)
	n, err := w.AddInsuranceToAll(w.ctx, w.agency, "R0", in)
	w.ok(err)
	if n != 4 || w.see("R4").Paused() {
		t.Fatal(n, "a trip from before the insurance started was held")
	}
	if n := w.count("SELECT count(DISTINCT trip_id) FROM outbox WHERE agency_id=$1 AND type='claim.refile_requested'"); n != 4 {
		t.Errorf("%d claims go back for filing, want 4", n)
	}
	// A typing mistake is put right for all of them at once: each new event names the old one.
	v, err := w.View(w.ctx, w.agency, "R1")
	w.ok(err)
	if v.CanInsure() != 4 || v.CanJoin() != 1 {
		t.Fatal(v.CanInsure(), v.CanJoin())
	}
	in.MemberID = "TEST-54321"
	n, err = w.AddInsuranceToAll(w.ctx, w.agency, "R1", in)
	w.ok(err)
	if n != 4 || w.count("SELECT count(*) FROM requests WHERE agency_id=$1 AND kind='insurance' AND status='open' AND body->>'member_id'='TEST-54321'") != 4 ||
		w.count("SELECT count(*) FROM outbox n JOIN outbox o ON o.event_id=n.body->>'replaces_event_id' AND o.trip_id=n.trip_id WHERE n.agency_id=$1") != 4 {
		t.Fatal(n, "the correction did not reach all")
	}
	// No good after all: one answer, and every claim is called off.
	w.ok(w.AnswerAll(w.ctx, w.agency, "R2", w.biller, "insurance", "They have no record of you."))
	if w.paused(PauseInsurance) != 0 || w.count("SELECT count(*) FROM outbox WHERE agency_id=$1 AND type='claim.refile_cancelled'") != 4 {
		t.Error("not all of them were answered")
	}
	w.wants(w.AnswerAll(w.ctx, w.agency, "R2", w.biller, "insurance", "Again"), "no_request")
}
