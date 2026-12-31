package desk

import (
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"loadedmile/series"
	"loadedmile/series/door"
	"loadedmile/series/pass"
)

func TestSignedIn(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	file := t.TempDir() + "/keys.txt"
	if err := os.WriteFile(file, []byte("k "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const program = "a-key-for-programs-that-is-long"
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("LM_SERIES_KEY", program)
	s := open(t, t.TempDir())
	if _, err := s.Take(feed(), "dispatch"); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(entry("agency", "", series.Agency{AgencyID: "BAY", Name: "Bayline"})); err != nil {
		t.Fatal(err)
	}
	h := Guarded(s, door.FromEnv("series", "LM_SERIES_KEY"))
	ask := func(method, path, form string, may map[string][]string, basic string) (int, string) {
		r := httptest.NewRequest(method, "http://127.0.0.1:8990"+path, strings.NewReader(form))
		if method == "POST" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if may != nil {
			r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "series", UserID: "ms", Name: "Maya Salinas", May: may, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}, "k", key))
		}
		if basic != "" {
			r.SetBasicAuth("rounds", basic)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	look, work := map[string][]string{"BAY": {"bills.look"}}, map[string][]string{"BAY": {"bills.look", "bills.work"}}
	other := map[string][]string{"ELM": {"bills.look", "bills.work"}}
	const at, facts = "/patients/BAY/P%201", "by=Somebody+Else&last_name=Pickering&first_name=Dale&birth_date=1944-07-15"
	for _, c := range []struct {
		name, method, path, form string
		may                      map[string][]string
		basic                    string
		want                     int
	}{
		{"nobody", "GET", "/", "", nil, "", 401},
		{"nobody, health", "GET", "/healthz", "", nil, "", 200},
		{"looks", "GET", at, "", look, "", 200},
		{"looks, may not change", "POST", at + "/patient", facts, look, "", 403},
		{"other agency looks", "GET", at, "", other, "", 403},
		{"other agency prints", "GET", at + "/request", "", other, "", 403},
		{"other agency's facts", "GET", "/agencies/BAY", "", other, "", 403},
		{"other agency changes", "POST", at + "/patient", facts, other, "", 403},
		{"other agency changes facts", "POST", "/agencies/BAY", "by=x&name=y", other, "", 403},
		{"a person and the JSON", "GET", "/v1/cases", "", work, "", 403},
		{"a program", "GET", "/v1/cases", "", nil, program, 200},
		{"a wrong key", "GET", "/v1/cases", "", nil, program + "x", 401},
		{"a program and a page", "GET", at, "", nil, program, 403},
		{"changes", "POST", at + "/patient", facts, work, "", http.StatusSeeOther},
	} {
		if code, x := ask(c.method, c.path, c.form, c.may, c.basic); code != c.want {
			t.Errorf("%s: %d, want %d: %.80s", c.name, code, c.want, x)
		}
	}
	if _, h := s.Case("BAY", "P 1"); h[len(h)-1].By != "Maya Salinas" {
		t.Errorf("written down by %q: the typed name counted", h[len(h)-1].By)
	}
	for _, path := range []string{"/", "/?agency_id=BAY"} {
		if _, x := ask("GET", path, "", other, ""); strings.Contains(x, "Pickering") || strings.Contains(x, `/agencies/BAY`) {
			t.Error(path, "shows another agency's patient")
		}
		if _, x := ask("GET", path, "", look, ""); !strings.Contains(x, "Pickering") {
			t.Error(path, "hides the own patient")
		}
	}
	if _, x := ask("GET", at, "", look, ""); strings.Contains(x, "<form") {
		t.Error("somebody who may only look is shown forms")
	}
	if _, x := ask("GET", at, "", work, ""); !strings.Contains(x, "<form") || strings.Contains(x, "Your name") {
		t.Error("the forms are missing, or ask for a name")
	}
}
