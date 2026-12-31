package world

import "testing"

// A world that crosses New Year pays each ride at the prices of its day, and
// people who changed their plan have the new one from the first of January on.
func TestNewYear(t *testing.T) {
	if day := Make(1, 2000).NewYear(); day != "" {
		t.Errorf("2026 alone crosses %s", day)
	}
	w := MakeFrom(5, 20000, "2026-07-01")
	if w.NewYear() != "2027-01-01" || w.Last != "2027-06-30" {
		t.Fatalf("from %s to %s, new year %q", w.First, w.Last, w.NewYear())
	}
	type person struct{ id string }
	before, after := map[person]Cover{}, map[person]Cover{}
	paid := map[bool]map[int64]int{false: {}, true: {}}
	late := 0
	for _, x := range w.Trips {
		if x.Date < w.First || x.Date > w.Last {
			t.Fatalf("%s is on %s", x.TripID, x.Date)
		}
		next := x.Date >= w.NewYear()
		if len(x.Patient.Covers) > 0 {
			if k := (person{x.Patient.PatientID}); next {
				after[k] = x.Patient.Covers[0]
			} else {
				before[k] = x.Patient.Covers[0]
			}
		}
		if x.Origin.Town.key() == "0441218 urban" && x.Code == "A0429" {
			base, _ := medicareAllowed(x.Code, x.Origin.Town.key(), x.Date, 0, false)
			paid[next][base]++
		}
		if next && x.Deductible > 28300 && x.Covers[0].Payer.Kind == "medicare" {
			late++
		}
		if x.Deductible > 29200 && x.Covers[0].Payer.Kind == "medicare" {
			t.Errorf("%s: a deductible of %d", x.TripID, x.Deductible)
		}
	}
	changed, same := 0, 0
	for k, c := range after {
		if b, ok := before[k]; ok && b.Member != c.Member {
			changed++
		} else if ok {
			same++
		}
	}
	if changed == 0 || changed > same/5 {
		t.Errorf("%d people changed their insurance and %d kept it", changed, same)
	}
	if len(paid[false]) != 1 || paid[false][46213] == 0 || len(paid[true]) != 1 || paid[true][47035] == 0 {
		t.Errorf("prices: %v", paid)
	}
	for _, p := range w.Payers {
		list := w.Contracts(p, w.Agencies[0])
		if p.Kind == "medicare" && (len(list) != 2 || list[0].To != "2026-12-31" || list[1].From != "2027-01-01") {
			t.Errorf("Medicare's prices: %+v", list)
		}
	}
	d := w.Members()
	for p, list := range d.of {
		for _, x := range list {
			if x.to != "" && x.from > x.to && x.p.Kind != "medicare" {
				t.Errorf("%s: %s from %s to %s", p.PatientID, x.p.PayerID, x.from, x.to)
			}
		}
	}
	t.Logf("%d changed, %d kept, %d large deductibles, %v", changed, same, late, paid)
}
