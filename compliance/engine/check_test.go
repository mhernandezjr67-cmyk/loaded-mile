package engine_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// refused checks that something failed, and for the right reason.
func refused(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the error is %v, and should mention %q", err, want)
	}
}

// ready opens a new folder with staff loaded and screened.
func ready(t *testing.T) *engine.Book {
	t.Helper()
	b := empty(t)
	must[engine.StaffOut](t)(b.StaffLoad(sample.Staff()))
	screen(t, b, sample.ListDate, sample.AsOf)
	return b
}

func empty(t *testing.T) *engine.Book {
	t.Helper()
	b := must[*engine.Book](t)(engine.Open(t.TempDir()))
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func screen(t *testing.T, b *engine.Book, listDate, asOf engine.Date) engine.ScreenOut {
	t.Helper()
	path := filepath.Join(t.TempDir(), "list.csv")
	if err := os.WriteFile(path, []byte(sample.ExclusionList), 0o600); err != nil {
		t.Fatal(err)
	}
	return must[engine.ScreenOut](t)(b.Screen(engine.ScreenIn{AsOf: asOf, Path: path, ListDate: listDate}))
}

func bad(fs []engine.Finding) []string {
	out := []string{}
	for _, f := range fs {
		if f.Result == "stop" || f.Result == "review" {
			out = append(out, f.Result+" "+f.Check+": "+f.Why)
		}
	}
	return out
}

func TestGoodClaimsPass(t *testing.T) {
	b := ready(t)
	out := must[engine.CheckOut](t)(b.Check(sample.Input(sample.Good()...)))
	for _, r := range out.Results {
		if r.Decision != "clear" {
			t.Errorf("claim %s is %s: %s", r.ClaimID, r.Decision, strings.Join(bad(r.Findings), " | "))
		}
		for _, f := range r.Findings { // a note on a perfect claim is noise people learn to skip
			if f.Result == "note" && f.Check != "right_patient" && r.ClaimID != "C-6" {
				t.Errorf("claim %s has a needless note: %s", r.ClaimID, f.Why)
			}
		}
	}
	if out.Counts != (engine.CheckCounts{Clear: len(sample.Good())}) {
		t.Errorf("the counts are %+v", out.Counts)
	}
}

func TestBadClaimsAreCaught(t *testing.T) {
	covered := map[string]bool{}
	for _, c := range sample.Bad() {
		t.Run(c.Name, func(t *testing.T) {
			b := ready(t)
			r := must[engine.CheckOut](t)(b.Check(sample.Input(c.Make("X")))).Results[0]
			if !slices.ContainsFunc(r.Findings, func(f engine.Finding) bool { return f.Check == c.Check && f.Result == c.Result }) {
				t.Errorf("%s should give %s. It gave: %s", c.Check, c.Result, strings.Join(bad(r.Findings), " | "))
			}
			t.Log(strings.Join(bad(r.Findings), "\n"))
			covered[c.Check+" "+c.Result] = true
		})
	}
}
