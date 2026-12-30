package engine_test

import (
	"slices"
	"strings"
	"testing"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

func day(n int) engine.Date { return engine.Date("2027-01-01").Add(n) }

// CMS worked these out itself in the preamble to the rule (89 FR 97710): start on
// day 10 and 50 days are left; start 20 days after and 40 are left.
func TestSixtyDayClockMatchesCMS(t *testing.T) {
	pause := func(from, to int) engine.Pause { return engine.Pause{From: day(from), To: day(to)} }
	for name, c := range map[string]struct {
		pauses []engine.Pause
		want   engine.Date
	}{
		"nobody looks for more":                  {nil, day(60)},
		"starts on day 10, ends on day 100":      {[]engine.Pause{pause(10, 100)}, day(150)},
		"starts on day 10, runs to day 180":      {[]engine.Pause{pause(10, 180)}, day(230)},
		"starts 20 days after, ends on day 90":   {[]engine.Pause{pause(20, 90)}, day(130)},
		"starts the same day, runs to day 180":   {[]engine.Pause{pause(0, 180)}, day(240)},
		"starts after the 60 days are gone":      {[]engine.Pause{pause(61, 180)}, day(60)},
		"two pauses that overlap count once":     {[]engine.Pause{pause(10, 50), pause(30, 70)}, day(120)},
		"a pause with no end":                    {[]engine.Pause{{From: day(5)}}, ""},
		"no end, but the time ran out before it": {[]engine.Pause{{From: day(60)}}, day(60)},
	} {
		if got := engine.RunOut(day(0), c.pauses); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// owe opens an overpayment and has Sam mark it owed on day 0.
func owe(t *testing.T, b *engine.Book, kind string) engine.OverpaymentView {
	t.Helper()
	amount := int64(50000)
	v := must[engine.OverpaymentView](t)(b.OverpaymentOpen(engine.OverpaymentOpenIn{AsOf: day(0), AgencyID: agency, ClaimID: "OLD-1", PayerKind: kind, PayerName: "The payer", FoundBy: "a biller", Cause: "Billed ALS for BLS care", PaidOn: "2026-05-01", AmountCents: &amount}))
	if v.Status != "looking" || v.Clock.DueDate != "" {
		t.Errorf("before a person decides it should have no due date: %+v", v.Clock)
	}
	return step(t, b, v.OverpaymentID, "owed", day(0), nil)
}

func step(t *testing.T, b *engine.Book, id, what string, on engine.Date, more func(*engine.OverpaymentStepIn)) engine.OverpaymentView {
	t.Helper()
	v, err := tryStep(b, id, what, on, more)
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	return v
}

func tryStep(b *engine.Book, id, what string, on engine.Date, more func(*engine.OverpaymentStepIn)) (engine.OverpaymentView, error) {
	in := engine.OverpaymentStepIn{Signer: sample.Sign("sam"), AsOf: on, OverpaymentID: id, Step: what, What: "Looked at the charts."}
	if more != nil {
		more(&in)
	}
	return b.OverpaymentStep(in)
}

func total(cents int64) func(*engine.OverpaymentStepIn) {
	return func(in *engine.OverpaymentStepIn) { in.AmountCents, in.HowCounted = &cents, "Each claim was repriced." }
}

func approve(t *testing.T, b *engine.Book, person, id string) engine.Approval {
	t.Helper()
	for _, a := range must[engine.ApprovalsOut](t)(b.Approvals(engine.ApprovalsIn{})).Approvals {
		if a.ApprovalID == id {
			return must[engine.Approval](t)(b.Approve(engine.ApproveIn{Signer: sample.Sign(person), ApprovalID: id, SHA256: a.SHA256, Acknowledge: a.Acknowledge}))
		}
	}
	t.Fatalf("%s is not waiting", id)
	return engine.Approval{}
}

func TestOverpaymentFromFindingToRefund(t *testing.T) {
	b := staffed(t)
	id := owe(t, b, "medicare").OverpaymentID
	see := func(on engine.Date) engine.Clock {
		return must[engine.OverpaymentsOut](t)(b.Overpayments(engine.OverpaymentsIn{AsOf: on})).Overpayments[0].Clock
	}
	if c := see(day(20)); c.DueDate != day(60) || *c.DaysLeft != 40 || c.Paused {
		t.Errorf("40 days should be left: %+v", c)
	}
	step(t, b, id, "investigation_start", day(10), nil)
	if c := see(day(30)); c.DueDate != day(230) || !c.Paused || c.IfNoPause != day(60) || c.IfEndsToday != day(80) {
		t.Errorf("while it is looked into: %+v", c)
	}
	if c := see(day(75)); !strings.Contains(c.Words, "nothing has been recorded for 65 days") {
		t.Errorf("a quiet investigation should be called out: %q", c.Words)
	}
	step(t, b, id, "investigation_step", day(40), nil)
	_, err := tryStep(b, id, "investigation_end", day(100), nil)
	refused(t, err, "whole amount is known")
	step(t, b, id, "investigation_end", day(100), total(120000))
	if c := see(day(100)); c.DueDate != day(150) || c.Paused || *c.DaysLeft != 50 {
		t.Errorf("50 days should be left, as in CMS's example: %+v", c)
	}
	if c := see(day(151)); *c.DaysLeft != -1 || !strings.Contains(c.Words, "1 day late") || !slices.Contains(c.Sources, "keeping-it") {
		t.Errorf("a missed deadline: %+v", c)
	}

	// The money may not be marked as returned until a person approves this refund.
	give := func(in *engine.OverpaymentStepIn) { in.Method, in.What = "check to the contractor", "check 1001" }
	_, err = tryStep(b, id, "returned", day(110), give)
	refused(t, err, "must approve the refund")
	v := step(t, b, id, "draft_refund", day(110), give)
	first := v.ApprovalID
	_, err = b.Approve(engine.ApproveIn{Signer: sample.Sign("maria"), ApprovalID: first, SHA256: v.File})
	refused(t, err, `"refunds" permission`)
	_, err = b.Approve(engine.ApproveIn{Signer: sample.Sign("sam"), ApprovalID: first, SHA256: "something else"})
	refused(t, err, "does not match")
	approve(t, b, "sam", first)

	// A new amount needs a new approval. The old one no longer counts.
	v = step(t, b, id, "draft_refund", day(111), func(in *engine.OverpaymentStepIn) { give(in); total(130000)(in) })
	_, err = tryStep(b, id, "returned", day(112), give)
	refused(t, err, "must approve the refund")
	approve(t, b, "sam", v.ApprovalID)
	if v = step(t, b, id, "returned", day(112), give); v.Status != "returned" || v.Proof != "check 1001" {
		t.Errorf("after the refund: %+v", v)
	}
	if n := len(must[engine.OverpaymentsOut](t)(b.Overpayments(engine.OverpaymentsIn{})).Overpayments); n != 0 {
		t.Errorf("%d overpayments are still open", n)
	}
}

func TestDeadlinesByPayer(t *testing.T) {
	b := staffed(t)
	for kind, unverified := range map[string]string{"texas_medicaid": "U-return-medicaid", "medicare_advantage": "U-return-advantage", "commercial": "U-return-plans", "patient": "U-return-plans"} {
		id := owe(t, b, kind).OverpaymentID
		v := step(t, b, id, "investigation_start", day(10), nil)
		if v.Clock.DueDate != day(60) || v.Clock.Paused || !slices.Contains(v.Clock.Unverified, unverified) {
			t.Errorf("%s should have 60 days, no pause and %s: %+v", kind, unverified, v.Clock)
		}
	}
}

func TestSelfDisclosurePausesTheClock(t *testing.T) {
	b := staffed(t)
	id := owe(t, b, "medicare").OverpaymentID
	kind := func(k string) func(*engine.OverpaymentStepIn) {
		return func(in *engine.OverpaymentStepIn) { in.PauseKind = k }
	}
	_, err := tryStep(b, id, "pause_start", day(5), kind("because we are busy"))
	refused(t, err, "pause_kind")
	if c := step(t, b, id, "pause_start", day(15), kind("oig_self_disclosure")).Clock; !c.Paused || c.DueDate != "" {
		t.Errorf("OIG has the disclosure, so there is no due date yet: %+v", c)
	}
	if c := step(t, b, id, "pause_end", day(215), kind("oig_self_disclosure")).Clock; c.Paused || c.DueDate != day(260) {
		t.Errorf("45 days were left when the pause began: %+v", c)
	}
}

func TestOldMoneyAndNotOwed(t *testing.T) {
	b := staffed(t)
	v := must[engine.OverpaymentView](t)(b.OverpaymentOpen(engine.OverpaymentOpenIn{AsOf: day(0), AgencyID: agency, PayerKind: "medicare", PayerName: "Medicare", FoundBy: "a biller", Cause: "Paid twice", PaidOn: "2020-12-31"}))
	if c := step(t, b, v.OverpaymentID, "owed", day(0), nil).Clock; !strings.Contains(c.Words, "more than 6 years") {
		t.Errorf("money from more than six years ago: %q", c.Words)
	}
	v = must[engine.OverpaymentView](t)(b.OverpaymentOpen(engine.OverpaymentOpenIn{AsOf: day(0), AgencyID: agency, PayerKind: "medicare", PayerName: "Medicare", FoundBy: "a biller", Cause: "Looks high"}))
	if c := must[engine.OverpaymentsOut](t)(b.Overpayments(engine.OverpaymentsIn{AsOf: day(45)})).Overpayments; !strings.Contains(c[1].Clock.Words, "Nobody has decided in 45 days") {
		t.Errorf("nobody has looked for 45 days: %q", c[1].Clock.Words)
	}
	if v = step(t, b, v.OverpaymentID, "not_owed", day(3), nil); v.Status != "not_owed" || v.Reason == "" {
		t.Errorf("it was found not owed: %+v", v)
	}
	_, err := tryStep(b, v.OverpaymentID, "owed", day(4), nil)
	refused(t, err, "not owed")
}

func TestCreditsFromThePaymentsEngine(t *testing.T) {
	b := staffed(t)
	in := engine.OverpaymentImportIn{AsOf: day(0), Payers: map[string]string{"MCARE": "medicare"}, Credits: []engine.PaymentsCredit{
		{AgencyID: agency, ClaimID: "P-1", Owner: "MCARE", AmountCents: 12000, Why: "Paid twice.", Status: "refund_proposed"},
		{AgencyID: agency, ClaimID: "P-2", Owner: "patient", AmountCents: 900, Why: "Paid more than owed.", Status: "refund_proposed"},
	}}
	if n := len(must[engine.OverpaymentsOut](t)(b.OverpaymentImport(in)).Overpayments); n != 2 {
		t.Errorf("two credits opened %d overpayments", n)
	}
	if n := len(must[engine.OverpaymentsOut](t)(b.OverpaymentImport(in)).Overpayments); n != 0 {
		t.Errorf("importing the same credits again opened %d more", n)
	}
	in.Credits[0].ClaimID, in.Payers = "P-3", nil
	_, err := b.OverpaymentImport(in)
	refused(t, err, "say who paid")
}
