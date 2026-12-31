package payments_test

import (
	"fmt"
	"strings"
	"testing"

	"loadedmile/demo/payments"
)

// keepBack makes a payer keep money back from its last payment file, for one claim.
func keepBack(in *payments.Input, ref string, cents int64) {
	f, d := &in.PaymentFiles[len(in.PaymentFiles)-1], &in.Deposits[len(in.Deposits)-1]
	out := []string{}
	for _, s := range strings.Split(f.Content, "~") {
		switch {
		case strings.HasPrefix(s, "BPR*"):
			s = strings.Replace(s, "*"+usd(d.AmountCents)+"*", "*"+usd(d.AmountCents-cents)+"*", 1)
		case strings.HasPrefix(s, "SE*"):
			var n int
			_, _ = fmt.Sscanf(s, "SE*%d*", &n)
			out = append(out, fmt.Sprintf("PLB*1999999999*20261231*WO:%s*%s", ref, usd(cents)))
			s = fmt.Sprintf("SE*%d*0001", n+1)
		}
		out = append(out, s)
	}
	f.Content = strings.Join(out, "~")
	d.AmountCents -= cents
}

// twice is a claim that a payer paid two times, and another one it paid after that.
func twice() *payments.Input {
	in := pair(payments.Payer{Kind: "commercial"}, payments.Payer{Kind: "commercial"})
	c, tr := in.Claims[0], in.Trips[0]
	c.Coverages = c.Coverages[:1]
	in.Claims[0] = c
	c.ClaimID, tr.TripID = "C2", "T2"
	c.Lines = append([]payments.ClaimLine{}, c.Lines...)
	for i := range c.Lines {
		c.Lines[i].TripID = "T2"
	}
	tr.Documents = append([]payments.Document{}, tr.Documents...)
	for i := range tr.Documents {
		tr.Documents[i].DocumentID += "-2"
	}
	in.Claims, in.Trips = append(in.Claims, c), append(in.Trips, tr)
	answer(in, said{payer: "ONE", day: "2026-02-01", status: "1", number: "C1", payerNo: "PLAN001", base: 80000, miles: 16000, baseWhy: "CO-45:20000", milesWhy: "CO-45:4000"})
	answer(in, said{payer: "ONE", day: "2026-02-15", status: "1", number: "C1", payerNo: "PLAN001R", base: 80000, miles: 16000, baseWhy: "CO-45:20000", milesWhy: "CO-45:4000"})
	return in
}

// A payer that keeps a second payment back from a later one has its money.
// Asking a person to refund it as well would pay it back twice.
func TestExtraMoneyKeptBackIsNotRefunded(t *testing.T) {
	in := twice()
	o := run(t, in)
	if a := account(o, "C1"); a.PayerCreditCents != 96000 || approval(o, "C1", "refund") == nil {
		t.Fatalf("paid twice: %+v", a)
	}
	for _, x := range []struct {
		name       string
		kept, left int64
		kinds      string
	}{{"all of it", 96000, 0, "duplicate_recovered"}, {"a part", 60000, 36000, "duplicate_recovered"}, {"too much", 100000, 0, "duplicate_recovered withheld_without_reversal"}} {
		in := twice()
		answer(in, said{payer: "ONE", day: "2026-03-01", status: "1", number: "C2", payerNo: "PLAN002", base: 100000, miles: 20000})
		keepBack(in, "PLAN001R C1", x.kept)
		o := run(t, in)
		a, p := account(o, "C1"), approval(o, "C1", "refund")
		if a.PayerCreditCents != x.left || a.PayerPaidCents != 96000+x.left || (p != nil) != (x.left > 0) || p != nil && p.AmountCents != x.left {
			t.Errorf("%s: %+v, refund %+v", x.name, a, p)
		}
		kinds := []string{}
		var sum int64
		for _, b := range o.Takebacks {
			kinds, sum = append(kinds, b.Kind), sum+b.AmountCents
		}
		if strings.Join(kinds, " ") != x.kinds || sum != x.kept {
			t.Errorf("%s: takebacks %+v", x.name, o.Takebacks)
		}
		if b := account(o, "C2"); b.PayerPaidCents != 120000 {
			t.Errorf("%s: the other claim was paid in full: %+v", x.name, b)
		}
	}
}

// Money kept back for a claim that was paid once is a dispute, not a credit.
func TestMoneyKeptBackWithoutAReasonIsReported(t *testing.T) {
	in := twice()
	in.PaymentFiles, in.Deposits = in.PaymentFiles[:1], in.Deposits[:1]
	answer(in, said{payer: "ONE", day: "2026-03-01", status: "1", number: "C2", payerNo: "PLAN002", base: 100000, miles: 20000})
	keepBack(in, "PLAN001", 96000)
	o := run(t, in)
	if len(o.Takebacks) != 1 || o.Takebacks[0].Kind != "withheld_without_reversal" || o.Takebacks[0].ClaimID != "C1" || o.Takebacks[0].RespondBy != "2026-04-30" {
		t.Errorf("%+v", o.Takebacks)
	}
	if a := account(o, "C1"); a.PayerCreditCents != 0 || a.PayerPaidCents != 96000 {
		t.Errorf("%+v", a)
	}
}

// A bank puts a deposit right, or takes one back, with a second line.
func TestDepositInMoreThanOneLine(t *testing.T) {
	for _, x := range []struct {
		name   string
		lines  []int64
		status string
		bank   int64
		alone  int // lines nothing explains
	}{
		{"one line", []int64{96000}, "balanced", 96000, 0},
		{"short, then the rest", []int64{95000, 1000}, "balanced", 96000, 0},
		{"short, and the rest never comes", []int64{95000}, "out_of_balance", 95000, 0},
		{"too much, then taken back", []int64{97000, -1000}, "balanced", 96000, 0},
		{"the payment bounced", []int64{96000, -96000}, "out_of_balance", 0, 0},
		{"the same line twice", []int64{96000, 96000}, "balanced", 96000, 1},
	} {
		in := twice()
		in.PaymentFiles, in.Deposits = in.PaymentFiles[:1], in.Deposits[:1]
		d := in.Deposits[0]
		in.Deposits = nil
		for i, n := range x.lines {
			d.DepositID, d.AmountCents = fmt.Sprint("D", i), n
			in.Deposits = append(in.Deposits, d)
		}
		o := run(t, in)
		alone := 0
		for _, m := range o.Missing {
			if m.Kind == "deposit_without_file" {
				alone++
			}
		}
		if p := o.Payments[0]; p.Status != x.status || p.DepositCents != x.bank || alone != x.alone {
			t.Errorf("%s: %s with %d in the bank, %d lines alone", x.name, p.Status, p.DepositCents, alone)
		}
	}
}
