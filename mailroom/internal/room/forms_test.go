package room_test

import (
	"context"
	"path/filepath"
	"testing"

	"loadedmile/mailroom/internal/fake"
	"loadedmile/mailroom/internal/room"
	"loadedmile/mailroom/internal/scan"
	"loadedmile/mailroom/internal/score"
)

// Signature forms that go on by themselves must name the right signer, and those that
// lack something must reach a person.
func TestForms(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	if err := scan.Ready(); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	if err := fake.Build(dir, "forms", 16, 3); err != nil {
		t.Fatal(err)
	}
	book, err := room.LoadBook(filepath.Join(dir, "trips.json"))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	st, err := room.OpenStore(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := room.New(book, st, "2026-12-30").Folder(context.Background(), filepath.Join(dir, "inbox"), nil, nil); err != nil {
		t.Fatal(err)
	}
	rep, err := score.Run(filepath.Join(dir, "truth.json"), out)
	if err != nil {
		t.Fatal(err)
	}
	if rep.WrongTrip != 0 || rep.SentWrong != 0 || rep.Unaccounted != 0 {
		t.Errorf("%d tied to a wrong trip, %d sent on with a mistake, %d pages lost", rep.WrongTrip, rep.SentWrong, rep.Unaccounted)
	}
	if rep.Kind.Right*10 < rep.Kind.All*8 {
		t.Errorf("right kind: %v", rep.Kind)
	}
}
