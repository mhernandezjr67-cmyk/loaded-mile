package flow_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	. "loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
)

func added(id, trip, payer string) map[string]any {
	return map[string]any{"event_id": id, "type": "claim.refile_requested", "trip_id": trip,
		"insurance": map[string]string{"kind": "commercial", "payer_name": payer, "member_id": "TEST-PAID-" + id}}
}

func (w *world) payers(trip string) string {
	w.t.Helper()
	var out []string
	for _, c := range w.see(trip).Claims {
		out = append(out, c.Payer)
	}
	return strings.Join(out, ", ")
}

// Hundreds of patients add insurance while a claim is out. The next patient's
// insurance must still get through.
func TestWaitingEventsDoNotBlockTheLine(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("FREE", "TEST-PAID", nil)
	w.days(30)
	w.at("FREE", "finished/paid_by_patient")
	for i := range 210 {
		w.take(fmt.Sprint("B", i), "TEST-SILENT", nil)
	}
	w.idle()
	w.at("B209", "awaiting_payment")
	for i := range 210 {
		w.patients.Say(w.agency, added(fmt.Sprint("evt-", i), fmt.Sprint("B", i), "Waiting Health"))
	}
	w.patients.Say(w.agency, added("evt-free", "FREE", "Sample Health"))
	w.idle()
	w.days(1)
	if n := w.patients.Waiting(w.agency); n != 0 {
		t.Errorf("%d events were left with patient billing", n)
	}
	if got := w.payers("FREE"); !strings.Contains(got, "Sample Health") {
		t.Fatalf("the insurance behind the waiting ones was never billed: %s", got)
	}
	if got := w.payers("B7"); got != "Medicare Part B" {
		t.Fatalf("two claims are out at once: %s", got)
	}
	d, err := w.Detail(w.ctx, w.agency, "B7")
	w.ok(err)
	if len(d.Added) != 1 || d.Added[0] != "Waiting Health" {
		t.Fatalf("the trip page does not show the waiting insurance: %q", d.Added)
	}
}

func TestInsuranceThatWaits(t *testing.T) {
	w := setup(t, pretend.Faults{})
	for _, id := range []string{"USED", "CANCELLED", "BETTER"} {
		w.take(id, "TEST-SILENT", nil)
	}
	w.idle()
	w.patients.Say(w.agency, added("e1", "USED", "First Health"))
	w.patients.Say(w.agency, added("e2", "CANCELLED", "Wrong Health"))
	w.patients.Say(w.agency, added("e3", "BETTER", "Old Health"))
	w.patients.Say(w.agency, added("e1", "USED", "First Health")) // the same event again
	w.idle()
	w.patients.Say(w.agency, map[string]any{"event_id": "e4", "type": "claim.refile_cancelled", "trip_id": "CANCELLED", "refile_event_id": "e2"})
	better := added("e5", "BETTER", "New Health")
	better["replaces_event_id"] = "e3"
	w.patients.Say(w.agency, better)
	w.idle()
	for _, id := range []string{"USED", "CANCELLED", "BETTER"} { // the payer answers at last
		raw, _ := json.Marshal(ClaimAnswer{MessageID: "a" + id, AgencyID: w.agency, ClaimID: w.see(id).Claims[0].ClaimID, AnsweredOn: "2026-12-30",
			Result: "paid", Paid: 100000, Adjustment: 15680, Coinsurance: 20000})
		_, err := w.TakeAnswer(w.ctx, w.agency, raw)
		w.ok(err)
	}
	w.days(3)
	for id, want := range map[string]string{"USED": "Medicare Part B, First Health", "CANCELLED": "Medicare Part B", "BETTER": "Medicare Part B, New Health"} {
		if got := w.payers(id); got != want {
			t.Errorf("%s was billed to %q, want %q", id, got, want)
		}
	}
}

// One event that cannot be saved must not stop the ones behind it.
func TestABadEventDoesNotStopTheRest(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-PAID", nil)
	w.take("B", "TEST-PAID", nil)
	w.days(30)
	w.patients.Say(w.agency, added("bad", "A", "Broken\x00Health"))
	w.patients.Say(w.agency, added("good", "B", "Sample Health"))
	if err := w.PullPatientEvents(w.ctx, w.agency); err == nil {
		t.Error("nobody was told about the bad event")
	}
	for range 40 {
		w.Step(w.ctx, w.agency)
	}
	if got := w.payers("B"); !strings.Contains(got, "Sample Health") {
		t.Fatalf("B was billed to %q", got)
	}
}

func TestParseCents(t *testing.T) {
	for s, want := range map[string]int64{"": 0, "25": 2500, "25.5": 2550, " $1,234.56 ": 123456, "1,234": 123400, "12,345,678": 1234567800, "0.07": 7,
		"25,50": -1, "1,23,456": -1, "1234,567": -1, ",5": -1, "1.234": -1, "-5": -1, "5-": -1, ".": -1, ".50": -1, "$": -1, "1e3": -1, "٣": -1} {
		got, ok := ParseCents(s)
		if !ok {
			got = -1
		}
		if got != want {
			t.Errorf("%q is %d, want %d", s, got, want)
		}
	}
}
