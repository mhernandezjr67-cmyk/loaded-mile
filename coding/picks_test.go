package coding

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"loadedmile/coding/codes"
)

// Every impression and symptom a crew can pick in charting becomes a code a
// payer accepts, or goes to a person with a reason.
func TestEveryChoiceOnAChart(t *testing.T) {
	raw, err := os.ReadFile("../charting/chart/codes.json")
	if err != nil {
		t.Skip("charting is not next to this folder")
	}
	var lists map[string][][]string
	if err := json.Unmarshal(raw, &lists); err != nil {
		t.Fatal(err)
	}
	forPerson := map[string][]string{}
	for _, name := range []string{"eSituation.11", "eSituation.09"} {
		for _, x := range lists[name] {
			for _, side := range []string{"", "left", "right"} {
				got, why, settled := Exact(x[0], "2027-01-05", Details{Side: side})
				if got != "" && !codes.Diagnosis(got, "2027-01-05").Valid {
					t.Errorf("%s %s became %s, which is not valid", x[0], x[1], got)
				}
				if !settled && why == "" {
					t.Errorf("%s %s goes to a person without a reason", x[0], x[1])
				}
				if side == "left" && !settled {
					forPerson[name] = append(forPerson[name], x[0]+" "+x[1])
				}
				if testing.Verbose() && side == "left" && got != x[0] {
					title := ""
					if a := codes.Diagnosis(got, "2027-01-05"); a.Row != nil {
						title = a.Row.Title
					}
					t.Logf("%-8s %-42s -> %-9s %v %s (%s)", x[0], x[1], got, settled, title, why)
				}
			}
		}
	}
	for k, l := range forPerson {
		slices.Sort(l)
		t.Logf("%s: %d of %d still need a person: %v", k, len(l), len(lists[k]), l)
	}
	if n := len(forPerson["eSituation.11"]); n > 12 {
		t.Errorf("%d impressions need a person even when the side is known", n)
	}
}

func TestExact(t *testing.T) {
	yes, no := true, false
	for _, x := range []struct {
		code, day string
		d         Details
		want      string
		settled   bool
	}{
		{"R07.9", "2027-01-05", Details{}, "R07.9", true},
		{"S99.91", "2027-01-05", Details{Side: "left"}, "S99.912A", true},
		{"S99.91", "2027-01-05", Details{}, "S99.919A", false},
		{"S49.9", "2027-01-05", Details{}, "S49.90XA", false},
		{"S49.9", "2027-01-05", Details{Side: "right"}, "S49.91XA", true},
		{"R10.2", "2025-09-30", Details{Side: "left"}, "R10.2", true},
		{"R10.2", "2025-10-01", Details{Side: "left"}, "R10.22", true},
		{"R10.2", "2025-10-01", Details{}, "R10.20", false},
		{"E13.64", "2027-01-05", Details{Awake: &yes}, "E13.649", true},
		{"E13.64", "2027-01-05", Details{Awake: &no}, "E13.641", false},
		{"F11", "2027-01-05", Details{}, "", false},
		{"M79.6", "2027-01-05", Details{Part: "foot", Side: "left"}, "M79.672", true},
		{"M79.6", "2027-01-05", Details{}, "M79.609", false},
		{"XYZ", "2027-01-05", Details{}, "", false},
		{"R07.9", "2019-01-05", Details{}, "", false},
	} {
		if got, why, settled := Exact(x.code, x.day, x.d); got != x.want || settled != x.settled {
			t.Errorf("%s on %s %+v: %q %v (%s)", x.code, x.day, x.d, got, settled, why)
		}
	}
	for _, x := range [][3]string{{"G35.D", "2024-05-01", "G35"}, {"R10.A1", "2024-05-01", "R10.9"}, {"R10.A1", "2026-05-01", "R10.A1"}, {"R07.9", "2024-05-01", "R07.9"}} {
		if got, _ := onDay(x[0], x[1]); got != x[2] {
			t.Errorf("%s on %s: %s", x[0], x[1], got)
		}
	}
}

func TestFind(t *testing.T) {
	for _, x := range [][2]string{{"hip fracture", "S72.009A"}, {"broken left wrist", "S62.102A"}, {"heart attack", "I21.9"}, {"bed sore on left heel", "L89.629"}, {"low blood sugar", "E16.2"}, {"nosebleed", "R04.0"}, {"sickle cell crisis", "D57.00"}, {"gout", "M10.9"}, {"scoliosis", "M41.9"}} {
		var got []string
		for _, h := range Find(x[0], "2027-01-05", 5) {
			got = append(got, h.Code)
		}
		if !slices.Contains(got, x[1]) {
			t.Errorf("%s: %v", x[0], got)
		}
	}
}
