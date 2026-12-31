// Package web is the screen a person works on. It answers this computer only.
package web

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"loadedmile/migrate/internal/columns"
	"loadedmile/migrate/internal/load"
	"loadedmile/migrate/internal/office"
	"loadedmile/migrate/internal/pass"
)

//go:embed index.html
var page []byte

// Fresh is where the side by side comparison finds its files.
type Fresh struct {
	Dir      string // a fresh export of the old system
	Activity string // what the new software did, optional
}

type field struct {
	Name  string   `json:"name"`
	Label string   `json:"label"`
	Type  string   `json:"type"`
	Kinds []string `json:"kinds"`
}

// Handler serves the screen and its interface.
func Handler(o *office.Office, fresh Fresh, host string) http.Handler {
	m := http.NewServeMux()
	var mu sync.RWMutex // readers wait while a step is being written
	send := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	fail := func(w http.ResponseWriter, err error) {
		code := http.StatusInternalServerError
		if errors.Is(err, office.ErrInput) {
			code = http.StatusUnprocessableEntity
		}
		send(w, code, map[string]string{"error": err.Error()})
	}
	get := func(path string, f func(*http.Request) (any, error)) {
		m.HandleFunc("GET "+path, func(w http.ResponseWriter, q *http.Request) {
			mu.RLock()
			defer mu.RUnlock()
			v, err := f(q)
			if err != nil {
				fail(w, err)
				return
			}
			send(w, 200, v)
		})
	}
	post := func(path string, in func() any, f func(any) (any, error)) {
		m.HandleFunc("POST "+path, func(w http.ResponseWriter, q *http.Request) {
			x := in()
			b, err := io.ReadAll(http.MaxBytesReader(w, q.Body, 4<<20))
			if err == nil {
				b, err = signed(q, b)
			}
			if err != nil {
				fail(w, fmt.Errorf("%w: %v", office.ErrInput, err))
				return
			}
			d := json.NewDecoder(bytes.NewReader(b))
			d.DisallowUnknownFields()
			if err := d.Decode(x); err != nil {
				fail(w, fmt.Errorf("%w: %v", office.ErrInput, err))
				return
			}
			mu.Lock()
			defer mu.Unlock()
			v, err := f(x)
			if err != nil {
				fail(w, err)
				return
			}
			if v == nil {
				v = map[string]bool{"ok": true}
			}
			send(w, 200, v)
		})
	}
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { send(w, 200, map[string]bool{"ok": true}) })

	var fields []field
	for _, f := range columns.Fields {
		x := field{f.Name, f.Label, f.Type, []string{}}
		for _, k := range columns.Kinds {
			if columns.Allowed(k, f.Name) {
				x.Kinds = append(x.Kinds, k)
			}
		}
		fields = append(fields, x)
	}
	get("/api/state", func(*http.Request) (any, error) {
		s, err := o.Settings()
		if err != nil {
			return nil, err
		}
		b, err := o.Columns()
		if err != nil {
			return nil, err
		}
		r, err := o.Report()
		if err != nil {
			return nil, err
		}
		bl, err := o.Blockers()
		if err != nil {
			return nil, err
		}
		side, err := o.Side()
		if err != nil {
			return nil, err
		}
		log, err := o.Log()
		if err != nil {
			return nil, err
		}
		live, err := o.LiveVersion()
		if err != nil {
			return nil, err
		}
		same, err := o.PracticeIsLive()
		if err != nil {
			return nil, err
		}
		if b.Mappings == nil {
			b.Mappings = []*columns.Mapping{}
		}
		return map[string]any{"today": o.Today, "settings": s, "mappings": b.Mappings, "report": r, "open": bl, "side_by_side": side, "log": log, "live_version": live, "practice_is_live": same, "fields": fields, "kinds": columns.Kinds, "choices": columns.Choices, "can_compare": fresh.Dir != "", "differences": office.WhatDiffers}, nil
	})
	slice := func(q *http.Request, n int) (int, int) {
		at, _ := strconv.Atoi(q.URL.Query().Get("from"))
		at = min(max(at, 0), n)
		return at, min(at+100, n)
	}
	get("/api/problems", func(q *http.Request) (any, error) {
		k := q.URL.Query().Get("kind")
		ps, err := o.Problems(k)
		if err != nil {
			return nil, err
		}
		a, z := slice(q, len(ps))
		return map[string]any{"total": len(ps), "problems": ps[a:z]}, nil
	})
	get("/api/pairs", func(q *http.Request) (any, error) {
		ps, err := o.Pairs()
		if err != nil {
			return nil, err
		}
		open := []load.Pair{}
		for _, p := range ps {
			if (p.Answer == "") == (q.URL.Query().Get("answered") == "") {
				open = append(open, p)
			}
		}
		a, z := slice(q, len(open))
		return map[string]any{"total": len(open), "all": len(ps), "pairs": open[a:z]}, nil
	})
	type who struct {
		Person string `json:"person"`
		Note   string `json:"note"`
	}
	none := func() any { return &struct{}{} }
	post("/api/settings", func() any { return &office.Settings{} }, func(x any) (any, error) { return nil, o.SaveSettings(*x.(*office.Settings)) })
	post("/api/plan", none, func(any) (any, error) { return o.Plan() })
	post("/api/again", func() any { return &columns.Answer{} }, func(x any) (any, error) {
		a := x.(*columns.Answer)
		return o.Again(a.Layout, a.Holds)
	})
	post("/api/approve", func() any { return &columns.Answer{} }, func(x any) (any, error) { return o.Approve(*x.(*columns.Answer)) })
	post("/api/practice", none, func(any) (any, error) { return o.Practice() })
	post("/api/accept", func() any { return &office.Accept{} }, func(x any) (any, error) { return nil, o.Accept(*x.(*office.Accept)) })
	post("/api/same", func() any { return &office.Same{} }, func(x any) (any, error) { return nil, o.SamePerson(*x.(*office.Same)) })
	post("/api/live", func() any { return &who{} }, func(x any) (any, error) {
		n, err := o.GoLive(x.(*who).Person, x.(*who).Note)
		return map[string]int{"live_version": n}, err
	})
	post("/api/undo", func() any { return &who{} }, func(x any) (any, error) {
		u, err := o.Undo(x.(*who).Person, x.(*who).Note)
		if err != nil {
			return nil, err
		}
		return map[string]int{"from_version": u.From, "to_version": u.To, "patients": len(u.Patients), "trips": len(u.Trips), "claims": len(u.Claims)}, nil
	})
	post("/api/compare", none, func(any) (any, error) {
		if fresh.Dir == "" {
			return nil, fmt.Errorf("%w: start the screen with -fresh DIR, the folder with a fresh export", office.ErrInput)
		}
		return o.Compare(fresh.Dir, fresh.Activity)
	})
	post("/api/finish", func() any { return &who{} }, func(x any) (any, error) { return nil, o.Finish(x.(*who).Person, x.(*who).Note) })
	post("/api/hand", none, func(any) (any, error) { return o.Hand() })
	return guard(host, gated(m))
}

// gated asks for a pass once the shared sign-in is on (LM_ACCESS_KEYS). An import holds the
// whole old system, so a person needs the right to work on trips at every agency.
func gated(next http.Handler) http.Handler {
	gate := pass.FromEnv("migrate")
	if gate == nil {
		return next
	}
	return gate.Guard([]string{"/healthz"}, http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path != "/healthz" && !pass.From(q.Context()).Can("trips.work", "*") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(map[string]string{"code": "not_allowed", "error": "Only someone who works for every agency may import an old system."})
			return
		}
		next.ServeHTTP(w, q)
	}))
}

// signed puts the name from the sign-in where the page sends one. A typed name then
// counts for nothing.
func signed(q *http.Request, b []byte) ([]byte, error) {
	p := pass.From(q.Context())
	if p == nil {
		return b, nil
	}
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	sent := false
	for k := range m { // JSON names match in any case
		if strings.EqualFold(k, "person") {
			delete(m, k)
			sent = true
		}
	}
	if sent {
		m["person"], _ = json.Marshal(p.Name)
	}
	return json.Marshal(m)
}

// guard keeps other websites, open in the same browser, away from patient data:
// the address must be this one, and changes need a header a foreign page can not send.
func guard(host string, next http.Handler) http.Handler {
	_, port, _ := net.SplitHostPort(host)
	ok := map[string]bool{"127.0.0.1:" + port: true, "localhost:" + port: true, "[::1]:" + port: true}
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if !ok[q.Host] {
			http.Error(w, "this address is not served here", http.StatusForbidden)
			return
		}
		if q.Method != http.MethodGet && q.Method != http.MethodHead && q.Header.Get("X-Migrate") != "1" {
			http.Error(w, "send the header X-Migrate: 1", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, q)
	})
}

// Serve runs until ctx ends. It refuses any address other computers can reach,
// because the screen has no sign-in.
func Serve(ctx context.Context, addr string, o *office.Office, fresh Fresh) error {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(h); h != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr must be on this computer, such as 127.0.0.1:8793; people from other computers come in through the access folder")
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	at := l.Addr().String()
	s := &http.Server{Handler: Handler(o, fresh, at), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		// A step that is being written may take a moment to finish.
		c, stop := context.WithTimeout(context.Background(), 5*time.Minute)
		defer stop()
		s.Shutdown(c)
	}()
	fmt.Printf("The screen is open at http://%s\n", at)
	if err := s.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
