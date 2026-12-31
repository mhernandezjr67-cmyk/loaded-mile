package web

import (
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

	"loadedmile/estates/pass"
	"loadedmile/estates/store"
)

type door struct {
	t   *testing.T
	s   *Server
	url string
}

func open(t *testing.T) *door {
	t.Helper()
	dsn := os.Getenv("ESTATES_TEST_DB")
	if dsn == "" {
		t.Skip("ESTATES_TEST_DB is not set, so the tests that need PostgreSQL did not run")
	}
	ctx := context.Background()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(ctx, "DROP SCHEMA estates CASCADE"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = store.Open(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return time.Date(2026, 3, 11, 15, 0, 0, 0, time.UTC) }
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
	if json.Unmarshal(b, &x) != nil {
		x = map[string]any{"text": string(b)}
	}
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

const bay = "/v1/agencies/BAY"

func death(patient, trip string, cents int) string {
	return fmt.Sprintf(`{"kind":"estate","patient_id":"%s","last_name":"Quintero","first_name":"Inez","estate":{"died_on":"2026-03-10","proof":"hospital","county":"Harris","state":"tx"},
"debts":[{"trip_id":"%s","day":"2026-03-09","charge_cents":150000,"balance_cents":%d,"insurance":"done"}]}`, patient, trip, cents)
}

func broke(patient, number string) string {
	return fmt.Sprintf(`{"kind":"bankruptcy","patient_id":"%s","last_name":"Quintero","bankruptcy":{"chapter":7,"filed_on":"2026-03-05","case_number":"%s"}}`, patient, number)
}

func part(x map[string]any, path ...string) any {
	var v any = x
	for _, p := range path {
		v = v.(map[string]any)[p]
	}
	return v
}

func (d *door) news(after int) []any {
	d.t.Helper()
	return d.must(200, "GET", fmt.Sprint(bay, "/news?after=", after), "")["news"].([]any)
}

func TestDeath(t *testing.T) {
	d := open(t)
	now := time.Date(2026, 3, 11, 18, 0, 0, 0, time.UTC)
	d.s.Store.Now = func() time.Time { return now }
	d.must(200, "PUT", bay+"/settings", `{"name":"Bayline EMS","address":"1 Dock St","phone":"","government":false,"small_cents":0}`)
	x := d.must(200, "POST", bay+"/matters", death("P1", "T1", 41250))
	id := part(x, "matter", "matter_id").(string)
	if x["new"] != true || part(x, "matter", "answer", "stage") != "look" {
		t.Fatal(x)
	}
	// Two parts tell of the same death; the second knows of another amount.
	x = d.must(200, "POST", bay+"/matters", death("P1", "T1", 40000))
	if x["new"] != false || part(x, "matter", "matter_id") != id || part(x, "matter", "answer", "owed_cents") != 40000.0 {
		t.Fatalf("one death became two: %v", x)
	}
	if n := d.news(0); len(n) != 1 || part(n[0].(map[string]any), "may_bill") != "no" {
		t.Fatalf("news: %v", n)
	}
	d.must(409, "POST", bay+"/matters", death("P2", "T1", 40000)) // the trip is another patient's
	if l := d.must(200, "GET", bay+"/matters", ""); l["total"] != 1.0 {
		t.Fatal("a refused matter stayed")
	}
	one := bay + "/matters/" + id
	d.must(400, "POST", one+"/events", `{"kind":"claim","on":"2026-03-12","cents":1,"how":"court"}`) // tomorrow
	d.must(400, "POST", one+"/events", `{"kind":"claim","on":"2026-03-01","cents":1,"how":"court"}`)
	d.must(409, "POST", one+"/events", `{"kind":"allowed","on":"2026-03-11","cents":1}`)
	facts := `{"version":%d,"estate":{"died_on":"2026-03-10","proof":"certificate","county":"Harris","state":"TX","found":"open","administration":"dependent","representative":"Dale Quintero","representative_address":"10 Quail Ave"}}`
	x = d.must(200, "PUT", one, fmt.Sprintf(facts, 1))
	if part(x, "answer", "stage") != "claim" || !strings.Contains(x["claim"].(string), "Dale Quintero") {
		t.Fatal(x["answer"])
	}
	d.must(409, "PUT", one, fmt.Sprintf(facts, 1)) // somebody looks at an old page
	d.must(400, "PUT", one, `{"version":2,"bankruptcy":{"chapter":7,"filed_on":"2026-03-05","case_number":"1"}}`)
	if n := d.news(1); len(n) != 1 || part(n[0].(map[string]any), "may_bill") != "estate" {
		t.Fatalf("news: %v", n)
	}
	d.must(200, "POST", one+"/events", `{"event_id":"c","kind":"claim","on":"2026-03-11","cents":40000,"how":"court"}`)
	d.must(200, "POST", one+"/events", `{"event_id":"c","kind":"claim","on":"2026-03-11","cents":40000,"how":"court"}`)
	d.must(409, "POST", one+"/events", `{"event_id":"c","kind":"claim","on":"2026-03-11","cents":30000,"how":"court"}`)
	d.must(200, "POST", one+"/events", `{"event_id":"p","kind":"paid","on":"2026-03-11","cents":15000}`)
	d.must(200, "POST", one+"/events", `{"event_id":"z","kind":"close","on":"2026-03-11","why":"paid"}`)
	n := d.news(3)
	if len(n) != 1 || part(n[0].(map[string]any), "may_bill") != "never" || part(n[0].(map[string]any), "write_off_cents") != 25000.0 || part(n[0].(map[string]any), "paid_cents") != 15000.0 {
		t.Fatalf("closed: %v", n)
	}
	d.must(409, "PUT", one, fmt.Sprintf(facts, 2))
	d.must(409, "POST", one+"/events", `{"kind":"looked","on":"2026-03-11"}`)
	d.must(200, "POST", one+"/events", `{"kind":"paid","on":"2026-03-11","cents":5000}`) // money still comes
	if n = d.news(4); len(n) != 1 || part(n[0].(map[string]any), "write_off_cents") != 20000.0 {
		t.Fatalf("late money: %v", n)
	}
	if b := d.must(200, "GET", bay, ""); part(b, "paid_cents", "2026") != 20000.0 || b["owed_cents"] != 0.0 {
		t.Fatal(b)
	}
	x = d.must(200, "POST", one+"/events/z/back", `{}`)
	if part(x, "answer", "stage") == "closed" {
		t.Fatal("still closed")
	}
	d.must(200, "PUT", bay+"/patients/P1/debts", `{"debts":[]}`)
	d.must(400, "PUT", bay+"/patients/P1/debts", `{}`)
	if x = d.must(200, "GET", one, ""); part(x, "answer", "owed_cents") != 0.0 || part(x, "answer", "stage") != "decide" {
		t.Fatalf("nothing is owed any more: %v", x["answer"])
	}
	d.must(404, "PUT", bay+"/patients/P9/debts", `{"debts":[]}`)
}

// A person who went bankrupt and then died: the stricter answer counts, and what the
// bankruptcy court ended never comes back through the estate.
func TestBoth(t *testing.T) {
	d := open(t)
	d.must(200, "POST", bay+"/matters", death("P1", "T1", 40000))
	x := d.must(200, "POST", bay+"/matters", broke("P1", "26-1"))
	id := part(x, "matter", "matter_id").(string)
	if x["new"] != true || len(part(x, "matter", "debts").([]any)) != 1 {
		t.Fatal(x)
	}
	may := func() any {
		return part(d.must(200, "GET", bay+"/patients/P1", "")["debts"].([]any)[0].(map[string]any), "may_bill")
	}
	if may() != "no" { // the trip was after the filing, but the death still stops the letters
		t.Fatal(may())
	}
	d.must(200, "PUT", bay+"/patients/P1/debts", `{"debts":[{"trip_id":"T1","day":"2026-03-01","charge_cents":150000,"balance_cents":40000,"insurance":"done"}]}`)
	d.must(200, "PUT", bay+"/matters/"+id, `{"version":1,"bankruptcy":{"chapter":7,"filed_on":"2026-03-05","case_number":"26-1","discharged_on":"2026-03-10"}}`)
	if may() != "never" {
		t.Fatal(may())
	}
	d.must(400, "POST", bay+"/matters/"+id+"/events", `{"kind":"close","on":"2026-03-11","why":"dismissed"}`)
	d.must(200, "POST", bay+"/matters/"+id+"/events", `{"kind":"close","on":"2026-03-11","why":"discharged"}`)
	if may() != "never" {
		t.Fatal(may())
	}
	if d.must(200, "POST", bay+"/matters", broke("P1", "26-1"))["new"] != false || d.must(200, "POST", bay+"/matters", broke("P1", "26-2"))["new"] != true {
		t.Error("a case number tells bankruptcies apart")
	}
	d.must(404, "GET", bay+"/patients/P9", "")
}

// Many tell of the same death at once: it stays one.
func TestAtOnce(t *testing.T) {
	d := open(t)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			d.must(200, "POST", bay+"/matters", death(fmt.Sprint("P", i%10), fmt.Sprint("T", i%10), 40000))
		})
	}
	wg.Wait()
	if l := d.must(200, "GET", bay+"/matters?find=quin", ""); l["total"] != 10.0 {
		t.Fatalf("%v matters for 10 deaths", l["total"])
	}
	n := d.news(0)
	if len(n) != 10 || part(n[9].(map[string]any), "seq") != 10.0 {
		t.Fatalf("%d lines of news", len(n))
	}
}

func TestDoor(t *testing.T) {
	d := open(t)
	x := d.must(200, "POST", bay+"/matters", death("P1", "T1", 40000))
	one := bay + "/matters/" + part(x, "matter", "matter_id").(string)
	d.must(403, "GET", "/v1/me", "", "Host", "evil.example")
	d.must(403, "POST", bay+"/matters", `{}`, "Sec-Fetch-Site", "cross-site")
	d.must(415, "POST", bay+"/matters", `{}`, "Content-Type", "text/plain")
	d.must(400, "POST", bay+"/matters", `{"surprise":1}`)
	d.must(400, "POST", bay+"/matters", `{"kind":"estate","patient_id":"P1","last_name":"Q"}`)
	d.must(400, "GET", bay+"/matters/a%00b", "")
	d.must(404, "GET", strings.Replace(one, "BAY", "LNC", 1), "")
	if l := d.must(200, "GET", bay+"/matters?find=%25", ""); l["total"] != 0.0 {
		t.Error("a percent sign finds everything")
	}

	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "keys")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: d.s.Store, Keys: &pass.File{Part: "estates", Path: file}}).Handler()
	ask := func(may map[string][]string, method, at, body string) (int, string) {
		p := pass.Pass{Part: "estates", UserID: "U1", Name: "Pat", May: may, Method: method, Path: at, Expires: time.Now().Add(20 * time.Second).Unix()}
		q := httptest.NewRequest(method, at, strings.NewReader(body))
		q.Header.Set("Content-Type", "application/json")
		if may != nil {
			q.Header.Set(pass.Header, pass.Sign(p, "K1", key))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		return w.Code, w.Body.String()
	}
	see, all := map[string][]string{"BAY": {look}}, map[string][]string{"BAY": {look, work}}
	for _, x := range []struct {
		may              map[string][]string
		method, at, body string
		want             int
	}{
		{nil, "GET", bay, "", 401}, {nil, "GET", "/healthz", "", 200}, {see, "GET", bay, "", 200}, {see, "GET", "/v1/agencies/LNC", "", 403}, {see, "GET", one, "", 200}, {see, "GET", bay + "/news", "", 200}, {see, "GET", bay + "/patients/P1", "", 200},
		{see, "POST", bay + "/matters", death("P5", "T5", 1), 403}, {see, "PUT", one, `{}`, 403}, {see, "PUT", bay + "/settings", `{}`, 403}, {see, "PUT", bay + "/patients/P1/debts", `{}`, 403}, {see, "POST", one + "/events", `{}`, 403}, {see, "POST", one + "/events/x/back", `{}`, 403},
		{all, "POST", bay + "/matters", death("P5", "T5", 1), 200}, {all, "POST", "/v1/agencies/LNC/matters", death("P5", "T5", 1), 403},
	} {
		if c, b := ask(x.may, x.method, x.at, x.body); c != x.want {
			t.Errorf("%s %s: %d %s, want %d", x.method, x.at, c, b, x.want)
		}
	}
}
