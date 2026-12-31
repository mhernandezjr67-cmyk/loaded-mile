package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"loadedmile/privacy/book"
	"loadedmile/privacy/books/bookstest"
	"loadedmile/privacy/store"
)

// The other parts are read again and again. What a person wrote stays, and what changed there changes here.
func TestPull(t *testing.T) {
	ctx, db := context.Background(), bookstest.Open(t)
	if _, err := db.Exec(ctx, bookstest.Rows); err != nil {
		t.Fatal(err)
	}
	dsn := db.Config()
	at := fmt.Sprintf("host=%s port=%d user=%s password='%s' dbname=%s", dsn.Host, dsn.Port, dsn.User, dsn.Password, dsn.Database)
	setup := filepath.Join(t.TempDir(), "setup.json")
	if err := os.WriteFile(setup, []byte(bookstest.Setup), 0o600); err != nil {
		t.Fatal(err)
	}
	asked := 0
	packets := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, key, _ := r.BasicAuth(); key != "made-up-packets-key-0123456789" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		asked++
		if r.URL.Query().Get("agency_id") == "A" && r.URL.Query().Get("after") == "0" {
			fmt.Fprint(w, `{"releases":[{"seq":7,"agency_id":"A","trip_id":"T1","packet_id":"P1","office_ally_payer_id":"T0001","purpose":"records","papers":["Chart"],"sha256":"x","at":"2026-05-01T18:00:00Z"}]}`)
			return
		}
		fmt.Fprint(w, `{"releases":[]}`)
	}))
	defer packets.Close()
	s, err := store.Open(ctx, at)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	t.Setenv("APP_DATABASE_URL", at)
	t.Setenv("PACKETS_URL", packets.URL)
	t.Setenv("LM_PACKETS_KEY", "made-up-packets-key-0123456789")
	if err := pull(ctx, s); err == nil || !strings.Contains(err.Error(), "APP_SETUP") {
		t.Error("without the setup file:", err)
	}
	t.Setenv("APP_SETUP", setup)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// One agency has no state in its setup. It is named, and the others are read all the same.
	if err := pull(ctx, s); err == nil || !strings.Contains(err.Error(), "NOSTATE") || strings.Contains(err.Error(), "of B") {
		t.Error("the agency without a state:", err)
	}
	if b, err := s.Trip(ctx, "B", "T1"); err != nil || b.Patient.Name != "Flo Madeup" {
		t.Error("the agency after it was not read:", b, err)
	}
	must = func(err error) {
		t.Helper()
		if err != nil && !strings.Contains(err.Error(), "NOSTATE") {
			t.Fatal(err)
		}
	}
	if asked == 0 {
		t.Error("packets was not asked with its key")
	}
	a, err := s.Agency(ctx, "A")
	must(err)
	if a.State != "TX" || a.Address == "" || a.Keeping.SetOn != "" {
		t.Error("the new agency:", a)
	}
	sent, err := s.Sent(ctx, "A", "", 10)
	must(err)
	if len(sent) != 1 || sent[0].Patient.Name != "Madeup, Ana" {
		t.Error("what went out was not put with its patient:", sent)
	}

	// A person changes the settings, and another part says when a patient died.
	a.Contact = "The privacy desk, 555-010-0100"
	must(s.SaveAgency(ctx, "a person", a))
	tr, err := s.Trip(ctx, "A", "T1")
	must(err)
	tr.Patient.Died = "2026-06-01"
	must(s.SaveTrips(ctx, "A", []book.Trip{tr}))
	// The payer takes its money back, so the books open again.
	_, err = db.Exec(ctx, `SELECT set_config('app.agency_id','A',false);
		INSERT INTO app.asks (ask_id,agency_id,trip_id,code,subject,why,actions,opened_at) VALUES ('Q9','A','T1','takeback','y','y','{a}','2026-08-01');`)
	must(err)
	must(pull(ctx, s))
	if a, _ = s.Agency(ctx, "A"); a.Contact == "" {
		t.Error("reading the setup again wiped out what a person wrote")
	}
	if tr, _ = s.Trip(ctx, "A", "T1"); tr.Closed || tr.Patient.Died != "2026-06-01" || tr.Money != "2026-04-09" {
		t.Error("after the takeback:", tr)
	}
	// Nothing changed, so nothing is written.
	mark := func() (x string) {
		must(s.DB.QueryRow(ctx, "SELECT string_agg(xmin::text, ',' ORDER BY agency_id, trip_id) FROM privacy.trips").Scan(&x))
		return x
	}
	was := mark()
	must(pull(ctx, s))
	if mark() != was {
		t.Error("the same trips were written again")
	}
	// Another patient after all: the day of death goes with the old one.
	_, err = db.Exec(ctx, `UPDATE app.trips SET record = jsonb_set(record,'{chart,doc,patient,birth_date}','"1951-01-02"') WHERE trip_id='T1'`)
	must(err)
	must(pull(ctx, s))
	if tr, _ = s.Trip(ctx, "A", "T1"); tr.Patient.Died != "" || tr.Patient.DOB != "1951-01-02" {
		t.Error("after the correction:", tr)
	}
	if sent, _ = s.Sent(ctx, "A", "", 10); len(sent) != 1 {
		t.Error("something was written down twice:", len(sent))
	}

	// Books that cannot be read do not keep packets from being read.
	t.Setenv("APP_DATABASE_URL", "postgres://nobody@127.0.0.1:1/x")
	before := asked
	if err := pull(ctx, s); err == nil || asked == before {
		t.Error("closed books:", err, asked-before)
	}
}
