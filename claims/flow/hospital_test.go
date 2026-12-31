package flow

import (
	"strings"
	"testing"

	"loadedmile/claims/engine"
	"loadedmile/claims/pretend"
	"loadedmile/claims/sample"
)

// Two agencies in one batch: one bills for itself, and a hospital owns the other.
func TestHospitalClaimsGoInTheirOwnFile(t *testing.T) {
	w := start(t)
	batch := func() *engine.Batch {
		b, h := sample.Batch(), sample.Batch()
		yes := true
		a := h.Agencies[0]
		a.AgencyID, a.InstitutionBased = "GUL", &yes
		a.Institution = &engine.Institution{Name: "Gulf Example Hospital District", NPI: "9000000023", TaxID: "00-7654321", Address: engine.Address{Street: "1 Pretend Hospital Dr", City: "Exampleton", State: "TX", Zip: "77001-0001"},
			BillType: "13", Arrangement: "own", VisitUrgent: "1", VisitPlanned: "3", PointOfOrigin: "1", PatientStatus: "01"}
		b.Agencies = append(b.Agencies, a)
		x := only(h, "2001").Trips[0]
		x.AgencyID, x.TripID = "GUL", "G1"
		b.Trips = append(b.Trips[1:], x) // it takes the place of 2001
		return b
	}
	res := w.send(batch())
	if len(res.Files) != 2 || !strings.Contains(res.Files[0].Name, "OATEST_837P_") || !strings.Contains(res.Files[1].Name, "OATEST_837I_") || len(res.Files[1].Claims) != 1 {
		t.Fatalf("%+v", res.Files)
	}
	w.house.Refuse[w.rec("G1").ClaimID] = &pretend.Refusal{By: "clearinghouse", Status: "A7:500:PW", Times: 1}
	w.poll(batch())
	b := batch()
	b.Trips[len(b.Trips)-1].Origin.Address.Zip = "77034"
	if r := w.poll(b); len(r.Resent) != 1 || !strings.Contains(string(r.Resent[0].Body), "HI*BE:A0:::77034~") {
		t.Fatalf("%+v %+v", r, w.rec("G1"))
	}
	w.poll(b)
	w.want("G1", PayerTook, "", 2)
	w.want("2003", PayerTook, "", 1)
}
