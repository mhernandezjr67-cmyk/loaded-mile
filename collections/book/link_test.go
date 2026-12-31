package book_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/collections/book"
)

// patients makes the database of the patients part with its own schema file, and opens it as somebody who may not look
// past the rows of one agency, as in real use.
func (b *bench) patients() *pgxpool.Pool {
	b.t.Helper()
	ctx := context.Background()
	schema, err := os.ReadFile("../../patients/internal/bill/schema.sql")
	b.must(err)
	db := scratch(b.t)
	if _, err := db.Exec(ctx, string(schema)); err != nil {
		if strings.Contains(err.Error(), "42501") {
			b.t.Skip("this user may not make the roles that the patients part needs")
		}
		b.t.Fatal(err)
	}
	b.do(db, `SET search_path = patients; INSERT INTO agencies (agency_id, name, phone, address) VALUES ('AG1','n','p','a'), ('AG2','n','p','a');
		INSERT INTO staff (staff_id, email, name, password_hash, totp_secret) VALUES ('s1','a@example.com','Biller One','',''), ('s2','b@example.com','Owner Two','',''), ('s3','c@example.com','Biller One','','')`)
	c := db.Config().ConnConfig
	u := url.URL{Scheme: "postgres", User: url.UserPassword(c.User, c.Password), Host: fmt.Sprintf("%s:%d", c.Host, c.Port), Path: c.Database, RawQuery: "role=patients_app"}
	p, err := book.OpenPatients(ctx, u.String())
	b.must(err)
	b.t.Cleanup(p.Close)
	b.Patients = p
	return db
}

func (b *bench) do(db *pgxpool.Pool, sql string) {
	b.t.Helper()
	_, err := db.Exec(context.Background(), strings.ReplaceAll(sql, "SET search_path = patients;", "SET search_path = patients; SET app.agency_id = 'AG1';")+"; RESET ALL")
	b.must(err)
}

func (b *bench) bill(db *pgxpool.Pool, trip string, owed int64, more string) {
	b.t.Helper()
	b.do(db, fmt.Sprintf(`SET search_path = patients;
		INSERT INTO accounts (agency_id, trip_id, claim_id, person_key, first_name, last_name, date_of_birth, language, address, date_of_service, balance_json, as_of, decision, billable_cents, status, cycle, statements_sent, created_at)
			VALUES ('AG1','%[1]s','C-%[1]s','k','Rosa','Ejemplo','1968-03-14','es','{"line1":"10 Example Street","city":"Pecan","state":"TX","zip":"75000"}','2026-01-01','{"amounts":{"charge_cents":150000,"insurance_paid_cents":50000},"patient":{}}','2026-01-20','{"action":"bill"}',%[2]d,'collections',2,4,now());
		INSERT INTO ledger (agency_id, trip_id, kind, amount_cents, once_key, created_at) VALUES ('AG1','%[1]s','billed',%[2]d,'b-%[1]s','2026-01-20');
		INSERT INTO audit_log (at, agency_id, trip_id, who, action, detail) VALUES ('2026-01-25 18:00Z','AG1','%[1]s','system','statement.made','{"cycle":1,"number":1,"balance_cents":99999}'),
			('2026-02-01 18:00Z','AG1','%[1]s','system','statement.made','{"cycle":2,"number":1,"balance_cents":%[2]d}'), ('2026-03-03 18:00Z','AG1','%[1]s','system','statement.made','{"cycle":2,"number":2,"balance_cents":%[2]d}'),
			('2026-04-02 18:00Z','AG1','%[1]s','system','statement.made','{"cycle":2,"number":3,"balance_cents":%[2]d}'), ('2026-05-01 18:00Z','AG1','%[1]s','system','statement.made','{"cycle":2,"number":4,"balance_cents":%[2]d}');
		INSERT INTO approvals (approval_id, agency_id, trip_id, kind, amount_cents, reason, asked_by, asked_at, status, decided_by, decided_at) VALUES ('ap-%[1]s','AG1','%[1]s','collections',%[2]d,'r','system','2026-05-31','approved','s2','2026-06-01 15:00Z');
		%[3]s`, trip, owed, strings.ReplaceAll(more, "$T", trip)))
}

func (b *bench) trip(id string) *book.Account {
	b.t.Helper()
	list, err := b.Accounts(context.Background(), "AG1", "", id)
	b.must(err)
	if len(list) == 0 {
		b.t.Fatalf("%s did not come", id)
	}
	return list[0]
}

func TestTheLinkToPatients(t *testing.T) {
	b := start(t)
	db := b.patients()
	b.bill(db, "PLAIN", 60000, "")
	b.bill(db, "PARTPAID", 60000, `INSERT INTO ledger (agency_id, trip_id, kind, amount_cents, once_key, created_at) VALUES ('AG1','$T','payment',-10000,'early','2026-04-20'), ('AG1','$T','payment',-5000,'late','2026-05-20')`)
	b.bill(db, "HALF", 60000, `INSERT INTO ledger (agency_id, trip_id, kind, amount_cents, once_key, created_at) VALUES ('AG1','$T','billed',10000,'more','2026-01-20'), ('AG1','$T','payment',-10000,'before','2026-01-28'), ('AG1','$T','payment',-5000,'since','2026-05-20');
		UPDATE accounts SET billable_cents=70000 WHERE trip_id='$T'`)
	b.bill(db, "SAMENAME", 60000, `UPDATE approvals SET asked_by='s1', decided_by='s3' WHERE trip_id='$T'`)
	b.bill(db, "GUARDIAN", 60000, `UPDATE accounts SET bill_to='guardian', guardian_name='Maria Ejemplo', date_of_birth='2015-01-01' WHERE trip_id='$T'`)
	b.bill(db, "ESTATE", 60000, `UPDATE accounts SET bill_to='estate', estate_rep='Luis Ejemplo' WHERE trip_id='$T'; INSERT INTO pauses (pause_id, agency_id, trip_id, reason, opened_on, opened_by, closed_on, closed_by) VALUES ('p1','AG1','$T','death','2026-03-01','s1','2026-03-05','s1')`)
	b.bill(db, "DISMISSED", 60000, `INSERT INTO pauses (pause_id, agency_id, trip_id, reason, opened_on, opened_by, closed_on, closed_by) VALUES ('p2','AG1','$T','bankruptcy','2026-01-21','s1','2026-01-22','s1')`)
	b.work()
	for trip, want := range map[string]string{"PLAIN": "Rosa Ejemplo", "SAMENAME": "Rosa Ejemplo", "GUARDIAN": "Maria Ejemplo", "ESTATE": "Luis Ejemplo, for the estate of Rosa Ejemplo", "DISMISSED": "Rosa Ejemplo"} {
		if a := b.trip(trip); a.Status != "placed" || a.Name != want || a.WithThem != 60000 {
			t.Errorf("%s: %s %q %d %+v", trip, a.Status, a.Name, a.WithThem, a.Reasons)
		}
	}
	// The last statement asked for 600.00 in our rows although 100.00 had been paid, so the sums do not meet and it waits.
	if a := b.trip("PARTPAID"); a.Status != "held" || a.Reasons[0].Code != "itemization" {
		t.Errorf("%s %+v", a.Status, a.Reasons)
	}
	if q := b.one(b.trip("HALF").Ref); q.WithThem != 55000 || q.Request.PaidSince != 5000 || q.Request.LastStatement != 60000 || q.Request.Amounts.Paid != 15000 || q.Request.Amounts.Adjusted != 30000 {
		t.Errorf("%s %+v", q.Status, q.Request)
	}
	w := b.one(b.trip("PLAIN").Ref)
	if q := w.Request; q.AskedBy != "the program" || q.ApprovedBy != "Owner Two" || q.ApprovedOn != "2026-06-01" || len(q.Statements) != 4 || q.Statements[0] != "2026-02-01" || q.Amounts.Adjusted != 40000 || q.Debtor.Language != "es" {
		t.Errorf("%+v", q)
	}
	files := len(b.sent("NORTH"))
	b.work()
	b.work()
	if got := len(b.sent("NORTH")); got != files {
		t.Fatalf("%d lines, then %d", files, got)
	}

	// What happens there reaches the collection agency.
	b.now = b.now.AddDate(0, 0, 1)
	b.do(db, `SET search_path = patients; INSERT INTO ledger (agency_id, trip_id, kind, amount_cents, once_key, created_at) VALUES ('AG1','PLAIN','payment',-20000,'x1',now()), ('AG1','SAMENAME','payment',-60000,'x2',now()), ('AG1','ESTATE','billed',500,'x3',now()), ('AG1','DISMISSED','billed',-1000,'x5',now());
		UPDATE accounts SET status='paid' WHERE trip_id='SAMENAME'; UPDATE accounts SET status='open' WHERE trip_id='GUARDIAN';
		INSERT INTO pauses (pause_id, agency_id, trip_id, reason, opened_on, opened_by) VALUES ('p3','AG1','GUARDIAN','insurance_added','2026-06-02','patient')`)
	b.work()
	b.work()
	for trip, want := range map[string]string{"PLAIN": "placed 40000 ", "SAMENAME": "stopping 0 paid", "GUARDIAN": "stopping 0 insurance_added", "ESTATE": "stopping 0 the amount grew", "DISMISSED": "placed 59000 "} {
		if a := b.trip(trip); fmt.Sprintf("%s %d %s", a.Status, a.WithThem, a.StopReason) != want {
			t.Errorf("%s: %s %d %s, want %s", trip, a.Status, a.WithThem, a.StopReason, want)
		}
	}

	// It comes back, billing starts over, and a new approval sends it again.
	b.load(b.from([]any{"RECALLED", b.trip("GUARDIAN").Ref}))
	b.do(db, `SET search_path = patients; UPDATE pauses SET closed_on='2026-06-03', closed_by='s1' WHERE pause_id='p3'; UPDATE accounts SET status='collections' WHERE trip_id='GUARDIAN';
		INSERT INTO approvals (approval_id, agency_id, trip_id, kind, amount_cents, reason, asked_by, asked_at, status, decided_by, decided_at) VALUES ('ap-2','AG1','GUARDIAN','collections',60000,'r','system','2026-06-02','approved','s2','2026-06-02 16:00Z')`)
	b.now = b.now.AddDate(0, 0, 1)
	b.work()
	if a := b.trip("GUARDIAN"); a.Round != 2 || a.Status != "placed" {
		t.Errorf("round %d, %s", a.Round, a.Status)
	}
	if _, err := b.Patients.Exec(context.Background(), "UPDATE accounts SET status='open'"); err == nil {
		t.Error("the link can write")
	}
}

func TestOneQuestionForManyDebts(t *testing.T) {
	b, ctx := start(t), context.Background()
	for i := range b.Set.Agencies[0].Collectors {
		b.Set.Agencies[0].Collectors[i].BondUntil = "2026-01-01"
	}
	for i := range 5 {
		_, err := b.Place(ctx, b.ask(fmt.Sprintf("T%d", i), 10000))
		b.must(err)
	}
	soon := b.ask("SOON", 10000)
	soon.Statements[0], soon.ItemizedOn = "2026-02-20", "2026-02-20"
	_, err := b.Place(ctx, soon)
	b.must(err)
	b.work()
	b.count("held", 0)
	if q := b.asked("no_collector"); len(q) != 1 || q[0] != "6 debts for $600.00 cannot go out. North Sample has no surety bond in force on file." {
		t.Fatal(q)
	}
	for i := range b.Set.Agencies[0].Collectors {
		b.Set.Agencies[0].Collectors[i].BondUntil = "2027-01-01"
	}
	b.work()
	b.count("no_collector", 0)
	if n := len(b.sent("NORTH")); n != 5 {
		t.Fatal(n)
	}
	b.now = b.now.AddDate(0, 0, 19) // 120 days after the first statement: June 20
	b.work()
	if a := b.trip("SOON"); a.Status != "placed" || a.PlacedOn != "2026-06-20" {
		t.Fatal(a.Status, a.PlacedOn)
	}
}
