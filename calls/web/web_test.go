package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/calls/books"
	"loadedmile/calls/desk"
	"loadedmile/calls/door"
	"loadedmile/calls/fake"
	"loadedmile/calls/pass"
	"loadedmile/calls/store"
)

const program = "a-key-for-programs-that-is-long-enough"

type obj = map[string]any
type may = map[string][]string

var (
	biller = may{"*": {"bills.look", "bills.work"}}
	ofBay  = may{"BAY": {"bills.look", "bills.work"}}
	boss   = may{"BAY": {"bills.look", "people.manage"}}
	crew   = may{"*": {"dispatch.step"}}
)

type office struct {
	*testing.T
	s    *store.Store
	b    *fake.Books
	h    http.Handler
	key  ed25519.PrivateKey
	mu   sync.Mutex
	now  time.Time
	seen []string
}

func open(t *testing.T) *office {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	o := &office{T: t, now: time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)}
	o.b = fake.New(o.now)
	for i := range 3 { // the tables are made again without harm
		s, err := store.Open(ctx, dsn, "", o.b)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := s.DB.Exec(ctx, "DROP SCHEMA calls CASCADE"); err != nil {
				t.Fatal(err)
			}
		}
		if i < 2 {
			s.DB.Close()
		}
		o.s = s
	}
	t.Cleanup(o.s.DB.Close)
	o.s.Now = func() time.Time { o.mu.Lock(); defer o.mu.Unlock(); return o.now }
	if err := o.s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	o.key = key
	file := filepath.Join(t.TempDir(), "public.txt")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_CALLS_KEY", program)
	o.h = (&Server{Store: o.s, Door: door.FromEnv("calls", "LM_CALLS_KEY"), Sites: map[string]string{"patients": `http://127.0.0.1:8201"><x`}, Seen: func(_ context.Context, user, agency string, trips []string, what string) error {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.seen = append(o.seen, fmt.Sprint(user, " ", agency, " ", len(trips)))
		return errors.New("the sign-in is away") // and nobody at the desk has to wait for it
	}}).Handler()
	return o
}

func (o *office) wait(d time.Duration) { o.mu.Lock(); o.now = o.now.Add(d); o.mu.Unlock() }

func (o *office) ask(who string, m may, method, at string, in any, change ...func(*http.Request)) (int, obj, string) {
	o.Helper()
	var b []byte
	switch x := in.(type) {
	case nil:
	case string:
		b = []byte(x)
	default:
		b, _ = json.Marshal(in)
	}
	r := httptest.NewRequest(method, at, bytes.NewReader(b))
	r.Host = "127.0.0.1:8410"
	r.Header.Set("Content-Type", "application/json")
	if who == "program" {
		r.SetBasicAuth("app", program)
	} else if m != nil {
		r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "calls", UserID: who, Name: who, May: m, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "K1", o.key))
	}
	for _, f := range change {
		f(r)
	}
	w := httptest.NewRecorder()
	o.h.ServeHTTP(w, r)
	out := obj{}
	json.Unmarshal(w.Body.Bytes(), &out) //nolint:errcheck // pages are not JSON
	return w.Code, out, w.Body.String()
}

func (o *office) want(what string, code int, who string, m may, method, at string, in any, words ...string) obj {
	o.Helper()
	got, out, text := o.ask(who, m, method, at, in)
	if got != code {
		o.Errorf("%s: got %d, want %d: %.300s", what, got, code, text)
	}
	for _, w := range words {
		if (w[0] == '!') == strings.Contains(text, strings.TrimPrefix(w, "!")) {
			o.Errorf("%s: %q in %.900s", what, w, text)
		}
	}
	return out
}

func (o *office) call(kind string, more obj) string {
	o.Helper()
	c := obj{"kind": kind, "phone": "7135550111"}
	for k, v := range more {
		c[k] = v
	}
	return o.want("a call", 200, "ann", biller, "POST", "/v1/calls", obj{"caller": c})["call_id"].(string)
}

const (
	ana    = "p-bay-galindo-beatrice"
	harold = "p-cfa-lindqvist-harold"
)

func (o *office) check(id, agency, person string, said obj, proof string) obj {
	o.Helper()
	return o.want("a check", 200, "ann", biller, "POST", "/v1/calls/"+id+"/check", obj{"agency_id": agency, "person": person, "said": said, "proof": proof})
}

var good = obj{"name": "Beatrice Galindo", "born": "4/9/1951", "zip": "77089"}

func TestWhoMayDoWhat(t *testing.T) {
	o := open(t)
	id := o.call("patient", nil)
	o.check(id, "BAY", ana, good, "")
	for _, x := range []struct {
		method, at                                    string
		in                                            any
		biller, ofBay, boss, crew, stranger, programs int
	}{
		{"GET", "/healthz", nil, 200, 200, 200, 200, 200, 200},
		{"GET", "/", nil, 200, 200, 200, 200, 401, 200},
		{"GET", "/v1/me", nil, 200, 200, 200, 403, 401, 403},
		{"GET", "/v1/today", nil, 200, 200, 200, 403, 401, 403},
		{"GET", "/v1/agencies/BAY/waiting", nil, 200, 200, 200, 403, 401, 403},
		{"GET", "/v1/agencies/CFA/waiting", nil, 200, 403, 403, 403, 401, 403},
		{"GET", "/v1/calls", nil, 200, 200, 200, 403, 401, 403},
		{"GET", "/v1/calls/" + id, nil, 200, 200, 200, 403, 401, 403},
		{"GET", "/v1/calls/" + id + "/told", nil, 200, 200, 403, 403, 401, 403},
		{"POST", "/v1/calls", obj{"caller": obj{"kind": "patient"}}, 200, 200, 403, 403, 401, 403},
		{"POST", "/v1/calls/" + id + "/find", obj{"name": "Beatrice Galindo", "born": "4/9/1951"}, 200, 200, 403, 403, 401, 403},
		{"POST", "/v1/calls/" + id + "/check", obj{"agency_id": "BAY", "person": ana}, 200, 200, 403, 403, 401, 403},
		{"POST", "/v1/calls/" + id + "/check", obj{"agency_id": "CFA", "person": harold}, 200, 403, 403, 403, 401, 403},
		{"GET", "/v1/insurers", nil, 200, 200, 200, 403, 401, 403},
		{"GET", "/v1/insurers/T0001", nil, 200, 200, 200, 403, 401, 403},
		{"POST", "/v1/insurers/T0001", obj{"version": 9, "reach": obj{}}, 409, 409, 403, 403, 401, 403},
		{"GET", "/v1/numbers", nil, 200, 200, 200, 403, 401, 403},
		{"GET", "/v1/agencies/BAY/answers", nil, 200, 200, 200, 403, 401, 200},
		{"GET", "/v1/agencies/CFA/answers", nil, 200, 403, 403, 403, 401, 200},
		{"POST", "/v1/answers/1/done", obj{}, 409, 409, 403, 403, 401, 403},
		{"POST", "/v1/promises/BACK-NONE", obj{"why": "x"}, 404, 404, 403, 403, 401, 403},
		{"GET", "/v1/nothing", nil, 404, 404, 404, 404, 401, 404},
	} {
		for _, y := range []struct {
			who  string
			m    may
			want int
		}{{"biller", biller, x.biller}, {"of bay", ofBay, x.ofBay}, {"boss", boss, x.boss}, {"crew", crew, x.crew}, {"stranger", nil, x.stranger}, {"program", nil, x.programs}} {
			if strings.HasPrefix(x.at, "/v1/calls/"+id) {
				o.check(id, "BAY", ana, good, "") // back to where it was
			}
			if got, _, text := o.ask(y.who, y.m, x.method, x.at, x.in); got != y.want {
				t.Errorf("%s %s %v as %s: %d, want %d: %.200s", x.method, x.at, x.in, y.who, got, y.want, text)
			}
		}
	}
	if len(o.seen) == 0 || o.seen[0] != "biller BAY 2" {
		t.Error("the sign-in is not told whose records were shown:", o.seen)
	}
}

func TestFromOutside(t *testing.T) {
	o := open(t)
	for what, x := range map[string]struct {
		f    func(*http.Request)
		code int
	}{
		"another host":     {func(r *http.Request) { r.Host = "evil.example" }, 403},
		"another web site": {func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, 403},
		"a form":           {func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }, 415},
		"a pass for another address": {func(r *http.Request) {
			r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "calls", UserID: "x", May: biller, Method: "GET", Path: "/v1/me", Expires: time.Now().Add(time.Minute).Unix()}, "K1", o.key))
		}, 401},
	} {
		if got, _, text := o.ask("ann", biller, "POST", "/v1/calls", obj{"caller": obj{"kind": "patient"}}, x.f); got != x.code {
			t.Errorf("%s: %d %s", what, got, text)
		}
	}
	o.want("not JSON", 400, "ann", biller, "POST", "/v1/calls", "{")
	o.want("an unknown word", 400, "ann", biller, "POST", "/v1/calls", obj{"shoe": 1})
	o.want("too much", 413, "ann", biller, "POST", "/v1/calls", obj{"by": strings.Repeat("x", 2<<20)})
	o.want("a zero byte", 400, "ann", biller, "POST", "/v1/calls", obj{"caller": obj{"kind": "patient", "name": "a\x00b"}})
	_, _, page := o.ask("ann", biller, "GET", "/", nil)
	if !strings.Contains(page, `href="http://127.0.0.1:8201&#34;&gt;&lt;x"`) {
		t.Error("links to other parts are not safe or not there:", page)
	}
}

func TestSomebodyCalls(t *testing.T) {
	o := open(t)
	id := o.call("patient", obj{"name": "Mrs. Galindo"})
	at := "/v1/calls/" + id
	o.want("nobody yet", 409, "ann", biller, "GET", at+"/told", nil)
	found := o.want("two people with one name", 200, "ann", biller, "POST", at+"/find", obj{"name": "beatrice galindo"}, "BAY", "!77089", "!2815550142", "!1951", "!Heron")
	if n := len(found["people"].([]any)); n != 2 {
		t.Fatal(found)
	}
	o.want("one word is no name", 400, "ann", biller, "POST", at+"/find", obj{"name": "Galindo", "born": "4/9/1951"})
	o.want("nearly", 200, "ann", biller, "POST", at+"/find", obj{"name": "Galindo Beatriz", "born": "4/9/1951"}, ana, "!NLM", `{"what":"name","good":false}`, `{"what":"born","good":true}`)
	o.want("a stranger with that birthday", 200, "ann", biller, "POST", at+"/find", obj{"name": "Beatrice Smith", "born": "4/9/1951"}, `"people":[]`)
	o.want("by the number on the letter", 200, "ann", biller, "POST", at+"/find", obj{"number": "xu6l00001"}, ana, `"number"`)
	o.want("by phone, and another name", 200, "ann", biller, "POST", at+"/find", obj{"phone": "281-555-0142", "name": "Ana Galindo"}, ana, `{"what":"name","good":false}`, `{"what":"phone","good":true}`)
	o.want("too little", 400, "ann", biller, "POST", at+"/find", obj{"name": "Galindo"})
	o.want("too little", 400, "ann", biller, "POST", at+"/find", obj{"born": "4/9/1951"})
	o.want("no day", 400, "ann", biller, "POST", at+"/find", obj{"name": "Beatrice Galindo", "born": "13/13/1951"})
	o.want("another agency's patients are not found", 200, "bo", ofBay, "POST", at+"/find", obj{"name": "beatrice galindo"}, ana, "!NLM")

	r := o.check(id, "BAY", ana, obj{"name": "Beatrice Galindo", "born": "4/9/1951"}, "")
	if m := r["may"].(obj); m["level"] != "nothing" || m["needs"] != "check" {
		t.Fatal(r)
	}
	o.want("two answers are not enough", 200, "ann", biller, "GET", at+"/told", nil, `"rides":[]`, `"owes_cents":0`, "!$", "!contact")
	r = o.check(id, "BAY", ana, obj{"zip": "77090"}, "")
	if m := r["may"].(obj); m["level"] != "nothing" {
		t.Fatal(r)
	}
	r = o.check(id, "BAY", ana, obj{"zip": "77089"}, "")
	if m := r["may"].(obj); m["level"] != "all" {
		t.Fatal(r)
	}
	if got, _, text := o.ask("ann", biller, "GET", at, nil); got != 200 || strings.Contains(text, "77089") || strings.Contains(text, "77090") || strings.Contains(text, "1951") {
		t.Error("the answers of the caller are kept:", text)
	}
	told := o.want("the bill", 200, "ann", biller, "GET", at+"/told", nil, "You owe $110.30 for this ride. It was due on December 26, 2026.", "waiting for Medicare Part B", "Heron Bay", `"owes_cents":11030`, "!XU6L")
	if n := len(told["rides"].([]any)); n != 2 {
		t.Error(n)
	}
	o.want("in Spanish", 200, "ann", biller, "GET", at+"/told?lang=es", nil, "Usted debe $110.30")

	// Somebody else is meant after all. What matched for the first says nothing about the second.
	r = o.check(id, "NLM", "p-nlm-galindo-beatrice", nil, "")
	if m := r["may"].(obj); m["level"] != "nothing" || strings.Contains(fmt.Sprint(r["call"].(obj)["facts"]), "good:true") {
		t.Error(r)
	}
	o.check(id, "BAY", ana, good, "")

	o.want("no reason", 400, "ann", biller, "POST", at+"/end", obj{"outcome": "done"})
	o.want("a promise", 200, "ann", biller, "POST", at+"/end", obj{"reasons": []string{"why"}, "note": "Explained", "outcome": "back", "back": obj{"on": "2026-12-31", "until": "11:00", "about": "The rest"}}, `"ended_at":"2026`)
	o.want("it has ended", 409, "ann", biller, "POST", at+"/end", obj{"reasons": []string{"why"}, "outcome": "done"})
	o.want("it has ended", 409, "ann", biller, "GET", at+"/told", nil)
	o.want("it has ended", 409, "ann", biller, "POST", at+"/check", obj{"agency_id": "BAY", "person": ana})
	o.want("it has ended", 409, "ann", biller, "POST", at+"/find", obj{"name": "beatrice galindo"})
	o.want("a note later", 200, "ann", biller, "POST", at+"/notes", obj{"text": "She found the card"}, "She found the card", "Explained")
	o.want("an empty note", 400, "ann", biller, "POST", at+"/notes", obj{"text": " "})
	if _, err := o.s.DB.Exec(t.Context(), "UPDATE calls.calls SET note = 'x' WHERE call_id = $1", id); err == nil {
		t.Error("a call that has ended can be changed in the database")
	}
	for _, q := range []string{"DELETE FROM calls.calls", "TRUNCATE calls.calls CASCADE", "UPDATE calls.notes SET text = 'x'", "DELETE FROM calls.backs"} {
		if _, err := o.s.DB.Exec(t.Context(), q); err == nil {
			t.Error(q, "works")
		}
	}

	// The promise: due by 11, it is 10 now.
	day := o.want("today", 200, "ann", biller, "GET", "/v1/today", nil, `"late":false`, "Mrs. Galindo", "7135550111")
	back := day["promises"].([]any)[0].(obj)["back_id"].(string)
	o.want("what waits", 200, "ann", biller, "GET", "/v1/agencies/BAY/waiting", nil, back)
	o.want("what waits elsewhere", 200, "ann", biller, "GET", "/v1/agencies/CFA/waiting", nil, "!"+back)
	o.wait(61 * time.Minute)
	o.want("late", 200, "ann", biller, "GET", "/v1/today", nil, `"late":true`)
	o.want("moved without a word", 400, "ann", biller, "POST", "/v1/promises/"+back, obj{"move": obj{"on": "2027-01-02"}})
	o.want("moved", 200, "ann", biller, "POST", "/v1/promises/"+back, obj{"why": "She asked for Saturday", "move": obj{"on": "2027-01-02", "until": "12:00"}})
	o.want("the call says so", 200, "ann", biller, "GET", at, nil, "from 2026-12-31 to 2027-01-02: She asked for Saturday")
	o.wait(48 * time.Hour)
	again := o.want("we call back", 200, "ann", biller, "POST", "/v1/calls", obj{"we_called": true, "back_id": back, "caller": obj{"kind": "patient", "name": "Mrs. Galindo", "phone": "7135550111"}}, ana)["call_id"].(string)
	o.want("they still have to say who they are", 200, "ann", biller, "GET", "/v1/calls/"+again+"/told", nil, `"needs":"check"`)
	o.want("a machine", 200, "ann", biller, "POST", "/v1/calls/"+again+"/end", obj{"outcome": "voicemail"})
	o.want("the promise stands", 200, "ann", biller, "GET", "/v1/today", nil, back, `"tries":1`)
	third := o.want("once more", 200, "ann", biller, "POST", "/v1/calls", obj{"we_called": true, "back_id": back, "caller": obj{"kind": "patient"}})["call_id"].(string)
	o.want("reached", 200, "ann", biller, "POST", "/v1/calls/"+third+"/end", obj{"outcome": "done", "reasons": []string{"why"}})
	o.want("kept", 200, "ann", biller, "GET", "/v1/today", nil, "!"+back)
	o.want("nobody does it twice", 409, "ann", biller, "POST", "/v1/calls", obj{"back_id": back, "caller": obj{"kind": "patient"}})
	o.want("settled twice", 409, "ann", biller, "POST", "/v1/promises/"+back, obj{"why": "x"})
	n := o.want("numbers", 200, "ann", biller, "GET", "/v1/numbers", nil)
	if n["promises_kept"] != 1.0 || n["promises_late"] != 0.0 || n["calls_in"] != 1.0 || n["calls_out"] != 2.0 {
		t.Error(n)
	}
	id = o.call("patient", nil)
	o.check(id, "BAY", ana, good, "")
	o.want("earlier calls are there", 200, "ann", biller, "GET", "/v1/calls/"+id+"/told", nil, "Explained")
}

func TestGuessingEnds(t *testing.T) {
	o := open(t)
	id := o.call("patient", nil)
	o.check(id, "BAY", ana, obj{"name": "Beatrice Galindo", "born": "4/9/1951"}, "")
	for i := range 3 {
		o.check(id, "BAY", ana, obj{"zip": fmt.Sprint(70000 + i)}, "")
	}
	r := o.check(id, "BAY", ana, good, "")
	if m := r["may"].(obj); m["level"] != "nothing" {
		t.Error("a fourth guess opens the bill:", r)
	}
	r = o.check(id, "NLM", "p-nlm-galindo-beatrice", obj{"name": "Beatrice Galindo", "born": "4/19/1951", "zip": "77301"}, "")
	if m := r["may"].(obj); m["level"] != "nothing" {
		t.Error("another name starts the guessing again:", r)
	}
	// Two wrong ones for the first name leave one for the second.
	id = o.call("patient", nil)
	o.check(id, "BAY", ana, obj{"zip": "1", "phone": "1"}, "")
	r = o.check(id, "NLM", "p-nlm-galindo-beatrice", obj{"name": "Beatrice Galindo", "born": "4/19/1951", "zip": "77301", "member": "T1"}, "")
	if m := r["may"].(obj); m["level"] != "nothing" {
		t.Error(r)
	}
	// All at once does not help either.
	id = o.call("patient", nil)
	r = o.check(id, "BAY", ana, obj{"name": "Beatrice Galindo", "born": "4/9/1951", "street": "1 A St", "zip": "1", "phone": "1", "member": "0B34"}, "")
	if m := r["may"].(obj); m["level"] != "nothing" || strings.Contains(fmt.Sprint(r), "member") {
		t.Error(r)
	}
}

func TestOneAgencyDoesNotSeeAnother(t *testing.T) {
	o := open(t)
	id := o.call("patient", nil)
	o.check(id, "CFA", harold, obj{"name": "Harold Lindqvist"}, "")
	for _, x := range []struct {
		method, at string
		in         any
	}{{"GET", "", nil}, {"GET", "/told", nil}, {"POST", "/find", obj{"name": "Beatrice Galindo"}}, {"POST", "/check", obj{"agency_id": "BAY", "person": ana}}, {"POST", "/end", obj{"outcome": "ended"}}, {"POST", "/notes", obj{"text": "x"}}} {
		o.want(x.at, 404, "bo", ofBay, x.method, "/v1/calls/"+id+x.at, x.in, "!Harold")
	}
	o.want("a promise", 200, "ann", biller, "POST", "/v1/calls/"+id+"/end", obj{"reasons": []string{"why"}, "outcome": "back", "back": obj{"on": "2027-01-04"}})
	back := o.want("mine", 200, "ann", biller, "GET", "/v1/today", nil, "Harold")["promises"].([]any)[0].(obj)["back_id"].(string)
	o.want("not theirs", 200, "bo", ofBay, "GET", "/v1/today", nil, "!Harold", `"promises":[]`)
	o.want("nor in the list", 200, "bo", ofBay, "GET", "/v1/calls", nil, "!Harold", `"calls":[]`)
	o.want("nor to move", 403, "bo", ofBay, "POST", "/v1/promises/"+back, obj{"why": "x"})
	o.want("nor to keep", 403, "bo", ofBay, "POST", "/v1/calls", obj{"back_id": back, "caller": obj{"kind": "patient"}})
	o.want("next week is not waiting", 200, "ann", biller, "GET", "/v1/agencies/CFA/waiting", nil, `"due":[]`)
	o.wait(4 * 24 * time.Hour)
	o.want("today it is", 200, "ann", biller, "GET", "/v1/agencies/CFA/waiting", nil, back)
}

func TestOtherCallers(t *testing.T) {
	o := open(t)
	for _, k := range []string{"lawyer", "officer", "other"} {
		id := o.call(k, obj{"firm": "X", "name": "Y"})
		o.want(k, 409, "ann", biller, "POST", "/v1/calls/"+id+"/find", obj{"name": "beatrice galindo"})
		r := o.check(id, "BAY", ana, good, "They have a letter")
		if m := r["may"].(obj); m["level"] != "nothing" {
			t.Error(k, r)
		}
		o.want(k, 200, "ann", biller, "GET", "/v1/calls/"+id+"/told", nil, `"rides":[]`)
	}
	id := o.call("family", obj{"name": "Ana", "relation": "daughter"})
	r := o.check(id, "BAY", ana, good, "")
	if m := r["may"].(obj); m["needs"] != "yes" || m["asks"] == "" {
		t.Error(r)
	}
	o.check(id, "BAY", ana, nil, "Mrs. Galindo said yes on the line")
	o.want("family", 200, "ann", biller, "GET", "/v1/calls/"+id+"/told", nil, "$110.30 is owed", "!Lakeshore", "!Heron", "!Basic life")
	id = o.call("insurer", obj{"name": "Dana", "firm": "Harbor Union"})
	o.check(id, "BAY", ana, good, "")
	o.want("an insurer that was never billed", 200, "ann", biller, "GET", "/v1/calls/"+id+"/told", nil, `"rides":[]`, `"not_theirs":2`, `"others":["Medicare Part B"]`, "!Lakeshore", "!LMF")
	id = o.call("insurer", obj{"name": "Dana", "firm": "Medicare"})
	o.check(id, "BAY", ana, good, "")
	o.want("insurer", 200, "ann", biller, "GET", "/v1/calls/"+id+"/told", nil, "Lakeshore", "LMF0000101", `"owes_cents":0`, "!You owe", "!is owed", "!Heron")
	id = o.call("patient", nil)
	r = o.check(id, "CFA", harold, obj{"name": "Harold Lindqvist", "born": "1/25/1938", "zip": "77484"}, "")
	if m := r["may"].(obj); m["level"] != "nothing" || !strings.Contains(m["tell"].(string), "manager") {
		t.Error("somebody calls in the name of a patient who died:", r)
	}
	id = o.call("estate", nil)
	o.check(id, "CFA", harold, obj{"name": "Harold Lindqvist", "born": "1/25/1938", "zip": "77484"}, "Letters of the court, paper 12")
	o.want("estate", 200, "ann", biller, "GET", "/v1/calls/"+id+"/told", nil, "We were told that the patient died.", "Nobody in the family")
	id = o.call("parent", obj{"name": "Rosa"})
	kid := o.want("find", 200, "ann", biller, "POST", "/v1/calls/"+id+"/find", obj{"phone": "8325550188"})["people"].([]any)[0].(obj)
	r = o.check(id, "BAY", kid["person"].(string), obj{"name": "Mia Renteria", "born": o.b.Day.AddDate(-9, 2, 0).Format("1/2/2006"), "zip": "77075"}, "")
	if m := r["may"].(obj); m["level"] != "all" {
		t.Error(r)
	}
}

func TestWhatThePatientWanted(t *testing.T) {
	o := open(t)
	trips := map[string]string{}
	p, _ := o.s.Person(t.Context(), "BAY", ana)
	trips["owes"], trips["waits"] = p.Trips[1].TripID, p.Trips[0].TripID
	var asked []obj
	away := false
	mind := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, key, _ := r.BasicAuth()
		if away || key != "k" || r.URL.Path != "/v1/agencies/BAY/may" || r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(500)
			return
		}
		var q obj
		json.NewDecoder(r.Body).Decode(&q) //nolint:errcheck // seen in what was asked
		asked = append(asked, q)
		switch {
		case q["to"] == "plan" && q["trip_id"] == trips["owes"]:
			fmt.Fprint(w, `{"go":"no","why":["The patient asked that Gulf is not told."],"use_address":"","send_along":[]}`)
		case q["to"] == "patient":
			fmt.Fprint(w, `{"go":"yes","why":["The patient wants to be reached there (R1)."],"use_address":"PO Box 7, Waco","send_along":[]}`)
		default:
			fmt.Fprint(w, `{"go":"yes","why":[],"use_address":"","send_along":[]}`)
		}
	}))
	t.Cleanup(mind.Close)
	o.s.Wishes = Privacy(mind.URL+"/", "k")
	id := o.call("insurer", obj{"name": "Dana", "firm": "Medicare"})
	o.check(id, "BAY", ana, good, "")
	told := o.want("an insurer that must not know", 200, "ann", biller, "GET", "/v1/calls/"+id+"/told", nil, `"left_out":1`, `"unasked":false`, "Gulf is not told", trips["waits"], "!"+trips["owes"])
	if n := len(told["rides"].([]any)); n != 1 {
		t.Error(n, "rides")
	}
	if q := asked[0]; len(asked) != 2 || q["to"] != "plan" || q["name"] != "Medicare" || q["purpose"] != "payment" || fmt.Sprint(q["patient"]) != "map[dob:1951-04-09 name:Beatrice Galindo]" {
		t.Error(asked)
	}
	id = o.call("patient", nil)
	o.check(id, "BAY", ana, good, "")
	said := o.want("where to write", 200, "ann", biller, "GET", "/v1/calls/"+id+"/told", nil, "Write to this address only: PO Box 7, Waco", `"left_out":0`, trips["owes"])
	if n := len(said["wishes"].([]any)); n != 2 {
		t.Error("each wish is told once:", said["wishes"])
	}
	away = true
	o.want("privacy is away", 200, "ann", biller, "GET", "/v1/calls/"+id+"/told", nil, `"unasked":true`, trips["owes"])
	for kind, want := range map[string]string{"parent": "patient", "holder": "patient", "estate": "patient", "family": "family", "provider": "provider", "agency": "other"} {
		if q := desk.Before(desk.Caller{Kind: kind}, p, "T"); q.To != want || q.TripID != "T" {
			t.Errorf("%s: %+v", kind, q)
		}
	}
	if Privacy("", "k") != nil || Privacy("x", "") != nil {
		t.Error("a part that is not connected is asked")
	}
}

func TestInsurerByPhone(t *testing.T) {
	o := open(t)
	all := o.want("insurers", 200, "ann", biller, "GET", "/v1/insurers", nil, "Gulf Prairie Health")["insurers"].([]any)
	var gulf obj
	for _, x := range all {
		if x.(obj)["payer_key"] == "T0004" {
			gulf = x.(obj)
		}
	}
	if gulf["claims"] != 6.0 || gulf["asked"] != 0.0 {
		t.Fatal(gulf)
	}
	mine := o.want("only of my agency", 200, "bo", ofBay, "GET", "/v1/insurers/T0004", nil, "!CFA", "!NLM", "!000000023")
	if len(mine["claims"].([]any)) != 2 || len(mine["us"].([]any)) != 1 {
		t.Error(mine)
	}
	o.want("no such insurer", 404, "ann", biller, "GET", "/v1/insurers/T9", nil)
	o.want("how to reach them", 200, "ann", biller, "POST", "/v1/insurers/T0004", obj{"version": 0, "reach": obj{"phone": "800 555 0104", "tips": "Press 2", "most_claims": 3}})
	o.want("two at once", 409, "bo", biller, "POST", "/v1/insurers/T0004", obj{"version": 0, "reach": obj{"tips": "Press 3"}})
	o.want("an odd number", 400, "bo", biller, "POST", "/v1/insurers/T0004", obj{"version": 1, "reach": obj{"phone": "12"}})
	sheet := o.want("the sheet", 200, "ann", biller, "GET", "/v1/insurers/T0004", nil, "8005550104", "Press 2", "9000000015")
	claims := sheet["claims"].([]any)
	of := func(i int) obj { return claims[i].(obj) }
	id := o.want("the call", 200, "ann", biller, "POST", "/v1/insurers/T0004/calls", obj{})["call_id"].(string)
	o.want("on the phone", 200, "ann", biller, "GET", "/v1/insurers", nil, `"on_the_phone":["ann"]`)
	say := func(what string, code int, i int, more obj) {
		t.Helper()
		in := obj{"agency_id": of(i)["agency_id"], "claim_id": of(i)["claim_id"]}
		for k, v := range more {
			in[k] = v
		}
		o.want(what, code, "ann", biller, "POST", "/v1/calls/"+id+"/answers", in)
	}
	say("no proof", 400, 0, obj{"result": "paid", "on": "2026-12-20"})
	say("paid", 200, 0, obj{"result": "paid", "on": "2026-12-20", "check": "EFT 1", "cents": 61244})
	say("denied", 200, 1, obj{"result": "denied", "on": "2026-12-01", "text": "No approval"})
	say("working", 200, 2, obj{"result": "working", "on": "2027-01-10"})
	say("another claim", 409, 3, obj{"result": "missing", "claim_id": "LMF9"})
	medicare := o.want("medicare", 200, "ann", biller, "GET", "/v1/insurers/T0001", nil)["claims"].([]any)[0].(obj)
	say("another insurer's claim", 409, 3, obj{"result": "missing", "claim_id": medicare["claim_id"], "agency_id": medicare["agency_id"]})
	o.want("an agency that is not mine", 403, "bo", may{"NLM": {"bills.look", "bills.work"}}, "POST", "/v1/calls/"+id+"/answers", obj{"agency_id": "BAY", "claim_id": "x", "result": "missing"})
	o.want("nothing to do before the call ends", 200, "ann", biller, "GET", "/v1/today", nil, `"answers":[]`)
	o.want("not the way to end it", 409, "ann", biller, "POST", "/v1/calls/"+id+"/end", obj{"outcome": "done", "reasons": []string{"claim"}})
	o.want("nobody spoke, and yet answers", 409, "ann", biller, "POST", "/v1/calls/"+id+"/finish", obj{"reached": false})
	o.want("who was it", 400, "ann", biller, "POST", "/v1/calls/"+id+"/finish", obj{"reached": true, "talk": obj{"reference": "1"}})
	o.want("the end", 200, "ann", biller, "POST", "/v1/calls/"+id+"/finish", obj{"reached": true, "talk": obj{"rep": "Dana R.", "reference": "77", "hold_minutes": 21}}, "Dana R.")
	say("too late", 409, 3, obj{"result": "missing"})

	day := o.want("what comes next", 200, "ann", biller, "GET", "/v1/today", nil, "Dana R. of Gulf Prairie Health (800-555-0104) told ann by phone that claim "+of(0)["claim_id"].(string)+" was paid on December 20, 2026 with $612.44, check or transfer EFT 1.", "Find this payment", "appeal it", `"phone_denial":{"on":"2026-12-31","spoke_with":"Dana R.","reason":"No approval"}`)
	if n := len(day["answers"].([]any)); n != 2 {
		t.Error("two answers mean work, the third only waits:", n)
	}
	left := o.want("asked already", 200, "ann", biller, "GET", "/v1/insurers/T0004", nil, `"again_on":"2027-01-13"`)
	if len(left["claims"].([]any)) != 3 || len(left["asked"].([]any)) != 3 {
		t.Error("claims that were asked about come up again:", len(left["claims"].([]any)), len(left["asked"].([]any)))
	}
	got := o.want("for the billing program", 200, "program", nil, "GET", "/v1/agencies/"+of(1)["agency_id"].(string)+"/answers", nil)["answers"].([]any)
	if len(got) == 0 {
		t.Error("programs get nothing")
	}
	last := got[len(got)-1].(obj)["seq"].(float64)
	o.want("after the last", 200, "program", nil, "GET", fmt.Sprintf("/v1/agencies/%s/answers?after=%.0f", of(1)["agency_id"], last), nil, `"answers":[]`)

	// The payment comes in. Its work goes away by itself.
	o.b.Done[of(0)["claim_id"].(string)] = true
	day = o.want("answered by now", 200, "ann", biller, "GET", "/v1/today", nil, "!Find this payment", "appeal it")
	seq := day["answers"].([]any)[0].(obj)["seq"].(float64)
	o.want("done", 200, "ann", biller, "POST", fmt.Sprintf("/v1/answers/%.0f/done", seq), obj{"note": "Appeal is in the mail"})
	o.want("done twice", 409, "ann", biller, "POST", fmt.Sprintf("/v1/answers/%.0f/done", seq), obj{})
	o.want("nothing left", 200, "ann", biller, "GET", "/v1/today", nil, `"answers":[]`)
	if _, err := o.s.DB.Exec(t.Context(), "UPDATE calls.said SET doc = '{}'"); err == nil {
		t.Error("an answer can be changed in the database")
	}
	if _, err := o.s.DB.Exec(t.Context(), "UPDATE calls.said SET doc = '{}', done_at = now() WHERE done_at IS NULL"); err == nil {
		t.Error("an answer can be changed while its work is marked as done")
	}

	// Another call: the new answer takes the place of the old one, and its work.
	id = o.want("the call", 200, "ann", biller, "POST", "/v1/insurers/T0004/calls", obj{})["call_id"].(string)
	say("missing", 200, 3, obj{"result": "missing"})
	o.want("the end", 200, "ann", biller, "POST", "/v1/calls/"+id+"/finish", obj{"reached": true, "talk": obj{"rep": "Ed", "no_reference": true}})
	o.want("send it again", 200, "ann", biller, "GET", "/v1/today", nil, "Send the claim again")
	id = o.want("the call", 200, "ann", biller, "POST", "/v1/insurers/T0004/calls", obj{})["call_id"].(string)
	say("found after all", 200, 3, obj{"result": "working", "on": "2027-02-20"})
	o.want("the end", 200, "ann", biller, "POST", "/v1/calls/"+id+"/finish", obj{"reached": true, "talk": obj{"rep": "Flo", "no_reference": true}})
	o.want("nothing to send", 200, "ann", biller, "GET", "/v1/today", nil, `"answers":[]`)

	// On the day that they named, plus three, it is time to ask again.
	o.wait(12 * 24 * time.Hour)
	o.want("January 12", 200, "ann", biller, "GET", "/v1/insurers/T0004", nil, `"again_on":"2027-01-13"`)
	before := len(o.want("January 12", 200, "ann", biller, "GET", "/v1/insurers/T0004", nil)["claims"].([]any))
	o.wait(24 * time.Hour)
	if after := len(o.want("January 13", 200, "ann", biller, "GET", "/v1/insurers/T0004", nil)["claims"].([]any)); after != before+1 {
		t.Error(before, after)
	}
	id = o.want("nobody answers", 200, "ann", biller, "POST", "/v1/insurers/T0004/calls", obj{})["call_id"].(string)
	o.want("I gave up", 200, "ann", biller, "POST", "/v1/calls/"+id+"/finish", obj{"reached": false, "talk": obj{"hold_minutes": 39}}, `"outcome":"nobody"`)
	o.want("usual hold", 200, "ann", biller, "GET", "/v1/insurers", nil, `"hold_minutes":15`, `"calls":4`)
	// Work that nobody has done keeps the claim off the list, however long it takes.
	id = o.want("the call", 200, "ann", biller, "POST", "/v1/insurers/T0004/calls", obj{})["call_id"].(string)
	say("denied", 200, 4, obj{"result": "denied", "on": "2027-01-02", "text": "No"})
	o.want("the end", 200, "ann", biller, "POST", "/v1/calls/"+id+"/finish", obj{"reached": true, "talk": obj{"rep": "Gil", "no_reference": true}})
	was := len(o.want("the list", 200, "ann", biller, "GET", "/v1/insurers/T0004", nil)["asked"].([]any))
	o.wait(35 * 24 * time.Hour)
	if is := o.want("the list", 200, "ann", biller, "GET", "/v1/insurers/T0004", nil, of(4)["claim_id"].(string))["asked"].([]any); len(is) == 0 || was == 0 || !strings.Contains(fmt.Sprint(is), of(4)["claim_id"].(string)) {
		t.Error("a claim with open work is phoned about again")
	}
	o.wait(-35 * 24 * time.Hour)
	n := o.want("numbers", 200, "ann", biller, "GET", "/v1/numbers", nil)
	if n["claims_answered"] != 6.0 || n["hold_minutes"] != 60.0 {
		t.Error(n)
	}
}

func TestManyAtOnce(t *testing.T) {
	o := open(t)
	var wg sync.WaitGroup
	ids := make([]string, 20)
	for i := range ids {
		wg.Go(func() {
			_, c, _ := o.ask("ann", biller, "POST", "/v1/calls", obj{"caller": obj{"kind": "patient"}})
			ids[i], _ = c["call_id"].(string)
			for range 3 {
				o.ask("ann", biller, "POST", "/v1/calls/"+ids[i]+"/check", obj{"agency_id": "BAY", "person": ana, "said": good})
			}
		})
	}
	wg.Wait()
	id := o.call("patient", nil)
	for i := range 24 { // two dozen guesses in one moment are still guesses
		wg.Go(func() {
			o.ask("ann", biller, "POST", "/v1/calls/"+id+"/check", obj{"agency_id": "BAY", "person": ana, "said": obj{"zip": fmt.Sprint(60000 + i)}})
		})
	}
	wg.Wait()
	if n := o.want("three of them count", 200, "ann", biller, "GET", "/v1/calls/"+id, nil)["facts"].([]any); len(n) != 3 {
		t.Error(len(n), "wrong answers were written down")
	}
	ends := make([]int, 8)
	for i := range ends { // eight people end the same call
		wg.Go(func() {
			ends[i], _, _ = o.ask("ann", biller, "POST", "/v1/calls/"+ids[0]+"/end", obj{"outcome": "back", "reasons": []string{"why"}, "back": obj{"on": "2026-12-31", "phone": "7135550111"}})
		})
	}
	wg.Wait()
	ok := 0
	for _, c := range ends {
		if c == 200 {
			ok++
		} else if c != 409 {
			t.Error("the others are not told that the call has ended:", c)
		}
	}
	if n := len(o.want("one promise", 200, "ann", biller, "GET", "/v1/today", nil)["promises"].([]any)); ok != 1 || n != 1 {
		t.Error("one call ended", ok, "times, with", n, "promises")
	}
	if n := o.want("facts once", 200, "ann", biller, "GET", "/v1/calls/"+ids[1], nil)["facts"].([]any); len(n) != 3 {
		t.Error(n)
	}
	l := o.want("the list", 200, "ann", biller, "GET", "/v1/calls?kind=patient&from=2026-12-31&to=2026-12-31", nil)
	if len(l["calls"].([]any)) != 21 {
		t.Error(len(l["calls"].([]any)))
	}
	o.want("no calls yesterday", 200, "ann", biller, "GET", "/v1/calls?to=2026-12-30", nil, `"calls":[]`)
	o.want("an odd day", 400, "ann", biller, "GET", "/v1/calls?to=soon", nil)
	o.want("odd days", 400, "ann", biller, "GET", "/v1/numbers?days=0", nil)
}

func TestAPageOfCalls(t *testing.T) {
	o := open(t)
	for i := range 205 {
		o.wait(time.Second)
		if _, err := o.s.Start(t.Context(), "ann", i%2 == 0, desk.Caller{Kind: "patient"}, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	seen, before := map[string]bool{}, ""
	for range 3 {
		p := o.want("a page", 200, "ann", biller, "GET", "/v1/calls?before="+before, nil)
		for _, c := range p["calls"].([]any) {
			before = c.(obj)["call_id"].(string)
			seen[before] = true
		}
	}
	if len(seen) != 205 {
		t.Error(len(seen))
	}
}

func TestDemo(t *testing.T) {
	o := open(t)
	if err := fake.Demo(t.Context(), o.s); err != nil {
		t.Fatal(err)
	}
	if err := fake.Demo(t.Context(), o.s); err == nil {
		t.Error("the demo writes over calls that are there")
	}
	o.want("today", 200, "ann", biller, "GET", "/v1/today", nil, "Ana Galindo", "Find this payment")
}

func TestAlone(t *testing.T) { // without the sign-in, a name has to be typed
	o := open(t)
	t.Setenv("LM_ACCESS_KEYS", "")
	o.h = (&Server{Store: o.s, Door: door.FromEnv("calls", "LM_CALLS_KEY")}).Handler()
	o.want("no name", 400, "", nil, "POST", "/v1/calls", obj{"caller": obj{"kind": "patient"}}, "Write your name")
	o.want("a name", 200, "", nil, "POST", "/v1/calls", obj{"by": "Ann", "caller": obj{"kind": "patient"}}, `"by":"Ann"`)
}

type watched struct {
	*fake.Books
	since []time.Time
	fail  bool
	quiet bool // changes nothing newer than since
}

func (w *watched) Changed(ctx context.Context, a string, since time.Time, f func([]books.Entry) error) (time.Time, error) {
	if a != "BAY" {
		return since, nil
	}
	w.since = append(w.since, since)
	if w.fail {
		return since, errors.New("away")
	}
	if w.quiet && !since.IsZero() {
		return since, nil
	}
	return w.Books.Changed(ctx, a, since, f)
}

func TestWhatIsReadAgain(t *testing.T) {
	o := open(t)
	w := &watched{Books: o.b}
	o.s.Books = w
	refresh := func() error { return o.s.Refresh(t.Context()) }
	if err := refresh(); err != nil || w.since[0].IsZero() {
		t.Fatal("only what changed since the first time:", err, w.since)
	}
	w.fail = true
	if refresh() == nil {
		t.Error("nobody hears that the books are away")
	}
	w.fail = false
	refresh() //nolint:errcheck // seen below
	if !w.since[2].Equal(w.since[1]) {
		t.Error("what was missed is not asked for again:", w.since)
	}
	o.wait(25 * time.Hour)
	if err := refresh(); err != nil || !w.since[3].IsZero() {
		t.Error("once a day everything is read:", err, w.since)
	}
	// Trips that come in with an old date are no change, but the books have more than the list then.
	w.quiet = true
	came := w.People[0]
	came.Key, came.First, came.Last, came.Trips = "p-bay-import", "Ivy", "Importson", []books.Trip{{TripID: "OLD-1", Day: "2025-01-02"}}
	w.People = append(w.People, came)
	n := len(w.since)
	if err := refresh(); err != nil || len(w.since) != n+1 {
		t.Error("a list that was just made is not made again:", err, w.since[n:])
	}
	o.wait(11 * time.Minute)
	if err := refresh(); err != nil || len(w.since) != n+3 || !w.since[n+2].IsZero() {
		t.Error("trips with an old date are missed:", err, w.since[n:])
	}
	o.wait(11 * time.Minute)
	if err := refresh(); err != nil || len(w.since) != n+4 {
		t.Error("everything is read again without a reason:", err, w.since[n:])
	}
	w.quiet = false
	found := o.call("patient", nil)
	o.want("somebody who came in", 200, "ann", biller, "POST", "/v1/calls/"+found+"/find", obj{"name": "Ivy Importson"}, "p-bay-import")
	// A name that was put right is found under the new one, and no longer under the old one.
	for i := range w.People {
		if w.People[i].Key == ana {
			w.People[i].Last = "Galindez"
		}
	}
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	id := o.call("patient", nil)
	o.want("the new name", 200, "ann", biller, "POST", "/v1/calls/"+id+"/find", obj{"name": "Beatrice Galindez"}, ana)
	o.want("the old name", 200, "ann", biller, "POST", "/v1/calls/"+id+"/find", obj{"name": "Beatrice Galindo", "born": "4/19/1951"}, "!"+ana)
}
