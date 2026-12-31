package engine

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestDollars(t *testing.T) {
	for cents, want := range map[int64]string{0: "$0.00", 99999: "$999.99", 100000: "$1,000.00", 135680: "$1,356.80", 123456789: "$1,234,567.89"} {
		if got := dollars(cents); got != want {
			t.Errorf("%d: %s, want %s", cents, got, want)
		}
	}
}

func TestExplain(t *testing.T) {
	says := func(r Result, want ...string) {
		t.Helper()
		s := r.Explain("2026-12-01")
		for _, w := range want {
			if !strings.Contains(s, w) {
				t.Errorf("no %q in\n%s", w, s)
			}
		}
		if strings.Contains(s, "%!") || regexp.MustCompile(`[ \t]\n`).MatchString(s) {
			t.Errorf("badly written:\n%s", s)
		}
	}
	says(check(t, emergency()), "READY. Claim LM", "goes to Medicare Part B", "A0429  RH", "$1,", "What was checked")
	bad := emergency()
	bad.Necessity.Reason = ""
	says(check(t, bad), "HELD. A person has to settle one thing.", "Why an ambulance: The chart")
	says(check(t, crash(AutoNoFault, "2026-08-20")), "Pretend Accident Insurer was billed on 2026-08-20 and kept silent", "Where the rules come from", "https://")
	b, _, _ := texasDay()
	rep := b.Check()
	says(rep.Results[0], "READY, on the claim of trip 1003 (LM")
	none := emergency()
	none.Outcome = NoTransport
	none.Care = Care{}
	says(check(t, none), "NOT BILLED.")
}

// Every rule the engine names has words for people.
func TestRulesHaveWords(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	seen := 0
	for _, f := range files {
		raw, _ := os.ReadFile(f)
		for _, m := range regexp.MustCompile(`const rule = "([a-z_]+)"`).FindAllStringSubmatch(string(raw), -1) {
			if seen++; ruleWords[m[1]] == "" {
				t.Errorf("%s has no words", m[1])
			}
		}
	}
	if seen < 20 {
		t.Errorf("found only %d rules", seen)
	}
}
