package facts_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"loadedmile/reports/check"
	"loadedmile/reports/facts"
	"loadedmile/reports/sums"
)

// books makes a database with the joined program's own tables, taken from its folder, so that a change there is noticed.
func books(t *testing.T) *pgx.Conn {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("set TEST_DATABASE_URL to a PostgreSQL server where databases may be made")
	}
	schema, err := os.ReadFile("../../app/join/schema.sql")
	if err != nil {
		t.Skip("the app folder is not here")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("reports_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		var no *pgconn.PgError
		if errors.As(err, &no) && no.Code == "42501" {
			t.Skip("this user may not make databases")
		}
		t.Fatal(err)
	}
	cfg, _ := pgx.ParseConfig(base)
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

const setup = `{"agencies":[{"agency_id":"A","timezone":"America/Chicago","billing":{"name":"A EMS"},"payers":[{"payer_id":"MCR","name":"Medicare","kind":"medicare"},{"payer_id":"MCD","name":"Medicaid","kind":"texas_medicaid"}]},{"agency_id":"B","timezone":"America/Chicago","billing":{"name":"B EMS"},"payers":[{"payer_id":"MCR","name":"Medicare","kind":"medicare"}]}]}`

const rows = `
SELECT set_config('app.agency_id','A',false);
INSERT INTO app.trips (agency_id,trip_id,claim_id,stage,service_date,record,created_at,closed_at,outcome) VALUES
 ('A','T1','C1','in_core','2026-03-02','{"order":["MCR","MCD"],"emergency":true,"lines":[{"code":"A0425"},{"code":"A0429"}],"chart":{"doc":{"crew":[{"user_id":"x"},{"user_id":"y"},{"user_id":null}]}}}','2026-03-02',NULL,''),
 ('A','T2','C2','closed','2026-03-03','{"order":["MCR"],"lines":[{"code":"A0428"}]}','2026-03-03','2026-03-10 03:00Z','cancelled');
INSERT INTO app.steps (agency_id,trip_id,seq,at,who,what,detail) VALUES
 ('A','T1',1,'2026-03-03 04:30Z','charting','trip.started','{}'), ('A','T1',2,'2026-03-03 04:30Z','charting','chart.finished','{}'),
 ('A','T1',3,'2026-03-03 18:00Z','p','charged','{}'), ('A','T1',4,'2026-03-04 18:00Z','claims','claim.sent','{"claim_id":"F1"}'),
 ('A','T1',5,'2026-03-05 18:00Z','x','claim.refused','{"claim_id":"F1"}'), ('A','T1',6,'2026-03-06 18:00Z','claims','claim.sent','{"claim_id":"F1"}'),
 ('A','T1',7,'2026-04-01 18:00Z','payments','appeal.mailed','{"payer":"Medicare","cents":1}'), ('A','T1',8,'2026-04-20 18:00Z','x','document.needed','{"document":"signature"}');
INSERT INTO app.filings (agency_id,filing_id,trip_id,core_claim,payer_id,cover,attempt,frequency,status,engine_id,charge_cents,queued_at,sent_on,accepted_on) VALUES ('A','F1','T1','C1','MCR',0,1,'1','answered','e',100000,'2026-03-03','2026-03-06','2026-03-07');
INSERT INTO app.postings (agency_id,posting_id,trip_id,claim_id,payer_id,trace,paid_cents,body) VALUES
 ('A','P1','T1','C1','MCR','900',0,'{"date":"2026-03-20","answer_id":"a1","claim_status":"4","adjustments":[{"group":"CO","reason":"50"}]}'),
 ('A','P2','T1','C1','MCR','901',30000,'{"date":"2026-04-10","answer_id":"a2","claim_status":"1","adjustments":[{"group":"CO","reason":"45"}]}'),
 ('A','P3','T1','C1','MCR','901',5000,'{"date":"2026-04-10","answer_id":"a2","claim_status":"1","adjustments":[]}');
INSERT INTO app.deposits VALUES ('A','D1','2026-04-14',35000,'901');
INSERT INTO app.asks (ask_id,agency_id,trip_id,code,subject,why,actions,opened_at) VALUES ('Q1','A','T1','approve_appeal','s','w','{}','2026-03-22 12:00Z'), ('Q2','A','','bank_line','s','w','{}','2026-03-22 12:00Z');
WITH x AS (INSERT INTO app.txns (agency_id,once_key,trip_id,kind,date,memo) VALUES ('A','charge:C1','T1','charge','2026-03-03',''),('A','k2','T1','payer_payment','2026-04-10','MCR 901'),('A','k3','T1','terms','2026-04-10',''),('A','k4','','deposit','2026-04-14','901') RETURNING txn_id, once_key)
INSERT INTO app.entries (agency_id,txn_id,trip_id,account,cents) SELECT 'A', x.txn_id, v.t, v.a, v.c FROM x JOIN (VALUES ('charge:C1','T1','owed',100000),('charge:C1','T1','charges',-100000),('k2','T1','owed',-35000),('k2','T1','payer_cash_due',35000),('k3','T1','owed',-50000),('k3','T1','contractual',50000),('k4','','bank',35000),('k4','','payer_cash_due',-35000)) v(k,t,a,c) ON v.k=x.once_key;`

func TestReadingTheBooks(t *testing.T) {
	db := books(t)
	ctx := context.Background()
	if _, err := db.Exec(ctx, rows); err != nil {
		t.Fatal(err)
	}
	f := t.TempDir() + "/setup.json"
	os.WriteFile(f, []byte(setup), 0o600)
	set, err := facts.ReadSetup(f)
	if err != nil {
		t.Fatal(err)
	}
	a, err := facts.Books(ctx, db, set, "A")
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Trips) != 2 || a.Read.String() != "2026-04-20" {
		t.Fatalf("%+v", a)
	}
	x := a.Trips[0]
	got := fmt.Sprint(x.Level, x.Emergency, x.Payers, x.Crew, x.Started, x.Charged, x.Claims, x.Answers, x.Appeals, x.Papers, len(x.Questions), x.Money)
	// The night of March 2 in Texas is already March 3 in London. The first day of sending counts, not the second.
	want := "A0429true [MCR MCD] [x y] 2026-03-02 2026-03-03 [{F1 MCR 0 1 false 2026-03-04 2026-03-05 2026-03-07 false }] [{2026-03-20 MCR 0 true false [50] } {2026-04-10 MCR 35000 false false [] 2026-04-14}] [{2026-04-01 MCR}] [{2026-04-20 signature}] 1 [{2026-03-03 charge  100000} {2026-04-10 payer MCR -35000} {2026-04-10 contractual  -50000}]"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if y := a.Trips[1]; !y.NoRide || y.Closed.String() != "2026-03-09" {
		t.Errorf("%+v", y)
	}
	where := func(day string) string {
		d, _ := facts.Date(day)
		for _, x := range sums.Make(a, sums.Filter{AsOf: d, From: 1, To: d}).Ages {
			return x.Who
		}
		return ""
	}
	for day, want := range map[string]string{"2026-03-03": "us", "2026-03-04": "payer:MCR", "2026-03-05": "us", "2026-03-08": "payer:MCR", "2026-03-25": "us", "2026-04-05": "payer:MCR", "2026-04-11": "bank", "2026-04-15": "us"} {
		if got := where(day); got != want {
			t.Errorf("on %s the money is with %q, want %q", day, got, want)
		}
		d, _ := facts.Date(day)
		if n, wrong, err := check.Agency(ctx, db, "America/Chicago", a, d); err != nil || len(wrong) > 0 || n < 4 {
			t.Errorf("%s: %d compared, %v %v", day, n, wrong, err)
		}
	}
	if b, err := facts.Books(ctx, db, set, "B"); err != nil || len(b.Trips) != 0 {
		t.Fatalf("another agency sees %+v (%v)", b, err)
	}
	// Money of a kind that nobody has taught this program stops the report.
	if _, err := db.Exec(ctx, `WITH x AS (INSERT INTO app.txns (agency_id,once_key,trip_id,kind,date) VALUES ('A','k9','T1','magic','2026-04-15') RETURNING txn_id) INSERT INTO app.entries (agency_id,txn_id,trip_id,account,cents) SELECT 'A',txn_id,'T1',a,c FROM x,(VALUES ('owed',-5),('payer_adjustments',5)) v(a,c)`); err != nil {
		t.Fatal(err)
	}
	if _, err := facts.Books(ctx, db, set, "A"); err == nil || !strings.Contains(err.Error(), "magic") {
		t.Fatalf("money was left out in silence: %v", err)
	}
}
