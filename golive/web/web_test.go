package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/golive/door"
	"loadedmile/golive/pass"
	"loadedmile/golive/store"
)

const program = "made-up-program-key-0123456789"

type obj = map[string]any
type may = map[string][]string

var (
	boss    = may{"*": {manage, look}}
	auditor = may{"*": {look}}
)

type office struct {
	*testing.T
	s   *store.Store
	h   http.Handler
	key ed25519.PrivateKey
	mu  sync.Mutex
	now time.Time

	root  string
	shelf *store.Shelf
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
	o := &office{T: t, now: time.Date(2027, 3, 1, 18, 0, 0, 0, time.UTC)}
	for i := range 3 { // the tables are made again without harm
		s, err := store.Open(ctx, dsn, "")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := s.DB.Exec(ctx, "DROP SCHEMA golive CASCADE"); err != nil {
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
	pub, key, _ := ed25519.GenerateKey(nil)
	o.key = key
	file := filepath.Join(t.TempDir(), "public.txt")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_GOLIVE_KEY", program)
	o.root = t.TempDir()
	if err := os.CopyFS(o.root, os.DirFS("../testdata/parts")); err != nil {
		t.Fatal(err)
	}
	o.shelf = &store.Shelf{Root: o.root, Store: o.s}
	if err := o.shelf.Read(ctx); err != nil {
		t.Fatal(err)
	}
	o.h = (&Server{Store: o.s, Door: door.FromEnv("golive", "LM_GOLIVE_KEY"), Book: o.shelf.Last, Again: o.shelf.Read}).Handler()
	return o
}

func (o *office) wait(d time.Duration) { o.mu.Lock(); o.now = o.now.Add(d); o.mu.Unlock() }

func (o *office) ask(who string, m may, method, at string, in any, change ...func(*http.Request)) (int, map[string]any, string) {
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
	r.Host = "127.0.0.1:8420"
	r.Header.Set("Content-Type", "application/json")
	if who == "program" {
		r.SetBasicAuth("rounds", program)
	} else if m != nil {
		r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "golive", UserID: who, Name: who, May: m, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "K1", o.key))
	}
	for _, f := range change {
		f(r)
	}
	w := httptest.NewRecorder()
	o.h.ServeHTTP(w, r)
	out := map[string]any{}
	json.Unmarshal(w.Body.Bytes(), &out) //nolint:errcheck // pages are not JSON
	return w.Code, out, w.Body.String()
}

func (o *office) want(what string, code int, who string, m may, method, at string, in any, words ...string) map[string]any {
	o.Helper()
	got, out, text := o.ask(who, m, method, at, in)
	if got != code {
		o.Errorf("%s: got %d, want %d: %.300s", what, got, code, text)
	}
	for _, w := range words {
		if !strings.Contains(text, w) {
			o.Errorf("%s: %q is not in %.500s", what, w, text)
		}
	}
	return out
}

// item gives a point as the screen sees it.
func (o *office) item(id string) map[string]any {
	o.Helper()
	for _, x := range o.want("the view", 200, "Boss", boss, "GET", "/v1/view", nil)["view"].(obj)["items"].([]any) {
		if x := x.(obj); x["id"] == id {
			return x
		}
	}
	o.Fatalf("%s is not on the list", id)
	return nil
}

// find gives the id of the point whose text begins so.
func (o *office) find(text string) string {
	o.Helper()
	for _, x := range o.want("the view", 200, "Boss", boss, "GET", "/v1/view", nil)["view"].(obj)["items"].([]any) {
		if x := x.(obj); strings.HasPrefix(x["text"].(string), text) {
			return x["id"].(string)
		}
	}
	o.Fatalf("no point begins with %q", text)
	return ""
}

func (o *office) write(what string, code int, verb, id string, note obj, words ...string) map[string]any {
	o.Helper()
	in := obj{"points": []obj{{"id": id, "last": o.item(id)["last"]}}}
	for k, v := range note {
		in[k] = v
	}
	return o.want(what, code, "Boss", boss, "POST", "/v1/write/"+verb, in, words...)
}

func (o *office) state(what, id, state string) {
	o.Helper()
	if s := o.item(id)["state"]; s != state {
		o.Errorf("%s: %s is %v, not %s", what, id, s, state)
	}
}

// reword changes a file and reads all of them again.
func (o *office) reword(part, from, to string) {
	o.Helper()
	f := filepath.Join(o.root, part, "README.md")
	b, err := os.ReadFile(f)
	if err != nil || !strings.Contains(string(b), from) {
		o.Fatalf("%s does not say %q: %v", part, from, err)
	}
	if err := os.WriteFile(f, []byte(strings.Replace(string(b), from, to, 1)), 0o600); err != nil {
		o.Fatal(err)
	}
	o.want("read again", 200, "Boss", boss, "POST", "/v1/again", obj{}, `"read":true`)
}

var answer = obj{"name": "Lee", "text": "It is so.", "proof": "Mail of March 1", "right": true}

func TestWhoMayDoWhat(t *testing.T) {
	o := open(t)
	reads := []string{"/v1/me", "/v1/view", "/v1/todo", "/v1/sheet/lawyer", "/v1/points/alpha-U01"}
	writes := map[string]obj{"/v1/write/accepted": {"points": []obj{{"id": "alpha-U01", "last": 0}}, "text": "x"}, "/v1/points": {"text": "x", "who": "lawyer", "must": true}, "/v1/roles/lawyer": {"name": "Lee"}, "/v1/again": {}}
	for name, m := range map[string]may{"nobody": nil, "a biller of everything": {"*": {"bills.look", "bills.work", "trips.look", "mail.look"}}, "a manager of one agency": {"BAY": {manage, look}}, "an auditor of one agency": {"BAY": {look}}} {
		code := 403
		if m == nil {
			code = 401
		}
		for _, at := range reads {
			o.want(name+" "+at, code, "x", m, "GET", at, nil)
		}
		for at, in := range writes {
			o.want(name+" "+at, code, "x", m, "POST", at, in)
		}
	}
	for _, at := range reads {
		o.want("an auditor reads "+at, 200, "Aud", auditor, "GET", at, nil)
	}
	for at, in := range writes {
		o.want("an auditor writes "+at, 403, "Aud", auditor, "POST", at, in)
		o.want("a program writes "+at, 403, "program", nil, "POST", at, in)
	}
	o.want("the boss writes", 200, "Boss", boss, "POST", "/v1/write/accepted", obj{"by": "Somebody Else", "points": []obj{{"id": "alpha-U01", "last": 0}}, "text": "x"}, `"by":"Boss"`)
	o.want("a program counts", 200, "program", nil, "GET", "/v1/todo", nil, `"ready":false`, `"must_open":6`, `"to_do":[{"text":"Ask: Health care lawyer, 1 question."`)
	for _, at := range []string{"/v1/me", "/v1/view", "/v1/sheet/lawyer", "/v1/points/alpha-U01"} {
		o.want("a program reads "+at, 403, "program", nil, "GET", at, nil)
	}
	for what, f := range map[string]func(*http.Request){"another host name": func(r *http.Request) { r.Host = "evil.example" }, "another web site": func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, "a form": func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }} {
		if code, _, _ := o.ask("Boss", boss, "POST", "/v1/points", writes["/v1/points"], f); code != 403 && code != 415 {
			t.Errorf("%s: %d", what, code)
		}
	}
	for _, at := range []string{"/", "/app.js", "/style.css", "/healthz"} {
		if code, _, _ := o.ask("Boss", boss, "GET", at, nil); code != 200 {
			t.Error(at, code)
		}
	}
}

func TestOnePoint(t *testing.T) {
	o := open(t)
	id := "alpha-U01"
	o.state("at first", id, "open")
	o.write("without a name", 400, "asked", id, obj{}, `"code":"name"`)
	o.write("asked", 200, "asked", id, obj{"name": "Lee", "again_on": "2027-03-10"}, `"on":"2027-03-01"`)
	o.state("then", id, "asked")
	o.wait(9 * 24 * time.Hour)
	o.want("on that day", 200, "program", nil, "GET", "/v1/todo", nil, `Ask again: Texas Medicaid, about 1 question.`)
	o.write("no proof", 400, "settled", id, obj{"name": "Lee", "text": "x", "right": true}, `"code":"proof"`)
	wrong := obj{"name": "Lee", "text": "Otherwise.", "proof": "Mail", "right": false}
	o.write("answered", 200, "settled", id, wrong)
	o.state("and wrong", id, "change")
	o.write("changed", 200, "fixed", id, obj{"text": "Done."})
	o.state("and changed", id, "settled")
	if a := o.item(id); a["answer"].(obj)["text"] != "Otherwise." || a["fixed"].(obj)["text"] != "Done." {
		t.Error(a)
	}
	o.write("nothing to keep", 409, "kept", id, nil, `"not_now"`)
	o.want("somebody was quicker", 409, "Boss", boss, "POST", "/v1/write/opened", obj{"points": []obj{{"id": id, "last": 0}}, "text": "x"}, `"changed"`)
	o.write("open again", 200, "opened", id, obj{"text": "A new handbook."})
	o.state("again", id, "open")
	o.want("no such point", 404, "Boss", boss, "POST", "/v1/write/accepted", obj{"points": []obj{{"id": "x"}}, "text": "x"})
	o.want("no such verb", 404, "Boss", boss, "POST", "/v1/write/burned", obj{"points": []obj{{"id": id}}})
	o.want("no point", 400, "Boss", boss, "POST", "/v1/write/accepted", obj{"text": "x"})
	o.want("an unknown field", 400, "Boss", boss, "POST", "/v1/write/accepted", obj{"txt": "x"}, "bad_json")
	o.want("a zero byte", 400, "Boss", boss, "POST", "/v1/points", obj{"text": "a\x00b", "who": "lawyer", "must": true}, "bad_value")
	past := o.want("the past", 200, "Aud", auditor, "GET", "/v1/points/"+id, nil, "A new handbook.")
	if n := past["notes"].([]any); len(n) != 4 || n[0].(obj)["what"] != "opened" || len(past["words"].([]any)) != 1 {
		t.Error(past)
	}
	o.want("no past", 404, "Aud", auditor, "GET", "/v1/points/none", nil)
}

func TestSeveral(t *testing.T) {
	o := open(t)
	a, b := obj{"id": "alpha-U01", "last": 0}, obj{"id": "alpha-U02", "last": 0}
	o.want("one of them twice", 409, "Boss", boss, "POST", "/v1/write/asked", obj{"points": []obj{a, a}, "name": "Lee"})
	o.want("one is unknown", 404, "Boss", boss, "POST", "/v1/write/asked", obj{"points": []obj{a, {"id": "x"}}, "name": "Lee"})
	o.state("all or none", "alpha-U01", "open")
	o.want("both", 200, "Boss", boss, "POST", "/v1/write/asked", obj{"points": []obj{a, b}, "name": "Lee"})
	o.state("one", "alpha-U01", "asked")
	o.state("two", "alpha-U02", "asked")
}

func TestWordsChange(t *testing.T) {
	o := open(t)
	miles, law, sent, kept := o.find("How far `charted`"), o.find("**It is not legal"), o.find("Letters are not"), o.find("Everything is kept")
	for _, id := range []string{miles, law, sent, "alpha-U02"} {
		o.write("settled", 200, "settled", id, answer)
	}
	o.reword("alpha", "It is a second line.", "It may be 2.")
	o.state("the end changed", miles, "changed")
	o.want("it comes back", 200, "program", nil, "GET", "/v1/todo", nil, "Read again: 1 answer of Certified ambulance coder.")
	o.write("the answer still holds", 200, "kept", miles, nil)
	o.state("kept", miles, "settled")
	o.reword("alpha", "Sends them.", "Leaves them out.")
	o.state("what is done until then changed", "alpha-U02", "changed")

	// Its first words are new, so its own name would be a new one. It is plainly the same.
	o.reword("beta", "- **It is not legal advice.** A lawyer should read [the rule]", "- Please note: a lawyer should read [the rule]")
	o.state("the beginning changed", law, "changed")
	if p := o.want("its past", 200, "Boss", boss, "GET", "/v1/points/"+law, nil); len(p["words"].([]any)) != 2 {
		t.Error(p)
	}
	o.want("nothing moves", 200, "Boss", boss, "POST", "/v1/again", obj{})
	o.state("and it stays so", law, "changed")
	o.reword("beta", "- Please note: a lawyer should read [the rule]", "- Please note: a good lawyer should read [the rule]")
	o.state("also after the next change", law, "changed")

	o.reword("beta", "- Letters are not sent yet. `gamma` could take them.\n", "- Whether crews like the color is not known.\n")
	o.state("what is gone", sent, "gone")
	if o.find("Whether crews like") == sent {
		t.Error("something else took over the answers of an old point")
	}
	o.write("nothing to do about it", 409, "accepted", sent, obj{"text": "x"})
	o.reword("beta", "- Whether crews like the color is not known.\n", "- Letters are not sent yet. `gamma` could take them.\n")
	o.state("it came back, with its answer", sent, "settled")

	// Something alike that stands beside a point is a new one, and so is something that another part says now.
	o.reword("beta", "`gamma` could take them.\n", "`gamma` could take them.\n- Letters are not sent by `gamma` yet, and it could take them.\n")
	o.state("the old one stays", sent, "settled")
	if x := o.item(o.find("Letters are not sent by")); x["id"] == sent || x["state"] != "open" {
		t.Error(x)
	}
	o.write("settled", 200, "settled", kept, answer)
	if err := os.WriteFile(filepath.Join(o.root, "quiet", "README.md"), []byte("# Quiet\n\n## Limits\n\n- Everything here is kept forever.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	o.reword("gamma", "- Everything is kept forever.\n- Everything is kept forever.\n", "")
	o.state("not said there any more", kept, "gone")
	o.state("said by another", o.find("Everything here is"), "open")
	if id := o.find("Everything here is"); !strings.HasPrefix(id, "quiet-") {
		t.Error("it goes by the name of another part:", id)
	}

	// A folder that is away for a moment takes nothing off the list.
	n := len(o.want("the view", 200, "Boss", boss, "GET", "/v1/view", nil)["view"].(obj)["items"].([]any))
	if err := os.Rename(o.root, o.root+"-away"); err != nil {
		t.Fatal(err)
	}
	o.want("nothing there", 503, "Boss", boss, "POST", "/v1/again", obj{}, "nothing_read")
	if m := len(o.want("the view", 200, "Boss", boss, "GET", "/v1/view", nil)["view"].(obj)["items"].([]any)); m != n {
		t.Errorf("%d points instead of %d", m, n)
	}
	o.state("as before", miles, "settled")
	os.Rename(o.root+"-away", o.root) //nolint:errcheck // for the cleaning up
}

func TestOurOwn(t *testing.T) {
	o := open(t)
	o.want("no role", 400, "Boss", boss, "POST", "/v1/points", obj{"text": "x", "who": "x", "must": true}, `"who"`)
	o.want("no text", 400, "Boss", boss, "POST", "/v1/points", obj{"text": " ", "who": "lawyer", "must": true}, `"text"`)
	id := o.want("ours", 200, "Boss", boss, "POST", "/v1/points", obj{"text": "May we  keep it?", "until": "We do.", "who": "lawyer", "must": true})["id"].(string)
	if x := o.item(id); x["own"] != true || x["text"] != "May we keep it?" || x["must"] != true {
		t.Error(x)
	}
	o.want("read again", 200, "Boss", boss, "POST", "/v1/again", obj{})
	o.state("it is not swept away", id, "open")
	o.want("whom we ask", 200, "Boss", boss, "POST", "/v1/roles/lawyer", obj{"name": "Kim Stone", "reach": "555-0100"})
	o.want("nobody", 404, "Boss", boss, "POST", "/v1/roles/king", obj{"name": "Kim"})
	s := o.want("the sheet", 200, "Aud", auditor, "GET", "/v1/sheet/lawyer", nil, "For Kim Stone", "May we keep it?", "Our own questions")
	if g := s["groups"].([]any); len(g) != 2 {
		t.Error(g)
	}
	o.want("no sheet", 404, "Aud", auditor, "GET", "/v1/sheet/king", nil)
	if a, b := o.want("must", 200, "Aud", auditor, "GET", "/v1/sheet/owner", nil)["groups"], o.want("all", 200, "Aud", auditor, "GET", "/v1/sheet/owner?all=1", nil)["groups"]; len(a.([]any)) != 1 || len(b.([]any)) != 2 {
		t.Error(a, b)
	}
}

// Two people at once: one is told.
func TestAtOnce(t *testing.T) {
	o := open(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for range 12 {
		wg.Go(func() {
			c, _, _ := o.ask("Boss", boss, "POST", "/v1/write/settled", obj{"points": []obj{{"id": "alpha-U01", "last": 0}}, "name": "Lee", "text": "x", "proof": "x", "right": true})
			mu.Lock()
			codes[c]++
			mu.Unlock()
		})
		wg.Go(func() { o.ask("Boss", boss, "POST", "/v1/again", obj{}) })
	}
	wg.Wait()
	if codes[200] != 1 || codes[409] != 11 {
		t.Error(codes)
	}
}

func TestNothingIsChanged(t *testing.T) {
	o := open(t)
	o.write("one", 200, "accepted", "alpha-U01", obj{"text": "x"})
	for _, table := range []string{"seen", "events"} {
		for _, q := range []string{"DELETE FROM golive." + table, "UPDATE golive." + table + " SET id = 'x'", "TRUNCATE golive." + table} {
			if _, err := o.s.DB.Exec(context.Background(), q); err == nil || !strings.Contains(err.Error(), "only added to") {
				t.Errorf("%s: %v", q, err)
			}
		}
	}
}
