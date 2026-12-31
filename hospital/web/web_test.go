package web

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/hospital/pass"
	"loadedmile/hospital/store"
)

type door struct {
	t   *testing.T
	s   *Server
	url string
}

func open(t *testing.T) *door {
	t.Helper()
	dsn := os.Getenv("HOSPITAL_TEST_DB")
	if dsn == "" {
		t.Skip("HOSPITAL_TEST_DB is not set, so the tests that need PostgreSQL did not run")
	}
	ctx := context.Background()
	if c, err := pgx.Connect(ctx, dsn); err == nil { // other tests use another key
		c.Exec(ctx, "DROP SCHEMA IF EXISTS hospital CASCADE") //nolint:errcheck // it is made again
		c.Close(ctx)                                          //nolint:errcheck // a test
	}
	seal, err := store.NewSeal(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(ctx, dsn, seal)
	if err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC) }
	d := &door{t: t, s: &Server{Store: s}}
	srv := httptest.NewServer(d.s.Handler())
	d.url = srv.URL
	t.Cleanup(func() { srv.Close(); s.Close() })
	return d
}

func (d *door) ask(method, at, body string, head ...string) (int, map[string]any) {
	d.t.Helper()
	q, _ := http.NewRequest(method, d.url+at, strings.NewReader(body))
	if body != "" {
		q.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(head); i += 2 {
		if head[i] == "Host" {
			q.Host = head[i+1]
		} else {
			q.Header.Set(head[i], head[i+1])
		}
	}
	r, err := http.DefaultClient.Do(q)
	if err != nil {
		d.t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	var x map[string]any
	json.Unmarshal(b, &x) //nolint:errcheck // a page is not JSON
	return r.StatusCode, x
}

func (d *door) must(code int, method, at, body string, head ...string) map[string]any {
	d.t.Helper()
	got, x := d.ask(method, at, body, head...)
	if got != code {
		d.t.Fatalf("%s %s %s: %d %v, want %d", method, at, body, got, x["error"], code)
	}
	return x
}

const (
	stb  = `{"version":0,"hospital":{"name":"St. Brendan","senders":["STB"]}}`
	ride = `{"trips":[{"agency_id":"BAY","trip_id":"T1","version":1,"hospital_id":"STB","way":"to","service_date":"2026-12-20","at":"2026-12-20T14:20:00-06:00","patient":{"last_name":"Ravenel","first_name":"Minerva","birth_date":"1943-06-19","sex":"F"}}]}`
	came = "MSH|^~\\&|EPIC|STB|LM|BAY|20261220143000||ADT^A04|C1|P|2.5.1\rEVN|A04|20261220143000\rPID|1||778812^^^STB^MR||Ravenel^Minerva||19430619|F|||12 Oak St^^Houston^TX^77002\rPV1|1|E|||||||||||||||||V100"
)

func (d *door) send(text string, head ...string) (int, string) {
	d.t.Helper()
	q, _ := http.NewRequest("POST", d.url+"/v1/messages", strings.NewReader(text))
	q.Header.Set("Content-Type", "application/hl7-v2")
	for i := 0; i+1 < len(head); i += 2 {
		q.Header.Set(head[i], head[i+1])
	}
	r, err := http.DefaultClient.Do(q)
	if err != nil {
		d.t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(b)
}

func TestDoor(t *testing.T) {
	d := open(t)
	if _, a := d.send(came); !strings.Contains(a, "MSA|AR|C1") {
		t.Fatal("a sender nobody knows:", a)
	}
	d.must(200, "PUT", "/v1/hospitals/STB", stb)
	d.must(409, "PUT", "/v1/hospitals/STB", stb)
	if _, a := d.send(came); !strings.Contains(a, "MSA|AA|C1") {
		t.Fatal(a)
	}
	if _, a := d.send("hello"); !strings.Contains(a, "MSA|AE|") {
		t.Fatal(a)
	}
	if x := d.must(200, "POST", "/v1/trips", ride); x["trips"].([]any)[0].(map[string]any)["state"] != "tied" {
		t.Fatal(x)
	}
	x := d.must(200, "GET", "/v1/agencies/BAY/trips?state=tied&find=min+rav", "")
	if x["total"] != 1.0 {
		t.Fatal(x)
	}
	x = d.must(200, "GET", "/v1/agencies/BAY/trips/T1", "")
	if x["answer"].(map[string]any)["for_coverage"].(map[string]any)["last_name"] != "Ravenel" {
		t.Fatal(x)
	}
	if x = d.must(200, "GET", "/v1/news?after=0", ""); len(x["news"].([]any)) != 1 {
		t.Fatal(x)
	}
	if x = d.must(200, "GET", "/v1/news?after=1", ""); len(x["news"].([]any)) != 0 {
		t.Fatal(x)
	}
	b, _ := json.Marshal(map[string]string{"text": came})
	x = d.must(200, "POST", "/v1/shape", string(b))
	if s := x["messages"].([]any)[0].(map[string]any)["shape"].(string); strings.Contains(s, "Ravenel") || !strings.Contains(s, "Xxxxxxx^Xxxxxxx") {
		t.Fatal(s)
	}
}

func TestStrangeInput(t *testing.T) {
	d := open(t)
	d.must(200, "PUT", "/v1/hospitals/STB", stb)
	for _, b := range []string{``, `[]`, `{"trips":[{}]}`, strings.Replace(ride, `"to"`, `"up"`, 1), strings.Replace(ride, "2026-12-20", "2026-13-20", 1), strings.Replace(ride, "T14:20:00-06:00", "", 1), strings.Replace(ride, `"version":1`, `"version":0`, 1),
		strings.Replace(ride, "Ravenel", `a\u0000b`, 1), strings.Replace(ride, `"sex"`, `"ssn"`, 1), strings.Replace(ride, "2026-12-20T", "2025-12-20T", 1)} {
		if got, x := d.ask("POST", "/v1/trips", b, "Content-Type", "application/json"); got != 400 {
			t.Errorf("%.80s: %d %v", b, got, x)
		}
	}
	for at, want := range map[string]int{"/v1/agencies/BAY/trips/none": 404, "/v1/agencies/BAY/trips?state=x": 400, "/v1/agencies/%00/trips": 400, "/v1/news?after=x": 400, "/nothing": 404} {
		if got, x := d.ask("GET", at, ""); got != want {
			t.Errorf("%s: %d %v, want %d", at, got, x, want)
		}
	}
	d.must(403, "GET", "/v1/hospitals", "", "Host", "evil.example")
	d.must(403, "POST", "/v1/trips", ride, "Sec-Fetch-Site", "cross-site")
	d.must(415, "POST", "/v1/trips", ride, "Content-Type", "text/plain")
	if code, _ := d.send(came, "Content-Type", "text/plain"); code != 415 {
		t.Error(code)
	}
}

func TestSignIn(t *testing.T) {
	d := open(t)
	d.must(200, "PUT", "/v1/hospitals/STB", stb)
	d.must(200, "POST", "/v1/trips", ride)
	pub, key, _ := ed25519.GenerateKey(nil)
	f := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(f, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.s.Keys = &pass.File{Part: "hospital", Path: f}
	srv := httptest.NewServer(d.s.Handler())
	defer srv.Close()
	d.url = srv.URL
	as := func(method, at string, may map[string][]string) string {
		at, _, _ = strings.Cut(at, "?")
		return pass.Sign(pass.Pass{Part: "hospital", UserID: "u1", Name: "Ana", May: may, Method: method, Path: at, Expires: time.Now().Add(20 * time.Second).Unix()}, "K1", key)
	}
	clerk := map[string][]string{"BAY": {"trips.look", "trips.work"}}
	machine := map[string][]string{"*": {"trips.look", "trips.work"}}
	for _, x := range []struct {
		method, at, body string
		may              map[string][]string
		want             int
	}{
		{"GET", "/healthz", "", nil, 200},
		{"GET", "/v1/me", "", nil, 401},
		{"GET", "/v1/agencies/BAY/trips", "", clerk, 200},
		{"GET", "/v1/agencies/CDR/trips", "", clerk, 403},
		{"GET", "/v1/agencies/BAY/trips", "", map[string][]string{"BAY": {"bills.look"}}, 403},
		{"POST", "/v1/agencies/BAY/trips/T1/decide", `{"key":"","yes":false}`, map[string][]string{"BAY": {"trips.look"}}, 403},
		{"POST", "/v1/agencies/BAY/trips/T1/decide", `{"key":"","yes":false}`, clerk, 200},
		{"GET", "/v1/news", "", clerk, 403}, {"GET", "/v1/hospitals", "", clerk, 403}, {"POST", "/v1/trips", ride, clerk, 200},
		{"POST", "/v1/trips", strings.Replace(ride, "BAY", "CDR", 1), clerk, 403},
		{"GET", "/v1/news", "", machine, 200}, {"GET", "/v1/hospitals", "", machine, 200},
	} {
		h := []string{}
		if x.may != nil {
			h = append(h, pass.Header, as(x.method, x.at, x.may))
		}
		if got, r := d.ask(x.method, x.at, x.body, h...); got != x.want {
			t.Errorf("%s %s %v: %d %v, want %d", x.method, x.at, x.may, got, r, x.want)
		}
	}
}
