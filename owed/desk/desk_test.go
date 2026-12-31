package desk

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/owed"
	"loadedmile/owed/door"
	"loadedmile/owed/pass"
)

type site struct {
	t     *testing.T
	dir   string
	clock time.Time
	s     *Store
	gate  *door.Door
	h     http.Handler
}

func start(t *testing.T) *site {
	x := &site{t: t, dir: t.TempDir(), clock: time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)}
	x.open()
	return x
}

func (x *site) open() {
	x.t.Helper()
	table, err := owed.ReadTable(bytes.NewReader(owed.SampleRates))
	if err != nil {
		x.t.Fatal(err)
	}
	now := func() time.Time { return x.clock }
	if x.s, err = Open(x.dir, table, now); err != nil {
		x.t.Fatal(err)
	}
	x.h = Handler(x.s, owed.Handler(table, now), x.gate)
}

func (x *site) do(method, path, kind, body string, set func(*http.Request)) (int, string) {
	r := httptest.NewRequest(method, "http://127.0.0.1:8985"+path, strings.NewReader(body))
	if kind != "" {
		r.Header.Set("Content-Type", kind)
	}
	if set != nil {
		set(r)
	}
	w := httptest.NewRecorder()
	x.h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func (x *site) form(path string, want int, kv ...string) string {
	x.t.Helper()
	v := url.Values{"by": {"Dana Whitlow"}}
	for i := 0; i < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	code, body := x.do("POST", path, "application/x-www-form-urlencoded", v.Encode(), func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:8985") })
	if body = html.UnescapeString(body); code != want {
		x.t.Fatalf("%s %v: %d, want %d\n%s", path, kv, code, want, regexp.MustCompile(`(?s)<[^>]*>|\s+`).ReplaceAllString(body, " "))
	}
	return body
}

func (x *site) program(path string, v any, set func(*http.Request)) {
	x.t.Helper()
	b, _ := json.Marshal(v)
	if code, body := x.do("POST", path, "application/json", string(b), set); code != 200 {
		x.t.Fatal(code, body)
	}
}

func (x *site) only() *View {
	x.t.Helper()
	l := x.s.All(func(string) bool { return true })
	if len(l) != 1 {
		x.t.Fatalf("%d items, not 1", len(l))
	}
	return l[0]
}

func (x *site) is(status string, cents int64, due string) *View {
	x.t.Helper()
	v := x.only()
	if v.Status != status || v.Cents != cents || v.DueDate != due {
		x.t.Errorf("%s, %d, %q; want %s, %d, %q. %s", v.Status, v.Cents, v.DueDate, status, cents, due, v.Todo)
	}
	return v
}

func (x *site) lines() int {
	b, _ := os.ReadFile(x.s.file())
	return bytes.Count(b, []byte("\n"))
}

func sample(t *testing.T) owed.Case {
	b, err := os.ReadFile("../testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var q owed.Request
	if err := json.Unmarshal(b, &q); err != nil {
		t.Fatal(err)
	}
	return q.Cases[0] // $924.20 short, outside the network
}

func TestLetter(t *testing.T) {
	x := start(t)
	c := sample(t)
	send := func() { t.Helper(); x.program("/v1/owed", owed.Request{Cases: []owed.Case{c}}, nil) }
	send()
	v := x.is("decide", 92420, "")
	n := x.lines()
	send()
	if x.lines() != n {
		t.Error("the same claim was written down twice")
	}
	at := "/items/" + v.ItemID
	code, body := x.do("GET", at, "", "", nil)
	if body = html.UnescapeString(body); code != 200 || !strings.Contains(body, "DRAFT - not to be sent") || !strings.Contains(body, "Approve the letter") {
		t.Error(code, body)
	}
	x.form(at+"/step", 422, "seen", "1", "step", "sent", "note", "Fax") // not approved
	x.form(at+"/step", 409, "seen", "7", "step", "approved")
	x.form(at+"/step", 422, "seen", "1", "step", "approved", "by", " ")
	x.form(at+"/step", 303, "seen", "1", "step", "approved")
	v = x.is("send", 92420, "2026-12-30")
	if strings.Contains(v.Letter, "DRAFT") || !strings.HasPrefix(v.Letter, "December 30, 2026\n\nTo: Gulf") || !strings.HasSuffix(v.Letter, "explanation of payment.\n\nDana Whitlow\nfor BAY\n") {
		t.Errorf("%q", v.Letter)
	}
	// Before it goes, the plan pays some of it: that letter would ask for too much.
	c.Lines = append([]owed.Line{}, c.Lines...)
	c.Lines[0].AllowedCents += 50000
	c.Lines[0].PaidCents += 50000
	send()
	v = x.is("decide", 42420, "")
	if !strings.Contains(v.Todo, "less") || !strings.Contains(v.Letter, "$424.20") {
		t.Error(v.Todo, v.Letter)
	}
	x.form(at+"/step", 303, "seen", "3", "step", "approved")
	x.form(at+"/step", 422, "seen", "4", "step", "sent", "date", "2026-12-29", "note", "Fax") // before it was approved
	x.form(at+"/step", 422, "seen", "4", "step", "sent", "date", "2026-12-31", "note", "Fax") // tomorrow
	x.form(at+"/step", 422, "seen", "4", "step", "sent")
	x.form(at+"/step", 303, "seen", "4", "step", "sent", "date", "2026-12-30", "note", "Fax 555-0100")
	x.is("wait", 42420, "2027-01-29")
	if _, body := x.do("GET", "/v1/work", "", "", nil); body != "{\"work\":[]}\n" {
		t.Error("a letter that waits for the plan is no work:", body)
	}
	x.open() // a restart
	x.is("wait", 42420, "2027-01-29")
	x.clock = x.clock.AddDate(0, 0, 30)
	x.is("wait", 42420, "2027-01-29")
	x.clock = x.clock.AddDate(0, 0, 1)
	x.is("answer_overdue", 42420, "2027-01-29")
	x.form(at+"/step", 422, "seen", "5", "step", "answered", "date", "2026-12-01", "note", "x")
	x.form(at+"/step", 422, "seen", "5", "step", "answered", "note", "x", "money", "4,24")
	x.form(at+"/step", 303, "seen", "5", "step", "answered", "note", "Pays all of it", "money", "$424.20")
	x.is("answer_overdue", 42420, "2027-01-30") // the books do not show it yet
	c.Lines[0].AllowedCents += 42420
	c.Lines[0].PaidCents += 42420
	send()
	v = x.is("settled", 0, "")
	if !strings.Contains(v.Letter, "$424.20") {
		t.Error("the letter that went out has changed", v.Letter)
	}
	x.form(at+"/step", 422, "seen", "7", "step", "closed")
	x.form(at+"/step", 303, "seen", "7", "step", "closed", "note", "Paid")
	x.is("closed", 0, "")
	for _, kind := range []string{"approved", "answered", "closed", "nonsense"} {
		x.form(at+"/step", 422, "seen", "8", "step", kind, "note", "x")
	}
	if _, body := x.do("GET", "/v1/work", "", "", nil); body != "{\"work\":[]}\n" {
		t.Error("a closed letter still counts:", body)
	}
	x.form(at+"/step", 303, "seen", "8", "step", "reopened", "note", "It was another claim")
	x.is("settled", 0, "")
	if code, body := x.do("GET", "/", "", "", nil); code != 200 || !strings.Contains(body, "To close") {
		t.Error(code)
	}
}

func TestNothingOwedIsNotKept(t *testing.T) {
	x := start(t)
	c := sample(t)
	c.PlanKind = "self_funded"
	x.program("/v1/owed", owed.Request{Cases: []owed.Case{c}}, nil)
	c.PlanKind, c.PickupZIP = "texas_ppo", "7"
	x.program("/v1/owed", owed.Request{Cases: []owed.Case{c}}, nil)
	if x.lines() != 0 {
		t.Error("something was kept")
	}
}

func back() owed.Takeback {
	return owed.Takeback{AgencyID: "BAY", ClaimID: "LM1", PayerID: "GMH", PayerName: "Gulf Made-up Health", PlanKind: "unknown", MoneyCame: "2026-03-02", Cents: 65600, Taken: "2026-12-01"}
}

func TestTakeback(t *testing.T) {
	x := start(t)
	send := func(b owed.Takeback) {
		t.Helper()
		x.program("/v1/takebacks", owed.TakebackRequest{Takebacks: []owed.Takeback{b}}, nil)
	}
	send(back())
	v := x.is("find_out", 65600, "2026-12-30")
	at := "/items/" + v.ItemID
	x.form(at+"/facts", 303, "seen", "1", "plan_kind", "texas_ppo", "no_notice", "yes")
	v = x.is("decide", 65600, "")
	if !strings.Contains(v.Letter, "Please return $656.00") {
		t.Error(v.Letter)
	}
	n := x.lines()
	send(back()) // the books again, without what the person found out
	if v = x.is("decide", 65600, ""); x.lines() != n || !v.Item.Takeback.NoNotice || v.Item.Takeback.PlanKind != "texas_ppo" {
		t.Errorf("the books wiped out what a person knew: %+v", v.Item.Takeback)
	}
	x.form(at+"/facts", 422, "seen", "2", "notice_date", "2026-02-01", "no_notice", "no") // before the money came
	x.form(at+"/facts", 422, "seen", "2", "claim_id", "LM2")
	x.form(at+"/facts", 422, "seen", "2", "other_plan_paid", "maybe")
	x.form(at+"/facts", 409, "seen", "1", "no_notice", "no")
	x.form(at+"/facts", 303, "seen", "2", "notice_date", "2026-08-01", "no_notice", "no", "notice_gives_reasons", "yes")
	x.is("settled", 65600, "") // it was lawful after all
}

// A letter in the mail has a last day, and it is on top of the list.
func TestAppeal(t *testing.T) {
	x := start(t)
	new := []string{"agency_id", "BAY", "claim_id", "LM1", "payer_id", "GMH", "payer_name", "Gulf Made-up Health", "plan_kind", "texas_ppo", "money_came_date", "2026-09-14", "cents", "656.00", "notice_date", "2026-12-10", "notice_gives_reasons", "yes"}
	x.form("/takebacks", 303, new...)
	x.program("/v1/owed", owed.Request{Cases: []owed.Case{sample(t)}}, nil)
	l := x.s.All(func(string) bool { return true })
	if len(l) != 2 || l[0].Status != "appeal" || l[0].DueDate != "2027-01-24" || l[1].Status != "decide" {
		t.Fatalf("%+v", l)
	}
	if body := x.form("/takebacks", 422, new...); !strings.Contains(body, "here already") || !strings.Contains(body, `value="Gulf Made-up Health"`) {
		t.Error("what was typed is gone")
	}
	x.form("/takebacks", 422, append(new, "claim_id", "LM9", "cents", "")...)
	x.form("/takebacks", 422, append(new, "claim_id", "LM8", "cents", "6.5")...)
	at := "/items/" + l[0].ItemID + "/facts"
	x.form(at, 303, "seen", "1", "appealed_date", "2026-12-30")
	if v := x.s.Get(l[0].ItemID); v.Status != "wait" {
		t.Errorf("%+v", v)
	}
	b := back()
	b.MoneyCame, b.Taken = "2026-09-14", "2026-12-30"
	// The plan takes the money during the appeal: the books tell, and a letter is ready.
	x.program("/v1/takebacks", owed.TakebackRequest{Takebacks: []owed.Takeback{b}}, nil)
	if v := x.s.Get(l[0].ItemID); v.Status != "decide" || !strings.Contains(v.Letter, "The appeal is not decided") {
		t.Errorf("%+v", v)
	}
	// A list without the day does not make it unhappen.
	b.Taken, b.Notice = "", "2026-12-10"
	x.program("/v1/takebacks", owed.TakebackRequest{Takebacks: []owed.Takeback{b}}, nil)
	if v := x.s.Get(l[0].ItemID); v.Item.Takeback.Taken != "2026-12-30" {
		t.Error("the day the plan took it is gone")
	}
}

// We say "too late", the plan is silent, the matter is closed. Then it takes the money.
func TestSilenceThenTaken(t *testing.T) {
	x := start(t)
	b := back()
	b.PlanKind, b.Taken, b.Notice = "texas_ppo", "", "2026-12-20"
	x.program("/v1/takebacks", owed.TakebackRequest{Takebacks: []owed.Takeback{b}}, nil)
	at := "/items/" + x.is("decide", 65600, "").ItemID + "/step"
	x.form(at, 303, "seen", "1", "step", "approved")
	x.form(at, 303, "seen", "2", "step", "sent", "note", "Mail")
	x.clock = x.clock.AddDate(0, 0, 31)
	x.is("settled", 65600, "2027-01-29")
	x.form(at, 303, "seen", "3", "step", "closed", "note", "Silence")
	b.Taken, b.Notice = "2027-01-15", ""
	x.program("/v1/takebacks", owed.TakebackRequest{Takebacks: []owed.Takeback{b}}, nil)
	if v := x.is("decide", 65600, ""); !strings.Contains(v.Letter, "Please return $656.00") || !strings.Contains(v.Letter, "2026-12-20") {
		t.Error(v.Letter)
	}
}

func TestSignedIn(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	file := t.TempDir() + "/keys.txt"
	if err := os.WriteFile(file, []byte("k "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const program = "a-key-for-programs-that-is-long"
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_OWED_KEY", program)
	x := start(t)
	x.gate = door.FromEnv("owed", "LM_OWED_KEY")
	x.open()
	key2 := func(k string) func(*http.Request) {
		return func(r *http.Request) { r.SetBasicAuth("rounds", k) }
	}
	as := func(agency string, may ...string) func(*http.Request) {
		return func(r *http.Request) {
			r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "owed", UserID: "ms", Name: "Maya Salinas", May: map[string][]string{agency: may}, Method: r.Method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}, "k", key))
		}
	}
	q := owed.Request{Cases: []owed.Case{sample(t)}}
	x.program("/v1/owed", q, nil) // answered, as before
	x.program("/v1/owed", q, key2(program+"x"))
	if x.lines() != 0 {
		t.Fatal("somebody without the key left something on the desk")
	}
	x.program("/v1/owed", q, key2(program))
	v := x.only()
	at, f := "/items/"+v.ItemID, "application/x-www-form-urlencoded"
	for _, c := range []struct {
		name, method, path, body string
		set                      func(*http.Request)
		want                     int
	}{
		{"nobody", "GET", "/", "", nil, 401},
		{"nobody, an item", "GET", at, "", nil, 401},
		{"health", "GET", "/healthz", "", nil, 200},
		{"looks", "GET", at, "", as("BAY", look), 200},
		{"may only look", "POST", at + "/step", "seen=1&step=approved", as("BAY", look), 404},
		{"another agency looks", "GET", at, "", as("CFA", look, work), 404},
		{"another agency works", "POST", at + "/step", "seen=1&step=approved", as("CFA", work), 404},
		{"another agency's facts", "POST", at + "/facts", "seen=1", as("CFA", work), 404},
		{"a takeback for another agency", "POST", "/takebacks", "agency_id=CFA", as("BAY", work), 403},
		{"a program at a page", "GET", at, "", key2(program), 404},
		{"a program at the list", "GET", "/v1/work", "", key2(program), 200},
		{"another page's form", "POST", at + "/step", "seen=1&step=approved", func(r *http.Request) { as("BAY", work)(r); r.Header.Set("Origin", "http://evil.example") }, 403},
		{"another host name", "GET", "/healthz", "", func(r *http.Request) { r.Host = "evil.example" }, 403},
		{"works", "POST", at + "/step", "seen=1&step=approved&by=Somebody", as("BAY", work), 303},
	} {
		kind := ""
		if c.method == "POST" {
			kind = f
		}
		if code, body := x.do(c.method, c.path, kind, c.body, c.set); code != c.want {
			t.Errorf("%s: %d, want %d: %.100s", c.name, code, c.want, body)
		}
	}
	if h := x.only().Item.History; h[1].By != "Maya Salinas" {
		t.Error("the typed name counted:", h[1].By)
	}
	for agency, want := range map[string]int{"BAY": 1, "CFA": 0} {
		_, body := x.do("GET", "/v1/work", "", "", as(agency, look))
		var got struct{ Work []View }
		if json.Unmarshal([]byte(body), &got) != nil || len(got.Work) != want {
			t.Errorf("%s: %s", agency, body)
		}
		if _, body := x.do("GET", "/", "", "", as(agency, look)); strings.Contains(body, v.ClaimID) != (want == 1) {
			t.Errorf("%s: the first page", agency)
		}
	}
	if _, body := x.do("GET", at, "", "", as("BAY", look)); strings.Contains(body, "<form") {
		t.Error("somebody who may only look is shown forms")
	}
}

// Two people press the same button. One of them wins, and the other is told.
func TestTwoAtOnce(t *testing.T) {
	x := start(t)
	x.program("/v1/owed", owed.Request{Cases: []owed.Case{sample(t)}}, nil)
	v := x.only()
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for range 8 {
		wg.Go(func() {
			if err := x.s.DoStep("D", v.ItemID, 1, Step{Kind: "approved", Date: "2026-12-30"}); err == nil {
				mu.Lock()
				won++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if won != 1 {
		t.Errorf("%d won", won)
	}
}

func TestCrash(t *testing.T) {
	x := start(t)
	x.program("/v1/owed", owed.Request{Cases: []owed.Case{sample(t)}}, nil)
	whole, _ := os.ReadFile(x.s.file())
	f, _ := os.OpenFile(x.s.file(), os.O_APPEND|os.O_WRONLY, 0)
	f.Write(whole[:len(whole)/2])
	f.Close()
	x.open()
	if x.only(); x.lines() != 1 {
		t.Error("the half line is still there")
	}
	x.program("/v1/takebacks", owed.TakebackRequest{Takebacks: []owed.Takeback{back()}}, nil)
	x.open() // what came after the crash can be read too
	if n := len(x.s.All(func(string) bool { return true })); n != 2 {
		t.Errorf("%d items after the crash", n)
	}
	os.WriteFile(x.s.file(), append([]byte("damage\n"), whole...), 0o600)
	if _, err := Open(x.dir, x.s.table, time.Now); err == nil {
		t.Error("damage in the middle was taken")
	}
	os.WriteFile(x.s.file(), []byte(`{"item_id":"d-1","step":{"kind":"sent"}}`+"\n"), 0o600)
	if _, err := Open(x.dir, x.s.table, time.Now); err == nil {
		t.Error("a step without its claim was taken")
	}
}

func TestMoney(t *testing.T) {
	for in, want := range map[string]int64{"656": 65600, "$1,234.50": 123450, "0.05": 5, "": 0, "1,234,567.00": 123456700} {
		if got, err := dollars(in); err != nil || got != want {
			t.Errorf("%q: %d %v", in, got, err)
		}
	}
	for _, in := range []string{"25,50", "1.5", "1.", "-5", "1,2345", ",5", "12,34,567.00", "five", "1 000", "9999999999"} {
		if got, err := dollars(in); err == nil {
			t.Errorf("%q was read as %d", in, got)
		}
	}
	for k := range titles {
		if say(k) == "" {
			t.Error(k)
		}
	}
}

// Every field, status and step is in the README.
func TestReadme(t *testing.T) {
	b, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	words := []string{"approved", "sent", "answered", "closed", "reopened", "money_owed", "takeback"}
	for k := range titles {
		words = append(words, k)
	}
	for _, v := range []any{View{}, Entry{}, Step{}} {
		x := reflect.TypeOf(v)
		for i := range x.NumField() {
			if n, _, _ := strings.Cut(x.Field(i).Tag.Get("json"), ","); n != "-" {
				words = append(words, n)
			}
		}
	}
	for _, w := range words {
		if !strings.Contains(doc, "`"+w+"`") && !strings.Contains(doc, `"`+w+`"`) {
			t.Errorf("%s is not in the README", w)
		}
	}
}
