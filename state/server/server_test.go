package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/state/nemsis"
	"loadedmile/state/official"
	"loadedmile/state/pretend"
	"loadedmile/state/server"
)

const pre = "../tools/nemsis-files/Compliance/Pre-Testing/xml/national/"

// charting is a made-up charting part with the addresses of the real one.
type charting struct {
	mu     sync.Mutex
	seq    int64
	trips  map[string]*trip
	down   bool
	number string
	base   string
}

type trip struct {
	id, date, uuid, note string
	seq                  int64
	review               []string
}

func (c *charting) put(id, date, note string, review ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	t := c.trips[id]
	if t == nil {
		t = &trip{id: id, date: date, uuid: nemsis.NewUUID()}
		c.trips[id] = t
	}
	t.note, t.seq, t.review = note, c.seq, review
}

var uuidOf = regexp.MustCompile(`<PatientCareReport UUID="[^"]*"`)

func (c *charting) file(t *trip) string {
	x := uuidOf.ReplaceAllString(c.base, `<PatientCareReport UUID="`+t.uuid+`"`)
	x = strings.Replace(x, "<eResponse.03>", "<eResponse.03>"+t.id+"-", 1)
	for f, v := range map[string]string{"dAgency.01": "TX-000101", "dAgency.02": c.number, "dAgency.04": "48", "eResponse.01": c.number} {
		x = regexp.MustCompile("<"+f+">[^<]*</"+f+">").ReplaceAllString(x, "<"+f+">"+v+"</"+f+">")
	}
	if t.note == "bad" {
		x = strings.Replace(x, "<eResponse.04>", "<eResponse.04><!-- x --></eResponse.04><eResponse.04>", 1)
	}
	if t.note == "breaks a rule" { // a treatment that was refused and not recorded at once
		x = regexp.MustCompile(`<eProcedures.03[^>]*>[^<]*</eProcedures.03>`).ReplaceAllString(x, `<eProcedures.03 PN="8801019" NV="7701003" xsi:nil="true"/>`)
	}
	return x + "<!-- " + t.note + " -->"
}

func (c *charting) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.down {
		w.WriteHeader(502)
		return
	}
	if r.URL.Path == "/api/v1/sign-in" {
		fmt.Fprintf(w, `{"token": "t", "agencies": [{"agency_id": "BAY", "name": "Bayline EMS", "state": "TX", "nemsis_state_id": "TX-000101", "nemsis_agency_number": "000101", "units": [{"call_sign": "Medic 9", "vehicle_number": "2109"}], "crew": [{"user_id": "BAY-900", "first_name": "Nova", "last_name": "Sample", "level": "9925007", "state_id": "900900"}]}]}`)
		return
	}
	if r.Header.Get("Authorization") != "Bearer t" {
		w.WriteHeader(401)
		return
	}
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case len(p) == 5: // api v1 agencies BAY trips
		var after int64
		fmt.Sscan(r.URL.Query().Get("after_seq"), &after) //nolint:errcheck // blank is zero
		out := []map[string]any{}
		for _, t := range c.trips {
			if t.seq > after && p[3] == "BAY" {
				out = append(out, map[string]any{"trip_id": t.id, "service_date": t.date, "status": "finished", "run_number": "R-" + t.id, "last_seq": t.seq, "needs_review": append([]string{}, t.review...)})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"trips": out}) //nolint:errcheck // a test
	case len(p) == 7 && p[6] == "nemsis":
		t := c.trips[p[5]]
		if t == nil {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error": "no such chart"}`)
			return
		}
		if len(t.review) > 0 {
			w.WriteHeader(409)
			fmt.Fprint(w, `{"code": "cannot_export", "error": "the chart is not settled"}`)
			return
		}
		io.WriteString(w, c.file(t)) //nolint:errcheck // a test
	}
}

type world struct {
	t     *testing.T
	s     *server.Server
	state *pretend.Server
	chart *charting
	db    *pgxpool.Pool
	web   *httptest.Server
	mu    sync.Mutex
	now   time.Time
	place string
	logs  []string
}

func (w *world) clock() time.Time { w.mu.Lock(); defer w.mu.Unlock(); return w.now }
func (w *world) pass(d time.Duration) {
	w.mu.Lock()
	w.now = w.now.Add(d)
	w.mu.Unlock()
}

func sampleRecord(t *testing.T) nemsis.Record {
	t.Helper()
	b, err := os.ReadFile("../sample/bay.json")
	if err != nil {
		t.Fatal(err)
	}
	var rec nemsis.Record
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

var schemaNo int

func newWorld(t *testing.T) *world {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	base, err := os.ReadFile(pre + "2026-EMS-1-RespiratoryTransfer_v351.xml")
	if err != nil {
		t.Skip("the official files are not here; run tools/fetch_nemsis.sh")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, `DROP SCHEMA IF EXISTS state CASCADE`); err != nil {
		t.Fatal(err)
	}
	admin.Close(ctx) //nolint:errcheck // a test
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	seal, err := server.NewSeal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: db, now: time.Date(2026, 1, 10, 9, 0, 0, 0, time.Local)}
	w.chart = &charting{trips: map[string]*trip{}, number: "000101", base: string(base)}
	c := httptest.NewServer(w.chart)
	t.Cleanup(c.Close)
	o := official.Find("../tools")
	t.Cleanup(o.Close)
	w.state = &pretend.Server{Users: map[string]string{"bay": "secret"}, Orgs: map[string]string{"bay": "000101"}, NeedsAgency: true, Now: w.clock, Checker: o}
	st := httptest.NewServer(w.state)
	st.Config.ErrorLog = nil
	t.Cleanup(st.Close)
	if w.s, err = server.New(ctx, db, seal); err != nil {
		t.Fatal(err)
	}
	w.s.Now, w.s.Settle, w.s.Official = w.clock, 0, o
	w.s.Charts = &server.Charting{URL: c.URL, UserID: "BILL-1", PIN: "1"}
	w.s.Log = func(f string, a ...any) { w.mu.Lock(); w.logs = append(w.logs, fmt.Sprintf(f, a...)); w.mu.Unlock() }
	if err := w.s.Meet(ctx); err != nil {
		t.Fatal(err)
	}
	w.web = httptest.NewServer(w.s.Handler())
	t.Cleanup(w.web.Close)
	out := w.call("POST", "/places", map[string]any{"state": "48", "name": "Texas (made up)", "url": st.URL + "/ws", "username": "bay", "password": "secret", "organization": "000101", "schema_version": "3.5.1", "active": true, "send_charts": true, "send_agency_data": true, "from_date": "2025-12-01", "days_allowed": 90, "report_empty_months": true}, 200)
	w.place = out["place_id"].(string)
	return w
}

// call uses the JSON addresses the screens use.
func (w *world) call(method, path string, in any, want int) map[string]any {
	w.t.Helper()
	var body io.Reader
	if b, ok := in.([]byte); ok {
		body = bytes.NewReader(b)
	} else if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			w.t.Fatal(err)
		}
		body = bytes.NewReader(b)
	}
	r, err := http.NewRequest(method, w.web.URL+"/api/agencies/BAY"+path, body)
	if err != nil {
		w.t.Fatal(err)
	}
	r.Header.Set("X-User-Id", "tester")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		w.t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		w.t.Fatal(err)
	}
	if res.StatusCode != want {
		w.t.Fatalf("%s %s: %d, wanted %d: %.600s", method, path, res.StatusCode, want, b)
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil {
		return map[string]any{"text": string(b)}
	}
	return out
}

func (w *world) save(rec nemsis.Record, version int) map[string]any {
	w.t.Helper()
	return w.call("PUT", "/record", map[string]any{"version": version, "record": rec, "note": ""}, 200)
}

func (w *world) tick() {
	w.t.Helper()
	if err := w.s.Tick(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) statuses(kind string) map[string]string {
	w.t.Helper()
	rows, err := w.db.Query(context.Background(), `SELECT DISTINCT ON (subject) subject, status FROM state.sends WHERE kind=$1 ORDER BY subject, version DESC`, kind)
	if err != nil {
		w.t.Fatal(err)
	}
	out := map[string]string{}
	var a, b string
	if _, err := pgx.ForEachRow(rows, []any{&a, &b}, func() error { out[a] = b; return nil }); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *world) want(kind, subject, status string) {
	w.t.Helper()
	if got := w.statuses(kind)[subject]; got != status {
		w.t.Fatalf("%s %s is %q, wanted %q", kind, subject, got, status)
	}
}

func TestSendsByItself(t *testing.T) {
	w := newWorld(t)
	w.chart.put("T1", "2026-01-05", "one")
	w.chart.put("T2", "2026-01-06", "two", "conflicts")
	w.chart.put("OLD", "2025-11-20", "before we began")
	w.tick()
	w.want("chart", "T1", "waiting") // the state does not know the agency yet
	if n := w.state.Asked["SubmitData"]; n != 0 {
		t.Fatalf("%d files went out before the agency's data was filled in", n)
	}
	w.save(sampleRecord(t), 0)
	w.tick()
	w.want("agency", "BAY", "accepted")
	w.want("chart", "T1", "accepted")
	if s := w.statuses("chart"); len(s) != 1 {
		t.Fatalf("only T1 should be in line: %v", s)
	}
	o := w.call("GET", "/overview", nil, 200)
	due := o["due"].([]any)
	if len(due) != 1 || due[0].(map[string]any)["status"] != "not_ready" || !strings.Contains(due[0].(map[string]any)["why"].(string), "someone must pick") {
		t.Fatalf("due %v", due)
	}

	// The two corrections are settled: it goes. A correction to T1 goes too, in place of the old copy.
	w.chart.put("T2", "2026-01-06", "two")
	w.chart.put("T1", "2026-01-05", "one, corrected")
	w.tick()
	w.want("chart", "T1", "accepted")
	w.want("chart", "T2", "accepted")
	kept := w.state.Kept()
	if len(kept) != 3 {
		t.Fatalf("the state has %d files", len(kept))
	}
	// A new version with nothing in it for the state is not sent.
	before := w.state.Asked["SubmitData"]
	w.chart.put("T1", "2026-01-05", "one, corrected")
	w.tick()
	w.want("chart", "T1", "already")
	if w.state.Asked["SubmitData"] != before {
		t.Fatal("the same file was sent again")
	}
	w.tick()
	w.tick()
	if w.state.Asked["SubmitData"] != before {
		t.Fatal("something is sent over and over")
	}
	l := w.call("GET", "/sends?kind=chart&subject=T1", nil, 200)["sends"].([]any)
	if len(l) != 3 {
		t.Fatalf("T1 has %d versions", len(l))
	}
	one := w.call("GET", fmt.Sprintf("/sends/%v", l[2].(map[string]any)["send_id"]), nil, 200)
	if len(one["requests"].([]any)) != 1 {
		t.Fatal("the request is not in the record")
	}
}

func TestAgencyDataHasToBeRight(t *testing.T) {
	w := newWorld(t)
	rec := sampleRecord(t)
	rec["dAgency"].(map[string]any)["dAgency.02"] = "" // the agency's number is gone
	out := w.save(rec, 0)
	p := out["problems"].([]any)
	if len(p) == 0 || p[0].(map[string]any)["path"] != "dAgency/dAgency.02" || p[0].(map[string]any)["level"] != "error" {
		t.Fatalf("problems %v", p)
	}
	w.tick()
	w.want("agency", "BAY", "held")
	a := w.call("GET", "/overview", nil, 200)["attention"].([]any)
	if len(a) != 1 || len(a[0].(map[string]any)["messages"].([]any)) == 0 {
		t.Fatalf("attention %v", a)
	}
	rec["dAgency"].(map[string]any)["dAgency.02"] = "000101"
	w.save(rec, 1)
	w.tick()
	w.want("agency", "BAY", "accepted")

	// Two people at once: the second is told, and loses nothing.
	rec["dAgency"].(map[string]any)["dAgency.03"] = "Bayline Ambulance"
	c := w.call("PUT", "/record", map[string]any{"version": 1, "record": rec, "note": ""}, 409)
	if c["code"] != "changed" || c["record"] == nil {
		t.Fatalf("%v", c)
	}
	w.save(rec, 2)
	h := w.call("GET", "/record/history", nil, 200)["versions"].([]any)
	ch := h[0].(map[string]any)["changes"].([]any)
	if len(h) != 3 || len(ch) != 1 || ch[0] != "EMS Agency Name: Bayline Ambulance, was Bayline EMS" {
		t.Fatalf("history %v", h[0])
	}
	if _, err := w.db.Exec(context.Background(), `UPDATE state.versions SET note='x'`); err == nil {
		t.Fatal("history could be changed")
	}
	x := w.call("GET", "/record/file", nil, 200)["text"].(string)
	if !strings.Contains(x, "Bayline Ambulance") {
		t.Fatal("the file is not the newest")
	}
	im := w.call("POST", "/record/import", []byte(x), 200)["agencies"].([]any)
	if len(im) != 1 || im[0].(map[string]any)["agency_number"] != "000101" {
		t.Fatalf("import %v", im)
	}
	w.call("POST", "/record/import", []byte("<EMSDataSet/>"), 400)
	w.call("POST", "/record/import", []byte("words"), 400)
}

func TestStateRefusesAndPersonCorrects(t *testing.T) {
	w := newWorld(t)
	w.s.Official = nil // so that a bad chart gets as far as the state
	w.save(sampleRecord(t), 0)
	w.chart.put("T1", "2026-01-05", "breaks a rule")
	w.tick()
	w.want("chart", "T1", "refused")
	a := w.call("GET", "/overview", nil, 200)["attention"].([]any)
	m := a[0].(map[string]any)["messages"].([]any)
	if len(a) != 1 || len(m) == 0 {
		t.Fatalf("%v", a)
	}
	w.tick()
	if n := w.state.Codes[-14]; n != 1 {
		t.Fatalf("the refused chart was sent %d times", n)
	}
	id := a[0].(map[string]any)["send_id"]
	w.call("POST", fmt.Sprintf("/sends/%v/again", id), nil, 200) // a person may try all the same
	w.tick()
	w.want("chart", "T1", "refused")
	w.chart.put("T1", "2026-01-05", "corrected")
	w.tick()
	w.want("chart", "T1", "accepted")
	w.call("POST", fmt.Sprintf("/sends/%v/again", id), nil, 409)
	if a := w.call("GET", "/overview", nil, 200)["attention"].([]any); len(a) != 0 {
		t.Fatalf("still asks for attention: %v", a)
	}
}

func TestBadChartsStayHome(t *testing.T) {
	w := newWorld(t)
	w.save(sampleRecord(t), 0)
	w.chart.put("T1", "2026-01-05", "breaks a rule")
	w.chart.put("T2", "2026-01-05", "bad")
	w.tick()
	w.want("chart", "T1", "held")
	w.want("chart", "T2", "held")
	if n := w.state.Asked["SubmitData"]; n != 1 {
		t.Fatalf("%d files went out; only the agency's data should", n)
	}
	// Charting's settings have another agency number than the agency's own data.
	w.chart.number = "000999"
	w.chart.put("T3", "2026-01-05", "fine")
	w.tick()
	w.want("chart", "T3", "held")
	w.chart.number = "000101"
	id := w.call("GET", "/sends?subject=T3", nil, 200)["sends"].([]any)[0].(map[string]any)["send_id"]
	w.call("POST", fmt.Sprintf("/sends/%v/again", id), nil, 200)
	w.tick()
	w.want("chart", "T3", "accepted")
}

func TestWrongPasswordStopsAtOnce(t *testing.T) {
	w := newWorld(t)
	w.save(sampleRecord(t), 0)
	w.state.Users["bay"] = "changed by the state"
	w.chart.put("T1", "2026-01-05", "one")
	for range 5 {
		w.tick()
		w.pass(time.Hour)
	}
	if n := w.state.Codes[-1]; n != 1 {
		t.Fatalf("the wrong password was tried %d times, which can lock an account", n)
	}
	p := w.call("GET", "/places", nil, 200)["places"].([]any)[0].(map[string]any)
	if !strings.Contains(p["stopped"].(string), "password") {
		t.Fatalf("%v", p["stopped"])
	}
	for k, v := range p {
		if s, _ := v.(string); strings.Contains(s, "secret") {
			t.Fatalf("%s shows the password", k)
		}
	}
	in := map[string]any{"state": "48", "name": "Texas", "url": p["url"], "username": "bay", "password": "changed by the state", "organization": "000101", "schema_version": "3.5.1", "active": true, "send_charts": true, "send_agency_data": true, "from_date": "2025-12-01", "days_allowed": 90, "report_empty_months": true}
	w.call("PUT", "/places/"+w.place, in, 200)
	w.tick()
	w.want("chart", "T1", "accepted")
	// The password never goes to a new address by itself.
	in["url"] = "https://elsewhere.example/ws"
	delete(in, "password")
	w.call("PUT", "/places/"+w.place, in, 400)
	in["url"], in["password"] = "http://state.example.gov/ws", "x"
	w.call("PUT", "/places/"+w.place, in, 400)
	var sealed []byte
	if err := w.db.QueryRow(context.Background(), `SELECT password FROM state.places`).Scan(&sealed); err != nil || bytes.Contains(sealed, []byte("changed by the state")) {
		t.Fatal("the password lies open in the database", err)
	}
}

func TestSlowAndForgetfulState(t *testing.T) {
	w := newWorld(t)
	w.save(sampleRecord(t), 0)
	w.tick()
	w.state.Slow = func() time.Duration { return 90 * time.Second }
	w.chart.put("T1", "2026-01-05", "one")
	w.tick()
	w.want("chart", "T1", "pending")
	w.tick()
	if n := w.state.Asked["RetrieveStatus"]; n != 0 {
		t.Fatal("asked before a minute had passed")
	}
	w.pass(time.Minute)
	w.tick()
	w.want("chart", "T1", "pending")
	w.pass(2 * time.Minute)
	w.tick()
	w.want("chart", "T1", "accepted")

	forget := true
	w.state.Trouble = func(kind string) pretend.Trouble {
		if kind == "RetrieveStatus" && forget {
			return pretend.Forgets
		}
		return pretend.None
	}
	w.chart.put("T2", "2026-01-05", "two")
	w.tick()
	w.want("chart", "T2", "pending")
	w.pass(3 * time.Minute)
	w.tick()
	w.want("chart", "T2", "waiting") // once more
	w.pass(3 * time.Minute)
	w.tick()
	w.want("chart", "T2", "already") // it did have it
}

// An old correction that got stuck must never land on top of a newer one.
func TestOlderVersionNeverWins(t *testing.T) {
	w := newWorld(t)
	rec := sampleRecord(t)
	w.save(rec, 0)
	w.tick()
	trouble := pretend.WebError
	w.state.Trouble = func(string) pretend.Trouble { return trouble }
	rec["dAgency"].(map[string]any)["dAgency.03"] = "Second name"
	w.save(rec, 1)
	w.tick()
	w.want("agency", "BAY", "waiting")
	rec["dAgency"].(map[string]any)["dAgency.03"] = "Third name"
	w.save(rec, 2)
	trouble = pretend.None
	for range 6 {
		w.pass(time.Hour)
		w.tick()
	}
	k := w.state.Kept()
	if len(k) != 1 || !bytes.Contains(k[0].Payload, []byte("Third name")) || k[0].Copies != 2 {
		t.Fatalf("the state has %d copies of %d", k[0].Copies, len(k))
	}
}

func TestDeadlinesAndEmptyMonths(t *testing.T) {
	w := newWorld(t)
	w.save(sampleRecord(t), 0)
	w.state.Trouble = func(string) pretend.Trouble { return pretend.WebError }
	w.chart.put("T1", "2025-12-05", "one")
	w.chart.put("T2", "2026-02-05", "two")
	w.tick()
	w.pass(80 * 24 * time.Hour) // 2026-03-31
	w.tick()
	o := w.call("GET", "/overview", nil, 200)
	due := o["due"].([]any)
	if len(due) != 1 || due[0].(map[string]any)["trip_id"] != "T1" || due[0].(map[string]any)["days_left"].(float64) != -26 {
		t.Fatalf("due %v", due)
	}
	p := o["places"].([]any)[0].(map[string]any)
	if p["trouble"] == "" || p["trouble_since"] == nil {
		t.Fatalf("the trouble is not told: %v", p)
	}
	if m := fmt.Sprint(p["months_without_runs"]); m != "[2026-01]" {
		t.Fatalf("months %v", m)
	}
	w.call("PUT", "/places/"+w.place+"/empty-months/2026-01", map[string]any{"note": "told them on the web page"}, 200)
	if m := w.call("GET", "/overview", nil, 200)["places"].([]any)[0].(map[string]any)["months_without_runs"].([]any); len(m) != 0 {
		t.Fatalf("months %v", m)
	}
}

func TestStateSetupFile(t *testing.T) {
	w := newWorld(t)
	f, err := os.ReadFile("../tools/nemsis-files/Compliance/Pre-Testing/xml/full/2026-STATE-1_v351.xml")
	if err != nil {
		t.Fatal(err)
	}
	f = []byte(strings.Replace(string(f), "<sState.01>10<", "<sState.01>48<", 1))
	w.call("POST", "/setup", []byte("<StateDataSet/>"), 400)
	s := w.call("POST", "/setup", f, 200)["setup"].(map[string]any)
	if s["state"] != "48" || len(s["questions"].([]any)) == 0 || len(s["levels"].([]any)) == 0 {
		t.Fatalf("%v", s)
	}
	out := w.save(sampleRecord(t), 0)
	ours := 0
	for _, p := range out["problems"].([]any) {
		if p.(map[string]any)["rule"] == "ours" {
			ours++
		}
		if p.(map[string]any)["level"] == "error" {
			t.Errorf("a state's wishes should not stop a file: %v", p)
		}
	}
	if ours == 0 {
		t.Fatal("the state's wishes were not looked at")
	}
	w.tick()
	w.want("agency", "BAY", "accepted")
	if k := w.state.Kept(); !bytes.Contains(k[0].Payload, []byte("dCustomConfiguration.CustomGroup")) {
		t.Fatal("the state's own questions are not in the file")
	}
}

func TestFillFromCharting(t *testing.T) {
	w := newWorld(t)
	a := w.call("GET", "/record", nil, 200)
	if a["version"].(float64) != 0 || a["record"].(map[string]any)["dAgency"].(map[string]any)["dAgency.02"] != "000101" {
		t.Fatalf("a new agency should start from what charting knows: %v", a["record"])
	}
	f := w.call("GET", "/record/fill", nil, 200)
	if len(f["people"].([]any)) != 1 || len(f["vehicles"].([]any)) != 1 || len(f["call_signs"].([]any)) != 1 {
		t.Fatalf("%v", f)
	}
}

func TestOnlyThisComputerWithoutTheGate(t *testing.T) {
	w := newWorld(t)
	for name, change := range map[string]func(*http.Request){
		"another name": func(r *http.Request) { r.Host = "state.example.com" },
		"another page": func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		"cross-site":   func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		r, _ := http.NewRequest("POST", w.web.URL+"/api/agencies/BAY/places/"+w.place+"/resume", nil)
		change(r)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	// With the gate, nothing opens without its pass.
	file := filepath.Join(t.TempDir(), "public.txt")
	if err := os.WriteFile(file, []byte("k "+strings.Repeat("A", 43)+"=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LM_ACCESS_KEYS", file)
	h := httptest.NewServer(w.s.Handler())
	defer h.Close()
	for _, p := range []string{"/", "/api/agencies", "/api/agencies/BAY/record", "/api/dictionary"} {
		res, err := http.Get(h.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Errorf("%s: %d without a pass", p, res.StatusCode)
		}
	}
}

// Weeks of bad days: lost requests, lost answers, a busy service, a program that is
// killed in the middle, corrections all the while. In the end the state has to hold the
// newest copy of every chart, and this program has to know it.
func TestBadWeeks(t *testing.T) {
	seeds := 6
	if testing.Short() {
		seeds = 1
	}
	for n := range seeds {
		seed := uint64(time.Now().UnixNano()) + uint64(n)
		if s := os.Getenv("SEED"); s != "" {
			fmt.Sscan(s, &seed) //nolint:errcheck // a wrong seed is seen at once
		}
		t.Run(fmt.Sprint(seed), func(t *testing.T) { badWeeks(t, seed) })
	}
}

func badWeeks(t *testing.T, seed uint64) {
	w := newWorld(t)
	r := rand.New(rand.NewPCG(seed, 7))
	var mu sync.Mutex // the state answers on other goroutines
	roll := func(n int) int { mu.Lock(); defer mu.Unlock(); return r.IntN(n) }
	bad := true
	var kill context.CancelFunc
	w.state.Slow = func() time.Duration {
		if roll(3) > 0 {
			return 0
		}
		return time.Duration(roll(600)) * time.Second
	}
	w.state.Trouble = func(kind string) pretend.Trouble {
		if !bad {
			return pretend.None
		}
		if roll(40) == 0 && kill != nil {
			kill() // the program stops while the state is working
		}
		if roll(3) > 0 {
			return pretend.None
		}
		return pretend.Trouble(1 + roll(7))
	}
	rec := sampleRecord(t)
	w.save(rec, 0)
	version, trips, corrections := 1, 0, 0
	for range 400 {
		switch roll(10) {
		case 0, 1:
			trips++
			w.chart.put(fmt.Sprintf("T%03d", trips), w.clock().Format(time.DateOnly), fmt.Sprint("first ", trips))
		case 2:
			if trips > 0 {
				corrections++
				id := fmt.Sprintf("T%03d", 1+roll(trips))
				w.chart.put(id, w.chart.trips[id].date, fmt.Sprint("correction ", corrections))
			}
		case 3:
			if roll(5) == 0 {
				rec["dAgency"].(map[string]any)["dAgency.03"] = fmt.Sprint("Name ", version)
				w.save(rec, version)
				version++
			}
		case 4:
			w.chart.mu.Lock()
			w.chart.down = roll(3) == 0
			w.chart.mu.Unlock()
		}
		ctx, stop := context.WithCancel(context.Background())
		mu.Lock()
		kill = stop
		mu.Unlock()
		w.s.Tick(ctx) //nolint:errcheck // these are the bad weeks
		stop()
		w.pass(time.Duration(roll(3600)) * time.Second)
	}
	w.chart.down = false
	mu.Lock()
	bad, kill = false, nil
	mu.Unlock()
	for range 60 { // the good days after
		w.tick()
		w.pass(time.Hour)
	}
	for _, kind := range []string{"chart", "agency"} {
		for id, st := range w.statuses(kind) {
			if st != "accepted" && st != "already" {
				t.Errorf("%s %s ended as %s", kind, id, st)
			}
		}
	}
	if n := len(w.statuses("chart")); n != trips {
		t.Errorf("%d of %d charts were ever in line", n, trips)
	}
	kept := map[string]string{}
	for _, k := range w.state.Kept() {
		kept[k.Key] = k.Hash
	}
	if len(kept) != trips+1 {
		t.Errorf("the state has %d files, wanted %d", len(kept), trips+1)
	}
	for _, x := range w.chart.trips {
		f := w.chart.file(x)
		f = f[strings.Index(f, "<EMSDataSet"):]
		sum := sha256.Sum256([]byte(f))
		if kept[x.uuid] != hex.EncodeToString(sum[:]) {
			t.Errorf("the state does not have the newest %s", x.id)
		}
	}
	for _, k := range w.state.Kept() {
		if k.Kind == "agency" && version > 1 && !bytes.Contains(k.Payload, []byte(fmt.Sprint("Name ", version-1))) {
			t.Error("the state has old agency data")
		}
	}
	p := w.call("GET", "/places", nil, 200)["places"].([]any)[0].(map[string]any)
	if p["stopped"] != "" {
		t.Errorf("stopped: %v", p["stopped"])
	}
	codes := []string{}
	for c, n := range w.state.Codes {
		codes = append(codes, fmt.Sprintf("%d:%d", c, n))
	}
	slices.Sort(codes)
	t.Logf("%d charts, %d corrections, %d agency versions, requests %v, answers %v", trips, corrections, version, w.state.Asked, codes)
}

// An agency near a border reports to two states. Trouble at one must not hold up the other.
func TestTwoStates(t *testing.T) {
	w := newWorld(t)
	w.save(sampleRecord(t), 0)
	two := &pretend.Server{Users: map[string]string{"bay2": "other"}, NeedsAgency: true, Now: w.clock, Checker: w.state.Checker}
	h := httptest.NewServer(two)
	defer h.Close()
	w.call("POST", "/places", map[string]any{"state": "22", "name": "Louisiana (made up)", "url": h.URL, "username": "bay2", "password": "other", "organization": "LA-9", "schema_version": "3.5.1", "active": true, "send_charts": true, "send_agency_data": true, "from_date": "2026-01-06", "days_allowed": 30, "report_empty_months": false}, 200)
	w.state.Trouble = func(string) pretend.Trouble { return pretend.WebError }
	w.chart.put("T1", "2026-01-05", "one")
	w.chart.put("T2", "2026-01-07", "two")
	w.tick()
	if a, b := len(w.state.Kept()), len(two.Kept()); a != 0 || b != 2 { // the agency's data and T2; T1 is from before it began there
		t.Fatalf("the first has %d, the second %d", a, b)
	}
	w.state.Trouble = nil
	w.pass(time.Hour)
	w.tick()
	if a, b := len(w.state.Kept()), len(two.Kept()); a != 3 || b != 2 {
		t.Fatalf("the first has %d, the second %d", a, b)
	}
}

func TestOddRequests(t *testing.T) {
	w := newWorld(t)
	rec := sampleRecord(t)
	rec["dAgency"].(map[string]any)["dAgency.03"] = "Bay\x00line"
	w.save(rec, 0)
	if n := w.call("GET", "/record", nil, 200)["name"]; n != "Bayline" {
		t.Errorf("name %q", n)
	}
	for _, x := range []struct {
		method, path string
		in           any
		want         int
	}{
		{"GET", "/sends?subject=%00", nil, 400}, {"GET", "/sends/a%00b", nil, 400}, {"GET", "/sends/x", nil, 404}, {"GET", "/sends/999", nil, 404}, {"GET", "/sends?before=x", nil, 400},
		{"GET", "/record/versions/9", nil, 404}, {"GET", "/record/versions/x", nil, 404},
		{"PUT", "/record", []byte(`{"version":1}`), 400}, {"PUT", "/record", []byte(`{"version":1,"record":[]}`), 400}, {"PUT", "/record", []byte(`{"nothing":1}`), 400}, {"PUT", "/record", []byte(`words`), 400}, {"PUT", "/record", []byte{0xff}, 400},
		{"POST", "/record/check", []byte(`{"record":null}`), 200}, {"POST", "/record/check", []byte(`{"record":{"x":1,"dAgency":[1,"a",null],"dContact":{"dContact.ContactInfoGroup":{"a":{}}},"dVehicle":"no"}}`), 200},
		{"PUT", "/places/nothing", map[string]any{"state": "48", "url": "https://x.example/", "username": "a", "organization": "b", "schema_version": "3.5.1", "from_date": "2026-01-01", "days_allowed": 90}, 404},
		{"PUT", "/places/" + w.place + "/empty-months/13-2026", map[string]any{"note": ""}, 400},
		{"POST", "/setup", []byte("<DEMDataSet/>"), 400},
	} {
		w.call(x.method, x.path, x.in, x.want)
	}
	res, err := http.Get(w.web.URL + "/api/agencies/NOBODY/record")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Errorf("an agency that is not here: %d", res.StatusCode)
	}
	if len(w.logs) > 0 {
		t.Errorf("server errors: %v", w.logs)
	}
}
