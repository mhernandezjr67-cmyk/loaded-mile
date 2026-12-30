package payments_test

import (
	"testing"

	"loadedmile/demo/payments"
)

// Only a person on the approvers list can approve, and only what they may.
func TestOnlyListedPeopleApprove(t *testing.T) {
	try := func(person string) (acted int, refused bool) {
		in, _ := scene(t, "paid-once", "paid-twice")
		o := run(t, in)
		for _, a := range o.Approvals {
			if a.Type == "refund" {
				in.Decisions = append(in.Decisions, payments.Decision{ApprovalID: a.ApprovalID, Decision: "approve", Person: person, Date: in.AsOf, AmountCents: a.AmountCents})
			}
		}
		if len(in.Decisions) == 0 {
			t.Fatal("a payment sent twice should ask for a refund")
		}
		in.State = o.State
		o = run(t, in)
		for _, x := range o.Exceptions {
			refused = refused || x.Code == "decision_refused"
		}
		return len(o.State.Actions), refused
	}
	if n, refused := try("D. Biller"); n == 0 || refused {
		t.Error("D. Biller may approve refunds")
	}
	for _, who := range []string{"R. Clerk", "autopilot", "d. biller", "system", ""} {
		if n, refused := try(who); n != 0 || !refused {
			t.Errorf("%q approved a refund", who)
		}
	}
}

// Two checks in one deposit balance together, and a missing cent shows once.
func TestSeveralChecksInOneDeposit(t *testing.T) {
	for _, gap := range []int64{0, -1} {
		in, c := scene(t, "patient-share", "second-payer")
		o := run(t, in)
		if len(o.Payments) != 2 || o.Payments[0].AgencyID != o.Payments[1].AgencyID {
			t.Fatal("the sample changed: this needs two payments to one agency")
		}
		a, b := o.Payments[0], o.Payments[1]
		in.Deposits = []payments.Deposit{{DepositID: "BOX1", AgencyID: a.AgencyID, Date: a.Date, AmountCents: a.PaymentCents + b.PaymentCents + gap, Traces: []string{a.Trace, b.Trace}}}
		o = run(t, in)
		var off, bank int64
		for _, p := range o.Payments {
			off, bank = off+p.BankOffByCents, bank+p.DepositCents
			want := "balanced"
			if gap != 0 {
				want = "out_of_balance"
			}
			if p.DepositID != "BOX1" || p.Status != want {
				t.Errorf("gap %d: payment %s is %s in deposit %q", gap, p.Trace, p.Status, p.DepositID)
			}
		}
		if off != gap || bank != a.PaymentCents+b.PaymentCents+gap {
			t.Errorf("gap %d: bank shows %d, off by %d", gap, bank, off)
		}
		if (billed(o, c[0]) != 0) != (gap == 0) {
			t.Errorf("gap %d: the patient is billed only once the bank agrees", gap)
		}
	}
}
