package web

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/core/internal/flow"
	"loadedmile/core/internal/pretend"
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

// fieldsOf lists every field name in some JSON, with its path.
func fieldsOf(t *testing.T, raw string) []string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("%v in %s", err, raw)
	}
	set := map[string]bool{}
	var walk func(any, string)
	walk = func(v any, path string) {
		switch v := v.(type) {
		case map[string]any:
			for k, x := range v {
				set[path+k] = true
				walk(x, path+k+".")
			}
		case []any:
			for _, x := range v {
				walk(x, path)
			}
		}
	}
	walk(v, "")
	return slices.Sorted(maps.Keys(set))
}

// typeFields lists every JSON field a Go type reads.
func typeFields(ty reflect.Type, path string, set map[string]bool) {
	for ty.Kind() == reflect.Slice || ty.Kind() == reflect.Pointer {
		ty = ty.Elem()
	}
	if ty.Kind() != reflect.Struct {
		return
	}
	for i := range ty.NumField() {
		if !ty.Field(i).IsExported() {
			continue // JSON never reads it
		}
		n, _, _ := strings.Cut(ty.Field(i).Tag.Get("json"), ",")
		if !strings.HasPrefix(n, "core_") {
			set[path+n] = true
			typeFields(ty.Field(i).Type, path+n+".", set)
		}
	}
}

func TestReadmeNamesEverything(t *testing.T) {
	readme, ex := examples(t)
	set := map[string]bool{"message_id": true, "trip": true}
	typeFields(reflect.TypeFor[flow.Chart](), "trip.", set)
	if want, got := slices.Sorted(maps.Keys(set)), fieldsOf(t, ex["trip"]); !slices.Equal(want, got) {
		t.Errorf("trip fields\nread by core %v\nin README    %v", want, got)
	}
	for r := range flow.Reasons {
		if !strings.Contains(readme, "`"+r+"`") {
			t.Errorf("the README does not mention the reason %s", r)
		}
	}
	for _, s := range flow.Stages {
		if !strings.Contains(readme, "| `"+s+"` |") {
			t.Errorf("the README does not explain the stage %s", s)
		}
	}
	files, _ := os.ReadDir("../flow")
	for _, f := range files {
		if strings.HasSuffix(f.Name(), "_test.go") || !strings.HasSuffix(f.Name(), ".go") {
			continue
		}
		src, _ := os.ReadFile("../flow/" + f.Name())
		for _, m := range regexp.MustCompile(`t\.emit\(tr\.ID, "([^"]+)"|Finish: "([^"]+)"|: "(paid_by_patient|written_off|patient_owes_nothing)"`).FindAllSubmatch(src, -1) {
			if name := string(m[1]) + string(m[2]) + string(m[3]); !strings.Contains(readme, "| `"+name+"` |") {
				t.Errorf("the README does not explain %s", name)
			}
		}
		for _, m := range regexp.MustCompile(`stuck\("([^"]+)"`).FindAllSubmatch(src, -1) {
			if _, ok := flow.Reasons[string(m[1])]; !ok {
				t.Errorf("people have nothing to do about %s", m[1])
			}
		}
	}
	// Every choice a person has is a button on the page.
	page, _ := files2("templates/trip.html")
	for r, x := range flow.Reasons {
		for _, a := range x.Actions {
			if !strings.Contains(page, `"`+a+`"`) {
				t.Errorf("%s: no words on the page for %s", r, a)
			}
		}
	}
}

func files2(name string) (string, error) { b, err := files.ReadFile(name); return string(b), err }

// Every example is sent to the real server, and what comes back must have
// exactly the fields the README shows.
func TestReadmeExamplesWork(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to try the examples")
	}
	_, ex := examples(t)
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(flow.Migrate(ctx, dsn))
	s, err := flow.Open(ctx, dsn)
	check(err)
	defer s.DB.Close()
	now := time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	agency := strings.ToLower(flow.NewID("readme"))
	check(s.AddAgency(ctx, agency, "Test", "", flow.ExamplePrices, nil))
	house := httptest.NewServer(pretend.Handler(pretend.NewHouse(pretend.Faults{}), pretend.NewPatients(pretend.Faults{})))
	defer house.Close()
	s.Out, err = flow.NewRemote(house.URL, house.URL, map[string]string{agency: pretend.Key(agency)})
	check(err)
	key, err := s.AddKey(ctx, agency, "test")
	check(err)
	work := func() {
		t.Helper()
		for range 100 {
			did, err := s.Step(ctx, agency)
			check(err)
			if !did {
				return
			}
		}
	}

	h := New(s)
	claim := ""
	call := func(method, path, body, key string) (int, string) {
		if claim != "" {
			body = strings.ReplaceAll(body, "LM7KQ2MXB4N8RT", claim)
		}
		r := httptest.NewRequest(method, path, strings.NewReader(strings.ReplaceAll(body, "pecan-ems", agency)))
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		out := strings.ReplaceAll(w.Body.String(), agency, "pecan-ems")
		if claim != "" {
			out = strings.ReplaceAll(out, claim, "LM7KQ2MXB4N8RT")
		}
		return w.Code, out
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

	silent := strings.Replace(ex["trip"], "TEST-PAID-1", "TEST-SILENT-1", 1)
	code, out := call("POST", "/v1/trips", silent, key)
	if code != 200 {
		t.Fatal(code, out)
	}
	if _, again := call("POST", "/v1/trips", silent, key); again != out {
		t.Error("the same message gave a different answer")
	}
	_, out = call("POST", "/v1/trips", strings.Replace(ex["trip"], `"2026-12-28"`, `"12/28/2026"`, 1), key)
	same("error", out)

	work()
	_, out = call("GET", "/v1/trips/PC-2001", "", key)
	var st flow.Status
	json.Unmarshal([]byte(out), &st)
	if len(st.Claims) != 1 {
		t.Fatal(out)
	}
	claim = st.Claims[0].ClaimID
	for range 46 {
		now = now.AddDate(0, 0, 1)
		work()
	}
	_, out = call("GET", "/v1/trips/PC-2001", "", key)
	same("status", regexp.MustCompile(`"since":"[^"]+"`).ReplaceAllString(out, `"since":"2027-02-13"`))

	if code, out = call("POST", "/v1/answers", ex["answer"], key); code != 200 || !strings.Contains(out, `"stage":"invoicing"`) || !strings.Contains(out, `"paid_cents":80000`) {
		t.Error(code, out)
	}
	_, out = call("GET", "/v1/events", "", key)
	var got struct{ Events []json.RawMessage }
	json.Unmarshal([]byte(out), &got)
	i := slices.IndexFunc(got.Events, func(e json.RawMessage) bool { return strings.Contains(string(e), "claim.answered") })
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

	_, out = call("GET", "/v1/health", "", "")
	same("health", out)
	if code, _ = call("GET", "/v1/trips/PC-2001", "", "wrong"); code != 401 {
		t.Error("a wrong key worked")
	}
	if code, _ = call("GET", "/v1/trips/nothing", "", key); code != 404 {
		t.Error(code)
	}
}
