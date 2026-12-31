package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/clients/internal/books"
	"loadedmile/clients/internal/pull"
	"loadedmile/clients/internal/scratch"
	"loadedmile/clients/internal/world"
)

func build(t *testing.T) string {
	exe := filepath.Join(t.TempDir(), "clients")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return exe
}

// A short round of the crash proof: five agencies, four months, killed about once a second.
func TestCrashes(t *testing.T) {
	dsn := scratch.DB(t)
	rep, err := world.Prove(t.Context(), world.New(world.Plan{Seed: 7, Agencies: 5, Months: 4, Trips: 25}), world.Rough{Exe: build(t), DSN: dsn, Dir: t.TempDir(), KillEvery: time.Second, Say: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Faults) > 0 || rep.Kills == 0 || rep.Late == 0 || rep.Repeats == 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestCommands(t *testing.T) {
	exe, dsn := build(t), scratch.DB(t)
	run := func(want string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, exe, args...)
		c.Env = append(os.Environ(), "DATABASE_URL="+dsn, "LM_TEST=")
		out, err := c.CombinedOutput()
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(string(out), want)) {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run("", "migrate")
	run("", "migrate")
	run("answers only on this computer", "serve", "-addr", "0.0.0.0:8100")
	run("answers only on this computer", "serve", "-addr", ":8100")
	run("only for tests", "serve", "-clock-file", "x")
	run("no command", "nothing")
	if out := run("", "demo"); strings.Count(out, "authenticator secret") != 5 {
		t.Fatal(out)
	}
	run("already has agencies", "demo")
	if out := run("", "add-key", "BAY", "test"); !strings.HasPrefix(out, "lmc_") {
		t.Fatal(out)
	}
	run("There is nothing here", "remove-person", "nobody@x.example")
}

// The pull reads tables made by the joined program's own schema file.
func TestPull(t *testing.T) {
	schema, err := os.ReadFile("../../../app/join/schema.sql")
	if err != nil {
		t.Skip("the app folder is not here")
	}
	ctx, dsn := t.Context(), scratch.DB(t)
	src, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close(context.Background()) //nolint:errcheck // the test is over
	do := func(sql string, a ...any) {
		t.Helper()
		if _, err := src.Exec(ctx, sql, a...); err != nil {
			t.Fatal(err)
		}
	}
	do(string(schema))
	do("SELECT set_config('app.agency_id','AAA',false)")
	book := func(key, kind, date, memo, trip string, lines map[string]int64) {
		t.Helper()
		tx, err := src.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck // committed below
		var id int64
		if err := tx.QueryRow(ctx, "INSERT INTO app.txns (agency_id, once_key, kind, date, memo) VALUES ('AAA',$1,$2,$3,$4) RETURNING txn_id", key, kind, date, memo).Scan(&id); err != nil {
			t.Fatal(err)
		}
		for account, n := range lines {
			if _, err := tx.Exec(ctx, "INSERT INTO app.entries VALUES ('AAA',$1,$2,$3,$4)", id, trip, account, n); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	do(`INSERT INTO app.trips (agency_id, trip_id, claim_id, stage, service_date, record, created_at) VALUES ('AAA','t1','c1','settling','2026-03-02','{}',now())`)
	book("a", "charge", "2026-03-03", "", "t1", map[string]int64{"owed": 100000, "charges": -100000})
	book("b", "payer_payment", "2026-03-20", "T0001 paid", "t1", map[string]int64{"owed": -40000, "payer_cash_due": 40000})
	book("c", "terms", "2026-03-20", "", "t1", map[string]int64{"owed": -45000, "contractual": 45000})
	book("d", "deposit", "2026-03-22", "", "", map[string]int64{"payer_cash_due": -40000, "bank": 40000})
	book("e", "deposit_corrected", "2026-03-23", "", "", map[string]int64{"payer_cash_due": 40000, "bank": -40000})
	book("f", "patient_payment", "2026-03-24", "", "t1", map[string]int64{"owed": -9000, "card_payments": 9000})
	book("g", "payer_adjustment", "2026-03-24", "", "", map[string]int64{"payer_adjustments": -77, "payer_cash_due": 77})
	book("h", "collections", "2026-03-28", "", "t1", map[string]int64{"owed": -6000, "collections": 6000})
	book("i", "collections_recalled", "2026-03-29", "", "t1", map[string]int64{"owed": 2000, "collections": -2000})

	setup := filepath.Join(t.TempDir(), "setup.json")
	if err := os.WriteFile(setup, []byte(`{"agencies":[{"agency_id":"AAA","timezone":"America/Chicago","billing":{"name":"A"},"payers":[{"payer_id":"T0001","name":"Texas Medicaid","kind":"texas_medicaid"}]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	set, err := pull.ReadSetup(setup)
	if err != nil {
		t.Fatal(err)
	}
	if err := books.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	s, err := books.Open(ctx, dsn, func() time.Time { return time.Date(2026, 4, 5, 12, 0, 0, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	if err := s.AddAgency(ctx, books.Agency{ID: "AAA", Name: "A", Timezone: "America/Chicago", CloseDay: 5}, "2026-03"); err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{7, 0} {
		r, err := pull.Agency(ctx, src, s, set, "AAA")
		if err != nil {
			t.Fatal(err)
		}
		if r.Entries != want {
			t.Fatalf("reading %d brought %d entries", i+1, r.Entries)
		}
	}
	if _, err := s.CloseDue(ctx, "AAA"); err != nil {
		t.Fatal(err)
	}
	st, err := s.KeyStatement(ctx, "AAA", "2026-03")
	if err != nil {
		t.Fatal(err)
	}
	if st.ClosingCents != 2000 || st.CollectedCents != 49000 || st.AdjustmentCents != 77 || st.Moves["collections"] != 4000 {
		t.Fatalf("%+v", st)
	}
	for _, p := range st.ByPayer {
		if p.PayerKind == "medicaid" && p.CollectedCents != 40000 {
			t.Fatalf("Medicaid is %+v", p)
		}
	}
	// A kind of booking nobody told us about stops the reading instead of being lost.
	book("z", "something_new", "2026-04-02", "", "t1", map[string]int64{"owed": -5, "bank": 5})
	if _, err := pull.Agency(ctx, src, s, set, "AAA"); err == nil || !strings.Contains(err.Error(), "something_new") {
		t.Fatalf("a new kind of booking gave %v", err)
	}
}
