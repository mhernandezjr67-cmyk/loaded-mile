package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/agencies/desk"
	"loadedmile/agencies/ojson"
	"loadedmile/agencies/parts"
	"loadedmile/agencies/profile"
	"loadedmile/agencies/scratch"
)

func build(t *testing.T) string {
	exe := filepath.Join(t.TempDir(), "agencies")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return exe
}

// The program is killed again and again while it writes agencies into the files of other parts,
// and other people save the same files. No file may ever be broken, and nothing may be lost.
func TestCrashes(t *testing.T) {
	exe, dsn, dir, ctx := build(t), scratch.DB(t), t.TempDir(), context.Background()
	const key = "a-made-up-key-for-this-test-only"
	kept, mu := map[string]map[string]any{}, sync.Mutex{}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if rand.IntN(5) == 0 {
			w.WriteHeader(503)
			return
		}
		if r.Method == "PUT" {
			m := map[string]any{}
			if json.NewDecoder(r.Body).Decode(&m) == nil {
				kept[r.URL.Path] = m
			}
		}
		if kept[r.URL.Path] == nil {
			w.WriteHeader(404)
			w.Write([]byte(`{"code":"not_found"}`)) //nolint:errcheck // a test
			return
		}
		json.NewEncoder(w).Encode(kept[r.URL.Path]) //nolint:errcheck // a test
	}))
	defer web.Close()
	env := append(os.Environ(), "DATABASE_URL="+dsn, "CLIENTS_URL="+web.URL, "LM_CLIENTS_KEY="+key, "LM_ACCESS_KEYS=")
	files := map[string]string{}
	for _, p := range []string{"app", "gateway", "packets", "collections", "coverage"} {
		files[p] = filepath.Join(dir, p+".json")
		if err := os.WriteFile(files[p], []byte(`{"made_up_data": true, "edits": 0, "agencies": []}`), 0o600); err != nil {
			t.Fatal(err)
		}
		env = append(env, strings.ToUpper(p)+"_SETUP="+files[p])
	}
	if err := desk.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	s, err := desk.Open(ctx, dsn, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	office := map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}
	one, two := &desk.Who{ID: "1", Name: "One", May: office}, &desk.Who{ID: "2", Name: "Two", May: office}

	stop, kills := make(chan struct{}), 0
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			c := exec.Command(exe, "serve", "-addr", "127.0.0.1:0", "-every", "10ms")
			c.Env = env
			if err := c.Start(); err != nil {
				t.Error(err)
				return
			}
			select {
			case <-stop:
				c.Process.Kill() //nolint:errcheck // the test is over
				c.Wait()         //nolint:errcheck // killed on purpose
				return
			case <-time.After(time.Duration(60+rand.IntN(250)) * time.Millisecond):
			}
			c.Process.Kill() //nolint:errcheck // on purpose
			c.Wait()         //nolint:errcheck // killed on purpose
			kills++
		}
	})
	// Somebody reads every file all the time: it must be whole at every moment.
	wg.Go(func() {
		for {
			for name, f := range files {
				b, err := os.ReadFile(f)
				if err != nil || !json.Valid(b) {
					t.Errorf("%s was broken for a moment: %v", name, err)
					return
				}
			}
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
		}
	})
	const n = 25
	for round := range 3 {
		for i := range n {
			p := profile.Sample(fmt.Sprintf("AG%d", i), i)
			p.Fee.PercentBps = int64(700 + round)
			p.Name = fmt.Sprintf("Round %d", round)
			v, err := s.Save(ctx, one, p, round, "A change for the test")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Decide(ctx, two, p.AgencyID, v, true); err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	good := func() (bad string) {
		for name, f := range files {
			b, _ := os.ReadFile(f)
			v, err := ojson.Parse(b)
			if err != nil {
				return name + ": " + err.Error()
			}
			for i := range n {
				at := "name"
				if name == "app" {
					at = "billing.name"
				}
				got, _ := ojson.Get(v, fmt.Sprintf("agencies[agency_id=AG%d].%s", i, at))
				if got != "Round 2" {
					return fmt.Sprintf("%s: AG%d is %v", name, i, got)
				}
			}
			if l := v.(*ojson.Object).Vals["agencies"].(*ojson.List); len(l.Items) != n {
				return fmt.Sprintf("%s has %d agencies", name, len(l.Items))
			}
		}
		mu.Lock()
		defer mu.Unlock()
		for i := range n {
			if m := kept[fmt.Sprintf("/v1/agencies/AG%d", i)]; m == nil || m["name"] != "Round 2" {
				return fmt.Sprintf("clients: AG%d", i)
			}
		}
		return ""
	}
	// A part that did not answer is tried again after a minute or more; a person can ask for it at once.
	why := "nothing"
	for range 400 {
		if why = good(); why == "" {
			break
		}
		if _, err := s.DB.Exec(ctx, "UPDATE parts SET state='waiting', version=0 WHERE state='trying'"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	close(stop)
	wg.Wait()
	if why != "" || kills < 10 {
		t.Fatalf("%s, after %d deaths", why, kills)
	}
	var wrong int
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM (SELECT agency_id FROM parts WHERE version<>3 AND part<>'drugs') x").Scan(&wrong); err != nil || wrong != 0 {
		t.Logf("%d parts were still being written when the test ended (%v)", wrong, err)
	}
	for _, f := range files {
		l, _ := filepath.Glob(f + ".before-*")
		if len(l) > parts.Copies+1 {
			t.Errorf("%d old copies of %s", len(l), f)
		}
		if l, _ = filepath.Glob(f + ".new-*"); len(l) > 1 {
			t.Errorf("%d half files beside %s", len(l), f)
		}
	}
	t.Logf("%d deaths", kills)
}

func TestCommands(t *testing.T) {
	exe, dsn := build(t), scratch.DB(t)
	run := func(want string, more []string, args ...string) {
		t.Helper()
		c := exec.Command(exe, args...)
		c.Env = append(append(os.Environ(), "DATABASE_URL="+dsn, "LM_TEST=", "LM_ACCESS_KEYS="+filepath.Join(t.TempDir(), "gone")), more...)
		out, err := c.CombinedOutput()
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(string(out), want)) {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	run("", nil, "migrate")
	run("answers only on this computer", nil, "serve", "-addr", "0.0.0.0:8180")
	run("only for tests", nil, "serve", "-clock-file", "x")
	run("the sign-in's keys", nil, "serve", "-demo")
	run("is not on this computer", []string{"LM_ACCESS_KEYS=", "CLIENTS_URL=http://example.com:80"}, "serve")
	run("is not an address", []string{"LM_ACCESS_KEYS=", "CLIENTS_URL=127.0.0.1:80"}, "serve")
	run("", nil, "parts")
	run("no command", nil, "nothing")
	run("", nil, "demo")
	run("already has agencies", nil, "demo")
}

// An address that somebody else has is said at once. The program does not hang, and does not say that it is ready.
func TestTaken(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close() //nolint:errcheck // the test is over
	exe, dsn := build(t), scratch.DB(t)
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	c := exec.CommandContext(ctx, exe, "serve", "-addr", l.Addr().String())
	c.Env = append(os.Environ(), "DATABASE_URL="+dsn, "LM_ACCESS_KEYS=")
	if out, err := c.CombinedOutput(); err == nil || ctx.Err() != nil || !strings.Contains(string(out), "bind") || strings.Contains(string(out), "is ready") {
		t.Errorf("%v %v\n%s", err, ctx.Err(), out)
	}
}
