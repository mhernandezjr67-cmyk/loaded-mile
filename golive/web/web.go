// Package web is the JSON interface and the screen.
package web

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"loadedmile/golive/door"
	"loadedmile/golive/gather"
	"loadedmile/golive/store"
	"loadedmile/golive/work"
)

//go:embed app.js index.html style.css
var files embed.FS

// What a job in the sign-in means here. All of this belongs to the billing company, so it takes the right at every agency.
const (
	manage = "people.manage"
	look   = "log.look"
)

// Server answers.
type Server struct {
	Store *store.Store
	Door  *door.Door
	Book  func() (*gather.Book, time.Time) // the last reading, or nil
	Again func(context.Context) error      // reads the parts' descriptions now
}

var refused = work.Refusal{Status: 403, Code: "not_allowed", Text: "Your job does not include this. It takes a manager of the whole company."}

func body[T any](r *http.Request) (T, error) {
	var in T
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			return in, work.Refusal{Status: 413, Code: "too_big", Text: "This is too large."}
		}
		return in, work.Refusal{Status: 400, Code: "bad_json", Text: "The request could not be read: " + err.Error() + "."}
	}
	return in, nil
}

// Handler gives every address.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	on := func(route string, see func(*http.Request) bool, f func(*http.Request) (any, error)) {
		m.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			if !see(r) {
				reply(w, r, nil, refused)
				return
			}
			out, err := f(r)
			reply(w, r, out, err)
		})
	}
	may := func(r *http.Request) bool { return door.Person(r.Context(), "", look, manage) }
	change := func(r *http.Request) bool { return door.Person(r.Context(), "", manage) }
	program := func(r *http.Request) bool { return may(r) || door.Program(r.Context()) }

	on("GET /v1/me", may, func(r *http.Request) (any, error) {
		you := ""
		if door.Signed(r.Context()) {
			you = door.Name(r.Context(), "")
		}
		return map[string]any{"you": you, "work": change(r), "today": s.Store.Today(), "roles": gather.Roles}, nil
	})
	view := func(r *http.Request) (work.View, map[string]gather.About, []string, time.Time, error) {
		seen, events, err := s.Store.All(r.Context())
		if err != nil {
			return work.View{}, nil, nil, time.Time{}, err
		}
		v := work.Look(seen, events, s.Store.Today())
		book, at := s.Book()
		if book == nil {
			return v, map[string]gather.About{}, []string{}, at, nil
		}
		return v, book.Parts, book.Silent, at, nil
	}
	on("GET /v1/view", may, func(r *http.Request) (any, error) {
		v, parts, silent, at, err := view(r)
		if err != nil {
			return nil, err
		}
		return map[string]any{"view": v, "to_do": v.Todo().To, "parts": parts, "silent": silent, "read_at": at}, nil
	})
	on("GET /v1/todo", program, func(r *http.Request) (any, error) {
		v, _, _, _, err := view(r)
		return v.Todo(), err
	})
	on("GET /v1/sheet/{role}", may, func(r *http.Request) (any, error) {
		role := gather.RoleOf(r.PathValue("role"))
		if role == nil {
			return nil, work.Refusal{Status: 404, Code: "not_found", Text: "There is nobody of that name on the list."}
		}
		v, parts, _, _, err := view(r)
		if err != nil {
			return nil, err
		}
		groups := v.Sheet(role.ID, r.URL.Query().Get("all") == "1", parts)
		return map[string]any{"role": role, "reach": v.Reach[role.ID], "today": v.Today, "groups": groups, "text": work.Text(*role, v.Reach[role.ID], groups, v.Today)}, nil
	})
	type written struct {
		By     string      `json:"by"`
		Points []store.One `json:"points"`
		work.Note
	}
	on("POST /v1/write/{what}", change, func(r *http.Request) (any, error) {
		in, err := body[written](r)
		if err != nil {
			return nil, err
		}
		list, err := s.Store.Write(r.Context(), door.Name(r.Context(), in.By), r.PathValue("what"), in.Points, in.Note)
		return map[string]any{"written": list}, err
	})
	on("POST /v1/points", change, func(r *http.Request) (any, error) {
		in, err := body[written](r)
		if err != nil {
			return nil, err
		}
		id, err := s.Store.Add(r.Context(), door.Name(r.Context(), in.By), in.Note)
		return map[string]any{"id": id}, err
	})
	on("POST /v1/roles/{role}", change, func(r *http.Request) (any, error) {
		in, err := body[written](r)
		if err != nil {
			return nil, err
		}
		return s.Store.Reach(r.Context(), door.Name(r.Context(), in.By), r.PathValue("role"), in.Note)
	})
	on("GET /v1/points/{id}", may, func(r *http.Request) (any, error) { return s.Store.History(r.Context(), r.PathValue("id")) })
	on("POST /v1/again", change, func(r *http.Request) (any, error) {
		if s.Again == nil {
			return nil, work.Refusal{Status: 409, Code: "alone", Text: "This program was started without the other folders."}
		}
		if err := s.Again(r.Context()); err != nil {
			return nil, err
		}
		return map[string]bool{"read": true}, nil
	})
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Store.DB.Ping(r.Context()); err != nil {
			reply(w, r, nil, work.Refusal{Status: 503, Code: "no_database", Text: "The database does not answer."})
			return
		}
		reply(w, r, map[string]any{"ok": true, "part": "golive"}, nil)
	})
	page, _ := fs.Sub(files, ".")
	for path, name := range map[string]string{"GET /{$}": "index.html", "GET /app.js": "app.js", "GET /style.css": "style.css"} {
		m.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFileFS(w, r, page, name)
		})
	}

	inside := s.Door.Guard([]string{"/healthz"}, m)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			reply(w, r, nil, work.Refusal{Status: 403, Code: "only_here", Text: "This program answers only on this computer."})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if f := r.Header.Get("Sec-Fetch-Site"); f != "" && f != "same-origin" {
				reply(w, r, nil, work.Refusal{Status: 403, Code: "other_site", Text: "Another web site may not write here."})
				return
			}
			if t, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); t != "application/json" {
				reply(w, r, nil, work.Refusal{Status: 415, Code: "send_json", Text: "Send JSON, with Content-Type application/json."})
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		inside.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, r *http.Request, out any, err error) {
	status := 200
	if err != nil {
		var x work.Refusal
		var pg *pgconn.PgError
		switch {
		case errors.As(err, &x):
			status, out = cmp.Or(x.Status, 400), map[string]string{"code": x.Code, "error": x.Text}
		case errors.As(err, &pg) && strings.HasPrefix(pg.Code, "22"): // letters no database can keep
			status, out = 400, map[string]string{"code": "bad_value", "error": "Something in it cannot be kept, such as a zero byte."}
		default:
			if r.Context().Err() == nil {
				slog.Error("request", "path", r.URL.Path, "error", err)
			}
			status, out = 500, map[string]string{"code": "server", "error": "Something went wrong here. Nothing was changed."}
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(out) //nolint:errcheck // the reader has gone away
}
