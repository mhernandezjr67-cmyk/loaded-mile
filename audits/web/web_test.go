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

	"loadedmile/audits/pass"
	"loadedmile/audits/store"
)

type door struct {
	t   *testing.T
	s   *Server
	url string
}

func open(t *testing.T) *door {
	t.Helper()
	dsn := os.Getenv("AUDITS_TEST_DB")
	if dsn == "" {
		t.Skip("AUDITS_TEST_DB is not set, so the tests that need PostgreSQL did not run")
	}
	ctx := context.Background()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(ctx, "DROP SCHEMA audits CASCADE"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = store.Open(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return time.Date(2027, 3, 1, 18, 0, 0, 0, time.UTC) }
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

const three = `{"case_id":"A1","name":"Repeat rides","kind":"outside","reviewer":"rac","payer":"medicare","claims":[{"claim_id":"C1","trip_id":"T1","paid_cents":50000},{"claim_id":"C2","paid_cents":40000}]}`

func TestCase(t *testing.T) {
	d := open(t)
	d.must(200, "POST", "/v1/agencies/BAY/cases", three)
	d.must(200, "POST", "/v1/agencies/BAY/cases", three) // sent twice, made once
	d.must(409, "POST", "/v1/agencies/BAY/cases", strings.Replace(three, "Repeat rides", "Other", 1))
	at := "/v1/agencies/BAY/cases/A1"
	ev := at + "/events"
	d.must(200, "POST", ev, `{"key":"m-1","type":"requested","on":"2027-02-01"}`)
	x := d.must(200, "POST", ev, `{"key":"m-1","type":"requested","on":"2027-02-01"}`)
	if n := len(x["case"].(map[string]any)["events"].([]any)); n != 1 {
		t.Fatalf("one letter sent twice was kept %d times", n)
	}
	d.must(409, "POST", ev, `{"key":"m-1","type":"requested","on":"2027-02-02"}`)
	x = d.must(200, "GET", "/v1/due?until=2027-03-18", "")
	if n := len(x["due"].([]any)); n != 1 {
		t.Fatalf("%v", x)
	}
	if x = d.must(200, "GET", "/v1/due?until=2027-03-17", ""); len(x["due"].([]any)) != 0 {
		t.Fatalf("%v", x)
	}
	if x = d.must(200, "GET", "/v1/agencies/BAY/claims/C1", ""); x["hold"] != true {
		t.Fatalf("%v", x)
	}
	if x = d.must(200, "GET", "/v1/agencies/BAY/claims/C9", ""); x["hold"] != false {
		t.Fatalf("%v", x)
	}
	d.must(200, "POST", ev, `{"type":"results","on":"2027-02-10","findings":[{"claim_id":"C1","outcome":"denied","over_cents":50000}]}`)
	d.must(200, "POST", ev, `{"type":"demanded","on":"2027-02-12","cents":50000}`)
	d.must(200, "POST", ev, `{"type":"paid","on":"2027-02-20","cents":1000}`)

	// The demand can not be taken back while the payment needs it; the payment can.
	x = d.must(409, "POST", at+"/strike", `{"seq":3,"why":"wrong case"}`)
	if !strings.Contains(x["error"].(string), "paid on 2027-02-20") {
		t.Errorf("%v", x["error"])
	}
	d.must(400, "POST", at+"/strike", `{"seq":4,"why":" "}`)
	x = d.must(200, "POST", at+"/strike", `{"seq":4,"why":"another case"}`)
	if len(x["struck"].([]any)) != 1 || x["view"].(map[string]any)["stage"] != "demand" {
		t.Errorf("%v", x["view"])
	}
	d.must(404, "POST", at+"/strike", `{"seq":4,"why":"again"}`)
	d.must(200, "POST", ev, `{"type":"closed","on":"2027-02-28"}`)
	if x = d.must(200, "GET", "/v1/cases", ""); len(x["cases"].([]any)) != 0 {
		t.Error("a closed case is in the open list")
	}
	if x = d.must(200, "GET", "/v1/cases?state=all", ""); len(x["cases"].([]any)) != 1 {
		t.Error("a closed case is gone")
	}
	d.must(400, "POST", ev, `{"type":"demanded","on":"2027-02-28","cents":5}`)
	d.must(200, "POST", at+"/strike", `{"seq":5,"why":"not closed after all"}`)
	if x = d.must(200, "GET", "/v1/cases", ""); len(x["cases"].([]any)) != 1 {
		t.Error("the case did not open again")
	}
}

// Many people adding at once may not lose or double anything.
func TestAtOnce(t *testing.T) {
	d := open(t)
	d.must(200, "POST", "/v1/agencies/BAY/cases", three)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.ask("POST", "/v1/agencies/BAY/cases/A1/events", fmt.Sprintf(`{"key":"k%d","type":"note","on":"2027-02-01","note":"n%d"}`, i%20, i%20))
		}()
	}
	wg.Wait()
	x := d.must(200, "GET", "/v1/agencies/BAY/cases/A1", "")
	if n := len(x["case"].(map[string]any)["events"].([]any)); n != 20 {
		t.Fatalf("%d notes, want 20", n)
	}
}

func TestOwnDraw(t *testing.T) {
	d := open(t)
	var list []string
	for i := range 300 {
		list = append(list, fmt.Sprintf(`{"claim_id":"C%03d","paid_cents":%d,"received_on":"2026-05-01"}`, i, 20000+i*37))
	}
	body := `{"case_id":"O1","name":"Mileage","payer":"medicare","seed":"2027-03-01 mileage","parts":[{"name":"","take":40,"claims":[` + strings.Join(list, ",") + `]}]}`
	x := d.must(200, "POST", "/v1/agencies/BAY/draw", body)
	first, _ := json.Marshal(x["case"].(map[string]any)["claims"])
	d.must(400, "POST", "/v1/agencies/BAY/draw", strings.Replace(body, `"take":40`, `"take":400`, 1))
	d.must(400, "POST", "/v1/agencies/BAY/draw", strings.Replace(body, "2027-03-01 mileage", "", 1))
	x = d.must(200, "POST", "/v1/agencies/CDR/draw", body)
	if again, _ := json.Marshal(x["case"].(map[string]any)["claims"]); string(again) != string(first) {
		t.Error("the same words drew other claims")
	}
	var f []string
	for i, k := range x["case"].(map[string]any)["claims"].([]any) {
		o, c := "allowed", 0
		if i%4 == 0 {
			o, c = "reduced", 2500
		}
		f = append(f, fmt.Sprintf(`{"claim_id":%q,"outcome":%q,"over_cents":%d}`, k.(map[string]any)["claim_id"], o, c))
	}
	ev := "/v1/agencies/CDR/cases/O1/events"
	d.must(200, "POST", ev, `{"type":"found","on":"2027-02-01"}`)
	d.must(200, "POST", ev, `{"type":"look_started","on":"2027-02-05"}`)
	d.must(200, "POST", ev, `{"type":"results","on":"2027-02-20","findings":[`+strings.Join(f, ",")+`]}`)
	x = d.must(200, "POST", ev, `{"type":"look_ended","on":"2027-02-20"}`)
	v := x["view"].(map[string]any)
	// 10 of 40 claims at $25.00 over 300 claims is $1,875.00.
	if p := v["check"].(map[string]any)["first"].(map[string]any)["point_cents"]; p != 187500.0 {
		t.Errorf("projected to %v", p)
	}
	if r := v["own"].(map[string]any)["report"].(string); !strings.Contains(r, "2027-03-01 mileage|claim number") || !strings.Contains(r, "$1,875.00") {
		t.Error(r)
	}
}

func TestStrangeInput(t *testing.T) {
	d := open(t)
	for _, b := range []string{``, `[]`, `{"name":1}`, `{"unknown":1}`, `null`, strings.Replace(three, "Repeat", `a\u0000b`, 1), strings.Replace(three, "50000", "-1", 1), strings.Replace(three, "50000", "1e30", 1),
		strings.Replace(three, "C2", "C1", 1), strings.Replace(three, "rac", "nobody", 1), strings.Replace(three, "A1", "a/b", 1), strings.Replace(three, `"case_id"`, `"agency_id":"CDR","case_id"`, 1)} {
		if got, x := d.ask("POST", "/v1/agencies/BAY/cases", b, "Content-Type", "application/json"); got != 400 {
			t.Errorf("%.60s: %d %v", b, got, x)
		}
	}
	for at, want := range map[string]int{"/v1/agencies/BAY/cases/none": 404, "/v1/agencies/%00/cases/none": 400, "/v1/agencies/BAY/cases/%ff": 400, "/v1/cases?state=x": 400, "/v1/due?until=tomorrow": 400, "/v1/cases?agency_id=%00": 400, "/nothing": 404} {
		if got, x := d.ask("GET", at, ""); got != want {
			t.Errorf("%s: %d %v, want %d", at, got, x, want)
		}
	}
	d.must(403, "GET", "/v1/cases", "", "Host", "evil.example")
	d.must(403, "POST", "/v1/agencies/BAY/cases", three, "Sec-Fetch-Site", "cross-site")
	d.must(415, "POST", "/v1/agencies/BAY/cases", three, "Content-Type", "text/plain")
}

// With the sign-in, everybody sees only their own agencies.
func TestPass(t *testing.T) {
	d := open(t)
	d.must(200, "POST", "/v1/agencies/BAY/cases", three)
	d.must(200, "POST", "/v1/agencies/CDR/cases", three)
	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: d.s.Store, Keys: &pass.File{Part: "audits", Path: file}}).Handler()
	ask := func(may map[string][]string, method, at, body string) (int, string) {
		path, _, _ := strings.Cut(at, "?")
		p := pass.Pass{Part: "audits", UserID: "U1", Name: "Pat", May: may, Method: method, Path: path, Expires: time.Now().Add(20 * time.Second).Unix()}
		q := httptest.NewRequest(method, at, strings.NewReader(body))
		q.Header.Set("Content-Type", "application/json")
		if may != nil {
			q.Header.Set(pass.Header, pass.Sign(p, "K1", key))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		return w.Code, w.Body.String()
	}
	bay := map[string][]string{"BAY": {look}}
	if c, _ := ask(nil, "GET", "/v1/cases", ""); c != 401 {
		t.Errorf("no pass: %d", c)
	}
	if c, _ := ask(nil, "GET", "/healthz", ""); c != 200 {
		t.Errorf("health: %d", c)
	}
	if c, b := ask(bay, "GET", "/v1/cases", ""); c != 200 || strings.Contains(b, "CDR") || !strings.Contains(b, "BAY") {
		t.Errorf("%d %s", c, b)
	}
	if c, b := ask(bay, "GET", "/v1/me", ""); c != 200 || strings.Contains(b, "CDR") {
		t.Errorf("%d %s", c, b)
	}
	for _, at := range []string{"/v1/agencies/CDR/cases/A1", "/v1/cases?agency_id=CDR", "/v1/due?agency_id=CDR", "/v1/agencies/CDR/claims/C1"} {
		if c, _ := ask(bay, "GET", at, ""); c != 403 {
			t.Errorf("%s: %d", at, c)
		}
	}
	note := `{"type":"note","on":"2027-02-01","note":"x"}`
	if c, _ := ask(bay, "POST", "/v1/agencies/BAY/cases/A1/events", note); c != 403 {
		t.Errorf("somebody who may only look wrote: %d", c)
	}
	if c, b := ask(map[string][]string{"BAY": {look, work}}, "POST", "/v1/agencies/BAY/cases/A1/events", note); c != 200 || !strings.Contains(b, `"by":"Pat"`) {
		t.Errorf("%d %s", c, b)
	}
	if c, b := ask(map[string][]string{"*": {look}}, "GET", "/v1/cases", ""); c != 200 || !strings.Contains(b, "CDR") {
		t.Errorf("%d %s", c, b)
	}
}
