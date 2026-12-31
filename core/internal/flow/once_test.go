package flow_test

import (
	"fmt"
	"testing"

	"loadedmile/core/internal/pretend"
)

// A patient has Medicare once and Texas Medicaid once, whatever the chart lists.
func TestOneCoverIsBilledOnce(t *testing.T) {
	w := setup(t, pretend.Faults{})
	medicare := func(id string) obj {
		return obj{"kind": "medicare", "name": "Medicare " + id, "member_id": "TEST-" + id}
	}
	advantage := obj{"kind": "medicare_advantage", "name": "Advantage", "member_id": "TEST-PAID-MA"}
	state := obj{"kind": "texas_medicaid", "name": "Medicaid", "member_id": "TEST-PAID-TX"}
	plan := obj{"kind": "other_medicaid", "name": "Texas plan", "member_id": "TEST-PAID-PLAN", "texas_medicaid_plan": true}
	gone := obj{"kind": "medicare_advantage", "name": "Advantage", "member_id": "TEST-INACTIVE"}
	cases := []struct {
		what   string
		payers []any
		proof  string
		want   []string // who got a claim, in order
	}{
		{"old and new Medicare number", []any{medicare("PAID1"), medicare("PAID2")}, "", []string{"Medicare PAID1"}},
		{"the same card twice", []any{medicare("PAID1"), medicare("PAID1")}, "", []string{"Medicare PAID1"}},
		{"a person set the order", []any{medicare("PAID1"), medicare("PAID2")}, "asked", []string{"Medicare PAID1"}},
		{"the old number had ended", []any{medicare("INACTIVE"), medicare("PAID2")}, "", []string{"Medicare PAID2"}},
		{"the claim says the old number had ended", []any{medicare("GONE"), medicare("PAID2")}, "", []string{"Medicare GONE", "Medicare PAID2"}},
		{"two numbers, then Medicaid", []any{medicare("PAID1"), state, medicare("PAID2")}, "", []string{"Medicare PAID1", "Medicaid"}},
		{"Medicare and Advantage", []any{medicare("PAID1"), advantage}, "", []string{"Advantage"}},
		{"Medicare, and an Advantage plan that ended", []any{medicare("PAID1"), gone}, "", []string{"Medicare PAID1"}},
		{"the state and its plan", []any{state, plan}, "", []string{"Texas plan"}},
	}
	for i, c := range cases {
		w.take(fmt.Sprint("T", i), "", func(o obj) { o["payers"], o["payer_order_proof"] = c.payers, c.proof })
	}
	w.days(60)
	for i, c := range cases {
		s := w.see(fmt.Sprint("T", i))
		var got []string
		for _, k := range s.Claims {
			got = append(got, k.Payer)
		}
		if fmt.Sprint(got) != fmt.Sprint(c.want) || s.Stage != "finished" {
			t.Errorf("%s: %s %s, claims to %q, want %q (%+v)", c.what, s.Stage, s.Outcome, got, c.want, s.Waiting)
		}
	}
}

// The second payer compares its claim with the first one's answer, so the charges
// must be the same, also when Medicare counts whole miles and the first did not.
func TestSameChargeForEveryPayer(t *testing.T) {
	w := setup(t, pretend.Faults{})
	job := obj{"kind": "commercial", "name": "Job plan", "member_id": "TEST-PAID", "group_plan": obj{"from_current_employment": true, "employer_size": 50}}
	medicare := obj{"kind": "medicare", "name": "Medicare", "member_id": "TEST-PAID"}
	w.take("A", "", func(o obj) {
		o["mileage"], o["payers"] = obj{"charted_miles": 100.1}, []any{medicare, job}
		o["patient"].(obj)["medicare_basis"] = "age"
	})
	w.days(1)
	w.ok(w.sql(`UPDATE agencies SET prices_cents = prices_cents || '{"A0429":130000,"A0425":2500}' WHERE agency_id=$1`, w.agency)) // new prices from now on
	w.days(40)
	s := w.see("A")
	if len(s.Claims) != 2 || s.Claims[0].Payer != "Job plan" {
		t.Fatalf("%+v", s)
	}
	for _, c := range s.Claims {
		if c.ChargeCents != 115000+220220 {
			t.Errorf("%s was billed %d", c.Payer, c.ChargeCents)
		}
	}
	if n := w.count(`SELECT count(*) FROM claims WHERE agency_id=$1 AND payer->>'kind'='medicare' AND lines->1->>'quantity'='101.0'`); n != 1 {
		t.Error("Medicare did not get whole miles")
	}
}
