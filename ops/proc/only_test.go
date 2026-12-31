package proc

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestOnly(t *testing.T) {
	p := filepath.Join(t.TempDir(), "only-one")
	f, err := Only(p)
	if err != nil {
		t.Fatal(err)
	}
	if g, err := Only(p); !errors.Is(err, ErrHeld) {
		if err == nil {
			g.Close()
		}
		t.Fatalf("a second one got it too: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	g, err := Only(p)
	if err != nil {
		t.Fatalf("after the first one ended: %v", err)
	}
	g.Close()
}
