// Package attack breaks in. Each test is something a thief, a curious co-worker or a
// careless one would try, against the whole thing: real pages, real gate, real database.
package attack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/access/door"
	"loadedmile/access/gate"
	"loadedmile/access/hub"
	"loadedmile/access/pass"
)

const password = "seven green ladders"

// office is a running copy with made-up people and two pretend parts.
type office struct {
	t     *testing.T
	d     *door.Door
	dsn   string
	dir   string
	hub   string
	sites map[string]string
	keys  pass.Keys
	mu    sync.Mutex
	now   time.Time
	seen  []*http.Request // what reached the parts
	keeps bool            // the pretend work screen refuses requests without a pass
}

func (o *office) clock() time.Time { o.mu.Lock(); defer o.mu.Unlock(); return o.now }
func (o *office) wait(d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.now = o.now.Add(d)
}
func (o *office) last() *http.Request {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.seen) == 0 {
		return nil
	}
	return o.seen[len(o.seen)-1]
}
func (o *office) reached() int { o.mu.Lock(); defer o.mu.Unlock(); return len(o.seen) }

func (o *office) sql(as string, q string, args ...any) error {
	o.t.Helper()
	c, err := pgx.Connect(o.t.Context(), o.dsn)
	if err != nil {
		o.t.Fatal(err)
	}
	defer c.Close(context.Background())
	if _, err := c.Exec(o.t.Context(), "SET search_path = access"); err != nil {
		o.t.Fatal(err)
	}
	if as != "" {
		if _, err := c.Exec(o.t.Context(), "SET ROLE "+as); err != nil {
			o.t.Fatal(err)
		}
	}
	_, err = c.Exec(o.t.Context(), q, args...)
	return err
}

func (o *office) must(q string, args ...any) {
	o.t.Helper()
	if err := o.sql("", q, args...); err != nil {
		o.t.Fatal(err)
	}
}

func (o *office) count(q string, args ...any) (n int) {
	o.t.Helper()
	c, err := pgx.Connect(o.t.Context(), o.dsn)
	if err != nil {
		o.t.Fatal(err)
	}
	defer c.Close(context.Background())
	if err := c.QueryRow(o.t.Context(), strings.ReplaceAll(q, "access_log", "access.log"), args...).Scan(&n); err != nil {
		o.t.Fatal(err)
	}
	return
}

func open(t *testing.T) *office {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to an empty PostgreSQL database whose name ends in test")
	}
	if u, err := url.Parse(dsn); err != nil || !strings.HasSuffix(u.Path, "test") {
		t.Fatal("the database name has to end in test, because its tables are dropped")
	}
	o := &office{t: t, dsn: dsn, dir: t.TempDir(), sites: map[string]string{}, now: time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC), keeps: true}
	o.must("DROP SCHEMA IF EXISTS access CASCADE")
	if err := door.Migrate(t.Context(), dsn); err != nil {
		t.Fatal(err)
	}
	var err error
	if o.d, err = door.Open(t.Context(), dsn, o.dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(o.d.Close)
	o.d.Now = o.clock
	if o.keys, err = pass.ReadKeys(filepath.Join(o.dir, "keys", "public.txt")); err != nil {
		t.Fatal(err)
	}
	g := func(l ...string) (out []door.Grant) {
		for i := 0; i < len(l); i += 2 {
			out = append(out, door.Grant{Role: l[i], AgencyID: l[i+1]})
		}
		return
	}
	who := func(id string, gs []door.Grant, names ...door.PartName) door.Person {
		return door.Person{UserID: id, Name: "The " + id, Email: id + "@sample.example", Grants: gs, Names: names}
	}
	if err := o.d.Sample(t.Context(), password, []door.Agency{{AgencyID: "BAY", Name: "Bayline"}, {AgencyID: "CFA", Name: "Cedar Fork"}, {AgencyID: "MESA", Name: "Blue Mesa", Timezone: "America/Denver"}}, []door.Person{
		who("owner", g("owner", "*")), who("owner2", g("owner", "*")), who("biller", g("biller", "*")), who("part-biller", g("biller", "BAY")), who("auditor", g("auditor", "*")),
		who("manager", g("agency_manager", "BAY")), who("dispatcher", g("dispatcher", "BAY"), door.PartName{Part: "dispatch", AgencyID: "BAY", TheirID: "DSP-1"}), who("crew", g("crew", "BAY")), who("mesa-crew", g("crew", "MESA"))}); err != nil {
		t.Fatal(err)
	}
	from := func(r *http.Request) string {
		if x := r.Header.Get("X-Test-Address"); x != "" {
			return x
		}
		h, _, _ := net.SplitHostPort(r.RemoteAddr)
		return h
	}
	all, err := gate.Parts()
	if err != nil {
		t.Fatal(err)
	}
	h := &hub.Hub{Door: o.d, From: from, Public: o.keys, Web: os.DirFS("../web"), Sample: true}
	front := httptest.NewUnstartedServer(nil)
	h.Site = "http://" + front.Listener.Addr().String()
	o.hub, o.d.Hub = h.Site, h.Site
	for _, id := range []string{"workspace", "dispatch", "mailroom", "app"} {
		behind := httptest.NewServer(o.pretend(id))
		t.Cleanup(behind.Close)
		u, _ := url.Parse(behind.URL)
		s := httptest.NewUnstartedServer(nil)
		x, err := gate.New(&gate.Gate{Part: all[id], Door: o.d, To: u, Site: "http://" + s.Listener.Addr().String(), Hub: h.Site, From: from, Key: func(_, _, _ string) string { return "" }})
		if err != nil {
			t.Fatal(err)
		}
		s.Config.Handler = x
		s.Start()
		t.Cleanup(s.Close)
		o.sites[id] = x.Site
		h.Gates = append(h.Gates, x)
	}
	if front.Config.Handler, err = h.Handler(); err != nil {
		t.Fatal(err)
	}
	front.Start()
	t.Cleanup(front.Close)
	return o
}

// pretend is a part that believes whatever it is told, as the real ones do.
func (o *office) pretend(id string) http.Handler {
	m := http.NewServeMux()
	js := func(v any) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(v)
		}
	}
	html := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'")
		io.WriteString(w, "<!DOCTYPE html><html><head><title>"+id+"</title></head><body><h1>"+id+"</h1></body></html>")
	}
	row := func(a, t string) map[string]string {
		return map[string]string{"agency_id": a, "trip_id": t, "patient_name": "Secret, Patient"}
	}
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		// A part that was broken into tries to set the sign-in's cookies.
		for _, name := range []string{"lm_in_" + id, "lm_in", "lm_device", "__Host-lm_state_x", "lm_clients"} {
			w.Header().Add("Set-Cookie", name+"=planted; Path=/")
		}
		html(w, r)
	})
	switch id {
	case "workspace":
		m.HandleFunc("GET /api/inbox", js(map[string]any{"total": map[string]int{"items": 2}, "rows": []any{row("BAY", "T1"), row("BAY", "T2")}}))
		m.HandleFunc("GET /api/items/{id}", js(row("BAY", "T1")))
		m.HandleFunc("GET /api/trips/{a}/{t}", func(w http.ResponseWriter, r *http.Request) { js(row(r.PathValue("a"), r.PathValue("t")))(w, r) })
		m.HandleFunc("POST /api/changes", js(map[string]any{"changed": []any{row("BAY", "T1")}}))
	case "dispatch":
		m.HandleFunc("GET /api/agencies", js(map[string]any{"agencies": []any{map[string]string{"agency_id": "BAY"}, map[string]string{"agency_id": "CFA"}, map[string]string{"agency_id": "MESA"}}}))
		m.HandleFunc("GET /api/agencies/{a}/board", func(w http.ResponseWriter, r *http.Request) {
			js(map[string]any{"trips": []any{map[string]string{"trip_id": "T7", "patient": "Secret, Patient"}}})(w, r)
		})
		m.HandleFunc("GET /api/agencies/{a}/trips/{t}", js(map[string]any{"trip": "Secret, Patient"}))
		m.HandleFunc("POST /api/agencies/{a}/trips/{t}/{do}", js(map[string]bool{"ok": true}))
	case "mailroom":
		m.HandleFunc("GET /api/documents", js(map[string]any{"documents": []any{map[string]any{"match": row("CFA", "T9")}}}))
		m.HandleFunc("GET /api/documents/{id}", js(map[string]any{"match": row("CFA", "T9")}))
		m.HandleFunc("POST /api/documents/{id}/decision", func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			js(map[string]any{"match": row("CFA", "T9"), "got": json.RawMessage(b)})(w, r)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		keeps := o.keeps
		o.mu.Unlock()
		if (id == "workspace" || id == "mailroom") && keeps && r.URL.Path != "/healthz" {
			if _, err := pass.Check(r.Header.Get(pass.Header), id, r, o.keys, o.clock()); err != nil {
				w.WriteHeader(401)
				io.WriteString(w, `{"code":"no_pass"}`)
				return
			}
		}
		o.mu.Lock()
		o.seen = append(o.seen, r.Clone(context.Background()))
		o.mu.Unlock()
		m.ServeHTTP(w, r)
	})
}

// browser is one person's browser.
type browser struct {
	o       *office
	c       *http.Client
	address string
}

func (o *office) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{o, &http.Client{Jar: jar}, "10.0.0.1"}
}

type reply struct {
	code int
	body string
	at   *url.URL
	head http.Header
}

func (r reply) has(s string) bool { return strings.Contains(r.body, s) }

func (b *browser) do(method, at, body string, head ...string) reply {
	b.o.t.Helper()
	r, err := http.NewRequest(method, at, strings.NewReader(body))
	if err != nil {
		b.o.t.Fatal(err)
	}
	r.Header.Set("X-Test-Address", b.address)
	for i := 0; i < len(head); i += 2 {
		if head[i] == "Host" {
			r.Host = head[i+1]
		}
		r.Header.Set(head[i], head[i+1])
	}
	res, err := b.c.Do(r)
	if err != nil {
		b.o.t.Fatal(err)
	}
	defer res.Body.Close()
	x, _ := io.ReadAll(res.Body)
	return reply{res.StatusCode, string(x), res.Request.URL, res.Header}
}

// page opens a page, as when a link is clicked.
func (b *browser) page(at string) reply {
	b.o.t.Helper()
	return b.do("GET", at, "", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Site", "same-origin", "Accept", "text/html")
}

// data is what a page's own script asks for.
func (b *browser) data(method, at, body string, head ...string) reply {
	b.o.t.Helper()
	return b.do(method, at, body, append([]string{"Sec-Fetch-Mode", "cors", "Sec-Fetch-Site", "same-origin", "Content-Type", "application/json"}, head...)...)
}

func (b *browser) form(at string, f url.Values) reply {
	b.o.t.Helper()
	return b.do("POST", at, f.Encode(), "Content-Type", "application/x-www-form-urlencoded", "Sec-Fetch-Site", "same-origin", "Sec-Fetch-Mode", "navigate")
}

// code is what the person's phone shows now, one that has not been used.
func (o *office) code(who string) string {
	o.t.Helper()
	o.wait(31 * time.Second)
	l, err := o.d.SampleCodes(o.t.Context())
	if err != nil {
		o.t.Fatal(err)
	}
	for _, p := range l {
		if p.Email == who+"@sample.example" {
			return p.Code
		}
	}
	o.t.Fatalf("%s has no phone", who)
	return ""
}

func (b *browser) try(who, pw, code string) reply {
	b.o.t.Helper()
	return b.form(b.o.hub+"/signin", url.Values{"email": {who + "@sample.example"}, "password": {pw}, "code": {code}})
}

func (o *office) in(who string) *browser {
	o.t.Helper()
	b := o.browser()
	if r := b.try(who, password, o.code(who)); r.code != 200 || !r.has("Hello, The "+who) {
		o.t.Fatalf("%s could not sign in: %d %s", who, r.code, r.body)
	}
	return b
}

// into signs a person in and opens a part.
func (o *office) into(who, part string) *browser {
	o.t.Helper()
	b := o.in(who)
	if r := b.page(o.sites[part] + "/"); r.code != 200 || !r.has("<h1>"+part+"</h1>") {
		o.t.Fatalf("%s could not open %s: %d %s", who, part, r.code, r.body)
	}
	return b
}

var link = regexp.MustCompile(`http\S+link=\S+`)

func (o *office) letter(who string) string {
	o.t.Helper()
	l, err := o.d.Letters(o.t.Context(), who+"@sample.example", 1)
	if err != nil || len(l) == 0 {
		o.t.Fatalf("no letter for %s: %v", who, err)
	}
	return link.FindString(l[0].Body)
}

func want(t *testing.T, what string, r reply, code int, words ...string) {
	t.Helper()
	if r.code != code {
		t.Errorf("%s: got %d, want %d: %.300s", what, r.code, code, r.body)
	}
	for _, w := range words {
		if !r.has(w) {
			t.Errorf("%s: %q is not in %.400s", what, w, r.body)
		}
	}
	if code >= 400 && r.has("Secret, Patient") {
		t.Errorf("%s: a patient's name came through anyway", what)
	}
}

func say(f string, a ...any) string { return fmt.Sprintf(f, a...) }

// code2 works even when another person's secret cannot be read.
func (o *office) code2(who string) string {
	o.t.Helper()
	o.must("UPDATE people SET state = 'invited' WHERE user_id = 'auditor'")
	c := o.code(who)
	o.must("UPDATE people SET state = 'active' WHERE user_id = 'auditor'")
	return c
}
