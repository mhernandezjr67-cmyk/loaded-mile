package engine

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// leaves lists every field that holds something, by its JSON path, with a way to blank it.
func leaves(v reflect.Value, path string, found func(string, reflect.Value)) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			found(path, v)
			leaves(v.Elem(), path, found)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.IsExported() {
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				leaves(v.Field(i), strings.TrimPrefix(path+"."+name, "."), found)
			}
		}
	case reflect.Slice:
		if v.Len() > 0 {
			found(path, v)
		}
		for i := range v.Len() {
			leaves(v.Index(i), fmt.Sprintf("%s[%d]", path, i), found)
		}
	case reflect.Map:
	default:
		if !v.IsZero() {
			found(path, v)
		}
	}
}

// A claim goes out without these, and without no others. Each was looked at: the claim
// is right without it, or another payer's rules do not ask for it.
const mayBeBlank = `care.procedures care.procedures[0].done_by crew[0].name crew[1].name origin.name destination.name pickup_time dropoff_time
	necessity.moved_by_stretcher patient.medicare_basis signature.assigns_benefits`

func TestBlankFields(t *testing.T) {
	for name, c := range map[string]struct {
		trip Trip
		also string
	}{
		"emergency": {emergency(), ""},
		// With the attending physician's signature, where the signer works does not matter.
		"discharge": {discharge(), "call.scheduled patient.facility_resident patient.under_physician_care pcs.signer_employer"},
		// The approval and the certification for repeating rides hold for a single one too.
		"dialysis": {dialysis(), "call.scheduled patient.facility_resident patient.under_physician_care pcs.signer_employer call.repetitive transport_reason"},
		// Medicare's signature rule is Medicare's own. An unanswered call turns into a planned one, which this plan pays without papers.
		"commercial": {commercial(emergency()), "signature.authorizes_billing signature.kind signature.signed_date call.emergency_line call.immediate_response payers[0].contract.authorization_for_non_emergency payers[0].contract.pcs_for_non_emergency"},
		"comp":       {hurtAtWork(emergency()), "signature.authorizes_billing signature.kind signature.signed_date call.emergency_line call.immediate_response payers[0].claim_number"},
	} {
		free := map[string]bool{}
		for _, p := range strings.Fields(mayBeBlank + " " + c.also) {
			free[p] = true
		}
		agency := sampleAgency()
		agency.MapTolerancePct = nil
		trip, _ := json.Marshal(c.trip)
		own, _ := json.Marshal(agency)
		for _, part := range []string{"trip", "agency"} {
			paths, seen := []string{}, map[string]bool{}
			for k := -1; k < len(paths); k++ {
				b := &Batch{AsOf: "2026-12-18", TestData: true, Agencies: []Agency{{}}, Trips: []Trip{{}}}
				json.Unmarshal(trip, &b.Trips[0])
				json.Unmarshal(own, &b.Agencies[0])
				what, all := reflect.ValueOf(&b.Trips[0]).Elem(), []reflect.Value{}
				if part == "agency" {
					what = reflect.ValueOf(&b.Agencies[0]).Elem()
				}
				leaves(what, "", func(p string, v reflect.Value) {
					if all = append(all, v); k < 0 {
						paths = append(paths, p)
					}
				})
				if k < 0 {
					if b.Check().Counts.Ready != 1 {
						t.Fatalf("%s is not ready as it stands: %s", name, holds(b.Check().Results[0]))
					}
					continue
				}
				all[k].SetZero()
				if b.Check().Counts.Ready == 1 {
					if seen[paths[k]] = true; !free[paths[k]] && part == "trip" || part == "agency" && !agencyFree[paths[k]] {
						t.Errorf("%s: the claim goes out without the %s's %s", name, part, paths[k])
					}
				}
			}
			if part == "trip" {
				for p := range free {
					if !seen[p] {
						t.Errorf("%s: %s may not be blank any more, so take it off the list", name, p)
					}
				}
			}
		}
	}
}

// Medicare's ambulance claims are always assigned, whatever the agency does elsewhere.
// The care on these trips is on the list of basic care, so the other lists do not matter.
var agencyFree = map[string]bool{"accepts_assignment": true, "als_procedures": true, "als_procedures[0]": true, "als_procedures[1]": true, "bls_procedures[1]": true}
