package book

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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

	"loadedmile/dispatch/api"
	"loadedmile/dispatch/core"
	"loadedmile/events/deal"
	"loadedmile/events/door"
	"loadedmile/events/pass"
)

// scratch makes an empty database on the server in TEST_DATABASE_URL and drops it afterwards.
// A user who may not make databases gets the one named there, but only if no events live in it.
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
	cfg.ConnConfig.RuntimeParams["search_path"] = "events"
	name := fmt.Sprintf("events_test_%d", time.Now().UnixNano())
	undo := "DROP DATABASE " + name + " WITH (FORCE)"
	var no *pgconn.PgError
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err == nil {
		cfg.ConnConfig.Database = name
	} else if errors.As(err, &no) && no.Code == "42501" {
		var there bool
		if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname='events')").Scan(&there); err != nil || there {
			t.Fatalf("this user may not make databases, and the one it has already holds events (%v)", err)
		}
		undo = "DROP SCHEMA IF EXISTS events CASCADE"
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
		if err := Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

type bench struct {
	*Book
	t   *testing.T
	now time.Time
	n   int
	dis *core.Service
	cut bool // dispatch cannot be reached
}

var ctx = context.Background()

func start(t *testing.T, dispatch bool) *bench {
	b := &bench{t: t, now: time.Date(2026, 7, 1, 15, 0, 0, 0, time.UTC)}
	set, err := Parse([]byte(Sample))
	if err != nil {
		t.Fatal(err)
	}
	b.Book = &Book{DB: scratch(t), Set: set, Now: func() time.Time { return b.now }}
	if !dispatch {
		return b
	}
	cfg := b.DB.Config() // the real dispatch, in the same database under its usual schema
	delete(cfg.ConnConfig.RuntimeParams, "search_path")
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	b.dis = core.New(db)
	b.dis.Now = b.Now
	if err := b.dis.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`INSERT INTO agencies (agency_id,name,timezone) VALUES ('AGY','Bayline','America/Chicago')`,
		`INSERT INTO staff (staff_id,agency_id,name,role,cert) VALUES ('DSP','AGY','Dee','dispatcher','NONE'),('P1','AGY','Pia Paramedic','crew','PARAMEDIC'),('E1','AGY','Eve EMT','crew','EMT'),('E2','AGY','Eli EMT','crew','EMT')`,
		`INSERT INTO places (place_id,agency_id,name,kind,lat,lon) VALUES ('B','AGY','Base','base',31,-98)`,
		`INSERT INTO vehicles (vehicle_id,agency_id,name,level,max_weight_lb,base_id) VALUES ('V1','AGY','Medic 1','ALS',500,'B'),('V2','AGY','Medic 2','ALS',500,'B')`} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	h := api.Handler(b.dis)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b.cut {
			http.Error(w, "{}", 502)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	b.Set.Dispatch, b.Set.Agencies[0].DispatchID = srv.URL, "AGY"
	return b
}

func code(err error) string {
	var n *No
	if errors.As(err, &n) {
		return n.Code
	}
	return fmt.Sprint(err)
}

func (b *bench) try(id string, o Order) (*Event, error) {
	b.n++
	if o.MessageID == "" {
		o.MessageID = fmt.Sprint("m", b.n)
	}
	o.AgencyID, o.EventID, o.By = "BAY", id, "Pat"
	return b.Do(ctx, o)
}

func (b *bench) do(id string, o Order) *Event {
	b.t.Helper()
	e, err := b.try(id, o)
	if err != nil {
		b.t.Fatalf("%s: %v", o.Do, err)
	}
	return e
}

func at(s string) time.Time {
	zone, _ := time.LoadLocation("America/Chicago")
	x, err := time.ParseInLocation("2006-01-02 15:04", s, zone)
	if err != nil {
		panic(err)
	}
	return x
}

func game() *deal.Facts {
	return &deal.Facts{Name: "Ranch Rodeo", Where: "Sample Arena", People: 6000, Guide: "Fayette County", Host: deal.Host{Name: "Example Rodeo Club", Phone: "1", Address: "1 Example Street"},
		Posts: []deal.Post{{PostID: "A", PriceID: "ALS", Count: 1, Start: at("2026-07-10 18:00"), End: at("2026-07-10 22:00")}}}
}

func (b *bench) agreed() *Event {
	b.t.Helper()
	e := b.do("", Order{Do: "ask", Facts: game()})
	e = b.do(e.EventID, Order{Do: "quote"})
	return b.do(e.EventID, Order{Do: "agree", Agreed: &deal.Agreed{Quote: e.Offer, Who: "Sam Sample", On: "2026-07-01", Proof: "Binder 1"}})
}

func todo(e *Event) string {
	var out []string
	for _, x := range e.Todo {
		out = append(out, x.Kind)
	}
	return e.Stage + ": " + strings.Join(out, " ")
}

func (b *bench) is(id, want string) *Event {
	b.t.Helper()
	e, err := b.Get(ctx, "BAY", id)
	if err != nil {
		b.t.Fatal(err)
	}
	if got := todo(e); got != want {
		b.t.Fatalf("%s, want %s", got, want)
	}
	return e
}

var hold = &Holding{Vehicle: "V1", Crew: []string{"P1", "E1"}, Dispatcher: "DSP"}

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

func TestARodeoFromTheFirstCallToTheMoney(t *testing.T) {
	b := start(t, true)
	e := b.do("", Order{Do: "ask", Facts: game(), MessageID: "first"})
	if again := b.do("", Order{Do: "ask", Facts: game(), MessageID: "first"}); again.EventID != e.EventID {
		t.Fatal("one request made two events")
	}
	b.is(e.EventID, "asked: quote too_few")
	if _, err := b.try(e.EventID, Order{Do: "hold", Unit: "A/1", Hold: hold}); code(err) != "not_agreed" {
		t.Fatal(err)
	}
	e = b.do(e.EventID, Order{Do: "quote"})
	b.is(e.EventID, "quoted: agree too_few")
	e = b.do(e.EventID, Order{Do: "agree", Agreed: &deal.Agreed{Quote: e.Offer, Who: "Sam Sample", On: "2026-07-01", Proof: "Binder 1"}})
	e = b.is(e.EventID, "agreed: too_few hold")
	if e.Needs != 2 || e.Has != 1 {
		t.Fatal(e.Needs, e.Has)
	}
	if _, err := b.try(e.EventID, Order{Do: "hold", Unit: "A/1", Hold: &Holding{Vehicle: "V1", Crew: []string{"P1"}, Dispatcher: "DSP", Start: at("2026-07-10 19:00"), End: at("2026-07-10 22:00")}}); code(err) != "bad_time" {
		t.Fatal(err)
	}
	if _, err := b.try(e.EventID, Order{Do: "hold", Unit: "A/1", Hold: &Holding{Vehicle: "V9", Crew: []string{"P1"}, Dispatcher: "DSP"}}); err == nil || !strings.HasPrefix(err.Error(), "Dispatch says no") {
		t.Fatal(err)
	}
	b.cut = true
	if _, err := b.try(e.EventID, Order{Do: "hold", Unit: "A/1", Hold: hold}); err == nil {
		t.Fatal("an ambulance was held in a dispatch that cannot be reached")
	}
	b.cut = false
	// The program dies after dispatch said yes. The next try takes the same shift over.
	b.Crash = func() { b.Crash = nil; panic("dead") }
	func() {
		defer func() { recover() }()
		b.try(e.EventID, Order{Do: "hold", Unit: "A/1", Hold: hold, MessageID: "hold"})
	}()
	b.is(e.EventID, "agreed: too_few hold")
	e = b.do(e.EventID, Order{Do: "hold", Unit: "A/1", Hold: hold, MessageID: "hold"})
	if h := e.State.Holds["A/1"]; h.Vehicle != "Medic 1" || !strings.Contains(h.Crew, "Pia Paramedic") || !h.Start.Equal(at("2026-07-10 18:00")) {
		t.Fatalf("%+v", h)
	}
	shifts := func(where string) (n int) {
		if err := b.dis.DB.QueryRow(ctx, `SELECT count(*) FROM shifts WHERE `+where).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return
	}
	if shifts("true") != 1 || shifts(`status='ready' AND held_for LIKE 'Ranch Rodeo (EV-%A/1)'`) != 1 {
		t.Fatal(shifts("true"), "shifts in dispatch")
	}
	b.is(e.EventID, "agreed: too_few")
	// The crew falls sick, and dispatch drops the shift.
	if err := b.Look(ctx); err != nil {
		t.Fatal(err)
	}
	b.is(e.EventID, "agreed: too_few")
	if _, err := b.dis.DropShift(ctx, "AGY", "DSP", e.State.Holds["A/1"].ShiftID, "Crew sick"); err != nil {
		t.Fatal(err)
	}
	if err := b.Look(ctx); err != nil {
		t.Fatal(err)
	}
	b.is(e.EventID, "agreed: too_few gone")
	b.do(e.EventID, Order{Do: "let_go", Unit: "A/1", Hold: hold})
	other := &Holding{Vehicle: "V2", Crew: []string{"P1", "E2"}, Dispatcher: "DSP", Start: at("2026-07-10 17:30"), End: at("2026-07-10 22:30")}
	b.do(e.EventID, Order{Do: "hold", Unit: "A/1", Hold: other})
	// A second one that is wrong is given back.
	b.do(e.EventID, Order{Do: "let_go", Unit: "A/1", Hold: hold, Why: "Another crew wants it"})
	if shifts("status='ready'") != 0 {
		t.Fatal("dispatch still keeps it")
	}
	b.do(e.EventID, Order{Do: "hold", Unit: "A/1", Hold: other})

	b.now = at("2026-07-11 09:00")
	b.is(e.EventID, "over: hours")
	if _, err := b.try(e.EventID, Order{Do: "invoice"}); code(err) != "hours_missing" {
		t.Fatal(err)
	}
	if _, err := b.try(e.EventID, Order{Do: "worked", Unit: "A/1", Worked: &deal.Worked{Arrived: at("2026-07-10 17:50"), Released: at("2026-07-11 09:01"), Note: "x"}}); code(err) != "bad_time" {
		t.Fatal(err)
	}
	b.do(e.EventID, Order{Do: "worked", Unit: "A/1", Worked: &deal.Worked{Arrived: at("2026-07-10 17:50"), Released: at("2026-07-10 22:40"), Away: []deal.Away{{From: at("2026-07-10 19:00"), To: at("2026-07-10 19:45"), Why: "Emergency on Highway 9"}}}})
	b.is(e.EventID, "over: bill")
	e = b.do(e.EventID, Order{Do: "invoice"})
	inv := e.State.Billed() // 4:50 less 45 minutes is 4:05, so 4:15 at $185
	if inv.Number != "INV-2026-0001" || inv.Cents != 78625 || inv.Until != "2026-08-10" || e.Owed != 78625 {
		t.Fatalf("%+v", inv)
	}
	pdf, err := b.PDF(ctx, "BAY", inv.Number)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"Invoice INV-2026-0001", "Example Rodeo Club", "4:15", "$185.00 an hour", "$786.25", "Please pay by 2026-08-10", "Q-2026-0001, signed by Sam Sample on 2026-07-01", "19:00 to 19:45: Emergency on Highway 9", "Made-up data"} {
		if s := text(t, pdf); !strings.Contains(s, w) {
			t.Errorf("no %q on the invoice: %s", w, s)
		}
	}
	b.is(e.EventID, "billed: ")
	b.now = at("2026-08-11 09:00")
	b.is(e.EventID, "billed: overdue")
	b.do(e.EventID, Order{Do: "pay", Payment: &deal.Payment{Cents: 80000, On: "2026-08-11", How: "Check 7"}})
	b.is(e.EventID, "paid: give_back")
	b.do(e.EventID, Order{Do: "pay", Payment: &deal.Payment{Cents: -1375, On: "2026-08-11", How: "Check 9 to the host"}})
	b.is(e.EventID, "paid: ")
	if list, _ := b.List(ctx, "BAY", false); len(list) != 0 {
		t.Fatal("a finished event is still in the way")
	}
	// The invoice was wrong after all: a credit takes it back whole, and the next one has the next number.
	if _, err := b.try(e.EventID, Order{Do: "credit"}); code(err) != "missing" {
		t.Fatal(err)
	}
	b.do(e.EventID, Order{Do: "credit", Why: "The release was at 22:10"})
	b.do(e.EventID, Order{Do: "worked", Unit: "A/1", Worked: &deal.Worked{Arrived: at("2026-07-10 17:50"), Released: at("2026-07-10 22:10")}})
	e = b.do(e.EventID, Order{Do: "invoice", Why: "Replaces INV-2026-0001"})
	if x := e.State.Billed(); x.Number != "INV-2026-0002" || e.Owed != x.Cents-78625 {
		t.Fatalf("%+v %d", x, e.Owed)
	}
	if again, _ := b.PDF(ctx, "BAY", inv.Number); !bytes.Equal(again, pdf) {
		t.Fatal("the first invoice changed")
	}
	if _, err := b.PDF(ctx, "OTHER", inv.Number); code(err) != "not_found" {
		t.Fatal("another agency reads the invoice")
	}
	if differ, err := b.Rebuild(ctx); err != nil || len(differ) > 0 {
		t.Fatal("made again from its acts it is something else", differ, err)
	}
	for _, q := range []string{`UPDATE acts SET by='x'`, `DELETE FROM acts`, `DELETE FROM papers`, `UPDATE papers SET number='x'`} {
		if _, err := b.DB.Exec(ctx, q); err == nil {
			t.Error("possible:", q)
		}
	}
}

func TestCancellations(t *testing.T) {
	b := start(t, true)
	late, early, theirs := b.agreed().EventID, b.agreed().EventID, b.agreed().EventID
	b.do(late, Order{Do: "hold", Unit: "A/1", Hold: hold})
	b.now = at("2026-07-10 12:00")
	if _, err := b.try(late, Order{Do: "cancel", Cancelled: &deal.Cancelled{By: "host", At: at("2026-07-10 13:00"), Why: "Rain"}}); code(err) != "bad_time" {
		t.Fatal(err)
	}
	b.do(late, Order{Do: "cancel", Cancelled: &deal.Cancelled{By: "host", At: at("2026-07-10 11:00"), Why: "Rain"}})
	b.do(early, Order{Do: "cancel", Cancelled: &deal.Cancelled{By: "host", At: at("2026-07-09 18:00"), Why: "Rain"}})
	b.do(theirs, Order{Do: "pay", Payment: &deal.Payment{Cents: 5000, On: "2026-07-02", How: "Cash"}})
	b.do(theirs, Order{Do: "cancel", Cancelled: &deal.Cancelled{By: "agency", At: at("2026-07-10 11:00"), Why: "Every ambulance is needed"}})
	b.is(late, "cancelled: bill let_go")
	b.is(early, "cancelled: ")
	b.is(theirs, "cancelled: give_back")
	b.do(late, Order{Do: "let_go", Unit: "A/1", Hold: hold})
	if e := b.do(late, Order{Do: "invoice"}); e.State.Billed().Cents != 3*18500 {
		t.Fatalf("%+v", e.State.Billed())
	}
	b.do(late, Order{Do: "credit", Why: "The storm was not their fault"}) // the agency lets it go
	b.is(late, "cancelled: ")
}

func TestQuotesAndDeposits(t *testing.T) {
	b := start(t, false)
	b.Set.Agencies[0].Terms.Deposit = 50
	id := b.agreed().EventID
	b.is(id, "agreed: deposit too_few")
	b.do(id, Order{Do: "pay", Payment: &deal.Payment{Cents: 37000, On: "2026-07-01", How: "Card"}})
	b.is(id, "agreed: too_few")
	f := game()
	f.Posts[0].Count = 2
	b.do(id, Order{Do: "change", Facts: f})
	b.is(id, "asked: agree")
	e := b.do(id, Order{Do: "quote"})
	b.is(id, "quoted: agree")
	raw, err := b.PDF(ctx, "BAY", e.Offer)
	if err != nil {
		t.Fatal(err)
	}
	s := text(t, raw)
	for _, w := range []string{"Quote and agreement Q-2026-0002", "Good until 2026-07-31", "$1,480.00", "To be paid before the event: $740.00.", "at least 3:00 hours are charged", "until 24 hours before the start", "Signature", "Fri 2026-07-10 18:00"} {
		if !strings.Contains(s, w) {
			t.Errorf("no %q on the quote: %s", w, s)
		}
	}
	if strings.Contains(s, "Sam Sample") {
		t.Error("a name stands where the host has to sign")
	}
	d := b.do("", Order{Do: "ask", Facts: game()}).EventID
	if _, err := b.try(d, Order{Do: "decline"}); code(err) != "missing" {
		t.Fatal(err)
	}
	b.do(d, Order{Do: "decline", Why: "Too dear"})
	b.is(d, "declined: ")
	for want, o := range map[string]Order{"bad_kind": {Do: "sing"}, "missing": {Do: "ask"}, "bad_value": {Do: "ask", Facts: func() *deal.Facts { f := game(); f.Guide = "Nowhere"; return f }()}} {
		if _, err := b.try("", o); code(err) != want {
			t.Errorf("%s: %v", want, err)
		}
	}
	if _, err := b.try("EV-NONE", Order{Do: "quote"}); code(err) != "not_found" {
		t.Fatal(err)
	}
}

// What cannot be saved here is given back in dispatch, and what was agreed stays agreed when the setup changes.
func TestWhatChangesOnTheWay(t *testing.T) {
	b := start(t, true)
	e := b.agreed()
	id := e.EventID
	for _, q := range []string{`CREATE FUNCTION full_disk() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no room'; END $$`, `CREATE TRIGGER full_disk BEFORE INSERT ON acts FOR EACH ROW EXECUTE FUNCTION full_disk()`} {
		if _, err := b.DB.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.try(id, Order{Do: "hold", Unit: "A/1", Hold: hold}); err == nil {
		t.Fatal("saved without room")
	}
	var ready int
	if err := b.dis.DB.QueryRow(ctx, `SELECT count(*) FROM shifts WHERE status='ready'`).Scan(&ready); err != nil || ready != 0 {
		t.Fatal(ready, "ambulances still held for nothing", err)
	}
	if _, err := b.DB.Exec(ctx, `DROP TRIGGER full_disk ON acts`); err != nil {
		t.Fatal(err)
	}
	b.do(id, Order{Do: "hold", Unit: "A/1", Hold: hold})
	f := game()
	f.Posts[0].End = at("2026-07-10 23:30")
	b.do(id, Order{Do: "change", Facts: f})
	e = b.do(id, Order{Do: "quote"})
	if _, err := b.try(id, Order{Do: "agree", Agreed: &deal.Agreed{Quote: e.Offer, Who: "Sam", On: "2026-07-02", Proof: "Binder"}}); code(err) != "bad_date" {
		t.Fatal("signed tomorrow", err)
	}
	b.do(id, Order{Do: "agree", Agreed: &deal.Agreed{Quote: e.Offer, Who: "Sam", On: "2026-07-01", Proof: "Binder"}})
	b.is(id, "agreed: too_few times")
	if _, err := b.try(id, Order{Do: "pay", Payment: &deal.Payment{Cents: 100, On: "2026-07-02", How: "Cash"}}); code(err) != "bad_date" {
		t.Fatal("paid tomorrow", err)
	}
	other := b.Set.Agencies[0]
	other.AgencyID = "OTHER"
	b.Set.Agencies = append(b.Set.Agencies, other)
	b.Set.Agencies[0].Terms.PayDays = 5
	b.now = at("2026-07-11 09:00")
	if _, err := b.Do(ctx, Order{MessageID: "o", AgencyID: "OTHER", EventID: id, By: "Eve", Do: "worked", Unit: "A/1", Worked: &deal.Worked{Arrived: at("2026-07-10 18:00"), Released: at("2026-07-10 23:30")}}); code(err) != "not_found" {
		t.Fatal("another agency works on this event", err)
	}
	b.is(id, "over: hours")
	b.do(id, Order{Do: "worked", Unit: "A/1", Worked: &deal.Worked{Arrived: at("2026-07-10 18:00"), Released: at("2026-07-10 23:30")}})
	if e = b.do(id, Order{Do: "invoice"}); e.State.Billed().Until != "2026-08-10" {
		t.Fatal("the days to pay are not those of the agreement:", e.State.Billed().Until)
	}
	b.now = at("2026-08-10 23:00")
	b.is(id, "billed: ") // the last day is still in time
}

// Many people at once make one invoice each time, and the numbers have no gap, also when the program dies in between.
func TestNumbersWithoutGaps(t *testing.T) {
	b := start(t, false)
	var ids []string
	for range 12 {
		ids = append(ids, b.agreed().EventID)
	}
	b.now = at("2026-07-12 09:00")
	for _, id := range ids {
		b.do(id, Order{Do: "worked", Unit: "A/1", Worked: &deal.Worked{Arrived: at("2026-07-10 18:00"), Released: at("2026-07-10 22:00")}})
	}
	var mu sync.Mutex
	n := 0
	b.Crash = func() {
		mu.Lock()
		defer mu.Unlock()
		if n++; n%5 == 0 {
			panic("dead")
		}
	}
	var wg sync.WaitGroup
	for i := range 48 {
		wg.Go(func() {
			o := Order{MessageID: fmt.Sprint("inv", i/4), AgencyID: "BAY", EventID: ids[i/4], By: "Pat", Do: "invoice"} // four presses for each
			for again := true; again; {
				func() {
					defer func() { again = recover() != nil }()
					if _, err := b.Do(ctx, o); err != nil {
						t.Error(err)
					}
				}()
			}
		})
	}
	wg.Wait()
	b.Crash = nil
	rows, _ := b.DB.Query(ctx, `SELECT number FROM papers WHERE number LIKE 'INV%' ORDER BY number`)
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(got) != 12 || got[0] != "INV-2026-0001" || got[11] != "INV-2026-0012" {
		t.Fatal(got, err)
	}
	if differ, err := b.Rebuild(ctx); err != nil || len(differ) > 0 {
		t.Fatal(differ, err)
	}
}

func TestWhoMayDoWhat(t *testing.T) {
	b := start(t, false)
	id := b.agreed().EventID
	pub, key, _ := ed25519.GenerateKey(nil)
	f := filepath.Join(t.TempDir(), "public.txt")
	os.WriteFile(f, []byte("k "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600)
	t.Setenv("LM_ACCESS_KEYS", f)
	t.Setenv("LM_EVENTS_KEY", "program-key-of-24-letters")
	b.Door = door.FromEnv("events", "LM_EVENTS_KEY")
	h := b.Handler()
	ask := func(method, path string, in any, may ...string) int {
		raw, _ := json.Marshal(in)
		r := httptest.NewRequest(method, "http://localhost"+path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		if len(may) == 1 && may[0] == "program" {
			r.SetBasicAuth("ops", "program-key-of-24-letters")
		} else if may != nil {
			p := pass.Pass{Part: "events", UserID: "u", Name: "Maya", May: map[string][]string{"BAY": may}, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}
			r.Header.Set(pass.Header, pass.Sign(p, "k", key))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	order := func(do string) map[string]any {
		b.n++
		return map[string]any{"message_id": fmt.Sprint("w", b.n), "agency_id": "BAY", "event_id": id, "do": do, "by": "Somebody else", "why": "x", "payment": map[string]any{"cents": 100, "on": "2026-07-01", "how": "Cash"}}
	}
	for _, x := range []struct {
		what      string
		got, want int
	}{
		{"nobody", ask("GET", "/v1/events?agency_id=BAY", nil), 401},
		{"another job", ask("GET", "/v1/events?agency_id=BAY", nil, "mail.look"), 403},
		{"looking", ask("GET", "/v1/events?agency_id=BAY", nil, "bills.look"), 200},
		{"another agency", ask("GET", "/v1/events?agency_id=CFA", nil, "bills.look"), 403},
		{"a program looks", ask("GET", "/v1/events/"+id+"?agency_id=BAY", nil, "program"), 200},
		{"a program orders", ask("POST", "/v1/orders", order("quote"), "program"), 403},
		{"money by a dispatcher", ask("POST", "/v1/orders", order("pay"), "dispatch.work"), 403},
		{"money by a biller", ask("POST", "/v1/orders", order("pay"), "bills.work"), 200},
		{"a quote by a biller", ask("POST", "/v1/orders", order("quote"), "bills.work"), 403},
		{"a quote by a dispatcher", ask("POST", "/v1/orders", order("quote"), "dispatch.work"), 200},
		{"a paper without a pass", ask("GET", "/v1/papers/Q-2026-0001?agency_id=BAY", nil), 401},
		{"a paper", ask("GET", "/v1/papers/Q-2026-0001?agency_id=BAY", nil, "dispatch.look"), 200},
		{"health", ask("GET", "/healthz", nil), 200},
	} {
		if x.got != x.want {
			t.Errorf("%s: %d, want %d", x.what, x.got, x.want)
		}
	}
	e, _ := b.Get(ctx, "BAY", id)
	if e.History[len(e.History)-1].By != "Maya" {
		t.Error("who did it is", e.History[len(e.History)-1].By)
	}
}

func TestSetup(t *testing.T) {
	for what, s := range map[string][2]string{"must be true": {`true, "disp`, `false, "disp`}, "not on this computer": {`"dispatch_url": ""`, `"dispatch_url": "https://example.com"`}, "there twice": {`"BLS"`, `"ALS"`}, "per is hour": {`"per": "day"`, `"per": "week"`}, "late_cancel_charge": {`"least",`, `"double",`}, "unknown field": {`"guides"`, `"guide"`}, "guide needs": {`"one_for_each": 5000`, `"one_for_each": 0`}} {
		if _, err := Parse([]byte(strings.Replace(Sample, s[0], s[1], 1))); err == nil || !strings.Contains(err.Error(), what) {
			t.Errorf("%s: %v", what, err)
		}
	}
}
