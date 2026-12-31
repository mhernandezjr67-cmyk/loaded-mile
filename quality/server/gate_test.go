package server

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/state/pass"
)

// Behind the shared sign-in, a billing manager's rights open nothing here: the
// medical director has to have put the person on the quality team.
func TestBehindTheSharedSignIn(t *testing.T) {
	r := start(t)
	r.quiet()
	r.arrest("T1", "BAY-101")
	pub, key, err := ed25519.GenerateKey(nil)
	r.ok(err)
	file := filepath.Join(t.TempDir(), "keys")
	r.ok(os.WriteFile(file, []byte("k1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600))
	t.Setenv("LM_ACCESS_KEYS", file)
	r.s.Gated = true
	r.ok(r.s.AddAgency(t.Context(), "NEW", "New agency"))
	web := httptest.NewServer(r.s.Handler())
	defer web.Close()
	call := func(user string, may map[string][]string, method, path, body string, want int) map[string]any {
		t.Helper()
		q, _ := http.NewRequest(method, web.URL+path, strings.NewReader(body))
		if user != "" {
			q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "quality", UserID: user, Name: user, May: may, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", key))
		}
		res, err := http.DefaultClient.Do(q)
		r.ok(err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Errorf("%q %s %s: %d, wanted %d: %s", user, method, path, res.StatusCode, want, b)
		}
		out := map[string]any{}
		json.Unmarshal(b, &out) //nolint:errcheck // seen above
		return out
	}
	boss := map[string][]string{"*": {"trips.look", "trips.work", "bills.look", "bills.work", "people.manage", "log.look"}}
	call("", nil, "GET", a+"/reviews", "", 401)
	call("boss", boss, "GET", a+"/reviews", "", 403)
	call("boss", boss, "GET", a+"/reviews/T1", "", 403)
	call("rev", nil, "GET", a+"/reviews", "", 200)
	call("rev", nil, "GET", "/api/agencies/B/reviews", "", 403)
	call("rev", nil, "POST", "/api/sign-in", `{}`, 400)
	// The first director of an agency, once.
	me := call("boss", boss, "GET", "/api/me", "", 200)
	if n := len(me["agencies"].([]any)); n != 1 {
		t.Errorf("the manager sees %d agencies, wanted only the one without a director", n)
	}
	call("boss", boss, "POST", a+"/start", `{"user_id":"boss","name":"Boss"}`, 409)
	call("rev", nil, "POST", "/api/agencies/NEW/start", `{"user_id":"rev","name":"R"}`, 403)
	call("boss", boss, "POST", "/api/agencies/NEW/start", `{"user_id":"doc-new","name":"Dr. New"}`, 200)
	call("boss", boss, "POST", "/api/agencies/NEW/start", `{"user_id":"boss","name":"Boss"}`, 409)
	call("doc-new", nil, "GET", "/api/agencies/NEW/people", "", 200)
	call("doc-new", nil, "POST", "/api/agencies/NEW/people", `{"user_id":"r9","name":"R","role":"reviewer"}`, 200)
	call("r9", nil, "GET", "/api/agencies/NEW/reviews", "", 200)
	call("boss", boss, "GET", "/api/agencies/NEW/reviews", "", 403)
}
