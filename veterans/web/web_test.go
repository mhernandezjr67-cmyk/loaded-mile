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

	"loadedmile/veterans/pass"
	"loadedmile/veterans/store"
)

type door struct {
	t   *testing.T
	s   *Server
	url string
}

func open(t *testing.T) *door {
	t.Helper()
	dsn := os.Getenv("VETERANS_TEST_DB")
	if dsn == "" {
		t.Skip("VETERANS_TEST_DB is not set, so the tests that need PostgreSQL did not run")
	}
	ctx := context.Background()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(ctx, "DROP SCHEMA veterans CASCADE"); err != nil {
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

const ride = `{"trip_id":"%s","patient_id":"P1","last_name":"Quintero","first_name":"Inez","birth_date":"1950-03-14","veteran":"yes","picked_up_at":"2026-03-10T22:30:00-05:00",
"from":{"kind":"home","name":"","street":"10 Quail Ave","city":"Elmer","state":"TX","zip":"77001"},"to":{"name":"Bayshore","kind":"hospital","street":"1 Bay Rd","city":"Elmer","state":"TX","zip":"77002"},
"emergency":true,"reason":"%s","report":true,"charge_cents":120000,"medicare_cents":60000,"payers":[%s],"version":%d}`

func (d *door) send(id, reason, payers string, version int) map[string]any {
	d.t.Helper()
	x := d.must(200, "POST", "/v1/agencies/BAY/trips", `{"trips":[`+fmt.Sprintf(ride, id, reason, payers, version)+`]}`)
	return x["trips"].([]any)[0].(map[string]any)
}

func part(x map[string]any, path ...string) any {
	var v any = x
	for _, p := range path {
		v = v.(map[string]any)[p]
	}
	return v
}

func TestWholeWay(t *testing.T) {
	d := open(t)
	now := time.Date(2026, 3, 11, 15, 0, 0, 0, time.UTC)
	d.s.Store.Now = func() time.Time { return now }
	const a, trip = "/v1/agencies/BAY", "/v1/agencies/BAY/trips/T1"
	if x := d.send("T1", "Chest pain", `{"name":"Medicare","kind":"medicare","state":"open"}`, 1); x["may_bill"] != "no" || x["first"] != "ask" {
		t.Fatalf("a new trip: %v", x)
	}
	d.send("T1", "Chest pain", `{"name":"Medicare","kind":"medicare","state":"open"}`, 1)
	news := func(after int) []any {
		return d.must(200, "GET", fmt.Sprint(a, "/news?after=", after), "")["news"].([]any)
	}
	if n := news(0); len(n) != 1 {
		t.Fatalf("the same trip twice makes %d news", len(n))
	}
	d.send("T1", "Fall", "", 0) // an older one comes late
	if x := d.must(200, "GET", trip, ""); part(x, "trip", "reason") != "Chest pain" {
		t.Fatal("an older version won")
	}
	x := d.must(200, "PUT", a+"/patients/P1", `{"rating":40,"enrolled":"yes","seen_on":"2026-01-05","pension":"no","low_income":"no","permanent":"no"}`)
	if len(x["trips"].([]any)) != 1 {
		t.Fatal(x)
	}
	d.must(404, "PUT", a+"/patients/P9", `{"rating":40}`)
	d.must(400, "PUT", a+"/patients/P1", `{"rating":45}`)
	d.must(400, "PUT", a+"/patients/P1", `{"va_number":"666-12-3456"}`)
	d.must(200, "PUT", trip+"/stay", `{"service_connected":"no","hospital_told":"no"}`)
	board := d.must(200, "GET", a, "")
	if got := part(board["do"].([]any)[0].(map[string]any), "tasks").([]any)[0].(map[string]any); got["code"] != "tell_va" || got["by"] != "2026-03-13T22:30:00-05:00" {
		t.Fatalf("first thing to do: %v", got)
	}
	d.must(400, "POST", trip+"/events", `{"kind":"told","on":"2026-03-11T10:30:00-05:00"}`) // half an hour ahead
	d.must(400, "POST", trip+"/events", `{"kind":"told","on":"2026-03-09T10:00:00-05:00"}`)
	d.must(200, "POST", trip+"/events", `{"kind":"told","on":"2026-03-11T09:59:00-05:00","number":"N1"}`)
	d.must(200, "PUT", trip+"/stay", `{"service_connected":"no","hospital_told":"no","va_decision":"approved"}`)
	if n := news(1); len(n) != 1 || part(n[0].(map[string]any), "first") != "va" {
		t.Fatalf("VA comes first now: %v", n)
	}
	d.must(409, "POST", trip+"/events", `{"kind":"paid","on":"2026-03-11","cents":120000,"way":"travel"}`)
	d.must(200, "POST", trip+"/events", `{"event_id":"c1","kind":"claim","on":"2026-03-11","cents":120000}`)
	d.must(200, "POST", trip+"/events", `{"event_id":"c1","kind":"claim","on":"2026-03-11","cents":120000}`)
	d.must(409, "POST", trip+"/events", `{"event_id":"c1","kind":"claim","on":"2026-03-11","cents":110000}`)
	d.must(400, "POST", trip+"/events", `{"kind":"claim","on":"2026-05-11","cents":120000}`)
	now = now.AddDate(0, 0, 30)
	x = d.must(200, "POST", trip+"/events", `{"event_id":"p1","kind":"paid","on":"2026-04-09","cents":120000,"way":"travel"}`)
	if part(x, "answer", "bill", "may") != "never" || part(x, "answer", "stage") != "paid" {
		t.Fatalf("paid: %v", x["answer"])
	}
	if b := d.must(200, "GET", a, ""); part(b, "paid_cents", "2026") != 120000.0 || b["open_cents"] != 0.0 || len(b["do"].([]any)) != 0 {
		t.Fatalf("the board after payment: %v", b)
	}
	x = d.must(200, "POST", trip+"/events/p1/back", `{}`)
	if part(x, "answer", "stage") != "wait" {
		t.Fatalf("taken back: %v", x["answer"])
	}
	d.must(200, "POST", trip+"/events/p1/back", `{}`)
	d.must(404, "POST", trip+"/events/p7/back", `{}`)
	if b := d.must(200, "GET", a, ""); len(b["paid_cents"].(map[string]any)) != 0 {
		t.Fatalf("a payment taken back still counts: %v", b["paid_cents"])
	}
	d.must(200, "POST", trip+"/events", `{"kind":"refused","on":"2026-04-09","why":"travel"}`)
	d.must(200, "POST", trip+"/events", `{"kind":"review","on":"2026-04-10","review":"higher"}`)
	d.must(409, "POST", trip+"/events", `{"kind":"review","on":"2026-04-10","review":"higher"}`)
	if l := d.must(200, "GET", a+"/trips?find=quint", ""); l["total"] != 1.0 {
		t.Fatal(l)
	}
	if l := d.must(200, "GET", a+"/trips?find=%25", ""); l["total"] != 0.0 {
		t.Fatal("a percent sign finds everything")
	}
	d.must(400, "GET", a+"/trips?stage=moon", "")
}

// Last days pass while nobody writes anything, and the other parts have to hear of it.
func TestClock(t *testing.T) {
	d := open(t)
	now := time.Date(2026, 3, 11, 15, 0, 0, 0, time.UTC)
	d.s.Store.Now = func() time.Time { return now }
	d.send("T1", "Chest pain", "", 1)
	d.must(200, "PUT", "/v1/agencies/BAY/patients/P1", `{"rating":0,"enrolled":"yes","seen_on":"2026-01-05","pension":"no","low_income":"no"}`)
	d.must(200, "PUT", "/v1/agencies/BAY/trips/T1/stay", `{"hospital_told":"yes","va_decision":"other","left_on":"2026-03-12"}`)
	now = time.Date(2026, 6, 10, 15, 0, 0, 0, time.UTC) // the 90th day
	last := func() map[string]any {
		if err := d.s.Store.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		n := d.must(200, "GET", "/v1/agencies/BAY/news", "")["news"].([]any)
		return n[len(n)-1].(map[string]any)
	}
	if x := last(); x["may_bill"] != "no" {
		t.Fatalf("on the last day: %v", x)
	}
	now = now.AddDate(0, 0, 1)
	if x := last(); x["may_bill"] != "ask" {
		t.Fatalf("the day after: %v", x)
	}
	d.must(200, "POST", "/v1/agencies/BAY/trips/T1/events", `{"kind":"stop","on":"2026-06-11","why":"We were late. Written off"}`)
	if x := last(); x["may_bill"] != "no" || x["stage"] != "finished" {
		t.Fatalf("closed: %v", x)
	}
}

// Many people and programs at once neither lose nor repeat a line of news.
func TestManyAtOnce(t *testing.T) {
	d := open(t)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() { d.send(fmt.Sprint("T", i%20), "Chest pain", "", 1) })
	}
	wg.Wait()
	n := d.must(200, "GET", "/v1/agencies/BAY/news", "")["news"].([]any)
	if len(n) != 20 {
		t.Fatalf("%d lines for 20 trips", len(n))
	}
	for i, x := range n {
		if x.(map[string]any)["seq"] != float64(i+1) {
			t.Fatalf("line %d is %v", i+1, x)
		}
	}
}

func TestDoor(t *testing.T) {
	d := open(t)
	d.send("T1", "Chest pain", "", 1)
	d.must(403, "GET", "/v1/me", "", "Host", "evil.example")
	d.must(403, "POST", "/v1/agencies/BAY/trips", `{}`, "Sec-Fetch-Site", "cross-site")
	d.must(415, "POST", "/v1/agencies/BAY/trips", `{}`, "Content-Type", "text/plain")
	d.must(400, "POST", "/v1/agencies/BAY/trips", `{"trips":[]}`)
	d.must(400, "POST", "/v1/agencies/BAY/trips", `{"trips":[{"surprise":1}]}`)
	d.must(400, "PUT", "/v1/agencies/BAY/patients/a%00b", `{"rating":40}`)
	d.must(400, "GET", "/v1/agencies/BAY/trips/a%00b", "")
	d.must(404, "GET", "/v1/agencies/LNC/trips/T1", "")

	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "keys")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: d.s.Store, Keys: &pass.File{Part: "veterans", Path: file}}).Handler()
	ask := func(may map[string][]string, method, at, body string) (int, string) {
		p := pass.Pass{Part: "veterans", UserID: "U1", Name: "Pat", May: may, Method: method, Path: at, Expires: time.Now().Add(20 * time.Second).Unix()}
		q := httptest.NewRequest(method, at, strings.NewReader(body))
		q.Header.Set("Content-Type", "application/json")
		if may != nil {
			q.Header.Set(pass.Header, pass.Sign(p, "K1", key))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		return w.Code, w.Body.String()
	}
	bay, all := map[string][]string{"BAY": {look}}, map[string][]string{"BAY": {look, work}}
	put, stay := `{"trips":[`+fmt.Sprintf(ride, "T2", "Fall", "", 1)+`]}`, "/v1/agencies/BAY/trips/T1/stay"
	for _, x := range []struct {
		may              map[string][]string
		method, at, body string
		want             int
	}{
		{nil, "GET", "/v1/agencies/BAY", "", 401}, {nil, "GET", "/healthz", "", 200}, {bay, "GET", "/v1/agencies/BAY", "", 200}, {bay, "GET", "/v1/agencies/LNC", "", 403}, {bay, "GET", "/v1/agencies/BAY/trips/T1", "", 200},
		{bay, "GET", "/v1/agencies/BAY/news", "", 200}, {bay, "POST", "/v1/agencies/BAY/trips", put, 403}, {bay, "PUT", stay, `{}`, 403}, {bay, "PUT", "/v1/agencies/BAY/patients/P1", `{}`, 403}, {bay, "POST", "/v1/agencies/BAY/trips/T1/events", `{}`, 403}, {bay, "POST", "/v1/agencies/BAY/trips/T1/events/x/back", `{}`, 403},
		{all, "POST", "/v1/agencies/BAY/trips", put, 200}, {all, "PUT", stay, `{}`, 200}, {all, "POST", "/v1/agencies/LNC/trips", put, 403},
	} {
		if c, b := ask(x.may, x.method, x.at, x.body); c != x.want {
			t.Errorf("%s %s: %d %s, want %d", x.method, x.at, c, b, x.want)
		}
	}
}
