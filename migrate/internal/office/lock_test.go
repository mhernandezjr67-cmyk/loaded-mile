package office

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// The work folder is taken by a running program, and by nothing else: not by what stands in
// a file that a power cut left, and not in a copy (stress/FINDINGS.md 24).
func TestLock(t *testing.T) {
	now := func() string { return "2026-12-31T00:00:00Z" }
	work := t.TempDir()
	o, err := Open(t.TempDir(), work, "2026-12-31", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.TempDir(), work, "2026-12-31", now); err == nil {
		t.Fatal("two programs could use one work folder")
	}
	b, err := os.ReadFile(filepath.Join(work, "in-use"))
	if err != nil {
		t.Fatalf("the folder can not be copied while it is used: %v", err)
	}
	for _, left := range [][]byte{b, []byte(strconv.Itoa(os.Getpid())), []byte("1")} { // 1 always runs
		twin := t.TempDir()
		if err := os.WriteFile(filepath.Join(twin, "in-use"), left, 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Open(t.TempDir(), twin, "2026-12-31", now)
		if err != nil {
			t.Fatalf("a file with %q in it closed the folder: %v", left, err)
		}
		c.Close()
	}
	o.Close()
	if o, err = Open(t.TempDir(), work, "2026-12-31", now); err != nil {
		t.Fatalf("after the first one ended: %v", err)
	}
	o.Close()
}
