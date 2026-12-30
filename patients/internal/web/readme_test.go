package web

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/patients/internal/bill"
	"loadedmile/patients/internal/rules"
)

func examples(t *testing.T) (string, map[string]string) {
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, m := range regexp.MustCompile("(?s)<!-- example: ([a-z ]+) -->\n```json\n(.*?)```").FindAllStringSubmatch(string(b), -1) {
		out[m[1]] = m[2]
	}
	return string(b), out
}

// names lists every JSON field name in a value, with its path.
func names(v any, path string, into map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			into[path+k] = true
			names(x, path+k+".", into)
		}
	case []any:
		for _, x := range v {
			names(x, path, into)
		}
	}
}

func fieldsOf(t *testing.T, raw string) []string {
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("%v in %s", err, raw)
	}
	set := map[string]bool{}
	names(v, "", set)
	return slices.Sorted(maps.Keys(set))
}

// Every example in the README is sent to the real server, and what comes back
// must have exactly the fields the README shows.
func TestReadmeIsTrue(t *testing.T) {
	readme, ex := examples(t)
	for k, l := range rules.Laws {
		if !strings.Contains(readme, l.URL) {
			t.Errorf("the README does not cite %s: %s", k, l.URL)
		}
	}
	for _, r := range bill.PauseReasons {
		if !strings.Contains(readme, "| `"+r+"` |") {
			t.Errorf("the README does not explain the pause %s", r)
		}
	}
	// Every field we accept is in the example.
	set := map[string]bool{}
	var walk func(reflect.Type, string)
	walk = func(ty reflect.Type, path string) {
		if ty.Kind() == reflect.Slice {
			ty = ty.Elem()
		}
		if ty.Kind() != reflect.Struct {
			return
		}
		for i := range ty.NumField() {
			n, _, _ := strings.Cut(ty.Field(i).Tag.Get("json"), ",")
			set[path+n] = true
			walk(ty.Field(i).Type, path+n+".")
		}
	}
	walk(reflect.TypeFor[bill.Balance](), "")
	if want, got := slices.Sorted(maps.Keys(set)), fieldsOf(t, ex["balance"]); !slices.Equal(want, got) {
		t.Errorf("balance fields\naccepted %v\nin README %v", want, got)
	}
	// Every event the code can send is explained.
	for _, dir := range []string{"../bill"} {
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			if strings.HasSuffix(f.Name(), "_test.go") || !strings.HasSuffix(f.Name(), ".go") {
				continue
			}
			src, _ := os.ReadFile(dir + "/" + f.Name())
			for _, m := range regexp.MustCompile(`t\.emit\(a, "([^"]+)"`).FindAllSubmatch(src, -1) {
				if !strings.Contains(readme, "| `"+string(m[1])+"` |") {
					t.Errorf("the README does not explain the event %s", m[1])
				}
			}
		}
	}

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to try the examples")
	}
	ctx := context.Background()
	if err := bill.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	s, err := bill.Open(ctx, dsn, "http://localhost")
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	s.Now = func() time.Time { return time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC) }
	agency := strings.ToLower(bill.NewID("readme"))
	if _, err := s.DB.Exec(ctx, "INSERT INTO agencies (agency_id, name, phone, address) VALUES ($1,'Test','555','x')", agency); err != nil {
		t.Fatal(err)
	}
	key, err := s.AddKey(ctx, agency, "test")
	if err != nil {
		t.Fatal(err)
	}
	h := New(s)
	call := func(method, path, body, key string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(strings.ReplaceAll(body, "pecan-ems", agency)))
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, strings.ReplaceAll(w.Body.String(), agency, "pecan-ems")
	}
	same := func(name, got string) {
		t.Helper()
		var a, b bytes.Buffer
		json.Compact(&a, []byte(got))
		json.Compact(&b, []byte(ex[name]))
		if a.String() != b.String() {
			t.Errorf("%s\nserver %s\nREADME %s", name, a.String(), b.String())
		}
	}

	code, out := call("POST", "/v1/balances", ex["balance"], key)
	if code != 200 {
		t.Fatal(code, out)
	}
	same("answer", out)
	if _, again := call("POST", "/v1/balances", ex["balance"], key); again != out {
		t.Error("the same message gave a different answer")
	}
	_, out = call("GET", "/v1/trips/PC-2001", "", key)
	same("answer", out)
	_, out = call("POST", "/v1/balances", strings.Replace(ex["balance"], `"date_of_service": "2026-11-20"`, `"date_of_service": "11/20/2026"`, 1), key)
	same("error", out)

	if _, err := s.AddInsurance(ctx, agency, "PC-2001", bill.Insurance{Kind: "medicaid", PayerName: "Texas Medicaid", MemberID: "TEST-12345", Relationship: "self"}); err != nil {
		t.Fatal(err)
	}
	_, out = call("GET", "/v1/events", "", key)
	var got struct {
		Events []json.RawMessage `json:"events"`
	}
	json.Unmarshal([]byte(out), &got)
	i := slices.IndexFunc(got.Events, func(e json.RawMessage) bool { return strings.Contains(string(e), "claim.refile_requested") })
	if i < 0 {
		t.Fatal(out)
	}
	if want, have := fieldsOf(t, ex["events"]), fieldsOf(t, `{"events":[`+string(got.Events[i])+`]}`); !slices.Equal(want, have) {
		t.Errorf("event fields\nREADME %v\nserver %v", want, have)
	}
	var ev struct {
		ID string `json:"event_id"`
	}
	json.Unmarshal(got.Events[i], &ev)
	_, out = call("POST", "/v1/events/"+ev.ID+"/ack", "", key)
	same("ack", strings.Replace(out, ev.ID, "evt_7KQ2MXB4N8RTY3HWCDEF", 1))
	if _, out = call("GET", "/v1/events", "", key); strings.Contains(out, ev.ID) {
		t.Error("an acknowledged event came back")
	}

	_, out = call("POST", "/v1/texts/inbound", ex["text"], key)
	same("text answer", out)
	if code, out = call("POST", "/v1/notices", ex["notice"], key); code != 200 || !strings.Contains(out, `"paused":["bankruptcy","insurance_added"]`) {
		t.Error(code, out)
	}
	_, out = call("GET", "/v1/health", "", "")
	same("health", out)
	if code, _ = call("GET", "/v1/trips/PC-2001", "", "pk_test_wrong"); code != http.StatusUnauthorized {
		t.Error("a wrong key worked")
	}
	if code, _ = call("GET", "/v1/trips/nothing", "", key); code != 404 {
		t.Error(code)
	}
}

func TestCents(t *testing.T) {
	for s, want := range map[string]int64{"25": 2500, "25.5": 2550, "$1,234.56": 123456, " 0 ": 0, "0.07": 7} {
		if got, ok := Cents(s); !ok || got != want {
			t.Errorf("%q: %d %v", s, got, ok)
		}
	}
	for _, s := range []string{"", "-5", "1.234", "12,34", "abc", "1e9", "99999999999999999999", "25,50"} {
		if got, ok := Cents(s); ok {
			t.Errorf("%q was read as %d", s, got)
		}
	}
}

// Every phrase a page asks for exists.
func TestPagesUseRealPhrases(t *testing.T) {
	names, _ := os.ReadDir("templates")
	en, _ := os.ReadFile("../i18n/en.json")
	letter, _ := os.ReadFile("../bill/letters.html")
	all := string(letter)
	for _, n := range names {
		b, _ := os.ReadFile("templates/" + n.Name())
		all += string(b)
	}
	for _, m := range regexp.MustCompile(`t (?:\$?\.L|\$l|\$p\.L) "([a-z_0-9.]+)"`).FindAllStringSubmatch(all, -1) {
		if !strings.Contains(string(en), `"`+m[1]+`":`) {
			t.Errorf("no phrase %s", m[1])
		}
	}
}
