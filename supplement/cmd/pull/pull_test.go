package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"loadedmile/supplement"
)

// The few columns this program reads, as the app and patients folders have them.
const tables = `
DROP SCHEMA IF EXISTS app CASCADE; DROP SCHEMA IF EXISTS patients CASCADE; CREATE SCHEMA app; CREATE SCHEMA patients;
CREATE TABLE app.trips (agency_id text, trip_id text, stage text, outcome text, service_date date, person text, record jsonb);
CREATE TABLE app.txns (agency_id text, txn_id bigint, trip_id text, kind text, date date);
CREATE TABLE app.entries (agency_id text, txn_id bigint, trip_id text, account text, cents bigint);
CREATE TABLE patients.ledger (entry_id bigint GENERATED ALWAYS AS IDENTITY, agency_id text, trip_id text, kind text, amount_cents bigint, approval_id text, created_at timestamptz);
CREATE TABLE patients.approvals (approval_id text, agency_id text, trip_id text, status text, request_id text, decided_by text, decided_at timestamptz);
CREATE TABLE patients.requests (request_id text, agency_id text, trip_id text, kind text);`

type fix struct {
	t   *testing.T
	db  *pgx.Conn
	txn int
}

func open(t *testing.T) *fix {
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
	f := &fix{t: t, db: db}
	f.do(tables)
	return f
}

func (f *fix) do(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(context.Background(), sql, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fix) money(agency, trip, kind, day, account string, cents int64) {
	f.txn++
	f.do("INSERT INTO app.txns VALUES ($1,$2,$3,$4,$5)", agency, f.txn, trip, kind, day)
	f.do("INSERT INTO app.entries VALUES ($1,$2,$3,$4,$5), ($1,$2,$3,'owed',$6)", agency, f.txn, trip, account, cents, -cents)
}

func (f *fix) trip(agency, id, day, record string, charge int64) {
	f.do("INSERT INTO app.trips VALUES ($1,$2,'closed','paid',$3,'person-'||$2,$4)", agency, id, day, strings.Replace(record, "2026-03-02", day, 1)) // searched on the trip day
	if charge > 0 {
		f.money(agency, id, "charge", day, "charges", -charge)
	}
}

func (f *fix) help(agency, trip, kind string, cents int64, at string) {
	f.do("INSERT INTO patients.requests VALUES ('req-'||$2,$1,$2,$3)", agency, trip, kind)
	f.do("INSERT INTO patients.approvals VALUES ('apr-'||$2,$1,$2,'approved','req-'||$2,'stf_1',$3)", agency, trip, at)
	f.do("INSERT INTO patients.ledger (agency_id,trip_id,kind,amount_cents,approval_id,created_at) VALUES ($1,$2,'write_off',$3,'apr-'||$2,$4)", agency, trip, -cents, at)
	f.money(agency, trip, "write_off_patient", at[:10], "written_off", cents)
}

const (
	self    = `{"self_pay":true,"coverage":{"checked_on":"2026-03-02","covers":[]},"lines":[{"code":"A0429","charge_cents":90000},{"code":"A0425","charge_cents":10000}]}`
	insured = `{"self_pay":false,"order":["MCR","SUP"],"coverage":{"checked_on":"2026-03-02","covers":[{}]},"lines":[{"code":"A0429","charge_cents":100000}]}`
)

func setup() *Setup {
	return &Setup{"BAY", "Bayline", "America/Chicago", map[string]string{"MCR": "medicare", "SUP": "medicare_supplement", "MCD": "texas_medicaid"}}
}

func agency(t *testing.T) *supplement.Book {
	b, err := readAgency("agency.example.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTheBooksBecomeAReport(t *testing.T) {
	f := open(t)
	f.trip("BAY", "T1", "2026-03-01", self, 100000) // free in part, and the patient paid some
	f.help("BAY", "T1", "help", 60000, "2026-04-10T15:00:00Z")
	f.money("BAY", "T1", "patient_payment", "2026-05-01", "card_payments", 40000)
	f.money("BAY", "T1", "patient_refund", "2026-05-09", "card_payments", -5000)
	f.trip("BAY", "T2", "2026-03-01", insured, 100000) // help for an insured patient
	f.help("BAY", "T2", "help", 3000, "2026-04-10T15:00:00Z")
	f.money("BAY", "T2", "payer_payment", "2026-04-01", "payer_cash_due", 40000)
	f.trip("BAY", "T3", "2026-09-20", self, 100000) // 11 at night on September 30 in Texas is already October 1 elsewhere
	f.help("BAY", "T3", "help", 100000, "2026-10-01T04:00:00Z")
	f.trip("BAY", "T4", "2026-09-20", self, 100000) // an hour later it is the next year's
	f.help("BAY", "T4", "help", 100000, "2026-10-01T05:30:00Z")
	f.trip("BAY", "T5", "2025-09-10", self, 100000) // last year's trip, written off this year
	f.help("BAY", "T5", "help", 100000, "2025-10-05T15:00:00Z")
	f.trip("BAY", "T6", "2025-09-10", self, 100000) // last year's in every way
	f.trip("BAY", "T7", "2026-05-01", self, 100000) // a dispute is not free care
	f.help("BAY", "T7", "dispute", 100000, "2026-06-01T15:00:00Z")
	f.trip("BAY", "T8", "2026-05-01", self, 100000)
	f.money("BAY", "T8", "collections", "2026-08-01", "collections", 100000)
	f.trip("BAY", "T9", "2026-05-01", `{"self_pay":true,"lines":[{"code":"A0429","charge_cents":1}]}`, 100000) // lines that do not match the books
	f.trip("NLM", "X1", "2026-03-01", self, 700000)                                                            // another agency
	f.help("NLM", "X1", "help", 700000, "2026-04-10T15:00:00Z")
	f.do("INSERT INTO app.trips VALUES ('BAY','T10','in_core','','2026-05-01','p','{}')")

	b := agency(t)
	notes, err := Fill(context.Background(), f.db, b, setup(), 2026)
	if err != nil {
		t.Fatal(err)
	}
	r, err := supplement.Make(b)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, a := range r.Charges {
		got[a.Key] = a.Cents
	}
	// Free: T1 600.00, T3 1,000.00 and T5 1,000.00. This year's trips are T1 to T4 and T7 to T9.
	for k, want := range map[string]int64{"uninsured_charity": 260000, "charity_payments": 35000, "medicare": 100000, "self_pay": 440000, "total_billed": 800000} {
		if got[k] != want {
			t.Errorf("%s is %d, want %d", k, got[k], want)
		}
	}
	out := ""
	for _, x := range r.Findings {
		if x.About == "T2" {
			out += x.Check + " "
		}
	}
	if !strings.Contains(out, "not_uninsured") {
		t.Errorf("an insured patient's discount should be left out: %q", out)
	}
	for _, x := range b.Trips {
		if strings.HasPrefix(x.TripID, "X") || x.TripID == "T6" {
			t.Errorf("%s does not belong here", x.TripID)
		}
		if x.TripID == "T8" && x.BadDebtCents != 100000 {
			t.Errorf("collections are bad debt: %+v", x)
		}
		if x.TripID == "T1" && (x.Charity.ApprovedBy != "staff stf_1" || x.Charity.Document == "" || x.Charity.PolicyID == "") {
			t.Errorf("the approval is not complete: %+v", x.Charity)
		}
	}
	all := strings.Join(notes, " ")
	for _, want := range []string{"1 trips of the year have no charge yet", "1 insured patients got financial help", "1 trips have a charge in the books that differs"} {
		if !strings.Contains(all, want) {
			t.Errorf("it does not say %q: %s", want, all)
		}
	}
	raw, _ := json.Marshal(b)
	c := agency(t)
	if _, err := Fill(context.Background(), f.db, c, setup(), 2026); err != nil {
		t.Fatal(err)
	}
	if again, _ := json.Marshal(c); string(raw) != string(again) {
		t.Error("the same books gave a different report input")
	}
}

func TestMoneyNobodyKnowsStopsIt(t *testing.T) {
	f := open(t)
	f.trip("BAY", "T1", "2026-03-01", self, 100000)
	f.money("BAY", "T1", "lottery", "2026-04-01", "bank", 500)
	if _, err := Fill(context.Background(), f.db, agency(t), setup(), 2026); err == nil || !strings.Contains(err.Error(), "lottery") {
		t.Errorf("got %v", err)
	}
}

func TestANewAgencyStartsOnItsFirstDay(t *testing.T) {
	f := open(t)
	f.trip("BAY", "T1", "2025-12-31", self, 100000)
	f.trip("BAY", "T2", "2026-01-01", self, 100000)
	b := agency(t)
	b.Agency.EligibleFrom = "2026-01-01"
	if _, err := Fill(context.Background(), f.db, b, setup(), 2026); err != nil {
		t.Fatal(err)
	}
	if b.Period.From != "2026-01-01" || len(b.Trips) != 1 || b.Trips[0].TripID != "T2" {
		t.Errorf("%+v, %d trips", b.Period, len(b.Trips))
	}
}
