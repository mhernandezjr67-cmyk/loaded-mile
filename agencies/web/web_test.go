package web

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/agencies/desk"
	"loadedmile/agencies/parts"
	"loadedmile/agencies/pass"
	"loadedmile/agencies/profile"
	"loadedmile/agencies/scratch"
)

const key = "a-made-up-key-for-this-test-only"

type site struct {
	*testing.T
	s    *desk.Service
	url  string
	sign ed25519.PrivateKey
}

var office = map[string][]string{"*": {"bills.look", "bills.work", "people.manage"}}

func (x *site) ok(err error) {
	x.Helper()
	if err != nil {
		x.Fatal(err)
	}
}

func open(t *testing.T) *site {
	x, ctx, dsn := &site{T: t}, context.Background(), scratch.DB(t)
	x.ok(desk.Migrate(ctx, dsn))
	f := filepath.Join(t.TempDir(), "setup.json")
	x.ok(os.WriteFile(f, []byte(`{"agencies": []}`), 0o600))
	var err error
	x.s, err = desk.Open(ctx, dsn, func() time.Time { return time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC) }, []*parts.Target{{Spec: parts.Specs[0], File: f, Now: time.Now}})
	x.ok(err)
	t.Cleanup(x.s.DB.Close)
	pub, sign, err := ed25519.GenerateKey(rand.Reader)
	x.ok(err)
	x.sign = sign
	srv := httptest.NewServer(New(x.s, pass.Keys{"k1": pub}, nil, key))
	t.Cleanup(srv.Close)
	x.url = srv.URL
	return x
}

func (x *site) do(who, method, path string, may map[string][]string, form url.Values) (int, string) {
	x.Helper()
	q, err := http.NewRequest(method, x.url+path, strings.NewReader(form.Encode()))
	x.ok(err)
	if method == "POST" {
		q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: Part, UserID: who, Name: "Person " + who, May: may, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", x.sign))
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := c.Do(q)
	x.ok(err)
	return x.read(r)
}

func (x *site) read(r *http.Response) (int, string) {
	b, err := io.ReadAll(r.Body)
	x.ok(err)
	r.Body.Close() //nolint:errcheck // read
	return r.StatusCode, string(b)
}

func (x *site) api(method, path, with, body string) (int, string) {
	x.Helper()
	q, _ := http.NewRequest(method, x.url+path, strings.NewReader(body))
	q.Header.Set("Authorization", "Bearer "+with)
	r, err := http.DefaultClient.Do(q)
	x.ok(err)
	return x.read(r)
}

// An agency from the empty form to its first bill, only with what the pages offer.
func TestThroughPages(t *testing.T) {
	x := open(t)
	f := toForm(profile.Sample("NEW", 1))
	f.Set("why", "New contract, signed on June 3")
	f.Set("do", "add")
	if code, body := x.do("1", "POST", "/new", office, f); code != 200 || !strings.Contains(body, "A new insurer") || !strings.Contains(body, "Sample EMS 1") {
		t.Fatal("adding an insurer lost the page", code)
	}
	f.Set("do", "save")
	bad := toForm(profile.Sample("NEW", 1))
	bad.Set("price_A0428", "many")
	bad.Set("why", "New contract, signed on June 3")
	if code, body := x.do("1", "POST", "/new", office, bad); code != 400 || !strings.Contains(body, "is not an amount") || !strings.Contains(body, `value="many"`) {
		t.Fatal("what was typed is gone", code)
	}
	if code, _ := x.do("1", "POST", "/new", office, f); code != 303 {
		t.Fatal(code)
	}
	see := func(words ...string) {
		t.Helper()
		_, body := x.do("2", "GET", "/a/NEW", office, nil)
		for _, w := range words {
			if !strings.Contains(body, w) {
				t.Errorf("the page does not say %q", w)
			}
		}
	}
	see("Version 1 waits for approval", "New contract, signed on June 3")
	send := func(who, path string, want int, form ...string) {
		t.Helper()
		v := url.Values{}
		for i := 0; i < len(form); i += 2 {
			v.Set(form[i], form[i+1])
		}
		if code, body := x.do(who, "POST", path, office, v); code != want {
			t.Fatalf("%s %v answers %d, should be %d: %s", path, v, code, want, regexp.MustCompile(`role="alert">[^<]*`).FindString(body))
		}
	}
	send("1", "/a/NEW/decide", 409, "version", "1", "do", "approve")
	send("2", "/a/NEW/decide", 303, "version", "1", "do", "approve")
	send("2", "/a/NEW/start", 409)
	if _, err := x.s.Round(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, s := range parts.Steps(profile.Sample("NEW", 1)) {
		send("1", "/a/NEW/steps/"+s.ID, 303, "do", "done", "note", "Seen on June 5")
	}
	see("Everything is ready.", "Start billing", "Up to date")
	send("2", "/a/NEW/start", 303)
	see("Billing since Dec 31, 2026")
	// A change shows exactly what is different.
	f = toForm(profile.Sample("NEW", 1))
	f.Set("price_A0429", "1200.00")
	f.Set("why", "They raised their prices")
	f.Set("base", "1")
	if code, _ := x.do("1", "POST", "/a/NEW/edit", office, f); code != 303 {
		t.Fatal(code)
	}
	see("Prices, A0429", "$1150.00", "$1200.00")
	if code, body := x.do("1", "GET", "/a/NEW/steps/intake/file", office, nil); code != 200 || !json.Valid([]byte(body)) {
		t.Error("intake's file", code)
	}
}

func TestWhoMay(t *testing.T) {
	x := open(t)
	ctx := context.Background()
	w := &desk.Who{ID: "s", Name: "S", May: map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}}
	for i, id := range []string{"AAA", "BBB"} {
		p := profile.Sample(id, i)
		p.Name = "Secret " + id
		_, err := x.s.Save(ctx, w, p, 0, "For this test")
		x.ok(err)
	}
	a := map[string][]string{"AAA": {"bills.look", "bills.work", "people.manage"}}
	biller := map[string][]string{"*": {"bills.look", "bills.work"}}
	if _, body := x.do("u", "GET", "/", a, nil); strings.Contains(body, "BBB") || !strings.Contains(body, "Secret AAA") || strings.Contains(body, "Add an agency") {
		t.Error("the list shows the wrong agencies")
	}
	for _, c := range []struct {
		may          map[string][]string
		method, path string
		want         int
	}{{a, "GET", "/a/AAA", 200}, {a, "GET", "/a/BBB", 404}, {a, "GET", "/a/BBB/edit", 404}, {a, "POST", "/a/BBB/edit", 404}, {a, "POST", "/a/BBB/decide", 404}, {a, "POST", "/a/BBB/start", 404}, {a, "POST", "/a/BBB/parts/app", 404}, {a, "POST", "/a/BBB/steps/papers", 404}, {a, "GET", "/a/BBB/steps/intake/file", 404}, {a, "GET", "/a/NONE", 404},
		{a, "GET", "/new", 403}, {a, "POST", "/new", 404}, {a, "POST", "/a/AAA/decide", 403}, {a, "POST", "/a/AAA/start", 403}, {biller, "GET", "/a/BBB", 200}, {biller, "GET", "/a/BBB/edit", 403}, {biller, "POST", "/a/BBB/edit", 403}, {biller, "GET", "/new", 403}, {biller, "POST", "/a/BBB/decide", 403}, {nil, "GET", "/a/AAA", 404}, {map[string][]string{"AAA": {"trips.look", "people.manage"}}, "GET", "/a/AAA", 404}} {
		f := toForm(profile.Sample("CCC", 9))
		f.Set("version", "1")
		f.Set("do", "approve")
		f.Set("note", "Trying it out")
		f.Set("why", "Trying it out")
		f.Set("base", "1")
		if code, body := x.do("u", c.method, c.path, c.may, f); code != c.want || c.want >= 400 && strings.Contains(body, "Secret BBB") {
			t.Errorf("%v at %s %s got %d, should be %d", c.may, c.method, c.path, code, c.want)
		}
	}
	for _, c := range []struct {
		method, path, key string
		want              int
	}{{"GET", "/v1/agencies", "", 401}, {"GET", "/v1/agencies", "short", 401}, {"GET", "/v1/agencies", key, 200}, {"GET", "/v1/agencies/AAA", key, 404}, {"POST", "/v1/drafts", "", 401}} {
		if code, _ := x.api(c.method, c.path, c.key, ""); code != c.want {
			t.Errorf("%s %s answers %d, should be %d", c.method, c.path, code, c.want)
		}
	}
	shut := httptest.NewServer(New(x.s, nil, nil, "short"))
	defer shut.Close()
	q, _ := http.NewRequest("GET", shut.URL+"/v1/agencies", nil)
	q.Header.Set("Authorization", "Bearer short")
	if r, err := http.DefaultClient.Do(q); err != nil || r.StatusCode != 401 {
		t.Error("a short key opens the door")
	}
}

func TestOddText(t *testing.T) {
	x := open(t)
	w := &desk.Who{ID: "s", Name: "S", May: map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}}
	_, err := x.s.Save(context.Background(), w, profile.Sample("AAA", 1), 0, "For this test")
	x.ok(err)
	odd := []string{"\x00", "a\x00b", "\xff", "\xed\xa0\x80", "99999999999999999999", "-1", "1e9", "2026-02-31", "9999-12-31", "0001-01-01", ";;;;;;;;", "\n\n", strings.Repeat("x", 70000), "<script>"}
	n := 0
	for k := range toForm(profile.Sample("AAA", 1)) {
		for _, v := range odd {
			for _, path := range []string{"/new", "/a/AAA/edit"} {
				f := toForm(profile.Sample("BBB", 2))
				f.Set("why", "Trying it out")
				f.Set("base", "1")
				f.Set(k, v)
				n++
				if code, body := x.do("u", "POST", path, office, f); code >= 500 || strings.Contains(body, "<script>") {
					t.Errorf("%s with %s=%.20q answers %d", path, k, v, code)
				}
				if code, _ := x.do("u", "GET", "/", office, nil); code != 200 {
					t.Fatalf("the list broke after %s=%.20q", k, v)
				}
			}
		}
	}
	for _, v := range odd {
		if len(v) > 1000 {
			continue
		}
		for _, p := range []string{"/a/%s", "/a/%s/edit", "/a/AAA/steps/%s/file", "/a/%s/decide", "/a/AAA/parts/%s", "/a/AAA/steps/%s"} {
			for _, m := range []string{"GET", "POST"} {
				if code, _ := x.do("u", m, strings.Replace(p, "%s", url.PathEscape(v), 1), office, url.Values{"version": {v}, "do": {v}, "note": {v}, "base": {v}, "why": {v}}); code >= 500 {
					t.Errorf("%s %s with %q answers %d", m, p, v, code)
				}
			}
		}
		b, _ := json.Marshal(map[string]any{"agency_id": v, "name": v, "first_day": v, "time_zone": v, "npi": v, "payers": []any{map[string]any{"kind": v}}, "crew": []any{map[string]any{"certificate_to": v}}})
		if code, _ := x.api("POST", "/v1/check", key, string(b)); code >= 500 {
			t.Errorf("check with %q answers %d", v, code)
		}
	}
	for _, body := range []string{"", "null", "[]", "{}", `{"profile":null}`, `{"profile":{}}`, `{"x":1}`, strings.Repeat("[", 100000)} {
		for _, p := range []string{"/v1/drafts", "/v1/check", "/v1/events/%00/ack"} {
			if code, _ := x.api("POST", p, key, body); code >= 500 {
				t.Errorf("%s with %.40q answers %d", p, body, code)
			}
		}
	}
	t.Logf("%d forms", n)
}

// gate.json is ready to be copied into access/gate/parts.json, and names every address this part has.
func TestGateList(t *testing.T) {
	var list map[string]struct {
		Routes []struct{ On string }
		Closed map[string]string
	}
	raw, err := os.ReadFile("../gate.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile("web.go")
	if err != nil {
		t.Fatal(err)
	}
	have := []string{}
	for _, r := range list["agencies"].Routes {
		have = append(have, r.On)
	}
	n := 0
	for _, m := range regexp.MustCompile(`"((?:GET|POST) /[^"]*)"`).FindAllStringSubmatch(string(src), -1) {
		if _, path, _ := strings.Cut(m[1], " "); strings.HasPrefix(path, "/v1/") || list["agencies"].Closed[m[1]] != "" {
			continue
		}
		if n++; !slices.Contains(have, m[1]) {
			t.Errorf("gate.json does not name %s", m[1])
		}
	}
	if n != len(have) {
		t.Errorf("%d addresses in the code and %d in gate.json", n, len(have))
	}
}
