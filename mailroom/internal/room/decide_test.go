package room_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"loadedmile/mailroom/internal/match"
	"loadedmile/mailroom/internal/room"
)

func paper(t *testing.T, r *room.Room, id, kind string, g *room.Signature) string {
	t.Helper()
	d := &room.Document{Schema: room.Schema, DocID: id, Status: "review", Kind: kind, Signature: g, Facts: []room.Fact{}, Reasons: []room.Reason{{Code: "signature_unclear", Message: "?"}},
		Match: room.Match{Status: "trip", AgencyID: "BAY", TripID: "BAY-1", TripIDs: []string{"BAY-1"}}}
	if err := r.Store.Put(d); err != nil {
		t.Fatal(err)
	}
	return id
}

func bay(ids ...string) *match.Book {
	b := &match.Book{}
	for _, id := range ids {
		b.Trips = append(b.Trips, match.Trip{AgencyID: "BAY", TripID: id, ClaimID: "C-" + id, Patient: match.Patient{Name: "Pat Madeup", DOB: "1950-01-01"}, ServiceDate: "2026-03-01"})
	}
	return b
}

// A person can say a paper is signed, and their word goes on with it.
func TestSignedByAPersonsWord(t *testing.T) {
	st, err := room.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := room.New(bay("BAY-1"), st, "2026-12-30")
	say := func(id string, g *room.Signed) (*room.Document, error) {
		return r.Decide(id, room.Decision{Action: "release", By: "Pat", Signature: g})
	}
	place := &room.Box{Page: 1, X: .1, Y: .8, W: .4, H: .05}

	d, err := say(paper(t, r, "d-000000000001-1", "pcs", &room.Signature{Present: "unclear", Box: place}), &room.Signed{Present: "yes", SignedOn: "2026-02-20"})
	if err != nil {
		t.Fatal(err)
	}
	if g := d.Signature; d.Status != "clear" || g.Present != "yes" || g.SignedOn != "2026-02-20" || g.How != "person" || g.Box == nil {
		t.Errorf("%s %+v", d.Status, g)
	}
	if len(d.Reviewed.Changes) != 2 || d.Reviewed.Changes[0].From != "unclear" || d.Reviewed.Changes[0].To != "yes" {
		t.Errorf("what changed was not kept: %+v", d.Reviewed.Changes)
	}

	if _, err := say(paper(t, r, "d-000000000007-1", "pcs", &room.Signature{Present: "unclear"}), nil); !errors.Is(err, room.ErrInput) {
		t.Error("a PCS form went on, and nobody said whether it is signed")
	}
	other := paper(t, r, "d-000000000002-1", "other", &room.Signature{Present: "yes"})
	for _, g := range []*room.Signed{nil, {Present: "no"}} {
		if _, err := say(other, g); !errors.Is(err, room.ErrInput) {
			t.Errorf("a paper of no known kind went on with %+v", g)
		}
	}
	if d, err = say(other, &room.Signed{Present: "yes"}); err != nil || d.Status != "clear" {
		t.Errorf("a signed paper of no known kind stayed behind: %v", err)
	}

	form := paper(t, r, "d-000000000003-1", "signature_form", nil)
	for _, g := range []*room.Signed{nil, {Present: "yes"}, {Present: "maybe"}, {Present: "yes", Who: "neighbor"}, {Present: "no", Who: "patient"},
		{Present: "yes", Who: "patient", SignedOn: "03/01/2026"}, {Present: "yes", Who: "patient", SignedOn: "2999-01-01"}} {
		if _, err := say(form, g); !errors.Is(err, room.ErrInput) {
			t.Errorf("a signature form went on with %+v", g)
		}
	}
	if d, _ := st.Get(form); d.Status != "review" || d.Signature != nil {
		t.Error("a decision that was refused left something behind")
	}
	if d, err = say(form, &room.Signed{Present: "yes", Who: "representative", SignedOn: "2026-03-01"}); err != nil || d.Signature.Who != "representative" {
		t.Errorf("%v %+v", err, d)
	}

	// Naming the kind and the signature together, as somebody does with an unknown paper.
	d, err = r.Decide(paper(t, r, "d-000000000004-1", "other", nil), room.Decision{Action: "release", By: "Pat", Kind: "signature_form", Signature: &room.Signed{Present: "yes", Who: "patient"}})
	if err != nil || d.Kind != "signature_form" || d.Signature.Who != "patient" {
		t.Errorf("%v %+v", err, d)
	}
	if _, err := say(paper(t, r, "d-000000000005-1", "pcs", nil), &room.Signed{Present: "yes", Who: "patient"}); !errors.Is(err, room.ErrInput) {
		t.Error("a PCS form took a patient's signature")
	}
	if _, err := say(paper(t, r, "d-000000000006-1", "legal_letter", nil), &room.Signed{Present: "yes"}); !errors.Is(err, room.ErrInput) {
		t.Error("a legal letter went on")
	}
}

// The trip list is written by another program while the mailroom runs.
func TestTripListFollowed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trips.json")
	at := time.Now().Add(-time.Hour)
	put := func(b []byte) {
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Minute)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	list := func(ids ...string) []byte { b, _ := json.Marshal(bay(ids...)); return b }
	put(list("BAY-1"))
	book, err := room.LoadBook(path)
	if err != nil {
		t.Fatal(err)
	}
	r := room.New(book, nil, "")
	r.Follow(path)
	has := func(want int, what string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); len(r.Book().Trips) != want; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: %d trips, want %d", what, len(r.Book().Trips), want)
			}
		}
	}
	has(1, "at the start")
	put(list("BAY-1", "BAY-2"))
	has(2, "after a trip was added")
	put([]byte(`{"trips":[{"agency`))
	time.Sleep(1100 * time.Millisecond)
	has(2, "while the file is half written")
	os.Remove(path)
	time.Sleep(1100 * time.Millisecond)
	has(2, "while the file is gone")
	put(list("BAY-1", "BAY-2", "BAY-3"))
	has(3, "when it is whole again")
	if r.Today() != time.Now().Format("2006-01-02") {
		t.Error("the day does not follow the clock")
	}
}
