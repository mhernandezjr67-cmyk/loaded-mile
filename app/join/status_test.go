package join

import (
	"testing"

	"loadedmile/app/parts"
)

func TestStand(t *testing.T) {
	say := func(day, next, again string, slow bool) *stand {
		return &stand{parts.ClaimStatus{Status: "pending", Next: next, LookAgain: again, Slow: slow}, day}
	}
	for _, x := range []struct {
		name       string
		s          *stand
		today      string
		due, quiet bool
	}{
		{"never asked", nil, "2026-05-01", true, false},
		{"the payer has it", say("2026-05-01", "wait", "2026-05-16", false), "2026-05-15", false, true},
		{"the day to look again", say("2026-05-01", "wait", "2026-05-16", false), "2026-05-16", true, false},
		{"it has had it too long", say("2026-05-01", "wait", "2026-05-16", true), "2026-05-02", false, false},
		{"a person has to act", say("2026-05-01", "person", "", false), "2026-05-02", false, false},
		{"two weeks later", say("2026-05-01", "person", "", false), "2026-05-15", true, false},
	} {
		if d, q := x.s.due(x.today), x.s.quiet(x.today); d != x.due || q != x.quiet {
			t.Errorf("%s: due %v, quiet %v", x.name, d, q)
		}
	}
}
