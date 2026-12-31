package desk

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"loadedmile/enroll"
	"loadedmile/enroll/door"
	"loadedmile/enroll/pass"
)

var clock = time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)

type site struct {
	t  *testing.T
	s  *enroll.Store
	at string
}

func open(t *testing.T, gate *door.Door) *site {
	t.Helper()
	s, err := enroll.Open(t.TempDir(), func() time.Time { return clock })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	b, err := os.ReadFile("../testdata/record.json")
	if err != nil {
		t.Fatal(err)
	}
	var r enroll.Record
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(r); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(Handler(s, func() time.Time { return clock }, gate))
	t.Cleanup(srv.Close)
	return &site{t, s, srv.URL}
}

func (x *site) do(method, path string, form url.Values, set func(*http.Request)) (int, string) {
	x.t.Helper()
	r, err := http.NewRequest(method, x.at+path, strings.NewReader(form.Encode()))
	if err != nil {
		x.t.Fatal(err)
	}
	if method == "POST" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", x.at)
	}
	if set != nil {
		set(r)
	}
	c := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	a, err := c.Do(r)
	if err != nil {
		x.t.Fatal(err)
	}
	defer a.Body.Close()
	b, _ := io.ReadAll(a.Body)
	return a.StatusCode, html.UnescapeString(string(b))
}

func form(kv ...string) url.Values {
	v := url.Values{"by": {"Dana Whitlow"}}
	for i := 0; i < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return v
}

func has(t *testing.T, page string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(page, w) {
			t.Errorf("the page does not say %q", w)
		}
	}
}

func TestPages(t *testing.T) {
	x := open(t, nil)
	code, page := x.do("GET", "/", nil, nil)
	if code != 200 {
		t.Fatal(code)
	}
	has(t, page, "BAY", "What runs out next", "days left", "Add an agency")
	if code, page = x.do("GET", "/agencies/BAY", nil, nil); code != 200 {
		t.Fatal(code)
	}
	has(t, page, "Medicare (MCR): approved", "TX-1", "practice location", "not reported yet", "Version 1", "Deactivated")
	if code, _ = x.do("GET", "/agencies/NONE", nil, nil); code != 404 {
		t.Error("unknown agency", code)
	}
	for day, want := range map[string]string{"2026-12-20": "<b>Yes</b>", "2026-04-10": "<b>No</b>"} {
		_, page = x.do("GET", "/agencies/BAY/check?payer_id=MCR&pickup_state=tx&service_date="+day, nil, nil)
		has(t, page, want)
	}
	if code, page = x.do("GET", "/agencies/BAY/check?payer_id=MCR&pickup_state=TX&service_date=soon", nil, nil); code != 422 || !strings.Contains(page, `role="alert"`) {
		t.Error("a bad date", code)
	}
}

func TestWrite(t *testing.T) {
	x := open(t, nil)
	post := func(kind string, want int, kv ...string) string {
		t.Helper()
		code, page := x.do("POST", "/agencies/BAY/"+kind, form(kv...), nil)
		if code != want {
			t.Fatalf("%s: %d, want %d\n%s", kind, code, want, page)
		}
		return page
	}
	// A change of one fact keeps the others, and the gaps.
	post("payer", 303, "version", "1", "id", "MCR", "name", "Medicare", "kind", "medicare", "enrollment", "required", "revalidation_filed", "2026-12-29", "why", "PECOS receipt")
	r := x.s.Get("BAY")
	p := r.Payers[0]
	if r.Version != 2 || r.SavedBy != "Dana Whitlow" || r.Why != "PECOS receipt" || p.RevalidationFiled != "2026-12-29" || p.ApprovedDate != "2025-05-02" || len(p.Gaps) != 1 || len(r.Payers) != 4 {
		t.Fatalf("%+v", r)
	}
	// Two people, one version.
	page := post("payer", 409, "version", "1", "id", "MCR", "name", "Mistake", "kind", "medicare", "enrollment", "required")
	has(t, page, "Somebody else changed")
	if x.s.Get("BAY").Payers[0].Name != "Medicare" {
		t.Error("an old page overwrote a newer change")
	}
	// Shut out, then back in: one gap, not two.
	post("gap", 303, "version", "2", "id", "MCR", "kind", "stayed", "from", "2026-11-01")
	_, page = x.do("GET", "/agencies/BAY", nil, nil)
	has(t, page, "Shut out since Sun Nov 1, 2026")
	post("gap", 303, "version", "3", "id", "MCR", "kind", "stayed", "from", "2026-11-01", "to", "2026-11-09", "restored", "yes")
	if g := x.s.Get("BAY").Payers[0].Gaps; len(g) != 2 || g[1].To != "2026-11-09" || !g[1].Restored {
		t.Errorf("%+v", g)
	}
	post("gap", 422, "version", "4", "id", "NOBODY", "kind", "stayed", "from", "2026-11-01")
	post("license", 303, "version", "4", "id", "TX-2", "kind", "ems_provider", "state", "tx", "from", "2027-02-01", "to", "2029-01-31")
	post("suspension", 303, "version", "5", "id", "TX-1", "from", "2026-05-01")
	post("suspension", 303, "version", "6", "id", "TX-1", "from", "2026-05-01", "to", "2026-05-09")
	post("suspension", 422, "version", "7", "id", "TX-9", "from", "2026-05-01")
	r = x.s.Get("BAY")
	if len(r.Licenses) != 3 || r.Licenses[2].State != "TX" || len(r.Licenses[0].Suspended) != 1 || r.Licenses[0].Suspended[0].To != "2026-05-09" {
		t.Errorf("%+v", r.Licenses)
	}
	post("change", 303, "version", "7", "id", "C1", "payer_id", "MCR", "kind", "practice_location", "date", "2026-12-10", "reported_date", "2026-12-29")
	if c := x.s.Get("BAY").Changes; len(c) != 1 || c[0].Reported != "2026-12-29" {
		t.Errorf("%+v", c)
	}
	post("payer", 303, "version", "8", "id", "NEW", "name", "New Plan", "kind", "commercial", "enrollment", "required", "also", " TXM , ", "filing_limit_days", "95", "direct_deposit", "off", "electronic_payment_files", "off")
	if p := x.s.Get("BAY").Payers; len(p) != 5 || len(p[4].AlsoNeeds) != 1 || p[4].FilingLimitDays != 95 {
		t.Errorf("%+v", p)
	}
	for _, bad := range [][]string{
		{"payer", "version", "9", "id", "NEW", "name", "New Plan", "kind", "commercial", "enrollment", "required", "filing_limit_days", "ninety"},
		{"payer", "version", "9", "id", "NEW", "name", "", "kind", "commercial", "enrollment", "required"},
		{"license", "version", "9", "id", "TX-1", "kind", "ems_provider", "state", "TX", "from", "2027-01-01", "to", "2026-01-01"},
		{"payer", "version", "x", "id", "NEW", "name", "New Plan", "kind", "commercial", "enrollment", "required"},
	} {
		has(t, post(bad[0], 422, bad[1:]...), `role="alert"`)
	}
	post("nonsense", 404, "version", "9")
	if v := x.s.Get("BAY").Version; v != 9 {
		t.Error("a refused form changed the record", v)
	}
}

func TestCreate(t *testing.T) {
	x := open(t, nil)
	if code, _ := x.do("POST", "/agencies", form("agency_id", "NEW", "time_zone", "America/Denver"), nil); code != 303 || x.s.Get("NEW") == nil {
		t.Fatal(code)
	}
	if code, page := x.do("GET", "/agencies/NEW", nil, nil); code != 200 {
		t.Error(code)
	} else {
		has(t, page, "Add a payer first", "Without a license on file")
	}
	code, page := x.do("POST", "/agencies", form("agency_id", "BAY", "time_zone", "America/Denver"), nil)
	if code != 422 {
		t.Error(code)
	}
	has(t, page, "on file already")
	if code, _ = x.do("POST", "/agencies", form("agency_id", "", "time_zone", "America/Denver"), nil); code != 422 {
		t.Error("an agency without an ID", code)
	}
}

func TestOwnPagesOnly(t *testing.T) {
	x := open(t, nil)
	for name, set := range map[string]func(*http.Request){
		"another page":  func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") },
		"a hidden page": func(r *http.Request) { r.Header.Set("Origin", "null") },
		"another name":  func(r *http.Request) { r.Host = "evil.example"; r.Header.Del("Origin") },
	} {
		if code, _ := x.do("POST", "/agencies", form("agency_id", "NEW", "time_zone", "America/Denver"), set); code != 403 {
			t.Error(name, code)
		}
	}
}

func TestSignedIn(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	file := t.TempDir() + "/keys.json"
	if err := os.WriteFile(file, []byte("k "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const program = "a-key-for-programs-that-is-long"
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_ENROLL_KEY", program)
	x := open(t, door.FromEnv("enroll", "LM_ENROLL_KEY"))
	as := func(may map[string][]string) func(*http.Request) {
		return func(r *http.Request) {
			r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "enroll", UserID: "ms", Name: "Maya Salinas", May: may, Method: r.Method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}, "k", key))
		}
	}
	look, work := map[string][]string{"BAY": {"bills.look"}}, map[string][]string{"BAY": {"bills.look", "bills.work"}}
	other := map[string][]string{"ELM": {"bills.look", "bills.work"}}
	change := form("version", "1", "id", "TX-2", "kind", "ems_provider", "state", "TX", "from", "2027-02-01", "to", "2029-01-31", "by", "Somebody Else")
	for _, c := range []struct {
		name, method, path string
		form               url.Values
		set                func(*http.Request)
		want               int
	}{
		{"nobody", "GET", "/", nil, nil, 401},
		{"nobody, health", "GET", "/healthz", nil, nil, 200},
		{"nobody, JSON", "GET", "/v1/records/BAY", nil, nil, 401},
		{"looks", "GET", "/agencies/BAY", nil, as(look), 200},
		{"looks, may not change", "POST", "/agencies/BAY/license", change, as(look), 403},
		{"other agency looks", "GET", "/agencies/BAY", nil, as(other), 403},
		{"other agency asks", "GET", "/agencies/BAY/check?payer_id=MCR&service_date=2026-12-20&pickup_state=TX", nil, as(other), 403},
		{"other agency changes", "POST", "/agencies/BAY/license", change, as(other), 403},
		{"other agency adds", "POST", "/agencies", form("agency_id", "NEW", "time_zone", "America/Chicago"), as(work), 403},
		{"a person and the JSON", "GET", "/v1/records/BAY", nil, as(work), 403},
		{"a program", "GET", "/v1/records/BAY", nil, func(r *http.Request) { r.SetBasicAuth("rounds", program) }, 200},
		{"a wrong key", "GET", "/v1/records/BAY", nil, func(r *http.Request) { r.SetBasicAuth("rounds", program+"x") }, 401},
		{"changes", "POST", "/agencies/BAY/license", change, as(work), 303},
	} {
		if code, _ := x.do(c.method, c.path, c.form, c.set); code != c.want {
			t.Errorf("%s: %d, want %d", c.name, code, c.want)
		}
	}
	if by := x.s.Get("BAY").SavedBy; by != "Maya Salinas" {
		t.Errorf("saved by %q: the typed name counted", by)
	}
	if _, page := x.do("GET", "/", nil, as(other)); strings.Contains(page, "BAY") {
		t.Error("another agency's name is on the first page")
	}
	if _, page := x.do("GET", "/agencies/BAY", nil, as(look)); strings.Contains(page, "Add a payer</summary>") || strings.Contains(page, "Your name") {
		t.Error("somebody who may only look is shown forms")
	}
}
