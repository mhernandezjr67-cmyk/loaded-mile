package mangle

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

// A test that never finds anything proves nothing, so this plants faults of
// each kind and checks that they are found, once each, with the file behind it.
func TestFindsPlantedFaults(t *testing.T) {
	out := t.TempDir()
	t.Setenv("STRESS_OUT", out)
	t.Setenv("STRESS_FOR", "300ms")
	seed := []byte(`{"amount": 100, "lines": [{"n": 1}, {"n": 2}], "day": "2026-12-30"}`)
	Loop(t, "planted", func(r *rand.Rand) []byte { return JSON(r, seed) }, func(in []byte) error {
		var v struct {
			Amount int64
			Lines  []struct{ N int64 }
		}
		if err := json.Unmarshal(in, &v); err != nil {
			return err
		}
		if v.Amount < 0 {
			return Break("below zero: %d", v.Amount)
		}
		_ = v.Lines[0] // no lines at all: a crash
		return nil
	})
	raw, err := os.ReadFile(filepath.Join(out, "planted.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Tries, Taken, Refused int
		Findings              []Finding
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, f := range got.Findings {
		kinds[f.Kind]++
		if _, err := os.Stat(filepath.Join(out, f.Input)); err != nil {
			t.Errorf("no file for %s: %v", f.Sign, err)
		}
	}
	if kinds["rule"] != 1 || kinds["panic"] != 1 || got.Taken == 0 || got.Refused == 0 {
		t.Errorf("%+v", got)
	}
}

func TestSameSeedSameDamage(t *testing.T) {
	seed := []byte(`{"a": [1, 2, {"b": "2026-12-30"}], "c": null, "d": true}`)
	for i := range uint64(500) {
		a, b := rand.New(rand.NewPCG(i, 1)), rand.New(rand.NewPCG(i, 1))
		if x, y := string(JSON(a, seed)), string(JSON(b, seed)); x != y {
			t.Fatalf("seed %d gives %s and %s", i, x, y)
		}
		if x, y := string(Text(a, []byte("ISA*1~GS*2~ST*3~"))), string(Text(b, []byte("ISA*1~GS*2~ST*3~"))); x != y {
			t.Fatalf("seed %d gives %q and %q", i, x, y)
		}
	}
}

func TestAdd(t *testing.T) {
	for _, c := range []struct {
		a, b int64
		ok   bool
	}{{1, 2, true}, {1<<62 + 1<<61, 1 << 62, false}, {-1 << 63, -1, false}, {5, -7, true}} {
		if _, ok := Add(c.a, c.b); ok != c.ok {
			t.Errorf("%d + %d: %v", c.a, c.b, ok)
		}
	}
}
