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

	"loadedmile/members/pass"
	"loadedmile/members/store"
)

type door struct {
	t   *testing.T
	s   *Server
	url string
}

func open(t *testing.T) *door {
	t.Helper()
	dsn := os.Getenv("MEMBERS_TEST_DB")
	if dsn == "" {
		t.Skip("MEMBERS_TEST_DB is not set, so the tests that need PostgreSQL did not run")
	}
	ctx := context.Background()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(ctx, "DROP SCHEMA members CASCADE"); err != nil {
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

const program = `{"version":%d,"program":{"name":"Ridge","government":false,"terms":{"covers_emergency":true,"covers_non_emergency":true,"uninsured_off_pct":%d,"trips_per_year":0,"wait_days":0,"most_people":0},
"approved_on":"2026-06-01","contract_sent_on":"2026-05-01","areas":[{"area_id":"R","name":"Ridge County","kind":"county","permitted_by":"Judge","permitted_on":"2026-05-01","primary":true,"notice_sent_on":""}],
"adverts":[],"bonds":[{"number":"B1","cents":20000,"from":"2026-10-01","to":"2028-01-31","self_insured":false}],
"periods":[{"period_id":"2027","enroll_from":"2026-11-15","enroll_to":"2027-10-31","cover_from":"2027-01-01","cover_to":"2027-12-31","prices_cents":{"household":%d},"dates_sent_on":"2026-10-01","list_sent_on":""}],"reviewed_on":"","totals_sent":[]}}`

func home(id, name string) string {
	return fmt.Sprintf(`{"membership_id":%q,"period_id":"2027","area_id":"R","kind":"household","address":"1 Elm, Ridge","people":[{"name":%q,"dob":"1950-03-04","medicare":true}],"no_medicaid":true,"enrolled_on":"2027-01-01"}`, id, name)
}

func trip(id, name, more string) string {
	return fmt.Sprintf(`{"trip_id":%q,"patient_name":%q,"patient_dob":"1950-03-04","trip_date":"2027-02-01","emergency":true,"payer":"medicare","insurance_decided":true,"medically_necessary":"yes","coinsurance_cents":9000%s}`, id, name, more)
}

func TestProgram(t *testing.T) {
	d := open(t)
	const at = "/v1/agencies/BAY"
	d.must(404, "GET", at, "")
	d.must(200, "PUT", at+"/program", fmt.Sprintf(program, 0, 40, 6500))
	d.must(409, "PUT", at+"/program", fmt.Sprintf(program, 0, 40, 6500)) // from an old version
	x := d.must(200, "POST", at+"/memberships", home("M1", "Stroud, Ada"))
	if x["fee_cents"] != 6500.0 {
		t.Fatalf("%v", x)
	}
	d.must(200, "POST", at+"/memberships", home("M1", "Stroud, Ada")) // twice, made once
	d.must(409, "POST", at+"/memberships", home("M1", "Oakes, Percy"))
	d.must(409, "POST", at+"/memberships", home("M2", "ADA STROUD")) // a member already
	d.must(200, "POST", at+"/memberships", home("M3", "Oakes, Percy"))
	d.must(200, "POST", at+"/memberships", home("M4", "Vance, Bo"))
	d.must(400, "POST", at+"/memberships", home("M5", "Ivers, Flo"))     // $260.00 would pass the bond of $200.00
	d.must(409, "PUT", at+"/program", fmt.Sprintf(program, 1, 40, 7000)) // sold at this price
	d.must(409, "PUT", at+"/program", fmt.Sprintf(program, 1, 50, 6500)) // and on these terms

	pay := func(cents int, id string) string {
		return fmt.Sprintf(`{"payment_id":%q,"paid_on":"2027-01-02","cents":%d,"how":"check 1"}`, id, cents)
	}
	d.must(200, "POST", at+"/memberships/M1/payments", pay(6500, "p1"))
	d.must(200, "POST", at+"/memberships/M1/payments", pay(6500, "p1")) // twice, counted once
	d.must(409, "POST", at+"/memberships/M1/payments", pay(6400, "p1"))
	d.must(409, "POST", at+"/memberships/M1/payments", pay(1, "p2"))
	d.must(409, "POST", at+"/memberships/M3/payments", pay(-1, "p3"))
	d.must(404, "POST", at+"/memberships/none/payments", pay(1, "p4"))

	x = d.must(200, "POST", at+"/trips/look", trip("T1", "Stroud, Ada", ""))
	if x["waive_cents"] != 9000.0 {
		t.Fatalf("%v", x)
	}
	d.must(200, "POST", at+"/trips", trip("T1", "Stroud, Ada", ""))
	d.must(200, "POST", at+"/trips", trip("T1", "Stroud, Ada", ""))
	x = d.must(200, "POST", at+"/trips", trip("T1", "Stroud, Ada", `,"deductible_cents":100`)) // the insurer changed its mind
	if x["waive_cents"] != 9100.0 {
		t.Fatalf("%v", x)
	}
	x = d.must(200, "GET", at, "")
	p := x["periods"].([]any)[0].(map[string]any)
	if w := p["tests"].([]any)[0].(map[string]any)["waived_cents"]; w != 9100.0 {
		t.Errorf("the trip was counted as %v", w)
	}
	x = d.must(200, "GET", at+"/periods/2027/list", "")
	if n := len(x["members"].([]any)); n != 1 { // two have not paid
		t.Errorf("%d on the list", n)
	}
	x = d.must(200, "POST", at+"/memberships/M1/leave", `{"on":"2027-01-31","why":"moved away"}`)
	if x["ended_on"] != "2027-01-31" {
		t.Errorf("%v", x)
	}
	x = d.must(200, "POST", at+"/trips", trip("T1", "Stroud, Ada", ""))
	if x["code"] != "not_that_day" {
		t.Errorf("%v", x)
	}
	d.must(400, "POST", at+"/memberships", home("M2", "ADA STROUD")) // the bond is still full
	d.must(200, "POST", at+"/memberships/M3/leave", `{"on":"2027-02-01","why":"never paid"}`)
	d.must(200, "POST", at+"/memberships", home("M2", "ADA STROUD")) // she may join again
	if x = d.must(200, "GET", at+"/memberships?find=stroud", ""); x["total"] != 2.0 {
		t.Errorf("%v", x["total"])
	}
	if x = d.must(200, "GET", at+"/memberships?find=%25", ""); x["total"] != 0.0 {
		t.Errorf("a percent sign found %v", x["total"])
	}
	if x = d.must(200, "GET", at+"/renewals?days=400", ""); len(x["memberships"].([]any)) != 2 {
		t.Errorf("%v", x)
	}
}

// People who sell at the same moment can not pass the bond together.
func TestAtOnce(t *testing.T) {
	d := open(t)
	const at = "/v1/agencies/BAY"
	d.must(200, "PUT", at+"/program", fmt.Sprintf(program, 0, 40, 6500))
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.ask("POST", at+"/memberships", home(fmt.Sprint("M", i), fmt.Sprintf("Person%c, Al", 'a'+i)))
		}()
	}
	wg.Wait()
	if x := d.must(200, "GET", at+"/memberships", ""); x["total"] != 3.0 {
		t.Fatalf("%v were sold, and the bond covers 3", x["total"])
	}
}

func TestStrangeInput(t *testing.T) {
	d := open(t)
	const at = "/v1/agencies/BAY"
	d.must(200, "PUT", at+"/program", fmt.Sprintf(program, 0, 40, 6500))
	good := home("M1", "Stroud, Ada")
	for _, b := range []string{`[]`, `null`, `{"x":1}`, strings.Replace(good, "Stroud", `a\u0000`, 1), strings.Replace(good, "1950-03-04", "1950-13-04", 1), strings.Replace(good, `"no_medicaid":true`, `"no_medicaid":false`, 1)} {
		if c, x := d.ask("POST", at+"/memberships", b); c != 400 {
			t.Errorf("%.70s: %d %v", b, c, x)
		}
	}
	for _, b := range []string{trip("", "A, B", ""), trip("T", "", ""), trip("T", "A, B", `,"copay_cents":-1`), trip("T", "A, B", `,"copay_cents":1.5`), strings.Replace(trip("T", "A, B", ""), "medicare", "aetna", 1), strings.Replace(trip("T", "A, B", ""), `"yes"`, `"maybe"`, 1)} {
		if c, x := d.ask("POST", at+"/trips", b); c != 400 {
			t.Errorf("%.70s: %d %v", b, c, x)
		}
	}
	for p, want := range map[string]int{"/v1/agencies/%00": 400, "/v1/agencies/BAY/memberships?find=%00": 400, "/v1/agencies/BAY/memberships/%ff": 400, "/v1/agencies/BAY/periods/x/list": 404, "/x": 404} {
		if c, x := d.ask("GET", p, ""); c != want {
			t.Errorf("%s: %d %v", p, c, x)
		}
	}
	d.must(403, "GET", at, "", "Host", "evil.example")
	d.must(403, "POST", at+"/memberships", good, "Sec-Fetch-Site", "cross-site")
	d.must(415, "POST", at+"/memberships", good, "Content-Type", "text/plain")
	// A name that a spreadsheet would run as a formula.
	d.must(200, "POST", at+"/memberships", home("M9", "=1+1, Ada"))
	d.must(200, "POST", at+"/memberships/M9/payments", `{"paid_on":"2027-01-02","cents":6500,"how":"card"}`)
	if x := d.must(200, "GET", at+"/periods/2027/list?as=csv", ""); !strings.Contains(x["text"].(string), `"'=1+1, Ada","1 Elm, Ridge",2027-01-01,65.00,M9`) {
		t.Errorf("%v", x)
	}
}

func TestPass(t *testing.T) {
	d := open(t)
	d.must(200, "PUT", "/v1/agencies/BAY/program", fmt.Sprintf(program, 0, 40, 6500))
	d.must(200, "PUT", "/v1/agencies/CDR/program", fmt.Sprintf(program, 0, 40, 6500))
	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: d.s.Store, Keys: &pass.File{Part: "members", Path: file}}).Handler()
	ask := func(may map[string][]string, method, at, body string) (int, string) {
		p := pass.Pass{Part: "members", UserID: "U1", Name: "Pat", May: may, Method: method, Path: at, Expires: time.Now().Add(20 * time.Second).Unix()}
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
	for _, x := range []struct {
		may              map[string][]string
		method, at, body string
		want             int
	}{
		{nil, "GET", "/v1/agencies/BAY", "", 401}, {nil, "GET", "/healthz", "", 200}, {bay, "GET", "/v1/agencies/BAY", "", 200}, {bay, "GET", "/v1/agencies/CDR", "", 403},
		{bay, "POST", "/v1/agencies/BAY/memberships", home("M1", "Stroud, Ada"), 403}, {bay, "POST", "/v1/agencies/BAY/trips", trip("T1", "Stroud, Ada", ""), 403}, {bay, "POST", "/v1/agencies/BAY/trips/look", trip("T1", "Stroud, Ada", ""), 200},
		{map[string][]string{"BAY": {look, work}}, "POST", "/v1/agencies/BAY/memberships", home("M1", "Stroud, Ada"), 200}, {map[string][]string{"BAY": {look, work}}, "POST", "/v1/agencies/CDR/memberships", home("M1", "Stroud, Ada"), 403},
	} {
		if c, b := ask(x.may, x.method, x.at, x.body); c != x.want {
			t.Errorf("%s %s: %d %s, want %d", x.method, x.at, c, b, x.want)
		}
	}
	if _, b := ask(bay, "GET", "/v1/me", ""); strings.Contains(b, "CDR") {
		t.Error(b)
	}
}
