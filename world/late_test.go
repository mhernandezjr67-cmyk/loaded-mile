package world

import "testing"

func TestReachBack(t *testing.T) {
	for applied, want := range map[string]string{"2026-12-31": "2026-09-01", "2027-01-01": "2026-11-01", "2027-03-31": "2027-01-01", "2026-05-31": "2026-02-01"} {
		if got := reachBack(applied); got != want {
			t.Errorf("applied on %s reaches back to %s, want %s", applied, got, want)
		}
	}
	w, people, lost := Make(1, 60000), 0, 0
	seen := map[*Patient]bool{}
	for _, x := range w.Trips {
		l := x.Patient.Late
		if l == nil || seen[x.Patient] {
			continue
		}
		seen[x.Patient] = true
		people++
		if l.From < reachBack(l.Applied) || l.Added <= l.Applied {
			t.Errorf("%s: %+v", x.TripID, *l)
		}
		if x.Added != "" && x.Date < l.From {
			t.Errorf("%s of %s is insured from %s on", x.TripID, x.Date, l.From)
		}
		if x.Date < l.From && l.Applied >= "2027-01-01" {
			lost++
		}
	}
	if people < 100 || lost == 0 {
		t.Error(people, lost)
	}
}
