package payments_test

import (
	"fmt"
	"regexp"
	"strings"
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

// One deposit held three checks and the file of one never came. The bank line
// names that check, so a person can ask for it.
func TestTheCheckWithoutAFileIsNamed(t *testing.T) {
	in, _ := scene(t, "patient-share", "second-payer")
	o := run(t, in)
	a, b := o.Payments[0], o.Payments[1]
	in.Deposits = []payments.Deposit{{DepositID: "BOX1", AgencyID: a.AgencyID, Date: a.Date, AmountCents: a.PaymentCents + b.PaymentCents + 36863, Traces: []string{a.Trace, "LOST7", b.Trace}}}
	in.AsOf = later(t, a.Date, 30)
	o = run(t, in)
	why := ""
	for _, x := range o.Exceptions {
		if x.Code == "bank_does_not_match" {
			why += x.Why
		}
	}
	if !strings.Contains(why, "$368.63 more") || !strings.Contains(why, "LOST7") {
		t.Errorf("the lost check is not named: %q", why)
	}
	lost := 0
	for _, x := range o.Missing {
		if x.Kind == "deposit_without_file" {
			lost++
			if x.Reference != "LOST7" || x.AmountCents != 36863 || x.AgencyID != a.AgencyID {
				t.Errorf("%+v", x)
			}
		}
	}
	if lost != 1 {
		t.Errorf("%d missing files listed, want 1", lost)
	}
}

// An appeal that is out is not given up because the last day to send one passed,
// and not at all while money of that payer lies in the bank without its file.
func TestAnAppealThatIsOutIsNotGivenUp(t *testing.T) {
	in, c := scene(t, "necessity-appeal")
	o := run(t, in)
	letter := approval(o, c[0], "appeal")
	if letter == nil {
		t.Fatal("the sample changed: this needs an appeal")
	}
	sent := in.AsOf
	o = next(t, in, o, payments.Decision{ApprovalID: letter.ApprovalID, Decision: "approve", Person: "D. Biller", Date: sent, AmountCents: letter.AmountCents})
	in.State, in.Decisions = o.State, nil
	in.Policy = &payments.Policy{UnderpaymentToleranceCents: 1, DepositWaitDays: 5, DisputeWaitDays: 60}
	d := o.Denials[0]
	for i := range in.Payers {
		if in.Payers[i].PayerID == d.PayerID { // the last day was the day it went
			for in.Payers[i].AppealDays = 1; later(t, d.Date, in.Payers[i].AppealDays) < sent; in.Payers[i].AppealDays++ {
			}
		}
	}
	for _, x := range []struct {
		days       int
		bank       int64
		want, says string
	}{
		{30, 0, "appeal", ""},
		{61, 0, "write_off_review", "no answer in 61 days"},
		{61, 64772, "person_review", "$647.72"},
	} {
		in.AsOf, in.Deposits = later(t, sent, x.days), nil
		if x.bank > 0 {
			in.Deposits = []payments.Deposit{{DepositID: "WON", AgencyID: d.AgencyID, PayerID: d.PayerID, Date: later(t, sent, 40), AmountCents: x.bank, Trace: "NOFILE"}}
		}
		o := run(t, in)
		got := o.Denials[0]
		if got.Action != x.want || !strings.Contains(got.Why, x.says) {
			t.Errorf("after %d days with %d in the bank: %s, %q", x.days, x.bank, got.Action, got.Why)
		}
		if off := approval(o, c[0], "write_off"); (off != nil) != (x.want == "write_off_review") {
			t.Errorf("after %d days with %d in the bank: write-off %v", x.days, x.bank, off)
		}
	}
}

func later(t testing.TB, day string, n int) string {
	t.Helper()
	d, err := time.Parse(time.DateOnly, day)
	if err != nil {
		t.Fatal(err)
	}
	return d.AddDate(0, 0, n).Format(time.DateOnly)
}
