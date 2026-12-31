package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/costs/desk"
	"loadedmile/costs/pass"
	"loadedmile/costs/scratch"
)

const key = "a-made-up-key-for-this-test-only"

type site struct {
	*testing.T
	s    *desk.Service
	url  string
	sign ed25519.PrivateKey
}

func (x *site) ok(err error) {
	x.Helper()
	if err != nil {
		x.Fatal(err)
	}
}

func open(t *testing.T) *site {
	x, ctx, dsn := &site{T: t}, context.Background(), scratch.DB(t)
	x.ok(desk.Migrate(ctx, dsn))
	var err error
	x.s, err = desk.Open(ctx, dsn, func() time.Time { return time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC) })
	x.ok(err)
	t.Cleanup(x.s.DB.Close)
	pub, sign, err := ed25519.GenerateKey(rand.Reader)
	x.ok(err)
	x.sign = sign
	srv := httptest.NewServer(New(x.s, pass.Keys{"k1": pub}, nil, key))
	t.Cleanup(srv.Close)
	x.url = srv.URL
	for _, id := range []string{"AAA", "BBB"} {
		x.want("PUT", "/v1/agencies/"+id, `{"agency_id":"`+id+`","name":"Secret `+id+`","owner":"nonprofit"}`, 200)
		var trips []string
		for i := range 24 {
			contract, level := "", "A0428"
			if i < 12 {
				contract = "Oak Hospital"
			}
			if i == 23 {
				level = ""
			}
			trips = append(trips, fmt.Sprintf(`{"trip_id":"%s-%d","version":1,"service_date":"2026-11-%02d","pool":"planned","level":"%s","minutes":60,"miles_tenths":%d,"payer":"Medicare","contract":"%s","charge_cents":80000,"paid_cents":30000}`, id, i, i+1, level, 50+i, contract))
		}
		x.want("POST", "/v1/agencies/"+id+"/trips", `{"trips":[`+strings.Join(trips, ",")+`]}`, 200)
		x.want("POST", "/v1/agencies/"+id+"/duties", `{"duties":[{"duty_id":"d","version":1,"date":"2026-11-01","pool":"planned","minutes":2880}]}`, 200)
		x.want("POST", "/v1/agencies/"+id+"/costs", `{"source":"ledger","costs":[{"cost_id":"pay","version":1,"kind":"crew_pay","cents":300000,"month":"2026-11"},{"cost_id":"tax","version":1,"kind":"crew_benefits","cents":60000,"month":"2026-11"},{"cost_id":"amb","version":1,"kind":"ambulance","cents":8400000,"month":"2026-01","months":84},{"cost_id":"sup","version":1,"kind":"medical_supplies","cents":20000,"month":"2026-11"}]}`, 200)
	}
	return x
}

func (x *site) want(method, path, body string, code int) string {
	x.Helper()
	got, out := x.api(method, path, key, body)
	if got != code {
		x.Fatalf("%s %s answers %d, should be %d: %s", method, path, got, code, out)
	}
	return out
}

func (x *site) send(may map[string][]string, method, path, kind string, body []byte) (int, string) {
	x.Helper()
	q, err := http.NewRequest(method, x.url+path, bytes.NewReader(body))
	x.ok(err)
	q.Header.Set("Content-Type", kind)
	q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: Part, UserID: "u", Name: "Pat Person", May: may, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", x.sign))
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := c.Do(q)
	x.ok(err)
	return x.read(r)
}

func (x *site) do(may map[string][]string, method, path string, form url.Values) (int, string) {
	x.Helper()
	return x.send(may, method, path, "application/x-www-form-urlencoded", []byte(form.Encode()))
}

func (x *site) read(r *http.Response) (int, string) {
	b, err := io.ReadAll(r.Body)
	x.ok(err)
	r.Body.Close() //nolint:errcheck // read
	return r.StatusCode, string(b)
}

func (x *site) api(method, path, with, body string) (int, string) {
	x.Helper()
	q, _ := http.NewRequest(method, x.url+path, strings.NewReader(body))
	q.Header.Set("Authorization", "Bearer "+with)
	r, err := http.DefaultClient.Do(q)
	x.ok(err)
	return x.read(r)
}

var boss = map[string][]string{"AAA": {"people.manage"}}

// A manager's whole way: the question, a mistake, the cost, the approval, the price, all with what the pages offer.
func TestThroughPages(t *testing.T) {
	x := open(t)
	m := "/a/AAA/m/2026-11"
	see := func(path string, words ...string) string {
		t.Helper()
		code, body := x.do(boss, "GET", path, nil)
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
	body := see(m, "1 question", "Fuel: nothing is written down", "ledger", "Of $84,000.00 for 84 months from January 2026.")
	once := regexp.MustCompile(`name="once" value="([A-Z2-7]+)"`).FindStringSubmatch(body)[1]
	f := url.Values{"once": {once}, "kind": {"fuel"}, "amount": {"twelve"}, "note": {"Card <b>1</b>"}, "months": {"1"}, "share": {"100"}}
	if code, body := x.do(boss, "POST", m+"/costs", f); code != 400 || !strings.Contains(body, `value="twelve"`) || !strings.Contains(body, "Card &lt;b&gt;1") || !strings.Contains(body, once) || !strings.Contains(html.UnescapeString(body), `"twelve" is not an amount in dollars.`) {
		t.Fatal("what was typed is gone", code)
	}
	f.Set("amount", "$220.00")
	for range 2 { // sent twice, counted once
		if code, _ := x.do(boss, "POST", m+"/costs", f); code != 303 {
			t.Fatal(code)
		}
	}
	body = see(m, "Ready to approve", "$220.00", "$5,020.00")
	seen := regexp.MustCompile(`name="seen" value="([0-9a-f]+)"`).FindStringSubmatch(body)[1]
	if code, body := x.do(boss, "POST", m+"/approve", url.Values{"seen": {"0"}}); code != 409 || !strings.Contains(body, "Something changed") {
		t.Fatal(code)
	}
	if code, _ := x.do(boss, "POST", m+"/approve", url.Values{"seen": {seen}}); code != 303 {
		t.Fatal(code)
	}
	see(m, "Approved", "Pat Person approved $5,020.00 on Dec 15, 2026")
	// 23 rides carry $5,020.00.
	see("/a/AAA", "$218.26", "Oak Hospital", "Carries its share", "$830 for nonprofits", "December 2025")
	see("/a/AAA/prices", "from 1 approved month")
	see("/a/AAA/by/contract?name=Oak+Hospital", "12 rides", "AAA-3")
	see("/a/AAA/rides/AAA-3", "For Oak Hospital", "Standing"[1:], "The same ambulances standing ready")
	see("/a/AAA/rides/AAA-23", "Nobody was carried")
	see("/a/AAA/groups", "People on the ambulance", "$3,600.00")
	see("/a/AAA/log", "Approved the month")
	see("/a/AAA/offer?rides=20&level=A0428&pool=planned&miles=5.5&empty=0&minutes=60&base=10&mile=0", "This loses", "more hours on duty")
	if code, body := x.do(boss, "GET", "/a/AAA/offer?rides=20&level=A0428&pool=planned&miles=x&empty=0&minutes=60&base=10&mile=0", nil); code != 400 || !strings.Contains(body, `value="x"`) {
		t.Fatal(code)
	}
	// A file is taken in as a whole or not at all.
	file := func(text string) (int, string) {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		p, _ := w.CreateFormFile("file", "c.csv")
		p.Write([]byte(text)) //nolint:errcheck // into memory
		w.Close()             //nolint:errcheck // into memory
		return x.send(boss, "POST", m+"/file", w.FormDataContentType(), b.Bytes())
	}
	if code, body := file("month,kind,amount\n2026-11,fuel,5\n2026-11,beer,5\n"); code != 400 || !strings.Contains(body, "Row 3") {
		t.Fatal(code)
	}
	if code, _ := file("month,kind,amount\n2026-11,drugs,5\n2026-10,fuel,7\n"); code != 303 {
		t.Fatal(code)
	}
	body = see(m, "Changed since it was approved", "Now it is $5,025.00")
	id := regexp.MustCompile(`(?s)Drugs.*?name="cost" value="([^"]+)"`).FindStringSubmatch(body)[1]
	if code, _ := x.do(boss, "POST", m+"/undo", url.Values{"cost": {id}, "why": {"Not ours"}}); code != 303 {
		t.Fatal(code)
	}
	see(m, "Taken back by Pat Person: Not ours", "Count it again", "Approved")
	if code, _ := x.do(boss, "POST", m+"/restore", url.Values{"cost": {id}}); code != 303 {
		t.Fatal(code)
	}
	see(m, "Changed since it was approved")
}

func TestWhoMay(t *testing.T) {
	x := open(t)
	biller := map[string][]string{"*": {"bills.look", "bills.work"}}
	if _, body := x.do(boss, "GET", "/", nil); !strings.Contains(body, "Secret AAA") || strings.Contains(body, "BBB") {
		t.Error("the list shows the wrong agencies")
	}
	if code, body := x.do(biller, "GET", "/", nil); code != 200 || strings.Contains(body, "Secret") || !strings.Contains(body, "only its managers") {
		t.Error("a biller sees costs", code)
	}
	paths := [][2]string{{"GET", ""}, {"GET", "/m/2026-11"}, {"POST", "/m/2026-11/costs"}, {"POST", "/m/2026-11/file"}, {"POST", "/m/2026-11/undo"}, {"POST", "/m/2026-11/restore"}, {"POST", "/m/2026-11/answer"}, {"POST", "/m/2026-11/approve"},
		{"GET", "/by/payer?name=Medicare"}, {"GET", "/rides/BBB-1"}, {"GET", "/offer"}, {"GET", "/prices"}, {"GET", "/groups"}, {"GET", "/log"}}
	form := url.Values{"kind": {"fuel"}, "amount": {"5"}, "cost": {"pay"}, "why": {"Because I can"}, "question": {"missing fuel"}, "answer": {"Because I can"}, "seen": {"0"}}
	for _, p := range paths {
		for _, may := range []map[string][]string{boss, biller, nil} {
			if code, body := x.do(may, p[0], "/a/BBB"+p[1], form); code != 404 || strings.Contains(body, "Secret") {
				t.Errorf("%v at %v got %d", may, p, code)
			}
		}
	}
	if len(x.want("GET", "/v1/agencies/BBB/months/2026-11", "", 200)) == 0 {
		t.Error("nothing")
	}
	for _, c := range []struct{ method, path string }{{"GET", "/v1/agencies/AAA"}, {"PUT", "/v1/agencies/AAA"}, {"POST", "/v1/agencies/AAA/trips"}, {"POST", "/v1/agencies/AAA/duties"}, {"POST", "/v1/agencies/AAA/costs"}, {"GET", "/v1/agencies/AAA/months/2026-11"}, {"GET", "/v1/agencies/AAA/year"}, {"GET", "/v1/agencies/AAA/prices"}, {"POST", "/v1/agencies/AAA/offer"}} {
		for _, k := range []string{"", "short", key + "x"} {
			if code, _ := x.api(c.method, c.path, k, ""); code != 401 {
				t.Errorf("%s %s opens with %q: %d", c.method, c.path, k, code)
			}
		}
	}
	x.want("GET", "/v1/agencies/NONE", "", 404)
	x.want("GET", "/v1/agencies/AAA/prices", "", 409)
	shut := httptest.NewServer(New(x.s, nil, nil, "short"))
	defer shut.Close()
	q, _ := http.NewRequest("GET", shut.URL+"/v1/agencies/AAA", nil)
	q.Header.Set("Authorization", "Bearer short")
	if r, err := http.DefaultClient.Do(q); err != nil || r.StatusCode != 401 {
		t.Error("a short key opens the door")
	}
}

func TestOddText(t *testing.T) {
	x := open(t)
	odd := []string{"\x00", "a\x00b", "\xff", "\xed\xa0\x80", "", "-1", "99999999999999999999", "1e9", "NaN", "9999-12", "0000-00", "2026-13", "<script>", "%", "../..", strings.Repeat("9", 400), strings.Repeat("ü", 70000)}
	n := 0
	check := func(what string, code int, body string) {
		t.Helper()
		n++
		if code >= 500 || strings.Contains(body, "<script>") {
			t.Errorf("%.150q answers %d", what, code)
		}
	}
	good := map[string]url.Values{
		"/a/AAA/m/2026-11/costs":   {"kind": {"fuel"}, "amount": {"5"}, "pool": {"planned"}, "months": {"1"}, "share": {"100"}, "note": {"x"}, "once": {"x"}},
		"/a/AAA/m/2026-11/undo":    {"cost": {"pay"}, "why": {"Because"}},
		"/a/AAA/m/2026-11/restore": {"cost": {"pay"}},
		"/a/AAA/m/2026-11/answer":  {"question": {"missing fuel"}, "answer": {"Because"}},
		"/a/AAA/m/2026-11/approve": {"seen": {"0"}},
	}
	for path, form := range good {
		for k := range form {
			for _, v := range odd {
				f := url.Values{}
				for a, b := range form {
					f[a] = b
				}
				f.Set(k, v)
				code, body := x.do(boss, "POST", path, f)
				check(path+" "+k+"="+v, code, body)
			}
		}
	}
	offer := url.Values{"rides": {"5"}, "level": {"A0428"}, "pool": {"planned"}, "miles": {"5"}, "empty": {"5"}, "minutes": {"60"}, "base": {"100"}, "mile": {"5"}}
	for k := range offer {
		for _, v := range append(odd, "100000", "10000", "100000.00") {
			if len(v) > 1000 {
				continue
			}
			f := url.Values{}
			for a, b := range offer {
				f[a] = b
			}
			f.Set(k, v)
			code, body := x.do(boss, "GET", "/a/AAA/offer?"+f.Encode(), nil)
			check("offer "+k+"="+v, code, body)
		}
	}
	for _, v := range odd {
		if len(v) > 1000 {
			continue
		}
		for _, p := range []string{"/a/%s", "/a/AAA/m/%s", "/a/AAA?to=%s", "/a/AAA/by/%s", "/a/AAA/by/payer?name=%s", "/a/AAA/rides/%s"} {
			code, body := x.do(boss, "GET", strings.Replace(p, "%s", url.PathEscape(v), 1), nil)
			check(p+" "+v, code, body)
		}
		for _, p := range []string{"/v1/agencies/%s", "/v1/agencies/AAA/months/%s", "/v1/agencies/AAA/year?to=%s"} {
			code, body := x.api("GET", strings.Replace(p, "%s", url.PathEscape(v), 1), key, "")
			check(p+" "+v, code, body)
		}
	}
	for what, one := range map[string]map[string]any{
		"trips":  {"trip_id": "t", "version": 9, "service_date": "2026-11-01", "pool": "planned", "level": "A0428", "minutes": 5, "miles_tenths": 5, "empty_miles_tenths": 5, "payer": "p", "contract": "c", "charge_cents": 5, "paid_cents": 5, "open_cents": 5, "gone": false},
		"duties": {"duty_id": "d", "version": 9, "date": "2026-11-01", "pool": "planned", "minutes": 5, "gone": false},
		"costs":  {"cost_id": "c", "version": 9, "kind": "fuel", "pool": "", "cents": 5, "month": "2026-11", "months": 1, "share_bps": 5, "note": "n", "gone": false},
	} {
		for k := range one {
			for _, v := range []any{nil, "", "a\x00b", "\xff", -1, int64(9223372036854775807), int64(-9223372036854775808), 1.5, true, []int{1}, "9999-12-31", "0001-01-01", "2199-12", strings.Repeat("x", 5000)} {
				y := map[string]any{}
				for a, b := range one {
					y[a] = b
				}
				y[k] = v
				b, _ := json.Marshal(map[string]any{what: []any{y}, "source": "s"})
				if what != "costs" {
					b, _ = json.Marshal(map[string]any{what: []any{y}})
				}
				code, body := x.api("POST", "/v1/agencies/AAA/"+what, key, string(b))
				check(fmt.Sprintf("%s %s=%v", what, k, v), code, body)
			}
		}
	}
	for _, body := range []string{"", "null", "[]", "{}", `{"trips":null}`, `{"trips":[null]}`, `{"x":1}`, strings.Repeat("[", 100000)} {
		for _, p := range []string{"trips", "duties", "costs", "offer"} {
			code, out := x.api("POST", "/v1/agencies/AAA/"+p, key, body)
			check(p+" "+body, code, out)
		}
	}
	// After all of that the pages still open.
	for _, p := range []string{"/", "/a/AAA", "/a/AAA/m/2026-11", "/a/AAA/groups", "/a/AAA/prices", "/a/AAA/offer", "/a/AAA/log"} {
		if code, _ := x.do(boss, "GET", p, nil); code != 200 {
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
	have, n := []string{}, 0
	for _, r := range list["costs"].Routes {
		have = append(have, r.On)
	}
	for _, file := range []string{"web.go", "api.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`"((?:GET|POST|PUT) /[^"]*)"`).FindAllStringSubmatch(string(src), -1) {
			if _, path, _ := strings.Cut(m[1], " "); strings.HasPrefix(path, "/v1/") || list["costs"].Closed[m[1]] != "" {
				continue
			}
			if n++; !slices.Contains(have, m[1]) {
				t.Errorf("gate.json does not name %s", m[1])
			}
		}
	}
	if n != len(have) {
		t.Errorf("%d addresses in the code and %d in gate.json", n, len(have))
	}
}
