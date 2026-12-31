package flow

import (
	"strings"
	"testing"

	"loadedmile/claims/engine"
	"loadedmile/claims/sample"
)

// A small mistake on a claim that Medicare has decided goes out as a letter.
func TestReopen(t *testing.T) {
	w := start(t)
	w.send(sample.Batch())
	w.poll(sample.Batch())
	id := w.rec("2001").ClaimID
	was := w.rec("2001").last().Claim
	if was.Payer.Kind != engine.Medicare {
		t.Fatal(was.Payer.Kind)
	}
	right := sample.Batch()
	for i := range right.Trips {
		if right.Trips[i].TripID == "2001" {
			miles, _ := engine.ParseQuantity("10.4")
			right.Trips[i].Mileage = engine.Mileage{Charted: &miles}
		}
	}
	right.AsOf = "2027-02-20"
	yes, no := true, false
	c := Correction{ID: "cor9", AgencyID: "BAY", ClaimID: id, Submission: "new_claim", Changes: []Correctness{{"miles_tenths", "94", "104", ""}}, AppealRights: &yes, DecidedOn: "2027-01-20"}
	phones := map[string]string{"BAY": "555-555-0100"}
	refuse := func(name, want string, b *engine.Batch, change func(*Correction)) {
		t.Helper()
		x := c
		change(&x)
		res, err := w.Reopen(b, []Correction{x}, "R. Quill", phones, false)
		if err != nil || len(res.Requests) != 0 || !strings.Contains(res.NotWritten[0].Reason, want) {
			t.Errorf("%s: %v %+v", name, err, res)
		}
	}
	same := func(*Correction) {}
	refuse("record not put right", "Put the record right first", sample.Batch(), same)
	refuse("never processed", "nothing to reopen", right, func(x *Correction) { x.AppealRights = &no })
	refuse("another payer", "Another payer comes first", right, func(x *Correction) { x.Changes = []Correctness{{Field: "first_payer"}} })
	refuse("another person", "another person", right, func(x *Correction) { x.Changes = []Correctness{{Field: "member_id"}} })
	refuse("unknown", "not in the state file", right, func(x *Correction) { x.ClaimID = "LMX" })
	refuse("not Medicare", "Use correct", right, func(x *Correction) {
		x.ClaimID = w.rec("2002").ClaimID
		w.rec("2002").last().Claim.Payer.Kind = engine.Commercial
	})
	if _, err := w.Reopen(right, []Correction{c}, " ", phones, false); err == nil {
		t.Error("nobody approved it")
	}
	if res, _ := w.Correct(right, []Correction{c}, "R. Quill"); len(res.Files) != 0 || !strings.Contains(res.NotSent[0].Reason, "come back as a duplicate") {
		t.Errorf("%+v", res.NotSent)
	}

	res, err := w.Reopen(right, []Correction{c}, "R. Quill", phones, false)
	if err != nil || len(res.Requests) != 1 {
		t.Fatal(err, res)
	}
	q := res.Requests[0]
	for _, x := range []string{"405.980", "A0425 RH, 9.4 x, $206.80", "A0425 RH, 10.4 x, $228.80", "Total charge   as sent: $1856.80   correct: $1878.80", was.Payer.MemberID, "555-555-0100", "Medicare decided on:     2027-01-20", "Name: R. Quill"} {
		if !strings.Contains(q.Text, x) {
			t.Errorf("no %q in\n%s", x, q.Text)
		}
	}
	if strings.Contains(q.Text, "A0427") || q.SendBy != "2028-01-20" || !strings.Contains(strings.Join(q.ByHand, "\n"), "ICN") || strings.Contains(strings.Join(q.ByHand, "\n"), "60 days") {
		t.Errorf("%+v\n%s", q.ByHand, q.Text)
	}
	if len(w.rec("2001").Attempts) != 1 {
		t.Error("a claim went out")
	}
	refuse("twice", "already written", right, same)
	if res, _ := w.Reopen(right, []Correction{c}, "R. Quill", phones, true); len(res.Requests) != 1 || len(w.rec("2001").Reopened) != 1 {
		t.Errorf("%+v", res)
	}

	// Fewer miles, found late, with nothing known about Medicare's answer.
	less, _ := engine.ParseQuantity("8.4")
	for i := range right.Trips {
		if right.Trips[i].TripID == "2001" {
			right.Trips[i].Mileage.Charted = &less
		}
	}
	c.ID, c.Changes, c.DecidedOn, c.AppealRights = "cor10", []Correctness{{"miles_tenths", "94", "84", ""}}, "", nil
	c.Claim.OriginalNumber = "1126360123456"
	res, err = w.Reopen(right, []Correction{c}, "R. Quill", nil, false)
	if err != nil || len(res.Requests) != 1 {
		t.Fatal(err, res)
	}
	hand := strings.Join(res.Requests[0].ByHand, "\n")
	if !strings.Contains(hand, "60 days") || !strings.Contains(hand, "phone number") || strings.Contains(hand, "ICN") || !strings.Contains(res.Requests[0].Text, "1126360123456") {
		t.Error(hand)
	}
	// Sent as a new claim without that fact, it goes with a warning.
	sent, err := w.Correct(right, []Correction{c}, "R. Quill")
	if err != nil || len(sent.Files) != 1 || len(sent.Warnings) != 1 || !strings.Contains(sent.Warnings[0], "MA130") {
		t.Errorf("%v %+v", err, sent)
	}
	if strings.Contains(q.Text, "%!") {
		t.Error(q.Text)
	}
	t.Log("\n" + q.Text)
}
