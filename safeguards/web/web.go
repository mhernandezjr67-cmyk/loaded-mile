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

	"github.com/jackc/pgx/v5/pgconn"

	"loadedmile/safeguards/door"
	"loadedmile/safeguards/rule"
	"loadedmile/safeguards/store"
	"loadedmile/safeguards/work"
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
	Again func(context.Context) error // asks the other parts now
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
		return map[string]any{"you": you, "work": change(r), "today": s.Store.Today(), "clauses": rule.Clauses, "topics": work.Topics, "device_kinds": work.DeviceKinds, "gone_kinds": work.GoneKinds, "read": rule.Read}, nil
	})
	on("GET /v1/view", may, func(r *http.Request) (any, error) {
		in, saved, err := s.Store.Input(r.Context())
		if err != nil {
			return nil, err
		}
		people, agencies := []work.Person{}, []work.Agency{}
		if in.Access != nil {
			people, agencies = in.Access.People, in.Access.Agencies
		}
		return map[string]any{"view": work.Look(in, s.Store.Now()), "entries": saved, "people": people, "agencies": agencies, "settings": in.Settings}, nil
	})
	on("GET /v1/todo", program, func(r *http.Request) (any, error) {
		in, _, err := s.Store.Input(r.Context())
		if err != nil {
			return nil, err
		}
		v := work.Look(in, s.Store.Now())
		return map[string]any{"today": v.Today, "to_do": v.Todo}, nil
	})
	on("POST /v1/entries/{kind}", change, func(r *http.Request) (any, error) {
		in, err := body[struct {
			Version int             `json:"version"`
			By      string          `json:"by"`
			Doc     json.RawMessage `json:"doc"`
		}](r)
		if err != nil {
			return nil, err
		}
		return s.Store.Save(r.Context(), door.Name(r.Context(), in.By), r.PathValue("kind"), in.Version, in.Doc)
	})
	on("GET /v1/entries/{kind}/{id}", may, func(r *http.Request) (any, error) {
		list, err := s.Store.History(r.Context(), r.PathValue("kind"), r.PathValue("id"))
		return map[string]any{"versions": list}, err
	})
	on("GET /v1/days", may, func(r *http.Request) (any, error) {
		q := r.URL.Query()
		from, to := cmp.Or(q.Get("from"), "0000"), cmp.Or(q.Get("to"), "9999")
		list, err := s.Store.Days(r.Context(), from, to)
		return map[string]any{"days": list}, err
	})
	on("GET /v1/days/{day}", may, func(r *http.Request) (any, error) { return s.Store.On(r.Context(), r.PathValue("day")) })
	on("POST /v1/again", change, func(r *http.Request) (any, error) {
		if s.Again == nil {
			return nil, work.Refusal{Status: 409, Code: "alone", Text: "No other part is connected."}
		}
		if err := s.Again(r.Context()); err != nil {
			slog.Warn("another part was not read", "error", err)
		}
		return map[string]bool{"asked": true}, nil
	})
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Store.DB.Ping(r.Context()); err != nil {
			reply(w, r, nil, work.Refusal{Status: 503, Code: "no_database", Text: "The database does not answer."})
			return
		}
		reply(w, r, map[string]any{"ok": true, "part": "safeguards"}, nil)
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
