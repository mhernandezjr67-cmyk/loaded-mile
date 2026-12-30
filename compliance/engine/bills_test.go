package engine_test

import (
	"slices"
	"strings"
	"testing"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

func goodBill() (engine.Trip, engine.PatientBill) {
	t := sample.Emergency("1").Trip
	return t, engine.PatientBill{BillID: "B-1", AgencyID: agency, TripID: t.TripID, ClaimID: "C-1", TestData: true, BillDate: "2027-02-01", AmountCents: 9000, FirstBilled: "2026-12-20",
		SentTo:   engine.Shows{LastName: "Pickering", FirstName: "Dale", BirthDate: "1944-07-15", DateOfService: sample.Day},
		Coverage: []engine.CoverageFact{{Kind: "medicare", Name: "Medicare Part B", Decision: "paid", PatientOwesCents: 9000, QMB: sample.No()}}}
}

func TestPatientBills(t *testing.T) {
	refusal := func(cause string) func(*engine.Trip, *engine.PatientBill) {
		return func(_ *engine.Trip, p *engine.PatientBill) {
			p.Coverage[0].Decision, p.Coverage[0].DenialCause, p.Coverage[0].PatientOwesCents = "denied", cause, 0
		}
	}
	kind := func(k string) func(*engine.Trip, *engine.PatientBill) {
		return func(_ *engine.Trip, p *engine.PatientBill) { p.Coverage[0].Kind = k }
	}
	for name, c := range map[string]struct {
		change      func(*engine.Trip, *engine.PatientBill)
		check, what string
		decision    string
	}{
		"what Medicare says is owed": {nil, "", "", "clear"},
		"less than what is owed":     {func(_ *engine.Trip, p *engine.PatientBill) { p.AmountCents = 100 }, "", "", "clear"},
		"the rest after a supplement paid": {func(_ *engine.Trip, p *engine.PatientBill) {
			p.Coverage = append(p.Coverage, engine.CoverageFact{Kind: "medicare_supplement", Decision: "paid", PatientOwesCents: 2000})
			p.AmountCents = 2000
		}, "", "", "clear"},
		"a private plan's figure": {kind("commercial"), "", "", "clear"},
		"nobody had coverage":     {func(_ *engine.Trip, p *engine.PatientBill) { p.Coverage, p.NoCoverage = nil, sample.Yes() }, "", "", "clear"},

		"another person":     {func(_ *engine.Trip, p *engine.PatientBill) { p.SentTo.LastName = "Pickerel" }, "right_person", "not the patient", "stop"},
		"another day":        {func(_ *engine.Trip, p *engine.PatientBill) { p.SentTo.DateOfService = "2026-12-15" }, "right_person", "date of service", "stop"},
		"no chart":           {func(_ *engine.Trip, p *engine.PatientBill) { p.TripID = "T-99" }, "right_person", "no chart", "stop"},
		"a patient who died": {func(tr *engine.Trip, _ *engine.PatientBill) { tr.Patient.DeathDate = "2027-01-02" }, "right_person", "estate", "review"},
		"a QMB patient":      {func(_ *engine.Trip, p *engine.PatientBill) { p.Coverage[0].QMB = sample.Yes() }, "patient_owes", "Qualified Medicare Beneficiary", "stop"},
		"Texas Medicaid":     {kind("texas_medicaid"), "patient_owes", "Texas Medicaid", "stop"},
		"Medicaid as the second plan": {func(_ *engine.Trip, p *engine.PatientBill) {
			p.Coverage = append(p.Coverage, engine.CoverageFact{Kind: "other_medicaid", Decision: "paid", PatientOwesCents: 9000})
		}, "patient_owes", "payment in full", "stop"},
		"a work injury":             {kind("workers_comp"), "patient_owes", "work injury", "stop"},
		"more than Medicare allows": {func(_ *engine.Trip, p *engine.PatientBill) { p.AmountCents = 9001 }, "patient_owes", "at most $90.00", "stop"},
		"already paid part of it":   {func(_ *engine.Trip, p *engine.PatientBill) { p.PaidCents = 5000 }, "patient_owes", "at most $40.00", "stop"},
		"the full charge":           {func(_ *engine.Trip, p *engine.PatientBill) { p.Coverage[0].Kind, p.AmountCents = "commercial", 185680 }, "patient_owes", "at most $90.00", "stop"},
		"the agency filed late":     {refusal("late_filing"), "patient_owes", "not the patient's debt", "stop"},
		"no authorization":          {refusal("no_authorization"), "patient_owes", "not the patient's debt", "stop"},
		"not necessary, no notice":  {refusal("not_medically_necessary"), "patient_owes", "signed no notice", "stop"},
		"not necessary, notice too late": {func(tr *engine.Trip, p *engine.PatientBill) {
			refusal("not_medically_necessary")(tr, p)
			p.Notice = &engine.Notice{Kind: "ABN", SignedDate: sample.Day.Add(1)}
		}, "patient_owes", "signed no notice", "stop"},
		"not necessary, with a notice": {func(tr *engine.Trip, p *engine.PatientBill) {
			refusal("not_medically_necessary")(tr, p)
			p.Notice = &engine.Notice{Kind: "ABN", SignedDate: sample.Day}
		}, "patient_owes", "A person must read it", "review"},
		"not covered":                  {refusal("not_covered"), "patient_owes", "must confirm", "review"},
		"nobody looked for coverage":   {func(_ *engine.Trip, p *engine.PatientBill) { p.Coverage = nil }, "patient_owes", "any coverage", "stop"},
		"the plan has not answered":    {func(_ *engine.Trip, p *engine.PatientBill) { p.Coverage[0].Decision = "waiting" }, "plans_decided", "has not decided", "stop"},
		"a bill is already out":        {func(_ *engine.Trip, p *engine.PatientBill) { p.OtherBills = []string{"B-0"} }, "already_billed", "B-0", "stop"},
		"the plan was billed too late": {func(_ *engine.Trip, p *engine.PatientBill) { p.FirstBilled = "2027-11-02" }, "billed_in_time", "2027-11-01", "stop"},
	} {
		t.Run(name, func(t *testing.T) {
			trip, p := goodBill()
			if c.change != nil {
				c.change(&trip, &p)
			}
			r := must[engine.BillCheckOut](t)(empty(t).BillCheck(engine.BillCheckIn{AsOf: "2027-02-01", Trips: []engine.Trip{trip}, Bills: []engine.PatientBill{p}})).Results[0]
			if r.Decision != c.decision {
				t.Errorf("it is %s, want %s: %v", r.Decision, c.decision, bad(r.Findings))
			}
			if c.check != "" && !slices.ContainsFunc(r.Findings, func(f engine.Finding) bool {
				return f.Check == c.check && f.Result == c.decision && strings.Contains(f.Why, c.what)
			}) {
				t.Errorf("%s should say %q: %v", c.check, c.what, bad(r.Findings))
			}
		})
	}
}

func TestTwoBillsForOneTripAndRelease(t *testing.T) {
	b := staffed(t)
	trip, one := goodBill()
	two := one
	two.BillID = "B-2"
	in := engine.BillCheckIn{AsOf: "2027-02-01", Trips: []engine.Trip{trip}, Bills: []engine.PatientBill{one, two}}
	out := must[engine.BillCheckOut](t)(b.BillCheck(in))
	if out.Counts != (engine.CheckCounts{Clear: 1, Stop: 1}) {
		t.Errorf("the second bill for one trip should stop: %+v", out.Counts)
	}
	trip.Patient.DeathDate = "2027-01-02"
	in = engine.BillCheckIn{AsOf: "2027-02-01", Trips: []engine.Trip{trip}, Bills: []engine.PatientBill{one}}
	must[engine.BillCheckOut](t)(b.BillCheck(in))
	r := engine.BillReleaseIn{AgencyID: agency, BillID: "B-1", Reason: "Addressed to the executor by name."}
	_, err := b.BillRelease(r)
	refused(t, err, "a person must do this")
	r.Signer = sample.Sign("maria")
	if got := must[engine.BillResult](t)(b.BillRelease(r)); !got.Released {
		t.Error("the bill was not released")
	}
	r.BillID = "B-2"
	_, err = b.BillRelease(r)
	refused(t, err, "not waiting for a person")
}
