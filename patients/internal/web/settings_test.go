package web

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/patients/internal/bill"
	"loadedmile/patients/internal/pass"
)

func TestSettingsPagesBehindTheGate(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run")
	}
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(bill.Migrate(ctx, dsn))
	s, err := bill.Open(ctx, dsn, "https://bill.example.com")
	check(err)
	defer s.DB.Close()
	mine := strings.ToLower(bill.NewID("set"))
	check(s.StartAgency(ctx, bill.Staff{ID: "x"}, mine, "Agency "+mine, "555-010-0100", "1 Example Road, Pecan, TX 75000", "America/Chicago"))
	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	check(os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600))
	t.Setenv("LM_ACCESS_KEYS", file)
	h := New(s)
	ask := func(method, at string, form url.Values, may map[string][]string) (int, string, string) {
		t.Helper()
		r := httptest.NewRequest(method, at, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		p := pass.Pass{Part: "patients", UserID: "kpham", Name: "Kim Pham", May: may, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}
		r.Header.Set(pass.Header, pass.Sign(p, "K1", key))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Code, rec.Body.String(), rec.Header().Get("Location")
	}
	work, all := []string{"bills.look", "bills.work"}, []string{"log.look", "bills.look", "bills.work"}
	at := "/staff/" + mine + "/settings"
	for who, may := range map[string]map[string][]string{"biller": {mine: work}, "auditor": {mine: {"bills.look", "log.look"}}} {
		if code, body, _ := ask("GET", at, nil, may); code != 404 || strings.Contains(body, "Settings") {
			t.Errorf("%s: %d", who, code)
		}
		if code, _, _ := ask("POST", at+"/terms", url.Values{"count": {"5"}}, may); code != 403 && code != 404 {
			t.Errorf("%s changes prices: %d", who, code)
		}
	}
	manager, owner := map[string][]string{mine: all}, map[string][]string{"*": all}
	code, body, _ := ask("GET", at, nil, manager)
	if code != 200 || !strings.Contains(body, `name="count" inputmode="numeric" required aria-describedby="counth" value="4"`) || strings.Contains(body, "<h2>People</h2>") || strings.Contains(body, "/new-agency") {
		t.Fatal(code, body)
	}
	seen := strings.Split(strings.Split(body, `name="seen" value="`)[1], `"`)[0]
	terms := func(count, least string) url.Values {
		return url.Values{"seen": {seen}, "every": {"30"}, "count": {count}, "collections": {"150"}, "plan_min": {least}, "plan_months": {"24"}}
	}
	for _, x := range [][2]string{{"4.5", "25"}, {"", "25"}, {"5", "x"}, {"99", "25"}} {
		if code, body, _ := ask("POST", at+"/terms", terms(x[0], x[1]), manager); code != 400 || !strings.Contains(body, `value="`+x[0]+`"`) || !strings.Contains(body, `value="150"`) {
			t.Error("a mistake must keep what was typed:", x, code)
		}
	}
	if code, _, to := ask("POST", at+"/terms", terms("6", "40"), manager); code != 303 || to != at+"?saved=terms" {
		t.Error(code, to)
	}
	if code, body, _ := ask("POST", at+"/terms", terms("5", "25"), manager); code != 409 || !strings.Contains(body, `value="40.00"`) {
		t.Error("an old page must show what is there now:", code)
	}
	if _, body, _ := ask("GET", at, nil, manager); !strings.Contains(body, "Before: days before collections 120, smallest plan payment $25.00, statements 4. Now: days before collections 150, smallest plan payment $40.00, statements 6") {
		t.Error("the page does not say what changed")
	}
	for _, x := range []string{"invite", "role", "remove", "link", "nothing"} { // people belong to the gate
		if code, _, _ := ask("POST", at+"/"+x, url.Values{}, owner); code != 404 {
			t.Error(x, code)
		}
	}
	if code, body, _ := ask("POST", at+"/key", url.Values{"label": {"crew"}}, manager); code != 200 || !strings.Contains(body, "pk_test_") {
		t.Error("no key", code)
	}
	if code, body, _ := ask("GET", at, nil, manager); code != 200 || strings.Contains(body, "pk_test_") || !strings.Contains(body, "End the key of crew") {
		t.Error("the key is shown twice, or cannot be ended")
	}

	if code, _, _ := ask("GET", "/new-agency", nil, manager); code != 404 {
		t.Error("a manager of one agency may not add others:", code)
	}
	id := strings.ToUpper(bill.NewID("n"))
	form := url.Values{"id": {id}, "name": {"New EMS"}, "zone": {"America/Chicago"}, "phone": {"12"}, "address": {"1 Example Road, Pecan, TX 75000"}}
	if code, body, _ := ask("POST", "/new-agency", form, owner); code != 400 || !strings.Contains(body, id) {
		t.Error(code)
	}
	form.Set("phone", "555-010-0100")
	if code, _, to := ask("POST", "/new-agency", form, owner); code != 303 || to != "/staff/"+id+"/settings?saved=new" {
		t.Error(code, to)
	}
	if code, body, _ := ask("GET", "/staff", nil, map[string][]string{"nowhere": all}); code != 404 || !strings.Contains(body, "Ask your manager") {
		t.Error("somebody with nothing to open should be told so:", code)
	}
}
