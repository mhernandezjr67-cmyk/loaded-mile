// Package fake puts a small made-up set of books into an empty database, with app's own
// tables, so that the tests run anywhere.
package fake

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"loadedmile/handback/books"
)

// patients holds the columns of patient billing that are read here.
const patients = `CREATE SCHEMA patients;
CREATE TABLE patients.accounts (agency_id text, trip_id text, first_name text, last_name text, language text, email text, phone text, email_ok bool, text_ok bool, email_stopped bool, text_stopped bool, address jsonb, bill_to text, as_of date, status text, statements_sent int, first_statement_on date, last_statement_on date, due_on date, next_statement_on date);
CREATE TABLE patients.ledger (entry_id bigint GENERATED ALWAYS AS IDENTITY, agency_id text, trip_id text, kind text, amount_cents bigint, note text, created_at timestamptz);
CREATE TABLE patients.pauses (pause_id text, agency_id text, trip_id text, reason text, opened_on date, closed_on date);
CREATE TABLE patients.messages (message_id text, agency_id text, trip_id text, kind text, channel text, language text, send_to text, body text, status text, created_on date, created_at timestamptz);
CREATE TABLE patients.plans (plan_id text, agency_id text, trip_id text, status text, created_at timestamptz);
CREATE TABLE patients.installments (agency_id text, plan_id text, number int, due_on date, amount_cents bigint, paid_cents bigint);
CREATE TABLE patients.requests (request_id text, agency_id text, trip_id text, kind text, body jsonb, status text, answer text, created_at timestamptz, closed_at timestamptz);`

// Books fills the database that HANDBACK_TEST_APP names and opens it as app's. The database
// has to be empty or a test's: everything in it is dropped.
func Books(t *testing.T) *books.Books {
	t.Helper()
	dsn := os.Getenv("HANDBACK_TEST_APP")
	if dsn == "" {
		t.Skip("HANDBACK_TEST_APP is not set")
	}
	_, here, _, _ := runtime.Caller(0)
	schema, err := os.ReadFile(filepath.Join(filepath.Dir(here), "../../app/join/schema.sql"))
	if err != nil {
		t.Skip("the part app is not beside this one, so its tables are not known")
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	do := func(sql string, args ...any) {
		t.Helper()
		if _, err := c.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%.120s: %v", sql, err)
		}
	}
	var name string
	c.QueryRow(ctx, "SELECT current_database()").Scan(&name) //nolint:errcheck // seen below
	if !strings.HasSuffix(name, "test") {
		t.Fatalf("the name of the database, %s, has to end with test: everything in it is dropped", name)
	}
	do("DROP SCHEMA IF EXISTS app CASCADE; DROP SCHEMA IF EXISTS patients CASCADE")
	do(string(schema))
	do("RESET search_path;" + patients)

	payers := []books.Payer{{ID: "MCR", Name: "Medicare Part B", Kind: "medicare", OfficeAllyID: "T0001"}, {ID: "UNI", Name: "Harbor Union Plan", Kind: "commercial", OfficeAllyID: "T0002"}}
	setup := map[string]any{"agencies": []map[string]any{
		{"agency_id": "BAY", "timezone": "America/Chicago", "billing": map[string]string{"name": "Bayline EMS (made up)"}, "payers": payers},
		{"agency_id": "CFA", "timezone": "America/Chicago", "billing": map[string]string{"name": "Other EMS (made up)"}, "payers": payers}}}
	b, _ := json.Marshal(setup)
	file := filepath.Join(t.TempDir(), "setup.json")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}

	for i, a := range []string{"BAY", "CFA"} {
		do("SELECT set_config('app.agency_id', $1, false)", a)
		trip := func(n int, person, last, stage, outcome string, covers string) string {
			id := fmt.Sprintf("%s-%d", a, n)
			doc := map[string]any{"patient": map[string]any{"last_name": last, "first_name": "Ada", "birth_date": "1950-03-04", "sex": map[string]string{"code": "9919001", "label": "Female"}, "phone": "+1 281-555-0100", "address": "1 Oak St, \"rear\"", "home_city": "Houston", "home_state": "TX", "home_zip": "77002"},
				"trip": map[string]any{"run_number": fmt.Sprint("RUN-", n), "unit": "U1"}, "times": map[string]any{"left_scene": "2026-12-01T10:00:00-06:00", "at_destination": nil},
				"situation": map[string]any{"complaint": "=1+1", "impression": nil}, "transport": map[string]any{"pickup_name": "Home", "destination_name": "St. Brendan"}, "loaded_miles": 8.3}
			rec, _ := json.Marshal(map[string]any{"chart": map[string]any{"doc": doc}, "lines": []map[string]any{{"code": "A0429", "line_id": "1", "modifiers": []string{"RH"}, "charge_cents": 100000, "units_tenths": 10}, {"code": "A0425", "line_id": "2", "modifiers": []string{"RH"}, "charge_cents": 18260, "units_tenths": 83}},
				"emergency": true, "coverage": map[string]any{"covers": json.RawMessage(covers)}})
			var closed any
			if stage == "closed" {
				closed = "2026-12-20"
			}
			do("INSERT INTO app.trips (agency_id, trip_id, claim_id, stage, outcome, service_date, person, record, created_at, closed_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now(), $9::timestamptz)", a, id, "LM"+id, stage, outcome, fmt.Sprintf("2026-12-0%d", n), person, rec, closed)
			do("INSERT INTO app.steps (agency_id, trip_id, seq, at, who, what) VALUES ($1, $2, 1, now(), 'app', 'trip.started')", a, id)
			return id
		}
		txn := func(key, trip, kind, memo string, e map[string]int64) {
			var id int64
			tx, err := c.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := tx.QueryRow(ctx, "INSERT INTO app.txns (agency_id, once_key, trip_id, kind, date, memo) VALUES ($1, $2, $3, $4, '2026-12-15', $5) RETURNING txn_id", a, key, trip, kind, memo).Scan(&id); err != nil {
				t.Fatal(err)
			}
			for acc, n := range e {
				if _, err := tx.Exec(ctx, "INSERT INTO app.entries VALUES ($1, $2, $3, $4, $5)", a, id, trip, acc, n); err != nil {
					t.Fatal(err)
				}
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		// One trip that is done, one that waits for its insurer and its patient.
		one := trip(1, "p1", "Stroud", "closed", "paid", `[{"office_ally_payer_id":"T0001","member_id":"1EG4"}]`)
		two := trip(2, "p1", "Stroud-Hill", "in_core", "", `[{"office_ally_payer_id":"T0001","member_id":"1EG4"},{"office_ally_payer_id":"T0002","member_id":"U77"}]`)
		trip(3, "", "Unknown", "waiting_for_chart", "", `[]`)
		for n, id := range []string{one, two} {
			txn("charge:"+id, id, "charge", "", map[string]int64{"charges": -118260, "owed": 118260})
			do("INSERT INTO app.filings (agency_id, filing_id, trip_id, core_claim, payer_id, cover, attempt, frequency, status, engine_id, charge_cents, queued_at, sent_on, answer) VALUES ($1, $2, $3, 'c', 'MCR', 0, 1, '1', $4, 'e', 118260, now(), '2026-12-03', $5)",
				a, "F"+id, id, []string{"answered", "accepted"}[n], []any{[]byte(`{"result":"paid"}`), nil}[n])
			name := fmt.Sprintf("OA/%d:%s.837", n+1, a)
			do("INSERT INTO app.files (agency_id, name, control, body, claims, status, changed_at) VALUES ($1, $2, $3, $4, $5, 'answered', now())", a, name, int64(i*10+n+1), []byte("ISA*...~CLM*F"+id+"*1182.6~\x00\xff"), []string{"F" + id})
		}
		txn("terms:1", one, "terms", "", map[string]int64{"contractual": 60000, "owed": -60000})
		txn("pay:1", one, "payer_payment", "MCR 10000001", map[string]int64{"payer_cash_due": 46608, "owed": -46608})
		txn("dep:1", "", "deposit", "10000001", map[string]int64{"payer_cash_due": -46608, "bank": 46608})
		txn("pat:1", one, "patient_payment", "", map[string]int64{"card_payments": 11652, "owed": -11652})
		do("INSERT INTO app.postings (agency_id, posting_id, trip_id, claim_id, payer_id, trace, paid_cents, body) VALUES ($1, 'pst1', $2, $3, 'MCR', '10000001', 46608, $4)", a, one, "F"+one,
			[]byte(`{"date":"2026-12-15","line_id":"1","paid_code":"A0429","file_name":"835_1.835","payer_claim_number":"19","charge_cents":100000,"adjustments":[{"group":"CO","reason":"45","amount_cents":60000}]}`))
		do("INSERT INTO app.inbox (agency_id, name, body, received_at) VALUES ($1, '835_1.835', 'ISA~TRN*1*10000001~', now()), ($1, 'a.b', 'x', now()), ($1, 'A.b', 'y', now())", a)
		do("INSERT INTO app.deposits VALUES ($1, 'd1', '2026-12-16', 46608, '10000001')", a)
		do("INSERT INTO app.asks (ask_id, agency_id, trip_id, code, subject, why, actions, opened_at) VALUES ('q'||$1, $1, $2, 'missing_facts', 's', 'Which member number is right?', '{fix}', now())", a, two)
		do("INSERT INTO app.papers VALUES ($1, 'doc-1', $2, 'pcs', '{\"signed\":true}', now())", a, two)
		do("INSERT INTO patients.accounts VALUES ($1, $2, 'Ada', 'Stroud-Hill', 'en', '', '281-555-0100', false, false, false, false, '{\"line1\":\"1 Oak St\",\"city\":\"Houston\",\"state\":\"TX\",\"zip\":\"77002\"}', 'patient', '2026-12-10', 'open', 1, '2026-12-10', '2026-12-10', '2027-01-09', '2027-01-09')", a, two)
		do("INSERT INTO patients.ledger (agency_id, trip_id, kind, amount_cents, note, created_at) VALUES ($1, $2, 'billed', 5000, '', now()), ($1, $2, 'payment', -1000, '', now())", a, two)
		do("INSERT INTO patients.messages VALUES ('m'||$1, $1, $2, 'statement', 'mail', 'en', E'Ada\\n1 Oak St', '<!doctype html><p>Your code: <span class=\"code\">ABCDE-FGHJK</span>', 'test_sent', '2026-12-10', now())", a, two)
	}
	x, err := books.Open(ctx, dsn, file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(x.DB.Close)
	return x
}
