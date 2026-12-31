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
	"testing"
	"time"

	"loadedmile/salestax/pass"
	"loadedmile/salestax/store"
)

type door struct {
	t   *testing.T
	s   *Server
	url string
}

func open(t *testing.T) *door {
	t.Helper()
	dsn := os.Getenv("SALESTAX_TEST_DB")
	if dsn == "" {
		t.Skip("SALESTAX_TEST_DB is not set, so the tests that need PostgreSQL did not run")
	}
	ctx := context.Background()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(ctx, "DROP SCHEMA salestax CASCADE"); err != nil {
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

const (
	firm = `{"version":0,"company":{"name":"Example","permit":"12345678901","accounts":"%s","files":"monthly","prepays":false,"local":[{"from":"2027-01-01","places":[{"code":"2101017","name":"Houston","rate_hundredths":200}]}],"choices":[]}}`
	bay  = `{"version":0,"customer":{"name":"Bayline","kind":"private","deals":[{"from":"2027-01-01","basis":"cost","support":"study","shares":[{"work_id":"claim_filing","hundredths":6000},{"work_id":"appeals","hundredths":4000}]}]}}`
	one  = `{"invoice_id":"I1","agency_id":"BAY","on":"2027-01-31","lines":[{"line_id":"1","text":"January","cents":100000,"work_id":""}]}`
)

func setup(t *testing.T, accounts string) *door {
	d := open(t)
	d.must(200, "PUT", "/v1/company", fmt.Sprintf(firm, accounts))
	d.must(200, "PUT", "/v1/customers/BAY", bay)
	return d
}

func (d *door) taxOf(period string) (state string, tax, sales float64, notes int) {
	d.t.Helper()
	x := d.must(200, "GET", "/v1/returns/"+period, "")
	r := x["return"].(map[string]any)
	return x["state"].(string), r["tax_cents"].(float64), r["total_sales_dollars"].(float64), len(r["notes"].([]any))
}

func TestBilled(t *testing.T) {
	d := setup(t, "accrual")
	x := d.must(200, "POST", "/v1/invoices", one)
	if x["tax_cents"] != 3300.0 || x["due_cents"] != 103300.0 { // 8.25 percent of 40 percent of $1,000
		t.Fatal(x)
	}
	// A new certificate or deal never changes an invoice that went out.
	d.must(200, "PUT", "/v1/customers/BAY", strings.NewReplacer(`"version":0`, `"version":1`, `"private"`, `"government"`).Replace(bay))
	if x = d.must(200, "POST", "/v1/invoices", one); x["tax_cents"] != 3300.0 {
		t.Fatal("the same invoice again", x)
	}
	d.must(409, "POST", "/v1/invoices", strings.Replace(one, "100000", "100001", 1))
	if s, n, sales, _ := d.taxOf("2027-01"); s != "late" || n != 3300 || sales != 1000 {
		t.Fatal(s, n, sales)
	}
	file := "/v1/returns/2027-01/filed"
	d.must(409, "POST", file, `{"on":"2027-02-10","confirmation":"77","tax_cents":3200}`)
	d.must(400, "POST", file, `{"on":"2027-01-30","confirmation":"77","tax_cents":3300}`)
	d.must(400, "POST", file, `{"on":"2027-02-10","confirmation":" ","tax_cents":3300}`)
	x = d.must(200, "POST", file, `{"on":"2027-02-10","confirmation":"77","tax_cents":3300}`)
	if r := x["return"].(map[string]any); x["state"] != "filed" || r["discount_cents"] != 17.0 || r["pay_cents"] != 3283.0 {
		t.Fatal(x)
	}
	d.must(409, "POST", file, `{"on":"2027-02-10","confirmation":"77","tax_cents":3300}`)
	// A credit counts in its own month, in the measure of the invoice.
	d.must(200, "POST", "/v1/invoices", `{"invoice_id":"C1","agency_id":"BAY","on":"2027-02-15","credits_invoice_id":"I1","lines":[{"line_id":"1","text":"Too much","cents":-50000,"work_id":""}]}`)
	if s, n, _, _ := d.taxOf("2027-01"); s != "filed" || n != 3300 {
		t.Fatal("January changed", s, n)
	}
	if s, n, sales, notes := d.taxOf("2027-02"); s != "due" || n != -1650 || sales != -500 || notes != 1 {
		t.Fatal(s, n, sales, notes)
	}
	d.must(400, "POST", "/v1/invoices", `{"invoice_id":"C2","agency_id":"BAY","on":"2027-02-16","credits_invoice_id":"I1","lines":[{"line_id":"1","text":"","cents":-50001,"work_id":""}]}`)
	// Half was paid; the rest never will be. Its tax comes back.
	d.must(200, "POST", "/v1/invoices/I1/payments", `{"payment_id":"P1","what":"paid","on":"2027-02-20","cents":25825}`)
	x = d.must(200, "POST", "/v1/invoices/I1/payments", `{"payment_id":"P2","what":"bad_debt","on":"2027-02-28","cents":25825}`)
	if x["open_cents"] != 0.0 {
		t.Fatal(x)
	}
	d.must(409, "POST", "/v1/invoices/I1/payments", `{"payment_id":"P3","what":"paid","on":"2027-02-28","cents":1}`)
	if _, n, sales, _ := d.taxOf("2027-02"); n != -1650-825 || sales != -750 {
		t.Fatal(n, sales)
	}
	// An old invoice that turns up later is noticed.
	d.must(200, "PUT", "/v1/customers/CDR", strings.Replace(bay, "Bayline", "Cedar", 1))
	d.must(200, "POST", "/v1/invoices", strings.NewReplacer("I1", "I2", "BAY", "CDR").Replace(one))
	if s, n, _, notes := d.taxOf("2027-01"); s != "changed" || n != 6600 || notes != 1 {
		t.Fatal(s, n, notes)
	}
	d.must(409, "PUT", "/v1/company", strings.Replace(fmt.Sprintf(firm, "cash"), `"version":0`, `"version":1`, 1))
}

func TestPaid(t *testing.T) {
	d := setup(t, "cash")
	d.must(200, "POST", "/v1/invoices", one)
	if _, n, _, _ := d.taxOf("2027-01"); n != 0 {
		t.Fatal("nothing was paid yet", n)
	}
	pay := func(code int, id, what, on string, cents int) {
		t.Helper()
		d.must(code, "POST", "/v1/invoices/I1/payments", fmt.Sprintf(`{"payment_id":%q,"what":%q,"on":%q,"cents":%d}`, id, what, on, cents))
	}
	pay(200, "P1", "paid", "2027-01-31", 51650)
	pay(200, "P1", "paid", "2027-01-31", 51650) // the same one again
	pay(409, "P1", "paid", "2027-01-31", 5)
	pay(409, "P9", "paid", "2027-01-30", 5)
	pay(200, "P2", "paid", "2027-02-10", 51650)
	pay(409, "P0", "paid", "2027-02-01", 1)
	if _, n, _, _ := d.taxOf("2027-01"); n != 1650 {
		t.Fatal(n)
	}
	d.must(200, "POST", "/v1/invoices", `{"invoice_id":"C1","agency_id":"BAY","on":"2027-02-15","credits_invoice_id":"I1","lines":[{"line_id":"1","text":"","cents":-100000,"work_id":""}]}`)
	if _, n, _, _ := d.taxOf("2027-02"); n != 1650 {
		t.Fatal("a credit is no money", n)
	}
	pay(409, "P3", "refunded", "2027-02-20", 103301)
	pay(200, "P3", "refunded", "2027-02-20", 103300)
	if _, n, sales, _ := d.taxOf("2027-01"); n != 1650 || sales != 500 {
		t.Fatal("January changed", n, sales)
	}
	if _, n, sales, _ := d.taxOf("2027-02"); n != -1650 || sales != -500 {
		t.Fatal("all of it went back", n, sales)
	}
	if x := d.must(200, "GET", "/v1/returns", ""); len(x["returns"].([]any)) != 3 {
		t.Fatal(x)
	}
}

func TestStrangeInput(t *testing.T) {
	d := setup(t, "accrual")
	for _, b := range []string{``, `[]`, `{"x":1}`, strings.Replace(one, "100000", "1e30", 1), strings.Replace(one, "100000", "99999999999999999", 1), strings.Replace(one, "2027-01-31", "2027-02-30", 1), strings.Replace(one, "2027-01-31", "2026-12-31", 1),
		strings.Replace(one, `"work_id":""`, `"work_id":"magic"`, 1), strings.Replace(one, "January", `a\u0000`, 1), strings.Replace(one, `"lines":[`, `"lines":[],"x":[`, 1)} {
		if got, x := d.ask("POST", "/v1/invoices", b, "Content-Type", "application/json"); got != 400 {
			t.Errorf("%.70s: %d %v", b, got, x)
		}
	}
	d.must(404, "POST", "/v1/invoices", strings.Replace(one, "BAY", "NOBODY", 1))
	for at, want := range map[string]int{"/v1/returns/2027-13": 400, "/v1/invoices/none": 404, "/v1/invoices?agency_id=%00": 400, "/nothing": 404, "/v1/works": 200, "/": 200} {
		if got, x := d.ask("GET", at, ""); got != want {
			t.Errorf("%s: %d %v, want %d", at, got, x, want)
		}
	}
	d.must(403, "GET", "/v1/company", "", "Host", "evil.example")
	d.must(403, "POST", "/v1/invoices", one, "Sec-Fetch-Site", "cross-site")
	d.must(415, "POST", "/v1/invoices", one, "Content-Type", "text/plain")
}

func TestSignIn(t *testing.T) {
	d := setup(t, "accrual")
	pub, key, _ := ed25519.GenerateKey(nil)
	f := filepath.Join(t.TempDir(), "keys.txt")
	if err := os.WriteFile(f, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.s.Keys = &pass.File{Part: "salestax", Path: f}
	srv := httptest.NewServer(d.s.Handler())
	defer srv.Close()
	d.url = srv.URL
	for _, x := range []struct {
		method, at, body string
		may              map[string][]string
		want             int
	}{{"GET", "/healthz", "", nil, 200}, {"GET", "/v1/company", "", nil, 401}, {"GET", "/v1/company", "", map[string][]string{"*": {look}}, 200}, {"GET", "/v1/company", "", map[string][]string{"BAY": {look, work}}, 403},
		{"POST", "/v1/invoices", one, map[string][]string{"*": {look}}, 403}, {"POST", "/v1/invoices", one, map[string][]string{"*": {work}}, 200}, {"POST", "/v1/try", one, map[string][]string{"*": {look}}, 200}} {
		h := []string{}
		if x.may != nil {
			h = append(h, pass.Header, pass.Sign(pass.Pass{Part: "salestax", UserID: "u1", Name: "Ana", May: x.may, Method: x.method, Path: x.at, Expires: time.Now().Add(20 * time.Second).Unix()}, "K1", key))
		}
		if got, r := d.ask(x.method, x.at, x.body, h...); got != x.want {
			t.Errorf("%s %s %v: %d %v, want %d", x.method, x.at, x.may, got, r, x.want)
		}
	}
}
