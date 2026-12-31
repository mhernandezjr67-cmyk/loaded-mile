package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// pretend writes a backup that needs no database.
func pretend(t *testing.T, s Store, at time.Time, words string) Manifest {
	t.Helper()
	h := sha256.Sum256([]byte(words))
	m := Manifest{ID: at.UTC().Format(stamp), At: at.UTC(), Roles: File{Name: "roles.sql.age", Bytes: int64(len(words)), SHA256: hex.EncodeToString(h[:])}}
	dir := filepath.Join(s.Dir, m.ID)
	b, _ := json.Marshal(m)
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "roles.sql.age"), []byte(words), 0o600), os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0o600)); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSecondCopy(t *testing.T) {
	s, to := Store{Dir: t.TempDir(), Keep: Keep{Recent: 2}}, t.TempDir()
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	copyAway := func(first bool, want int) {
		t.Helper()
		if n, err := s.CopyAway(t.Context(), to, first); err != nil || n != want {
			t.Fatalf("copied %d, not %d: %v", n, want, err)
		}
	}
	list := func() int { l, _ := Store{Dir: to}.List(); return len(l) }
	pretend(t, s, at, "one")
	copyAway(true, 1)
	copyAway(false, 0)
	// Several made while the drive was away: they all follow, and old ones go.
	pretend(t, s, at.Add(time.Hour), "two")
	pretend(t, s, at.Add(2*time.Hour), "three")
	copyAway(false, 2)
	if list() != 2 {
		t.Errorf("%d are kept there, not 2", list())
	}
	copyAway(false, 0) // and the dropped one does not come back

	// The drive is unplugged and an empty folder is left in its place.
	away := to
	to = t.TempDir()
	if _, err := s.CopyAway(t.Context(), to, false); !errors.Is(err, ErrNoMark) {
		t.Fatalf("wrote to an empty folder: %v", err)
	}
	if _, err := s.CopyAway(t.Context(), filepath.Join(to, "gone"), true); err == nil {
		t.Fatal("made a folder of its own")
	}
	to = away

	// A damaged backup is not copied, and does not stop the good one.
	m := pretend(t, s, at.Add(3*time.Hour), "four")
	if err := os.WriteFile(filepath.Join(s.Dir, m.ID, "roles.sql.age"), []byte("fouR"), 0o600); err != nil {
		t.Fatal(err)
	}
	pretend(t, s, at.Add(4*time.Hour), "five")
	if n, err := s.CopyAway(t.Context(), to, false); n != 1 || err == nil {
		t.Fatalf("copied %d: %v", n, err)
	}
	if _, err := (Store{Dir: to}).Get(m.ID); err == nil {
		t.Error("the damaged one arrived")
	}
	if left, _ := filepath.Glob(filepath.Join(to, "partial-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}
