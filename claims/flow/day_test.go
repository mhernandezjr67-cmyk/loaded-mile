package flow

import (
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/pretend"
	"loadedmile/claims/sample"
)

// twoRides is one Texas Medicaid patient there and back on one day.
func twoRides() *engine.Batch {
	b := only(sample.Batch(), "2005")
	b.JoinTexasDays = true
	back := b.Trips[0]
	back.TripID, back.PickupTime = "2005R", "23:00"
	back.Origin.Kind = "scene"
	b.Trips = append(b.Trips, back)
	return b
}

func TestDayClaimIsSentOnce(t *testing.T) {
	w := start(t)
	res := w.send(twoRides())
	if len(res.Files) != 1 || len(res.Files[0].Claims) != 1 {
		t.Fatalf("%+v", res.Report.Results)
	}
	rec := w.rec("2005")
	if !slices.Equal(rec.TripIDs, []string{"2005", "2005R"}) || len(w.Store.Claims) != 1 {
		t.Fatalf("%+v", rec)
	}
	for name, b := range map[string]*engine.Batch{"both": twoRides(), "the first": only(twoRides(), "2005"), "the second": only(twoRides(), "2005R")} {
		b.JoinTexasDays = name == "both"
		if r := w.send(b); len(r.Files) != 0 {
			t.Errorf("%s went again", name)
		}
	}
	w.poll(twoRides())
	w.want("2005", PayerTook, "", 1)
	// The same after the state is read from the disk again.
	w.Store.Close()
	st, err := OpenStore(w.path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w.Store = st
	if r := w.send(only(twoRides(), "2005R")); len(r.Files) != 0 {
		t.Error("the second ride went again after a restart")
	}
	// A third ride found later cannot go alone.
	b := twoRides()
	late := b.Trips[1]
	late.TripID, late.PickupTime, late.Origin.Kind = "2005Z", "23:50", "skilled_nursing"
	b.Trips = append(b.Trips, late)
	if r := w.send(b); len(r.Files) != 0 || !strings.Contains(r.Report.Results[2].Holds[0].Reason, "already billed") {
		t.Errorf("%+v", r.Report.Results[2])
	}
}

func TestDayClaimCorrectedAndLost(t *testing.T) {
	w := start(t)
	w.house.Refuse[mustSend(w)] = &pretend.Refusal{By: "clearinghouse", Status: "A7:500:PW", Times: 1}
	b := twoRides()
	b.Trips[0].Origin.Address.Zip = "77034"
	if r := w.poll(b); len(r.Resent) != 1 || strings.Count(string(r.Resent[0].Body), "LX*") != 4 {
		t.Fatalf("%+v %+v", r, w.rec("2005"))
	}
	w.poll(b)
	w.want("2005", PayerTook, "", 2)

	// One ride of a refused claim stops passing: a person decides, and nothing goes.
	w = start(t)
	w.house.Refuse[mustSend(w)] = &pretend.Refusal{By: "clearinghouse", Status: "A7:500:PW", Times: 1}
	b = twoRides()
	b.Trips[0].Origin.Address.Zip, b.Trips[1].Necessity.Reason = "77034", ""
	if r := w.poll(b); len(r.Resent) != 0 {
		t.Fatal("half a day went")
	}
	w.want("2005", NeedsPerson, "does not say why", 1)

	// The other ride turns out to have nothing to bill.
	w = start(t)
	w.house.Refuse[mustSend(w)] = &pretend.Refusal{By: "clearinghouse", Status: "A7:500:PW", Times: 1}
	b = twoRides()
	b.Trips[0].Origin.Address.Zip, b.Trips[1].Outcome = "77034", engine.NoTransport
	if r := w.poll(b); len(r.Resent) != 0 {
		t.Fatal("a different claim went under the same number")
	}
	w.want("2005", NeedsPerson, "would put different ones on it", 1)

	// A lost file.
	w = start(t)
	good := w.Box
	w.Box = &losingBox{Mailbox: good}
	name := w.send(twoRides()).Files[0].Name
	w.Box, w.clock = good, w.clock.Add(48*time.Hour)
	if r, err := w.ReleaseFile(twoRides(), name); err != nil || len(r.Files) != 1 {
		t.Fatal(err, r)
	}
	w.poll(twoRides())
	w.want("2005", PayerTook, "", 2)
}

func mustSend(w *world) string {
	w.Helper()
	w.send(twoRides())
	return w.rec("2005").ClaimID
}

func TestDayClaimMemberNumberOnly(t *testing.T) {
	w := start(t)
	id := mustSend(w)
	w.poll(twoRides())
	b := twoRides()
	for i := range b.Trips {
		b.Trips[i].Payers[0].MemberID = "012345679"
	}
	c := Correction{ID: "cor5", AgencyID: "BAY", ClaimID: id, Submission: "replacement", Changes: []Correctness{{"member_id", "012345678", "012345679", ""}}}
	c.Claim.OriginalNumber = "ICN 9"
	lines := c
	lines.Changes = []Correctness{{"miles_tenths", "93", "98", ""}}
	if r, _ := w.Correct(b, []Correction{lines}, "R. Quill"); len(r.NotSent) != 1 || !strings.Contains(r.NotSent[0].Reason, "does not name one of them") {
		t.Errorf("%+v", r)
	}
	lines.Changes = []Correctness{{"first_payer", "TESTTXM", "MCR", "2005"}}
	if r, _ := w.Correct(b, []Correction{lines}, "R. Quill"); len(r.NotSent) != 1 || !strings.Contains(r.NotSent[0].Reason, "holds several trips") {
		t.Errorf("%+v", r)
	}
	if r, err := w.Correct(b, []Correction{c}, "R. Quill"); err != nil || len(r.Files) != 1 || strings.Count(string(r.Files[0].Body), "LX*") != 4 {
		t.Errorf("%v %+v", err, r)
	}
}

// A correction may change one trip of a day, and only that one.
func TestCorrectOneTripOfADay(t *testing.T) {
	for _, trip := range []string{"2005", "2005R"} {
		w := start(t)
		id := mustSend(w)
		w.poll(twoRides())
		w.house.Decided = map[string]string{id: "ICN 9"}
		more := func(ids ...string) *engine.Batch {
			b := twoRides()
			for i := range b.Trips {
				if slices.Contains(ids, b.Trips[i].TripID) {
					ten, _ := engine.ParseQuantity("9.8")
					b.Trips[i].Mileage = engine.Mileage{Charted: &ten}
				}
			}
			return b
		}
		c := Correction{ID: "cor8", AgencyID: "BAY", ClaimID: id, Submission: "replacement", SendBy: "2027-04-01", Changes: []Correctness{{"miles_tenths", "93", "98", trip}}}
		c.Claim.OriginalNumber = "ICN 9"
		for want, b := range map[string]*engine.Batch{"today's trip record gives": twoRides(), "The records also changed": more("2005", "2005R")} {
			if r, _ := w.Correct(b, []Correction{c}, "R. Quill"); len(r.NotSent) != 1 || !strings.Contains(r.NotSent[0].Reason, want) {
				t.Errorf("%s: want %q: %+v", trip, want, r.NotSent)
			}
		}
		was := w.rec("2005").last().Claim
		r, err := w.Correct(more(trip), []Correction{c}, "R. Quill")
		if err != nil || len(r.Files) != 1 {
			t.Fatalf("%s: %v %+v", trip, err, r)
		}
		now := w.rec("2005").last().Claim
		for i, l := range now.Lines {
			if l.TripID != was.Lines[i].TripID || (l.Units != was.Lines[i].Units) != (l.TripID == trip && l.HCPCS == "A0425") {
				t.Errorf("%s: line %d was %+v and is %+v", trip, i+1, was.Lines[i], l)
			}
		}
		if now.Frequency != "7" || now.FilingDeadline != "2027-04-01" {
			t.Errorf("%s: %s %s", trip, now.Frequency, now.FilingDeadline)
		}
	}
}
