package api

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/dispatch/core"
	"loadedmile/dispatch/pass"
	"loadedmile/dispatch/sim"
)

// office is a dispatch with the sample agencies, in a schema of its own, so it can run
// beside the tests in core.
func office(t *testing.T) *core.Service {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	if !strings.Contains(url, "test") {
		t.Fatal("TEST_DATABASE_URL must name a database with 'test' in it, because the tests wipe it")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = "door_test"
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	for _, q := range []string{"DROP SCHEMA IF EXISTS door_test CASCADE", "CREATE SCHEMA door_test"} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	s := core.New(db)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := sim.Seed(ctx, s, time.Now().AddDate(0, 0, -1)); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestBehindTheGate(t *testing.T) {
	s := office(t)
	pub, key, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const program = "made-up-program-key-0123456789"
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_DISPATCH_KEY", program)
	h := Handler(s)
	list, err := s.Agencies(context.Background())
	if err != nil || len(list) < 2 {
		t.Fatal(list, err)
	}
	mine, theirs := list[0].AgencyID, list[1].AgencyID

	if _, err := s.DB.Exec(context.Background(), `INSERT INTO staff (staff_id,agency_id,name,role,cert) VALUES ('DSP-REAL',$1,'Rae Real (made up)','dispatcher','NONE')`, mine); err != nil {
		t.Fatal(err)
	}
	type may = map[string][]string
	ask := func(by ed25519.PrivateKey, part, method, at, body string, m may, basic string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(method, at, strings.NewReader(body))
		r.Header.Set("X-User-Id", "DSP-FORGED") // what the browser claims counts for nothing
		if m != nil {
			r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: part, UserID: "DSP-REAL", Name: "Rae Real (made up)", May: m, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "K1", by))
		}
		if basic != "" {
			r.SetBasicAuth("crew", basic)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	board := "/api/agencies/" + mine + "/board"
	job := may{mine: {look, work}}
	for _, c := range []struct {
		name         string
		by           ed25519.PrivateKey
		part, method string
		at, body     string
		m            may
		basic        string
		want         int
	}{
		{"no pass", key, "dispatch", "GET", board, "", nil, "", 401},
		{"no pass, first page", key, "dispatch", "GET", "/", "", nil, "", 401},
		{"no pass, health", key, "dispatch", "GET", "/healthz", "", nil, "", 200},
		{"someone else's signature", other, "dispatch", "GET", board, "", job, "", 401},
		{"a pass for another part", key, "workspace", "GET", board, "", job, "", 401},
		{"own agency", key, "dispatch", "GET", board, "", job, "", 200},
		{"another agency", key, "dispatch", "GET", "/api/agencies/" + theirs + "/board", "", job, "", 403},
		{"another agency, change", key, "dispatch", "POST", "/api/agencies/" + theirs + "/autopilot", `{"on":false}`, job, "", 403},
		{"look only, change", key, "dispatch", "POST", "/api/agencies/" + mine + "/autopilot", `{"on":false}`, may{mine: {look}}, "", 403},
		{"look only, look", key, "dispatch", "GET", "/api/agencies/" + mine + "/repeats", "", may{mine: {look}}, "", 200},
		{"a biller reads the billing list", key, "dispatch", "GET", "/api/agencies/" + mine + "/billing?from=2026-01-01&to=2026-01-31", "", may{mine: {"trips.look"}}, "", 200},
		{"a biller reads the board", key, "dispatch", "GET", board, "", may{mine: {"trips.look"}}, "", 403},
		{"a crew reports a step", key, "dispatch", "POST", "/api/agencies/" + mine + "/trips/NONE/status", `{"status":"en_route"}`, may{mine: {step}}, "", 404},
		{"a crew cancels", key, "dispatch", "POST", "/api/agencies/" + mine + "/trips/NONE/cancel", `{"reason":"x"}`, may{mine: {step}}, "", 403},
		{"a person sets a claim", key, "dispatch", "POST", "/api/agencies/" + mine + "/trips/NONE/claim", `{"claim_id":"x"}`, may{"*": {look, work}}, "", 403},
		{"a program", key, "dispatch", "GET", "/api/agencies/" + theirs + "/board", "", nil, program, 200},
		{"a program with a wrong key", key, "dispatch", "GET", board, "", nil, program + "x", 401},
		{"a browser that also sends a program key", key, "dispatch", "GET", "/api/agencies/" + theirs + "/board", "", job, program, 403},
	} {
		if code, out := ask(c.by, c.part, c.method, c.at, c.body, c.m, c.basic); code != c.want {
			t.Errorf("%s: %d, want %d: %.200s", c.name, code, c.want, out)
		}
	}

	var a struct {
		Agencies []core.Agency     `json:"agencies"`
		You      map[string]string `json:"you"`
	}
	_, out := ask(key, "dispatch", "GET", "/api/agencies", "", job, "")
	if json.Unmarshal([]byte(out), &a); len(a.Agencies) != 1 || a.Agencies[0].AgencyID != mine || a.You["name"] != "Rae Real (made up)" {
		t.Error("the list of agencies has to be the person's own:", out)
	}
	if code, out := ask(key, "dispatch", "POST", "/api/agencies/"+mine+"/autopilot", `{"on":false}`, job, ""); code != 200 {
		t.Fatal(code, out)
	}
	var by string
	if err := s.DB.QueryRow(context.Background(), `SELECT string_agg(e::text, ' ') FROM events e WHERE agency_id=$1 AND e::text LIKE '%utopilot%'`, mine).Scan(&by); err != nil || !strings.Contains(by, "DSP-REAL") || strings.Contains(by, "DSP-FORGED") {
		t.Errorf("the history has to name the person in the pass: %q %v", by, err)
	}
}

// Every route is asked for with nothing but the right to look, so a new one that
// changes something cannot slip in as a look.
func TestOnlyLooksAreLooks(t *testing.T) {
	p := &pass.Pass{May: map[string][]string{"A": {look}}}
	b, err := os.ReadFile("api.go")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for line := range strings.Lines(string(b)) {
		_, rest, ok := strings.Cut(line, `on("`)
		if !ok {
			continue
		}
		n++
		method, _, _ := strings.Cut(rest, " ")
		route := method + " /api/agencies/{agency_id}"
		if may(p, route+"/made-up", "A") != (method == "GET") {
			t.Error(line)
		}
	}
	if n < 20 {
		t.Errorf("only %d routes were found", n)
	}
}

// The gate may start after dispatch, and may change its key. Until its keys are there,
// nobody comes in.
func TestKeysThatComeLater(t *testing.T) {
	file := filepath.Join(t.TempDir(), "public.txt")
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_DISPATCH_KEY", "short")
	pub, key, _ := ed25519.GenerateKey(nil)
	h := doorFrom().guard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	ask := func(basic string) int {
		r := httptest.NewRequest("GET", "/api/agencies", nil)
		if basic != "" {
			r.SetBasicAuth("crew", basic)
		} else {
			r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "dispatch", UserID: "x", Method: "GET", Path: "/api/agencies", Expires: time.Now().Add(pass.Life).Unix()}, "K1", key))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if a, b := ask(""), ask("short"); a != 401 || b != 401 {
		t.Errorf("without the gate's keys, or with a short key: %d %d", a, b)
	}
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // it looks at most once a second
	if code := ask(""); code != 200 {
		t.Errorf("once the keys are there: %d", code)
	}
}

// Found by the stress part: each of these once gave "something went wrong", or an answer to a page on another site.
func TestWhatTheDoorRefuses(t *testing.T) {
	s := office(t)
	h := Handler(s)
	call := func(host, method, path, user, body string) (int, string) {
		r := httptest.NewRequest(method, "http://"+host+"/", strings.NewReader(body))
		r.URL.Path, _, _ = strings.Cut(path, "?")
		_, r.URL.RawQuery, _ = strings.Cut(path, "?")
		r.Header.Set("X-User-Id", user)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	list, err := s.Agencies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a := "/api/agencies/" + list[0].AgencyID
	var boss string
	if err := s.DB.QueryRow(context.Background(), `SELECT staff_id FROM staff WHERE agency_id=$1 AND role='dispatcher' AND active LIMIT 1`, list[0].AgencyID).Scan(&boss); err != nil {
		t.Fatal(err)
	}
	const me = "127.0.0.1:8090"
	for _, c := range []struct {
		host, method, path, user, body string
		want                           int
	}{
		{"evil.example", "GET", a + "/board", "x", "", 403},
		{"127.0.0.1.evil.example:8090", "GET", a + "/board", "x", "", 403},
		{"localhost:8090", "GET", a + "/board", "x", "", 200},
		{"[::1]:8090", "GET", a + "/board", "x", "", 200},
		{"192.168.1.20:8090", "GET", a + "/board", "x", "", 200},
		{me, "GET", a + "/trips/a\x00b", "x", "", 400},
		{me, "GET", a + "/board?date=%00", "x", "", 400},
		{me, "GET", a + "/trips/a\xff", "x", "", 400},
		{me, "POST", a + "/trips", "x\x00", "{}", 400},
		{me, "POST", a + "/trips", "x", `{"reason":"a\u0000b"}`, 400},
		{me, "POST", a + "/trips", "x", "{\"reason\":\"a\xffb\"}", 400},
		{me, "POST", a + "/authorizations", boss, `{"trips_allowed":99999999999}`, 400},
		{me, "POST", a + "/trips", boss, `{"priority":"emergency","level":"ALS","new_origin":{"name":"x","kind":"scene","address":"x","lat":1e300,"lon":5},"destination_id":"x"}`, 400},
	} {
		if got, body := call(c.host, c.method, c.path, c.user, c.body); got != c.want {
			t.Errorf("%s %s %q %q: %d %s, want %d", c.host, c.method, c.path, c.body, got, body, c.want)
		}
	}
	if _, body := call(me, "POST", a+"/trips", "x", `{"reason":"a\\u0000b"}`); strings.Contains(body, "bad_text") { // only a backslash and letters
		t.Error(body)
	}
}
