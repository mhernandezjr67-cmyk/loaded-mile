// Package bookstest makes the joined program's books for tests, with app's own tables and patient billing's. Everything in it is made up.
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
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/calls/books"
)

func from(name string) string {
	_, here, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(here), "../../..", name)
}

// Open makes a database with the tables from the two folders, so that a change there is noticed here.
func Open(t *testing.T) *books.Joined {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("calls_books_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		if strings.Contains(err.Error(), "42501") {
			t.Skip("this user may not make databases")
		}
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(base)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = name
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)") //nolint:errcheck // a throwaway
		admin.Close(ctx)
	})
	for _, f := range []string{"app/join/schema.sql", "patients/internal/bill/schema.sql"} {
		sql, err := os.ReadFile(from(f))
		if err != nil {
			t.Skip("the folder of " + f + " is not here")
		}
		if _, err := db.Exec(ctx, "BEGIN;\n"+string(sql)+"\nSET search_path = public;\nCOMMIT;"); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	file := filepath.Join(t.TempDir(), "setup.json")
	if err := os.WriteFile(file, []byte(Setup), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, Rows); err != nil {
		t.Fatal(err)
	}
	return &books.Joined{DB: db, File: file}
}

// Setup is app's setup.json, for two agencies.
const Setup = `{"agencies":[
 {"agency_id":"A","phone":"555-010-0001","timezone":"America/Chicago","billing":{"name":"A EMS (made up)","npi":"9000000001","tax_id":"000000001","address":{"street":"1 Test St","city":"Houston","state":"TX","zip":"77002"}},
  "payers":[{"payer_id":"MCR","name":"Medicare","kind":"medicare","office_ally_payer_id":"T1","pay_days":30},{"payer_id":"SUP","name":"Pelican","kind":"medicare_supplement","office_ally_payer_id":"T6","pay_days":30},{"payer_id":"COM","name":"Gulf  Health","kind":"commercial","pay_days":45}]},
 {"agency_id":"B","timezone":"America/Denver","billing":{"name":"B EMS (made up)"},"payers":[]}]}`

// Rows are one patient with four rides, somebody else, and a stranger at another agency with the same number.
const Rows = `
SELECT set_config('app.agency_id','A',false);
INSERT INTO app.trips (agency_id,trip_id,claim_id,stage,service_date,person,record,created_at,closed_at,outcome) VALUES
 ('A','T1','C1','in_core','2026-03-02','ana','{"order":["MCR","SUP"],"emergency":true,"lines":[{"code":"A0429","units_tenths":10,"charge_cents":100000},{"code":"A0425","units_tenths":47,"charge_cents":10340}],
   "coverage":{"covers":[{"last_name":"Madeup","first_name":"Ana","birth_date":"1950-01-02","member_id":"M1"},{"member_id":"S1"}]},
   "bill":{"patient":{"last_name":"Madeup","first_name":"Ana María","date_of_birth":"1950-01-02","phone":"(555) 010-0190","language":"es","address":{"line1":"9 Old St","city":"Houston","state":"TX","zip":"77001"}}},
   "chart":{"doc":{"patient":{"last_name":"Maedup","first_name":"Ana","birth_date":"1905-01-02","phone":"555.010.0190"},"coverage":{"member_id":"M1"},"transport":{"pickup_name":"Residence","destination_name":"Mercy"}}}}','2026-03-02',NULL,''),
 ('A','T2','C2','closed','2026-02-03','ana','{"order":["COM"],"chart":{"doc":{"patient":{"last_name":"Madeup","first_name":"Ana","birth_date":"1950-01-02","phone":"","address":"8 Older St","home_city":"Waco","home_state":"TX","home_zip":"76701"}}},"booking":{"origin_name":"Clinic","destination_name":"Home"}}','2026-02-03','2026-03-01','paid'),
 ('A','T3','C3','in_core','2026-03-05','bo','{"chart":{"doc":{"patient":{"last_name":"Fict","first_name":"Bo","birth_date":"2015-01-02"}}}}','2026-03-05',NULL,''),
 ('A','T4','C4','waiting_for_chart',NULL,'','{"booking":{"patient_name":"Cy Later","service_date":"2026-03-04"}}','2026-03-04',NULL,''),
 ('A','T5','C5','in_core','2026-01-05','ana','{"order":["MCR"],"coverage":{"covers":null},"chart":{"doc":{"patient":{"last_name":"Madeup","first_name":"Ana","birth_date":"1950-01-02"}}}}','2026-01-05',NULL,'');
INSERT INTO app.steps (agency_id,trip_id,seq,at,saved_at,who,what) VALUES ('A','T1',1,'2026-03-02','2026-03-02','x','x'), ('A','T3',1,'2026-03-05','2026-03-09','x','x');
INSERT INTO app.filings (agency_id,filing_id,trip_id,core_claim,payer_id,cover,attempt,frequency,replaces_payer_no,status,engine_id,charge_cents,flow,queued_at,sent_on,accepted_on,answer) VALUES
 ('A','F1','T1','C1','MCR',0,1,'1','','answered','E1',110340,NULL,'2026-03-02','2026-03-02','2026-03-03','{"result":"paid","answered_on":"2026-03-16","denial_text":""}'),
 ('A','F2','T1','C1','SUP',1,1,'1','','accepted','E2',110340,'{"attempts":[{"claim":{"lines":[]}},{"claim":{"authorization":"AUTH1","date_of_service":"2026-03-02","filing_deadline":"2027-03-02","diagnoses":["R55"],"patient":{"last_name":"Madeup","first_name":"Ana","birth_date":"1950-01-02"},"payer":{"member_id":"S1"},"lines":[{"hcpcs":"A0425","units":4.7,"charge_cents":10340}],"ambulance":{"origin":{"name":"Residence"},"destination":{"name":"Mercy"}}},
   "answers":[{"from":"clearinghouse","kind":"999","status":"accepted","message":"no"},{"from":"payer","kind":"277CA","status":"accepted","message":"Accepted (A2:20)"},{"from":"payer","status":"rejected","message":"never mind"}]}]}','2026-03-17','2026-03-17','2026-03-18',NULL),
 ('A','F0','T1','C1','MCR',0,1,'1','','replaced','E0',110340,NULL,'2026-03-01','2026-03-01',NULL,NULL),
 ('A','F3','T3','C3','COM',0,1,'7','OLD9','sent','E3',50000,NULL,'2026-03-20','2026-03-20',NULL,NULL),
 ('A','F4','T3','C3','SUP',1,1,'1','','queued','E4',50000,NULL,'2026-03-20',NULL,NULL,NULL),
 ('A','F6','T5','C5','MCR',0,1,'1','','accepted','E6',50000,NULL,'2026-01-06','2026-01-06','2026-01-07','{"result":"denied","answered_on":"2026-02-01","denial_text":"No"}'),
 ('A','F5','T2','C2','COM',0,1,'1','','accepted','E5',50000,NULL,'2026-02-04','2026-02-04','2026-02-05',NULL);
INSERT INTO app.asks (ask_id,agency_id,trip_id,code,subject,why,actions,opened_at,closed_at) VALUES ('Q1','A','T1','insurance_unknown','x','Which one?','{a}','2026-03-06 03:00+00',NULL), ('Q2','A','T1','old','x','x','{a}','2026-03-01','2026-03-02');
INSERT INTO app.postings (agency_id,posting_id,trip_id,claim_id,payer_id,trace,paid_cents,body) VALUES
 ('A','P1','T1','C1','MCR','111',30000,'{"payer_id":"MCR","date":"2026-03-16","trace":"111","payer_claim_number":"N1","adjustments":[{"group":"CO","reason":"45","amount_cents":60000},{"group":"PR","reason":"2","amount_cents":9000}]}'),
 ('A','P2','T1','C1','MCR','111',1000,'{"payer_id":"MCR","date":"2026-03-16","trace":"111","payer_claim_number":"N1","adjustments":[{"group":"PR","reason":"1","amount_cents":500},{"group":"PR","reason":"3","amount_cents":40},{"group":"PR","reason":"96","amount_cents":7}]}'),
 ('A','P3','T1','C1','SUP','222',0,'{"payer_id":"SUP","date":"2026-03-25","trace":"222","adjustments":[{"group":"PR","reason":"1","amount_cents":9500}]}');
INSERT INTO app.txns (agency_id,once_key,trip_id,kind,date,memo) VALUES ('A','a','T1','charge','2026-03-02',''), ('A','b','T1','payer_payment','2026-03-16','MCR 111'), ('A','c','T1','terms','2026-03-16',''), ('A','d','T1','payer_payment','2026-04-08','MCR 333'), ('A','e','T1','refund_to_payer','2026-04-09','MCR'), ('A','f','T1','refund_after_review','2026-04-10','MCR OP-1'), ('A','g','T1','patient_payment','2026-04-11',''), ('A','h','T1','write_off_patient','2026-04-12','');
INSERT INTO app.entries (agency_id,txn_id,trip_id,account,cents) SELECT 'A',txn_id,'T1',v.account,v.cents FROM app.txns x JOIN (VALUES ('a','owed',110340),('a','charges',-110340),('b','owed',-31000),('b','payer_cash_due',31000),('c','owed',-69840),('c','contractual',69840),('d','owed',-31000),('d','bank',31000),('e','owed',31000),('e','bank',-31000),('f','bank',-1100),('f','written_off',1100),('g','owed',-2000),('g','card_payments',2000),('h','owed',-500),('h','written_off',500)) v(k,account,cents) ON v.k = x.once_key WHERE x.agency_id = 'A';
SELECT set_config('app.agency_id','B',false);
INSERT INTO app.trips (agency_id,trip_id,claim_id,stage,service_date,person,record,created_at) VALUES ('B','T1','C1','in_core','2026-03-02','flo','{"chart":{"doc":{"patient":{"last_name":"Madeup","first_name":"Flo","birth_date":"1960-01-02"}}}}','2026-03-02');
SELECT set_config('app.agency_id','A',false);
SET search_path = patients;
INSERT INTO agencies (agency_id,name,phone,address) VALUES ('A','A EMS','555-010-0001','1 Test St'), ('B','B EMS','555-010-0002','x');
INSERT INTO accounts (agency_id,trip_id,claim_id,person_key,first_name,last_name,date_of_birth,language,phone,address,guardian_name,estate_rep,date_of_service,balance_json,as_of,decision,billable_cents,status,statements_sent,first_statement_on,last_statement_on,due_on,created_at) VALUES
 ('A','T1','C1','k','Ana','Madeup','1950-01-02','es','5550100199','{"line1":"10 New St","city":"Houston","state":"TX","zip":"77002"}','','','2026-03-02','{}','2026-04-01','{}',10000,'open',2,'2026-04-01','2026-05-01','2026-05-31','2026-04-01'),
 ('A','T2','C2','k','Ana','Madeup','1950-01-02','en','','{"line1":"7 Oldest St","city":"Waco","state":"TX","zip":"76701"}','Gus Madeup','Eve Madeup','2026-02-03','{}','2026-03-01','{}',500,'paid',1,'2026-03-01','2026-03-01','2026-03-31','2026-03-01');
INSERT INTO bill_codes (code,agency_id,trip_id) VALUES ('XU6LY2DM7C','A','T1');
INSERT INTO staff (staff_id,email,name,password_hash,totp_secret) VALUES ('s1','s1@sample.example','Sam Sample','x','x');
INSERT INTO approvals (approval_id,agency_id,trip_id,kind,amount_cents,reason,asked_by,asked_at,status,decided_by,decided_at) VALUES ('ar','A','T1','refund',500,'x','system','2026-04-11','approved','s1','2026-04-11'), ('aw','A','T1','write_off',500,'x','system','2026-04-11','approved','s1','2026-04-12');
INSERT INTO ledger (agency_id,trip_id,kind,amount_cents,once_key,created_at,approval_id) VALUES ('A','T1','billed',10000,'1','2026-04-01',NULL), ('A','T1','payment',-2500,'2','2026-04-11',NULL), ('A','T1','refund',500,'3','2026-04-11','ar'), ('A','T1','write_off',-500,'4','2026-04-12','aw');
INSERT INTO pauses (pause_id,agency_id,trip_id,reason,opened_on,opened_by) VALUES ('p1','A','T1','dispute','2026-05-02','x');
INSERT INTO pauses (pause_id,agency_id,trip_id,reason,opened_on,opened_by,closed_on,closed_by) VALUES ('p2','A','T1','death','2026-05-02','x','2026-05-03','x');
INSERT INTO requests (request_id,agency_id,trip_id,kind,body,status,created_at) VALUES ('r1','A','T1','help','{}','open','2026-05-02 02:00+00'), ('r2','A','T1','dispute','{}','done','2026-05-02');
INSERT INTO plans (plan_id,agency_id,trip_id,total_cents,months,status,created_at) VALUES ('l0','A','T1',7500,9,'broken','2026-04-20'), ('l1','A','T1',7500,3,'active','2026-05-01');
INSERT INTO installments (agency_id,plan_id,number,due_on,amount_cents,paid_cents) VALUES ('A','l1',1,'2026-05-15',2500,2500), ('A','l1',2,'2026-06-15',2500,100), ('A','l1',3,'2026-07-15',2500,0);
RESET search_path;
SELECT set_config('app.agency_id','',false);`
