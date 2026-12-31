package flow_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	. "loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
)

func TestNearerHospital(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-PAID", func(t obj) { t["nearest_appropriate"] = false })
	w.take("B", "TEST-PAID", func(t obj) { delete(t, "nearest_appropriate") })
	w.take("C", "", func(t obj) {
		t["nearest_appropriate"] = false
		t["payers"] = []any{obj{"kind": "commercial", "name": "One", "member_id": "TEST-PAID"}}
	})
	w.idle()
	w.at("C", "awaiting_payment") // only Medicare has this rule
	if d := w.at("A", "coding/miles_disagree").Waiting.Detail; !strings.Contains(d, "nearer place") {
		t.Error(d)
	}
	w.at("B", "coding/miles_disagree")
	if w.billed("claim") != 1 {
		t.Fatal("Medicare was billed for miles nobody checked")
	}
	w.ok(w.act("A", w.biller, "miles", Form{"miles": "4"}))
	w.ok(w.act("B", w.biller, "miles", Form{"miles": "9.4"}))
	w.idle()
	for id, want := range map[string]int64{"A": 115000 + 8800, "B": 135680} {
		if c := w.at(id, "awaiting_payment").Claims[0]; c.ChargeCents != want {
			t.Errorf("%s: %d, want %d", id, c.ChargeCents, want)
		}
	}
}

func TestWholeMilesForMedicare(t *testing.T) {
	w := setup(t, pretend.Faults{})
	long := func(m float64, payers ...any) func(obj) {
		return func(t obj) { t["mileage"], t["payers"] = obj{"charted_miles": m}, payers }
	}
	medicare := obj{"kind": "medicare", "name": "Medicare Part B", "member_id": "TEST-PAID"}
	supp := obj{"kind": "medicare_supplement", "name": "Supplement", "member_id": "TEST-SUPP"}
	plan := obj{"kind": "commercial", "name": "Plan", "member_id": "TEST-PAID"}
	w.take("A", "", long(100.1, medicare, supp))
	w.take("B", "", long(99.9, medicare))
	w.take("C", "", long(100.1, plan))
	w.days(25)
	for id, want := range map[string]int64{"A": 115000 + 101*2200, "B": 115000 + 219780, "C": 115000 + 220220} {
		s := w.see(id)
		if id == "A" && len(s.Claims) != 2 {
			t.Fatalf("%+v", s)
		}
		for _, c := range s.Claims {
			if c.ChargeCents != want {
				t.Errorf("%s, %s: %d, want %d", id, c.Payer, c.ChargeCents, want)
			}
		}
	}
}

func TestMilesQuestionIsNotTheDistanceQuestion(t *testing.T) {
	// Settling what the odometer says does not settle how far Medicare pays.
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-PAID", func(t obj) {
		t["nearest_appropriate"] = false
		t["mileage"] = obj{"charted_miles": 9.4, "odometer_at_pickup": 100, "odometer_at_destination": 150}
	})
	w.idle()
	w.at("A", "qa/miles_disagree")
	w.ok(w.act("A", w.biller, "miles", Form{"miles": "50"}))
	w.idle()
	w.at("A", "coding/miles_disagree")
}

func TestBadCertificationIsAskedForAgain(t *testing.T) {
	w := setup(t, pretend.Faults{})
	pcs := obj{"signer_name": "J. Clerk", "signer_role": "receptionist", "signed_date": "2026-12-28", "certifies_necessity": true}
	chart := func(t obj) {
		t["call"], t["pcs"] = obj{"immediate_response": false, "repetitive": false}, maps.Clone(pcs)
	}
	w.take("A", "TEST-PAID", chart)
	w.take("B", "TEST-PAID", chart)
	w.days(1)
	if w.billed("claim") != 0 {
		t.Fatal("billed on a certification from someone who may not sign")
	}
	events, err := w.Events(w.ctx, w.agency, 100)
	w.ok(err)
	raw, _ := json.Marshal(events)
	if !strings.Contains(string(raw), "a receptionist may not sign it") {
		t.Errorf("the request does not say why: %s", raw)
	}
	pcs["signer_role"] = "attending_physician"
	w.take("A", "TEST-PAID", chart)
	w.idle()
	w.at("A", "awaiting_payment")
	w.days(8)
	if d := w.at("B", "qa/missing_paper").Waiting.Detail; !strings.Contains(d, "receptionist") {
		t.Error(d)
	}
}

func TestMedicareFoundLaterNeedsACertification(t *testing.T) {
	// The chart names no insurance, so QA has no reason to ask for the paper.
	// Then the coverage search finds Medicare.
	w := setup(t, pretend.Faults{})
	var pcs any
	chart := func(t obj) {
		t["patient"].(obj)["last_name"] = "Findmedicare"
		t["call"], t["payers"], t["pcs"] = obj{"immediate_response": false, "repetitive": false}, []any{}, pcs
	}
	w.take("A", "", chart)
	w.idle()
	if w.billed("claim") != 0 {
		t.Fatal("Medicare was billed without a certification")
	}
	w.at("A", "qa")
	pcs = obj{"signer_name": "Dr. Sample", "signer_role": "attending_physician", "signed_date": "2026-12-28", "certifies_necessity": true}
	w.take("A", "", chart)
	w.idle()
	if c := w.at("A", "awaiting_payment").Claims; c[0].Payer != "Medicare Part B" {
		t.Fatalf("%+v", c)
	}
}

func TestSilentPayerAnswersAfterAll(t *testing.T) {
	w := setup(t, pretend.Faults{})
	w.take("A", "TEST-LATEPAY", nil)
	w.take("B", "TEST-SILENT", nil)
	look := func(n int) {
		for range n {
			w.days(1)
			for did := true; did; {
				var err error
				did, err = w.LateAnswer(w.ctx, w.agency)
				w.ok(err)
			}
			w.idle()
		}
	}
	look(50)
	w.at("A", "awaiting_payment/payer_silent")
	w.at("B", "awaiting_payment/payer_silent")
	look(20)
	if s := w.see("A"); s.Claims[0].Status != "paid" || s.Status == "needs_person" {
		t.Fatalf("the answer came and nobody noticed: %+v", s)
	}
	w.at("B", "awaiting_payment/payer_silent")
	if n := w.count("SELECT count(*) FROM tasks WHERE agency_id=$1 AND closed_at IS NULL"); n != 1 {
		t.Fatalf("%d open questions, want 1", n)
	}
}

func TestSlowPayerDoesNotHoldUpPatients(t *testing.T) {
	// Many silent payers and a payer service that hangs. What a patient sent us
	// must still come in at once.
	w := setup(t, pretend.Faults{})
	for i := range 40 {
		w.take(fmt.Sprint("S", i), "TEST-SILENT", func(t obj) { t["patient"].(obj)["last_name"] = fmt.Sprint("Quiet", i) })
	}
	w.days(50)
	w.at("S0", "awaiting_payment/payer_silent")
	w.now = w.now.AddDate(0, 0, 4) // every one is due for another look
	slow := &slowPayer{Partners: w.Out, agency: w.agency}
	w.Out = slow
	ctx, stop := context.WithTimeout(w.ctx, 7*time.Second)
	defer stop()
	go w.Run(ctx, 1)
	time.Sleep(6 * time.Second)
	if n := slow.pulls.Load(); n < 2 {
		t.Fatalf("patients were heard %d times in 6 seconds", n)
	}
}

type slowPayer struct {
	Partners
	agency string
	pulls  atomic.Int64
}

func (s *slowPayer) Answer(ctx context.Context, _, _, _ string) (*ClaimAnswer, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *slowPayer) PatientEvents(ctx context.Context, agency string) ([]json.RawMessage, error) {
	if agency == s.agency {
		s.pulls.Add(1)
	}
	return nil, nil
}

func TestSetSkills(t *testing.T) {
	w := setup(t, pretend.Faults{})
	care := func(t obj) { t["care"] = obj{"procedures": []any{obj{"name": "cpap"}}} }
	w.take("A", "TEST-PAID", care)
	w.idle()
	w.ok(w.SetSkills(w.ctx, w.agency, "als", []string{"CPAP", "IV access"}))
	w.take("B", "TEST-PAID", func(t obj) { care(t); t["pickup_time"] = "12:00"; t["patient"].(obj)["last_name"] = "Other" })
	w.idle()
	if a, b := w.see("A").Claims[0].ChargeCents, w.see("B").Claims[0].ChargeCents; a != 115000+20680 || b != 165000+20680 {
		t.Fatal(a, b)
	}
	w.wants(w.SetSkills(w.ctx, w.agency, "both", []string{"x"}), "bad_value")
	w.wants(w.SetSkills(w.ctx, w.agency, "bls", []string{" "}), "bad_value")
	w.wants(w.SetSkills(w.ctx, "nobody", "bls", []string{"x"}), "not_found")
}
