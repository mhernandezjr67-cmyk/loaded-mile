// Package web is the review screen. It answers this computer only.
package web

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"loadedmile/mailroom/internal/match"
	"loadedmile/mailroom/internal/room"
	"loadedmile/mailroom/internal/scan"
)

//go:embed index.html
var page []byte

const maxFile = 100 << 20

var (
	pageName = regexp.MustCompile(`^d-[0-9a-f]{12}-\d{1,3}-\d{1,3}\.jpg$`)
	docName  = regexp.MustCompile(`^d-[0-9a-f]{12}-\d{1,3}$`)
)

// Handler serves the screen and its API.
func Handler(r *room.Room, host string) http.Handler {
	m := http.NewServeMux()
	send := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	fail := func(w http.ResponseWriter, err error) {
		code := http.StatusInternalServerError
		if errors.Is(err, fs.ErrNotExist) {
			code = http.StatusNotFound
			err = errors.New("not found")
		} else if errors.Is(err, room.ErrInput) {
			code = http.StatusUnprocessableEntity
		}
		send(w, code, map[string]string{"error": err.Error()})
	}
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		if err := scan.Ready(); err != nil {
			send(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		send(w, 200, map[string]bool{"ok": true})
	})
	m.HandleFunc("GET /api/documents", func(w http.ResponseWriter, q *http.Request) {
		st := q.URL.Query().Get("status")
		if st != "" && st != "review" && st != "clear" && st != "handled" {
			fail(w, fmt.Errorf("%w: status must be review, clear or handled", room.ErrInput))
			return
		}
		ds, err := r.Store.List(st)
		if err != nil {
			fail(w, err)
			return
		}
		send(w, 200, map[string]any{"documents": ds})
	})
	m.HandleFunc("GET /api/documents/{id}", func(w http.ResponseWriter, q *http.Request) {
		d, err := r.Store.Get(q.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		send(w, 200, d)
	})
	m.HandleFunc("POST /api/documents/{id}/decision", func(w http.ResponseWriter, q *http.Request) {
		var x room.Decision
		dec := json.NewDecoder(http.MaxBytesReader(w, q.Body, 1<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&x); err != nil {
			fail(w, fmt.Errorf("%w: %v", room.ErrInput, err))
			return
		}
		d, err := r.Decide(q.PathValue("id"), x)
		if err != nil {
			fail(w, err)
			return
		}
		send(w, 200, d)
	})
	m.HandleFunc("POST /api/intake", func(w http.ResponseWriter, q *http.Request) {
		v := q.URL.Query()
		name := filepath.Base(strings.ReplaceAll(v.Get("name"), "\\", "/"))
		if v.Get("name") == "" || len(name) > 200 {
			fail(w, fmt.Errorf("%w: give the file's name", room.ErrInput))
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, q.Body, maxFile))
		if err != nil {
			fail(w, fmt.Errorf("%w: the file is too large or was cut short", room.ErrInput))
			return
		}
		ds, err := r.Take(q.Context(), name, b, room.Meta{Channel: v.Get("channel"), ReceivedOn: v.Get("received_on"), AgencyID: v.Get("agency_id")})
		if err != nil {
			fail(w, err)
			return
		}
		send(w, 201, map[string]any{"documents": ds})
	})
	m.HandleFunc("GET /api/trips", func(w http.ResponseWriter, q *http.Request) {
		// A short list for the trip picker, without charges or records.
		s := strings.ToLower(strings.TrimSpace(q.URL.Query().Get("q")))
		type item struct {
			AgencyID    string        `json:"agency_id"`
			TripID      string        `json:"trip_id"`
			ClaimID     string        `json:"claim_id"`
			Patient     match.Patient `json:"patient"`
			ServiceDate string        `json:"service_date"`
			Origin      string        `json:"origin"`
			Destination string        `json:"destination"`
		}
		out := []item{}
		for _, t := range r.Book.Trips {
			if len(out) < 20 && len(s) >= 2 && strings.Contains(strings.ToLower(t.TripID+" "+t.ClaimID+" "+t.Patient.Name+" "+t.ServiceDate), s) {
				out = append(out, item{t.AgencyID, t.TripID, t.ClaimID, t.Patient, t.ServiceDate, t.Origin, t.Destination})
			}
		}
		send(w, 200, map[string]any{"trips": out})
	})
	m.HandleFunc("GET /api/replies/{id}", func(w http.ResponseWriter, q *http.Request) {
		id := q.PathValue("id")
		if !docName.MatchString(id) {
			fail(w, fs.ErrNotExist)
			return
		}
		b, err := os.ReadFile(filepath.Join(r.Store.Dir, "replies", id+".json"))
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(b)
	})
	m.HandleFunc("GET /pages/{name}", func(w http.ResponseWriter, q *http.Request) {
		n := q.PathValue("name")
		if !pageName.MatchString(n) {
			http.NotFound(w, q)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		http.ServeFile(w, q, filepath.Join(r.Store.Dir, "pages", n))
	})
	return guard(host, m)
}

// guard keeps other websites, open in the same browser, away from patient
// papers: the address must be this one, and changes need a header that a
// foreign page cannot send.
func guard(host string, next http.Handler) http.Handler {
	_, port, _ := net.SplitHostPort(host)
	ok := map[string]bool{"127.0.0.1:" + port: true, "localhost:" + port: true, "[::1]:" + port: true}
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if !ok[q.Host] {
			http.Error(w, "this address is not served here", http.StatusForbidden)
			return
		}
		if q.Method != http.MethodGet && q.Method != http.MethodHead && q.Header.Get("X-Mailroom") != "1" {
			http.Error(w, "send the header X-Mailroom: 1", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, q)
	})
}

// Serve runs until ctx ends. It refuses any address other computers can reach,
// because the screen has no sign-in.
func Serve(ctx context.Context, addr string, r *room.Room) error {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(h); h != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("-addr must be on this computer, such as 127.0.0.1:8787; the screen has no sign-in")
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	at := l.Addr().String()
	s := &http.Server{Handler: Handler(r, at), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		s.Shutdown(c)
	}()
	fmt.Printf("The mailroom is open at http://%s\n", at)
	if err := s.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
