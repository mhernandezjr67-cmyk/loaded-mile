package web

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"loadedmile/facilities/internal/desk"
	"loadedmile/facilities/internal/owes"
	"loadedmile/facilities/internal/pass"
	"loadedmile/facilities/internal/scratch"
)

type site struct {
	*testing.T
	s    *desk.Service
	url  string
	now  atomic.Int64
	sign ed25519.PrivateKey
	keys map[string]string
}

func (x *site) ok(err error) {
	x.Helper()
	if err != nil {
		x.Fatal(err)
	}
}

func open(t *testing.T) *site {
	x, ctx := &site{T: t, keys: map[string]string{}}, context.Background()
	dsn := scratch.DB(t)
	x.ok(desk.Migrate(ctx, dsn))
	x.now.Store(time.Date(2026, 3, 10, 15, 0, 0, 0, time.UTC).UnixNano())
	var err error
	x.s, err = desk.Open(ctx, dsn, func() time.Time { return time.Unix(0, x.now.Load()) })
	x.ok(err)
	t.Cleanup(x.s.DB.Close)
	pub, sign, err := ed25519.GenerateKey(rand.Reader)
	x.ok(err)
	x.sign = sign
	srv := httptest.NewServer(New(x.s, pass.Keys{"k1": pub}, nil))
	t.Cleanup(srv.Close)
	x.url = srv.URL
	for _, id := range []string{"AAA", "BBB"} {
		x.ok(x.s.AddAgency(ctx, desk.Agency{ID: id, Name: id + " EMS", BilledThrough: "2026-02-28"}))
		x.keys[id], err = x.s.AddKey(ctx, id, "test")
		x.ok(err)
	}
	return x
}

var owner = map[string][]string{"*": {"bills.look", "bills.work", "people.manage"}}

// do sends a request the way the gate does, with a pass that change may spoil.
func (x *site) do(who, method, path string, may map[string][]string, form url.Values, change func(*pass.Pass, *http.Request)) (int, string, http.Header) {
	x.Helper()
	q, err := http.NewRequest(method, x.url+path, strings.NewReader(form.Encode()))
	x.ok(err)
	if method == "POST" {
		q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	p := pass.Pass{Part: Part, UserID: who, Name: "Person " + who, May: may, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}
	if change != nil {
		change(&p, q)
	}
	if q.Header.Get(pass.Header) == "" {
		q.Header.Set(pass.Header, pass.Sign(p, "k1", x.sign))
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := c.Do(q)
	x.ok(err)
	b, err := io.ReadAll(r.Body)
	x.ok(err)
	r.Body.Close() //nolint:errcheck // read
	return r.StatusCode, string(b), r.Header
}

func (x *site) api(method, path, key, body string) (int, string) {
	x.Helper()
	q, _ := http.NewRequest(method, x.url+path, strings.NewReader(body))
	q.Header.Set("Authorization", "Bearer "+key)
	r, err := http.DefaultClient.Do(q)
	x.ok(err)
	b, err := io.ReadAll(r.Body)
	x.ok(err)
	r.Body.Close() //nolint:errcheck // read
	return r.StatusCode, string(b)
}

func fill(x *site, agency, patient string) (invoice, charge, contract string) {
	x.Helper()
	yes, ctx := true, context.Background()
	tag := strings.ToLower(agency)
	one, two := &desk.Who{ID: "s1", Name: "S1", May: map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}}, &desk.Who{ID: "s2", Name: "S2", May: map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}}
	id, err := x.s.Propose(ctx, one, agency, desk.Contract{StartsOn: "2026-01-01", Terms: desk.Terms{LevelCents: map[string]int64{"A0428": 90000}, MileCents: 2000, DueDays: 30, CostCents: map[string]int64{"A0428": 40000}}})
	x.ok(err)
	x.ok(x.s.DecideContract(ctx, two, agency, id, true))
	stay := []owes.Stay{{Kind: "snf_part_a", FacilityID: tag + "-n1", From: "2026-02-01"}}
	facts := owes.Facts{ServiceDate: "2026-02-10", PayerKind: "medicare", Purpose: "doctor_visit", MedicallyNecessary: &yes, From: owes.Place{Kind: "nursing_home", FacilityID: tag + "-n1"}, To: owes.Place{Kind: "doctor_office"}, Stays: stay, Documents: []owes.Document{{DocumentID: "d1", Kind: "stay_record"}}}
	open := facts
	open.Purpose = ""
	f := desk.Feed{MessageID: "m1", AgencyID: agency, Facilities: []desk.Facility{{FacilityID: tag + "-n1", Version: 1, Name: "Home of " + patient, Kind: "nursing_home"}},
		Trips: []desk.Trip{{TripID: tag + "-t1", Version: 1, Patient: patient, Level: "A0428", MilesTenths: 50, Facts: facts}, {TripID: tag + "-t2", Version: 1, Patient: patient, Level: "A0428", Facts: open}}}
	b, _ := json.Marshal(f)
	if code, out := x.api("POST", "/v1/feed", x.keys[agency], string(b)); code != 200 {
		x.Fatalf("%d %s", code, out)
	}
	x.now.Store(time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC).UnixNano())
	_, err = x.s.DraftDue(ctx, agency)
	x.ok(err)
	h, err := x.s.Home(ctx, one, agency)
	x.ok(err)
	invoice, charge = h.Drafts[0].ID, h.Drafts[0].Charges[0].ID
	_, err = x.s.Send(ctx, one, agency, invoice)
	x.ok(err)
	contract, err = x.s.Propose(ctx, one, agency, desk.Contract{FacilityID: tag + "-n1", StartsOn: "2026-05-01", Terms: desk.Terms{LevelCents: map[string]int64{"A0428": 90000}, DueDays: 30}})
	x.ok(err)
	return
}

func TestPasses(t *testing.T) {
	x := open(t)
	fill(x, "AAA", "Secretname Alpha")
	if code, _, _ := x.do("u", "GET", "/a/AAA/", owner, nil, nil); code != 200 {
		t.Fatalf("a good pass got %d", code)
	}
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	for name, change := range map[string]func(*pass.Pass, *http.Request){
		"none":                  func(_ *pass.Pass, q *http.Request) { q.Header.Set(pass.Header, "x") },
		"for another part":      func(p *pass.Pass, _ *http.Request) { p.Part = "clients" },
		"for another page":      func(p *pass.Pass, _ *http.Request) { p.Path = "/a/BBB/" },
		"for another method":    func(p *pass.Pass, _ *http.Request) { p.Method = "POST" },
		"old":                   func(p *pass.Pass, _ *http.Request) { p.Expires = time.Now().Unix() - 1 },
		"good for too long":     func(p *pass.Pass, _ *http.Request) { p.Expires = time.Now().Add(time.Hour).Unix() },
		"for nobody":            func(p *pass.Pass, _ *http.Request) { p.UserID = "" },
		"signed by someone":     func(p *pass.Pass, q *http.Request) { q.Header.Set(pass.Header, pass.Sign(*p, "k1", other)) },
		"signed by unknown key": func(p *pass.Pass, q *http.Request) { q.Header.Set(pass.Header, pass.Sign(*p, "k2", x.sign)) },
		"changed after signing": func(p *pass.Pass, q *http.Request) {
			s := strings.Split(pass.Sign(*p, "k1", x.sign), ".")
			p.UserID = "admin"
			b := strings.Split(pass.Sign(*p, "k1", other), ".")
			q.Header.Set(pass.Header, strings.Join([]string{s[0], s[1], b[2], s[3]}, "."))
		},
	} {
		if code, body, _ := x.do("u", "GET", "/a/AAA/", owner, nil, change); code != 401 || strings.Contains(body, "AAA EMS") {
			t.Errorf("a pass %s got %d", name, code)
		}
	}
	// The demo's people cannot be picked while the sign-in is on.
	if code, _, _ := x.do("u", "POST", "/person", owner, url.Values{"id": {"demo-morgan"}}, nil); code != 404 {
		t.Errorf("picking a demo person got %d", code)
	}
	if code, _, _ := x.do("u", "POST", "/a/AAA/prices", owner, nil, func(_ *pass.Pass, q *http.Request) {
		q.Header.Set("Origin", "https://evil.example")
		q.Header.Set("Sec-Fetch-Site", "cross-site")
	}); code != 403 {
		t.Errorf("a form on another site got %d", code)
	}
	// What the sign-in calls a permission, and what it allows here.
	for _, c := range []struct {
		may        []string
		look, work bool
		approve    bool
	}{{[]string{"trips.look", "trips.work"}, false, false, false}, {[]string{"bills.look"}, true, false, false}, {[]string{"bills.look", "bills.work"}, true, true, false}, {[]string{"bills.look", "people.manage"}, true, false, false}, {owner["*"], true, true, true}} {
		w := from(&pass.Pass{UserID: "u", May: map[string][]string{"AAA": c.may}})
		if w.Can("AAA", desk.Look) != c.look || w.Can("AAA", desk.Work) != c.work || w.Can("AAA", desk.Approve) != c.approve || w.Can("BBB", desk.Look) {
			t.Errorf("%v gives %+v", c.may, w.May)
		}
	}
}

// A person of one agency tries every page and form with the other agency's names.
func TestAgenciesApart(t *testing.T) {
	x := open(t)
	fill(x, "AAA", "Secretname Alpha")
	inv, charge, contract := fill(x, "BBB", "Secretname Bravo")
	a, b := map[string][]string{"AAA": owner["*"]}, map[string][]string{"BBB": owner["*"]}
	for _, p := range []string{"", "trips?state=all", "trips/bbb-t1", "facilities", "facilities/bbb-n1", "facilities/bbb-n1/contract", "invoices/" + inv, "invoices/" + inv + "/csv", "prices", "log"} {
		path, query, _ := strings.Cut(p, "?")
		get := func(may map[string][]string, agency string) (int, string) {
			code, body, _ := x.do("u", "GET", "/a/"+agency+"/"+path+"?"+query, may, nil, nil)
			return code, body
		}
		if code, body := get(b, "BBB"); code != 200 || !strings.Contains(body, "Bravo") && path != "prices" && path != "log" {
			t.Errorf("BBB's own page %q answers %d, so the next check proves nothing", p, code)
		}
		if code, body := get(a, "BBB"); code != 404 || strings.Contains(body, "Bravo") || strings.Contains(body, "BBB EMS") {
			t.Errorf("AAA at /a/BBB/%s got %d", p, code)
		}
		if code, body := get(a, "AAA"); strings.Contains(body, "Bravo") || (strings.Contains(p, "bbb-") || strings.Contains(p, "inv-")) && code != 404 {
			t.Errorf("AAA at /a/AAA/%s got %d", p, code)
		}
		if code, body := get(nil, "BBB"); code != 404 || strings.Contains(body, "Bravo") {
			t.Errorf("someone without agencies at /a/BBB/%s got %d", p, code)
		}
	}
	for path, form := range map[string]url.Values{
		"trips/bbb-t2":                 {"field": {"purpose"}, "value": {"dialysis"}, "why": {"Trying to change it"}},
		"facilities/bbb-n1/payments":   {"amount": {"5"}, "date": {"2026-04-01"}, "reference": {"X"}},
		"invoices/" + inv:              {"do": {"send"}},
		"charges/" + charge:            {"do": {"release"}, "why": {"Trying to change it"}},
		"contracts/" + contract:        {"do": {"approve"}},
		"credits/crd_x":                {"do": {"approve"}},
		"payments/pay_x":               {"do": {"return"}, "why": {"Trying to change it"}},
		"facilities/bbb-n1/payments/x": {},
	} {
		for _, at := range []string{"AAA", "BBB"} {
			if code, _, _ := x.do("u", "POST", "/a/"+at+"/"+path, a, form, nil); code < 400 {
				t.Errorf("AAA posting to /a/%s/%s got %d", at, path, code)
			}
		}
	}
	if code, body, _ := x.do("u", "GET", "/", map[string][]string{"AAA": owner["*"]}, nil, nil); code != 303 || strings.Contains(body, "BBB") {
		t.Errorf("the start page got %d", code)
	}
	f, _ := json.Marshal(desk.Feed{MessageID: "x", AgencyID: "BBB"})
	for _, c := range []struct {
		method, path, key, body string
		want                    int
	}{{"POST", "/v1/feed", x.keys["AAA"], string(f), 403}, {"POST", "/v1/feed", "", string(f), 401}, {"GET", "/v1/events", "lmf_wrong", "", 401}, {"POST", "/v1/events/invoice-1001/ack", "x", "", 401}, {"POST", "/v1/decide", "", "{}", 401}} {
		if code, _ := x.api(c.method, c.path, c.key, c.body); code != c.want {
			t.Errorf("%s %s answers %d, should be %d", c.method, c.path, code, c.want)
		}
	}
	if _, out := x.api("GET", "/v1/events", x.keys["AAA"], ""); strings.Contains(out, "bbb-") {
		t.Error("AAA's key reads BBB's events")
	}
}

func TestForms(t *testing.T) {
	x := open(t)
	inv, charge, contract := fill(x, "AAA", `=1+1"<script>x</script>`)
	biller := map[string][]string{"AAA": {"bills.look", "bills.work"}}
	post := func(who string, may map[string][]string, path string, f url.Values) (int, string) {
		code, body, h := x.do(who, "POST", "/a/AAA/"+path, may, f, nil)
		return code, body + h.Get("Location")
	}
	if _, body, h := x.do("u", "GET", "/a/AAA/trips/aaa-t1", owner, nil, nil); strings.Contains(body, "<script>") || !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") || h.Get("Cache-Control") != "no-store" {
		t.Error("a patient's name ran as part of the page, or the page has no protections")
	}
	if _, body, _ := x.do("u", "GET", "/a/AAA/invoices/"+inv+"/csv", owner, nil, nil); !strings.Contains(body, `"'=1+1`) {
		t.Error("a name could run as a formula: " + body)
	}
	if code, out := post("b", biller, "contracts/"+contract, url.Values{"do": {"approve"}}); code != 403 {
		t.Errorf("a biller approving a contract: %d %s", code, out)
	}
	if code, out := post("b", biller, "charges/"+charge, url.Values{"do": {"reduce"}, "amount": {"10.555"}, "why": {"Goodwill"}, "invoice": {inv}}); code != 400 {
		t.Errorf("a wrong amount: %d %s", code, out)
	}
	if code, out := post("b", biller, "charges/"+charge, url.Values{"do": {"reduce"}, "amount": {"10.50"}, "why": {"Goodwill"}, "invoice": {inv}}); code != 303 {
		t.Errorf("a credit: %d %s", code, out)
	}
	if code, out := post("b", biller, "facilities/aaa-n1/payments", url.Values{"amount": {"1,000.00"}, "date": {"2026-04-01"}, "reference": {"CHK 1"}}); code != 303 || !strings.Contains(out, "paid") {
		t.Errorf("a payment that fits: %d %s", code, out)
	}
	if code, out := post("b", biller, "trips/aaa-t2", url.Values{"field": {"purpose"}, "value": {"dialysis"}, "why": {"The clinic said so"}}); code != 303 {
		t.Errorf("an answer: %d %s", code, out)
	}
	for in, want := range map[string]int64{"125.5": 12550, "$1,250.05": 125005, "7": 700, "-5": -1, "1.234": -1, "": -1, "1e3": -1, "1.-5": -1} {
		got, err := cents(in)
		if err != nil {
			got = -1
		}
		if got != want {
			t.Errorf("%q was read as %d", in, got)
		}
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
	same := func(name, got string) {
		t.Helper()
		if compact(got) != compact(blocks[name]) {
			t.Errorf("%s in the README is not the real answer:\n%s", name, got)
		}
	}
	key := x.keys["AAA"]
	mine := func(name string) string { return strings.ReplaceAll(blocks[name], `"BAY"`, `"AAA"`) }
	_, out := x.api("POST", "/v1/feed", key, mine("feed"))
	same("taken", out)
	_, out = x.api("POST", "/v1/feed", key, strings.Replace(mine("feed"), `"doctor_visit"`, `"doctor"`, 1))
	same("problem", out)
	_, out = x.api("POST", "/v1/decide", key, blocks["facts"])
	same("verdict", out)
	_, out = x.api("GET", "/v1/events", key, "")
	var e struct{ Events []map[string]any }
	x.ok(json.Unmarshal([]byte(out), &e))
	if len(e.Events) != 1 {
		t.Fatal(out)
	}
	e.Events[0]["event_id"], e.Events[0]["at"] = "evt_ab12", "2026-03-10T15:00:00Z"
	got, _ := json.Marshal(map[string]any{"events": e.Events})
	same("events", string(got))
	// Every word a field may hold is in the README.
	text := string(b)
	for _, l := range [][]string{owes.PayerKinds, owes.Purposes, owes.PlaceKinds, owes.StayKinds, owes.DocumentKinds, desk.LevelList} {
		for _, w := range l {
			if !strings.Contains(text, "`"+w+"`") {
				t.Errorf("the README does not name %s", w)
			}
		}
	}
	rules := 0
	for _, r := range regexp.MustCompile(`(?:insurer|ask)\("(\w+)"|owed\([\w.]+, "(\w+)"|Rule: "(\w+)"`).FindAllStringSubmatch(read(t, "../owes/owes.go"), -1) {
		rules++
		if name := r[1] + r[2] + r[3]; !strings.Contains(text, "`"+name+"`") {
			t.Errorf("the README does not name the rule %s", name)
		}
	}
	if rules < 25 {
		t.Errorf("only %d rules were found in the code", rules)
	}
}

func read(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func compact(s string) string {
	var v any
	json.Unmarshal([]byte(s), &v) //nolint:errcheck // an empty answer differs
	b, _ := json.Marshal(v)
	return string(b)
}
