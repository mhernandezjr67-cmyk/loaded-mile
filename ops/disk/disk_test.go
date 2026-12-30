package disk

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReserve(t *testing.T) {
	dir := t.TempDir()
	r := Reserve{filepath.Join(dir, "reserve"), piece + 5}
	if err := r.Hold(Room{Free: 5 << 20}); err != nil || r.Release() != 0 {
		t.Fatal("it must not take the last of the space")
	}
	if err := r.Hold(Room{Free: 200 << 20}); err != nil {
		t.Fatal(err)
	}
	m, err := Measure(dir, 40<<20)
	if err != nil || m.Used != r.Size || m.Free != 40<<20-r.Size || r.Left() != 2 || !r.Needed(m) {
		t.Fatalf("%+v %v", m, err)
	}
	if n := r.Release(); n != piece || Size(dir) != 5 || r.Left() != 1 {
		t.Fatalf("one piece should go back, not %d", n)
	}
	if n := r.Release(); n != 5 || Size(dir) != 0 || r.Release() != 0 {
		t.Fatalf("then the last one, not %d", n)
	}
	if err := os.WriteFile(filepath.Join(dir, "x"), make([]byte, 11<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if m, _ := Measure(dir, 10<<20); m.Free != 0 || m.Share() != 0 {
		t.Fatalf("over the limit should be no room: %+v", m)
	}
}

// A log that is open and growing must count at once, on Windows too.
func TestGrowingFile(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for i := range 3 {
		if _, err := f.Write(make([]byte, 1<<20)); err != nil {
			t.Fatal(err)
		}
		if n := Size(dir); n != int64(i+1)<<20 {
			t.Fatalf("%d MB written, but %d bytes counted", i+1, n)
		}
	}
}
