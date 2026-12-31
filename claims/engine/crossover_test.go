package engine

import (
	"strings"
	"testing"
)

func afterMedicare(kind string, lines ...AdjudicatedLine) Trip {
	trip := emergency()
	if kind == MedicareAdvantage {
		trip = advantage(trip)
	}
	next := medicaid(emergency()).Payers[0]
	trip.Payers = append([]Payer{trip.Payers[0]}, next)
	trip.Payers[0].Adjudication = &Adjudication{Date: "2026-12-10", Lines: lines}
	return trip
}

func denied(group, reason string) []AdjudicatedLine {
	first := emergency()
	first.Mileage.Charted = q("10")
	return []AdjudicatedLine{{"A0429", 0, []Adjustment{{group, reason, 115000}}}, {"A0425", 0, []Adjustment{{group, reason, 22000}}}}
}

func TestTexasMedicaidAfterMedicareIsPaper(t *testing.T) {
	ten := func(x Trip) Trip { x.Mileage.Charted = q("10"); return x }
	paid := []AdjudicatedLine{{"A0429", 92000, []Adjustment{{"PR", "2", 23000}}}, {"A0425", 17600, []Adjustment{{"PR", "2", 4400}}}}
	trip := ten(afterMedicare(Medicare, paid...))

	r := check(t, trip)
	if !r.PaperOnly || r.Claim != nil || len(r.Holds) != 1 || !strings.Contains(holds(r), "only on paper") {
		t.Fatalf("%v %s", r.PaperOnly, holds(r))
	}
	onPaper := func(b *Batch) { b.OnPaper = true }
	if r = check(t, trip, onPaper); r.PaperOnly || r.Claim == nil {
		t.Errorf("on paper: %s", holds(r))
	}

	// A plan passes nothing on, and its claims go by wire.
	if r = check(t, ten(afterMedicare(MedicareAdvantage, paid...))); r.Status != Ready || r.PaperOnly {
		t.Errorf("plan: %s", holds(r))
	}

	// Something else is wrong too, so paper alone does not help.
	other := trip
	other.Payers = append([]Payer{}, trip.Payers...)
	other.Payers[1].MemberID = ""
	if r = check(t, other); r.PaperOnly {
		t.Error("paper only, with another hold open")
	}
}

func TestMedicareDenialBeforeTexasMedicaid(t *testing.T) {
	onPaper := func(b *Batch) { b.OnPaper = true }
	trip := afterMedicare(Medicare, denied("CO", "50")...)
	trip.Mileage.Charted = q("10")
	r := check(t, trip)
	if r.PaperOnly || !strings.Contains(holds(r), "a judge has decided") || !strings.Contains(holds(r), string(trip.DateOfService.Add(365))) {
		t.Fatalf("%v %s", r.PaperOnly, holds(r))
	}
	trip.Answers = []Answer{{Question: DenialIsFinal, Basis: "judge's letter of 2026-12-12", AnsweredBy: "R. Quill", AnsweredOn: "2026-12-14"}}
	if r = check(t, trip, onPaper); strings.Contains(holds(r), "a judge has decided") || !noted(r, "denial is final") {
		t.Errorf("answered: %s", holds(r))
	}
	trip = afterMedicare(Medicare, denied("PR", "204")...)
	trip.Mileage.Charted = q("10")
	if r = check(t, trip, onPaper); strings.Contains(holds(r), "a judge has decided") || !noted(r, "has no benefit for this trip") {
		t.Errorf("no benefit: %s", holds(r))
	}
}

// Medicare paid the ride and not the miles: its share on the ride is still open.
func TestPartOfTheTripDenied(t *testing.T) {
	trip := afterMedicare(Medicare, AdjudicatedLine{"A0429", 92000, []Adjustment{{"PR", "2", 23000}}}, AdjudicatedLine{"A0425", 0, []Adjustment{{"CO", "50", 22000}}})
	trip.Mileage.Charted = q("10")
	if r := check(t, trip, func(b *Batch) { b.OnPaper = true }); strings.Contains(holds(r), "a judge has decided") {
		t.Error(holds(r))
	}
}

// The 365 days hold whatever Medicare took.
func TestOuterLimitAfterMedicare(t *testing.T) {
	trip := afterMedicare(Medicare, AdjudicatedLine{"A0429", 115000, nil}, AdjudicatedLine{"A0425", 22000, nil})
	trip.DateOfService, trip.Signature.SignedDate, trip.Mileage.Charted = "2026-01-05", "2026-01-05", q("10")
	if r := check(t, trip, func(b *Batch) { b.OnPaper = true }); r.FilingDeadline > "2027-01-05" || r.FilingDeadline == "" {
		t.Errorf("%s %s", r.FilingDeadline, holds(r))
	}
}
