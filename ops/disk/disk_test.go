package disk

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReserve(t *testing.T) {
	dir := t.TempDir()
	r := Reserve{filepath.Join(dir, "reserve"), 3<<20 + 5}
	if err := r.Hold(Room{Free: 5 << 20}); err != nil || r.Release() {
		t.Fatal("it must not take the last of the space")
	}
	if err := r.Hold(Room{Free: 100 << 20}); err != nil {
		t.Fatal(err)
	}
	m, err := Measure(dir, 10<<20)
	if err != nil || m.Used != r.Size || m.Free != 10<<20-r.Size {
		t.Fatalf("%+v %v", m, err)
	}
	if !r.Release() || Size(dir) != 0 {
		t.Fatal("space not given back")
	}
	if err := os.WriteFile(filepath.Join(dir, "x"), make([]byte, 11<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if m, _ := Measure(dir, 10<<20); m.Free != 0 || m.Share() != 0 {
		t.Fatalf("over the limit should be no room: %+v", m)
	}
}
