// Package web is the door of handback.
package web

import (
	"cmp"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"loadedmile/handback/pass"
	"loadedmile/handback/store"
)

//go:embed index.html
var page []byte

var pageScript = func() string {
	s := string(page)
	a := strings.Index(s, "<script>") + len("<script>")
	h := sha256.Sum256([]byte(s[a:strings.LastIndex(s, "</script>")]))
	return base64.StdEncoding.EncodeToString(h[:])
}()

// Whoever sees the bills of an agency sees what was packed. To take everything out of the
// house, a person must also be trusted with its people: the agency's own manager, or the
// owner. The end of a contract is the owner's.
var (
	see  = []string{"bills.look"}
	take = []string{"bills.look", "people.manage"}
	end  = []string{"bills.work", "people.manage"}
)

// Server is everything the door needs.
type Server struct {
	Store    *store.Store
	Keys     *pass.File // the sign-in's public keys, or nil when this runs alone on one computer
	Programs string     // the key of other programs while the sign-in is on; empty lets none in
}

// Handler gives every address.
func (s *Server) Handler() http.Handler {
	in := http.NewServeMux()
	in.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'sha256-"+pageScript+"'; style-src 'unsafe-inline'; connect-src 'self'; img-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'")
		w.Write(page) //nolint:errcheck // the caller has gone
	})
	in.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Store.DB.Ping(r.Context()); err != nil {
			answer(w, 503, map[string]any{"ok": false})
			return
		}
		answer(w, 200, map[string]any{"ok": true})
	})
	in.HandleFunc("GET /v1/me", func(w http.ResponseWriter, r *http.Request) {
		out := []map[string]any{}
		for _, a := range s.Store.Books.Agencies() {
			if s.may(r, see, a.AgencyID) {
				out = append(out, map[string]any{"agency_id": a.AgencyID, "name": a.Billing.Name, "take": s.may(r, take, a.AgencyID), "end": s.may(r, end, a.AgencyID)})
			}
		}
		answer(w, 200, map[string]any{"name": s.name(r), "agencies": out})
	})
	agency := func(pattern string, need []string, do func(w http.ResponseWriter, r *http.Request, agency string) (any, error)) {
		in.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			a := r.PathValue("agency_id")
			if !s.may(r, need, a) {
				fail(w, r, store.Problem{Status: 403, Code: "not_allowed", Text: "You may not do that for this agency."})
				return
			}
			if _, ok := s.Store.Books.Agency(a); !ok {
				if s.Store.Books.Reload() != nil { // it may be new
					ok = false
				} else {
					_, ok = s.Store.Books.Agency(a)
				}
				if !ok {
					fail(w, r, store.Problem{Status: 404, Code: "no_agency", Text: "There is no agency " + a + "."})
					return
				}
			}
			v, err := do(w, r, a)
			if err != nil {
				fail(w, r, err)
			} else if v != nil {
				answer(w, 200, v)
			}
		})
	}
	const at = "/v1/agencies/{agency_id}"
	const one = at + "/packages/{package_id}"
	agency("GET "+at, see, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		l, err := s.Store.List(r.Context(), a)
		if err != nil {
			return nil, err
		}
		g, version, err := s.Store.Leaving(r.Context(), a)
		if err != nil {
			return nil, err
		}
		ready, err := s.Store.Ready(r.Context(), a)
		if err != nil {
			return nil, err
		}
		open, err := s.Store.Books.OpenNow(r.Context(), a)
		if err != nil {
			return nil, err
		}
		tasks := g.Tasks(s.Store.Today(a), ready)
		waits := 0
		for _, t := range tasks {
			if !t.Done && (t.Late || t.By != "" && t.By <= s.Store.Today(a)) {
				waits++
			}
		}
		return map[string]any{"packages": l, "leaving": g, "version": version, "tasks": append([]store.Task{}, tasks...), "open": open, "waits": waits, "keep_hours": int(store.Keep.Hours())}, nil
	})
	agency("POST "+at+"/packages", take, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		return s.Store.Make(r.Context(), a, s.name(r))
	})
	agency("GET "+one, see, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		return s.Store.One(r.Context(), a, r.PathValue("package_id"))
	})
	agency("GET "+one+"/file", take, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		f, p, err := s.Store.Fetch(r.Context(), a, r.PathValue("package_id"), s.name(r))
		if err != nil {
			return nil, err
		}
		defer f.Close()
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Disposition", `attachment; filename="`+plain(a)+"-"+p.Result.Manifest.AsOf[:10]+`.zip"`)
		http.ServeContent(w, r, "", time.Time{}, f)
		return nil, nil
	})
	agency("DELETE "+one+"/file", take, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		return map[string]any{"deleted": true}, s.Store.Drop(r.Context(), a, r.PathValue("package_id"), s.name(r))
	})
	agency("PUT "+at+"/leaving", end, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			Version int           `json:"version"`
			Leaving store.Leaving `json:"leaving"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		return x.Leaving, s.Store.Save(r.Context(), a, &x.Leaving, x.Version, s.name(r))
	})
	agency("GET "+at+"/letter", see, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		g, _, err := s.Store.Leaving(r.Context(), a)
		if err != nil {
			return nil, err
		}
		if g == nil {
			return nil, store.Problem{Status: 404, Code: "stays", Text: "This agency is not leaving."}
		}
		l, err := s.Store.List(r.Context(), a)
		if err != nil {
			return nil, err
		}
		var p *store.Package
		for i := range l {
			if l[i].Result != nil && l[i].Result.OK() {
				p = &l[i]
				break
			}
		}
		x, _ := s.Store.Books.Agency(a)
		return map[string]any{"letter": g.Letter(cmp.Or(x.Billing.Name, a), p)}, nil
	})
	agency("GET "+at+"/log", see, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		l, err := s.Store.Log(r.Context(), a)
		return map[string]any{"log": l}, err
	})
	return s.guard(in)
}

func (s *Server) may(r *http.Request, need []string, agency string) bool {
	if s.Keys == nil || from(r) != "" {
		return true
	}
	p := pass.From(r.Context())
	for _, n := range need {
		if !p.Can(n, agency) {
			return false
		}
	}
	return true
}

// plain leaves only letters and numbers for a file name.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '_'
	}, s)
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

// guard asks for a pass on everything but the health check. Without the sign-in, only
// this computer may ask, by its own name, so that no page in a browser can.
func (s *Server) guard(next http.Handler) http.Handler {
	tell := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if s.Keys == nil && !local(r) {
			fail(w, r, store.Problem{Status: 403, Code: "only_here", Text: "Without the sign-in this part only answers this computer."})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if o := r.Header.Get("Sec-Fetch-Site"); o != "" && o != "same-origin" {
				fail(w, r, store.Problem{Status: 403, Code: "other_site", Text: "Another site may not write here."})
				return
			}
			if t, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); t != "application/json" {
				fail(w, r, store.Problem{Status: 415, Code: "send_json", Text: "Send JSON, with Content-Type application/json."})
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

func read(w http.ResponseWriter, r *http.Request, into any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return store.Problem{Status: 400, Code: "bad_json", Text: "The request can not be read: " + err.Error()}
	}
	return nil
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck // the caller has gone
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var p store.Problem
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &p):
		answer(w, p.Status, map[string]any{"code": p.Code, "error": p.Text})
	case errors.As(err, &pg) && strings.HasPrefix(pg.Code, "22"): // text or numbers no database can keep
		answer(w, 400, map[string]any{"code": "bad_value", "error": "The request has a value that can not be kept, such as a zero byte or broken letters."})
	default:
		slog.Error("a request failed", "path", r.URL.Path, "error", err)
		answer(w, 500, map[string]any{"code": "server", "error": "Something went wrong here. It was written in the log."})
	}
}
