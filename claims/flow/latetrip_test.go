package flow

import (
	"slices"
	"strings"
	"testing"

	"loadedmile/claims/engine"
	"loadedmile/claims/pretend"
	"loadedmile/claims/sample"
)

// Bug 54: the second ride of a day turns up after the first was billed.
func TestLateRideJoinsTheClaim(t *testing.T) {
	for name, first := range map[string]string{"the later ride was found late": "2005", "the earlier ride was found late": "2005R"} {
		w := start(t)
		w.send(only(twoRides(), first))
		w.poll(only(twoRides(), first))
		w.want(first, PayerTook, "", 1)
		id := w.rec(first).ClaimID
		b := twoRides()
		if r := w.send(b); len(r.Files) != 0 {
			t.Fatalf("%s: went alone", name)
		}
		for _, c := range []struct{ id, number, by, want string }{
			{id, "", "Pat", "payer's own number"}, {id, "ICN 5", " ", "approved it"}, {"LMX", "ICN 5", "Pat", "not in the state file"},
		} {
			if _, err := w.AddTrips(b, c.id, c.number, "", c.by); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: want %q, got %v", name, c.want, err)
			}
		}
		if _, err := w.AddTrips(only(twoRides(), first), id, "ICN 5", "", "Pat"); err == nil || !strings.Contains(err.Error(), "no other trip") {
			t.Errorf("%s: %v", name, err)
		}
		bad := twoRides()
		bad.Trips[1].Necessity.Reason, bad.Trips[0].Necessity.Reason = "", ""
		if _, err := w.AddTrips(bad, id, "ICN 5", "", "Pat"); err == nil || !strings.Contains(err.Error(), "is held") {
			t.Errorf("%s: %v", name, err)
		}
		w.want(first, PayerTook, "", 1)

		w.house.Decided = map[string]string{id: "ICN 5"}
		res, err := w.AddTrips(b, id, "ICN 5", "", "Pat Example")
		if err != nil || len(res.Files) != 1 || len(res.Sent) != 1 || res.Sent[0].SentAs != id {
			t.Fatalf("%s: %v %+v", name, err, res)
		}
		body := string(res.Files[0].Body)
		for _, s := range []string{"CLM*" + id + "*", ":B:7*", "~REF*F8*ICN 5~", "LX*4~"} {
			if !strings.Contains(body, s) {
				t.Errorf("%s: no %s in %s", name, s, body)
			}
		}
		// The lines the payer already paid keep their numbers, and the new ones follow.
		sent := w.rec(first).last().Claim
		for i, was := range w.rec(first).Attempts[0].Claim.Lines {
			if now := sent.Lines[i]; now.TripID != first || now.HCPCS != was.HCPCS || now.ChargeCents != was.ChargeCents {
				t.Errorf("%s: line %d was %+v and is %+v", name, i+1, was, now)
			}
		}
		w.poll(b)
		w.want(first, PayerTook, "", 2)
		if rec := w.rec(first); !slices.Equal(rec.TripIDs, []string{"2005", "2005R"}) || len(w.Store.Claims) != 1 {
			t.Errorf("%s: %+v", name, rec)
		}
		for _, again := range []*engine.Batch{twoRides(), only(twoRides(), "2005"), only(twoRides(), "2005R")} {
			if r := w.send(again); len(r.Files) != 0 {
				t.Errorf("%s: went again", name)
			}
		}
		if _, err := w.AddTrips(b, id, "ICN 6", "", "Pat"); err == nil {
			t.Errorf("%s: added twice", name)
		}
	}
}

func TestLateRideRefusedAndCorrected(t *testing.T) {
	w := start(t)
	w.send(only(twoRides(), "2005R"))
	w.poll(only(twoRides(), "2005R"))
	id := w.rec("2005R").ClaimID
	w.house.Decided = map[string]string{id: "ICN 5"}
	w.house.Refuse[id] = &pretend.Refusal{By: "clearinghouse", Status: "A7:500:PW", Times: 1}
	if _, err := w.AddTrips(twoRides(), id, "ICN 5", "", "Pat"); err != nil {
		t.Fatal(err)
	}
	b := twoRides()
	b.Trips[0].Origin.Address.Zip = "77034"
	r := w.poll(b)
	if len(r.Resent) != 1 || !strings.Contains(string(r.Resent[0].Body), ":B:7*") || !strings.Contains(string(r.Resent[0].Body), "CLM*"+id+"*") {
		t.Fatalf("%+v %+v", r, w.rec("2005R"))
	}
	if l := w.rec("2005R").last().Claim.Lines; l[0].TripID != "2005R" || l[2].TripID != "2005" {
		t.Errorf("sent again with other line numbers: %+v", l)
	}
}

// The late ride's member number was mistyped, and the eligibility answer has the right one.
func TestLateRideWithAMistypedNumber(t *testing.T) {
	w := start(t)
	w.send(only(twoRides(), "2005"))
	w.poll(only(twoRides(), "2005"))
	b := twoRides()
	for i := range b.Trips {
		if x := &b.Trips[i]; x.TripID == "2005R" {
			x.Payers = slices.Clone(x.Payers)
			p, who := &x.Payers[0], x.Patient
			right := p.MemberID
			p.Eligibility = &engine.Eligibility{CheckedDate: x.DateOfService, MemberID: right, LastName: who.LastName, FirstName: who.FirstName, BirthDate: who.BirthDate, Sex: who.Sex}
			d := byte('1')
			if right[4] == d {
				d = '2'
			}
			p.MemberID = right[:4] + string(d) + right[5:]
		}
	}
	id := w.rec("2005").ClaimID
	w.house.Decided = map[string]string{id: "ICN 5"}
	if res, err := w.AddTrips(b, id, "ICN 5", "", "Pat Example"); err != nil || len(res.Sent) != 1 {
		t.Errorf("%v %+v", err, res)
	}
}

func TestNoLateRideForOthers(t *testing.T) {
	w := start(t)
	w.send(only(sample.Batch(), "2001"))
	if _, err := w.AddTrips(sample.Batch(), w.rec("2001").ClaimID, "ICN", "", "Pat"); err == nil || !strings.Contains(err.Error(), "Only Texas Medicaid") {
		t.Error(err)
	}
	w.send(only(twoRides(), "2005"))
	plan := engine.ClaimPayer{Kind: engine.MedicareAdvantage, Adjudication: &engine.Adjudication{}}
	c := w.rec("2005").last().Claim
	c.OtherPayers = []engine.ClaimPayer{plan}
	if _, err := w.AddTrips(twoRides(), w.rec("2005").ClaimID, "ICN", "", "Pat"); err == nil || !strings.Contains(err.Error(), "only on paper") {
		t.Error(err)
	}
	x := Correction{ID: "cor9", AgencyID: "BAY", ClaimID: c.ClaimID, Submission: "replacement", Changes: []Correctness{{"member_id", "1", "2", ""}}}
	x.Claim.OriginalNumber = "ICN"
	if r, _ := w.Correct(twoRides(), []Correction{x}, "Pat"); len(r.NotSent) != 1 || !strings.Contains(r.NotSent[0].Reason, "only on paper") {
		t.Errorf("%+v", r)
	}
	if _, err := w.AddTrips(twoRides(), c.ClaimID, "ICN", "2026-01-01", "Pat"); err == nil {
		t.Error("past its last day")
	}
}

// Bug 53: the plan on file had ended, and payments found the right one.
func TestClaimToTheRightPayer(t *testing.T) {
	w, batch, id := denied(t)
	fixed := Correction{ID: "cor5", AgencyID: "BAY", ClaimID: id, Submission: "new_claim", SendBy: "2027-02-28", Changes: []Correctness{{"first_payer", "TESTMER", "MCR", ""}}}
	fixed.Claim.Coverages = []Cover{{"MCR", "0K41-RT7-WE29"}}
	right := only(sample.Batch(), "2001")
	fixed.Claim.Coverages[0].MemberID = right.Trips[0].Payers[0].MemberID
	refuse := func(want string, b *engine.Batch, change func(*Correction)) {
		t.Helper()
		c := fixed
		c.Claim.Coverages = slices.Clone(fixed.Claim.Coverages)
		change(&c)
		if r, err := w.Correct(b, []Correction{c}, "Pat"); err != nil || len(r.Files) != 0 || len(r.NotSent) != 1 || !strings.Contains(r.NotSent[0].Reason, want) {
			t.Errorf("want %q: %v %+v", want, err, r)
		}
	}
	same := func(*Correction) {}
	refuse("still gives", batch(), same)
	refuse("not a replacement", right, func(c *Correction) { c.Submission = "replacement" })
	refuse("different member numbers", right, func(c *Correction) { c.Claim.Coverages[0].MemberID = "1" })
	refuse("different member numbers", right, func(c *Correction) { c.Claim.Coverages = nil })
	r, err := w.Correct(right, []Correction{fixed}, "Pat Example")
	if err != nil || len(r.Files) != 1 || len(r.Sent) != 1 || r.Sent[0].ClaimID != id || r.Sent[0].SentAs == id || r.Sent[0].CorrectedClaimID != "cor5" {
		t.Fatalf("%v %+v", err, r)
	}
	now := w.Store.Claims[r.Sent[0].SentAs]
	if now == nil || now.Status != Sent || now.last().Claim.Payer.Kind != engine.Medicare || now.last().ApprovedBy != "Pat Example" || w.Store.Claims[id].Status != PayerTook {
		t.Errorf("%+v", now)
	}
	refuse("already sent", right, same)
}

func TestKeepNumbers(t *testing.T) {
	line := func(trip, code string) engine.ClaimLine { return engine.ClaimLine{TripID: trip, HCPCS: code} }
	said := func(code string) engine.AdjudicatedLine { return engine.AdjudicatedLine{HCPCS: code} }
	old := &engine.Claim{TripID: "B", Lines: []engine.ClaimLine{line("", "b1"), line("", "b2")}}
	shared := &engine.Adjudication{Lines: []engine.AdjudicatedLine{said("a1"), said("a2"), said("B1"), said("b2")}, Dates: []engine.Date{"1", "2", "3", "4"}}
	now := &engine.Claim{TripID: "A", Lines: []engine.ClaimLine{line("A", "a1"), line("A", "a2"), line("B", "B1"), line("B", "b2")}, OtherPayers: []engine.ClaimPayer{{Adjudication: shared}}}
	if !keepNumbers(old, now) {
		t.Error("a line is missing")
	}
	a, got := now.OtherPayers[0].Adjudication, ""
	for i, l := range now.Lines {
		if a.Lines[i].HCPCS != l.HCPCS {
			t.Errorf("line %d: the first payer's answer moved to another line", i+1)
		}
		got += l.HCPCS + string(a.Dates[i]) + " "
	}
	if got != "B13 b24 a11 a22 " || shared.Lines[0].HCPCS != "a1" {
		t.Error(got, shared.Lines)
	}
	if now.Lines = now.Lines[1:]; keepNumbers(old, now) {
		t.Error("a line that was sent is gone, and nobody said so")
	}
}

// A payer's number is good for one replacement. The payer gives the next version its
// own number, and some payers do not, so after a month it may be used again.
func TestAPayersNumberIsUsedOnce(t *testing.T) {
	three := func() *engine.Batch {
		b := twoRides()
		x := b.Trips[1]
		x.TripID, x.PickupTime, x.Origin.Kind = "2005S", "05:10", "physician_office"
		b.Trips = append(b.Trips, x)
		return b
	}
	for name, days := range map[string]int{"after a month": 31, "close to the last day": 1} {
		w := start(t)
		w.send(only(twoRides(), "2005"))
		w.poll(only(twoRides(), "2005"))
		id := w.rec("2005").ClaimID
		w.house.Decided = map[string]string{id: "ICN 5"}
		if _, err := w.AddTrips(twoRides(), id, "ICN 5", "", "Pat"); err != nil {
			t.Fatal(err)
		}
		w.poll(twoRides())
		if _, err := w.AddTrips(three(), id, "icn 5", "", "Pat"); err == nil || !strings.Contains(err.Error(), "already replaced on 2026-12-30") {
			t.Fatalf("%s: %v", name, err)
		}
		w.clock = w.clock.AddDate(0, 0, days)
		last := engine.Date("")
		if days < 30 {
			last = "2027-01-04"
		}
		if _, err := w.AddTrips(three(), id, "ICN 5", last, "Pat"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	w := start(t) // with the new number it goes at once
	w.send(only(twoRides(), "2005"))
	w.poll(only(twoRides(), "2005"))
	id := w.rec("2005").ClaimID
	for i, b := range []*engine.Batch{twoRides(), three()} {
		number := []string{"ICN 5", "ICN 6"}[i]
		w.house.Decided = map[string]string{id: number}
		if _, err := w.AddTrips(b, id, number, "", "Pat"); err != nil {
			t.Error(err)
		}
		w.poll(b)
	}
}
