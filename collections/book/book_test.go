package book_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/collections/book"
	"loadedmile/collections/door"
	"loadedmile/collections/layout"
	"loadedmile/collections/pass"
	"loadedmile/collections/prove"
)

// scratch makes an empty database on the server in TEST_DATABASE_URL and drops it afterwards.
// A user who may not make databases gets the one named there, but only if no collections live in it.
func scratch(t *testing.T) *pgxpool.Pool {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("set TEST_DATABASE_URL to a PostgreSQL server")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(base)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = "collections"
	name := fmt.Sprintf("collections_test_%d", time.Now().UnixNano())
	undo := "DROP DATABASE " + name + " WITH (FORCE)"
	var no *pgconn.PgError
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err == nil {
		cfg.ConnConfig.Database = name
	} else if errors.As(err, &no) && no.Code == "42501" {
		var there bool
		if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname='collections')").Scan(&there); err != nil || there {
			t.Fatalf("this user may not make databases, and the one it has already holds collections (%v)", err)
		}
		undo = "DROP SCHEMA IF EXISTS collections CASCADE"
	} else {
		t.Fatal(err)
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		if _, err := admin.Exec(ctx, undo); err != nil {
			t.Error(err)
		}
		admin.Close(ctx)
	})
	for range 2 { // twice changes nothing
		if err := book.Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

type bench struct {
	*book.Book
	t      *testing.T
	now    time.Time
	n      int
	fileNo map[string]int
	banked []map[string]any
}

func start(t *testing.T) *bench {
	b := &bench{t: t, now: time.Date(2026, 6, 1, 17, 0, 0, 0, time.UTC), fileNo: map[string]int{}}
	bank := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"deposits": b.banked})
	}))
	t.Cleanup(bank.Close)
	set, err := book.Parse([]byte(`{"made_up_data":true,"bank_url":"` + bank.URL + `","agencies":[{"agency_id":"AG1","name":"Bayou Sample EMS","address":"100 Sample Street, Houston, TX 77001","phone":"713-555-0100","smallest_cents":2500,"collectors":[
		{"collector_id":"NORTH","name":"North Sample","rate_basis_points":2500,"bond_until":"2027-01-01","privacy_agreement_on":"2025-01-01"},
		{"collector_id":"SOUTH","name":"South Sample","rate_basis_points":3000,"remits":"gross","bond_until":"2027-01-01","privacy_agreement_on":"2025-01-01"}]},
		{"agency_id":"AG2","name":"Hill Sample","address":"1 Sample Street, Kerrville, TX 78028","phone":"830-555-0100","collectors":[{"collector_id":"NORTH","name":"North Sample","rate_basis_points":2000,"bond_until":"2027-01-01","privacy_agreement_on":"2025-01-01"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	b.Book = &book.Book{DB: scratch(t), Set: set, Now: func() time.Time { return b.now }}
	return b
}

func (b *bench) ask(trip string, owed int64) book.Request {
	b.n++
	return book.Request{MessageID: fmt.Sprintf("m%d", b.n), AgencyID: "AG1", TripID: trip, ClaimID: "C-" + trip, AskedBy: "One", ApprovedBy: "Two", ApprovedOn: "2026-06-01", DateOfService: "2026-01-01", Action: "bill", BillTo: "patient", Paused: []book.Pause{},
		Debtor:     book.Debtor{FirstName: "Rosa", LastName: "Ejemplo", DateOfBirth: "1968-03-14", Address1: "10 Example Street", City: "Pecan", State: "TX", Zip: "75000"},
		Statements: []string{"2026-02-01", "2026-03-01", "2026-04-01", "2026-05-01"}, ItemizedOn: "2026-02-01", LastStatement: owed, Amounts: book.Amounts{Charge: owed, Owed: owed}}
}

func (b *bench) must(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) work() { b.t.Helper(); b.must(b.Work(context.Background())) }

// placed is a debt that is with NORTH.
func (b *bench) placed(trip string, owed int64) string {
	b.t.Helper()
	a, err := b.Place(context.Background(), b.ask(trip, owed))
	b.must(err)
	b.now = b.now.AddDate(0, 0, 1)
	b.work()
	b.is(a.Ref, "placed", owed)
	return a.Ref
}

func (b *bench) one(ref string) *book.Whole {
	b.t.Helper()
	w, err := b.One(context.Background(), "AG1", ref)
	b.must(err)
	return w
}

func (b *bench) is(ref, status string, with int64) {
	b.t.Helper()
	if w := b.one(ref); w.Status != status || w.WithThem != with {
		b.t.Fatalf("%s is %s with %d, want %s with %d", w.TripID, w.Status, w.WithThem, status, with)
	}
}

func (b *bench) news(kind, trip string, cents int64, reason string) error {
	b.n++
	_, err := b.Tell(context.Background(), book.News{MessageID: fmt.Sprintf("m%d", b.n), AgencyID: "AG1", TripID: trip, Type: kind, Date: b.now.Format(time.DateOnly), Cents: cents, Reason: reason})
	return err
}

// from writes a file from NORTH. Each line is type, account, payment number, cents, words.
func (b *bench) from(lines ...[]any) []byte {
	b.fileNo["NORTH"]++
	return b.file(b.fileNo["NORTH"], -1, lines...)
}

func (b *bench) file(no int, net int64, lines ...[]any) []byte {
	rows := []layout.Row{}
	var gross, fee int64
	for _, l := range lines {
		r := layout.Row{"type": l[0].(string), "account_ref": l[1].(string), "date": b.now.Format(time.DateOnly), "file_no": fmt.Sprint(no)}
		if len(l) > 3 {
			c := int64(l[3].(int))
			f := book.Fee(c, 2500)
			gross, fee = gross+c, fee+f
			r["payment_ref"], r["amount_cents"], r["fee_cents"] = l[2].(string), fmt.Sprint(c), fmt.Sprint(f)
		} else if len(l) > 2 {
			r["words"] = l[2].(string)
		}
		rows = append(rows, r)
	}
	if net < 0 {
		net = max(gross-fee, 0)
	}
	return layout.Write(layout.In, rows, layout.Row{"file_no": fmt.Sprint(no), "date": b.now.Format(time.DateOnly), "fee_cents": fmt.Sprint(fee), "net_cents": fmt.Sprint(net), "trace": fmt.Sprintf("TR%d", no)})
}

func (b *bench) load(raw []byte) book.FileIn {
	b.t.Helper()
	f, err := b.Load(context.Background(), "AG1", "NORTH", "f.csv", raw)
	b.must(err)
	return f
}

func (b *bench) asked(kind string) []string {
	b.t.Helper()
	qs, err := b.Questions(context.Background(), "AG1")
	b.must(err)
	var out []string
	for _, q := range qs {
		if q.Kind == kind {
			out = append(out, q.Text)
		}
	}
	return out
}

func (b *bench) count(kind string, want int) {
	b.t.Helper()
	if got := b.asked(kind); len(got) != want {
		b.t.Fatalf("%d questions of the kind %s, want %d: %q", len(got), kind, want, got)
	}
}

// sent gives the lines of every file to a collection agency as type:account:amount:balance:reason.
func (b *bench) sent(collector string) (out []string) {
	b.t.Helper()
	rows, err := b.DB.Query(context.Background(), `SELECT body FROM files_out WHERE agency_id='AG1' AND collector_id=$1 ORDER BY file_no`, collector)
	b.must(err)
	files, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	b.must(err)
	for _, raw := range files {
		recs, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
		b.must(err)
		at := map[string]int{}
		for i, h := range recs[0] {
			at[h] = i
		}
		for _, r := range recs[1:] {
			if r[0] != "END" {
				out = append(out, r[0]+":"+r[at["account_ref"]]+":"+r[at["amount_cents"]]+":"+r[at["balance_cents"]]+":"+r[at["reason"]])
			}
		}
	}
	return out
}

func refusedAs(t *testing.T, err error, code string) {
	t.Helper()
	var n *book.No
	if !errors.As(err, &n) || n.Code != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}

func TestOneMessageCountsOnce(t *testing.T) {
	b, ctx := start(t), context.Background()
	q := b.ask("T1", 50000)
	var wg sync.WaitGroup
	refs := make([]string, 12)
	for i := range refs {
		wg.Go(func() {
			if a, err := b.Place(ctx, q); err == nil {
				refs[i] = a.Ref
			}
		})
	}
	wg.Wait()
	for _, r := range refs {
		if r == "" || r != refs[0] {
			t.Fatal(refs)
		}
	}
	q.Amounts.Charge++
	_, err := b.Place(ctx, q)
	refusedAs(t, err, "other_message")
	b.work()
	_, err = b.Place(ctx, b.ask("T1", 50000))
	refusedAs(t, err, "already_there")

	n := book.News{MessageID: "paid-1", AgencyID: "AG1", TripID: "T1", Type: "paid", Date: "2026-06-01", Cents: 1000}
	for range 12 {
		wg.Go(func() { b.Tell(ctx, n) })
	}
	wg.Wait()
	b.is(refs[0], "placed", 49000)
}

func TestNewsBeforeItGoes(t *testing.T) {
	b, ctx := start(t), context.Background()
	for _, trip := range []string{"PAID", "PART", "BACK", "MORE", "SMALL"} {
		_, err := b.Place(ctx, b.ask(trip, 50000))
		b.must(err)
	}
	b.must(b.news("paid", "PAID", 50000, ""))
	b.must(b.news("paid", "PART", 10000, ""))
	if a, err := b.Tell(ctx, book.News{MessageID: "part-2", AgencyID: "AG1", TripID: "PART", Type: "paid", Date: "2026-06-01", Cents: 1}); err != nil || a.Owed != 39999 || a.Name != "Rosa Ejemplo" || a.Reasons == nil {
		t.Fatalf("%+v %v", a, err)
	}
	b.must(b.news("recall", "BACK", 0, "dispute"))
	b.must(b.news("adjusted", "MORE", 700, "found another charge"))
	b.must(b.news("adjusted", "SMALL", -49000, "insurance paid"))
	b.work()
	if got := b.sent("NORTH"); len(got) != 1 || !strings.HasSuffix(got[0], "::39999:") {
		t.Fatal(got)
	}
	b.count("held", 2)
	refusedAs(t, b.news("recall", "NOBODY", 0, "x"), "no_account")
}

func TestMoneyWhileItIsThere(t *testing.T) {
	b := start(t)
	ref := b.placed("T1", 50000)
	b.must(b.news("paid", "T1", 10000, ""))
	refusedAs(t, b.news("paid_back", "T1", 10001, ""), "too_much")
	refusedAs(t, b.news("adjusted", "T1", 1, "more"), "may_not_grow")
	b.must(b.news("paid_back", "T1", 10000, "the check bounced"))
	b.must(b.news("adjusted", "T1", -5000, "insurance paid"))
	b.load(b.from([]any{"GOT", ref}, []any{"PAYMENT", ref, "P1", 20000}))
	b.is(ref, "placed", 25000)
	b.must(b.news("paid", "T1", 25000, ""))
	b.is(ref, "stopping", 0)
	b.work()
	want := []string{"PLACE:" + ref + "::50000:", "PAID_DIRECT:" + ref + ":10000:40000:", "PAID_DIRECT:" + ref + ":-10000:50000:", "ADJUST:" + ref + ":-5000:45000:insurance paid", "PAID_DIRECT:" + ref + ":25000:0:", "RECALL:" + ref + "::0:paid"}
	if got := b.sent("NORTH"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s", strings.Join(got, "\n"))
	}
	b.load(b.from([]any{"RECALLED", ref}))
	if w := b.one(ref); w.Status != "closed" || w.Outcome != "paid" {
		t.Fatal(w.Status, w.Outcome)
	}
	b.count("overpaid", 0)
}

func TestPaymentsAtTheSameMoment(t *testing.T) {
	b := start(t)
	ref := b.placed("T1", 50000)
	var wg sync.WaitGroup
	for i := range 11 {
		wg.Go(func() {
			b.Tell(context.Background(), book.News{MessageID: fmt.Sprint("at-once-", i), AgencyID: "AG1", TripID: "T1", Type: "paid", Date: "2026-06-02", Cents: 4900})
		})
	}
	wg.Wait()
	b.is(ref, "stopping", 0)
	if q := b.asked("overpaid"); len(q) != 1 || !strings.Contains(q[0], "$39.00 more") {
		t.Fatal(q)
	}
}

func TestPaidOnBothSides(t *testing.T) {
	b := start(t)
	ref := b.placed("T1", 50000)
	b.must(b.news("paid", "T1", 30000, ""))
	b.load(b.from([]any{"PAYMENT", ref, "P1", 50000})) // they had not read our file yet
	b.is(ref, "closed", 0)
	if q := b.asked("overpaid"); len(q) != 1 || !strings.Contains(q[0], "$300.00 more") {
		t.Fatal(q)
	}
	b.load(b.from([]any{"REVERSAL", ref, "P1", -50000})) // and then it came undone
	b.is(ref, "closed", 0)
	if w := b.one(ref); w.Collected != 0 {
		t.Fatal(w.Collected)
	}
}

func TestMoneyAfterWeAskedForItBack(t *testing.T) {
	b := start(t)
	ref := b.placed("T1", 50000)
	b.must(b.news("recall", "T1", 0, "bankruptcy"))
	b.is(ref, "stopping", 0)
	b.now = b.now.AddDate(0, 0, 5)
	b.load(b.from([]any{"PAYMENT", ref, "P1", 1000}))
	b.count("lines", 0) // it can have been in the mail
	b.now = b.now.AddDate(0, 0, 1)
	b.load(b.from([]any{"PAYMENT", ref, "P2", 1000}))
	if q := b.asked("lines"); len(q) != 1 || !strings.Contains(q[0], "were to leave alone") {
		t.Fatal(q)
	}
	b.is(ref, "stopping", 0)
	b.now = b.now.AddDate(0, 0, 3)
	b.work()
	b.count("not_stopped", 1)
	b.load(b.from([]any{"RECALLED", ref}))
	b.count("not_stopped", 0)
	b.count("lines", 1)
	ev, err := b.Events(context.Background(), "AG1")
	b.must(err)
	var kinds []string
	for _, e := range ev {
		kinds = append(kinds, fmt.Sprint(e["type"], " ", e["amount_cents"]))
	}
	if got := strings.Join(kinds, ", "); got != "placement.sent 50000, account.stopped 50000, collected.posted 1000, collected.posted 1000, account.left 0" {
		t.Fatal(got)
	}
	_, err = b.Place(context.Background(), b.ask("T1", 48000)) // it may go again, as another round
	b.must(err)
	b.now = b.now.AddDate(0, 0, 1)
	b.work()
	if got := b.sent("NORTH"); len(got) != 3 || strings.Contains(got[2], ref) || !strings.Contains(got[2], ":48000:") {
		t.Fatal(got)
	}
}

func TestLinesThatDoNotFit(t *testing.T) {
	b := start(t)
	ref := b.placed("T1", 50000)
	held, err := b.Place(context.Background(), func() book.Request { q := b.ask("T2", 9000); q.ItemizedOn = ""; return q }())
	b.must(err)
	b.load(b.from([]any{"PAYMENT", ref, "P1", 1000}, []any{"PAYMENT", ref, "P1", 1000}, []any{"PAYMENT", "XX9", "P2", 500}, []any{"PAYMENT", held.Ref, "P3", 700}, []any{"REVERSAL", ref, "P1", -900}, []any{"GOT", "XX9"}, []any{"DIED", held.Ref}))
	b.is(ref, "placed", 49000)
	b.is(held.Ref, "held", 0)
	q := b.asked("lines")
	if len(q) != 1 || strings.Count(q[0], "XX9") != 2 || strings.Count(q[0], "not counted") != 2 || strings.Count(q[0], held.Ref) != 2 {
		t.Fatal(q)
	}
}

func TestFilesInTheWrongOrder(t *testing.T) {
	b := start(t)
	ref := b.placed("T1", 50000)
	one, two := b.from([]any{"PAYMENT", ref, "P1", 4000}), b.from([]any{"REVERSAL", ref, "P1", -4000})
	three := b.file(3, 750, []any{"PAYMENT", ref, "P2", 5000}) // it kept $30.00 for the one that came undone
	b.load(three)
	b.count("missing", 2)
	b.count("net", 0) // nobody can say yet whether the sum is right
	b.load(two)
	b.count("missing", 1)
	b.count("net", 0)
	b.is(ref, "placed", 45000)
	b.load(one)
	b.is(ref, "placed", 45000)
	b.count("missing", 0)
	b.count("net", 0)
	if w := b.one(ref); w.Collected != 5000 || len(w.Entries) != 4 {
		t.Fatalf("%+v", w.Entries)
	}
	b.load(b.file(4, 700, []any{"PAYMENT", ref, "P3", 1000}))
	if q := b.asked("net"); len(q) != 1 || !strings.Contains(q[0], "$7.00 was sent. The lines make it $7.50") {
		t.Fatal(q)
	}
}

func TestAFileTwiceAndABrokenOne(t *testing.T) {
	b, ctx := start(t), context.Background()
	ref := b.placed("T1", 50000)
	raw := b.from([]any{"PAYMENT", ref, "P1", 1000})
	b.load(raw)
	if f := b.load(raw); !f.Again || f.Gross != 1000 {
		t.Fatalf("%+v", f)
	}
	if f := b.load(b.file(1, -1, []any{"PAYMENT", ref, "P2", 1000})); f.Status != "refused" || !strings.Contains(f.Why, "came before, with other lines") {
		t.Fatalf("%+v", f)
	}
	if f := b.load(raw[:len(raw)-60]); f.Status != "refused" {
		t.Fatalf("%+v", f)
	}
	late := b.now
	b.now = b.now.AddDate(0, 0, 5)
	soon := b.file(2, -1, []any{"PAYMENT", ref, "P3", 1000})
	b.now = late
	if f := b.load(soon); f.Status != "refused" || !strings.Contains(f.Why, "still to come") {
		t.Fatalf("%+v", f)
	}
	b.is(ref, "placed", 49000)
	b.count("file", 1)                                                              // one name, one question
	if f, err := b.Load(ctx, "AG2", "NORTH", "f.csv", raw); err != nil || f.Again { // the same bytes at another agency are another file
		t.Fatal(f, err)
	}
	if f, err := b.Load(ctx, "AG1", "SOUTH", "f.csv", raw); err != nil || f.Again { // NORTH has this debt, so SOUTH cannot have money for it
		t.Fatal(f, err)
	}
	if q := b.asked("lines"); len(q) != 1 || !strings.Contains(q[0], "no account of ours with them") {
		t.Fatal(q)
	}
	b.is(ref, "placed", 49000)
}

func TestTheirPartIsChecked(t *testing.T) {
	b := start(t)
	ref := b.placed("T1", 50000)
	b.load(bytes.Replace(b.from([]any{"PAYMENT", ref, "P1", 1000}), []byte(",250,"), []byte(",251,"), 2))
	b.count("fee", 0) // a cent is rounding
	b.load(bytes.Replace(b.from([]any{"PAYMENT", ref, "P2", 1000}), []byte(",250,"), []byte(",300,"), 2))
	if q := b.asked("fee"); len(q) != 1 || !strings.Contains(q[0], "$0.50 too much") {
		t.Fatal(q)
	}
}

func TestDisputes(t *testing.T) {
	b, ctx := start(t), context.Background()
	right, wrong, late := b.placed("R", 50000), b.placed("W", 60000), b.placed("L", 70000)
	b.load(b.from([]any{"DISPUTE", right, "not mine"}, []any{"DISPUTE", wrong, "too high"}, []any{"DISPUTE", late, "why?"}))
	b.count("dispute", 3)
	_, err := b.Decide(ctx, "AG1", right, "Maya", "bill_is_right", "", "")
	refusedAs(t, err, "missing")
	_, err = b.Decide(ctx, "AG1", right, "Maya", "bill_is_right", "The report shows the ride.", "")
	b.must(err)
	_, err = b.Decide(ctx, "AG1", right, "Maya", "bill_is_right", "Again.", "")
	refusedAs(t, err, "no_dispute")
	_, err = b.Decide(ctx, "AG1", wrong, "Maya", "bill_is_wrong", "Two miles too many.", "")
	b.must(err)
	b.is(right, "placed", 50000)
	b.is(wrong, "stopping", 0)
	b.now = b.now.AddDate(0, 0, 29)
	b.work()
	b.is(late, "placed", 70000)
	b.now = b.now.AddDate(0, 0, 1)
	b.work()
	b.is(late, "stopping", 0)
	b.count("dispute", 0)
	got := strings.Join(b.sent("NORTH"), " ")
	if !strings.Contains(got, "ANSWER:"+right+"::50000:accurate") || !strings.Contains(got, "RECALL:"+wrong) || !strings.Contains(got, "RECALL:"+late) {
		t.Fatal(got)
	}
}

func TestSadNews(t *testing.T) {
	b := start(t)
	died, broke, insured := b.placed("D", 50000), b.placed("B", 60000), b.placed("I", 70000)
	b.load(b.from([]any{"DIED", died}, []any{"BANKRUPT", broke, "Case 26-00001"}, []any{"INSURANCE", insured, "Example Health Plan"}, []any{"DIED", died}))
	for _, r := range []string{died, broke, insured} {
		b.is(r, "stopping", 0)
	}
	b.work()
	if got := strings.Join(b.sent("NORTH"), " "); strings.Count(got, "RECALL") != 3 {
		t.Fatal(got)
	}
}

func TestWhatAPersonMayAllow(t *testing.T) {
	b, ctx := start(t), context.Background()
	q := b.ask("OLD", 50000)
	q.DateOfService, q.Statements, q.ItemizedOn = "2021-01-01", []string{"2021-02-01", "2021-03-01", "2021-04-01"}, "2021-02-01"
	old, err := b.Place(ctx, q)
	b.must(err)
	q = b.ask("CHILD", 50000)
	q.Debtor.DateOfBirth = "2015-01-01"
	child, err := b.Place(ctx, q)
	b.must(err)
	_, err = b.Decide(ctx, "AG1", child.Ref, "Maya", "allow", "They want it", "")
	refusedAs(t, err, "may_not_allow")
	_, err = b.Decide(ctx, "AG1", old.Ref, "Maya", "allow", "The patient promised to pay", "")
	b.must(err)
	_, err = b.Decide(ctx, "AG1", old.Ref, "Maya", "collector", "They know old debts", "SOUTH")
	b.must(err)
	b.work()
	b.is(old.Ref, "placed", 50000)
	b.is(child.Ref, "held", 0)
	if len(b.sent("SOUTH")) != 1 || len(b.sent("NORTH")) != 0 {
		t.Fatal("it went to the wrong one")
	}
	_, err = b.Decide(ctx, "AG1", child.Ref, "Maya", "recall", "It is the mother's bill", "")
	b.must(err)
	b.count("held", 0)
	_, err = b.Decide(ctx, "AG2", old.Ref, "Maya", "recall", "Not mine to touch", "")
	refusedAs(t, err, "not_found")
}

func TestOtherFactsNeedAnotherYes(t *testing.T) {
	b, ctx := start(t), context.Background()
	q := b.ask("T1", 1000)
	a, err := b.Place(ctx, q)
	b.must(err)
	_, err = b.Decide(ctx, "AG1", a.Ref, "Maya", "allow", "Small, but fine", "")
	b.must(err)
	b.is(a.Ref, "ready", 0)
	b.must(b.news("paid", "T1", 500, "")) // still small: the yes holds
	b.is(a.Ref, "ready", 0)
	again, err := b.Place(ctx, b.ask("T1", 900))
	b.must(err)
	if again.Ref != a.Ref || again.Status != "held" {
		t.Fatal(again.Ref, again.Status)
	}
}

func TestOneThatMayNotWorkAnyMore(t *testing.T) {
	b, ctx := start(t), context.Background()
	b.placed("T1", 50000)
	q := b.ask("T2", 60000)
	q.CollectorID = "NORTH"
	a, err := b.Place(ctx, q)
	b.must(err)
	b.is(a.Ref, "ready", 0)
	b.Set.Agencies[0].Collectors[0].Stopped = "the state took its bond"
	b.now = b.now.AddDate(0, 0, 1)
	b.work()
	b.is(a.Ref, "held", 0) // it was ready, and must not go now
	if q := b.asked("barred"); len(q) != 1 || !strings.Contains(q[0], "1 debts for $500.00") {
		t.Fatal(q)
	}
	b.Set.Agencies[0].Collectors[0].Stopped = ""
	b.now = b.now.AddDate(0, 0, 1)
	b.work()
	b.is(a.Ref, "placed", 60000)
	b.count("barred", 0)
}

func TestNewDebtsGoOnceADay(t *testing.T) {
	b, ctx := start(t), context.Background()
	ref := b.placed("T1", 50000)
	two, err := b.Place(ctx, b.ask("T2", 60000))
	b.must(err)
	b.must(b.news("recall", "T1", 0, "dispute"))
	b.work()
	b.is(two.Ref, "ready", 0)
	if got := b.sent("NORTH"); len(got) != 2 || got[1] != "RECALL:"+ref+"::0:dispute" {
		t.Fatal(got) // the recall did not wait
	}
	b.now = b.now.AddDate(0, 0, 1)
	b.work()
	b.is(two.Ref, "placed", 60000)
}

func TestTheBank(t *testing.T) {
	b := start(t)
	ref := b.placed("T1", 50000)
	b.load(b.from([]any{"PAYMENT", ref, "P1", 1000}))
	b.load(b.from([]any{"PAYMENT", ref, "P2", 2000}))
	b.banked = []map[string]any{{"seq": 1, "deposit_id": "D1", "date": "2026-06-04", "amount_cents": 750, "trace": "TR1"}, {"seq": 2, "deposit_id": "D2", "date": "2026-06-04", "amount_cents": 1400, "trace": "TR2"}, {"seq": 3, "deposit_id": "D3", "date": "2026-06-04", "amount_cents": 750, "trace": "OTHER"}}
	b.work()
	if q := b.asked("bank_amount"); len(q) != 1 || !strings.Contains(q[0], "$15.00 (trace TR2). The bank shows $14.00") {
		t.Fatal(q)
	}
	sum, err := b.Summary(context.Background(), "AG1")
	b.must(err)
	if sum[0].Sent != 2250 || sum[0].Banked != 750 || sum[0].Fee != 750 {
		t.Fatalf("%+v", sum[0])
	}
	b.load(b.from([]any{"PAYMENT", ref, "P3", 4000}))
	b.now = b.now.AddDate(0, 0, 8)
	b.work()
	b.count("not_banked", 1) // the third. About the second there is a question already
	b.banked = append(b.banked, map[string]any{"seq": 4, "deposit_id": "D2", "date": "2026-06-05", "amount_cents": 1500, "trace": "TR2"}, map[string]any{"seq": 5, "deposit_id": "D1", "date": "2026-06-05", "amount_cents": 0, "trace": "TR1"})
	b.work() // the bank corrects both: the second is right now, and the first was taken back
	b.count("bank_amount", 1)
	if sum, _ = b.Summary(context.Background(), "AG1"); sum[0].Banked != 1500 {
		t.Fatalf("%+v", sum[0])
	}
	b.work()
	b.count("not_banked", 1)
}

func TestNothingPrivateGoesOut(t *testing.T) {
	b := start(t)
	b.placed("T1", 50000)
	var raw []byte
	b.must(b.DB.QueryRow(context.Background(), `SELECT body FROM files_out`).Scan(&raw))
	for _, s := range []string{"1968", "03-14", "T1", "C-T1", "date_of_birth"} {
		if bytes.Contains(raw, []byte(s)) {
			t.Errorf("the file holds %q:\n%s", s, raw)
		}
	}
	for _, s := range []string{"Bayou Sample EMS", "713-555-0100", "Rosa", "2026-01-01", "2026-05-01"} {
		if !bytes.Contains(raw, []byte(s)) {
			t.Errorf("the file does not hold %q:\n%s", s, raw)
		}
	}
}

func TestTheDatabaseRefuses(t *testing.T) {
	b, ctx := start(t), context.Background()
	b.placed("T1", 50000)
	b.must(b.news("recall", "T1", 0, "dispute"))
	q := b.ask("T2", 9000)
	q.ItemizedOn = ""
	held, err := b.Place(ctx, q)
	b.must(err)
	for _, sql := range []string{"UPDATE entries SET cents=1", "DELETE FROM entries", "DELETE FROM payments", "DELETE FROM files_out", "UPDATE steps SET by='x'",
		"INSERT INTO outbox (agency_id, collector_id, account_ref, type, body) VALUES ('AG1','NORTH','" + held.Ref + "','PLACE','{}')", "UPDATE accounts SET status='placed' WHERE account_ref='" + held.Ref + "'", "UPDATE accounts SET status='closed'"} {
		if tag, err := b.DB.Exec(ctx, sql); err == nil && tag.RowsAffected() > 0 {
			t.Errorf("%s went through", sql)
		}
	}
}

func TestATrialLeavesTheFolderAlone(t *testing.T) {
	b := start(t)
	b.Folder = t.TempDir()
	in := filepath.Join(b.Folder, "AG1", "NORTH", "from_them")
	b.must(os.MkdirAll(in, 0o700))
	b.must(os.WriteFile(filepath.Join(in, "a.csv"), b.from(), 0o600))
	b.must(os.WriteFile(filepath.Join(in, "half.csv"), []byte("type,file_no"), 0o600)) // still being written
	b.Quiet = true
	ref := b.placed("T1", 50000)
	if got, _ := filepath.Glob(filepath.Join(b.Folder, "*/*/to_them/*")); len(got) != 0 {
		t.Fatal(got)
	}
	b.Quiet = false
	b.work()
	got, _ := filepath.Glob(filepath.Join(b.Folder, "*/*/*/*"))
	if len(got) != 3 || !strings.HasSuffix(got[0], "half.csv") || !strings.Contains(got[1], "/read/") || !strings.HasSuffix(got[2], "/to_them/AG1_NORTH_000001.csv") {
		t.Fatal(got)
	}
	b.is(ref, "placed", 50000)
	b.count("file", 0)
}

func TestBehindTheSignIn(t *testing.T) {
	b := start(t)
	ref := b.placed("T1", 50000)
	q := b.ask("SMALL", 100)
	small, err := b.Place(context.Background(), q)
	b.must(err)
	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	b.must(os.WriteFile(file, []byte("k "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600))
	const program = "a-long-enough-key-for-programs"
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_COLLECTIONS_KEY", program)
	b.Door = door.FromEnv("collections", "LM_COLLECTIONS_KEY")
	s := httptest.NewServer(b.Handler())
	defer s.Close()
	call := func(may map[string][]string, method, path, body string) int {
		req, _ := http.NewRequest(method, s.URL+path, strings.NewReader(body))
		if may == nil {
			req.SetBasicAuth("app", program)
		} else if len(may) > 0 {
			req.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "collections", UserID: "ms", Name: "Maya Salinas", May: may, Method: method, Path: req.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}, "k", key))
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-File-Name", "f")
		resp, err := http.DefaultClient.Do(req)
		b.must(err)
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	look, work := map[string][]string{"AG1": {"bills.look"}}, map[string][]string{"AG1": {"bills.look", "bills.work"}}
	boss := map[string][]string{"*": {"bills.look", "bills.work", "log.look"}}
	other := map[string][]string{"AG2": {"bills.look", "bills.work", "log.look"}}
	nobody := map[string][]string{}
	decide := func(action string) string {
		return `{"agency_id":"AG1","action":"` + action + `","note":"n","by":"Somebody Else"}`
	}
	for _, x := range []struct {
		who          map[string][]string
		method, path string
		body         string
		want         int
	}{
		{nobody, "GET", "/v1/accounts?agency_id=AG1", "", 401}, {nobody, "GET", "/healthz", "", 200}, {nobody, "GET", "/", "", 401},
		{look, "GET", "/v1/accounts?agency_id=AG1", "", 200}, {look, "GET", "/v1/accounts?agency_id=AG2", "", 403}, {look, "GET", "/v1/accounts", "", 403},
		{other, "GET", "/v1/accounts/" + ref + "?agency_id=AG1", "", 403}, {other, "GET", "/v1/accounts/" + ref + "?agency_id=AG2", "", 404},
		{other, "GET", "/v1/files/NORTH/1?agency_id=AG1", "", 403}, {other, "GET", "/v1/files/NORTH/1?agency_id=AG2", "", 404}, {look, "GET", "/v1/files/NORTH/1?agency_id=AG1", "", 200},
		{look, "POST", "/v1/files?agency_id=AG1&collector_id=NORTH", "x", 403}, {work, "POST", "/v1/files?agency_id=AG1&collector_id=NORTH", "x", 200},
		{look, "POST", "/v1/accounts/" + small.Ref + "/decide", decide("allow"), 403}, {work, "POST", "/v1/accounts/" + small.Ref + "/decide", decide("allow"), 403},
		{other, "POST", "/v1/accounts/" + small.Ref + "/decide", decide("allow"), 403}, {boss, "POST", "/v1/accounts/" + small.Ref + "/decide", decide("allow"), 200},
		{boss, "POST", "/v1/placements", "{}", 403}, {boss, "GET", "/v1/events", "", 403}, {boss, "POST", "/v1/news", "{}", 403},
		{nil, "GET", "/v1/events", "", 200}, {nil, "POST", "/v1/placements", "{}", 400}, {nil, "POST", "/v1/accounts/" + ref + "/decide", decide("recall"), 403},
		{nil, "POST", "/v1/news", `{"message_id":"\u0000"}`, 400}, {nil, "POST", "/v1/news", `{"hello":1}`, 400}, {nil, "POST", "/v1/events/col_999/ack", "{}", 404},
	} {
		if got := call(x.who, x.method, x.path, x.body); got != x.want {
			t.Errorf("%v %s %s: %d, want %d", x.who, x.method, x.path, got, x.want)
		}
	}
	if w := b.one(small.Ref); w.AllowedBy != "Maya Salinas" {
		t.Error("the name must come from the sign-in, not from the page: ", w.AllowedBy)
	}
	req, _ := http.NewRequest("GET", s.URL+"/healthz", nil)
	req.Host = "evil.example.com"
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 403 {
		t.Error("it answers under a strange name")
	}
}

func TestProof(t *testing.T) {
	for _, seed := range []uint64{11, 12} {
		rep, err := prove.Run(context.Background(), scratch(t), prove.Plan{Seed: seed, Days: 45, PerDay: 4}, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Wrong) > 0 || rep.Placed < 100 || rep.Checked < 1000 {
			t.Fatalf("%+v", rep)
		}
	}
}
