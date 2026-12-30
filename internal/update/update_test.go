package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var pub, priv, _ = ed25519.GenerateKey(nil)

func sample(body []byte, v string) Manifest {
	s := sha256.Sum256(body)
	return Manifest{App: App, Version: v, Released: "2027-01-02", File: "Loaded-Mile-Demo-" + v + ".exe", Size: int64(len(body)), SHA256: hex.EncodeToString(s[:]), Notes: []string{"A note"}}
}

func host(t *testing.T, manifest, body []byte) *Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/"+ManifestName:
			w.Write(manifest)
		case strings.HasSuffix(r.URL.Path, ".exe"):
			w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	c, err := NewClient(s.URL, pub, "1.1.0", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func seal(t *testing.T, m Manifest) []byte {
	t.Helper()
	b, err := Seal(priv, m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.1.0", "1.0.9", true}, {"1.10.0", "1.9.0", true}, {"2.0.0", "1.99.99", true}, {"1.1.0", "1.1.0", false}, {"1.0.0", "1.1.0", false}, {"1.2", "1.1.0", false}, {"v2.0.0", "1.1.0", false}, {"01.2.0", "1.1.0", false}, {"-1.0.0", "0.0.0", false}} {
		if Newer(c.a, c.b) != c.want {
			t.Errorf("Newer(%s, %s) should be %v", c.a, c.b, c.want)
		}
	}
}

func TestGoodUpdate(t *testing.T) {
	body := bytes.Repeat([]byte("new program "), 5000)
	c := host(t, seal(t, sample(body, "1.2.0")), body)
	m, err := c.Check(context.Background())
	if err != nil || m == nil || m.Version != "1.2.0" {
		t.Fatal(m, err)
	}
	last := 0
	path, err := c.Download(context.Background(), m, func(p int) { last = p })
	if err != nil || last != 100 {
		t.Fatal(err, last)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, body) {
		t.Fatal("wrong bytes")
	}
}

func TestSameAndOlderAreIgnored(t *testing.T) {
	for _, v := range []string{"1.1.0", "1.0.0"} {
		if m, err := host(t, seal(t, sample([]byte("x"), v)), nil).Check(context.Background()); m != nil || err != nil {
			t.Error(v, m, err)
		}
	}
}

func TestTamperingIsRefused(t *testing.T) {
	body := []byte("the real program")
	good := seal(t, sample(body, "1.2.0"))
	var e envelope
	json.Unmarshal(good, &e)
	remake := func(f func(*envelope)) []byte {
		x := envelope{bytes.Clone(e.Payload), bytes.Clone(e.Signature)}
		f(&x)
		b, _ := json.Marshal(x)
		return b
	}
	_, other, _ := ed25519.GenerateKey(nil)
	stranger, _ := Seal(other, sample(body, "1.2.0"))
	raw := func(m Manifest) []byte { // correctly signed, but the contents break a rule
		p, _ := json.Marshal(m)
		b, _ := json.Marshal(envelope{p, ed25519.Sign(priv, append([]byte(signedPrefix), p...))})
		return b
	}
	bad := func(f func(*Manifest)) []byte { m := sample(body, "1.2.0"); f(&m); return raw(m) }
	for name, data := range map[string][]byte{
		"changed version":   remake(func(x *envelope) { x.Payload = bytes.Replace(x.Payload, []byte("1.2.0"), []byte("9.2.0"), 1) }),
		"broken signature":  remake(func(x *envelope) { x.Signature[0] ^= 1 }),
		"no signature":      remake(func(x *envelope) { x.Signature = nil }),
		"someone else's":    stranger,
		"another product":   bad(func(m *Manifest) { m.App = "other" }),
		"path in file name": bad(func(m *Manifest) { m.File = `..\evil.exe` }),
		"address as file":   bad(func(m *Manifest) { m.File = "https://evil.test/a.exe" }),
		"not a program":     bad(func(m *Manifest) { m.File = "a.bat" }),
		"zero size":         bad(func(m *Manifest) { m.Size = 0 }),
		"huge size":         bad(func(m *Manifest) { m.Size = 1 << 40 }),
	} {
		if m, err := host(t, data, body).Check(context.Background()); m != nil || !errors.Is(err, ErrUntrusted) {
			t.Errorf("%s: got %v, %v", name, m, err)
		}
	}
}

func TestBadDownloads(t *testing.T) {
	body := []byte("the real program")
	m := sample(body, "1.2.0")
	for name, sent := range map[string][]byte{"swapped": []byte("the evil program"), "longer": append(bytes.Clone(body), 'x'), "shorter": body[:5], "empty": nil} {
		c := host(t, nil, sent)
		path, err := c.Download(context.Background(), &m, nil)
		if err == nil || path != "" {
			t.Errorf("%s was accepted", name)
		}
		if left, _ := os.ReadDir(c.Dir); len(left) != 0 {
			t.Errorf("%s left files behind", name)
		}
	}
}

func TestNoAnswerIsNotAnAlarm(t *testing.T) {
	c := host(t, []byte("<html>Sign in to the hotel Wi-Fi</html>"), nil)
	if _, err := c.Check(context.Background()); err == nil || errors.Is(err, ErrUntrusted) {
		t.Error("a sign-in page should read as no answer:", err)
	}
	dead := httptest.NewServer(nil)
	dead.Close()
	c.Base = dead.URL + "/"
	if _, err := c.Check(context.Background()); err == nil || errors.Is(err, ErrUntrusted) {
		t.Error("a dead host should read as no answer:", err)
	}
}

func TestOnlySecureAddresses(t *testing.T) {
	for _, a := range []string{"http://updates.test/", "ftp://updates.test/", "updates.test", "", "http://127.0.0.1.evil.test/"} {
		if _, err := NewClient(a, pub, "1.1.0", ""); err == nil {
			t.Errorf("%q was accepted", a)
		}
	}
	if _, err := NewClient("https://updates.test", pub[:5], "1.1.0", ""); err == nil {
		t.Error("short key accepted")
	}
	s := httptest.NewServer(http.RedirectHandler("http://updates.test/latest.json", http.StatusFound))
	defer s.Close()
	c, _ := NewClient(s.URL, pub, "1.1.0", t.TempDir())
	if _, err := c.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "refused redirect") {
		t.Error("a redirect to plain http was followed:", err)
	}
}

func TestReleasesInThePage(t *testing.T) {
	page, err := os.ReadFile("../../dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Releases(page); err != nil {
		t.Fatal(err)
	}
	wrap := func(s string) []byte {
		return []byte(`<script type="application/json" id="releases">` + s + `</script>`)
	}
	for _, s := range []string{"", "[]", `[{"version":"1.0","date":"2026-01-01","notes":["a"]}]`, `[{"version":"1.0.0","date":"2026-01-01","notes":[]}]`, `[{"version":"1.0.0","date":"d","notes":["a"]},{"version":"1.1.0","date":"d","notes":["a"]}]`} {
		if _, err := Releases(wrap(s)); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}

/* The swap itself, with small real programs standing in for the app. */

const stand = `package main
import ("os";"time")
const kind = "KIND"
func main() {
	os.WriteFile(LOG+"-"+kind, []byte("x"), 0o600)
	if kind == "good" { os.WriteFile(HEALTHY, []byte("1.2.0"), 0o600) }
	if kind == "crash" { os.Exit(3) }
	if kind == "hang" { time.Sleep(time.Hour) }
}`

func build(t *testing.T, dir, logs, kind string) string {
	t.Helper()
	src := t.TempDir()
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	code := strings.NewReplacer("KIND", kind, "LOG", q(filepath.Join(logs, "ran")), "HEALTHY", q(filepath.Join(dir, healthyFile))).Replace(stand)
	os.WriteFile(filepath.Join(src, "main.go"), []byte(code), 0o600)
	out := filepath.Join(src, kind+".exe")
	if b, err := exec.Command("go", "build", "-o", out, filepath.Join(src, "main.go")).CombinedOutput(); err != nil {
		t.Fatal(string(b))
	}
	return out
}

func TestSwapAndPutBack(t *testing.T) {
	quick := Timing{Close: 2 * time.Second, Healthy: 3 * time.Second, Retry: 50 * time.Millisecond}
	for _, kind := range []string{"good", "crash", "hang"} {
		t.Run(kind, func(t *testing.T) {
			dir, home := t.TempDir(), t.TempDir()
			oldExe, newExe := build(t, dir, home, "old"), build(t, dir, home, kind)
			target := filepath.Join(home, "Loaded Mile Demo.exe")
			prev, next := filepath.Join(dir, "previous.exe"), filepath.Join(dir, "next.exe")
			copyFile(oldExe, target)
			copyFile(oldExe, prev)
			copyFile(newExe, next)
			body, _ := os.ReadFile(next)
			was, _ := os.ReadFile(oldExe)
			m := sample(body, "1.2.0")
			b, _ := json.Marshal(Plan{Target: target, New: next, Size: m.Size, SHA256: m.SHA256, Previous: prev, From: "1.1.0", Version: "1.2.0"})
			plan := filepath.Join(dir, planFile)
			os.WriteFile(plan, b, 0o600)

			err := Finish(plan, strings.NewReader(""), quick)
			got, _ := os.ReadFile(target)
			if kind == "good" {
				if err != nil || !bytes.Equal(got, body) || LastFailure(dir) != nil || Skipped(dir) != "" {
					t.Fatal("the new version should be in place:", err)
				}
				return
			}
			if err == nil || !bytes.Equal(got, was) {
				t.Fatal("the old version should be back:", err)
			}
			if r := LastFailure(dir); r == nil || r.Version != "1.2.0" || LastFailure(dir) != nil {
				t.Error("the reason should be told once:", r)
			}
			Tidy(dir)
			if Skipped(dir) != "1.2.0" {
				t.Error("the bad version should be remembered")
			}
			for i := 0; ; i++ { // and the old version is running again
				if _, err := os.Stat(filepath.Join(home, "ran-old")); err == nil {
					break
				} else if i > 100 {
					t.Fatal("the old version did not restart")
				}
				time.Sleep(50 * time.Millisecond)
			}
			time.Sleep(200 * time.Millisecond)
		})
	}
}

func TestHelperRefusesAChangedDownloadAndAnOpenApp(t *testing.T) {
	quick := Timing{Close: 200 * time.Millisecond, Healthy: time.Second, Retry: 20 * time.Millisecond}
	dir := t.TempDir()
	exe := build(t, dir, t.TempDir(), "old")
	next := filepath.Join(dir, "next.exe")
	os.WriteFile(next, []byte("changed since"), 0o600)
	m := sample([]byte("what was signed"), "1.2.0")
	b, _ := json.Marshal(Plan{Target: exe, New: next, Size: m.Size, SHA256: m.SHA256, Previous: exe, Version: "1.2.0"})
	plan := filepath.Join(dir, planFile)
	os.WriteFile(plan, b, 0o600)
	was, _ := os.ReadFile(exe)
	r, w := io.Pipe()
	if err := Finish(plan, r, quick); err == nil || !strings.Contains(err.Error(), "did not close") {
		t.Error("it should wait for the app to close:", err)
	}
	w.Close()
	if err := Finish(plan, strings.NewReader(""), quick); err == nil || !strings.Contains(err.Error(), "changed after") {
		t.Error("it should check the file again:", err)
	}
	time.Sleep(300 * time.Millisecond)
	if got, _ := os.ReadFile(exe); !bytes.Equal(got, was) {
		t.Error("the app file was touched")
	}
}
