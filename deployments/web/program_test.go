package web

import (
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"loadedmile/deployments/pass"
)

// While the sign-in is on, another program gets in with the key and nothing else does.
func TestProgramsKey(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "keys")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const key = "0123456789abcdefghijklmnop"
	s := &Server{Keys: &pass.File{Part: "deployments", Path: file}, Programs: key}
	h := s.guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.may(r, "people.manage", "BAY") {
			w.WriteHeader(403)
			return
		}
		w.Write([]byte(s.name(r))) //nolint:errcheck // a test
	}))
	ask := func(user, key string) (int, string) {
		r := httptest.NewRequest("GET", "/v1/anything", nil)
		r.Host = "127.0.0.1"
		r.RemoteAddr = "127.0.0.1:5000"
		if user != "" {
			r.SetBasicAuth(user, key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if c, b := ask("links", key); c != 200 || b != "links" {
		t.Errorf("with the key: %d %s", c, b)
	}
	for _, k := range []string{key + "x", key[1:], ""} {
		if c, _ := ask("links", k); c != 401 {
			t.Errorf("with %q: %d", k, c)
		}
	}
	if c, _ := ask("", ""); c != 401 {
		t.Errorf("without a key: %d", c)
	}
	s.Programs = ""
	if c, _ := ask("links", ""); c != 401 {
		t.Errorf("no key is set, and an empty one gets in: %d", c)
	}
}
