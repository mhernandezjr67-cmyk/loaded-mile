package oa_test

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"loadedmile/claims/oa"
	"loadedmile/claims/pretend"
)

const name = "PRETENDBILL_OATEST_837P_000000001.837"

var body = []byte("ISA*00*          *00*          *ZZ*PRETENDBILL    *ZZ*330897513      *261230*1405*^*00501*000000001*0*T*:~" + strings.Repeat("X", 200_000))

func server(t *testing.T) (*pretend.Server, oa.Config, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := pretend.Start(dir, "pretend", "made-up", &pretend.House{User: "pretend"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	t.Setenv("PW", "made-up")
	return s, oa.Config{Host: "127.0.0.1", Port: s.Port, Username: "pretend", PasswordEnv: "PW", HostKey: s.HostKey, Inbound: "inbound", Outbound: "outbound", TimeoutSeconds: 5, Test: true}, dir
}

func open(t *testing.T, c oa.Config) *oa.Box {
	t.Helper()
	b, err := oa.Open(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

// Nothing in this project may reach a real clearinghouse by accident.
func TestNeverLeavesThisComputer(t *testing.T) {
	_, c, _ := server(t)
	for _, h := range []string{oa.OfficeAllyHost, "8.8.8.8", "10.0.0.5", "localhost.example.com", "0.0.0.0", "127.0.0.1.example.com"} {
		c.Host = h
		if _, err := oa.Open(c); !errors.Is(err, oa.ErrLive) {
			t.Errorf("%s: %v", h, err)
		}
	}
	for _, h := range []string{"localhost", "LOCALHOST"} {
		c.Host = h
		open(t, c)
	}
}

func TestSettingsAreChecked(t *testing.T) {
	_, good, _ := server(t)
	for what, f := range map[string]func(*oa.Config){
		"no host": func(c *oa.Config) { c.Host = "" }, "no port": func(c *oa.Config) { c.Port = 0 }, "no user": func(c *oa.Config) { c.Username = "" }, "no folder": func(c *oa.Config) { c.Inbound = "" },
		"no password": func(c *oa.Config) { c.PasswordEnv = "" }, "both": func(c *oa.Config) { c.KeyFile = "k" }, "no host key": func(c *oa.Config) { c.HostKey = "" }, "bad host key": func(c *oa.Config) { c.HostKey = "ssh-ed25519 zzz" },
		"empty password": func(c *oa.Config) { c.PasswordEnv = "NOT_SET_ANYWHERE" }, "wrong user": func(c *oa.Config) { c.Username = "someone" }, "missing key file": func(c *oa.Config) { c.PasswordEnv, c.KeyFile = "", "/nope" },
	} {
		c := good
		f(&c)
		if _, err := oa.Open(c); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
	other, _, _ := server(t)
	good.HostKey = other.HostKey
	if _, err := oa.Open(good); err == nil {
		t.Error("a server with the wrong key was trusted")
	}
}

func TestUploadAndDownload(t *testing.T) {
	s, c, dir := server(t)
	b := open(t, c)
	if err := b.Put(name, body); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "inbound", name)); string(got) != string(body) {
		t.Error("the file arrived changed")
	}
	if err := b.Put(name, body); !errors.Is(err, oa.ErrUnsure) {
		t.Errorf("a second file with the same name: %v", err)
	}
	if err := s.Drop("reply.txt", body); err != nil {
		t.Fatal(err)
	}
	l, err := b.List()
	if err != nil || len(l) != 1 {
		t.Fatal(l, err)
	}
	if got, err := b.Get(l[0]); err != nil || string(got) != string(body) {
		t.Error("the reply came back changed", err)
	}
	l[0].Size--
	if _, err := b.Get(l[0]); err == nil {
		t.Error("a reply of the wrong size was accepted")
	}
	if _, err := b.Get(oa.Remote{Name: "../inbound/" + name}); err == nil {
		t.Error("a path was accepted as a file name")
	}
}

func TestFileNames(t *testing.T) {
	_, c, _ := server(t)
	b := open(t, c)
	for _, n := range []string{"PRETENDBILL_837P_1.837", "PRETENDBILL_OATEST_1.837", "a/../OATEST_837P.837", "OATEST_837P.exe", "OA_TEST_837P_1.837"} {
		if err := b.Put(n, body); err == nil {
			t.Errorf("%s was sent", n)
		}
	}
	if err := b.Put(name, []byte(strings.Replace(string(body), "*T*:", "*P*:", 1))); err == nil {
		t.Error("a production file went out under a test name")
	}
	if n := oa.ClaimFileName("X1", "000000009", false, false) + oa.ClaimFileName("X1", "000000010", true, true); n != "X1_837P_000000009.837X1_OATEST_837I_000000010.837" {
		t.Error(n)
	}
}

func TestCutConnectionIsUnsure(t *testing.T) {
	s, c, _ := server(t)
	b := open(t, c)
	s.CutUploadsAfter.Store(50_000)
	if err := b.Put(name, body); !errors.Is(err, oa.ErrUnsure) {
		t.Errorf("want unsure, got %v", err)
	}
}

func TestServerStaysInItsFolder(t *testing.T) {
	_, c, dir := server(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "secret.txt"), []byte("no"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Outbound = "../"
	b := open(t, c)
	l, err := b.List()
	if err != nil {
		return
	}
	for _, f := range l {
		if f.Name == "secret.txt" {
			t.Error("the pretend server showed a file outside its folder")
		}
	}
}

func TestTry(t *testing.T) {
	_, good, dir := server(t)
	if r := oa.Try(good); !r.OK || len(r.Steps) != 5 || !strings.HasPrefix(r.Print, "SHA256:") {
		t.Fatalf("%+v", r)
	}
	if l, _ := os.ReadDir(filepath.Join(dir, "inbound")); len(l) != 0 {
		t.Error("the check left something on the server")
	}
	other, _, _ := server(t)
	for want, change := range map[string]func(*oa.Config){
		"allow_live":            func(c *oa.Config) { c.Host = oa.OfficeAllyHost },
		"No password was sent":  func(c *oa.Config) { c.HostKey = "" },
		"could not sign in":     func(c *oa.Config) { c.HostKey = other.HostKey },
		"could not sign in to ": func(c *oa.Config) { c.Username = "someone" },
		"could not reach":       func(c *oa.Config) { c.Port = 1 },
		"file does not exist":   func(c *oa.Config) { c.Inbound = "nowhere" },
		"could not list":        func(c *oa.Config) { c.Outbound = "nowhere" },
	} {
		c := good
		change(&c)
		r := oa.Try(c)
		last := ""
		for _, s := range r.Steps {
			if !s.OK {
				last += s.Detail + "\n"
			}
		}
		if r.OK || !strings.Contains(last, want) {
			t.Errorf("want %q: %+v", want, r)
		}
	}
	c := good
	c.HostKey = ""
	if r := oa.Try(c); strings.TrimSpace(r.ServerKey) != strings.TrimSpace(good.HostKey) {
		t.Errorf("%q and not %q", r.ServerKey, good.HostKey)
	}
}

// wire stands between the program and the server, and can stop passing things on.
type wire struct {
	left atomic.Int64 // bytes from the program that still get through
	slow time.Duration
}

func (w *wire) start(t *testing.T, to int) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			from, err := l.Accept()
			if err != nil {
				return
			}
			on, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(to)))
			if err != nil {
				return
			}
			go io.Copy(from, on)
			go func() {
				defer on.Close()
				for buf := make([]byte, 4096); ; {
					n, err := from.Read(buf)
					if err != nil {
						return
					}
					time.Sleep(w.slow)
					if w.left.Add(int64(-n)) < 0 {
						select {} // still connected, and silent
					}
					if _, err = on.Write(buf[:n]); err != nil {
						return
					}
				}
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

// A server that stays connected and says nothing must not hold the program for ever.
func TestASilentServer(t *testing.T) {
	for what, f := range map[string]struct {
		left   int64
		unsure bool
		do     func(b *oa.Box) error
	}{
		"the list":            {0, false, func(b *oa.Box) error { _, err := b.List(); return err }},
		"a download":          {0, false, func(b *oa.Box) error { _, err := b.Get(oa.Remote{Name: "x"}); return err }},
		"before the upload":   {0, false, func(b *oa.Box) error { return b.Put(name, body) }},
		"during the upload":   {60_000, true, func(b *oa.Box) error { return b.Put(name, body) }},
		"saying goodbye":      {0, false, func(b *oa.Box) error { b.Close(); return errors.New("over") }},
		"after a quiet while": {1 << 40, false, func(b *oa.Box) error { time.Sleep(4 * time.Second); return b.Put(name, body) }},
	} {
		t.Run(what, func(t *testing.T) {
			_, c, _ := server(t)
			w := &wire{}
			w.left.Store(1 << 40)
			c.Port, c.TimeoutSeconds = w.start(t, c.Port), 1
			b, err := oa.Open(c)
			if err != nil {
				t.Fatal(err)
			}
			w.left.Store(f.left)
			done := make(chan error, 1)
			go func() { err := f.do(b); b.Close(); done <- err }()
			select {
			case err = <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("still waiting")
			}
			if (err == nil) != (f.left > 1<<30) || errors.Is(err, oa.ErrUnsure) != f.unsure {
				t.Error(err)
			}
		})
	}
	t.Run("signing in", func(t *testing.T) {
		_, c, _ := server(t)
		w := &wire{}
		c.Port, c.TimeoutSeconds = w.start(t, c.Port), 1
		if _, err := oa.Open(c); err == nil {
			t.Error("opened")
		}
	})
	t.Run("a slow one is fine", func(t *testing.T) {
		_, c, _ := server(t)
		w := &wire{slow: 90 * time.Millisecond}
		w.left.Store(1 << 40)
		c.Port, c.TimeoutSeconds = w.start(t, c.Port), 1
		b := open(t, c)
		since := time.Now()
		if err := b.Put(name, body); err != nil || time.Since(since) < 3500*time.Millisecond {
			t.Error(err, time.Since(since))
		}
	})
}
