package book_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/response/book"
	"loadedmile/response/door"
	"loadedmile/response/pass"
	"loadedmile/response/prove"
	"loadedmile/response/rule"
)

// scratch makes an empty database on the server in TEST_DATABASE_URL and drops it afterwards.
// A user who may not make databases gets the one named there, but only if no response times live in it.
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
	cfg.ConnConfig.RuntimeParams["search_path"] = "response"
	name := fmt.Sprintf("response_test_%d", time.Now().UnixNano())
	undo := "DROP DATABASE " + name + " WITH (FORCE)"
	var no *pgconn.PgError
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err == nil {
		cfg.ConnConfig.Database = name
	} else if errors.As(err, &no) && no.Code == "42501" {
		var there bool
		if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname='response')").Scan(&there); err != nil || there {
			t.Fatalf("this user may not make databases, and the one it has already holds response (%v)", err)
		}
		undo = "DROP SCHEMA IF EXISTS response CASCADE"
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
	t   *testing.T
	now time.Time
	n   int
}

func start(t *testing.T) *bench {
	b := &bench{t: t, now: time.Date(2026, 7, 31, 18, 0, 0, 0, time.UTC)}
	set, err := book.Parse([]byte(prove.Setup()))
	if err != nil {
		t.Fatal(err)
	}
	b.Book = &book.Book{DB: scratch(t), Set: set, Now: func() time.Time { return b.now }}
	return b
}

var ctx = context.Background()

func code(err error) string {
	var n *book.No
	if errors.As(err, &n) {
		return n.Code
	}
	return fmt.Sprint(err)
}

func (b *bench) must(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
}

const head = "Incident,Call Received,Call Complete,Unit Assigned,On Scene,Cancelled,Priority,Priority Changes,Unit,Transport Unit\n"

func (b *bench) file(rows ...string) *book.Taken {
	b.t.Helper()
	out, err := b.TakeFile(ctx, "BAY", "PALM", "Pat", "calls.csv", []byte(head+strings.Join(rows, "\n")))
	b.must(err)
	return out
}

// row is a call at noon on a day that took so long.
func row(id, day string, took time.Duration) string {
	t, _ := time.Parse(time.DateOnly, day)
	t = t.Add(12 * time.Hour)
	f := func(d time.Duration) string { return t.Add(d).Format(time.DateTime) }
	return strings.Join([]string{id, f(0), f(0), f(time.Minute), f(took), "", "P1", "", "M1", "Yes"}, ",")
}

func (b *bench) month(period string) *book.Month {
	b.t.Helper()
	m, err := b.Month(ctx, "BAY", "PALM", period)
	b.must(err)
	return m
}

func (b *bench) life(id string) *book.Life {
	b.t.Helper()
	l, err := b.Life(ctx, "BAY", "PALM", id)
	b.must(err)
	return l
}

func (b *bench) id() string { b.n++; return fmt.Sprint("m", b.n) }

func todo(m *book.Month) string {
	var out []string
	for _, x := range m.Todo {
		out = append(out, strings.TrimSpace(x.Kind+" "+x.CallID))
	}
	return strings.Join(out, ", ")
}

func TestFiles(t *testing.T) {
	b := start(t)
	c := b.Set.Agencies[0].Contracts[0]
	for what, x := range map[string]struct{ raw, says string }{
		"no such column":  {"Incident,Call Received\n1,2026-07-01 12:00:00", "no column"},
		"a column twice":  {strings.Replace(head, "Unit,", "Incident,", 1) + "1", "twice"},
		"nothing in it":   {"", "cannot be read"},
		"another file":    {"%PDF-1.7", "no column"},
		"a clock missing": {strings.Replace(head, "Call Complete", "Other", 1), "no column"},
	} {
		if _, _, err := book.ReadFile([]byte(x.raw), c); err == nil || !strings.Contains(err.Error(), x.says) {
			t.Errorf("%s: %v", what, err)
		}
	}
	for cells, says := range map[string]string{
		",2026-07-01 12:00:00,2026-07-01 12:00:00,,,,P1,,,":                                                                    "no call number",
		"1,,2026-07-01 12:00:00,,,,P1,,,":                                                                                      "when the call came in",
		"1,2026-07-01 12:00,2026-07-01 12:00:00,,,,P1,,,":                                                                      "no seconds",
		"1,yesterday,2026-07-01 12:00:00,,,,P1,,,":                                                                             "not a time",
		"1,2026-03-08 02:30:00,2026-03-08 03:00:00,,,,P1,,,":                                                                   "does not exist",
		"1,2026-07-01 12:00:00,2026-07-01 12:00:00,,,,P1,P2 at noon,,":                                                         "is not written like",
		"1,2026-07-01 12:00:00,,,,,P1,,A,Yes\n1,2026-07-01 12:00:01,,,,,P1,,B,Yes":                                             "disagree",
		"1,2026-07-01 12:00:00,,,,,P1,P2@2026-07-01 12:01:00,A,Yes\n1,2026-07-01 12:00:00,,,,,P1,P2@2026-07-01 12:02:00,B,Yes": "disagree about when",
		"1,9999-12-31 23:59:59,,,,,P1,,A,Yes":                                                                                  "when the call came in",
		"1,2026-07-01 12:00:00,,,,,P1,,A,Yes\n1,2026-07-01 12:00:00,,,,,P2,,B,Yes":                                             "disagree",
		"1,2026-07-01 12:00:00,,,2026-07-01 12:05:00,,P1,,A,Yes\n1,2026-07-01 12:00:00,,,soon,,P1,,B,Yes":                      "not a time", // half a call is worse than none
	} {
		list, refused, err := book.ReadFile([]byte(head+cells), c)
		if err != nil || len(list) != 0 || len(refused) != 1 || !strings.Contains(refused[0].Why, says) {
			t.Errorf("%s: %v %+v %+v", says, err, list, refused)
		}
	}
	// Three units: a car that cannot carry anybody is there first and does not count, one is sent back.
	list, refused, err := book.ReadFile([]byte("\ufeff"+strings.ToUpper(head)+
		"7,07/01/2026 12:00:00 PM,7/1/2026 12:00:20 PM,7/1/2026 12:01:00 PM,7/1/2026 12:03:00 PM,,P1,,CAR,No\r\n"+
		"7,07/01/2026 12:00:00 PM,7/1/2026 12:00:20 PM,7/1/2026 12:00:50 PM,,7/1/2026 12:04:00 PM,P1,,M1,Yes\r\n\r\n"+
		"7,07/01/2026 12:00:00 PM,7/1/2026 12:00:20 PM,7/1/2026 12:02:00 PM,7/1/2026 12:09:00 PM,,P1,,M2,Yes\r\n"), c)
	if err != nil || len(refused) != 0 || len(list) != 1 {
		t.Fatal(err, refused, list)
	}
	if f := list[0]; f.Unit != "M2" || f.Cancelled != nil || f.Arrived.Format(time.TimeOnly) != "17:09:00" || f.Dispatched.Format(time.TimeOnly) != "17:00:50" {
		t.Errorf("%+v", f)
	}
	// One row knows one change, the other both. And the end of time means that nobody came.
	list, refused, _ = book.ReadFile([]byte(head+"9,2026-07-01 12:00:00,2026-07-01 12:00:00,,9999-12-31 23:59:59,1900-01-01 00:00:00,P1,P2@2026-07-01 12:01:00,M1,Yes\n9,2026-07-01 12:00:00,2026-07-01 12:00:00,,,,P1,P2@2026-07-01 12:01:00; P1@2026-07-01 12:02:00,M2,Yes"), c)
	if len(refused) != 0 || len(list[0].Changes) != 2 || list[0].Arrived != nil || list[0].Cancelled != nil {
		t.Errorf("%+v %+v", refused, list)
	}
	// Only the car was there, and the ambulance was sent back: the call was cancelled.
	list, _, _ = book.ReadFile([]byte(head+"8,2026-07-01 12:00:00,2026-07-01 12:00:00,,2026-07-01 12:03:00,,P1,,CAR,No\n8,2026-07-01 12:00:00,2026-07-01 12:00:00,,,2026-07-01 12:04:00,P1,,M1,Yes"), c)
	if f := list[0]; f.Arrived != nil || f.Cancelled == nil {
		t.Errorf("%+v", f)
	}
}

// Every call around the hour that comes twice is either read right, or a person is asked and can choose what happened.
func TestTheHourThatComesTwice(t *testing.T) {
	b := start(t)
	c := b.Set.Agencies[0].Contracts[0]
	r := rand.New(rand.NewPCG(5, 6))
	asked := 0
	for range 20000 {
		from := time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC).Add(time.Duration(r.IntN(4*3600)) * time.Second)
		complete, sent, there := from.Add(time.Duration(r.IntN(90))*time.Second), from.Add(time.Duration(r.IntN(90))*time.Second), from.Add(time.Duration(100+r.IntN(5400))*time.Second)
		w := func(t time.Time) string { return t.In(c.Zone()).Format(time.DateTime) }
		list, refused, err := book.ReadFile([]byte(head+strings.Join([]string{"1", w(from), w(complete), w(sent), w(there), "", "P1", "", "", ""}, ",")), c)
		if err != nil || len(refused) > 0 {
			t.Fatal(err, refused)
		}
		f, real := list[0], there.Sub(complete)
		if f.Short == nil {
			if real < 30*time.Minute && f.Received.Sub(*f.Complete).Abs() > 2*time.Minute {
				t.Fatalf("%s and %s: it came in %s before the address was known", w(from), w(complete), f.Complete.Sub(*f.Received))
			}
			if f.Arrived.Sub(*f.Complete) != real {
				t.Fatalf("%s to %s took %s, and it says %s without asking", w(complete), w(there), real, f.Arrived.Sub(*f.Complete))
			}
			continue
		}
		asked++
		if long, short := f.Arrived.Sub(*f.Complete), f.Short[3].Sub(*f.Short[1]); long != real && short != real || long <= short {
			t.Fatalf("%s to %s took %s, and only %s and %s are offered", w(complete), w(there), real, long, short)
		}
	}
	if asked == 0 {
		t.Fatal("nobody was asked")
	}
}

func TestLaterFiles(t *testing.T) {
	b := start(t)
	if x := b.file(row("1", "2026-07-01", 5*time.Minute), row("2", "2026-07-01", 20*time.Minute)); x.New != 2 || len(x.Refused) != 0 {
		t.Fatalf("%+v", x)
	}
	if x := b.file(row("1", "2026-07-01", 5*time.Minute), row("2", "2026-07-01", 20*time.Minute)); x.Same != 2 {
		t.Fatalf("%+v", x)
	}
	if x := b.file("1,2026-07-01 12:00:00,,,,,P1,,,"); x.Same != 1 || b.life("1").Times["arrived"] == "" {
		t.Fatal("a file without the arrival erased it", x)
	}
	if x := b.file(row("2", "2026-07-01", 6*time.Minute)); x.Changed != 1 || b.life("2").Row.State != rule.OnTime || len(b.life("2").Versions) != 2 {
		t.Fatalf("%+v", x)
	}
	// What a person corrected stays, whatever comes later.
	fix := book.Fix{MessageID: "f1", AgencyID: "BAY", ContractID: "PALM", CallID: "2", Field: "arrived", Value: "2026-07-01 12:30:00", Proof: "Position record", By: "Pat"}
	b.must(b.Correct(ctx, fix))
	b.must(b.Correct(ctx, fix))
	b.file(row("2", "2026-07-01", 7*time.Minute))
	l := b.life("2")
	if l.Row.Took != "30:00" || !l.Row.Fixed || len(l.Fixes) != 1 || len(l.Versions) != 3 || l.Fixes[0].Was != "2026-07-01T17:06:00Z" {
		t.Fatalf("%+v", l)
	}
	for what, change := range map[string]func(x *book.Fix){"missing": func(x *book.Fix) { x.Proof = " " }, "bad_time": func(x *book.Fix) { x.Value = "2026-11-01 01:30:00" }, "bad_field": func(x *book.Fix) { x.Field = "call_id" }, "not_found": func(x *book.Fix) { x.CallID = "9" },
		"no_time": func(x *book.Fix) { x.CallID, x.Field, x.Value = "3", "received", "" }, "bad_value": func(x *book.Fix) { x.Field, x.Value = "category", "P9" }} {
		if what == "no_time" {
			b.file("3,2026-07-01 12:00:00,,,,,P1,,,")
		}
		x := fix
		x.MessageID = b.id()
		change(&x)
		if err := b.Correct(ctx, x); code(err) != what {
			t.Errorf("%s: %v", what, err)
		}
	}
	x := fix
	x.MessageID, x.Value = b.id(), "2026-08-01 12:00:00"
	if err := b.Correct(ctx, x); code(err) != "bad_time" {
		t.Error("a time that has not come yet:", err)
	}
	// A person who writes a time in the hour that comes twice has to say which one is meant.
	b.now = b.now.AddDate(0, 4, 0)
	x.MessageID, x.Value = b.id(), "2026-11-01 01:30:00"
	if err := b.Correct(ctx, x); code(err) != "bad_time" || !strings.Contains(err.Error(), "2026-11-01T01:30:00-06:00") {
		t.Error(err)
	}
	b.file("4,2026-07-01 12:00:00,2026-07-01 12:00:00,,2026-07-01 12:05:00,,P2,P1@2026-07-01 12:01:00,,")
	b.must(b.Correct(ctx, book.Fix{MessageID: b.id(), AgencyID: "BAY", ContractID: "PALM", CallID: "4", Field: "category", Value: "P3", Proof: "Notes", By: "Pat"}))
	if r := b.life("4").Row; r.Category != "P3" { // a person says what it was from the beginning
		t.Errorf("%+v", r)
	}
	x.MessageID, x.Field, x.Value = b.id(), "category", "P3"
	b.must(b.Correct(ctx, x))
	if r := b.life("2").Row; r.Category != "P3" || r.Limit != "19:59" {
		t.Errorf("%+v", r)
	}
}

func TestAskingTheCity(t *testing.T) {
	b := start(t)
	b.file(row("1", "2026-07-25", 12*time.Minute), row("2", "2026-07-25", 5*time.Minute))
	plea := book.Plea{MessageID: "p1", AgencyID: "BAY", ContractID: "PALM", CallID: "1", Cause: "Severe weather", Words: "Hail", By: "Pat"}
	for what, change := range map[string]func(x *book.Plea){"bad_cause": func(x *book.Plea) { x.Cause = "Traffic" }, "missing": func(x *book.Plea) { x.Words = "" }, "not_found": func(x *book.Plea) { x.CallID = "9" }, "bad_value": func(x *book.Plea) { x.Pause = "four" }} {
		x := plea
		change(&x)
		if _, err := b.Ask(ctx, x); code(err) != what {
			t.Errorf("%s: %v", what, err)
		}
	}
	id, err := b.Ask(ctx, plea)
	b.must(err)
	if again, err := b.Ask(ctx, plea); err != nil || again != id {
		t.Fatal(again, err)
	}
	m := b.month("2026-07")
	if m.Sum.Lines[0].Late != 1 || m.IfGranted == nil || m.IfGranted.Lines[0].Late != 0 || todo(m) != "waiting 1" {
		t.Fatalf("%+v %s", m.Sum.Lines[0], todo(m))
	}
	plea.MessageID = "p2"
	if _, err := b.Ask(ctx, plea); code(err) != "already_asked" {
		t.Fatal(err)
	}
	word := book.Word{AgencyID: "BAY", ContractID: "PALM", Granted: false, Who: "Rita", On: "2026-07-30", By: "Pat"}
	for what, change := range map[string]func(x *book.Word){"missing": func(x *book.Word) { x.Who = "" }, "bad_date": func(x *book.Word) { x.On = "2026-08-01" }} {
		x := word
		change(&x)
		if err := b.Answer(ctx, id, x); code(err) != what {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := b.Answer(ctx, "EX-NONE", word); code(err) != "not_found" {
		t.Fatal(err)
	}
	b.must(b.Answer(ctx, id, word))
	if b.life("1").Row.State != rule.Late {
		t.Fatal("a refused exemption helped")
	}
	word.Granted = true
	b.must(b.Answer(ctx, id, word))
	b.must(b.Answer(ctx, id, word))
	if m := b.month("2026-07"); m.Sum.Lines[0].LeftOut != 1 || m.IfGranted != nil || b.life("1").Row.State != rule.LeftOut {
		t.Fatalf("%+v", m.Sum.Lines[0])
	}
	var said int
	b.must(b.DB.QueryRow(ctx, `SELECT count(*) FROM answers`).Scan(&said))
	if said != 2 {
		t.Error("the same answer twice is there twice:", said)
	}
	word.Granted = false
	b.must(b.Answer(ctx, id, word))
	plea.MessageID, plea.Pause = "p3", "3:01"
	if id, err = b.Ask(ctx, plea); err != nil {
		t.Fatal(err)
	}
	word.Granted = true
	b.must(b.Answer(ctx, id, word))
	if r := b.life("1").Row; r.State != rule.OnTime || r.Took != "8:59" {
		t.Fatalf("%+v", r)
	}
}

func text(t *testing.T, pdf []byte) string {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext is not here (package poppler-utils)")
	}
	f := filepath.Join(t.TempDir(), "x.pdf")
	os.WriteFile(f, pdf, 0o600)
	out, err := exec.Command("pdftotext", "-layout", f, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

func TestReports(t *testing.T) {
	b := start(t)
	var rows []string
	for i := range 9 {
		rows = append(rows, row(fmt.Sprint("A", i), "2026-07-02", 5*time.Minute))
	}
	b.file(append(rows, row("=1+1", "2026-07-03", 16*time.Minute), row("L2", "2026-07-03", 10*time.Minute), "N,2026-07-04 12:00:00,2026-07-04 12:00:00,,,,P1,,,", "X,2026-07-04 12:00:00,2026-07-04 12:00:00,,,,P7,,,")...)
	if _, err := b.Close(ctx, "r1", "BAY", "PALM", "2026-07", "Pat", ""); code(err) != "too_early" {
		t.Fatal(err)
	}
	if m := b.month("2026-07"); todo(m) != "unclear N, no_line X" || m.Sum.NoLine != 1 {
		t.Fatal(todo(m))
	}
	b.now = time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)
	if m := b.month("2026-07"); todo(m) != "report, unclear N, no_line X" || m.Todo[0].By != "2026-08-20" || m.Todo[0].Late {
		t.Fatal(todo(m))
	}
	if _, err := b.Close(ctx, "r1", "BAY", "PALM", "2026-07", "Pat", ""); code(err) != "not_settled" {
		t.Fatal("a report was made while a call is in no line", err)
	}
	b.must(b.Correct(ctx, book.Fix{MessageID: "c", AgencyID: "BAY", ContractID: "PALM", CallID: "X", Field: "category", Value: "P2", Proof: "The call taker's notes", By: "Pat"}))
	// Eight people press at once.
	var wg sync.WaitGroup
	made := make([]error, 8)
	for i := range made {
		wg.Go(func() { _, made[i] = b.Close(ctx, fmt.Sprint("r", i), "BAY", "PALM", "2026-07", "Pat", "") })
	}
	wg.Wait()
	n := 0
	for _, err := range made {
		if err == nil {
			n++
		} else if code(err) != "nothing_changed" {
			t.Error(err)
		}
	}
	m := b.month("2026-07")
	if n != 1 || len(m.Reports) != 1 || todo(m) != "send, unclear N, unclear X" {
		t.Fatal(n, todo(m))
	}
	r := m.Reports[0]
	raw, name, err := b.File(ctx, "BAY", "PALM", r.ReportID, "pdf")
	b.must(err)
	for _, w := range []string{"July 2026", "City of Palm Bend", "Bayline EMS", "8:59", "75.00%", "Missed", "$2,000.00", "=1+1", "7:01, longer than ever allowed", "No arrival was recorded", "Made-up data"} {
		if s := text(t, raw); !strings.Contains(s, w) {
			t.Errorf("no %q in %s: %s", w, name, s)
		}
	}
	sheet, _, err := b.File(ctx, "BAY", "PALM", r.ReportID, "csv")
	if err != nil || !strings.Contains(string(sheet), "\n'=1+1,") || strings.Count(string(sheet), "\n") != 14 {
		t.Errorf("%v %s", err, sheet)
	}
	if _, _, err := b.File(ctx, "BAY", "GRAYSON", r.ReportID, "pdf"); code(err) != "not_found" {
		t.Error("another contract's report", err)
	}
	b.must(b.Sent(ctx, "BAY", "PALM", r.ReportID, "Pat", "By mail"))
	if m := b.month("2026-07"); m.Reports[0].SentAt == nil || todo(m) != "unclear N, unclear X" {
		t.Fatal(todo(m))
	}
	b.file(row("N", "2026-07-04", 5*time.Minute))
	if m := b.month("2026-07"); todo(m) != "changed, unclear X" {
		t.Fatal(todo(m))
	}
	if _, err := b.Close(ctx, "again", "BAY", "PALM", "2026-07", "Pat", ""); code(err) != "missing" {
		t.Fatal("a corrected report without a reason", err)
	}
	two, err := b.Close(ctx, "again", "BAY", "PALM", "2026-07", "Pat", "The arrival of call N was found")
	if err != nil || two.Number != 2 {
		t.Fatal(two, err)
	}
	if same, err := b.Close(ctx, "again", "BAY", "PALM", "2026-07", "Pat", "The arrival of call N was found"); err != nil || same.ReportID != two.ReportID {
		t.Fatal(same, err)
	}
	if first, _, _ := b.File(ctx, "BAY", "PALM", r.ReportID, "pdf"); !bytes.Equal(first, raw) {
		t.Error("the first report changed")
	}
	for _, s := range []string{`UPDATE versions SET by='x'`, `DELETE FROM fixes`, `UPDATE reports SET note='x'`, `DELETE FROM reports`, `DELETE FROM sent`, `UPDATE sent SET how='x'`} {
		if _, err := b.DB.Exec(ctx, s); err == nil {
			t.Error("possible:", s)
		}
	}
}

func TestManyCallsAtOnce(t *testing.T) {
	b := start(t)
	at := func(id, clock string, took int) string {
		x, _ := time.Parse(time.DateTime, "2026-07-30 "+clock)
		return strings.Join([]string{id, x.Format(time.DateTime), x.Format(time.DateTime), "", x.Add(time.Duration(took) * time.Minute).Format(time.DateTime), "", "P1", "", "", ""}, ",")
	}
	b.file(at("1", "10:00:00", 12), at("2", "10:10:00", 5), at("3", "10:20:00", 5), at("4", "10:30:00", 12), at("5", "14:00:00", 20))
	if m := b.month("2026-07"); todo(m) != "overload 4, review 5" || m.Todo[0].By != "2026-08-09" {
		t.Fatal(todo(m))
	}
	b.now = b.now.AddDate(0, 0, 10) // too late to ask
	if m := b.month("2026-07"); todo(m) != "report" {
		t.Fatal(todo(m))
	}
}

func TestOurOwnDispatch(t *testing.T) {
	b := start(t)
	c := b.Set.Agencies[0].Contracts
	c[0].Zones[0].Shape = [][2]float64{{30, -98}, {30, -97}, {31, -97}, {31, -98}}
	trips := `{"trip_id":"T1","agency_id":"AGY","priority":"emergency","origin_lat":30.5,"origin_lon":-97.5,"vehicle_name":"Medic 1","created_at":"2026-07-30T10:00:00.4-05:00","confirmed_at":"2026-07-30T10:01:00-05:00","enroute_at":"2026-07-30T10:01:30-05:00","on_scene_at":%s,"cancelled_at":null},
		{"trip_id":"T2","agency_id":"AGY","priority":"emergency","origin_lat":10,"origin_lon":-97.5,"created_at":"2026-07-30T10:00:00-05:00"},
		{"trip_id":"T3","agency_id":"AGY","priority":"scheduled","origin_lat":30.5,"origin_lon":-97.5,"created_at":"2026-07-30T10:00:00-05:00"},
		{"trip_id":"T4","agency_id":"OTHER","priority":"emergency","origin_lat":30.5,"origin_lon":-97.5,"created_at":"2026-07-30T10:00:00-05:00"}`
	arrived, down, key := "null", false, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, key, _ = r.BasicAuth()
		if down || r.URL.Path != "/api/agencies/AGY/billing" || r.URL.Query().Get("to") != "2026-08-01" {
			http.Error(w, "{}", 500)
			return
		}
		fmt.Fprintf(w, `{"agency_id":"AGY","trips":[`+trips+`]}`, arrived)
	}))
	defer srv.Close()
	b.Set.Dispatch, b.Set.DispatchKey, b.Set.Agencies[0].DispatchID = srv.URL, "a key of enough letters!", "AGY"
	b.now = time.Date(2026, 7, 30, 15, 5, 0, 0, time.UTC).AddDate(0, 0, 1)
	b.must(b.Read(ctx, 40))
	if m := b.month("2026-07"); m.Sum.Lines[0].Calls != 1 || b.life("T1").Row.State != rule.Unclear || b.Link("BAY").Outside != 1 || key == "" {
		t.Fatalf("%+v %+v", m.Sum.Lines[0], b.Link("BAY"))
	}
	arrived = `"2026-07-30T10:08:59.8-05:00"`
	b.must(b.Read(ctx, 40))
	b.must(b.Read(ctx, 40))
	if l := b.life("T1"); l.Row.State != rule.OnTime || l.Row.Took != "8:59" || l.Row.Unit != "Medic 1" || len(l.Versions) != 2 {
		t.Fatalf("%+v", l)
	}
	down = true
	if err := b.Read(ctx, 40); err == nil || b.Link("BAY").Trouble == "" || b.Link("BAY").ReadAt == nil {
		t.Fatal("trouble is not shown", err)
	}
}

func TestWhoMayDoWhat(t *testing.T) {
	b := start(t)
	pub, key, _ := ed25519.GenerateKey(nil)
	f := filepath.Join(t.TempDir(), "public.txt")
	os.WriteFile(f, []byte("k "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600)
	t.Setenv("LM_ACCESS_KEYS", f)
	t.Setenv("LM_RESPONSE_KEY", "program-key-of-24-letters")
	b.Door = door.FromEnv("response", "LM_RESPONSE_KEY")
	h := b.Handler()
	ask := func(method, path, body string, may ...string) int {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if strings.HasPrefix(path, "/v1/calls?") && method == "POST" {
			r.Header.Set("X-File-Name", "x.csv")
		}
		if len(may) == 1 && may[0] == "program" {
			r.SetBasicAuth("ops", "program-key-of-24-letters")
		} else if may != nil {
			p := pass.Pass{Part: "response", UserID: "u", Name: "Maya", May: map[string][]string{"BAY": may}, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}
			r.Header.Set(pass.Header, pass.Sign(p, "k", key))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	at := "?agency_id=BAY&contract_id=PALM"
	file := head + row("1", "2026-07-25", 12*time.Minute)
	plea := `{"message_id":"1","agency_id":"BAY","contract_id":"PALM","call_id":"1","cause":"Severe weather","words":"Hail","by":"Somebody else"}`
	for _, x := range []struct {
		what         string
		got, allowed int
	}{
		{"nobody", ask("GET", "/v1/period"+at, ""), 401},
		{"wrong work", ask("GET", "/v1/period"+at, "", "bills.look"), 403},
		{"looking", ask("GET", "/v1/period"+at, "", "dispatch.look"), 200},
		{"a program looks", ask("GET", "/v1/period"+at, "", "program"), 200},
		{"another agency", ask("GET", "/v1/period?agency_id=CFA&contract_id=PALM", "", "dispatch.look"), 403},
		{"a file by one who may look", ask("POST", "/v1/calls"+at, file, "dispatch.look"), 403},
		{"a file", ask("POST", "/v1/calls"+at, file, "dispatch.work"), 200},
		{"asking by one who may look", ask("POST", "/v1/exemptions", plea, "dispatch.look"), 403},
		{"asking by a program", ask("POST", "/v1/exemptions", plea, "program"), 403},
		{"asking", ask("POST", "/v1/exemptions", plea, "dispatch.work"), 200},
		{"health", ask("GET", "/healthz", ""), 200},
		{"unknown field", ask("POST", "/v1/exemptions", `{"agency_id":"BAY","x":1}`, "dispatch.work"), 400},
		{"zero byte", ask("GET", "/v1/calls/a%00b"+at, "", "dispatch.look"), 400},
	} {
		if x.got != x.allowed {
			t.Errorf("%s: %d, want %d", x.what, x.got, x.allowed)
		}
	}
	if l := b.life("1"); l.Row.Asked[0].AskedBy != "Maya" {
		t.Error("who asked is", l.Row.Asked[0].AskedBy)
	}
	r := httptest.NewRequest("GET", "http://evil.example/v1/contracts", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Error("another name for this computer", w.Code)
	}
}

func TestSetup(t *testing.T) {
	good := prove.Setup()
	for what, s := range map[string]string{"must be true": strings.Replace(good, "true", "false", 1), "not on this computer": strings.Replace(good, `"dispatch_url": ""`, `"dispatch_url": "https://example.com"`, 1), "twice": strings.Replace(good, `"GRAYSON"`, `"PALM"`, 1), "unknown field": strings.Replace(good, `"period"`, `"perod"`, 1)} {
		if _, err := book.Parse([]byte(s)); err == nil || !strings.Contains(err.Error(), what) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// A short piece of the proof, so that every change is held against it.
func TestTheProof(t *testing.T) {
	for seed := range uint64(2) {
		out, err := prove.Run(ctx, scratch(t), prove.Plan{Seed: seed + 10, Days: 70}, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Wrong) > 0 || out.Compared < 10000 || out.Events["crashes"] == 0 {
			t.Fatalf("%d compared, %d crashes, wrong: %v", out.Compared, out.Events["crashes"], out.Wrong[:min(5, len(out.Wrong))])
		}
	}
}
