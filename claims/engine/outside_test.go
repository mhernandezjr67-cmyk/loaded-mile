package engine

import "testing"

func outside(t Trip) Trip {
	t = advantage(t)
	t.Payers[0].Contract, t.Payers[0].NoContract = nil, T()
	return t
}

// Without a contract the plan works on Medicare's terms, and nobody types them in.
func TestAdvantagePlanWithoutAContract(t *testing.T) {
	x := outside(emergency())
	r := check(t, x, func(b *Batch) { b.Agencies[0].AcceptsAssignment = nil })
	if c := ready(t, r); r.FilingDeadline != x.DateOfService.Add(365) || c.AssignmentCode != "A" || !noted(r, "whether or not the agency has a contract") {
		t.Errorf("%s %+v", r.FilingDeadline, r.Notes)
	}
	x.Payers[0].NoContract = nil
	stops(t, check(t, x), "filing_deadline", "is not on file")

	planned := outside(discharge())
	stops(t, check(t, planned), "authorization", "is not on file") // only the plan can say
	planned.Payers[0].Contract = &Contract{Source: "call with the plan, 2026-12-10", AuthForNonEmergency: F()}
	if c := ready(t, check(t, planned)); c.PCSNote == "" {
		t.Error("Medicare's certification rule holds")
	}
	planned.PCS = nil
	stops(t, check(t, planned), "pcs", "No certification is on file")

	rides := outside(dialysis())
	rides.Payers[0].Contract = planned.Payers[0].Contract
	ready(t, check(t, rides))
	rides.PCS.SignedDate = rides.DateOfService.Add(-61)
	stops(t, check(t, rides), "pcs", "The limit is 60")

	other := outside(emergency()) // the mark means nothing for other plans
	other.Payers[0].Kind, other.Payers[0].FilingCode = Commercial, "CI"
	stops(t, check(t, other), "filing_deadline", "is not on file")
}
