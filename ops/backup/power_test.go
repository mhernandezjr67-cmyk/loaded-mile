package backup

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// What a power cut can leave behind must not stop the next start, and a
// database never disappears between two steps.
func TestAfterThePowerWent(t *testing.T) {
	ctx := t.Context()
	srv := server(t)
	const db = "lm_power"
	addr, err := srv.Ensure(ctx, db, strings.Repeat("ab", 24))
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Exec(ctx, db, `create table t(x int)`, `insert into t values (7)`, `grant select on t to `+db); err != nil {
		t.Fatal(err)
	}
	works := func(when string) {
		t.Helper()
		c, err := pgx.Connect(ctx, addr)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		defer c.Close(ctx) //nolint:errcheck // only read
		var x int
		if err := c.QueryRow(ctx, `select x from public.t`).Scan(&x); err != nil || x != 7 {
			t.Fatalf("%s: %d %v", when, x, err)
		}
	}
	works("at first")
	// The second rename cannot be done, so the first may not stay done.
	if _, err := Swap(ctx, srv, db, "lm_power_before_1", "lm_power_failed_1"); err == nil {
		t.Fatal("a copy that is not there was put in place")
	}
	if all, err := srv.Everything(ctx); err != nil || !slices.Contains(all, db) || slices.Contains(all, "lm_power_failed_1") {
		t.Fatalf("the database was moved away: %v %v", all, err)
	}
	works("after a swap that failed")
	// The door was shut for a copy when the power went.
	if err := lock(ctx, srv, db); err != nil {
		t.Fatal(err)
	}
	if c, err := pgx.Connect(ctx, addr); err == nil {
		c.Close(ctx)
		t.Fatal("the door was not shut")
	}
	if err := srv.Open(ctx); err != nil {
		t.Fatal(err)
	}
	works("after the door was opened again")
	if runtime.GOOS != "linux" {
		return
	}
	// The number in the old lock file belongs to another program now, here to this test.
	if err := srv.Stop(); err != nil {
		t.Fatal(err)
	}
	lockFile := filepath.Join(srv.Dir, "data", "postmaster.pid")
	if err := os.WriteFile(lockFile, fmt.Appendf(nil, "%d\n%s\n1798700000\n5432\n\n127.0.0.1\n         0         0\nready   \n", os.Getpid(), filepath.Join(srv.Dir, "data")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("with an old lock file: %v", err)
	}
	works("after a start with an old lock file")
}
