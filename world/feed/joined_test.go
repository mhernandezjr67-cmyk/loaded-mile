package main

import (
	"strings"
	"testing"

	"loadedmile/world"
)

// A chart that says one thing twice in two ways goes to a person for a reason
// that is the world's own fault.
func TestJoinedChartSaysEachThingOnce(t *testing.T) {
	w := world.Make(3, 3000)
	j := &joined{w: w}
	critical, certified, crew := 0, 0, 0
	for _, a := range w.Agencies {
		for _, x := range w.Of(a.AgencyID) {
			seen, ids := map[string]any{}, map[string]bool{}
			events := j.chart(x)
			for _, e := range events {
				if id := e["event_id"].(string); ids[id] {
					t.Fatalf("%s: entry %s is there twice", x.TripID, id)
				} else {
					ids[id] = true
				}
				list, _ := e["changes"].([]world.M)
				for _, c := range list {
					p := c["path"].(string)
					if _, twice := seen[p]; twice {
						t.Fatalf("%s: %s is given twice", x.TripID, p)
					}
					seen[p] = c["value"]
				}
			}
			for _, id := range events[len(events)-1]["includes"].([]string) {
				if !ids[id] {
					t.Fatalf("%s: the finished chart holds an entry that is not there", x.TripID)
				}
			}
			if x.Specialty && x.Transported() {
				critical++
				if seen["transport/care_level"] != "4232009" {
					t.Errorf("%s: critical care is not on the chart", x.TripID)
				}
			}
			if x.PCS != nil && x.PCS.Signed <= x.Date && !x.Has("no_pcs") {
				certified++
				if seen["transport/pcs_signer_type"] == nil {
					t.Errorf("%s: the chart does not say who certified the trip", x.TripID)
				}
			}
			if seen["signatures/ffff04/signer"] == "4512001" {
				crew++
				if seen["signatures/ffff04/others_able"] != "9923001" {
					t.Errorf("%s: a crew member signed and the chart does not say that nobody else could", x.TripID)
				}
			}
		}
	}
	if critical == 0 || certified == 0 || crew == 0 {
		t.Fatalf("nothing was checked: %d critical, %d certified, %d signed by crew", critical, certified, crew)
	}
}

// Who signs must fit the patient, and be the same each time.
func TestRelative(t *testing.T) {
	w, all := world.Make(3, 3000), map[string]int{}
	for _, a := range w.Agencies {
		for _, x := range w.Of(a.AgencyID) {
			r := relative(x)
			all[r]++
			if r != relative(x) {
				t.Fatal("two answers for one trip")
			}
			if r == "4514051" && x.Patient.Sex == "F" || r == "4514021" && x.Patient.Sex == "M" {
				t.Errorf("%s: wrong spouse", x.TripID)
			}
		}
	}
	if len(all) < 7 {
		t.Errorf("only %d kinds of relative", len(all))
	}
}

func TestTraceIn(t *testing.T) {
	why := "the file is cut off before its end (no IEA) payment TXMD26052201116: the payment is cut off"
	if got := strings.Join(traceIn.FindAllString(why, -1), ","); got != "TXMD26052201116" {
		t.Errorf("got %q", got)
	}
}
