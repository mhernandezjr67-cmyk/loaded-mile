package web

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"loadedmile/patients/internal/bill"
	"loadedmile/patients/internal/pass"
)

// Behind the gate the staff pages believe only the signed pass. Patients still
// open their own bills with the code from their letter.
func TestStaffBehindTheGate(t *testing.T) {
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
	s, err := bill.Open(ctx, dsn, "http://localhost")
	check(err)
	defer s.DB.Close()
	now := time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	mine, other := strings.ToLower(bill.NewID("gate")), strings.ToLower(bill.NewID("gate"))
	_, ex := examples(t)
	for _, a := range []string{mine, other} {
		_, err := s.DB.Exec(ctx, "INSERT INTO agencies (agency_id, name, phone, address) VALUES ($1,$2,'555','x')", a, "Agency "+a)
		check(err)
		_, err = s.TakeBalance(ctx, a, []byte(strings.ReplaceAll(ex["balance"], "pecan-ems", a)))
		check(err)
	}
	_, secret, err := s.AddStaff(ctx, mine+"@example.com", "Old Login", "a long password here", map[string]string{mine: "approver"})
	check(err)
	old, err := s.StaffSignIn(ctx, mine+"@example.com", "a long password here", bill.TOTP(secret, now.Unix()/30))
	check(err)

	pub, key, _ := ed25519.GenerateKey(nil)
	_, wrong, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	check(os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600))
	t.Setenv("LM_ACCESS_KEYS", file)
	h := New(s)

	type may = map[string][]string
	look, work, owner := []string{"bills.look"}, []string{"bills.look", "bills.work"}, []string{"bills.look", "bills.work", "log.look"}
	ask := func(user, method, at string, form url.Values, change func(*pass.Pass), k ed25519.PrivateKey, m may) (int, string) {
		t.Helper()
		r := httptest.NewRequest(method, at, strings.NewReader(form.Encode()))
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		r.AddCookie(&http.Cookie{Name: "staff", Value: old}) // counts for nothing here
		if m != nil {
			p := pass.Pass{Part: "patients", UserID: user, Name: "Person " + user, May: m, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}
			if change != nil {
				change(&p)
			}
			r.Header.Set(pass.Header, pass.Sign(p, "K1", k))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	list, trip := "/staff/"+mine, "/staff/"+mine+"/trip/PC-2001"

	for _, at := range []string{"/staff", list, trip} {
		if code, body := ask("", "GET", at, nil, nil, nil, nil); code != 401 || !strings.Contains(body, "no_pass") {
			t.Errorf("%s without a pass, with an old login: %d", at, code)
		}
	}
	for name, change := range map[string]func(*pass.Pass){
		"for another part": func(p *pass.Pass) { p.Part = "core" }, "for another page": func(p *pass.Pass) { p.Path = list },
		"for another method": func(p *pass.Pass) { p.Method = "POST" }, "too old": func(p *pass.Pass) { p.Expires = time.Now().Unix() - 1 },
	} {
		if code, _ := ask("a", "GET", trip, nil, change, key, may{"*": owner}); code != 401 {
			t.Errorf("a pass %s: %d", name, code)
		}
	}
	if code, _ := ask("a", "GET", trip, nil, nil, wrong, may{"*": owner}); code != 401 {
		t.Errorf("a pass signed by someone else: %d", code)
	}
	if code, _ := ask("a", "POST", "/staff/signin", url.Values{"email": {mine + "@example.com"}}, nil, key, may{"*": owner}); code != 404 && code != 405 {
		t.Errorf("the old staff sign-in still answers: %d", code)
	}
	if code, _ := ask("a", "GET", "/staff/"+other+"/trip/PC-2001", nil, nil, key, may{mine: owner}); code != 404 {
		t.Errorf("another agency's bill: %d", code)
	}

	// Someone who may only read sees everything and is offered nothing to change.
	code, body := ask("reader", "GET", trip, nil, nil, key, may{mine: look})
	if code != 200 || !strings.Contains(body, "Person reader, viewer") || strings.Contains(body, "<form") || strings.Contains(body, other) {
		t.Errorf("a reader's page: %d, a form: %v", code, strings.Contains(body, "<form"))
	}
	words := func(kv ...string) url.Values {
		v := url.Values{"words": {"Made-up reason"}}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	for _, at := range []string{"/writeoff", "/notice", "/answer", "/review", "/estate", "/dismissed"} {
		if code, _ := ask("reader", "POST", trip+at, words("amount", "5", "what", "death", "date", "2026-12-01"), nil, key, may{mine: look}); code != 403 {
			t.Errorf("a reader did %s: %d", at, code)
		}
	}

	// Asking and deciding are for two different people.
	if code, _ := ask("bea", "POST", trip+"/writeoff", words("amount", "25.00"), nil, key, may{mine: work}); code != 303 {
		t.Fatalf("a biller asking for a write-off: %d", code)
	}
	_, body = ask("bea", "GET", list, nil, nil, key, may{mine: work})
	if !strings.Contains(body, "Waiting for an approver") {
		t.Error("a biller is offered the decision")
	}
	id := ""
	_, body = ask("ann", "GET", list, nil, nil, key, may{mine: owner})
	if m := regexp.MustCompile(`/decide/([A-Za-z0-9_]+)"`).FindStringSubmatch(body); m != nil {
		id = m[1]
	} else {
		t.Fatal("an owner is not offered the decision")
	}
	decide := list + "/decide/" + id
	yes := url.Values{"answer": {"approve"}}
	for who, m := range map[string]may{"reader": {mine: look}, "bea": {mine: work}} {
		if code, _ := ask(who, "POST", decide, yes, nil, key, m); code != 403 {
			t.Errorf("%s approved it: %d", who, code)
		}
	}
	if code, _ := ask("bea", "POST", decide, yes, nil, key, may{mine: owner}); code != 403 {
		t.Errorf("the one who asked approved it: %d", code)
	}
	if code, _ := ask("ann", "POST", decide, yes, nil, key, may{mine: owner}); code != 303 {
		t.Errorf("an owner approving it: %d", code)
	}
	var by, name string
	check(s.In(ctx, mine, func(tx *bill.Tx) error {
		return tx.QueryRow(ctx, "SELECT decided_by, name FROM approvals JOIN staff ON staff_id=decided_by WHERE approval_id=$1", id).Scan(&by, &name)
	}))
	if by != "acc_ann" || name != "Person ann" {
		t.Errorf("decided by %s, %s", by, name)
	}
	if _, err := s.StaffSignIn(ctx, "acc_ann", "", "000000"); err == nil {
		t.Error("someone signed in as a person from the gate")
	}

	// The patients' own site asks for no pass.
	for _, at := range []string{"/", "/rights"} {
		if code, _ := ask("", "GET", at, nil, nil, nil, nil); code != 200 {
			t.Errorf("%s for a patient: %d", at, code)
		}
	}
}
