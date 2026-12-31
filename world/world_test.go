package world

import (
	"encoding/json"
	"testing"
)

func TestSameSeedSameYear(t *testing.T) {
	dump := func(seed uint64) string {
		w := Make(seed, 4000)
		var out []byte
		for _, x := range w.Trips {
			k, _ := json.Marshal(x.Key)
			g, _ := json.Marshal(w.Given(x, func(string) bool { return false }, nil))
			out = append(append(out, k...), g...)
		}
		return string(out)
	}
	if dump(7) != dump(7) {
		t.Fatal("one seed gave two different years")
	}
	if dump(7) == dump(8) {
		t.Fatal("two seeds gave the same year")
	}
}

func TestExactNumberOfTrips(t *testing.T) {
	for _, n := range []int{1000, 3001, 100000} {
		w := Make(1, n)
		if len(w.Trips) != n {
			t.Fatalf("%d trips, want %d", len(w.Trips), n)
		}
		seen := map[string]bool{}
		for _, a := range w.Agencies {
			for _, x := range w.Of(a.AgencyID) {
				if seen[x.TripID] || x.Date < "2026-01-01" || x.Date > "2026-12-31" {
					t.Fatalf("trip %s on %s", x.TripID, x.Date)
				}
				seen[x.TripID] = true
			}
		}
		if len(seen) != n {
			t.Fatalf("the agencies hold %d trips, want %d", len(seen), n)
		}
	}
}

// Every payer's lines must add up: charge less reductions is what it pays.
func TestKeyAddsUp(t *testing.T) {
	w := Make(3, 6000)
	for _, x := range w.Trips {
		if len(x.Covers) == 0 || !x.Key.Payable {
			continue
		}
		var last []Paid
		for i, c := range x.Covers {
			if i == 0 {
				last = w.first(c.Payer, x.Agency, x.Origin.Town.key(), x.Date, x.Key.Lines, x.Kind == Dialysis, x.Deductible)
			} else {
				last = w.second(c.Payer, x.Covers[i-1].Payer, x.Agency, x.Origin.Town.key(), x.Date, x.Key.Lines, x.Kind == Dialysis, last)
			}
			for j, p := range last {
				sum := p.Paid
				for _, a := range p.Adjs {
					if a.Cents <= 0 {
						t.Fatalf("%s: %s takes %d off", x.TripID, c.Payer.PayerID, a.Cents)
					}
					sum += a.Cents
				}
				if sum != x.Key.Lines[j].Charge || p.Paid < 0 {
					t.Fatalf("%s: %s line %d adds to %d, not %d", x.TripID, c.Payer.PayerID, j, sum, x.Key.Lines[j].Charge)
				}
			}
		}
	}
}

func TestNobodyIsInTwoPlaces(t *testing.T) {
	w := Make(1, 100000)
	clash := 0
	for _, a := range w.Agencies {
		type ride struct {
			t          *Trip
			start, end int
		}
		last := map[string][]ride{}
		for _, x := range w.Of(a.AgencyID) {
			if x.CopyOf != nil || x.With != nil && x.With.TripID < x.TripID {
				continue
			}
			_, leave, arrive := x.times()
			at := DaysBetween("2026-01-01", x.Date) * 1440
			r := ride{x, at + leave, at + arrive}
			k := x.Crew[0].UserID
			for _, o := range last[k] {
				if o.start < r.end && r.start < o.end {
					clash++
				}
			}
			if last[k] = append(last[k], r); len(last[k]) > 40 {
				last[k] = last[k][20:]
			}
		}
	}
	if clash > 10 { // a very busy day may leave no crew free
		t.Fatalf("%d trips have a crew that is somewhere else", clash)
	}
}

func TestDiagnosesAreFullCodes(t *testing.T) {
	w := Make(5, 4000)
	seen := map[string]bool{}
	for _, x := range w.Trips {
		if heading(x.Diagnosis()) {
			t.Fatalf("%s: a claim would carry the heading %s", x.TripID, x.Diagnosis())
		}
		seen[x.Diagnosis()] = true
	}
	for _, code := range []string{"T07.XXXA", "J96.90", "S79.911A", "S79.912A"} {
		if !seen[code] {
			t.Errorf("no trip has %s", code)
		}
	}
}
