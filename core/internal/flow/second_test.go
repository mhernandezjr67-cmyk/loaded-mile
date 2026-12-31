package flow_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	. "loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
)

func TestPayerChangesItsAnswer(t *testing.T) {
	w := setup(t, pretend.Faults{})
	n := 0
	push := func(trip string, a ClaimAnswer) {
		t.Helper()
		n++
		a.MessageID, a.AgencyID, a.ClaimID, a.AnsweredOn = fmt.Sprint("p", n), w.agency, w.see(trip).Claims[0].ClaimID, w.now.Format("2006-01-02")
		raw, _ := json.Marshal(a)
		_, err := w.TakeAnswer(w.ctx, w.agency, raw)
		w.ok(err)
	}
	commercial := func(o obj) {
		o["payers"] = []any{obj{"kind": "commercial", "name": "Example Health", "member_id": "TEST-SILENT"}}
	}
	const charge = 135680
	paid := ClaimAnswer{Result: "paid", Paid: 80000, Coinsurance: 20000, Adjustment: charge - 100000}
	for _, id := range []string{"BACK", "LESS", "KEEP", "BUSY", "NEXT"} {
		w.take(id, "", commercial)
	}
	w.take("NEXT", "", func(o obj) { // a second payer
		commercial(o)
		o["payers"] = append(o["payers"].([]any), obj{"kind": "texas_medicaid", "name": "Texas Medicaid", "member_id": "TEST-SILENT2"})
	})
	w.idle()
	for _, id := range []string{"BACK", "LESS", "KEEP", "NEXT"} {
		push(id, paid)
	}
	w.idle()
	balance := func(trip string) int64 {
		return w.patients.Balances()[w.agency+"/"+trip].Amounts.PatientResponsibility
	}
	if got := balance("BACK"); got != 20000 {
		t.Fatalf("the patient was first billed %d", got)
	}

	// The payer takes everything back. A person appeals, or passes it on.
	none := ClaimAnswer{Result: "denied", DenialReason: "not_covered", DenialText: "Not covered after review"}
	push("BACK", none)
	st := w.see("BACK")
	if st.Waiting == nil || st.Waiting.Reason != "unexpected_answer" || !strings.Contains(st.Waiting.Detail, "It takes back $800.00.") {
		t.Fatalf("%+v", st.Waiting)
	}
	if st.Claims[0].PaidCents != 80000 {
		t.Fatal("the money changed before anybody looked")
	}
	push("BACK", none) // the same news again
	w.ok(w.act("BACK", w.biller, "use_answer", nil))
	w.idle()
	w.at("BACK", "appeal/denied")
	w.ok(w.act("BACK", w.biller, "to_patient", Form{"words": "Not covered"}))
	w.idle()
	if got := balance("BACK"); got != charge {
		t.Errorf("patient billing has %d, want the whole charge", got)
	}

	// It pays less: patient billing gets the new share.
	push("LESS", ClaimAnswer{Result: "paid", Paid: 70000, Coinsurance: 30000, Adjustment: charge - 100000})
	w.ok(w.act("LESS", w.biller, "use_answer", nil))
	w.idle()
	if got := balance("LESS"); got != 30000 {
		t.Errorf("patient billing has %d, want 30000", got)
	}
	// Keeping the first answer changes nothing, and the question does not return.
	push("KEEP", none)
	w.ok(w.act("KEEP", w.biller, "dismiss", Form{"words": "Sent by mistake"}))
	w.days(10)
	if st := w.see("KEEP"); st.Waiting != nil || st.Claims[0].PaidCents != 80000 || balance("KEEP") != 20000 {
		t.Errorf("%+v", st)
	}
	// Amounts that do not add up are not used.
	push("KEEP", ClaimAnswer{Result: "paid", Paid: 1})
	w.wants(w.act("KEEP", w.biller, "use_answer", nil), "bad_amount")

	// The next payer has been billed on the first answer.
	w.at("NEXT", "awaiting_payment")
	if c := w.see("NEXT").Claims; len(c) != 2 || c[0].Payer != "Example Health" {
		t.Fatalf("the claims of one day are out of order: %+v", c)
	}
	push("NEXT", none)
	w.wants(w.act("NEXT", w.biller, "use_answer", nil), "next_payer_billed")
}

// A new answer that comes while a person is busy with something else on the trip
// comes up right after it.
func TestNewAnswerWaitsItsTurn(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-DENY", nil)
	w.days(20)
	w.at("A", "appeal/denied")
	raw, _ := json.Marshal(ClaimAnswer{MessageID: "x", AgencyID: w.agency, ClaimID: w.see("A").Claims[0].ClaimID, AnsweredOn: "2027-01-20", Result: "paid", Paid: 100000, Adjustment: 35680})
	_, err := w.TakeAnswer(w.ctx, w.agency, raw)
	w.ok(err)
	if st := w.at("A", "appeal/denied"); !strings.Contains(st.Waiting.Detail, "Now: paid $1,000.00") {
		t.Fatalf("%+v", st.Waiting)
	}
	w.ok(w.act("A", w.biller, "to_patient", Form{"words": "x"}))
	w.idle()
	w.at("A", "invoicing/unexpected_answer")
	w.ok(w.act("A", w.biller, "use_answer", nil))
	w.days(2)
	w.at("A", "finished/paid_by_insurance")
}
