package pg

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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
	if open, most, err := s.Crowd(ctx); err != nil || open < 1 || most != Connections {
		t.Errorf("%d of %d connections, %v", open, most, err)
	}
	if err := s.Exec(ctx, "postgres", `do $$ begin if lower('NUÑEZ É Ł') <> 'nuñez é ł' or upper('josé') <> 'JOSÉ' then raise 'capitals'; end if; end $$`); err != nil {
		t.Errorf("names with accents cannot be found: %v", err)
	}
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

func TestCache(t *testing.T) {
	for all, want := range map[int64]int64{0: 128, 1 << 30: 128, 8 << 30: 1024, 64 << 30: 2048} {
		if got := cache(all); got != want {
			t.Errorf("%d GB: %d MB, not %d", all>>30, got, want)
		}
	}
}

// A system update that brings a newer PostgreSQL must not stop the software.
func TestTheVersionThatMadeTheDataIsUsed(t *testing.T) {
	both := []string{"/usr/lib/postgresql/17/bin", "/usr/lib/postgresql/16/bin"}
	if d, err := pick("16", "", both); err != nil || d != both[1] {
		t.Errorf("%s %v", d, err)
	}
	if d, err := pick("16", "/opt/pg/16/bin", both); err != nil || d != "/opt/pg/16/bin" {
		t.Errorf("the setting is not used: %s %v", d, err)
	}
	for _, c := range [][]string{both[:1], nil} {
		if _, err := pick("16", "", c); err == nil || !strings.Contains(err.Error(), "PostgreSQL 16") {
			t.Errorf("%v: %v", c, err)
		}
	}
	if _, err := pick("", "", both); err == nil {
		t.Error("an empty version file was believed")
	}
}
