package engine

import "testing"

func hurtAtWork(t Trip) Trip {
	t.Mileage = Mileage{Charted: q("9.3")}
	t.Accident = &Accident{Kind: "work", Date: t.DateOfService}
	t.Payers = []Payer{{Kind: WorkersComp, Name: "Lone Star Sample Mutual", OfficeAllyID: "TESTWC", MemberID: "000001234", Active: T(), CoversThisInjury: T(), TexasRegulated: T(),
		ClaimNumber: "WC-26-0099", Employer: &Employer{Name: "Pretend Pipe & Supply", Address: tx}}}
	return t
}

// The state's rules are the terms, so no contract is asked for.
func TestTexasWorkersCompensation(t *testing.T) {
	x := hurtAtWork(emergency())
	r := check(t, x, func(b *Batch) { b.Agencies[0].AcceptsAssignment = nil })
	c := ready(t, r)
	if r.FilingDeadline != x.DateOfService.Add(95) || c.Payer.FilingCode != "WC" || c.Payer.Employer == nil || c.Payer.ClaimNumber != "WC-26-0099" || c.AssignmentCode != "A" {
		t.Errorf("%s %+v", r.FilingDeadline, c.Payer)
	}
	for want, change := range map[string]func(*Trip){
		"employer's name and address on": func(x *Trip) { x.Payers[0].Employer = nil },
		"employer's address needs":       func(x *Trip) { x.Payers[0].Employer = &Employer{Name: "Pretend Pipe"} },
		"date of the injury":             func(x *Trip) { x.Accident = nil },
	} {
		y := hurtAtWork(emergency())
		change(&y)
		stops(t, check(t, y), "claim_data", want)
	}
	y := hurtAtWork(emergency())
	y.Payers[0].ClaimNumber, y.Payers[0].MemberID = "", ""
	if r = check(t, y); !r.PaperOnly {
		t.Errorf("%s", holds(r))
	}
	if r = check(t, y, func(b *Batch) { b.OnPaper = true }); r.Status != Ready || !noted(r, "claim number is not on file") || !noted(r, "Social Security number") {
		t.Errorf("%s %+v", holds(r), r.Notes)
	}
	y = hurtAtWork(discharge())
	y.PCS = nil
	if r = check(t, y); r.Status != Ready || !noted(r, "before the next one") {
		t.Errorf("%s", holds(r))
	}
	y = hurtAtWork(emergency()) // another state's, or the Federal government's
	y.Payers[0].TexasRegulated = nil
	stops(t, check(t, y), "filing_deadline", "is not on file")
}
