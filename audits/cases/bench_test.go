package cases

import (
	"fmt"
	"testing"
)

func BenchmarkBrief(b *testing.B) {
	c := &Case{AgencyID: "A", CaseID: "B", Name: "x", Kind: "outside", Reviewer: "rac", Payer: "medicare"}
	f := []Finding{}
	for i := range 40 {
		c.Claims = append(c.Claims, Claim{ClaimID: fmt.Sprint("C", i), PaidCents: 30000 + int64(i)})
		x := Finding{ClaimID: fmt.Sprint("C", i), Outcome: "allowed"}
		if i%3 == 0 {
			x.Outcome, x.OverCents = "denied", 30000+int64(i)
		}
		f = append(f, x)
	}
	for _, e := range []Event{{Type: "results", On: "2026-12-01", Findings: f}, {Type: "demanded", On: "2026-12-10", Cents: 8000000, Sample: &Sample{Strata: []Stratum{{Units: 900, PaidCents: 27000000}}}}} {
		if err := c.Take(e, "2027-01-01"); err != nil {
			b.Fatal(err)
		}
	}
	for b.Loop() {
		c.Brief("2027-01-01")
	}
}
