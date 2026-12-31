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

// Medicare takes a hospital's correction as a replacement, with a code that says why.
func TestHospitalCorrectsAClaimToMedicare(t *testing.T) {
	yes := true
	batch := func() *engine.Batch {
		b := only(sample.Batch(), "2001")
		b.Agencies[0].InstitutionBased = &yes
		b.Agencies[0].Institution = &engine.Institution{Name: "Gulf Example Hospital District", NPI: "9000000023", TaxID: "00-7654321", Address: engine.Address{Street: "1 Pretend Hospital Dr", City: "Exampleton", State: "TX", Zip: "77001-0001"},
			BillType: "13", Arrangement: "own", VisitUrgent: "1", VisitPlanned: "3", PointOfOrigin: "1", PatientStatus: "01"}
		return b
	}
	for name, x := range map[string]struct {
		field, to, want string
		change          func(*engine.Trip)
	}{
		"miles":  {"miles_tenths", "124", "HI*BG:D1~", func(t *engine.Trip) { q := engine.Quantity(12400); t.Mileage = engine.Mileage{Charted: &q} }},
		"ZIP":    {"pickup_zip", "77034", "HI*BG:D9~", func(t *engine.Trip) { t.Origin.Address.Zip = "77034" }},
		"member": {"member_id", "0F62HN3DA81", "", func(t *engine.Trip) { t.Payers[0].MemberID = "0F62-HN3-DA81" }},
	} {
		w := start(t)
		w.send(batch())
		w.poll(batch())
		w.want("2001", PayerTook, "", 1)
		id := w.rec("2001").ClaimID
		w.house.Decided = map[string]string{id: "DCN 7"}
		right := batch()
		x.change(&right.Trips[0])
		c := Correction{ID: "cor1", AgencyID: right.Trips[0].AgencyID, ClaimID: id, Submission: "replacement", Changes: []Correctness{{x.field, "", x.to, ""}}}
		c.Claim.OriginalNumber = "DCN 7"
		res, err := w.Correct(right, []Correction{c}, "R. Quill")
		if err != nil {
			t.Fatal(err)
		}
		if x.want == "" {
			if len(res.NotSent) != 1 || !strings.Contains(res.NotSent[0].Reason, "cancels the claim") {
				t.Errorf("%s: %+v", name, res)
			}
			continue
		}
		if len(res.Files) != 1 || !strings.Contains(string(res.Files[0].Body), x.want) || !strings.Contains(string(res.Files[0].Body), ":A:7*") || !strings.Contains(string(res.Files[0].Body), "REF*F8*DCN 7~") {
			t.Errorf("%s: %+v", name, res.NotSent)
		}
	}
}
