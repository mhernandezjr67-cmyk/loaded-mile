package flow_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	. "loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
)

func TestForwardedClaimIsNotBilledAgain(t *testing.T) {
	w := setup(t, pretend.Faults{})
	two := func(word string) func(obj) {
		return func(o obj) {
			o["payers"] = []any{obj{"kind": "medicare", "name": "Medicare Part B", "member_id": "TEST-" + word}, obj{"kind": "medicare_supplement", "name": "Example Supplement", "member_id": "TEST-SUPP"}}
		}
	}
	w.take("PASSED", "", two("FORWARD"))
	w.take("NOT", "", two("PAID"))
	w.take("LOST", "", two("FORGETS"))
	w.take("PUSHED", "", two("SILENT"))
	w.days(21) // Medicare answers within 17 days, and the supplement 20 days after that
	// Medicare paid and passed the claim on. We wait, and send nothing.
	st := w.at("PASSED", "awaiting_payment")
	if len(st.Claims) != 2 || st.Claims[1].Payer != "Example Supplement" || st.Claims[1].From != st.Claims[0].ClaimID || st.Claims[1].Status != "sent" {
		t.Fatalf("%+v", st.Claims)
	}
	if got := w.sentFor("PASSED"); got != 1 {
		t.Fatalf("%d claims were sent, want only Medicare's", got)
	}
	if got := w.sentFor("NOT"); got != 2 {
		t.Fatalf("%d claims were sent, want one to each payer", got)
	}
	w.days(40)
	w.at("PASSED", "finished/paid_by_insurance")
	w.at("NOT", "finished/paid_by_insurance")

	// The supplement never got it: a person bills it, once.
	w.at("LOST", "awaiting_payment/forwarded_silent")
	w.ok(w.act("LOST", w.biller, "bill_it", nil))
	w.days(30)
	if got := w.sentFor("LOST"); got != 2 {
		t.Errorf("%d claims were sent, want Medicare's and then the supplement's", got)
	}
	w.at("LOST", "finished/paid_by_insurance")

	// The same news pushed by another program.
	w.ok(w.act("PUSHED", w.biller, "wait", nil))
	w.idle()
	first := w.see("PUSHED").Claims[0]
	push := func(id string, a ClaimAnswer) error {
		a.MessageID, a.AgencyID, a.ClaimID, a.AnsweredOn = id, w.agency, first.ClaimID, w.now.Format("2006-01-02")
		raw, _ := json.Marshal(a)
		_, err := w.TakeAnswer(w.ctx, w.agency, raw)
		return err
	}
	next := ClaimAnswer{Result: "paid", Paid: 20000, Adjustment: first.ChargeCents - 20000, AnsweredBy: "medicare_supplement"}
	w.wants(push("early", next), "not_forwarded")
	w.ok(push("medicare", ClaimAnswer{Result: "paid", Paid: 80000, Coinsurance: 20000, Adjustment: first.ChargeCents - 100000, Forwarded: true}))
	w.idle()
	w.at("PUSHED", "awaiting_payment")
	w.wants(push("wrong", ClaimAnswer{Result: "paid", Paid: 1, Adjustment: first.ChargeCents - 1, AnsweredBy: "texas_medicaid"}), "not_forwarded")
	w.ok(push("supplement", next))
	w.idle()
	w.at("PUSHED", "finished/paid_by_insurance")
	if got := w.sentFor("PUSHED"); got != 1 {
		t.Errorf("%d claims were sent, want only Medicare's", got)
	}
}

// A service that does not know about forwarded claims repeats the first payer's
// answer. That must not count as the next payer's.
func TestFirstAnswerIsNotTheNextPayers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(`{"answer": {"message_id": "m", "agency_id": "a", "claim_id": "c", "answered_on": "2026-12-30", "result": "paid", "paid_cents": 5}}`))
	}))
	defer srv.Close()
	out, err := NewRemote(srv.URL, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a, err := out.Answer(t.Context(), "a", "c", "", "2026-12-30"); err != nil || a == nil || a.Paid != 5 {
		t.Fatalf("%+v %v", a, err)
	}
	if a, err := out.Answer(t.Context(), "a", "c", "medicare_supplement", "2026-12-30"); err != nil || a != nil {
		t.Fatalf("%+v %v", a, err)
	}
}

func (w *world) sentFor(trip string) (n int) {
	for _, r := range w.house.Received() {
		if r.AgencyID == w.agency && r.TripID == trip && r.Kind == "claim" {
			n++
		}
	}
	return
}
