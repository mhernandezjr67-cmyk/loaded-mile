package flow

import (
	"slices"
	"testing"

	"loadedmile/claims/pretend"
)

// An enrollment that ran out: every claim comes back, is counted once, and goes again.
func TestRefusedAlike(t *testing.T) {
	w := start(t)
	b := many(7)
	ids := []string{}
	for i, r := range b.Check().Results {
		ids = append(ids, r.ClaimID)
		why := "A3:24:85" // not approved to send claims
		if i == 6 {
			why = "A7:255"
		}
		w.house.Refuse[r.ClaimID] = &pretend.Refusal{By: "payer", Status: why, Times: 1}
	}
	w.send(b)
	w.poll(b)
	s := w.Summary()
	if len(s.NeedsPerson) != 7 || len(s.Alike) != 1 || s.Alike[0].Claims != 6 || !slices.Contains(s.Alike[0].Codes, "A3:24:85") || !slices.Contains(ids[:6], s.Alike[0].Example) {
		t.Fatalf("%d need a person, %+v", len(s.NeedsPerson), s.Alike)
	}
	if _, err := w.ReleaseAlike(b, "LMX"); err == nil {
		t.Error("released a claim nobody knows")
	}
	b.Trips[2].Crew = nil // one trip no longer passes
	res, err := w.ReleaseAlike(b, s.Alike[0].Example)
	if err != nil || len(res.Files) != 1 || len(res.Files[0].Claims) != 5 || len(res.Kept) != 1 || res.Kept[0].ClaimID != ids[2] {
		t.Fatalf("%v %+v", err, res)
	}
	w.poll(b)
	s = w.Summary()
	if s.Counts[PayerTook] != 5 || len(s.NeedsPerson) != 2 || len(s.Alike) != 0 {
		t.Errorf("%+v", s)
	}
	if _, err := w.ReleaseAlike(b, res.Files[0].Claims[0].ClaimID); err == nil {
		t.Error("an accepted claim was released")
	}
}
