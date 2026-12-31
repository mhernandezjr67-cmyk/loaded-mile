package desk

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/facilities/internal/scratch"
)

// A start does not wait for somebody who is only reading, such as a backup, when the tables are already right.
func TestStartWhileRead(t *testing.T) {
	dsn, ctx := scratch.DB(t), context.Background()
	for range 2 {
		if err := Migrate(ctx, dsn); err != nil {
			t.Fatal(err)
		}
	}
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx) //nolint:errcheck // the test is over
	if _, err := c.Exec(ctx, "BEGIN; SELECT * FROM facilities.log"); err != nil {
		t.Fatal(err)
	}
	quick, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := Migrate(quick, dsn); err != nil {
		t.Fatalf("a start waits for a reader: %v", err)
	}
	// An older set of tables is built again.
	if _, err := c.Exec(ctx, "ROLLBACK; UPDATE facilities.built SET hash='old'; DROP TRIGGER no_change ON facilities.log"); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := c.QueryRow(ctx, "SELECT count(*) FROM pg_trigger WHERE tgname='no_change' AND tgrelid='facilities.log'::regclass").Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d triggers, %v", n, err)
	}
}
