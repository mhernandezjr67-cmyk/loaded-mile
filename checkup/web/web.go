// Package web is the door of checkup. Files come in, a report goes out, and nothing is
// written to a disk: a look lives in memory until it is thrown away or two hours old.
package web

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"loadedmile/checkup/edi"
	"loadedmile/checkup/fake"
	"loadedmile/checkup/look"
	"loadedmile/checkup/paper"
	"loadedmile/checkup/pass"
)

//go:embed index.html
var page []byte

var pageScript = func() string {
	s := string(page)
	a := strings.Index(s, "<script>") + len("<script>")
	h := sha256.Sum256([]byte(s[a:strings.LastIndex(s, "</script>")]))
	return base64.StdEncoding.EncodeToString(h[:])
}()

// It is for people who may work on every agency's bills: the agency that is looked at is no
// client yet.
const work = "bills.work"

const (
	keep = 2 * time.Hour
	most = 8         // looks in memory at once
	size = 400 << 20 // bytes of one look's files
)

// Problem is something the asker can put right.
type Problem struct {
	Status     int
	Code, Text string
}

func (p Problem) Error() string { return p.Text }

type one struct {
	ID     string       `json:"look_id"`
	Until  string       `json:"kept_until"`
	Report *look.Report `json:"report"`
	who    string
	rides  []*look.Ride
	gone   time.Time
}

// Server is everything the door needs.
type Server struct {
	Keys     *pass.File
	Programs string
	Now      func() time.Time

	mu    sync.Mutex
	looks map[string]*one
	busy  chan struct{}
}

func (s *Server) today() string { return s.Now().Format(time.DateOnly) }

// Handler gives every address.
func (s *Server) Handler() http.Handler {
	s.looks, s.busy = map[string]*one{}, make(chan struct{}, 1)
	if s.Now == nil {
		s.Now = time.Now
	}
	in := http.NewServeMux()
	in.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'sha256-"+pageScript+"'; style-src 'unsafe-inline'; connect-src 'self'; frame-src 'self'; img-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'")
		w.Write(page) //nolint:errcheck // the caller has gone
	})
	in.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { answer(w, 200, map[string]any{"ok": true}) })
	in.HandleFunc("GET /v1/me", func(w http.ResponseWriter, r *http.Request) {
		answer(w, 200, map[string]any{"name": s.name(r), "work": s.may(r), "today": s.today(), "most_bytes": size})
	})
	do := func(pattern string, f func(w http.ResponseWriter, r *http.Request) (any, error)) {
		in.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !s.may(r) {
				fail(w, r, Problem{403, "not_allowed", "This is for people who may work on the bills of every agency."})
				return
			}
			v, err := f(w, r)
			if err != nil {
				fail(w, r, err)
			} else if v != nil {
				answer(w, 200, v)
			}
		})
	}
	do("POST /v1/looks", func(w http.ResponseWriter, r *http.Request) (any, error) {
		agency, files, err := take(w, r)
		if err != nil {
			return nil, err
		}
		return s.keep(r, agency, files, s.today())
	})
	do("POST /v1/looks/sample", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		y := fake.Make(1, 2500, s.Now().UTC().Truncate(24*time.Hour))
		f := &edi.Files{}
		for n, b := range y.Files {
			f.Add(n, b)
		}
		return s.keep(r, "Palo Duro EMS (made up)", f, y.Last)
	})
	do("GET /v1/looks/{look_id}", func(_ http.ResponseWriter, r *http.Request) (any, error) { return s.get(r) })
	do("DELETE /v1/looks/{look_id}", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		o, err := s.get(r)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.looks, o.ID)
		return map[string]any{"forgotten": true}, nil
	})
	do("GET /v1/looks/{look_id}/report", func(w http.ResponseWriter, r *http.Request) (any, error) {
		o, err := s.get(r)
		if err != nil {
			return nil, err
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'")
		if r.URL.Query().Get("save") == "yes" {
			w.Header().Set("Content-Disposition", `attachment; filename="checkup-`+o.Report.Today+`.html"`)
		}
		return nil, paper.Write(w, o.Report)
	})
	do("GET /v1/looks/{look_id}/list", func(w http.ResponseWriter, r *http.Request) (any, error) {
		o, err := s.get(r)
		if err != nil {
			return nil, err
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Disposition", `attachment; filename="checkup-list-`+o.Report.Today+`.csv"`)
		return nil, look.WriteList(w, o.rides)
	})
	return s.guard(in)
}

// take reads the files one after the other. They are never written anywhere.
func take(w http.ResponseWriter, r *http.Request) (agency string, f *edi.Files, err error) {
	r.Body = http.MaxBytesReader(w, r.Body, size)
	m, err := r.MultipartReader()
	if err != nil {
		return "", nil, Problem{415, "send_files", "Send the files as a form (multipart/form-data)."}
	}
	f = &edi.Files{}
	for n := 0; ; n++ {
		p, err := m.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", nil, big(err)
		}
		b, err := io.ReadAll(p)
		if err != nil {
			return "", nil, big(err)
		}
		if p.FormName() == "agency" {
			agency = strings.TrimSpace(string(b[:min(len(b), 200)]))
		} else if p.FileName() != "" {
			f.Add(p.FileName(), b)
		}
	}
	return agency, f, nil
}

func big(err error) error {
	var m *http.MaxBytesError
	if errors.As(err, &m) {
		return Problem{413, "too_big", fmt.Sprintf("These files are larger than %d MB together. Give a shorter time.", size>>20)}
	}
	return Problem{400, "bad_upload", "The files did not arrive whole. Try again."}
}

func (s *Server) keep(r *http.Request, agency string, f *edi.Files, today string) (*one, error) {
	if len(f.Claims)+len(f.Answers) == 0 {
		why := "No file came."
		if len(f.Refused) > 0 {
			why = "None of these files could be used. " + f.Refused[0].File + ": " + f.Refused[0].Why
		}
		return nil, Problem{400, "nothing_to_look_at", why}
	}
	select { // one at a time, as each can take a lot of memory
	case s.busy <- struct{}{}:
		defer func() { <-s.busy }()
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	rides := look.Look(f, today)
	now := s.Now()
	o := &one{ID: rand.Text(), Report: look.Tell(f, rides, agency, today), who: s.who(r), rides: rides, gone: now.Add(keep), Until: now.Add(keep).UTC().Format(time.RFC3339)}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	if len(s.looks) >= most {
		return nil, Problem{429, "too_many", "Too many looks are open. Close one that is finished."}
	}
	s.looks[o.ID] = o
	return o, nil
}

func (s *Server) sweep() {
	for id, o := range s.looks {
		if s.Now().After(o.gone) {
			delete(s.looks, id)
		}
	}
}

// Sweep throws old looks away. It is called every minute, so that they do not wait for the
// next visitor.
func (s *Server) Sweep() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
}

func (s *Server) get(r *http.Request) (*one, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	o := s.looks[r.PathValue("look_id")]
	if o == nil || o.who != s.who(r) {
		return nil, Problem{404, "gone", "This look is gone. Nothing of it was kept. Give the files again."}
	}
	return o, nil
}

func (s *Server) may(r *http.Request) bool {
	return s.Keys == nil || from(r) != "" || pass.From(r.Context()).Can(work, "*")
}

func (s *Server) who(r *http.Request) string {
	if s.Keys == nil {
		return "here"
	}
	if p := from(r); p != "" {
		return "program " + p
	}
	return "person " + pass.From(r.Context()).UserID
}

func (s *Server) name(r *http.Request) string {
	if s.Keys == nil {
		return "this computer"
	}
	if p := from(r); p != "" {
		return p
	}
	p := pass.From(r.Context())
	return cmp.Or(p.Name, p.UserID)
}

// guard asks for a pass on everything but the health check. Without the sign-in, only this
// computer may ask, by its own name, so that no page in a browser can.
func (s *Server) guard(next http.Handler) http.Handler {
	tell := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if s.Keys == nil && !local(r) {
			fail(w, r, Problem{403, "only_here", "Without the sign-in this part only answers this computer."})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if o := r.Header.Get("Sec-Fetch-Site"); o != "" && o != "same-origin" {
				fail(w, r, Problem{403, "other_site", "Another site may not write here."})
				return
			}
			// A page elsewhere can not set this without asking first, and nobody says yes.
			if r.Header.Get("X-Checkup") != "yes" {
				fail(w, r, Problem{400, "header", "Send the header X-Checkup: yes."})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
	if s.Keys != nil {
		people := s.Keys.Guard([]string{"/healthz"}, tell)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if q := s.program(r); q != nil {
				tell.ServeHTTP(w, q)
				return
			}
			people.ServeHTTP(w, r)
		})
	}
	return tell
}

func local(r *http.Request) bool {
	name := r.Host
	if h, _, err := net.SplitHostPort(r.Host); err == nil {
		name = h
	}
	name = strings.Trim(name, "[]")
	ip := net.ParseIP(name)
	if name != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return false
	}
	from, _, err := net.SplitHostPort(r.RemoteAddr)
	at := net.ParseIP(from)
	return err == nil && at != nil && at.IsLoopback()
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck // the caller has gone
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var p Problem
	if errors.As(err, &p) {
		answer(w, p.Status, map[string]any{"code": p.Code, "error": p.Text})
		return
	}
	slog.Error("a request failed", "path", r.URL.Path, "error", err)
	answer(w, 500, map[string]any{"code": "server", "error": "Something went wrong here. It was written in the log."})
}
