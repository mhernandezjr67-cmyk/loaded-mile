package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRoutesComeFromCodeAndREADME(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "web.go", `package x
func f() { m.HandleFunc("GET /v1/trips/{trip_id}", a); m.HandleFunc("POST /v1/trips", b) }`)
	write(t, dir, "README.md", "# X\n\n### `POST /v1/trips`\n\n```json\n{\"trip_id\": \"T1\"}\n```\n\n### Other\n\n```json\n{\"not\": \"for trips\"}\n```\n\n| `POST /steps/{trip_id}` | `{\"step\": \"arrived\"}` | ok |\n")
	got := map[string]int{}
	for _, r := range routes(dir, "/api/{agency_id}") {
		got[r.String()] = len(r.bodies)
	}
	want := map[string]int{"GET /v1/trips/{trip_id}": 0, "POST /v1/trips": 0, "POST /api/{agency_id}/v1/trips": 1, "POST /api/{agency_id}/steps/{trip_id}": 1}
	for k, n := range want {
		if m, ok := got[k]; !ok || m != n {
			t.Errorf("%s: %d examples, found %v; all: %v", k, m, ok, got)
		}
	}
}

// A door with planted faults: each kind has to be noticed, and a good door must pass.
func TestAttackNoticesFaults(t *testing.T) {
	readme := "### `POST /v1/trips`\n\n```json\n{\"trip_id\": \"T1\", \"miles\": 4}\n```\n"
	run := func(h http.Handler) map[string]bool {
		s := httptest.NewServer(h)
		defer s.Close()
		dir := t.TempDir()
		write(t, dir, "README.md", readme)
		write(t, dir, "web.go", `package x // "GET /v1/trips/{trip_id}"`)
		d := &door{name: "x", base: s.URL, folder: dir, entry: entry{header: map[string]string{"X-User-Id": "a"}}, r: rand.New(rand.NewPCG(1, 1)), seen: map[string][]string{}, faults: map[string]*Fault{}, open: map[string]int{}, deep: map[string]int{}, codes: map[int]int{}, c: s.Client()}
		list := routes(dir, "")
		for _, r := range list {
			if r.method == "GET" {
				for range 200 {
					d.send(context.Background(), ask{route: r.String(), method: "GET", path: d.fill(r.path), signed: true})
				}
				continue
			}
			for n, b := range bodies {
				if n != "30 MB" {
					d.send(context.Background(), ask{route: r.String(), method: r.method, path: r.path, body: b(), signed: true, what: n})
				}
			}
		}
		d.open["/v1/trips/{trip_id}"] = 1000
		d.strangers(context.Background(), list)
		kinds := map[string]bool{}
		for _, f := range d.faults {
			kinds[f.Kind] = true
		}
		return kinds
	}
	bad := http.NewServeMux()
	bad.HandleFunc("GET /v1/trips/{trip_id}", func(w http.ResponseWriter, r *http.Request) {
		if strings.ContainsRune(r.PathValue("trip_id"), 0) {
			http.Error(w, "ERROR: invalid byte sequence (SQLSTATE 22021)", 500)
			return
		}
		fmt.Fprintf(w, `{"trip_id": "T1", "patient": %q}`, strings.Repeat("Sample ", 60))
	})
	bad.HandleFunc("POST /v1/trips", func(w http.ResponseWriter, r *http.Request) {
		var v map[string]any
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(200)
	})
	got := run(bad)
	for _, k := range []string{"500 for a zero byte or broken letters", "shows its insides", "no answer", "another site can read it", "another site can change it"} {
		if !got[k] {
			t.Errorf("not noticed: %s (noticed %v)", k, got)
		}
	}
	good := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, `{"code":"bad"}`, 400) })
	if got := run(good); len(got) != 0 {
		t.Errorf("a good door was blamed: %v", got)
	}
}
