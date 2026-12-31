package book_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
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

	"loadedmile/charting/chart"
	"loadedmile/charting/sample"
	"loadedmile/drugs/book"
	"loadedmile/drugs/door"
	"loadedmile/drugs/pass"
	"loadedmile/drugs/prove"
)

// scratch makes an empty database on the server in TEST_DATABASE_URL and drops it afterwards.
// A user who may not make databases gets the one named there, but only if no drug log lives in it.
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
	cfg.ConnConfig.RuntimeParams["search_path"] = "drugs"
	name := fmt.Sprintf("drugs_test_%d", time.Now().UnixNano())
	undo := "DROP DATABASE " + name + " WITH (FORCE)"
	var no *pgconn.PgError
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err == nil {
		cfg.ConnConfig.Database = name
	} else if errors.As(err, &no) && no.Code == "42501" {
		var there bool
		if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname='drugs')").Scan(&there); err != nil || there {
			t.Fatalf("this user may not make databases, and the one it has already holds drugs (%v)", err)
		}
		undo = "DROP SCHEMA IF EXISTS drugs CASCADE"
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

const setup = `{"made_up_data": true, "agencies": [{"agency_id": "AG1", "name": "Bayou Sample EMS",
	"places": [{"place_id": "SAFE", "name": "Main safe", "kind": "registered", "address": "100 Sample Street", "dea_number": "MB1234563", "registration_until": "2028-01-01"},
		{"place_id": "ST2", "name": "Station 2", "kind": "station", "base": "SAFE", "address": "200 Sample Street", "dea_told_on": "2026-05-15"},
		{"place_id": "M1", "name": "Medic 1", "kind": "vehicle", "base": "SAFE"}, {"place_id": "M2", "name": "Medic 2", "kind": "vehicle", "base": "ST2"}],
	"people": [{"person_id": "BOSS", "access_user_id": "u-boss", "name": "Maya Salinas", "title": "Drug officer", "may_give": true}, {"person_id": "P1", "access_user_id": "u-p1", "name": "Jude Okafor", "title": "Paramedic", "may_give": true},
		{"person_id": "E1", "name": "Bo Placeholder", "title": "EMT"}, {"person_id": "OLD", "name": "Al Gone", "title": "Paramedic", "may_give": true, "until": "2026-05-31"}],
	"items": [{"item_id": "FENT", "name": "Fentanyl citrate", "form": "50 mcg/mL, 2 mL vial", "schedule": "II", "holds": "100", "unit": "mcg", "rxnorm": "4337"},
		{"item_id": "MIDA", "name": "Midazolam", "form": "5 mg/mL, 2 mL vial", "schedule": "IV", "holds": "10", "unit": "mg", "rxnorm": "6960"}],
	"standing_orders": [{"item_id": "FENT", "by": "Dr. Ines Sample", "from": "2026-06-01", "until": "2026-12-31"}]}]}`

func start(t *testing.T) *bench {
	set, err := book.Parse([]byte(setup))
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{t: t, now: time.Date(2026, 6, 10, 17, 0, 0, 0, time.UTC)}
	b.Book = &book.Book{DB: scratch(t), Set: set, Now: func() time.Time { return b.now }}
	return b
}

func (b *bench) must(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
}

var out = &book.Outside{Kind: "supplier", Name: "Sample Supply", Address: "1 Sample Way", DEA: "RS1234563", Person: "Pat Sample, driver"}

// rec is a record of some hours after noon UTC on June 10. ids are containers, with an amount after a colon.
func (b *bench) rec(kind string, hours float64, place string, ids ...string) book.Record {
	b.n++
	r := book.Record{MessageID: fmt.Sprintf("m%d", b.n), AgencyID: "AG1", Type: kind, At: time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC).Add(time.Duration(hours * float64(time.Hour))), By: "P1", Place: place}
	for _, id := range ids {
		id, n, _ := strings.Cut(id, ":")
		v := book.Vial{VialID: id, Amount: n}
		if kind == "receive" {
			v.ItemID, v.Lot, v.Expires, v.Amount = "FENT", "L1", "2026-06-30", ""
			if strings.HasPrefix(id, "D") {
				v.ItemID = "MIDA"
			}
		}
		r.Vials = append(r.Vials, v)
	}
	switch kind {
	case "receive", "send":
		r.Outside = out
	case "waste":
		r.Witness, r.Manner = "Sam Sample, RN", "down the drain"
	case "give":
		r.Trip = "T1"
	case "finding":
		r.Finding, r.Reason, r.By = "loss", "looked everywhere", "BOSS"
	}
	return r
}

func (b *bench) take(r book.Record) *book.Answer {
	b.t.Helper()
	a, err := b.Take(context.Background(), r)
	b.must(err)
	return a
}

func (b *bench) kinds() string {
	b.t.Helper()
	rows, err := b.DB.Query(context.Background(), `SELECT kind FROM questions WHERE closed_at IS NULL ORDER BY kind`)
	b.must(err)
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	b.must(err)
	return strings.Join(out, " ")
}

func (b *bench) want(kinds string) {
	b.t.Helper()
	if got := b.kinds(); got != kinds {
		b.t.Fatalf("open: %q, want %q", got, kinds)
	}
}

func (b *bench) is(id, status, place string) {
	b.t.Helper()
	l, err := b.Life(context.Background(), "AG1", id)
	b.must(err)
	if l.Status != status || l.Place != place {
		b.t.Fatalf("%s is %s in %s, want %s in %s", id, l.Status, l.Place, status, place)
	}
}

func (b *bench) work() { b.t.Helper(); b.must(b.Work(context.Background())) }

func refusedAs(t *testing.T, err error, code string) {
	t.Helper()
	var n *book.No
	if !errors.As(err, &n) || n.Code != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}

func move(r book.Record, to string) book.Record { r.To = to; return r }

func TestOneRecordCountsOnce(t *testing.T) {
	b, ctx := start(t), context.Background()
	r := b.rec("receive", 0, "SAFE", "V1", "V2")
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := b.Take(ctx, r); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	b.want("")
	r.Vials[0].Lot = "L2"
	_, err := b.Take(ctx, r)
	refusedAs(t, err, "other_record")
	st, err := b.Stock(ctx, "AG1")
	b.must(err)
	if len(st) != 1 || st[0].Closed != 2 {
		t.Fatalf("%+v", st)
	}
}

func TestALateRecordExplainsIt(t *testing.T) {
	b := start(t)
	b.take(b.rec("receive", 0, "SAFE", "V1", "V2"))
	b.take(move(b.rec("move", 1, "SAFE", "V1", "V2"), "M1"))
	if a := b.take(b.rec("count", 4, "M1", "v1 ")); len(a.Questions) != 1 || a.Questions[0].VialID != "V2" || a.Questions[0].DueOn != "2026-06-11" {
		t.Fatalf("%+v", a.Questions)
	}
	b.is("V2", "missing", "M1")
	b.take(b.rec("waste", 3.5, "M1", "V2:25")) // the phone had no signal, and the second record comes first
	b.is("V2", "missing", "M1")
	b.take(b.rec("give", 3, "M1", "V2:75"))
	b.is("V2", "used", "M1")
	b.want("")
}

func TestTheDEAIsClosedOnSaturday(t *testing.T) {
	b := start(t)
	b.now = time.Date(2026, 6, 13, 0, 0, 0, 0, time.UTC)
	b.take(b.rec("receive", 0, "SAFE", "V1"))
	if a := b.take(b.rec("count", 58, "SAFE")); len(a.Questions) != 1 || a.Questions[0].DueOn != "2026-06-15" { // Friday
		t.Fatalf("%+v", a.Questions)
	}
}

func TestAWrongRecordIsTakenOut(t *testing.T) {
	b, ctx := start(t), context.Background()
	b.take(b.rec("receive", 0, "SAFE", "V1", "V2"))
	bad := b.rec("give", 1, "SAFE", "V1:100") // it was V2
	b.take(bad)
	b.take(b.rec("count", 2, "SAFE", "V1"))
	b.want("after_end missing")
	v := b.rec("void", 3, "")
	v.Vials, v.Of, v.Reason, v.By = nil, bad.MessageID, "I read the wrong label", "BOSS"
	b.take(v)
	b.want("missing")
	b.take(b.rec("give", 1, "SAFE", "V2:100"))
	b.want("")
	b.is("V1", "stock", "SAFE")
	again := b.rec("void", 3, "")
	again.Of, again.Reason = bad.MessageID, "once more"
	_, err := b.Take(ctx, again)
	refusedAs(t, err, "already_void")
	again.Of = v.MessageID
	_, err = b.Take(ctx, again)
	refusedAs(t, err, "already_void")
	again.Of = "nothing"
	_, err = b.Take(ctx, again)
	refusedAs(t, err, "not_found")
	rec, err := b.Records(ctx, "AG1", "SAFE", "2026-06-01", "2026-06-30")
	b.must(err)
	if len(rec.Tables[0].Rows) != 1 || rec.Tables[0].Rows[0][3] != "V2" || len(rec.Tables[5].Rows) != 1 || rec.Tables[5].Rows[0][4] != "I read the wrong label" {
		t.Fatalf("%+v", rec.Tables)
	}
}

func TestACountTakenOutFindsNothingMissing(t *testing.T) {
	b := start(t)
	b.take(b.rec("receive", 0, "SAFE", "V1", "V2", "V3"))
	c := b.rec("count", 1, "SAFE", "V1")
	b.take(c)
	b.want("missing missing")
	v := b.rec("void", 2, "")
	v.Of, v.Reason = c.MessageID, "I counted only one shelf"
	b.take(v)
	b.want("")
	b.is("V3", "stock", "SAFE")
}

func TestWhoMayGiveAndOnWhoseOrder(t *testing.T) {
	b := start(t)
	b.take(b.rec("receive", 0, "SAFE", "V1", "V2", "V3", "D1"))
	r := b.rec("give", 1, "SAFE", "V1:50")
	r.By = "E1"
	b.take(r)
	b.want("may_not_give")
	r = b.rec("give", 1.1, "SAFE", "V1:50") // the second dose is the same question
	r.By = "E1"
	b.take(r)
	b.want("may_not_give")
	r = b.rec("give", 1, "SAFE", "V2:100")
	r.By = "OLD"
	b.take(r)
	b.want("may_not_give may_not_give")
	d := b.rec("give", 1, "SAFE", "D1:5")
	b.take(d) // no standing order for midazolam
	b.want("may_not_give may_not_give no_order")
	d = b.rec("give", 1.1, "SAFE", "D1:5")
	d.Verbal = "Dr. Lee Muestra"
	b.take(d)
	b.want("may_not_give may_not_give no_order")
}

func TestAStandingOrderHasDays(t *testing.T) {
	b := start(t)
	b.now = time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	r := b.rec("receive", 0, "SAFE", "V1", "V2")
	for i := range r.Vials {
		r.Vials[i].Expires = "2027-12-31"
	}
	b.take(r)
	g := b.rec("give", 0, "SAFE", "V1:100")
	g.At = time.Date(2027, 1, 1, 5, 59, 0, 0, time.UTC) // still December 31 in Texas
	b.take(g)
	b.want("")
	g = b.rec("give", 0, "SAFE", "V2:100")
	g.At = time.Date(2027, 1, 1, 6, 0, 0, 0, time.UTC)
	b.take(g)
	b.want("no_order")
}

func TestStationsAndHospitals(t *testing.T) {
	b := start(t)
	b.take(b.rec("receive", 0, "SAFE", "V1", "V2", "V3"))
	b.take(move(b.rec("move", 1, "SAFE", "V1"), "M2")) // parked at a station the DEA has known for 26 days
	b.want("station_too_early")
	b.take(move(b.rec("move", 1, "SAFE", "V2"), "M1"))
	b.want("station_too_early")
	b.now = time.Date(2026, 6, 14, 12, 0, 0, 0, time.UTC)
	b.take(move(b.rec("move", 96, "SAFE", "V2x"), "ST2")) // June 14 is day 30
	b.want("never_received station_too_early")
	b.now = time.Date(2026, 6, 20, 13, 0, 0, 0, time.UTC)
	r := b.rec("receive", 24*7, "M2", "H1") // from a hospital, and we hear of it after 73 hours
	r.Outside = &book.Outside{Kind: "hospital", Name: "Sample Hospital", Address: "x", DEA: "RS1234563"}
	b.take(r)
	b.want("never_received station_too_early told_late")
	r = b.rec("receive", 24*7+1, "M2", "H2")
	r.Outside = &book.Outside{Kind: "hospital", Name: "Sample Hospital", Address: "x", DEA: "RS1234563"}
	b.take(r)
	b.want("never_received station_too_early told_late")
}

func TestWhatANoteCannotSettle(t *testing.T) {
	b, ctx := start(t), context.Background()
	b.take(b.rec("receive", 0, "SAFE", "V1", "V2"))
	b.take(b.rec("count", 1, "SAFE", "V2"))
	w := b.rec("waste", 2, "SAFE", "V2:100")
	w.Witness = ""
	b.take(w)
	ids := map[string]int64{}
	rows, err := b.DB.Query(ctx, `SELECT kind, question_id FROM questions WHERE closed_at IS NULL`)
	b.must(err)
	for rows.Next() {
		var k string
		var id int64
		b.must(rows.Scan(&k, &id))
		ids[k] = id
	}
	refusedAs(t, b.Close(ctx, "AG1", ids["missing"], "Maya", "it will turn up"), "needs_a_record")
	refusedAs(t, b.Close(ctx, "AG1", ids["no_witness"], "Maya", " "), "missing")
	b.must(b.Close(ctx, "AG1", ids["no_witness"], "Maya", "Talked to him. The camera shows it."))
	b.want("missing")
	b.take(b.rec("count", 0.5, "SAFE", "V1", "V2")) // the story of both is told again, and the closed question stays closed
	b.want("missing")
	b.take(b.rec("finding", 4, "", "V1"))
	b.want("")
	b.is("V1", "lost", "SAFE")
	b.take(b.rec("count", 4.5, "SAFE", "V1"))
	b.want("found_again")
}

func TestWhatTimeBrings(t *testing.T) {
	b, ctx := start(t), context.Background()
	b.take(b.rec("receive", 0, "SAFE", "V1", "V2"))
	b.take(b.rec("give", 1, "SAFE", "V2:40"))
	b.work()
	b.want("expires_soon inventory")
	b.now = time.Date(2026, 6, 11, 11, 30, 0, 0, time.UTC)
	b.work()
	b.want("expires_soon inventory left_over")
	b.now = time.Date(2026, 6, 11, 12, 30, 0, 0, time.UTC) // nobody has seen V1 for more than 24 hours
	b.work()
	b.want("expires_soon inventory left_over not_counted")
	_, err := b.TakeInventory(ctx, "AG1", "2026-06-11", "closing", "Maya")
	refusedAs(t, err, "not_counted")
	b.now = time.Date(2026, 6, 11, 13, 30, 0, 0, time.UTC)
	b.take(b.rec("count", 25, "SAFE", "V1", "V2"))
	b.take(b.rec("waste", 25.2, "SAFE", "V2:60")) // after the count, so the inventory still has it
	inv, err := b.TakeInventory(ctx, "AG1", "2026-06-11", "closing", "Maya")
	b.must(err)
	if len(inv.Lines) != 1 || inv.Lines[0].Closed != 1 || inv.Lines[0].Open != 1 || inv.Lines[0].OpenLeft != "60 mcg" || inv.Lines[0].Registered != "SAFE" {
		t.Fatalf("%+v", inv.Lines)
	}
	_, err = b.TakeInventory(ctx, "AG1", "2026-06-11", "opening", "Maya")
	refusedAs(t, err, "already_there")
	raw, err := inv.PDF(&b.Set.Agencies[0])
	b.must(err)
	if !bytes.HasPrefix(raw, []byte("%PDF")) {
		t.Fatal("no PDF")
	}
	b.work()
	b.want("expires_soon")
	b.now = time.Date(2028, 5, 12, 12, 0, 0, 0, time.UTC) // 30 days before two years are over
	b.work()
	b.want("expired inventory not_counted registration")
}

func TestRecordsNobodyCouldMean(t *testing.T) {
	b, ctx := start(t), context.Background()
	for name, change := range map[string]func(*book.Record){
		"no number":     func(r *book.Record) { r.MessageID = "" },
		"no time":       func(r *book.Record) { r.At = time.Time{} },
		"tomorrow":      func(r *book.Record) { r.At = b.now.Add(11 * time.Minute) },
		"a stranger":    func(r *book.Record) { r.By = "X" },
		"no such place": func(r *book.Record) { r.Place = "X" },
		"no containers": func(r *book.Record) { r.Vials = nil },
		"one twice": func(r *book.Record) {
			r.Vials = append(r.Vials, book.Vial{VialID: "v1", ItemID: "FENT", Expires: "2027-01-01"})
		},
		"a strange number": func(r *book.Record) { r.Vials[0].VialID = "V 1" },
		"no such drug":     func(r *book.Record) { r.Vials[0].ItemID = "X" },
		"no last day":      func(r *book.Record) { r.Vials[0].Expires = "" },
		"no supplier":      func(r *book.Record) { r.Outside = nil },
		"a wrong DEA number": func(r *book.Record) {
			r.Outside = &book.Outside{Kind: "supplier", Name: "n", Address: "a", DEA: "RS1234564"}
		},
		"an unknown type": func(r *book.Record) { r.Type = "eat" },
		"no amount":       func(r *book.Record) { r.Type = "give" },
		"no manner":       func(r *book.Record) { r.Type = "waste"; r.Vials[0].Amount = "5" },
		"to the same place": func(r *book.Record) {
			r.Type, r.To = "move", "SAFE"
		},
		"nobody took it": func(r *book.Record) {
			r.Type, r.Outside = "send", &book.Outside{Kind: "destroyer", Name: "n", Address: "a", DEA: "RS1234563"}
		},
		"no finding":        func(r *book.Record) { r.Type = "finding"; r.Reason = "x" },
		"a void of nothing": func(r *book.Record) { r.Type = "void"; r.Reason = "x" },
		"another agency":    func(r *book.Record) { r.AgencyID = "AG9" },
	} {
		r := b.rec("receive", 0, "SAFE", "V1")
		change(&r)
		var n *book.No
		if _, err := b.Take(ctx, r); !errors.As(err, &n) {
			t.Errorf("%s: %v", name, err)
		}
	}
	var rows int
	b.must(b.DB.QueryRow(ctx, `SELECT count(*) FROM events`).Scan(&rows))
	if rows != 0 {
		t.Fatal(rows)
	}
}

func TestDEANumbers(t *testing.T) {
	for s, want := range map[string]bool{"AB1234563": true, "ab1234563": true, "A91234563": true, "AB1234562": false, "AB123456": false, "1B1234563": false, "AB12E4563": false, "": false} {
		if book.DEANumber(s) != want {
			t.Error(s)
		}
	}
}

// A real chart, made by the charting part's own code, is held against the log.
func TestARealChart(t *testing.T) {
	b := start(t)
	b.take(b.rec("receive", 0, "SAFE", "V1", "V2", "D1"))
	b.take(b.rec("give", 1, "SAFE", "V1:75"))
	b.take(b.rec("waste", 1.2, "SAFE", "V1:25"))
	seq, meds, signs := int64(0), map[string]any{}, 0
	charts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST":
			signs++
			json.NewEncoder(w).Encode(map[string]string{"token": fmt.Sprint("t", signs)})
		case signs == 1 && seq > 1 || r.Header.Get("Authorization") != fmt.Sprint("Bearer t", signs): // the first sign-in runs out
			w.WriteHeader(401)
		case strings.HasSuffix(r.URL.Path, "/trips"):
			list := []any{}
			if r.URL.Query().Get("after_seq") != fmt.Sprint(seq) && seq > 0 {
				list = append(list, map[string]any{"trip_id": "T1", "service_date": "2026-06-10", "last_seq": seq})
			}
			json.NewEncoder(w).Encode(map[string]any{"trips": list})
		default:
			e := chart.Event{EventID: fmt.Sprintf("%08d-0000-4000-8000-000000000000", seq), AgencyID: "AG1", TripID: "T1", UserID: "P1", DeviceID: "d", Kind: "edit", MadeAt: "2026-06-10T10:00:00-05:00"}
			for k, v := range meds {
				if n, ok := v.(int); ok {
					v = float64(n)
				}
				e.Changes = append(e.Changes, chart.Change{Path: k, Value: v})
			}
			json.NewEncoder(w).Encode(chart.Fold(sample.Records([]chart.Event{e}), b.now).Document())
		}
	}))
	defer charts.Close()
	b.Set.Charting = charts.URL
	say := func(want string, set map[string]any) {
		t.Helper()
		seq++
		meds = set
		b.work()
		if got := strings.TrimSpace(strings.NewReplacer("expires_soon", "", "inventory", "").Replace(b.kinds())); got != want {
			t.Fatalf("open %q, want %q", got, want)
		}
	}
	med := func(id, code string, dose float64, unit, by string) map[string]any {
		return map[string]any{"medications/" + id + "/medication": code, "medications/" + id + "/dose": dose, "medications/" + id + "/dose_unit": unit, "medications/" + id + "/by": by}
	}
	both := func(a, b map[string]any) map[string]any {
		for k, v := range b {
			a[k] = v
		}
		return a
	}
	say("log_only", med("aaaa01", "1191", 324, "3706021", "P1"))
	say("", med("aaaa01", "4337", 75, "3706015", "P1"))
	say("", med("aaaa01", "4337", 0.075, "3706021", "P1"))
	say("", both(med("aaaa01", "4337", 50, "3706015", "P1"), med("aaaa02", "4337", 25, "3706015", "P1")))
	say("differs", med("aaaa01", "4337", 100, "3706015", "P1"))
	say("chart_unclear", med("aaaa01", "4337", 1, "3706047", "P1"))
	say("other_person", med("aaaa01", "4337", 75, "3706015", "BOSS"))
	say("chart_only", both(med("aaaa01", "4337", 75, "3706015", "P1"), med("aaaa02", "6960", 5, "3706021", "P1")))
	before := med("aaaa02", "6960", 5, "3706021", "")
	before["medications/aaaa02/before_arrival"] = "9923003"
	say("", both(med("aaaa01", "4337", 75, "3706015", "P1"), before)) // given by others before the crew came

	b.take(b.rec("give", 1, "SAFE", "V9:20")) // nobody wrote down what V9 is
	if k := b.kinds(); strings.Contains(k, "differs") || !strings.Contains(k, "never_received") {
		t.Fatal(k)
	}
	b.take(b.rec("receive", 0.5, "SAFE", "V9")) // fentanyl, so the log says 95 now and the chart 75
	if k := b.kinds(); !strings.Contains(k, "differs") || strings.Contains(k, "never_received") {
		t.Fatal(k)
	}

	g := b.rec("give", 2, "SAFE", "V2:100") // a trip number that no chart has
	g.Trip = "T7"
	b.take(g)
	b.now = b.now.Add(75 * time.Hour)
	b.work()
	if !strings.Contains(b.kinds(), "no_chart") {
		t.Fatal(b.kinds())
	}
}

func TestTheInspectorsLists(t *testing.T) {
	b, ctx := start(t), context.Background()
	b.take(b.rec("receive", 0, "SAFE", "V1", "V2", "D1"))
	m := move(b.rec("move", 1, "SAFE", "V1", "D1"), "M1")
	m.HandedTo = "E1"
	b.take(m)
	g := b.rec("give", 2, "M1", "V1:62.5")
	g.Verbal = "Dr. Lee Muestra"
	b.take(g)
	b.take(b.rec("waste", 3, "M1", "V1:37.5"))
	s := b.rec("send", 4, "SAFE", "V2")
	s.Manner, s.Reason = "to be burned", "expired"
	b.take(s)
	rec, err := b.Records(ctx, "AG1", "SAFE", "2026-06-10", "2026-06-10")
	b.must(err)
	text := func(i int) string {
		var rows []string
		for _, r := range rec.Tables[i].Rows {
			rows = append(rows, strings.Join(r, "|"))
		}
		return strings.Join(rows, "\n")
	}
	for i, want := range []string{
		"2026-06-10|Fentanyl citrate|50 mcg/mL, 2 mL vial|V1|T1|62.5 mcg||Jude Okafor|verbal, Dr. Lee Muestra||\n2026-06-10|Fentanyl citrate|50 mcg/mL, 2 mL vial|V1|||37.5 mcg|Jude Okafor||down the drain|Sam Sample, RN",
		"2026-06-10|Fentanyl citrate|50 mcg/mL, 2 mL vial|100 mcg|2|Sample Supply (supplier)|1 Sample Way|RS1234563|Jude Okafor, Paramedic|Main safe\n2026-06-10|Midazolam|5 mg/mL, 2 mL vial|10 mg|1|Sample Supply (supplier)|1 Sample Way|RS1234563|Jude Okafor, Paramedic|Main safe",
		"2026-06-10|Fentanyl citrate|50 mcg/mL, 2 mL vial|100 mcg|1|Main safe|Medic 1|100 Sample Street|Bo Placeholder, EMT\n2026-06-10|Midazolam|5 mg/mL, 2 mL vial|10 mg|1|Main safe|Medic 1|100 Sample Street|Bo Placeholder, EMT",
		"2026-06-10|Fentanyl citrate|50 mcg/mL, 2 mL vial|100 mcg|1|Sample Supply (supplier)|1 Sample Way|RS1234563|Pat Sample, driver|Jude Okafor, Paramedic|to be burned",
	} {
		if text(i) != want {
			t.Errorf("%s:\n%s\nwant\n%s", rec.Tables[i].Title, text(i), want)
		}
	}
	if raw, err := rec.PDF(b.now); err != nil || !bytes.HasPrefix(raw, []byte("%PDF")) {
		t.Fatal(err)
	}
	for _, d := range []string{"2026-06-09", "2026-06-11"} {
		if rec, _ = b.Records(ctx, "AG1", "SAFE", d, d); len(rec.Tables[0].Rows) != 0 {
			t.Fatal("another day's records")
		}
	}
	hands, err := b.Hands(ctx, "AG1", "2026-06-01", "2026-06-30")
	b.must(err)
	if len(hands) != 1 || hands[0].Opened != 1 || hands[0].GivenPart != 63 && hands[0].GivenPart != 62 {
		t.Fatalf("%+v", hands)
	}
}

func TestTheLogIsNeverChanged(t *testing.T) {
	b, ctx := start(t), context.Background()
	b.take(b.rec("receive", 0, "SAFE", "V1"))
	for _, sql := range []string{"UPDATE events SET person_id='x'", "DELETE FROM event_vials", "UPDATE event_vials SET amount=1", "DELETE FROM events"} {
		if _, err := b.DB.Exec(ctx, sql); err == nil {
			t.Errorf("%s went through", sql)
		}
	}
}

func TestSetupsThatAreRefused(t *testing.T) {
	for name, swap := range map[string][2]string{
		"real data":            {`"made_up_data": true`, `"made_up_data": false`},
		"an unknown word":      {`"made_up_data": true`, `"made_up_data": true, "x": 1`},
		"an outside charting":  {`"made_up_data": true`, `"made_up_data": true, "charting_url": "https://example.com"`},
		"a wrong DEA number":   {"MB1234563", "MB1234560"},
		"a base that is none":  {`"kind": "vehicle", "base": "ST2"`, `"kind": "vehicle", "base": "M1"`},
		"a person twice":       {`"person_id": "E1"`, `"person_id": "p1"`},
		"nobody's title":       {`"title": "EMT"`, `"title": ""`},
		"an empty vial":        {`"holds": "100"`, `"holds": "0"`},
		"a strange unit":       {`"unit": "mcg"`, `"unit": "mL"`},
		"schedule I":           {`"schedule": "II"`, `"schedule": "I"`},
		"an order for nothing": {`"standing_orders": [{"item_id": "FENT"`, `"standing_orders": [{"item_id": "X"`},
		"a day that is none":   {`"until": "2026-05-31"`, `"until": "2026-05-32"`},
	} {
		if _, err := book.Parse([]byte(strings.Replace(setup, swap[0], swap[1], 1))); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
}

func TestBehindTheSignIn(t *testing.T) {
	b := start(t)
	b.take(b.rec("receive", 0, "SAFE", "V1", "V2"))
	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	b.must(os.WriteFile(file, []byte("k "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600))
	const program = "a-long-enough-key-for-programs"
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_DRUGS_KEY", program)
	b.Door = door.FromEnv("drugs", "LM_DRUGS_KEY")
	s := httptest.NewServer(b.Handler())
	defer s.Close()
	call := func(user string, may []string, method, path, body string) int {
		req, _ := http.NewRequest(method, s.URL+path, strings.NewReader(body))
		if user == "program" {
			req.SetBasicAuth("app", program)
		} else if user != "" {
			req.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "drugs", UserID: user, Name: "N", May: map[string][]string{"AG1": may}, Method: method, Path: req.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}, "k", key))
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		b.must(err)
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	look, work, boss := []string{"trips.look"}, []string{"trips.look", "trips.work"}, []string{"trips.look", "people.manage"}
	send := func(r book.Record) string { raw, _ := json.Marshal(r); return string(raw) }
	void := b.rec("void", 1, "")
	void.Of, void.Reason = "m1", "x"
	hospital := b.rec("receive", 1, "M1", "H1")
	hospital.Outside = &book.Outside{Kind: "hospital", Name: "h", Address: "a", DEA: "RS1234563"}
	for i, x := range []struct {
		user         string
		may          []string
		method, path string
		body         string
		want         int
	}{
		{"", nil, "GET", "/v1/stock?agency_id=AG1", "", 401}, {"", nil, "GET", "/healthz", "", 200},
		{"u-p1", look, "GET", "/v1/stock?agency_id=AG1", "", 200}, {"u-p1", look, "GET", "/v1/stock", "", 403}, {"u-p1", []string{"bills.look"}, "GET", "/v1/stock?agency_id=AG1", "", 403},
		{"u-p1", look, "POST", "/v1/records", send(b.rec("count", 1, "SAFE", "V1", "V2")), 403}, {"u-p1", work, "POST", "/v1/records", send(b.rec("count", 1, "SAFE", "V1", "V2")), 200},
		{"u-x", work, "POST", "/v1/records", send(b.rec("count", 1, "SAFE", "V1", "V2")), 403},
		{"u-p1", work, "POST", "/v1/records", send(void), 403}, {"u-p1", work, "POST", "/v1/records", send(b.rec("receive", 1, "SAFE", "Z1")), 403}, {"u-p1", work, "POST", "/v1/records", send(hospital), 200},
		{"u-p1", work, "GET", "/v1/inspection?agency_id=AG1&place_id=SAFE&from=2026-06-01&to=2026-06-30&format=pdf", "", 403}, {"u-boss", boss, "GET", "/v1/inspection?agency_id=AG1&place_id=SAFE&from=2026-06-01&to=2026-06-30&format=pdf", "", 200},
		{"u-boss", boss, "GET", "/v1/inspection?agency_id=AG1&place_id=SAFE&from=2026-06-01&to=2026-06-30&format=csv&table=doses", "", 200}, {"u-boss", boss, "GET", "/v1/inspection?agency_id=AG1&place_id=M1&from=2026-06-01&to=2026-06-30", "", 400},
		{"u-p1", work, "GET", "/v1/people?agency_id=AG1&from=2026-06-01&to=2026-06-30", "", 403}, {"u-boss", boss, "GET", "/v1/people?agency_id=AG1&from=2026-06-01&to=2026-06-30", "", 200},
		{"program", nil, "POST", "/v1/records", send(b.rec("count", 2, "SAFE", "V1", "V2")), 200}, {"program", nil, "POST", "/v1/records", `{"x":1}`, 400}, {"program", nil, "POST", "/v1/records", `{"message_id":"\u0000"}`, 400},
		{"program", nil, "POST", "/v1/questions/1/close", `{"agency_id":"AG1","by":"x","note":"x"}`, 403},
	} {
		if got := call(x.user, x.may, x.method, x.path, x.body); got != x.want {
			t.Errorf("%d: %s %s %s: %d, want %d", i, x.user, x.method, x.path, got, x.want)
		}
	}
	forged := b.rec("count", 3, "SAFE", "V1", "V2")
	forged.By = "BOSS"
	call("u-p1", work, "POST", "/v1/records", send(forged))
	l, err := b.Life(context.Background(), "AG1", "V1")
	b.must(err)
	if last := l.Records[len(l.Records)-1]; last.MessageID != forged.MessageID || last.By != "Jude Okafor" {
		t.Errorf("the record must carry the name of who signed in: %+v", last)
	}
}

func TestProof(t *testing.T) {
	rep, err := prove.Run(context.Background(), scratch(t), prove.Plan{Seed: 11, Days: 40}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Wrong) > 0 || rep.Records < 1000 || rep.Checked < 2000 || rep.Missing == 0 {
		t.Fatalf("%+v", rep)
	}
}
