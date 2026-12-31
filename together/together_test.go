package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/ops/pg"
)

// The parts this program runs itself are started from its own file, which is the
// test's while testing.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "part-") {
		main()
		return
	}
	os.Exit(m.Run())
}

// A few days of trips through all the real programs, with some of them dying.
// This is the test that notices when a change in one part stops another.
func TestEverythingTogether(t *testing.T) {
	if testing.Short() {
		t.Skip("takes a few minutes")
	}
	if _, err := pg.FindBin(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal(err)
		}
		t.Skip("PostgreSQL is not on this computer")
	}
	ctx, stop := context.WithTimeout(context.Background(), 18*time.Minute)
	defer stop()
	dir := t.TempDir()
	os.Chmod(filepath.Dir(dir), 0o755) //nolint:errcheck // when root runs this, the database runs as somebody else
	p := Plan{Dir: dir, Repo: "..", Trips: 60, Days: 5, Seed: 4, Patched: true, KillEvery: 9 * time.Second, Helping: helping(helpers), Say: func(f string, a ...any) { fmt.Printf(f+"\n", a...) }}
	if err := play(ctx, p); err != nil {
		for _, n := range []string{"app", "gateway", "coverage", "clients"} {
			raw, _ := os.ReadFile(filepath.Join(dir, n+".log"))
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			t.Logf("%s ended with:\n%s", n, strings.Join(lines[max(0, len(lines)-6):], "\n"))
		}
		t.Fatal(err)
	}
}

func TestRepeatableForms(t *testing.T) {
	if usDate("2026-03-09") != "03/09/2026" || later("2026-02-27", 4) != "2026-03-03" || nextMonth("2026-12") != "2027-01" || money(-5) != "-$0.05" {
		t.Error("dates or money")
	}
	// The published test secret of RFC 6238, at 59 seconds.
	if c := code("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", time.Unix(59, 0)); c != "287082" {
		t.Error("the authenticator code is", c)
	}
}
