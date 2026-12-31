package web

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/core/internal/flow"
	"loadedmile/core/internal/pass"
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
	check(flow.Migrate(ctx, dsn))
	s, err := flow.Open(ctx, dsn)
	check(err)
	defer s.DB.Close()
	mine := strings.ToLower(flow.NewID("set"))
	check(s.AddAgency(ctx, mine, "Agency "+mine, "9000000015", flow.ExamplePrices, nil))
	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	check(os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600))
	t.Setenv("LM_ACCESS_KEYS", file)
	h := New(s)
	ask := func(method, at string, form url.Values, may map[string][]string) (int, string, string) {
		t.Helper()
		r := httptest.NewRequest(method, at, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		p := pass.Pass{Part: "core", UserID: "kpham", Name: "Kim Pham", May: may, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}
		r.Header.Set(pass.Header, pass.Sign(p, "K1", key))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Code, rec.Body.String(), rec.Header().Get("Location")
	}
	work, all := []string{"trips.look", "trips.work"}, []string{"log.look", "trips.look", "trips.work"}
	at := "/a/" + mine + "/settings"
	for who, may := range map[string]map[string][]string{"biller": {mine: work}, "auditor": {mine: {"trips.look", "log.look"}}} {
		if code, body, _ := ask("GET", at, nil, may); code != 404 || strings.Contains(body, "Settings") {
			t.Errorf("%s: %d", who, code)
		}
		if code, _, _ := ask("POST", at+"/prices", url.Values{"A0429": {"1"}}, may); code != 403 && code != 404 {
			t.Errorf("%s changes prices: %d", who, code)
		}
	}
	manager, owner := map[string][]string{mine: all}, map[string][]string{"*": all}
	code, body, _ := ask("GET", at, nil, manager)
	if code != 200 || !strings.Contains(body, `value="1,150.00"`) || strings.Contains(body, "<h2>People</h2>") || strings.Contains(body, "/new-agency") {
		t.Fatal(code, body)
	}
	seen := strings.Split(strings.Split(body, `name="seen" value="`)[1], `"`)[0]
	if code, body, _ := ask("POST", at+"/prices", url.Values{"seen": {seen}, "A0429": {"12,5"}}, manager); code != 400 || !strings.Contains(body, `value="12,5"`) || !strings.Contains(body, "write a price") {
		t.Error("a mistake must keep what was typed:", code)
	}
	if code, _, to := ask("POST", at+"/prices", url.Values{"seen": {seen}, "A0429": {"1,300"}}, manager); code != 303 || to != at+"?saved=prices" {
		t.Error(code, to)
	}
	if code, body, _ := ask("POST", at+"/prices", url.Values{"seen": {seen}, "A0429": {"9"}}, manager); code != 409 || !strings.Contains(body, `value="1,300.00"`) {
		t.Error("an old page must show what is there now:", code)
	}
	if _, body, _ := ask("GET", "/a/"+mine+"/audit", nil, manager); !strings.Contains(body, "Before: A0429 $1,150.00. Now: A0429 $1,300.00.") {
		t.Error("the log does not say what changed")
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

	// Two trips of one patient that wait for the same thing: one answer for both.
	for i, trip := range []string{"T-1", "T-2"} {
		raw, _ := json.Marshal(map[string]any{"message_id": trip, "trip": map[string]any{"agency_id": mine, "trip_id": trip, "date_of_service": []string{"2026-12-20", "2026-12-22"}[i], "vehicle": "ground", "outcome": "transported",
			"patient": map[string]any{"first_name": "Dia", "last_name": "Lysis", "birth_date": "1950-02-03"}}})
		_, err := s.TakeTrip(ctx, mine, raw)
		check(err)
	}
	for did := true; did; {
		did, err = s.Step(ctx, mine)
		check(err)
	}
	trip := "/a/" + mine + "/trip/T-1"
	if code, body, _ := ask("GET", trip, nil, manager); code != 200 || !strings.Contains(body, "Also for this patient's 1 other trip with the same question") || !strings.Contains(body, "/trip/T-2") {
		t.Error("the other trip is not offered:", code)
	}
	code, _, to := ask("POST", trip+"/close", url.Values{"words": {"Made-up reason"}, "alike": {"1"}}, manager)
	if code != 303 || !strings.Contains(to, "?done=2&left=0") {
		t.Error(code, to)
	}
	if _, body, _ := ask("GET", to, nil, manager); !strings.Contains(body, "Saved for 2 trips.") {
		t.Error("the page does not say what was done")
	}
	if code, _, _ := ask("GET", "/new-agency", nil, manager); code != 404 {
		t.Error("a manager of one agency may not add others:", code)
	}
	id := strings.ToUpper(flow.NewID("n"))
	form := url.Values{"id": {id}, "name": {"New EMS"}, "zone": {"America/Chicago"}, "npi": {"12"}}
	if code, body, _ := ask("POST", "/new-agency", form, owner); code != 400 || !strings.Contains(body, id) {
		t.Error(code)
	}
	form.Set("npi", "9000000015")
	if code, _, to := ask("POST", "/new-agency", form, owner); code != 303 || to != "/a/"+id+"/settings?saved=new" {
		t.Error(code, to)
	}
	if code, body, _ := ask("GET", "/", nil, map[string][]string{"nowhere": all}); code != 404 || !strings.Contains(body, "Ask your manager") {
		t.Error("somebody with nothing to open should be told so:", code)
	}
}
