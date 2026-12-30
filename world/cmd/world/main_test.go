package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loadedmile/world"
)

func TestMake(t *testing.T) {
	dir := t.TempDir()
	if err := run([]string{"make", "-trips", "300", "-out", dir, "-key", filepath.Join(dir, "key.jsonl")}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{"trips.jsonl": 300, "key.jsonl": 300, "agencies.jsonl": 6} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || strings.Count(string(b), "\n") != want {
			t.Errorf("%s: %d lines, want %d (%v)", name, strings.Count(string(b), "\n"), want, err)
		}
	}
	if err := answer(world.Make(1, 300), "HBR", dir, dir, "2027-01-01"); err == nil {
		t.Error("it took files that are not claims")
	}
}
