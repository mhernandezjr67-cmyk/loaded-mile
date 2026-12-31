package web

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/orders/desk"
	"loadedmile/orders/pass"
	"loadedmile/orders/scratch"
)

const key = "a-made-up-key-for-this-test-only"

type site struct {
	*testing.T
	s     *desk.Service
	url   string
	sign  ed25519.PrivateKey
	cedar string // the ID of the facility
	maple string
}

func (x *site) ok(err error) {
	x.Helper()
	if err != nil {
		x.Fatal(err)
	}
}

// A Monday. Everything in here happens in one moment.
var now = time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)

func open(t *testing.T) *site {
	x, ctx, dsn := &site{T: t}, context.Background(), scratch.DB(t)
	x.ok(desk.Migrate(ctx, dsn))
	var err error
	x.s, err = desk.Open(ctx, dsn, func() time.Time { return now })
	x.ok(err)
	x.s.Site = "https://orders.example"
	t.Cleanup(x.s.DB.Close)
	pub, sign, err := ed25519.GenerateKey(rand.Reader)
	x.ok(err)
	x.sign = sign
	srv := httptest.NewServer(New(x.s, pass.Keys{"k1": pub}, nil, key, true))
	t.Cleanup(srv.Close)
	x.url = srv.URL
	for _, id := range []string{"AAA", "BBB"} {
		if code, body := x.api("PUT", "/v1/agencies/"+id, key, `{"agency_id":"`+id+`","name":"Secret `+id+`","phone":"555-0100","dispatcher":"STF-1"}`); code != 200 {
			t.Fatal(code, body)
		}
		x.ok(x.s.SetPlaces(ctx, id, []desk.Place{{ID: "CEDAR", Name: "Cedar Grove", Kind: "nursing_home"}, {ID: "MAPLE", Name: "Maple Hill", Kind: "nursing_home"}, {ID: "RIVER", Name: "Riverside Dialysis", Kind: "dialysis"}, {ID: "EYE", Name: "Eye Doctors", Kind: "clinic"}}, []desk.Payer{{ID: "MCR", Name: "Medicare", Kind: "medicare"}}))
	}
	add := func(place string) string {
		code, h, _ := x.office(boss, "POST", "/office/AAA/facilities", url.Values{"place": {place}, "phone": {"555"}})
		if code != 303 {
			t.Fatal(place, code)
		}
		return regexp.MustCompile(`FAC-[A-Z2-7]+`).FindString(h.Get("Location"))
	}
	x.cedar, x.maple = add("CEDAR"), add("MAPLE")
	return x
}

var boss = map[string][]string{"AAA": {"bills.look", "bills.work", "people.manage"}}

var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (x *site) do(q *http.Request) (int, http.Header, string) {
	x.Helper()
	r, err := client.Do(q)
	x.ok(err)
	b, err := io.ReadAll(r.Body)
	x.ok(err)
	r.Body.Close() //nolint:errcheck // read
	return r.StatusCode, r.Header, string(b)
}

func (x *site) office(may map[string][]string, method, path string, f url.Values) (int, http.Header, string) {
	x.Helper()
	q, err := http.NewRequest(method, x.url+path, strings.NewReader(f.Encode()))
	x.ok(err)
	q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: Part, UserID: "u", Name: "Pat Person", May: may, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", x.sign))
	return x.do(q)
}

func (x *site) page(session, method, path string, f url.Values) (int, http.Header, string) {
	x.Helper()
	q, err := http.NewRequest(method, x.url+path, strings.NewReader(f.Encode()))
	x.ok(err)
	q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if session != "" {
		q.AddCookie(&http.Cookie{Name: cookie, Value: session})
	}
	return x.do(q)
}

func (x *site) api(method, path, with, body string) (int, string) {
	x.Helper()
	q, _ := http.NewRequest(method, x.url+path, strings.NewReader(body))
	q.Header.Set("Authorization", "Bearer "+with)
	code, _, out := x.do(q)
	return code, out
}

// person makes a login on the office's page and signs in with what the page shows.
func (x *site) person(facility, name, email, credential, leads string) string {
	x.Helper()
	code, _, body := x.office(boss, "POST", "/office/AAA/facilities/"+facility, url.Values{"name": {name}, "email": {email}, "credential": {credential}, "leads": {leads}})
	m := regexp.MustCompile(`class="mono">([^<]+)</b>`).FindAllStringSubmatch(body, 2)
	if code != 200 || len(m) != 2 {
		x.Fatal(code, body)
	}
	return x.signIn(email, m[0][1], m[1][1])
}

func (x *site) signIn(email, password, secret string) string {
	x.Helper()
	code, h, body := x.page("", "POST", "/signin", url.Values{"email": {email}, "password": {password}, "code": {desk.Code(secret, now)}})
	if code != 303 {
		x.Fatal(code, body)
	}
	c := (&http.Response{Header: h}).Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
		x.Errorf("the cookie is not guarded: %+v", c)
	}
	return c.Value
}

func ride() url.Values {
	return url.Values{"once": {rand.Text()}, "way": {"out"}, "place": {"RIVER"}, "day": {"2026-12-16"}, "pickup": {"09:00"}, "appointment": {"10:00"}, "back": {"time"}, "return": {"13:30"}, "reason": {"Dialysis <b>"}, "name": {"Ada Sample"}, "born": {"1940-02-03"}, "payer": {"MCR"},
		"sit": {"no"}, "up": {"no"}, "walk": {"no"}, "why": {"Stroke in January, cannot \"hold\" herself <upright>"}, "lives": {"here"}}
}

var found = func(re, body string) string {
	m := regexp.MustCompile(re).FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return html.UnescapeString(m[1])
}

// From the empty form to the physician's signature, with nothing but what the pages offer.
func TestThroughPages(t *testing.T) {
	x := open(t)
	nora := x.person(x.cedar, "Nora Sample", "nora@cedar.example", "RN", "yes")
	see := func(path string, words ...string) string {
		t.Helper()
		code, _, body := x.page(nora, "GET", path, nil)
		if code != 200 {
			t.Fatalf("%s answers %d", path, code)
		}
		for _, w := range words {
			if !strings.Contains(html.UnescapeString(body), w) {
				t.Errorf("%s does not say %q", path, w)
			}
		}
		return body
	}
	see("/", "No rides are ordered", "call 555-0100", "1 hour")
	form := see("/new", "Riverside Dialysis", "Can the patient sit in a wheelchair the whole way?")
	for _, w := range []string{"Medicare wants", "Medicare pays", "medically necessary", "confined", "qualif"} {
		if strings.Contains(form, w) {
			t.Errorf("the form coaches: %q", w)
		}
	}
	f := ride()
	f.Set("why", "Dialysis")
	code, _, body := x.page(nora, "POST", "/new", f)
	for _, w := range []string{`value="Dialysis &lt;b&gt;"`, `value="no" checked`, `value="09:00"`, `value="RIVER" selected`, "Describe the patient's condition"} {
		if !strings.Contains(strings.ReplaceAll(body, "&#39;", "'"), w) {
			t.Errorf("what was typed is gone: %s", w)
		}
	}
	if code != 400 {
		t.Fatal(code)
	}
	f = ride()
	_, h, _ := x.page(nora, "POST", "/new", f)
	at := h.Get("Location")
	if _, h, _ := x.page(nora, "POST", "/new", f); h.Get("Location") != at {
		t.Error("a form that is sent twice makes two orders")
	}
	body = see(at, "An ambulance", "Order this ride", "back at 1:30 PM", "Not ordered yet")
	if strings.Contains(body, "<upright>") {
		t.Error("typed text is not escaped")
	}
	see(at+"/edit", "Stroke in January", "2026-12-16")
	f.Set("version", "1")
	f.Set("need", "oxygen")
	if code, _, _ := x.page(nora, "POST", at+"/edit", f); code != 303 {
		t.Fatal(code)
	}
	if code, _, body := x.page(nora, "POST", at+"/order", url.Values{"version": {"1"}}); code != 409 || !strings.Contains(body, "Somebody changed this draft") {
		t.Fatal(code)
	}
	if code, _, _ := x.page(nora, "POST", at+"/order", url.Values{"version": {"2"}}); code != 303 {
		t.Fatal(code)
	}
	body = see(at, "Signature missing", "Goes to dispatch", "Sign it", "Oxygen that somebody else has to watch", "Ask the physician")
	st, sum := found(`name="statement" value="([^"]+)"`, body), found(`name="hash" value="([^"]+)"`, body)
	see(at+"/print", "Signature and letters behind the name", "Order 1001, Secret AAA")
	if code, _, body := x.page(nora, "POST", at+"/physician", url.Values{"statement": {st}, "name": {"Dana Sample"}, "credential": {"MD"}, "npi": {"1234567890"}, "email": {"dana@clinic.example"}}); code != 400 || !strings.Contains(body, `value="1234567890"`) {
		t.Error("a wrong NPI", code)
	}
	if code, _, _ := x.page(nora, "POST", at+"/physician", url.Values{"statement": {st}, "name": {"Dana Sample"}, "credential": {"MD"}, "npi": {"1234567893"}, "email": {"dana@clinic.example"}}); code != 303 {
		t.Fatal(code)
	}
	see(at, "Asked 1 time", "Dana Sample, MD, dana@clinic.example")
	_, out := x.api("GET", "/v1/events", key, "")
	link := found(`https://orders.example(/sign/[A-Za-z0-9_-]{43})`, out)
	if code, _, body = x.page("", "GET", link, nil); code != 200 || !strings.Contains(body, "Ada Sample") || strings.Contains(body, "Sign out") {
		t.Fatal(link, code)
	}
	if code, _, body = x.page("", "POST", link, url.Values{"do": {"sign"}, "agree": {"yes"}, "typed": {"D. Sample"}, "hash": {sum}}); code != 400 || !strings.Contains(body, "Type your name") {
		t.Error(code)
	}
	if code, _, body = x.page("", "POST", link, url.Values{"do": {"sign"}, "agree": {"yes"}, "typed": {"Dana Sample"}, "hash": {sum}}); code != 200 || !strings.Contains(body, "It is signed") {
		t.Fatal(code, body)
	}
	if code, _, body = x.page("", "GET", link, nil); code != 410 || strings.Contains(body, "Ada") {
		t.Error("the link still opens", code)
	}
	see(at, "Dana Sample, Physician (MD), signed it on December 14, 2026")
	see(at+"/print", "Electronically signed on", "Fingerprint")
	if code, _, _ := x.page(nora, "POST", at+"/cancel", url.Values{"why": {"Moved"}}); code != 303 {
		t.Error(code)
	}
	see("/", "Cancelled")
	see("/people", "Registered nurse", "manage people")
	x.page(nora, "POST", "/signout", nil)
	if code, h, _ := x.page(nora, "GET", "/new", nil); code != 303 || h.Get("Location") != "/" {
		t.Error("still signed in")
	}
}

func TestOffice(t *testing.T) {
	x := open(t)
	nora := x.person(x.cedar, "Nora Sample", "nora@cedar.example", "RN", "")
	_, h, _ := x.page(nora, "POST", "/new", ride())
	at := h.Get("Location")
	x.page(nora, "POST", at+"/order", url.Values{"version": {"1"}})
	id := strings.TrimPrefix(at, "/orders/")
	code, _, body := x.office(boss, "GET", "/office/AAA", nil)
	if code != 200 || !strings.Contains(body, "Ada Sample") || !strings.Contains(body, "Cedar Grove") {
		t.Fatal(code)
	}
	_, _, body = x.office(boss, "GET", "/office/AAA/orders/"+id, nil)
	st := found(`name="statement" value="([^"]+)"`, body)
	f := url.Values{"statement": {st}, "name": {"Nora Sample"}, "credential": {"RN"}, "on": {"2026-12-14"}, "employer": {"facility"}}
	if code, _, body := x.office(boss, "POST", "/office/AAA/orders/"+id+"/paper", f); code != 409 || !strings.Contains(body, "first hand") || !strings.Contains(body, `value="Nora Sample"`) {
		t.Error(code)
	}
	if code, _, _ := x.office(boss, "POST", "/office/AAA/orders/"+id+"/try", url.Values{"statement": {st}, "how": {"fax"}, "whom": {"Dana Sample"}, "note": {"Sent, no answer"}}); code != 303 {
		t.Error(code)
	}
	f.Set("firsthand", "yes")
	f.Set("whynot", "In surgery today")
	f.Set("physician", "Dana Sample")
	if code, _, body := x.office(boss, "POST", "/office/AAA/orders/"+id+"/paper", f); code != 303 {
		t.Error(code, body)
	}
	if code, _, body := x.office(boss, "GET", "/office/AAA/orders/"+id+"?done=paper", nil); code != 200 || !strings.Contains(body, "signed on paper") || !strings.Contains(body, "on file") {
		t.Error(code, body)
	}
	if code, _, body := x.office(boss, "POST", "/office/AAA/settings", url.Values{"phone": {"555-0199"}, "dispatcher": {"STF-2"}, "dispatch_id": {"AAA"}, "notice": {"x"}}); code != 400 || !strings.Contains(body, "555-0199") {
		t.Error(code)
	}
	if code, _, _ := x.office(boss, "POST", "/office/AAA/settings", url.Values{"phone": {"555-0199"}, "dispatcher": {"STF-2"}, "dispatch_id": {"AAA"}, "notice": {"120"}}); code != 303 {
		t.Error(code)
	}
	if _, out := x.api("GET", "/v1/agencies/AAA", key, ""); !strings.Contains(out, `"notice_minutes":120`) || !strings.Contains(out, "STF-2") {
		t.Error(out)
	}
	if code, _, _ := x.office(boss, "POST", "/office/AAA/facilities/"+x.cedar+"/active", url.Values{"active": {"no"}}); code != 303 {
		t.Error(code)
	}
	if _, _, body := x.page(nora, "GET", "/", nil); strings.Contains(body, "Order a ride</a>") {
		t.Error("a closed facility can still order")
	}
}

// Every address, tried by everybody who may not.
func TestWhoMay(t *testing.T) {
	x := open(t)
	nora, mia := x.person(x.cedar, "Nora Sample", "nora@cedar.example", "RN", ""), x.person(x.maple, "Mia Sample", "mia@maple.example", "LPN", "yes")
	_, h, _ := x.page(nora, "POST", "/new", ride())
	at := h.Get("Location")
	x.page(nora, "POST", at+"/order", url.Values{"version": {"1"}})
	id := strings.TrimPrefix(at, "/orders/")
	_, _, body := x.page(nora, "GET", at, nil)
	st, sum := found(`name="statement" value="([^"]+)"`, body), found(`name="hash" value="([^"]+)"`, body)
	form := ride()
	for k, v := range map[string]string{"statement": st, "hash": sum, "typed": "Mia Sample", "agree": "yes", "employer": "facility", "firsthand": "yes", "whynot": "In surgery", "physician": "Dana Sample", "version": "1", "email": "x@x.example", "credential": "RN", "npi": "1234567893", "on": "2026-12-14", "how": "fax", "whom": "Dana", "note": "Nothing", "place": "EYE", "active": "no", "phone": "5551", "notice": "9", "id": "x"} {
		form.Set(k, v)
	}
	src, err := os.ReadFile("web.go")
	x.ok(err)
	n := 0
	for _, m := range regexp.MustCompile(`"((?:GET|POST) /[^"]*)": w\.`).FindAllStringSubmatch(string(src), -1) {
		method, path, _ := strings.Cut(m[1], " ")
		path = strings.NewReplacer("{id}", id, "{facility}", x.cedar).Replace(path)
		n++
		if strings.HasPrefix(path, "/office") {
			for _, agency := range []string{"AAA", "BBB"} {
				p := strings.Replace(path, "{agency}", agency, 1)
				for name, may := range map[string]map[string][]string{"nobody": nil, "the other agency's boss": {map[string]string{"AAA": "BBB", "BBB": "AAA"}[agency]: boss["AAA"]}} {
					if code, _, body := x.office(may, method, p, form); code != 404 || strings.Contains(body, "Secret") || strings.Contains(body, "Ada") {
						t.Errorf("%s at %s %s: %d", name, method, p, code)
					}
				}
				q, _ := http.NewRequest(method, x.url+p, strings.NewReader(form.Encode()))
				if code, _, body := x.do(q); code != 401 && code != 403 || strings.Contains(body, "Secret") {
					t.Errorf("without a pass at %s %s: %d", method, p, code)
				}
			}
			reader := map[string][]string{"AAA": {"bills.look"}}
			if code, _, _ := x.office(reader, method, strings.Replace(path, "{agency}", "AAA", 1), form); method == "POST" && code != 403 && code != 404 {
				t.Errorf("somebody who only reads at %s %s: %d", method, path, code)
			}
			continue
		}
		if code, h, body := x.page("", method, path, form); code != 303 || h.Get("Location") != "/" || strings.Contains(body, "Ada") {
			t.Errorf("without signing in at %s %s: %d", method, path, code)
		}
		if strings.Contains(path, id) {
			if code, _, body := x.page(mia, method, path, form); code != 404 || strings.Contains(body, "Ada") {
				t.Errorf("another facility at %s %s: %d", method, path, code)
			}
		}
	}
	if n < 25 {
		t.Error("only", n, "addresses")
	}
	for _, p := range [][2]string{{"GET", "/people"}, {"POST", "/people"}, {"POST", "/people/remove"}} {
		if code, _, _ := x.page(nora, p[0], p[1], form); code != 403 {
			t.Errorf("somebody who does not lead at %v: %d", p, code)
		}
	}
	for _, p := range [][2]string{{"GET", "/v1/agencies/AAA"}, {"PUT", "/v1/agencies/AAA"}, {"GET", "/v1/events"}, {"POST", "/v1/agencies/AAA/events/x/ack"}} {
		for _, k := range []string{"", "short", key + "x"} {
			if code, _ := x.api(p[0], p[1], k, "{}"); code != 401 {
				t.Errorf("%v opens with %q: %d", p, k, code)
			}
		}
	}
	if code, _ := x.api("POST", "/v1/agencies/AAA/events/x/ack", key, ""); code != 404 {
		t.Error(code)
	}
	shut := httptest.NewServer(New(x.s, nil, nil, "short", false))
	defer shut.Close()
	q, _ := http.NewRequest("GET", shut.URL+"/v1/events", nil)
	q.Header.Set("Authorization", "Bearer short")
	if code, _, _ := x.do(q); code != 401 {
		t.Error("a short key opens the door")
	}
	q, _ = http.NewRequest("GET", shut.URL+"/office", nil)
	if code, _, body := x.do(q); code != 403 || strings.Contains(body, "Secret") {
		t.Error("without the sign-in and without the demo the office opens", code)
	}
	// Another site cannot press a button here.
	q, _ = http.NewRequest("POST", x.url+at+"/cancel", strings.NewReader("why=Because"))
	q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	q.Header.Set("Origin", "https://evil.example")
	q.Header.Set("Sec-Fetch-Site", "cross-site")
	q.AddCookie(&http.Cookie{Name: cookie, Value: nora})
	if code, _, _ := x.do(q); code != 403 {
		t.Error("another site can cancel a ride:", code)
	}
}

func TestOddText(t *testing.T) {
	x := open(t)
	nora := x.person(x.cedar, "Nora Sample", "nora@cedar.example", "RN", "yes")
	_, h, _ := x.page(nora, "POST", "/new", ride())
	at := h.Get("Location")
	x.page(nora, "POST", at+"/order", url.Values{"version": {"1"}})
	_, _, body := x.page(nora, "GET", at, nil)
	st, sum := found(`name="statement" value="([^"]+)"`, body), found(`name="hash" value="([^"]+)"`, body)
	office := "/office/AAA/orders/" + strings.TrimPrefix(at, "/orders/")
	odd := []string{"\x00", "a\x00b", "\xff", "\xed\xa0\x80", "", "-1", "99999999999999999999", "NaN", "9999-12-31", "0000-00-00", "0001-01-01", "2026-02-30", "25:61", "<script>x", "%", "../..", strings.Repeat("9", 400), strings.Repeat("ü", 70000), "2026-12-16T09:00", "\u202egnp"}
	good := map[string]url.Values{"/new": ride(), at + "/sign": {"statement": {st}, "hash": {sum}, "typed": {"Nora Sample"}, "agree": {"yes"}, "employer": {"facility"}, "firsthand": {"yes"}, "whynot": {"In surgery"}, "physician": {"Dana"}},
		at + "/refuse": {"statement": {"x"}, "why": {"Not right"}}, at + "/physician": {"statement": {st}, "name": {"Dana Sample"}, "credential": {"MD"}, "npi": {"1234567893"}, "email": {"d@d.example"}}, at + "/ask": {"statement": {st}, "physician": {"x"}}, at + "/order": {"version": {"1"}},
		"/people": {"name": {"Lou Sample"}, "email": {"lou@lou.example"}, "credential": {"RN"}, "leads": {"yes"}}, "/people/remove": {"id": {"x"}}, "/signin": {"email": {"nora@cedar.example"}, "password": {"x"}, "code": {"123456"}}, "/sign/" + strings.Repeat("x", 43): {"do": {"sign"}, "typed": {"x"}, "hash": {"x"}, "why": {"Not right"}},
		office + "/paper": {"statement": {st}, "name": {"Nora Sample"}, "credential": {"RN"}, "on": {"2026-12-14"}, "employer": {"facility"}, "firsthand": {"yes"}, "physician": {"Dana"}}, office + "/try": {"statement": {st}, "how": {"fax"}, "whom": {"Dana"}, "note": {"Nothing"}},
		"/office/AAA/settings": {"phone": {"555"}, "dispatcher": {"S"}, "dispatch_id": {"AAA"}, "notice": {"60"}}, "/office/AAA/facilities": {"place": {"x"}, "phone": {"5"}}, "/office/AAA/facilities/" + x.cedar: {"name": {"Lou Sample"}, "email": {"lou2@lou.example"}, "credential": {"RN"}}}
	series := ride()
	series["weekday"], series["until"] = []string{"3"}, []string{"2026-12-30"}
	series.Set("name", "Bo Sample")
	n := 0
	try := func(path string, f url.Values, what string) {
		t.Helper()
		n++
		var code int
		var body string
		if strings.HasPrefix(path, "/office") {
			code, _, body = x.office(boss, "POST", path, f)
		} else {
			code, _, body = x.page(nora, "POST", path, f)
		}
		if code >= 500 || strings.Contains(body, "<script>x") {
			t.Errorf("%s with %.80q answers %d", path, what, code)
		}
	}
	for path, form := range good {
		forms := []url.Values{form}
		if path == "/new" {
			forms = append(forms, series)
		}
		for _, form := range forms {
			for k := range form {
				for _, v := range odd {
					f := url.Values{}
					for a, b := range form {
						f[a] = b
					}
					f.Set(k, v)
					try(path, f, k+"="+v)
					f[k] = []string{form.Get(k), v}
					try(path, f, k+" and "+v)
				}
			}
		}
	}
	for _, v := range odd {
		if len(v) > 1000 {
			continue
		}
		for _, p := range []string{"/orders/%s", "/orders/%s/edit", "/orders/%s/print", "/sign/%s", "/office/%s", "/office/AAA/orders/%s", "/office/AAA/facilities/%s", "/office/%s/settings", "/office/AAA?done=%s"} {
			n++
			p = strings.Replace(p, "%s", url.PathEscape(v), 1)
			var code int
			if strings.HasPrefix(p, "/office") {
				code, _, _ = x.office(boss, "GET", p, nil)
			} else {
				code, _, _ = x.page(nora, "GET", p, nil)
			}
			if code >= 500 {
				t.Errorf("%s answers %d", p, code)
			}
		}
	}
	for k, old := range map[string]any{"agency_id": "AAA", "name": "Secret AAA", "timezone": "America/Chicago", "phone": "555", "dispatch_id": "AAA", "dispatcher": "S", "notice_minutes": 60} {
		for _, v := range []any{nil, "", "a\x00b", "\xff", -1, int64(9223372036854775807), 1.5, true, []int{1}, "Local", "../etc", strings.Repeat("x", 5000)} {
			a := map[string]any{"agency_id": "AAA", "name": "Secret AAA", "phone": "555"}
			a[k] = v
			b, _ := json.Marshal(a)
			n++
			if code, out := x.api("PUT", "/v1/agencies/AAA", key, string(b)); code >= 500 {
				t.Errorf("%s was %v and is %v: %d %s", k, old, v, code, out)
			}
		}
	}
	for _, p := range []string{"/", "/new", at, "/people"} {
		if code, _, _ := x.page(nora, "GET", p, nil); code != 200 {
			t.Errorf("%s answers %d afterwards", p, code)
		}
	}
	for _, p := range []string{"/office", "/office/AAA", office, "/office/AAA/settings"} {
		if code, _, _ := x.office(boss, "GET", p, nil); code != 200 {
			t.Errorf("%s answers %d afterwards", p, code)
		}
	}
	t.Logf("%d odd requests", n)
}

// gate.json is ready to be copied into access/gate/parts.json, and names every address this part has.
func TestGateList(t *testing.T) {
	var list map[string]struct {
		Routes []struct{ On string }
		Closed map[string]string
	}
	raw, err := os.ReadFile("../gate.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	var have []string
	for _, r := range list[Part].Routes {
		have = append(have, r.On)
	}
	for k := range list[Part].Closed {
		have = append(have, k)
	}
	n := 0
	for _, file := range []string{"web.go", "office.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`"((?:GET|POST|PUT) /[^"]*)"`).FindAllStringSubmatch(string(src), -1) {
			if _, path, _ := strings.Cut(m[1], " "); strings.HasPrefix(path, "/v1/") {
				continue
			}
			if n++; !slices.Contains(have, m[1]) {
				t.Errorf("gate.json does not name %s", m[1])
			}
		}
	}
	if n+1 != len(have) { // and /v1/ as a whole
		t.Errorf("%d addresses in the code and %d in gate.json", n, len(have))
	}
}

// The examples in the README are what the program takes and gives.
func TestReadme(t *testing.T) {
	x := open(t)
	raw, err := os.ReadFile("../README.md")
	x.ok(err)
	l := regexp.MustCompile("(?s)```json\n(.*?)\n```").FindAllStringSubmatch(string(raw), -1)
	if len(l) != 2 {
		t.Fatal(len(l), "examples")
	}
	names := func(s string) string {
		return strings.Join(regexp.MustCompile(`"([a-z_]+)":`).FindAllString(s, -1), " ")
	}
	code, out := x.api("PUT", "/v1/agencies/AAA", key, l[0][1])
	var a, b any
	x.ok(json.Unmarshal([]byte(l[0][1]), &a))
	x.ok(json.Unmarshal([]byte(out), &b))
	if code != 200 || !reflect.DeepEqual(a, b) {
		t.Errorf("%d %s", code, out)
	}
	nora := x.person(x.cedar, "Nora Sample", "nora@cedar.example", "RN", "")
	_, h, _ := x.page(nora, "POST", "/new", ride())
	at := h.Get("Location")
	x.page(nora, "POST", at+"/order", url.Values{"version": {"1"}})
	_, _, body := x.page(nora, "GET", at, nil)
	st, sum := found(`name="statement" value="([^"]+)"`, body), found(`name="hash" value="([^"]+)"`, body)
	if code, _, body := x.page(nora, "POST", at+"/sign", url.Values{"statement": {st}, "hash": {sum}, "typed": {"Nora Sample"}, "agree": {"yes"}, "employer": {"facility"}, "firsthand": {"yes"}, "whynot": {"In surgery"}, "physician": {"Dana Sample"}}); code != 303 {
		t.Fatal(code, body)
	}
	x.ok(x.s.Filed(t.Context(), "AAA", st, "PCS-1"))
	_, out = x.api("GET", "/v1/events", key, "")
	if got, want := names(out[:strings.Index(out, `"body"`)+7]), names(l[1][1][:strings.Index(l[1][1], `"body"`)+7]); got != want {
		t.Errorf("%s, and in the README %s", got, want)
	}
	row := regexp.MustCompile("(?m)^\\| `statement_signed` \\|(.*)$").FindStringSubmatch(string(raw))[1]
	var in struct {
		Events []struct{ Body map[string]any }
	}
	x.ok(json.Unmarshal([]byte(out), &in))
	for k := range in.Events[len(in.Events)-1].Body {
		if !strings.Contains(row, "`"+k+"`") {
			t.Errorf("the README does not name %s", k)
		}
	}
}
