package disk

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	for _, s := range []string{"a long first text", "short", ""} {
		if err := Write(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(p); err != nil || string(b) != s {
			t.Fatalf("%q %v, want %q", b, err, s)
		}
	}
	if err := Write(filepath.Join(p, "in-a-file"), nil, 0o600); err == nil {
		t.Error("nowhere to write, and no error")
	}
	if l, _ := os.ReadDir(filepath.Dir(p)); len(l) != 1 {
		t.Errorf("%d files are left", len(l))
	}
}
