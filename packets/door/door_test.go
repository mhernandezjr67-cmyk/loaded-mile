package door

import (
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"loadedmile/packets/pass"
)

func TestWhoGetsIn(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	_, stranger, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "public.txt")
	os.WriteFile(file, []byte("k1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600)
	const program = "a-long-enough-key-for-programs"
	t.Setenv("LM_ACCESS_KEYS", file)
	t.Setenv("KEY", program)
	h := FromEnv("packets", "KEY").Guard([]string{"/healthz"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		say := ""
		for _, x := range []struct {
			name string
			ok   bool
		}{{"P", Program(r.Context())}, {"a", Person(r.Context(), "A", "mail.look")}, {"b", Person(r.Context(), "B", "mail.look")}, {"w", Person(r.Context(), "A", "mail.work", "x")}, {"*", Person(r.Context(), "", "mail.look")}} {
			if x.ok {
				say += x.name
			}
		}
		w.Write([]byte(say + "|" + Name(r.Context(), "typed")))
	}))
	good := func(edit func(*pass.Pass), k ed25519.PrivateKey) string {
		p := pass.Pass{Part: "packets", UserID: "ms", Name: "Maya Salinas", May: map[string][]string{"A": {"mail.look"}}, Method: "GET", Path: "/x", Expires: time.Now().Add(20 * time.Second).Unix()}
		if edit != nil {
			edit(&p)
		}
		return pass.Sign(p, "k1", k)
	}
	for _, c := range []struct{ name, path, pass, key, want string }{
		{"nobody", "/x", "", "", "401"},
		{"nobody, on the open page", "/healthz", "", "", "|"},
		{"a person", "/x", good(nil, key), "", "a|Maya Salinas"},
		{"a person for everything", "/x", good(func(p *pass.Pass) { p.May = map[string][]string{"*": {"mail.look", "mail.work"}} }, key), "", "abw*|Maya Salinas"},
		{"signed by a stranger", "/x", good(nil, stranger), "", "401"},
		{"for another part", "/x", good(func(p *pass.Pass) { p.Part = "gateway" }, key), "", "401"},
		{"too old", "/x", good(func(p *pass.Pass) { p.Expires = time.Now().Add(-time.Minute).Unix() }, key), "", "401"},
		{"for another address", "/y", good(nil, key), "", "401"},
		{"a program", "/x", "", program, "P|another program"},
		{"a wrong key", "/x", "", "wrong", "401"},
		{"a browser with a program's key and a bad pass", "/x", "rubbish", program, "401"},
	} {
		r := httptest.NewRequest("GET", c.path, nil)
		if c.pass != "" {
			r.Header.Set(pass.Header, c.pass)
		}
		if c.key != "" {
			r.SetBasicAuth("app", c.key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		got := w.Body.String()
		if w.Code != 200 {
			got = "401"
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	t.Setenv("LM_ACCESS_KEYS", "")
	w := httptest.NewRecorder()
	FromEnv("packets", "KEY").Guard(nil, h).ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
	if Person(httptest.NewRequest("GET", "/", nil).Context(), "A", "mail.look") {
		t.Error("a request that no door has seen got in")
	}
}
