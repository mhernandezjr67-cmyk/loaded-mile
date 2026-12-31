package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"loadedmile/clients/internal/books"
	"loadedmile/clients/internal/pass"
	"loadedmile/clients/internal/scratch"
)

type site struct {
	*testing.T
	s    *books.Service
	url  string
	now  atomic.Int64
	keys map[string]string
}

func (x *site) set(t time.Time) { x.now.Store(t.UnixNano()) }

func (x *site) ok(err error) {
	x.Helper()
	if err != nil {
		x.Fatal(err)
	}
}

func open(t *testing.T) *site {
	x, ctx := &site{T: t, keys: map[string]string{}}, context.Background()
	dsn := scratch.DB(t)
	x.ok(books.Migrate(ctx, dsn))
	x.set(time.Date(2026, 3, 10, 15, 0, 0, 0, time.UTC))
	var err error
	x.s, err = books.Open(ctx, dsn, func() time.Time { return time.Unix(0, x.now.Load()) })
	x.ok(err)
	t.Cleanup(x.s.DB.Close)
	srv := httptest.NewServer(New(x.s, "Loaded Mile Billing", false, nil))
	t.Cleanup(srv.Close)
	x.url = srv.URL
	for _, id := range []string{"AAA", "BBB"} {
		x.ok(x.s.AddAgency(ctx, books.Agency{ID: id, Name: id + " EMS", Timezone: "America/Chicago", CloseDay: 5}, "2026-03"))
		x.keys[id], err = x.s.AddKey(ctx, id, "test")
		x.ok(err)
	}
	return x
}

// login makes a person and signs in through the page.
func (x *site) login(email, role string, at ...string) *http.Client {
	x.Helper()
	pw, secret, err := x.s.AddPerson(context.Background(), email, "Person "+email, role, at)
	x.ok(err)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	code, body := x.post(c, "/signin", url.Values{"email": {email}, "password": {pw}, "code": {books.Code(secret, time.Unix(0, x.now.Load()))}})
	if code != 200 || strings.Contains(body, "one-time-code") {
		x.Fatalf("%s could not sign in: %d", email, code)
	}
	return c
}

func (x *site) get(c *http.Client, path string) (int, string) {
	x.Helper()
	r, err := c.Get(x.url + path)
	x.ok(err)
	return x.read(r)
}

func (x *site) read(r *http.Response) (int, string) {
	b, err := io.ReadAll(r.Body)
	r.Body.Close() //nolint:errcheck // read
	x.ok(err)
	return r.StatusCode, string(b)
}

func (x *site) post(c *http.Client, path string, f url.Values) (int, string) {
	x.Helper()
	r, err := c.PostForm(x.url+path, f)
	x.ok(err)
	return x.read(r)
}

func (x *site) upload(c *http.Client, path, name string, body []byte) (int, string) {
	x.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	p, _ := w.CreateFormFile("file", name)
	p.Write(body) //nolint:errcheck // a buffer
	w.Close()     //nolint:errcheck // a buffer
	r, err := c.Post(x.url+path, w.FormDataContentType(), &b)
	x.ok(err)
	return x.read(r)
}

func (x *site) api(method, path, key, body string) (int, string) {
	x.Helper()
	q, _ := http.NewRequest(method, x.url+path, strings.NewReader(body))
	q.Header.Set("Authorization", "Bearer "+key)
	r, err := http.DefaultClient.Do(q)
	x.ok(err)
	return x.read(r)
}

func (x *site) feed(agency string, f books.Feed) {
	x.Helper()
	f.AgencyID = agency
	b, _ := json.Marshal(f)
	if code, out := x.api("POST", "/v1/feed", x.keys[agency], string(b)); code != 200 {
		x.Fatalf("feed: %d %s", code, out)
	}
}

func fill(x *site, agency, patient string) {
	tag := strings.ToLower(agency)
	x.feed(agency, books.Feed{MessageID: "m1", Trips: []books.Trip{{TripID: tag + "-t1", Version: 1, ServiceDate: "2026-03-02", Patient: patient, PayerKind: "medicare", Payer: "Medicare", Status: "waiting_for_paper"}},
		Runs:     []books.Run{{RunID: tag + "-r1", Version: 1, ServiceDate: "2026-03-02", Outcome: "transported", Call: "Call of " + patient}},
		Entries:  []books.Entry{{EntryID: tag + "-e1", TripID: tag + "-t1", Date: "2026-03-04", Kind: "charge", Payer: "Medicare", PayerKind: "medicare", Cents: 123456}},
		Requests: []books.Request{{RequestID: tag + "-q1", TripID: tag + "-t1", Kind: "pcs", Why: "For " + patient, AskedOn: "2026-03-05", DueOn: "2026-03-08", Status: "open"}}})
}

var pdf = []byte("%PDF-1.4 a made-up form")

// A person of one agency tries every page and every form with the other agency's names.
func TestAgenciesApart(t *testing.T) {
	x := open(t)
	fill(x, "AAA", "Secretname Alpha")
	fill(x, "BBB", "Secretname Bravo")
	one, two := x.login("one@x.example", "manager"), x.login("two@x.example", "manager")
	aBoss, bBoss := x.login("boss@a.example", "agency_manager", "AAA"), x.login("boss@b.example", "agency_manager", "BBB")
	bill := url.Values{"starts": {"2026-03"}, "money_goes_to": {"agency"}, "minimum": {"100"}, "due_days": {"30"}}
	for _, k := range books.Kinds {
		bill.Set("type_"+k, "none")
	}
	if code, body := x.post(one, "/a/BBB/contracts", bill); code != 200 {
		t.Fatal(code, body)
	}
	l, err := x.s.Contracts(context.Background(), "BBB")
	x.ok(err)
	if code, body := x.post(two, "/a/BBB/contracts/"+l[0].ID, url.Values{"do": {"approve"}}); code != 200 {
		t.Fatal(code, body)
	}
	if code, body := x.upload(bBoss, "/a/BBB/papers/bbb-q1/send", "pcs.pdf", pdf); code != 200 {
		t.Fatal(code, body)
	}
	_, page := x.get(bBoss, "/a/BBB/papers/bbb-q1")
	file := regexp.MustCompile(`/a/BBB/files/([\w-]+)`).FindStringSubmatch(page)
	if file == nil {
		t.Fatal("the file is not on its page")
	}
	x.set(time.Date(2026, 4, 5, 12, 0, 0, 0, time.UTC))
	(&books.Worker{S: x.s}).Tick(context.Background())
	one, aBoss, bBoss = x.login("three@x.example", "manager"), x.login("boss2@a.example", "agency_manager", "AAA"), x.login("boss2@b.example", "agency_manager", "BBB")
	if code, body := x.post(one, "/a/BBB/invoices/inv-2026-03", url.Values{"do": {"approve"}}); code != 200 {
		t.Fatal(code, body)
	}

	gets := []string{"", "trips", "trips/bbb-t1", "papers", "papers/bbb-q1", "files/" + file[1], "runs?show=all", "statements", "statements/2026-03", "statements/now", "statements/2026-03/csv", "invoices", "invoices/inv-2026-03", "contracts", "log"}
	posts := []string{"papers", "papers/bbb-q1/send", "papers/bbb-q1/decide", "runs/bbb-r1", "invoices/inv-2026-03", "contracts", "contracts/" + l[0].ID}
	for _, p := range gets {
		if code, _ := x.get(bBoss, "/a/BBB/"+p); code != 200 && p != "contracts" && p != "log" {
			t.Errorf("BBB's own page %q answers %d, so the next check proves nothing", p, code)
		}
		if code, body := x.get(aBoss, "/a/BBB/"+p); code != 404 || strings.Contains(body, "Bravo") || strings.Contains(body, "BBB EMS") {
			t.Errorf("AAA at /a/BBB/%s got %d", p, code)
		}
		// The other agency's name under our own address.
		if code, body := x.get(aBoss, "/a/AAA/"+p); strings.Contains(body, "Bravo") || strings.Contains(body, "made-up form") || strings.Contains(p, "bbb-") && code != 404 {
			t.Errorf("AAA at /a/AAA/%s got %d", p, code)
		}
		if _, body := x.get(&http.Client{}, "/a/BBB/"+p); !strings.Contains(body, "one-time-code") {
			t.Errorf("without a sign-in, %s shows something", p)
		}
	}
	for _, p := range posts {
		for _, at := range []string{"AAA", "BBB"} {
			if code, _ := x.post(aBoss, "/a/"+at+"/"+p, url.Values{"do": {"approve"}, "reason": {"Trying to change it"}, "trip_id": {"bbb-t1"}, "kind": {"pcs"}}); code < 400 {
				t.Errorf("AAA posting to /a/%s/%s got %d", at, p, code)
			}
		}
	}
	if code, _ := x.upload(aBoss, "/a/AAA/papers/bbb-q1/send", "x.pdf", pdf); code != 404 {
		t.Errorf("AAA sent a file into BBB's request: %d", code)
	}
	if _, body := x.get(aBoss, "/clients"); strings.Contains(body, "BBB") {
		t.Error("the list of agencies shows BBB to AAA")
	}
	for _, q := range []string{"Bravo", "bbb-t1", "%25", "' OR 1=1 --"} {
		if _, body := x.get(aBoss, "/a/AAA/trips?q="+url.QueryEscape(q)); strings.Contains(body, "Bravo<") || strings.Contains(body, "/trips/bbb") {
			t.Errorf("searching for %q shows BBB", q)
		}
	}
	// Machine keys.
	b, _ := json.Marshal(books.Feed{MessageID: "x", AgencyID: "BBB"})
	for _, c := range []struct {
		method, path, key, body string
		want                    int
	}{{"POST", "/v1/feed", x.keys["AAA"], string(b), 403}, {"POST", "/v1/feed", "", string(b), 401}, {"GET", "/v1/events", "lmc_wrong", "", 401}, {"POST", "/v1/events/invoice-inv-2026-03/ack", x.keys["AAA"], "", 404}} {
		if code, _ := x.api(c.method, c.path, c.key, c.body); code != c.want {
			t.Errorf("%s %s answers %d, should be %d", c.method, c.path, code, c.want)
		}
	}
	if _, out := x.api("GET", "/v1/events", x.keys["AAA"], ""); strings.Contains(out, "bbb") || strings.Contains(out, "invoice") {
		t.Error("AAA's key reads BBB's events: " + out)
	}
	if _, out := x.api("GET", "/v1/events", x.keys["BBB"], ""); !strings.Contains(out, "invoice.issued") {
		t.Error("BBB has no event for its invoice: " + out)
	}
}

func TestUploads(t *testing.T) {
	x := open(t)
	fill(x, "AAA", "Pat Sample")
	staff, biller := x.login("staff@a.example", "agency_staff", "AAA"), x.login("b@x.example", "biller", "AAA")
	send := "/a/AAA/papers/aaa-q1/send"
	for name, body := range map[string][]byte{"page.pdf": []byte("<html><script>alert(1)</script>"), "empty.pdf": {}, "prog.exe": []byte("MZ\x90")} {
		if code, _ := x.upload(staff, send, name, body); code != 400 {
			t.Errorf("%s was answered %d", name, code)
		}
	}
	if code, body := x.upload(staff, send, "big.pdf", append([]byte("%PDF-"), make([]byte, books.MaxFile+2<<20)...)); code != 400 || !strings.Contains(body, "20 MB") {
		t.Errorf("a file over the limit was answered %d", code)
	}
	for range 2 { // pressed twice, kept once
		if code, _ := x.upload(staff, send, `..\..\etc/pass"wd<b>.html`, pdf); code != 200 {
			t.Fatal(code)
		}
	}
	_, page := x.get(biller, "/a/AAA/papers/aaa-q1")
	links := regexp.MustCompile(`/a/AAA/files/[\w-]+`).FindAllString(page, -1)
	if len(links) != 1 {
		t.Fatalf("%d files are shown", len(links))
	}
	r, err := biller.Get(x.url + links[0])
	x.ok(err)
	h := r.Header
	if _, body := x.read(r); body != string(pdf) || h.Get("Content-Type") != "application/pdf" || !strings.HasPrefix(h.Get("Content-Disposition"), "attachment") || strings.ContainsAny(h.Get("Content-Disposition"), "<>/\\") || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("the file came as %v", h)
	}
	if code, _ := x.post(biller, "/a/AAA/papers/aaa-q1/decide", url.Values{"do": {"back"}, "note": {"The doctor did not sign it"}}); code != 200 {
		t.Fatal(code)
	}
	if _, body := x.get(staff, "/a/AAA/papers/aaa-q1"); !strings.Contains(body, "The doctor did not sign it") {
		t.Error("the agency cannot read why it came back")
	}
	x.upload(staff, send, "signed.pdf", append(pdf, " signed"...))
	x.post(biller, "/a/AAA/papers/aaa-q1/decide", url.Values{"do": {"accept"}})
	dir := t.TempDir()
	for range 2 {
		if n := (&books.Worker{S: x.s, MailDir: dir}).Tick(context.Background()); n != 0 {
			t.Fatalf("%d jobs failed", n)
		}
	}
	l, _ := os.ReadDir(dir)
	files, notes := 0, 0
	for _, e := range l {
		if strings.HasSuffix(e.Name(), ".meta.json") {
			notes++
		} else {
			files++
		}
	}
	if files != 2 || notes != 2 {
		t.Errorf("the mailroom got %d files and %d notes", files, notes)
	}
}

func TestBrowserSafety(t *testing.T) {
	x := open(t)
	fill(x, "AAA", `=HYPERLINK("http://evil")<script>x</script>`)
	c := x.login("m@a.example", "agency_manager", "AAA")
	if _, body := x.get(c, "/a/AAA/trips"); strings.Contains(body, "<script>") {
		t.Error("a patient's name ran as part of the page")
	}
	q, _ := http.NewRequest("POST", x.url+"/signout", nil)
	q.Header.Set("Origin", "https://evil.example")
	q.Header.Set("Sec-Fetch-Site", "cross-site")
	r, err := c.Do(q)
	x.ok(err)
	if code, _ := x.read(r); code != 403 {
		t.Errorf("a form on another site was answered %d", code)
	}
	r, err = c.Get(x.url + "/a/AAA/")
	x.ok(err)
	x.read(r)
	if p := r.Header.Get("Content-Security-Policy"); !strings.Contains(p, "default-src 'none'") || r.Header.Get("Cache-Control") != "no-store" {
		t.Error("a page came without its protections")
	}
	for in, want := range map[string]string{"=1+1": "'=1+1", "-5": "'-5", "@x": "'@x", "Bay EMS": "Bay EMS", "": ""} {
		if got := safeCell(in); got != want {
			t.Errorf("%q became %q", in, got)
		}
	}
	for in, want := range map[string]int64{"125.5": 12550, "$1,250.05": 125005, "7": 700, "-5": -1, "1.234": -1, "": -1, "1e3": -1, "1.-5": -1, "1.+5": -1} {
		got, err := cents(in)
		if err != nil {
			got = -1
		}
		if got != want {
			t.Errorf("%q was read as %d", in, got)
		}
	}
	c2 := x.login("other@a.example", "agency_staff", "AAA")
	x.post(c2, "/signout", nil)
	if _, body := x.get(c2, "/a/AAA/"); !strings.Contains(body, "one-time-code") {
		t.Error("signed out, and still in")
	}
}

// Behind the shared sign-in only its signed pass counts, and our own sign-in is off.
func TestSharedSignIn(t *testing.T) {
	x, ctx := open(t), context.Background()
	fill(x, "AAA", "Secretname Alpha")
	fill(x, "BBB", "Secretname Bravo")
	old := x.login("m@x.example", "manager") // a session from before the change
	pub, sign, err := ed25519.GenerateKey(rand.Reader)
	x.ok(err)
	srv := httptest.NewServer(New(x.s, "Loaded Mile Billing", false, pass.Keys{"k1": pub}))
	t.Cleanup(srv.Close)
	x.url = srv.URL
	ask := func(who, method, path string, may map[string][]string, form url.Values) (int, string) {
		t.Helper()
		q, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(form.Encode()))
		if method == "POST" {
			q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: Part, UserID: who, Name: "Person " + who, May: may, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", sign))
		r, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(q)
		x.ok(err)
		return x.read(r)
	}
	if code, body := x.get(old, "/a/AAA/"); code != 401 || strings.Contains(body, "Alpha") {
		t.Errorf("an old session of ours got %d", code)
	}
	if code, _ := x.post(old, "/signin", url.Values{}); code != 401 {
		t.Errorf("our own sign-in answers %d", code)
	}
	if code, _ := ask("u", "POST", "/signin", nil, url.Values{}); code == 200 || code == 303 {
		t.Errorf("our own sign-in still works: %d", code)
	}
	owner, biller := []string{"bills.look", "bills.work", "people.manage"}, []string{"bills.look", "bills.work"}
	for _, c := range []struct {
		name, path string
		may        map[string][]string
		want       int
	}{
		{"owner", "/a/AAA/log", map[string][]string{"*": owner}, 200},
		{"biller", "/a/AAA/statements", map[string][]string{"AAA": biller}, 200},
		{"biller", "/a/AAA/contracts", map[string][]string{"AAA": biller}, 403},
		{"biller elsewhere", "/a/BBB/", map[string][]string{"AAA": biller}, 404},
		{"agency manager", "/a/BBB/invoices", map[string][]string{"BBB": {"bills.look", "people.manage"}}, 200},
		{"agency manager", "/a/BBB/log", map[string][]string{"BBB": {"bills.look", "people.manage"}}, 403},
		{"auditor", "/a/BBB/statements", map[string][]string{"*": {"bills.look"}}, 200},
		{"dispatcher", "/a/AAA/", map[string][]string{"AAA": {"dispatch.look"}}, 404},
		{"nobody", "/a/AAA/", nil, 404},
		// Two jobs at two agencies: each counts only where it was given.
		{"owner here, manager there", "/a/BBB/log", map[string][]string{"AAA": owner, "BBB": {"bills.look", "people.manage"}}, 403},
	} {
		if code, body := ask("u1", "GET", c.path, c.may, nil); code != c.want || code != 200 && strings.Contains(body, "Secretname") {
			t.Errorf("%s at %s got %d, should be %d", c.name, c.path, code, c.want)
		}
	}
	if code, _ := ask("u1", "POST", "/a/AAA/runs/aaa-r1", map[string][]string{"*": {"bills.look"}}, url.Values{"reason": {"Trying to change it"}}); code != 403 {
		t.Errorf("an auditor changed something: %d", code)
	}
	// Two people from the shared sign-in agree on a contract, and the invoice names who sent it.
	bill := url.Values{"starts": {"2026-03"}, "money_goes_to": {"agency"}, "minimum": {"100"}, "due_days": {"30"}}
	for _, k := range books.Kinds {
		bill.Set("type_"+k, "none")
	}
	all := map[string][]string{"*": owner}
	if code, body := ask("u1", "POST", "/a/AAA/contracts", all, bill); code != 303 {
		t.Fatal(code, body)
	}
	l, err := x.s.Contracts(ctx, "AAA")
	x.ok(err)
	if code, _ := ask("u1", "POST", "/a/AAA/contracts/"+l[0].ID, all, url.Values{"do": {"approve"}}); code != 409 {
		t.Errorf("the writer approved the contract: %d", code)
	}
	if code, body := ask("u2", "POST", "/a/AAA/contracts/"+l[0].ID, all, url.Values{"do": {"approve"}}); code != 303 {
		t.Fatal(code, body)
	}
	x.set(time.Date(2026, 4, 5, 12, 0, 0, 0, time.UTC))
	(&books.Worker{S: x.s}).Tick(ctx)
	if code, body := ask("u2", "POST", "/a/AAA/invoices/inv-2026-03", all, url.Values{"do": {"approve"}}); code != 303 {
		t.Fatal(code, body)
	}
	inv, _, _, err := x.s.Invoice(ctx, &books.Viewer{Role: "manager", Side: "company", Agencies: []string{"AAA"}}, "AAA", "inv-2026-03")
	x.ok(err)
	if inv.ApprovedBy != "Person u2" {
		t.Errorf("the invoice was approved by %q", inv.ApprovedBy)
	}
}

// Every example in the README is sent to the real program, and its answers compared.
func TestReadme(t *testing.T) {
	x := open(t)
	b, err := os.ReadFile("../../README.md")
	x.ok(err)
	blocks := map[string]string{}
	for _, m := range regexp.MustCompile("(?s)<!-- (\\w+) -->\n```json\n(.*?)```").FindAllStringSubmatch(string(b), -1) {
		blocks[m[1]] = m[2]
	}
	for _, k := range []string{"feed", "taken", "events", "statement", "problem"} {
		if blocks[k] == "" {
			t.Fatalf("the README has no example called %s", k)
		}
	}
	same := func(name, got string) {
		var a, b any
		x.ok(json.Unmarshal([]byte(blocks[name]), &a))
		x.ok(json.Unmarshal([]byte(got), &b))
		if shape(a) != shape(b) {
			t.Errorf("%s in the README has\n%s\nand the program answers\n%s", name, shape(a), shape(b))
		}
	}
	body := strings.ReplaceAll(blocks["feed"], `"BAY"`, `"AAA"`)
	code, out := x.api("POST", "/v1/feed", x.keys["AAA"], body)
	if code != 200 {
		t.Fatal(out)
	}
	same("taken", out)
	if compact(out) != compact(blocks["taken"]) {
		t.Errorf("the README's answer is not the real one: %s", out)
	}
	_, out = x.api("POST", "/v1/feed", x.keys["AAA"], strings.Replace(body, `"kind": "charge"`, `"kind": "charges"`, 1))
	if compact(out) != compact(blocks["problem"]) {
		t.Errorf("the README's refusal is not the real one: %s", out)
	}
	staff, biller := x.login("s@a.example", "agency_staff", "AAA"), x.login("b@x.example", "biller", "AAA")
	x.upload(staff, "/a/AAA/papers/req-1/send", "pcs.pdf", pdf)
	x.post(biller, "/a/AAA/papers/req-1/decide", url.Values{"do": {"accept"}})
	_, out = x.api("GET", "/v1/events", x.keys["AAA"], "")
	same("events", out)
	x.set(time.Date(2026, 4, 5, 12, 0, 0, 0, time.UTC))
	(&books.Worker{S: x.s}).Tick(context.Background())
	if _, out = x.api("GET", "/v1/statements/2026-03", x.keys["AAA"], ""); true {
		same("statement", out)
		if got := strings.NewReplacer(`"AAA EMS"`, `"Bayline EMS (made up)"`, `"AAA"`, `"BAY"`).Replace(out); compact(got) != compact(blocks["statement"]) {
			t.Errorf("the README's statement is not the real one: %s", got)
		}
	}
}

func compact(s string) string {
	var v any
	json.Unmarshal([]byte(s), &v) //nolint:errcheck // an empty answer differs
	b, _ := json.Marshal(v)
	return string(b)
}

// shape lists the fields and their kinds, without the values.
func shape(v any) string {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]string{}
		for k, x := range v {
			out[k] = shape(x)
		}
		b, _ := json.Marshal(out)
		return strings.ReplaceAll(string(b), `\`, "")
	case []any:
		if len(v) == 0 {
			return "[]"
		}
		return "[" + shape(v[0]) + "]"
	case string:
		return "text"
	case float64:
		return "number"
	}
	return "other"
}

// Broken books at one agency are named there, and every other agency stays on the page.
func TestUnevenBooks(t *testing.T) {
	x, ctx := open(t), context.Background()
	fill(x, "AAA", "Pat Sample")
	fill(x, "BBB", "Lee Sample")
	x.set(time.Date(2026, 4, 5, 12, 0, 0, 0, time.UTC))
	(&books.Worker{S: x.s}).Tick(ctx)
	c := x.login("m@x.example", "manager")
	if _, body := x.get(c, "/clients"); strings.Contains(body, "do not add up") {
		t.Fatal("sound books were called broken")
	}
	x.ok(x.s.In(ctx, "AAA", func(tx *books.Tx) error { // money put in a closed month behind the program's back
		_, err := tx.Exec(ctx, "INSERT INTO entries (agency_id, entry_id, trip_id, on_date, period, kind, payer, payer_kind, cents, saved_at) VALUES ('AAA','bad','aaa-t1','2026-03-09','2026-03-01','charge','','medicare',5,now())")
		return err
	}))
	code, body := x.get(c, "/clients")
	if code != 200 || strings.Count(body, "Books do not add up") != 1 || !strings.Contains(body, "BBB EMS") {
		t.Errorf("the list of agencies answers %d", code)
	}
	if code, _ := x.get(c, "/a/AAA/"); code != 200 {
		t.Errorf("the agency's own page answers %d", code)
	}
}
