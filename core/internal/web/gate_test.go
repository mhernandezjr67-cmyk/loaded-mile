package web

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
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

// Behind the gate nothing is believed but the signed pass.
func TestBehindTheGate(t *testing.T) {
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
	mine, other := strings.ToLower(flow.NewID("gate")), strings.ToLower(flow.NewID("gate"))
	for _, a := range []string{mine, other} {
		check(s.AddAgency(ctx, a, "Agency "+a, "", flow.ExamplePrices, nil))
		for _, trip := range []string{"T-1", "T-2"} { // no facts at all, so each waits for a person
			raw, _ := json.Marshal(map[string]any{"message_id": trip, "trip": map[string]any{"agency_id": a, "trip_id": trip, "date_of_service": "2026-12-28", "vehicle": "ground", "outcome": "transported",
				"patient": map[string]any{"first_name": "Pat", "last_name": "Example" + trip, "birth_date": "1950-02-03"}}})
			_, err := s.TakeTrip(ctx, a, raw)
			check(err)
		}
		for did := true; did; {
			did, err = s.Step(ctx, a)
			check(err)
		}
	}
	// Someone with a login of the old kind, signed in before the gate was switched on.
	_, secret, err := s.AddUser(ctx, mine+"@example.com", "Old Login", "a long password here", map[string]string{mine: "manager"})
	check(err)
	old, err := s.SignIn(ctx, mine+"@example.com", "a long password here", flow.TOTP(secret, time.Now().Unix()/30))
	check(err)

	pub, key, _ := ed25519.GenerateKey(nil)
	_, wrong, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	check(os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600))
	t.Setenv("LM_ACCESS_KEYS", file)
	h := New(s)

	type may = map[string][]string
	look, work, all := []string{"trips.look"}, []string{"trips.look", "trips.work"}, []string{"log.look", "trips.look", "trips.work"}
	ask := func(method, at string, form url.Values, change func(*pass.Pass), k ed25519.PrivateKey, m may) (int, string, http.Header) {
		t.Helper()
		var r *http.Request
		if form != nil {
			r = httptest.NewRequest(method, at, strings.NewReader(form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			r = httptest.NewRequest(method, at, nil)
		}
		r.AddCookie(&http.Cookie{Name: "core", Value: old}) // counts for nothing here
		if m != nil {
			p := pass.Pass{Part: "core", UserID: "kpham", Name: "Kim Pham", May: m, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}
			if change != nil {
				change(&p)
			}
			r.Header.Set(pass.Header, pass.Sign(p, "K1", k))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String(), w.Result().Header
	}
	trip := "/a/" + mine + "/trip/T-1"

	for _, at := range []string{"/", "/a/" + mine, "/a/" + mine + "/queue", "/a/" + mine + "/find?q=pat", "/a/" + mine + "/audit", trip} {
		if code, body, _ := ask("GET", at, nil, nil, nil, nil); code != 401 || !strings.Contains(body, "no_pass") {
			t.Errorf("%s without a pass, with an old login: %d", at, code)
		}
	}
	for name, change := range map[string]func(*pass.Pass){
		"for another part": func(p *pass.Pass) { p.Part = "patients" }, "for another page": func(p *pass.Pass) { p.Path = "/a/" + mine },
		"for another method": func(p *pass.Pass) { p.Method = "POST" }, "too old": func(p *pass.Pass) { p.Expires = time.Now().Unix() - 1 },
		"good for years": func(p *pass.Pass) { p.Expires = time.Now().AddDate(1, 0, 0).Unix() }, "for nobody": func(p *pass.Pass) { p.UserID = "" },
	} {
		if code, _, _ := ask("GET", trip, nil, change, key, may{"*": all}); code != 401 {
			t.Errorf("a pass %s: %d", name, code)
		}
	}
	if code, _, _ := ask("GET", trip, nil, nil, wrong, may{"*": all}); code != 401 {
		t.Errorf("a pass signed by someone else: %d", code)
	}
	for _, x := range [][2]string{{"GET", "/signin"}, {"POST", "/signin"}, {"POST", "/signout"}} {
		if code, _, _ := ask(x[0], x[1], url.Values{"email": {mine + "@example.com"}, "password": {"a long password here"}}, nil, key, may{"*": all}); code != 404 && code != 405 {
			t.Errorf("%s %s still answers: %d", x[0], x[1], code)
		}
	}

	// Reading.
	code, body, _ := ask("GET", trip, nil, nil, key, may{mine: look})
	if code != 200 || !strings.Contains(body, "Kim Pham, viewer") || strings.Contains(body, "Sign out") || strings.Contains(body, "Audit log") {
		t.Errorf("a reader's page: %d", code)
	}
	if strings.Contains(body, `<form method="post"`) {
		t.Error("a reader is offered a form")
	}
	if strings.Contains(body, other) {
		t.Error("the page names an agency that is not theirs")
	}
	for _, at := range []string{"/a/" + other, "/a/" + other + "/queue", "/a/" + other + "/trip/T-1", "/a/nowhere"} {
		if code, _, _ := ask("GET", at, nil, nil, key, may{mine: all}); code != 404 {
			t.Errorf("%s with a pass for another agency: %d", at, code)
		}
	}
	if code, _, _ := ask("GET", "/", nil, nil, key, may{mine: {"dispatch.look"}}); code != 404 {
		t.Errorf("a dispatcher got in: %d", code)
	}
	if code, _, h := ask("GET", "/", nil, nil, key, may{mine: look}); code != 303 || h.Get("Location") != "/a/"+mine {
		t.Errorf("the first page: %d %s", code, h.Get("Location"))
	}
	for who, x := range map[string]struct {
		m    may
		code int
	}{"biller": {may{mine: work}, 404}, "auditor": {may{mine: {"trips.look", "log.look"}}, 200}, "owner": {may{"*": all}, 200}} {
		if code, _, _ := ask("GET", "/a/"+mine+"/audit", nil, nil, key, x.m); code != x.code {
			t.Errorf("%s opening the audit log: %d", who, code)
		}
	}

	// Changing.
	words := url.Values{"words": {"Made-up reason"}}
	if code, _, _ := ask("POST", trip+"/take", url.Values{}, nil, key, may{mine: {"trips.look", "log.look"}}); code != 403 {
		t.Errorf("a reader took work: %d", code)
	}
	if code, _, _ := ask("POST", "/a/"+other+"/trip/T-1/close", words, nil, key, may{mine: all, other: look}); code != 403 {
		t.Errorf("closing at an agency they may only read: %d", code)
	}
	if code, _, _ := ask("POST", trip+"/take", url.Values{}, nil, key, may{mine: work}); code != 303 {
		t.Errorf("a biller taking work: %d", code)
	}
	if _, body, _ := ask("GET", trip, nil, nil, key, may{mine: work}); !strings.Contains(body, "Taken by Kim Pham") {
		t.Error("the work does not carry their name")
	}
	if code, _, _ := ask("POST", trip+"/close", words, nil, key, may{mine: work}); code != 403 {
		t.Errorf("a biller closed a trip unpaid: %d", code)
	}
	if code, _, _ := ask("POST", trip+"/close", words, nil, key, may{mine: all}); code != 303 {
		t.Errorf("an owner closing a trip: %d", code)
	}
	if _, body, _ := ask("GET", "/a/"+mine+"/audit", nil, func(p *pass.Pass) { p.Name = "Kim Pham-Lee" }, key, may{mine: all}); !strings.Contains(body, "Kim Pham-Lee") {
		t.Error("the log does not follow a changed name")
	}
	// A person from the gate is not a login here.
	if _, err := s.SignIn(ctx, "acc_kpham", "", "000000"); err == nil {
		t.Error("someone signed in as a person from the gate")
	}
	// The other parts still use their keys, and the health page needs nothing.
	if code, _, _ := ask("GET", "/v1/health", nil, nil, nil, nil); code != 200 {
		t.Errorf("health: %d", code)
	}
	if code, _, _ := ask("GET", "/v1/trips/T-1", nil, nil, key, may{"*": all}); code != 401 {
		t.Errorf("a pass opened the machines' side: %d", code)
	}
}
