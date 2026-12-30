package payments_test

import (
	"fmt"
	"regexp"
	"testing"
	"time"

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

// A big book must not slow the engine down: it once took time that grew with the
// square of the claims. This fails if that comes back.
func TestManyClaimsStayFast(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	small, large := bigBook(t, 4), bigBook(t, 16)
	took := func(in *payments.Input) time.Duration {
		best := time.Hour
		for range 3 {
			at := time.Now()
			if _, err := payments.Run(in); err != nil {
				t.Fatal(err)
			}
			best = min(best, time.Since(at))
		}
		return best
	}
	a, b := took(small), took(large)
	if b > a*10 { // four times the work; ten leaves room for a busy machine
		t.Errorf("%d claims took %v and %d took %v", len(small.Claims), a, len(large.Claims), b)
	}
}

// bigBook repeats the sample for many patients, under new numbers each time.
func bigBook(t testing.TB, copies int) *payments.Input {
	in, _ := load(t)
	out := &payments.Input{AsOf: in.AsOf, Agencies: in.Agencies, Payers: in.Payers, Approvers: in.Approvers}
	for n := range copies {
		x := func(s string) string {
			if s == "" {
				return s
			}
			return fmt.Sprintf("%s%02d", s, n)
		}
		text := func(s string) string {
			s = regexp.MustCompile(`LM\d{5}`).ReplaceAllStringFunc(s, x)
			return regexp.MustCompile(`TR\d{6}`).ReplaceAllStringFunc(s, x)
		}
		for _, p := range in.Patients {
			p.PatientID = x(p.PatientID)
			out.Patients = append(out.Patients, p)
		}
		for _, v := range in.Trips {
			v.TripID, v.PatientID, v.RoundTripID = x(v.TripID), x(v.PatientID), x(v.RoundTripID)
			v.Documents = append([]payments.Document{}, v.Documents...)
			for i := range v.Documents {
				v.Documents[i].DocumentID = x(v.Documents[i].DocumentID)
			}
			out.Trips = append(out.Trips, v)
		}
		for _, c := range in.Claims {
			c.ClaimID, c.PatientID = x(c.ClaimID), x(c.PatientID)
			c.Lines = append([]payments.ClaimLine{}, c.Lines...)
			for i := range c.Lines {
				c.Lines[i].TripID = x(c.Lines[i].TripID)
			}
			out.Claims = append(out.Claims, c)
		}
		for _, d := range in.Deposits {
			d.DepositID, d.Trace = x(d.DepositID), text(d.Trace)
			out.Deposits = append(out.Deposits, d)
		}
		for _, f := range in.PaymentFiles {
			out.PaymentFiles = append(out.PaymentFiles, payments.PaymentFile{FileName: x(f.FileName), Content: text(f.Content)})
		}
	}
	return out
}
