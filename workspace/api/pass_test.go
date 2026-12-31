package api

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"loadedmile/workspace/desk"
	"loadedmile/workspace/pass"
	"loadedmile/workspace/sample"
)

// Behind the gate, nothing is believed but the pass, and nothing outside its agencies
// is shown, counted, searched, changed or answered.
func TestBehindTheGate(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LM_ACCESS_KEYS", file)
	d, err := desk.Open(sample.Book{N: 20_000}, "")
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(d, fstest.MapFS{"index.html": {Data: []byte("<!DOCTYPE html>")}})
	ask := func(user, method, at, body string, may map[string][]string) (int, map[string]any, string) {
		t.Helper()
		r := httptest.NewRequest(method, at, strings.NewReader(body))
		r.Host = "127.0.0.1:8790"
		r.Header.Set("X-User-Id", "msalinas") // what the browser claims counts for nothing
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if may != nil {
			r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "workspace", UserID: user, May: may, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "K1", key))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		out := map[string]any{}
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out, w.Body.String()
	}
	for _, at := range []string{"/", "/api/session", "/api/inbox", "/api/decisions"} {
		if code, out, _ := ask("", "GET", at, "", nil); code != 401 || out["code"] != "no_pass" {
			t.Errorf("%s without a pass: %d %v", at, code, out)
		}
	}
	if code, _, _ := ask("", "GET", "/healthz", "", nil); code != 200 {
		t.Error("the health page has to work without one")
	}
	all, bay := map[string][]string{"*": {look, work}}, map[string][]string{"BAY": {look, work}, "CFA": {look}}
	_, whole, _ := ask("kpham", "GET", "/api/inbox?limit=500&state=all", "", all)
	other, reading := "", ""
	for _, x := range whole["rows"].([]any) {
		switch r := x.(map[string]any); r["agency_id"] {
		case "BAY":
		case "CFA":
			reading = r["item_id"].(string)
		default:
			other = r["item_id"].(string)
		}
	}
	item, _ := d.Item(other)
	trip := "/api/trips/" + item.AgencyID + "/" + item.TripID
	if code, _, _ := ask("kpham", "GET", trip, "", all); code != 200 {
		t.Fatal("someone with every agency cannot open the trip")
	}
	for _, x := range []struct {
		method, at, body string
		code             int
	}{
		{"GET", trip, "", 404}, {"GET", "/api/items/" + other, "", 404},
		{"POST", "/api/changes", `{"kind":"park","until":"2027-01-09","items":[{"item_id":"` + other + `"}]}`, 400},
		{"POST", "/api/changes", `{"kind":"park","until":"2027-01-09","items":[{"item_id":"` + reading + `"}]}`, 400}, // may read there, not change
		{"POST", "/api/changes", `{"kind":"note","text":"hello","agency_id":"` + item.AgencyID + `","trip_id":"` + item.TripID + `"}`, 400},
		{"POST", "/api/changes", `{"kind":"flag","record_id":"event-1","agency_id":"` + item.AgencyID + `","trip_id":"` + item.TripID + `"}`, 400},
	} {
		if code, out, _ := ask("kpham", x.method, x.at, x.body, bay); code != x.code {
			t.Errorf("%s %s %s gives %d: %v", x.method, x.at, x.body, code, out)
		}
	}
	// Every list and count, compared with what is really there.
	full := func(at string) string { _, _, s := ask("kpham", "GET", at, "", bay); return s }
	for _, at := range []string{"/api/inbox?limit=500&state=all", "/api/trips?limit=500", "/api/trips?q=" + item.TripID, "/api/trips?q=okon&limit=500", "/api/activity?limit=500", "/api/inbox?limit=5&agency_id=" + item.AgencyID} {
		s := full(at)
		for _, a := range d.About().Agencies {
			if a.AgencyID != "BAY" && a.AgencyID != "CFA" && strings.Contains(s, `"agency_id":"`+a.AgencyID+`"`) {
				t.Errorf("%s shows %s", at, a.AgencyID)
			}
		}
	}
	_, some, text := ask("kpham", "GET", "/api/inbox?limit=0", "", bay)
	if n := len(some["by_agency"].(map[string]any)); n != 2 {
		t.Errorf("the counts cover %d agencies: %s", n, text)
	}
	if _, s, _ := ask("kpham", "GET", "/api/session", "", bay); s["you"] != "kpham" || len(s["agencies"].([]any)) != 2 {
		t.Errorf("the session says %v", s["you"])
	}
	question := func(q string) string {
		_, _, s := ask("kpham", "POST", "/api/ask", `{"question":"`+q+`"}`, bay)
		return s
	}
	if s := question("why was trip " + item.TripID + " denied?"); strings.Contains(s, item.TripID) {
		t.Errorf("the ask box told: %s", s)
	}
	if s := question("which agency has the most money waiting"); strings.Count(s, "worth") > 2 {
		t.Errorf("the ask box counted other agencies: %s", s)
	}
	name := ""
	for _, a := range d.About().Agencies {
		if a.AgencyID == item.AgencyID {
			name = a.Name
		}
	}
	if s := question("how many items at " + name); strings.Contains(s, `"answered":true`) {
		t.Errorf("it counted %s: %s", name, s)
	}
	// Choosing the whole list chooses only what may be changed.
	_, in, _ := ask("kpham", "GET", "/api/inbox?limit=0&agency_id=BAY", "", bay)
	n := int(in["total"].(map[string]any)["items"].(float64))
	body, _ := json.Marshal(map[string]any{"kind": "park", "until": "2027-01-09", "match": map[string]any{"state": "open", "expect": n}})
	code, out, _ := ask("kpham", "POST", "/api/changes", string(body), bay)
	if code != 200 || len(out["changed"].([]any)) != n {
		t.Errorf("choosing everything: %d %v", code, out["error"])
	}
	// Nobody undoes a change at an agency that is not theirs.
	if code, _, _ := ask("dreyes", "POST", "/api/undo", `{"change_id":"change-1"}`, map[string][]string{"CFA": {look, work}}); code != 400 {
		t.Errorf("someone else undid it: %d", code)
	}
	if code, _, _ := ask("stranger", "POST", "/api/undo", `{}`, all); code != 400 {
		t.Errorf("a person this part does not know: %d", code)
	}
	// Without readable keys it shows nothing at all, rather than everything.
	t.Setenv("LM_ACCESS_KEYS", file+".gone")
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/inbox", nil)
	r.Host = "127.0.0.1:8790"
	r.Header.Set("X-User-Id", "msalinas")
	Handler(d, fstest.MapFS{}).ServeHTTP(w, r)
	if w.Code != 401 {
		t.Errorf("with its keys gone it answered %d", w.Code)
	}
}
