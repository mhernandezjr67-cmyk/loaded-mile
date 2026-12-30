package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"loadedmile/workspace/desk"
	"loadedmile/workspace/sample"
)

func TestAPI(t *testing.T) {
	d, err := desk.Open(sample.Book{N: 20_000}, "")
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(d, fstest.MapFS{"index.html": {Data: []byte("<!DOCTYPE html>")}, "app.js": {Data: []byte("1")}}, "desk.example")
	call := func(method, url, body string, change func(*http.Request)) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.Host = "127.0.0.1:8790"
		r.Header.Set("X-User-Id", "msalinas")
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if change != nil {
			change(r)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		out := map[string]any{}
		json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code >= 400 && strings.HasPrefix(url, "/api/") && out["error"] == nil {
			t.Fatalf("%s %s gives %d with no reason", method, url, w.Code)
		}
		if w.Header().Get("Content-Security-Policy") == "" {
			t.Fatal("no content policy")
		}
		return w.Code, out
	}
	_, in := call("GET", "/api/inbox?kind=miles&limit=1", "", nil)
	row := in["rows"].([]any)[0].(map[string]any)
	id, trip := row["item_id"].(string), "/api/trips/"+row["agency_id"].(string)+"/"+row["trip_id"].(string)

	set := func(k, v string) func(*http.Request) { return func(r *http.Request) { r.Header.Set(k, v) } }
	answer := `{"kind":"answer","answer_id":"odometer","items":[{"item_id":"` + id + `","version":1}]}`
	for _, c := range []struct {
		method, url, body string
		change            func(*http.Request)
		want              int
	}{
		{"GET", "/", "", nil, 200}, {"GET", "/app.js", "", nil, 200}, {"GET", "/nope", "", nil, 404}, {"POST", "/", "{}", nil, 405},
		{"GET", "/healthz", "", nil, 200}, {"GET", "/api/session", "", nil, 200}, {"GET", "/api/nope", "", nil, 404},
		{"GET", "/api/items/" + id, "", nil, 200}, {"GET", "/api/items/x", "", nil, 404}, {"GET", trip, "", nil, 200}, {"GET", "/api/trips/BAY/1", "", nil, 404},
		{"GET", "/api/trips?q=700500", "", nil, 200}, {"GET", "/api/activity?limit=5", "", nil, 200}, {"GET", "/api/decisions?after=0", "", nil, 200},
		{"GET", "/api/inbox?limit=501", "", nil, 400}, {"GET", "/api/inbox?offset=-1", "", nil, 400}, {"GET", "/api/inbox?state=x", "", nil, 400}, {"GET", "/api/inbox?sort=x", "", nil, 400},
		{"GET", "/api/inbox", "", set("X-User-Id", "nobody"), 401},
		{"GET", "/api/session", "", func(r *http.Request) { r.Host = "evil.example" }, 421}, {"GET", "/api/session", "", func(r *http.Request) { r.Host = "desk.example" }, 200},
		{"GET", "/api/session", "", func(r *http.Request) { r.Host = "[::1]:8790" }, 200},
		{"POST", "/api/changes", answer, set("Sec-Fetch-Site", "cross-site"), 403}, {"POST", "/api/changes", answer, set("Content-Type", "text/plain"), 415},
		{"POST", "/api/changes", answer, set("X-User-Id", ""), 401}, {"POST", "/api/changes", `{"kind":"answer","oops":1}`, nil, 400}, {"POST", "/api/changes", answer + answer, nil, 400},
		{"POST", "/api/changes", `{"kind":"explode"}`, nil, 400}, {"POST", "/api/changes", answer, nil, 200}, {"POST", "/api/changes", answer, nil, 409},
		{"POST", "/api/undo", `{}`, nil, 200}, {"POST", "/api/undo", `{}`, nil, 409},
		{"POST", "/api/ask", `{"question":"how many denials"}`, nil, 200}, {"POST", "/api/ask", `{"question":" "}`, nil, 400},
		{"POST", "/api/decisions/collect", `{}`, nil, 200},
	} {
		if code, out := call(c.method, c.url, c.body, c.change); code != c.want {
			t.Errorf("%s %s %s gives %d, want %d: %v", c.method, c.url, c.body, code, c.want, out["error"])
		}
	}
}
