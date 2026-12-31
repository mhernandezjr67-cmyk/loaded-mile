package fake

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"loadedmile/hospital/hl7"
	"loadedmile/hospital/match"
	"loadedmile/hospital/visit"
)

// TestRules judges the rules alone, on many towns, without a database. It gives them
// everything a hospital sent about anybody with the same last name or birth date.
func TestRules(t *testing.T) {
	seeds := 4
	if n, _ := strconv.Atoi(os.Getenv("SEEDS")); n > 0 {
		seeds = n
	}
	all, tied, wrong, asked, lost := 0, 0, 0, 0, 0
	for seed := range seeds {
		town := Make(uint64(100+seed), 300, 900, time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC), 14)
		h := map[string]*visit.Hospital{}
		for i := range town.Hospitals {
			h[town.Hospitals[i].HospitalID] = &town.Hospitals[i]
		}
		es := map[string][]*visit.Event{}
		for _, l := range town.Lines {
			m, err := hl7.Parse([]byte(l.Text))
			if err != nil {
				t.Fatal(err)
			}
			if e, err := visit.From(m, h[l.Hospital]); err == nil {
				es[l.Hospital] = append(es[l.Hospital], e)
			}
		}
		vs := map[string][]*visit.Visit{}
		for id, l := range es {
			vs[id] = visit.All(id, h[id].Place(), l)
		}
		for i := range town.Trips {
			x := &town.Trips[i]
			tr := town.Truth[x.TripID]
			f, maybe := match.Choose(x, vs[x.HospitalID], h[x.HospitalID].Place())
			all++
			switch {
			case f != nil && f.Visit.Number == tr.Visit:
				tied++
			case f != nil:
				wrong++
				t.Errorf("seed %d %s (%s) tied to %s, not %s: %v %v", 100+seed, x.TripID, tr.Case, f.Visit.Number, tr.Visit, f.Agrees, f.Differs)
			case len(maybe) > 0:
				asked++
				for _, m := range maybe {
					if m.Visit.Number == tr.Visit {
						tr.Visit = ""
					}
				}
				if tr.Visit != "" {
					t.Logf("seed %d %s (%s): the right visit is not among %d", 100+seed, x.TripID, tr.Case, len(maybe))
				}
			case tr.Visit != "" && !strings.Contains(tr.Case, "birth date") && tr.Case != "the crew does not know who it is":
				lost++
				for _, v := range vs[x.HospitalID] {
					if v.Number == tr.Visit {
						g := match.Look(x, v, h[x.HospitalID].Place())
						t.Errorf("seed %d %s (%s) %s %+v found nothing. Visit %s from %s to %s of %+v: %v %v", 100+seed, x.TripID, tr.Case, x.At, x.Patient, v.Status, v.Admit, v.Discharge, v.Person, g.Agrees, g.Differs)
					}
				}
			}
		}
	}
	t.Logf("%d trips in %d towns: %d tied right, %d wrong, %d for a person, %d lost", all, seeds, tied, wrong, asked, lost)
}
