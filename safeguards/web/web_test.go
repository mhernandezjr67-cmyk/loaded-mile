package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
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

	"loadedmile/safeguards/door"
	"loadedmile/safeguards/fake"
	"loadedmile/safeguards/pass"
	"loadedmile/safeguards/read"
	"loadedmile/safeguards/store"
)

const program = "made-up-program-key-0123456789"

type obj = map[string]any
type may = map[string][]string

var (
	boss    = may{"*": {manage, look}}
	auditor = may{"*": {look}}
)

type office struct {
	*testing.T
	s   *store.Store
	h   http.Handler
	key ed25519.PrivateKey
	mu  sync.Mutex
	now time.Time
}

func open(t *testing.T) *office {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	o := &office{T: t, now: time.Date(2027, 3, 1, 18, 0, 0, 0, time.UTC)}
	for i := range 3 { // the tables are made again without harm
		s, err := store.Open(ctx, dsn, "")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := s.DB.Exec(ctx, "DROP SCHEMA safeguards CASCADE"); err != nil {
				t.Fatal(err)
			}
		}
		if i < 2 {
			s.DB.Close()
		}
		o.s = s
	}
	t.Cleanup(o.s.DB.Close)
	o.s.Now = func() time.Time { o.mu.Lock(); defer o.mu.Unlock(); return o.now }
	pub, key, _ := ed25519.GenerateKey(nil)
	o.key = key
	file := filepath.Join(t.TempDir(), "public.txt")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_SAFEGUARDS_KEY", program)
	o.h = (&Server{Store: o.s, Door: door.FromEnv("safeguards", "LM_SAFEGUARDS_KEY")}).Handler()
	return o
}

func (o *office) wait(d time.Duration) { o.mu.Lock(); o.now = o.now.Add(d); o.mu.Unlock() }

func (o *office) ask(who string, m may, method, at string, in any, change ...func(*http.Request)) (int, map[string]any, string) {
	o.Helper()
	var b []byte
	switch x := in.(type) {
	case nil:
	case string:
		b = []byte(x)
	default:
		b, _ = json.Marshal(in)
	}
	r := httptest.NewRequest(method, at, bytes.NewReader(b))
	r.Host = "127.0.0.1:8380"
	r.Header.Set("Content-Type", "application/json")
	if who == "program" {
		r.SetBasicAuth("rounds", program)
	} else if m != nil {
		r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "safeguards", UserID: who, Name: who, May: m, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "K1", o.key))
	}
	for _, f := range change {
		f(r)
	}
	w := httptest.NewRecorder()
	o.h.ServeHTTP(w, r)
	out := map[string]any{}
	json.Unmarshal(w.Body.Bytes(), &out) //nolint:errcheck // pages are not JSON
	return w.Code, out, w.Body.String()
}

func (o *office) want(what string, code int, who string, m may, method, at string, in any, words ...string) map[string]any {
	o.Helper()
	got, out, text := o.ask(who, m, method, at, in)
	if got != code {
		o.Errorf("%s: got %d, want %d: %.300s", what, got, code, text)
	}
	for _, w := range words {
		if !strings.Contains(text, w) {
			o.Errorf("%s: %q is not in %.500s", what, w, text)
		}
	}
	return out
}

var risk = obj{"what": "Fire", "likely": 1, "harm": 3, "state": "reduced", "now": "Copies"}

func TestWhoMayDoWhat(t *testing.T) {
	o := open(t)
	reads := []string{"/v1/me", "/v1/view", "/v1/todo", "/v1/days", "/v1/entries/risk/R-AAAAAAAA", "/v1/days/2027-03-01"}
	for name, m := range map[string]may{"nobody": nil, "a biller of everything": {"*": {"bills.look", "bills.work", "trips.look", "mail.look"}}, "a manager of one agency": {"BAY": {manage, look}}, "an auditor of one agency": {"BAY": {look}}} {
		code := 403
		if m == nil {
			code = 401
		}
		for _, at := range reads {
			o.want(name+" "+at, code, "x", m, "GET", at, nil)
		}
		o.want(name+" writes", code, "x", m, "POST", "/v1/entries/risk", obj{"doc": risk})
		o.want(name+" asks again", code, "x", m, "POST", "/v1/again", obj{})
	}
	o.want("an auditor reads", 200, "Aud", auditor, "GET", "/v1/view", nil, `"points"`)
	o.want("an auditor writes", 403, "Aud", auditor, "POST", "/v1/entries/risk", obj{"doc": risk})
	o.want("the boss writes", 200, "Boss", boss, "POST", "/v1/entries/risk", obj{"doc": risk, "by": "Somebody Else"}, `"by":"Boss"`)
	o.want("a program counts", 200, "program", nil, "GET", "/v1/todo", nil, `"to_do"`)
	o.want("a program reads", 403, "program", nil, "GET", "/v1/view", nil)
	o.want("a program writes", 403, "program", nil, "POST", "/v1/entries/risk", obj{"doc": risk})
	for what, f := range map[string]func(*http.Request){"another host name": func(r *http.Request) { r.Host = "evil.example" }, "another web site": func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, "a form": func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }} {
		if code, _, _ := o.ask("Boss", boss, "POST", "/v1/entries/risk", obj{"doc": risk}, f); code != 403 && code != 415 {
			t.Errorf("%s: %d", what, code)
		}
	}
	if code, _, _ := o.ask("Boss", boss, "GET", "/", nil); code != 200 {
		t.Error("the page:", code)
	}
}

func TestEntries(t *testing.T) {
	o := open(t)
	post := func(what string, code int, kind string, version int, doc any, words ...string) obj {
		t.Helper()
		return o.want(what, code, "Boss", boss, "POST", "/v1/entries/"+kind, obj{"version": version, "doc": doc}, words...)
	}
	id := post("new", 200, "risk", 0, risk, `"version":1`)["id"].(string)
	with := func(more obj) obj {
		x := obj{"id": id}
		for k, v := range risk {
			x[k] = v
		}
		for k, v := range more {
			x[k] = v
		}
		return x
	}
	post("a number of one's own", 400, "risk", 0, with(nil), "gets its number here")
	post("changed", 200, "risk", 1, with(obj{"harm": 2}), `"version":2`)
	post("from an old page", 409, "risk", 1, with(obj{"harm": 1}), "Somebody else")
	post("from a page of the future", 409, "risk", 7, with(nil))
	post("one that is not there", 404, "risk", 1, with(obj{"id": "R-AAAAAAAA"}))
	post("a strange number", 400, "risk", 1, with(obj{"id": "../x"}))
	post("another list", 404, "device", 2, obj{"id": id, "kind": "phone", "name": "n", "got_on": "2027-01-01"})
	post("no such list", 404, "secrets", 0, obj{})
	post("an unknown field", 400, "risk", 0, obj{"what": "x", "color": "red"}, "color")
	post("a zero byte", 400, "risk", 0, with(obj{"id": "", "what": "a\x00b"}))
	post("words for a number", 400, "risk", 0, with(obj{"id": "", "harm": "big"}))
	o.want("half a request", 400, "Boss", boss, "POST", "/v1/entries/risk", `{"doc":`)
	o.want("too much", 413, "Boss", boss, "POST", "/v1/entries/risk", `{"doc":"`+strings.Repeat("x", 2<<20)+`"}`)
	h := o.want("its past", 200, "Aud", auditor, "GET", "/v1/entries/risk/"+id, nil, `"version":2`, `"version":1`, `"harm":3`)
	if n := len(h["versions"].([]any)); n != 2 {
		t.Error(n, "versions")
	}
	r := post("a round", 200, "round", 0, obj{"duty": "walk", "on": "2027-03-01", "note": "All well."})["id"]
	post("a round changed afterwards", 409, "round", 1, obj{"id": r, "duty": "walk", "on": "2027-02-01", "note": "All well."}, "stays as it was written")
	post("tomorrow's round", 400, "round", 0, obj{"duty": "walk", "on": "2027-03-02", "note": "x"}, "still to come")
	post("a decision", 200, "decision", 0, obj{"id": "164.308(a)(4)(ii)(A)", "choice": "not_us", "words": "We have none."})
	post("the same decision as if it were new", 409, "decision", 0, obj{"id": "164.308(a)(4)(ii)(A)", "choice": "done", "words": "x"})
	post("the settings", 200, "company", 0, obj{"company": "C", "official": "O", "since": "2027-02-01", "courses": []string{"a"}, "again_days": 365, "new_days": 30, "every": obj{}, "who": obj{}})
	v := o.want("all of it", 200, "Boss", boss, "GET", "/v1/view", nil, "We have none.")["view"].(obj)
	if v["counts"].(obj)["decided"] != 1.0 {
		t.Error(v["counts"])
	}
	if _, err := o.s.DB.Exec(t.Context(), "INSERT INTO safeguards.entries (at, by, kind, id, version, doc) VALUES (now(), 'x', 'riddle', 'x', 1, '{}')"); err != nil {
		t.Fatal(err)
	}
	o.want("an entry nobody understands stops the page instead of being left out", 500, "Boss", boss, "GET", "/v1/view", nil)
}

// Nobody can take anything away, not even with the database's own words.
func TestNothingIsTakenAway(t *testing.T) {
	o := open(t)
	if err := fake.Demo(t.Context(), o.s); err != nil {
		t.Fatal(err)
	}
	if err := read.Close(t.Context(), o.s); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"entries", "proofs", "days"} {
		for _, q := range []string{"UPDATE safeguards.%s SET at = now()", "DELETE FROM safeguards.%s", "TRUNCATE safeguards.%s"} {
			if _, err := o.s.DB.Exec(t.Context(), fmt.Sprintf(q, table)); err == nil || !strings.Contains(err.Error(), "only added to") {
				t.Errorf(q+": %v", table, err)
			}
		}
	}
	if err := fake.Demo(t.Context(), o.s); err == nil {
		t.Error("made-up entries were mixed into a database in use")
	}
}

func TestTwentyPeopleAtOnce(t *testing.T) {
	o := open(t)
	id := o.want("new", 200, "Boss", boss, "POST", "/v1/entries/risk", obj{"doc": risk})["id"]
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := map[int]int{}
	for i := range 20 {
		wg.Go(func() {
			code, _, _ := o.ask("Boss", boss, "POST", "/v1/entries/risk", obj{"version": 1, "doc": obj{"id": id, "what": fmt.Sprint("Fire ", i), "likely": 1, "harm": 3, "state": "reduced", "now": "x"}})
			mu.Lock()
			won[code]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if won[200] != 1 || won[409] != 19 {
		t.Error(won)
	}
}

// An old day stays as it was seen on that day, whatever is written down later.
func TestOldDays(t *testing.T) {
	o := open(t)
	if err := fake.Demo(t.Context(), o.s); err != nil {
		t.Fatal(err)
	}
	if err := read.Close(t.Context(), o.s); err != nil {
		t.Fatal(err)
	}
	was := fmt.Sprint(o.want("the day", 200, "Aud", auditor, "GET", "/v1/days/2027-03-01", nil)["counts"])
	o.want("new", 200, "Boss", boss, "POST", "/v1/entries/decision", obj{"doc": obj{"id": "164.310(d)(2)(iii)", "choice": "instead", "words": "x"}})
	if err := read.Close(t.Context(), o.s); err != nil {
		t.Error("the same day again:", err)
	}
	if now := fmt.Sprint(o.want("the same day", 200, "Aud", auditor, "GET", "/v1/days/2027-03-01", nil)["counts"]); now != was {
		t.Error(was, "became", now)
	}
	o.wait(24 * time.Hour)
	if err := read.Close(t.Context(), o.s); err != nil {
		t.Fatal(err)
	}
	o.want("both days", 200, "Aud", auditor, "GET", "/v1/days", nil, "2027-03-01", "2027-03-02")
	o.want("from the second", 200, "Aud", auditor, "GET", "/v1/days?from=2027-03-02", nil, "2027-03-02")
	o.want("a day before", 404, "Aud", auditor, "GET", "/v1/days/2026-01-01", nil)
}

// What the other parts say is believed only when it makes sense, and only for two days.
func TestTheOtherParts(t *testing.T) {
	o := open(t)
	var mu sync.Mutex
	say := map[string]func(http.ResponseWriter, *http.Request){}
	good := map[string]string{
		"/v1/proof":    `{"at":"2027-03-01T18:00:00Z","people":[{"user_id":"own","name":"Own Er","state":"active","grants":[{"role":"owner","agency_id":"*"}],"added_at":"2027-01-01T00:00:00Z","seen_at":"2027-03-01T00:00:00Z"}],"idle_minutes":15,"longest_hours":12,"log":{"lines":5,"sealed_at":"2027-03-01T17:59:00Z","checked":true}}`,
		"/status.json": `{"at":"2027-03-01T18:00:00Z","backup":{"ok":true,"lastGood":"2027-03-01T17:00:00Z"},"alertsTo":["email"]}`, "/v1/counts": `{"open":2,"late":0}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		f := say[r.URL.Path]
		mu.Unlock()
		if f != nil {
			f(w, r)
			return
		}
		_, key, _ := r.BasicAuth()
		if r.URL.Path == "/v1/proof" && r.Header.Get("Authorization") != "Bearer lm_made_up" || r.URL.Path == "/v1/counts" && key != program {
			w.WriteHeader(401)
			return
		}
		io.WriteString(w, good[r.URL.Path])
	}))
	defer srv.Close()
	from := read.From{Access: srv.URL, AccessKey: "lm_made_up", Ops: srv.URL + "/", Privacy: srv.URL, PrivacyKey: program, HTTP: &http.Client{Timeout: 300 * time.Millisecond}}
	found := func(id string) (string, string) {
		t.Helper()
		v := o.want("the page", 200, "Boss", boss, "GET", "/v1/view", nil)["view"].(obj)
		for _, c := range v["checks"].([]any) {
			if c.(obj)["id"] == id {
				return c.(obj)["state"].(string), c.(obj)["says"].(string)
			}
		}
		t.Fatal("no check", id)
		return "", ""
	}
	if s, says := found("backup"); s != "unknown" || says != "Not connected." {
		t.Error("before anything was asked:", s, says)
	}
	for what, f := range map[string]func(http.ResponseWriter, *http.Request){
		"did not take our key":     func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) },
		"answered with the number": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		"could not be read":        func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "<html>") },
		"has no":                   func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "{}") },
		"did not answer":           func(http.ResponseWriter, *http.Request) { time.Sleep(500 * time.Millisecond) },
	} {
		mu.Lock()
		say = map[string]func(http.ResponseWriter, *http.Request){"/v1/proof": f, "/status.json": f, "/v1/counts": f}
		mu.Unlock()
		if err := from.All(t.Context(), o.s, true); err == nil {
			t.Error(what, "was no error")
		}
		for _, id := range []string{"log_whole", "backup", "breaches"} {
			if s, says := found(id); s != "unknown" || !strings.Contains(says, what) {
				t.Errorf("%s, %s: %s %s", what, id, s, says)
			}
		}
	}
	mu.Lock()
	say = map[string]func(http.ResponseWriter, *http.Request){}
	mu.Unlock()
	if err := from.All(t.Context(), o.s, true); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"log_whole": "good", "backup": "good", "second_copy": "bad", "breaches": "good"} {
		if s, says := found(id); s != want {
			t.Error(id, s, says)
		}
	}
	// A part that is down for an hour is no trouble. After two days its last word is worth nothing.
	mu.Lock()
	say = map[string]func(http.ResponseWriter, *http.Request){"/status.json": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(502) }}
	mu.Unlock()
	o.wait(time.Hour)
	from.All(t.Context(), o.s, false) //nolint:errcheck // it is down
	if s, _ := found("backup"); s != "good" {
		t.Error("an hour later:", s)
	}
	o.wait(48 * time.Hour)
	if s, says := found("backup"); s != "unknown" || !strings.Contains(says, "Nothing was heard") {
		t.Error("two days later:", s, says)
	}
	from.PrivacyKey = "wrong"
	if err := from.All(t.Context(), o.s, false); err == nil || !strings.Contains(err.Error(), "privacy: it did not take our key") {
		t.Error("a wrong key:", err)
	}
}
