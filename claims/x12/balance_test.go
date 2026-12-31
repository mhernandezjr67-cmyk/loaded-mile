package x12_test

import (
	"strings"
	"testing"

	"loadedmile/claims/engine"
	"loadedmile/claims/x12"
)

// secondary is a claim after an insurer that has answered line by line.
func secondary(t *testing.T) *engine.Claim {
	t.Helper()
	c := *claims(t)[0]
	first := c.Payer
	first.Position, first.Kind, first.Name, first.OfficeAllyID, first.FilingCode = "P", engine.Commercial, "Pretend Health", "t0009x", "CI"
	a := &engine.Adjudication{Date: "2026-12-28"}
	for i, l := range c.Lines {
		took := []engine.Adjustment{{Group: "CO", Reason: "45", AmountCents: 1000}, {Group: "PR", Reason: "2", AmountCents: 500}, {Group: "PR", Reason: "1", AmountCents: int64(100 * (i + 1))}}
		a.Lines = append(a.Lines, engine.AdjudicatedLine{HCPCS: l.HCPCS, PaidCents: l.ChargeCents - 1500 - int64(100*(i+1)), Adjustments: took})
	}
	first.Adjudication = a
	c.Payer.Position, c.OtherPayers = "S", []engine.ClaimPayer{first}
	return &c
}

func faults(t *testing.T, body string) string {
	t.Helper()
	f, err := x12.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, set := range f.Transactions() {
		for _, e := range x12.CheckSet(f, set) {
			out = append(out, e.Segment+e.Element+" "+e.Loop+" "+e.Value)
		}
	}
	return strings.Join(out, ", ")
}

func TestAmountsAddUp(t *testing.T) {
	c := secondary(t)
	body := write(t, c)
	if s := faults(t, body); s != "" {
		t.Error(s)
	}
	paid := c.OtherPayers[0].Adjudication.Lines[0].PaidCents + c.OtherPayers[0].Adjudication.Lines[1].PaidCents
	contains(t, body, "AMT*D*"+engine.Dollars(paid), "AMT*EAF*6", "AMT*EAF*7", "NM1*PR*2*PRETEND HEALTH*****PI*T0009X")
	for what, x := range map[string][3]string{
		"the insurer's total":   {"AMT*D*" + engine.Dollars(paid), "AMT*D*" + engine.Dollars(paid-1), "AMT2 2320"},
		"a payment on a line":   {"SVD*T0009X*" + engine.Dollars(c.OtherPayers[0].Adjudication.Lines[0].PaidCents), "SVD*T0009X*7", "SVD2 2430"},
		"a reason":              {"CAS*CO*45*10~", "CAS*CO*45*11~", "SVD2 2430"},
		"what the patient owes": {"AMT*EAF*6~", "AMT*EAF*5~", "AMT2 2430"},
		"another insurer":       {"PI*T0009X", "PI*T0008X", "SVD1 2430"},
	} {
		if !strings.Contains(body, x[0]) {
			t.Fatalf("%s: no %s in %s", what, x[0], body)
		}
		if got := faults(t, strings.Replace(body, x[0], x[1], 1)); !strings.Contains(got, x[2]) {
			t.Errorf("%s: want %s, got %q", what, x[2], got)
		}
	}
}
