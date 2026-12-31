// Package bookstest makes the joined program's books for tests. Everything in it is made up.
package bookstest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func schemaFile() string {
	_, here, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(here), "../../../app/join/schema.sql")
}

// Open makes a database with the joined program's own tables, taken from its folder, so that
// a change there is noticed here.
func Open(t *testing.T) *pgx.Conn {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}
	schema, err := os.ReadFile(schemaFile())
	if err != nil {
		t.Skip("the app folder is not here")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("privacy_books_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		if strings.Contains(err.Error(), "42501") {
			t.Skip("this user may not make databases")
		}
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(base)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Database = name
	db, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close(ctx)
		admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		admin.Close(ctx)
	})
	if _, err := db.Exec(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}
	return db
}

// Setup is app's setup.json, for two agencies.
const Setup = `{"agencies":[
 {"agency_id":"A","timezone":"America/Chicago","billing":{"name":"A EMS (made up)","address":{"street":"1 Test St","city":"Houston","state":"TX","zip":"77002"}},
  "payers":[{"payer_id":"MCR","kind":"medicare"},{"payer_id":"ADV","kind":"medicare_advantage"},{"payer_id":"COM","kind":"commercial"}]},
 {"agency_id":"NOSTATE","timezone":"America/Denver","billing":{"name":"No state (made up)"},"payers":[]},
 {"agency_id":"B","timezone":"America/Denver","billing":{"name":"B EMS (made up)","address":{"state":"CO"}},"payers":[]}]}`

// Rows are trips in every state that matters.
const Rows = `
SELECT set_config('app.agency_id','A',false);
INSERT INTO app.trips (agency_id,trip_id,claim_id,stage,service_date,record,created_at,closed_at,outcome) VALUES
 ('A','T1','C1','closed','2026-03-02','{"order":["COM","ADV","COM"],"chart":{"doc":{"patient":{"last_name":"Madeup","first_name":"Ana","birth_date":"1950-01-02"}}},"booking":{"patient_name":"Someone Else"}}','2026-03-02','2026-04-10','paid'),
 ('A','T2','C2','in_core','2026-03-03','{"order":["COM"],"chart":{"doc":{"patient":{"last_name":"Madeup","first_name":"Bo","birth_date":"2015-01-02"}}}}','2026-03-03',NULL,''),
 ('A','T3','C3','closed',NULL,'{"booking":{"patient_name":"Cy Madeup","service_date":"2026-03-04"}}','2026-03-04','2026-03-05','cancelled'),
 ('A','T4','C4','closed','2026-03-05','{"order":["MCR"]}','2026-03-05','2026-03-06','nobody_transported'),
 ('A','T5','C5','closed','2026-03-06','{"order":["MCR"],"chart":{"doc":{"patient":{"last_name":"Madeup","first_name":"Di","birth_date":"1940-13-02"}}}}','2026-03-06','2026-05-01','paid'),
 ('A','T6','C6','closed','2026-03-06','{"chart":{"doc":{"patient":{"last_name":"Madeup","first_name":"Ed","birth_date":"1940-01-02"}}}}','2026-03-06','2026-05-01','paid');
INSERT INTO app.asks (ask_id,agency_id,trip_id,code,subject,why,actions,opened_at,closed_at) VALUES
 ('Q1','A','T5','takeback','x','The payer wants money back.','{a}','2026-06-01',NULL), ('Q2','A','T6','takeback','x','x','{a}','2026-06-01','2026-06-02');
INSERT INTO app.txns (agency_id,once_key,trip_id,kind,date) VALUES ('A','a','T1','charge','2026-03-02'), ('A','b','T1','paid','2026-04-09'), ('A','c','','deposit','2026-07-01');
INSERT INTO app.entries (agency_id,txn_id,trip_id,account,cents) SELECT agency_id,txn_id,trip_id,'owed',5 FROM app.txns WHERE once_key IN ('a','b');
INSERT INTO app.entries (agency_id,txn_id,trip_id,account,cents) SELECT agency_id,txn_id,trip_id,'charges',-5 FROM app.txns WHERE once_key IN ('a','b');
INSERT INTO app.entries (agency_id,txn_id,trip_id,account,cents) SELECT agency_id,txn_id,'','bank',7 FROM app.txns WHERE once_key='c';
INSERT INTO app.entries (agency_id,txn_id,trip_id,account,cents) SELECT agency_id,txn_id,'','payer_cash_due',-7 FROM app.txns WHERE once_key='c';
SELECT set_config('app.agency_id','B',false);
INSERT INTO app.trips (agency_id,trip_id,claim_id,stage,service_date,record,created_at) VALUES ('B','T1','C1','preparing','2026-03-02','{"booking":{"patient_name":"Flo Madeup"}}','2026-03-02');
SELECT set_config('app.agency_id','',false);`
