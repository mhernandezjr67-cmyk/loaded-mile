package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// The columns this program reads, as the app folder has them.
const tables = `DROP SCHEMA IF EXISTS app CASCADE; CREATE SCHEMA app;
CREATE TABLE app.txns (agency_id text, txn_id bigint GENERATED ALWAYS AS IDENTITY, kind text, date date, saved_at timestamptz);
CREATE TABLE app.entries (agency_id text, txn_id bigint, account text, cents bigint);`

type books struct {
	t   *testing.T
	db  *pgx.Conn
	dir string
}

func open(t *testing.T) *books {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(context.Background()) })
	if !strings.HasSuffix(db.Config().Database, "test") {
		t.Fatal("the test database's name must end in test: its tables are dropped")
	}
	t.Setenv("DATABASE_URL", url)
	b := &books{t, db, t.TempDir()}
	b.do(tables)
	return b
}

func (b *books) do(sql string, args ...any) {
	b.t.Helper()
	if _, err := b.db.Exec(context.Background(), sql, args...); err != nil {
		b.t.Fatal(err)
	}
}

// book adds one event that was saved some minutes ago.
func (b *books) book(agency, kind, day, debit, credit string, cents int64, ago int) {
	b.t.Helper()
	b.do(`WITH x AS (INSERT INTO app.txns (agency_id, kind, date, saved_at) VALUES ($1,$2,$3,now()-make_interval(mins=>$7)) RETURNING txn_id)
		INSERT INTO app.entries SELECT $1, txn_id, a, c FROM x, (VALUES ($4::text,$6::bigint),($5::text,-$6::bigint)) v(a,c)`, agency, kind, day, debit, credit, cents, ago)
}

func (b *books) run(args ...string) (string, error) {
	var out bytes.Buffer
	err := do(context.Background(), append(args, "-agency", "BAY", "-map", "examples/accounts.json", "-data", filepath.Join(b.dir, "data"), "-out", filepath.Join(b.dir, "out")), &out)
	return out.String(), err
}

func TestClosingMonths(t *testing.T) {
	b := open(t)
	b.book("BAY", "charge", "2026-03-05", "owed", "charges", 100000, 60)
	b.book("NLM", "charge", "2026-03-05", "owed", "charges", 999999, 60) // another agency
	b.book("BAY", "deposit", "2026-04-02", "bank", "payer_cash_due", 5000, 60)
	if out, err := b.run("close", "-month", "2026-03"); err != nil || !strings.Contains(out, "2 lines, 0 late") {
		t.Fatalf("%s %v", out, err)
	}
	first, err := os.ReadFile(filepath.Join(b.dir, "out", "BAY-2026-03-quickbooks.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.run("close", "-month", "2026-03"); err == nil {
		t.Error("a month was closed twice")
	}
	if _, err := b.run("close", "-month", "2026-05"); err == nil {
		t.Error("a month was skipped")
	}

	// Heard of after the close: March stays as it was, and April says it is late.
	b.book("BAY", "charge", "2026-03-31", "owed", "charges", 7000, 30)
	b.book("BAY", "charge", "2026-05-01", "owed", "charges", 1, 30)
	if out, err := b.run("list"); err != nil || !strings.Contains(out, "1 events dated in closed months are waiting") {
		t.Errorf("%s %v", out, err)
	}
	if out, err := b.run("close", "-month", "2026-04"); err != nil || !strings.Contains(out, "4 lines, 2 late") {
		t.Errorf("%s %v", out, err)
	}
	if _, err := b.run("files", "-month", "2026-03"); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(filepath.Join(b.dir, "out", "BAY-2026-03-quickbooks.csv")); !bytes.Equal(first, again) {
		t.Error("the files of a closed month came out different")
	}

	// Something saved a moment ago may have a slower neighbour.
	b.book("BAY", "charge", "2026-05-20", "owed", "charges", 400, 2)
	b.book("BAY", "charge", "2026-06-01", "owed", "charges", 1, 30)
	if _, err := b.run("close", "-month", "2026-05"); err == nil || !strings.Contains(err.Error(), "Try again") {
		t.Errorf("a month was closed over fresh events: %v", err)
	}
	b.do("UPDATE app.txns SET saved_at = now() - interval '1 hour'")
	if _, err := b.run("close", "-month", "2026-05"); err != nil {
		t.Error(err)
	}

	// The books behind a closed month must stay as they were.
	b.do("DELETE FROM app.txns WHERE agency_id='BAY' AND date='2026-03-05'")
	if _, err := b.run("list"); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("a vanished event went unseen: %v", err)
	}
	if _, err := b.run("close", "-month", "2026-06"); err == nil {
		t.Error("a month was closed on top of changed books")
	}
}

func TestAMonthThatIsNotOver(t *testing.T) {
	b := open(t)
	b.book("BAY", "charge", "2099-03-05", "owed", "charges", 100, 60)
	if _, err := b.run("close", "-month", "2099-03"); err == nil || !strings.Contains(err.Error(), "not over") {
		t.Errorf("got %v", err)
	}
	if _, err := b.run("close", "-month", "March"); err == nil {
		t.Error("a month without a date was accepted")
	}
}

func TestAgencyNamesCannotLeaveTheFolder(t *testing.T) {
	for _, a := range []string{"", "..", "../x", "a/b"} {
		if err := do(context.Background(), []string{"files", "-agency", a, "-month", "2026-03", "-data", t.TempDir()}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "name the agency") {
			t.Errorf("%q: %v", a, err)
		}
	}
}
