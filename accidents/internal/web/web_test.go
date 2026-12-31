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

	"loadedmile/accidents/internal/desk"
	"loadedmile/accidents/internal/pass"
	"loadedmile/accidents/internal/pays"
	"loadedmile/accidents/internal/scratch"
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
		x.ok(x.s.AddAgency(ctx, desk.Agency{ID: id, Name: id + " EMS", Address: "1 Station Rd, Tyler, TX 75701", Phone: "903-555-0100"}))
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

// fill gives an agency an accident with a lien at the clerk, an offer that waits, and a trip nobody has explained.
func fill(x *site, agency, patient string) (cid, lien, offer string) {
	x.Helper()
	tag, ctx := strings.ToLower(agency), context.Background()
	yes := pays.Cover{Has: "yes", Name: "Insurer of " + patient, Address: "PO Box 1", Claim: "C-1"}
	bill := pays.Trip{ServiceDate: "2026-03-08", ServiceTime: "14:00", State: "TX", County: "Smith", ChargeCents: 180000, OpenCents: 180000, Health: pays.Health{Kind: "none"}}
	f := desk.Feed{MessageID: "m1", AgencyID: agency, Trips: []desk.Trip{
		{TripID: tag + "-t1", Version: 1, PatientID: "p1", Patient: patient, Address: "5 Elm St", Clues: pays.Clues{Call: "traffic_accident"}, Accident: pays.Accident{AtWork: "no", Auto: pays.Cover{Has: "no"}, Fault: "other", OtherName: "Driver of " + patient, Liable: yes}, Bill: bill},
		{TripID: tag + "-t2", Version: 1, PatientID: "p2", Patient: patient, Address: "6 Elm St", Clues: pays.Clues{Call: "fall"}, Bill: bill},
		{TripID: tag + "-t3", Version: 1, PatientID: "p3", Patient: patient, Address: "7 Elm St", Clues: pays.Clues{Codes: []string{"I10"}}, Bill: bill}}}
	b, _ := json.Marshal(f)
	if code, out := x.api("POST", "/v1/feed", x.keys[agency], string(b)); code != 200 {
		x.Fatalf("%d %s", code, out)
	}
	one := &desk.Who{ID: "s1", Name: "S1", May: map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}}
	cid, err := x.s.CaseOf(ctx, one, agency, tag+"-t1")
	x.ok(err)
	v, err := x.s.Case(ctx, one, agency, cid)
	x.ok(err)
	lien = v.Liens[0].ID
	x.ok(x.s.SignLien(ctx, one, agency, lien))
	x.ok(x.s.RecordLien(ctx, one, agency, lien, "2026-03-10", "I-1", "2026-03-10"))
	offer, err = x.s.Propose(ctx, one, agency, cid, "Insurer of "+patient, 90000, "forgive", "Their limit is used up")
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
	if code, _, _ := x.do("u", "POST", "/a/AAA/liens/x", owner, nil, func(_ *pass.Pass, q *http.Request) {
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
	cid, lien, offer := fill(x, "BBB", "Secretname Bravo")
	a, b := map[string][]string{"AAA": owner["*"]}, map[string][]string{"BBB": owner["*"]}
	for _, p := range []string{"", "cases?state=all", "cases/" + cid, "liens/" + lien, "trips/bbb-t3", "log"} {
		path, query, _ := strings.Cut(p, "?")
		get := func(may map[string][]string, agency string) (int, string) {
			code, body, _ := x.do("u", "GET", "/a/"+agency+"/"+path+"?"+query, may, nil, nil)
			return code, body
		}
		if code, body := get(b, "BBB"); code != 200 || !strings.Contains(body, "BBB EMS") {
			t.Errorf("BBB's own page %q answers %d, so the next check proves nothing", p, code)
		}
		if code, body := get(a, "BBB"); code != 404 || strings.Contains(body, "Bravo") || strings.Contains(body, "BBB EMS") {
			t.Errorf("AAA at /a/BBB/%s got %d", p, code)
		}
		if code, body := get(a, "AAA"); strings.Contains(body, "Bravo") || strings.Contains(p, "/") && code != 404 {
			t.Errorf("AAA at /a/AAA/%s got %d", p, code)
		}
		if code, body := get(nil, "BBB"); code != 404 || strings.Contains(body, "Bravo") {
			t.Errorf("someone without agencies at /a/BBB/%s got %d", p, code)
		}
	}
	for path, form := range map[string]url.Values{
		"trips/bbb-t2":             {"field": {"at_work"}, "value": {"no"}, "why": {"Trying to change it"}},
		"liens/" + lien:            {"do": {"end"}, "why": {"Trying to change it"}},
		"offers/" + offer:          {"do": {"approve"}},
		"cases/" + cid + "/offers": {"from": {"X"}, "amount": {"5"}, "rest": {"forgive"}, "why": {"Trying to change it"}},
	} {
		for _, at := range []string{"AAA", "BBB"} {
			if code, _, _ := x.do("u", "POST", "/a/"+at+"/"+path, a, form, nil); code != 404 {
				t.Errorf("AAA posting to /a/%s/%s got %d", at, path, code)
			}
		}
	}
	f, _ := json.Marshal(desk.Feed{MessageID: "x", AgencyID: "BBB"})
	for _, c := range []struct {
		method, path, key, body string
		want                    int
	}{{"POST", "/v1/feed", x.keys["AAA"], string(f), 403}, {"POST", "/v1/feed", "", string(f), 401}, {"GET", "/v1/events", "lma_wrong", "", 401}, {"POST", "/v1/events/pays-bbb-t1-1/ack", x.keys["AAA"], "", 404}, {"POST", "/v1/decide", "", "{}", 401}} {
		if code, _ := x.api(c.method, c.path, c.key, c.body); code != c.want {
			t.Errorf("%s %s answers %d, should be %d", c.method, c.path, code, c.want)
		}
	}
	if _, out := x.api("GET", "/v1/events", x.keys["AAA"], ""); strings.Contains(out, "bbb-") || strings.Contains(out, "Bravo") {
		t.Error("AAA's key reads BBB's events")
	}
}

// One accident from the first question to the end of the lien, only with what the pages offer.
func TestThroughPages(t *testing.T) {
	x := open(t)
	cid, lien, offer := fill(x, "AAA", "Pat Sample")
	look := map[string][]string{"AAA": {"bills.look"}}
	work := map[string][]string{"AAA": {"bills.look", "bills.work"}}
	page := func(path string) string {
		x.Helper()
		code, body, h := x.do("u1", "GET", path, owner, nil, nil)
		if code == 303 {
			to, _, _ := strings.Cut(h.Get("Location"), "?")
			code, body, _ = x.do("u1", "GET", to, owner, nil, nil)
		}
		if code != 200 {
			x.Fatalf("%s answers %d: %.300s", path, code, body)
		}
		return body
	}
	send := func(who, path string, may map[string][]string, want int, form ...string) string {
		x.Helper()
		f := url.Values{}
		for i := 0; i < len(form); i += 2 {
			f.Set(form[i], form[i+1])
		}
		code, body, _ := x.do(who, "POST", path, may, f, nil)
		if code != want {
			x.Fatalf("%s %v answers %d, should be %d: %s", path, f, code, want, regexp.MustCompile(`role="alert">[^<]*`).FindString(body))
		}
		return body
	}
	has := func(path string, words ...string) {
		x.Helper()
		body := page(path)
		for _, w := range words {
			if !strings.Contains(body, w) {
				x.Errorf("%s does not say %q", path, w)
			}
		}
	}
	has("/a/AAA/", "Pat Sample", "$900.00", "Tell the patient about our lien", "By Mar 17, 2026")
	has("/a/AAA/cases/"+cid, "Claim against the other side", "Texas Property Code 55.002", "good for $1,000.00")
	send("u9", "/a/AAA/trips/aaa-t2", look, 403, "field", "at_work", "value", "no", "why", "The patient called")
	send("u3", "/a/AAA/trips/aaa-t2", work, 400, "field", "at_work", "value", "no", "why", "")
	send("u3", "/a/AAA/trips/aaa-t2", work, 303, "field", "at_work", "value", "no", "why", "The patient called")
	send("u3", "/a/AAA/trips/aaa-t2", work, 303, "field", "place", "value", "own_home", "why", "The patient called")
	send("u3", "/a/AAA/trips/aaa-t2", work, 303, "field", "fault", "value", "nobody", "why", "The patient called")
	has("/a/AAA/trips/aaa-t2", "No insurance is known, so the patient owes.", "At the patient&#39;s own home", "The patient called")
	has("/a/AAA/trips/aaa-t3", "no accident")
	send("u3", "/a/AAA/trips/aaa-t3", work, 303, "field", "happened", "value", "yes", "why", "The crew called back")
	has("/a/AAA/trips/aaa-t3", "Did it happen while working?")
	send("s1", "/a/AAA/offers/"+offer, owner, 409, "do", "approve") // the one who wrote it down
	send("u3", "/a/AAA/offers/"+offer, work, 403, "do", "approve")
	send("u2", "/a/AAA/offers/"+offer, owner, 303, "do", "approve")
	has("/a/AAA/", "Agreed, and not paid yet")
	send("u3", "/a/AAA/liens/"+lien, work, 303, "do", "told", "on", "2026-03-10")
	has("/a/AAA/liens/"+lien, "Notice of an emergency medical services lien", "Smith County, Texas", "Driver of Pat Sample", "It does not attach to real property you own")
	send("u3", "/a/AAA/liens/"+lien, work, 403, "do", "end", "why", "We were paid today")
	send("u2", "/a/AAA/liens/"+lien, owner, 303, "do", "end", "why", "We were paid today")
	send("u3", "/a/AAA/liens/"+lien, work, 303, "do", "ended", "on", "2026-03-10")
	has("/a/AAA/liens/"+lien, "It ended on Mar 10, 2026", "Release of an emergency medical services lien")
	send("u3", "/a/AAA/liens/"+lien, work, 409, "do", "ended", "on", "2026-03-10")
	if code, _, _ := x.do("u3", "GET", "/a/AAA/log", work, nil, nil); code != 403 {
		t.Errorf("a biller reads the log: %d", code)
	}
	has("/a/AAA/log", "opened an accident", "approved an offer", "signed the end of a lien")
}

// gate.json is ready to be copied into access/gate/parts.json, and names every address this part has.
func TestGateList(t *testing.T) {
	var list map[string]struct {
		Routes []struct{ On string }
		Closed map[string]string
	}
	if err := json.Unmarshal([]byte(read(t, "../../gate.json")), &list); err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, r := range list["accidents"].Routes {
		have[strings.ReplaceAll(r.On, "{trip_id}", "{id}")] = true
	}
	found := regexp.MustCompile(`"((?:GET|POST) /[^"]*)"`).FindAllStringSubmatch(read(t, "web.go"), -1)
	n := 0
	for _, m := range found {
		_, path, _ := strings.Cut(m[1], " ")
		if strings.HasPrefix(path, "/v1/") || list["accidents"].Closed[m[1]] != "" {
			continue
		}
		n++
		if !have[m[1]] {
			t.Errorf("gate.json does not name %s", m[1])
		}
	}
	if n != len(have) {
		t.Errorf("%d addresses in the code and %d in gate.json", n, len(have))
	}
}

func TestReadme(t *testing.T) {
	x := open(t)
	text := read(t, "../../README.md")
	blocks := map[string]string{}
	for _, m := range regexp.MustCompile("(?s)<!-- (\\w+) -->\n```json\n(.*?)```").FindAllStringSubmatch(text, -1) {
		blocks[m[1]] = m[2]
	}
	same := func(name, got string) {
		t.Helper()
		if dir := os.Getenv("SHOW"); dir != "" {
			x.ok(os.WriteFile(dir+"/"+name, []byte(got), 0o600))
		}
		if compact(got) != compact(blocks[name]) {
			t.Errorf("%s in the README is not the real answer:\n%s", name, got)
		}
	}
	key := x.keys["AAA"]
	mine := strings.ReplaceAll(blocks["feed"], `"BAY"`, `"AAA"`)
	_, out := x.api("POST", "/v1/feed", key, mine)
	same("taken", out)
	_, out = x.api("POST", "/v1/feed", key, strings.Replace(mine, `"kind": "medicare"`, `"kind": "medicair"`, 1))
	same("problem", out)
	_, out = x.api("POST", "/v1/decide", key, blocks["ask"])
	same("answer", out)
	_, out = x.api("GET", "/v1/events", key, "")
	var e struct{ Events []map[string]any }
	x.ok(json.Unmarshal([]byte(out), &e))
	if len(e.Events) != 1 {
		t.Fatal(out)
	}
	e.Events[0]["body"].(map[string]any)["case_id"] = "acc_12ab" // made from the agency's name, which differs here
	b, _ := json.Marshal(map[string]any{"events": e.Events})
	same("events", string(b))
	// Every word a field may hold is in the README.
	for _, l := range [][]string{pays.Kinds, pays.Places, pays.Roles, pays.Faults, pays.HealthKinds, pays.BillKinds, pays.Statuses, pays.Reasons, pays.Calls, pays.States} {
		for _, w := range l {
			if !strings.Contains(text, "`"+w+"`") {
				t.Errorf("the README does not name %s", w)
			}
		}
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
