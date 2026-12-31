package pg

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// A reader sees the rows of its one database, changes none, and gets into no other.
func TestReader(t *testing.T) {
	bin, err := FindBin()
	if err != nil {
		t.Skip(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stop()
	port, err := FreePort(0)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "ops-pg-") // t.TempDir makes a folder PostgreSQL's own user cannot reach
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := Local(bin, filepath.Join(dir, "pg"), port)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer s.Stop() //nolint:errcheck // the folder goes anyway
	link := map[string]string{}
	for _, db := range []string{"books", "other"} {
		if link[db], err = s.Ensure(ctx, db, "abcd1234"); err != nil {
			t.Fatal(err)
		}
	}
	try := func(url, q string) error {
		c, err := pgx.Connect(ctx, url)
		if err != nil {
			return err
		}
		defer c.Close(ctx) //nolint:errcheck // answered already
		_, err = c.Exec(ctx, q)
		return err
	}
	read := ""
	for range 2 { // the second start changes an existing login
		if read, err = s.Reader(ctx, "books", "books_reader", "1234abcd"); err != nil {
			t.Fatal(err)
		}
	}
	if err := try(link["books"], `create schema x; create table x.claims(n int); insert into x.claims values (7)`); err != nil { // made after the reader
		t.Fatal(err)
	}
	if err := try(read, `do $$ begin if (select sum(n) from x.claims) <> 7 then raise 'wrong'; end if; end $$`); err != nil {
		t.Errorf("it cannot read: %v", err)
	}
	for _, q := range []string{`insert into x.claims values (8)`, `set default_transaction_read_only = off; insert into x.claims values (8)`, `create table mine(n int)`, `create schema mine`, `create role r2`} {
		if try(read, q) == nil {
			t.Errorf("a reader could do this: %s", q)
		}
	}
	elsewhere, err := pgx.ParseConfig(read)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere.Database = "other"
	if c, err := pgx.ConnectConfig(ctx, elsewhere); err == nil {
		c.Close(ctx) //nolint:errcheck // it should not have opened
		t.Error("a reader of one database got into another")
	}
}
