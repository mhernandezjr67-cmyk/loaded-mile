package web

import (
	"crypto/ed25519"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/migrate/internal/pass"
)

// With the shared sign-in on, the old system's patients are only for people who work for
// every agency, and a typed name counts for nothing.
func TestBehindTheGate(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LM_ACCESS_KEYS", file)
	h := gated(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		b, err := signed(q, b)
		if err != nil {
			t.Error(err)
		}
		w.Write(b) //nolint:errcheck // a test
	}))
	ask := func(at, body string, may map[string][]string) (int, string) {
		q := httptest.NewRequest("POST", at, strings.NewReader(body))
		if may != nil {
			q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "migrate", UserID: "U1", Name: "Rae Real", May: may, Method: "POST", Path: at, Expires: time.Now().Add(pass.Life).Unix()}, "K1", key))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		return w.Code, w.Body.String()
	}
	all := map[string][]string{"*": {"trips.work"}}
	for _, c := range []struct {
		at   string
		may  map[string][]string
		want int
	}{{"/api/state", nil, 401}, {"/", nil, 401}, {"/api/state", map[string][]string{"BAY": {"trips.work"}}, 403}, {"/api/state", map[string][]string{"*": {"trips.look"}}, 403}, {"/api/state", all, 200}} {
		if code, _ := ask(c.at, "{}", c.may); code != c.want {
			t.Errorf("%s with %v: %d, want %d", c.at, c.may, code, c.want)
		}
	}
	if _, got := ask("/api/live", `{"person":"The owner","PERSON":"x","note":"n"}`, all); got != `{"note":"n","person":"Rae Real"}` {
		t.Error(got)
	}
	if _, got := ask("/api/plan", `{}`, all); got != `{}` {
		t.Error("a request without a name has to stay as it is:", got)
	}
	t.Setenv("LM_ACCESS_KEYS", "")
	h = gated(http.NotFoundHandler())
	if code, _ := ask("/api/state", "{}", nil); code != 404 {
		t.Error("alone, it works as before:", code)
	}
}
