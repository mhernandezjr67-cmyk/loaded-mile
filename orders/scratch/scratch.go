// Package scratch hands each test an empty database.
package scratch

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"loadedmile/orders/desk"
)

// DB empties the database in TEST_DATABASE_URL and lends it to one test at a time,
// also when several packages are tested at once. The login needs CREATEROLE.
func DB(t testing.TB) string {
	t.Helper()
	desk.HashTurns = 1000
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("set TEST_DATABASE_URL to run")
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(ctx) }) //nolint:errcheck // closing also gives back the lock
	if !strings.HasSuffix(c.Config().Database, "test") {
		t.Fatal(`TEST_DATABASE_URL must name a database that ends in "test", because the tests wipe it`)
	}
	if _, err := c.Exec(ctx, "SELECT pg_advisory_lock(7203165); DROP SCHEMA IF EXISTS orders CASCADE"); err != nil {
		t.Fatal(err)
	}
	return dsn
}
