// Package web is the JSON interface and the screen.
package web

import (
	"bytes"
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"loadedmile/calls/desk"
	"loadedmile/calls/door"
	"loadedmile/calls/store"
)

//go:embed app.js index.html style.css
var files embed.FS

// What a job in the sign-in means here. Answering the phone is a biller's work. A manager may read along.
const (
	work = "bills.work"
	look = "bills.look"
)

// Server answers.
type Server struct {
	Store *store.Store
	Door  *door.Door
	Seen  func(ctx context.Context, user, agency string, trips []string, what string) error // tells the sign-in part whose records were shown
	Sites map[string]string                                                                 // where the other parts are for a person, by name
}

var refused = desk.Refusal{Status: 403, Code: "not_allowed", Text: "Your job does not include this."}

func body[T any](r *http.Request) (T, error) {
	var in T
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			return in, desk.Refusal{Status: 413, Code: "too_big", Text: "This is too large."}
		}
		return in, desk.Refusal{Status: 400, Code: "bad_json", Text: "The request could not be read: " + err.Error() + "."}
	}
	return in, nil
}

type agency struct {
	ID    string `json:"agency_id"`
	Name  string `json:"name"`
	Phone string `json:"phone"`
}

// Handler gives every address.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	all := func() []string {
		ids := []string{}
		for _, a := range s.Store.Books.Agencies() {
			ids = append(ids, a.AgencyID)
		}
		return ids
	}
	// on gives f the agencies where the person may do what the address needs.
	on := func(route string, f func(*http.Request, []string) (any, error), need ...string) {
		m.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			scope := door.Where(r.Context(), all(), need...)
			if len(scope) == 0 && !door.Person(r.Context(), "", need...) {
				reply(w, r, nil, refused)
				return
			}
			out, err := f(r, scope)
			reply(w, r, out, err)
		})
	}
	// call gives f a call, when it is about an agency of this person or about none yet.
	call := func(r *http.Request, scope []string) (*store.Call, error) {
		c, err := s.Store.Call(r.Context(), r.PathValue("id"))
		if err == nil && c.AgencyID != "" && !slices.Contains(scope, c.AgencyID) {
			return nil, desk.Refusal{Status: 404, Code: "not_found", Text: "There is no such call."}
		}
		return c, err
	}

	on("GET /v1/me", func(r *http.Request, scope []string) (any, error) {
		you, list, insurers := "", []agency{}, []string{}
		if door.Signed(r.Context()) {
			you = door.Name(r.Context(), "")
		}
		for _, a := range s.Store.Books.Agencies() {
			if slices.Contains(scope, a.AgencyID) {
				list = append(list, agency{a.AgencyID, a.Name, a.Phone})
				for _, p := range a.Payers {
					if !slices.Contains(insurers, p.Name) {
						insurers = append(insurers, p.Name)
					}
				}
			}
		}
		return map[string]any{"you": you, "work": len(door.Where(r.Context(), scope, work)) > 0, "today": s.Store.Today(), "agencies": list, "insurers": insurers,
			"kinds": desk.Kinds, "facts": desk.Facts, "reasons": desk.Reasons, "outcomes": desk.Outcomes, "results": desk.Results}, nil
	}, work, look)
	on("GET /v1/today", func(r *http.Request, scope []string) (any, error) {
		backs, err := s.Store.Promises(r.Context(), scope)
		if err != nil {
			return nil, err
		}
		todo, err := s.Store.Todo(r.Context(), scope)
		if err != nil {
			return nil, err
		}
		open, _, err := s.Store.List(r.Context(), store.Filter{Scope: scope, Open: true})
		if err != nil {
			return nil, err
		}
		ins, err := s.Store.Insurers(r.Context(), scope)
		if err != nil {
			return nil, err
		}
		n, cents := 0, int64(0)
		for _, x := range ins {
			n, cents = n+x.Claims, cents+x.Cents
		}
		return map[string]any{"today": s.Store.Today(), "promises": backs, "answers": todo, "open": open, "claims": n, "cents": cents}, nil
	}, work, look)
	// What waits, for the first page of the sign-in: promises that are due, and answers with work in them.
	on("GET /v1/agencies/{agency_id}/waiting", func(r *http.Request, scope []string) (any, error) {
		id := r.PathValue("agency_id")
		if !slices.Contains(scope, id) {
			return nil, refused
		}
		backs, err := s.Store.Promises(r.Context(), []string{id})
		if err != nil {
			return nil, err
		}
		due := []string{}
		for _, b := range backs {
			if b.AgencyID == id && b.Back.On <= s.Store.Today() {
				due = append(due, b.BackID)
			}
		}
		todo, err := s.Store.Todo(r.Context(), []string{id})
		for _, a := range todo {
			due = append(due, fmt.Sprint(a.Seq))
		}
		return map[string]any{"due": due}, err
	}, work, look)

	on("GET /v1/calls", func(r *http.Request, scope []string) (any, error) {
		q := r.URL.Query()
		list, more, err := s.Store.List(r.Context(), store.Filter{Scope: scope, From: q.Get("from"), To: q.Get("to"), Kind: q.Get("kind"), Before: q.Get("before")})
		return map[string]any{"calls": list, "more": more}, err
	}, work, look)
	on("POST /v1/calls", func(r *http.Request, scope []string) (any, error) {
		in, err := body[struct {
			By     string      `json:"by"`
			Out    bool        `json:"we_called"`
			Caller desk.Caller `json:"caller"`
			Back   string      `json:"back_id"`
		}](r)
		if err != nil {
			return nil, err
		}
		if in.Back != "" {
			if a, err := s.Store.PromiseOf(r.Context(), in.Back); err != nil {
				return nil, err
			} else if a != "" && !slices.Contains(scope, a) {
				return nil, refused
			}
		}
		return s.Store.Start(r.Context(), door.Name(r.Context(), in.By), in.Out, in.Caller, "", in.Back)
	}, work)
	on("GET /v1/calls/{id}", func(r *http.Request, scope []string) (any, error) { return call(r, scope) }, work, look)
	on("POST /v1/calls/{id}/find", func(r *http.Request, scope []string) (any, error) {
		in, err := body[store.Query](r)
		if err != nil {
			return nil, err
		}
		if c, err := call(r, scope); err != nil {
			return nil, err
		} else if c.Ended != nil {
			return nil, desk.Refusal{Status: 409, Code: "ended", Text: "This call has ended."}
		} else if k := desk.KindOf(c.Caller.Kind); k == nil || k.Level == desk.Nothing {
			return nil, desk.Refusal{Status: 409, Code: "nothing", Text: "Nothing may be said to this caller, so nobody is looked up."}
		}
		hits, more, err := s.Store.Find(r.Context(), scope, in)
		if hits == nil {
			hits = []store.Hit{}
		}
		return map[string]any{"people": hits, "more": more}, err
	}, work)
	on("POST /v1/calls/{id}/check", func(r *http.Request, scope []string) (any, error) {
		in, err := body[struct {
			AgencyID string            `json:"agency_id"`
			Person   string            `json:"person"`
			Said     map[string]string `json:"said"`
			Proof    string            `json:"proof"`
		}](r)
		if err != nil {
			return nil, err
		}
		if _, err := call(r, scope); err != nil {
			return nil, err
		}
		if !slices.Contains(scope, in.AgencyID) {
			return nil, refused
		}
		c, may, err := s.Store.Check(r.Context(), r.PathValue("id"), in.AgencyID, in.Person, in.Said, in.Proof)
		if err != nil {
			return nil, err
		}
		return map[string]any{"call": c, "may": may}, nil
	}, work)
	on("GET /v1/calls/{id}/told", func(r *http.Request, scope []string) (any, error) {
		c, err := call(r, scope)
		if err != nil {
			return nil, err
		}
		if c.Ended != nil {
			return nil, desk.Refusal{Status: 409, Code: "ended", Text: "This call has ended. Start a new one to see the patient again."}
		}
		out, err := s.Store.Tell(r.Context(), c, r.URL.Query().Get("lang"))
		if err != nil {
			return nil, err
		}
		if u := door.User(r.Context()); s.Seen != nil && u != "" && len(out.Trips()) > 0 {
			if err := s.Seen(r.Context(), u, c.AgencyID, out.Trips(), "Told a caller about the patient, call "+c.CallID); err != nil {
				slog.Warn("the sign-in did not write down whose record was shown. It stands in the call itself", "call", c.CallID, "error", err)
			}
		}
		return out, nil
	}, work)
	on("POST /v1/calls/{id}/end", func(r *http.Request, scope []string) (any, error) {
		in, err := body[desk.Ending](r)
		if err != nil {
			return nil, err
		}
		if _, err := call(r, scope); err != nil {
			return nil, err
		}
		return s.Store.End(r.Context(), r.PathValue("id"), in)
	}, work)
	on("POST /v1/calls/{id}/notes", func(r *http.Request, scope []string) (any, error) {
		in, err := body[struct {
			By   string `json:"by"`
			Text string `json:"text"`
		}](r)
		if err != nil {
			return nil, err
		}
		if _, err := call(r, scope); err != nil {
			return nil, err
		}
		if err := s.Store.AddNote(r.Context(), r.PathValue("id"), door.Name(r.Context(), in.By), in.Text); err != nil {
			return nil, err
		}
		return call(r, scope)
	}, work)
	on("POST /v1/promises/{id}", func(r *http.Request, scope []string) (any, error) {
		in, err := body[struct {
			By   string     `json:"by"`
			Why  string     `json:"why"`
			Move *desk.Back `json:"move"`
		}](r)
		if err != nil {
			return nil, err
		}
		if a, err := s.Store.PromiseOf(r.Context(), r.PathValue("id")); err != nil {
			return nil, err
		} else if a != "" && !slices.Contains(scope, a) {
			return nil, refused
		}
		return map[string]bool{"ok": true}, s.Store.Settle(r.Context(), r.PathValue("id"), door.Name(r.Context(), in.By), in.Why, in.Move)
	}, work)

	on("GET /v1/insurers", func(r *http.Request, scope []string) (any, error) {
		list, err := s.Store.Insurers(r.Context(), scope)
		return map[string]any{"insurers": list}, err
	}, work, look)
	on("GET /v1/insurers/{key}", func(r *http.Request, scope []string) (any, error) {
		out, err := s.Store.Sheet(r.Context(), scope, r.PathValue("key"))
		if err != nil {
			return nil, err
		}
		if u := door.User(r.Context()); s.Seen != nil && u != "" {
			by := map[string][]string{}
			for _, c := range append(slices.Clone(out.Now), out.Later...) {
				by[c.AgencyID] = append(by[c.AgencyID], c.TripID)
			}
			for a, trips := range by {
				if err := s.Seen(r.Context(), u, a, trips, "Opened the claims to phone "+out.Name+" about"); err != nil {
					slog.Warn("the sign-in did not write down whose records were shown", "insurer", out.Key, "error", err)
				}
			}
		}
		return out, nil
	}, work, look)
	on("POST /v1/insurers/{key}", func(r *http.Request, scope []string) (any, error) {
		in, err := body[struct {
			By      string      `json:"by"`
			Version int         `json:"version"`
			Reach   store.Reach `json:"reach"`
		}](r)
		if err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, s.Store.SaveReach(r.Context(), scope, r.PathValue("key"), door.Name(r.Context(), in.By), in.Version, in.Reach)
	}, work)
	on("POST /v1/insurers/{key}/calls", func(r *http.Request, scope []string) (any, error) {
		in, err := body[struct {
			By string `json:"by"`
		}](r)
		if err != nil {
			return nil, err
		}
		if _, err := s.Store.Sheet(r.Context(), scope, r.PathValue("key")); err != nil {
			return nil, err
		}
		return s.Store.Start(r.Context(), door.Name(r.Context(), in.By), true, desk.Caller{}, r.PathValue("key"), "")
	}, work)
	on("POST /v1/calls/{id}/answers", func(r *http.Request, scope []string) (any, error) {
		in, err := body[desk.Said](r)
		if err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, s.Store.Say(r.Context(), scope, r.PathValue("id"), in)
	}, work)
	on("POST /v1/calls/{id}/finish", func(r *http.Request, scope []string) (any, error) {
		in, err := body[struct {
			Reached bool      `json:"reached"`
			Talk    desk.Talk `json:"talk"`
			Note    string    `json:"note"`
		}](r)
		if err != nil {
			return nil, err
		}
		return s.Store.Finish(r.Context(), r.PathValue("id"), in.Reached, in.Talk, in.Note)
	}, work)
	on("POST /v1/answers/{seq}/done", func(r *http.Request, scope []string) (any, error) {
		in, err := body[struct {
			By   string `json:"by"`
			Note string `json:"note"`
		}](r)
		if err != nil {
			return nil, err
		}
		seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
		if err != nil {
			return nil, desk.Refusal{Status: 404, Code: "not_found", Text: "There is no such answer."}
		}
		return map[string]bool{"ok": true}, s.Store.DoneWork(r.Context(), scope, seq, door.Name(r.Context(), in.By), in.Note)
	}, work)
	on("GET /v1/numbers", func(r *http.Request, scope []string) (any, error) {
		days, err := strconv.Atoi(cmp.Or(r.URL.Query().Get("days"), "30"))
		if err != nil {
			return nil, desk.Refusal{Status: 400, Code: "days", Text: "Choose 1 to 366 days."}
		}
		return s.Store.Numbers(r.Context(), scope, days)
	}, work, look)
	// For the billing program: what insurers said by phone.
	m.HandleFunc("GET /v1/agencies/{agency_id}/answers", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("agency_id")
		if !door.Program(r.Context()) && !door.Person(r.Context(), id, work, look) {
			reply(w, r, nil, refused)
			return
		}
		after, err := strconv.ParseInt(cmp.Or(r.URL.Query().Get("after"), "0"), 10, 64)
		if err != nil {
			reply(w, r, nil, desk.Refusal{Status: 400, Code: "after", Text: "after is the seq of the last answer you have."})
			return
		}
		list, err := s.Store.Answers(r.Context(), id, after)
		reply(w, r, map[string]any{"agency_id": id, "answers": list}, err)
	})
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Store.DB.Ping(r.Context()); err != nil {
			reply(w, r, nil, desk.Refusal{Status: 503, Code: "no_database", Text: "The database does not answer."})
			return
		}
		reply(w, r, map[string]any{"ok": true, "part": "calls"}, nil)
	})
	// The gate turns links to other parts in a page into links to their doors, so they stand in the page.
	first, _ := files.ReadFile("index.html")
	links := ""
	for _, name := range slices.Sorted(maps.Keys(s.Sites)) {
		links += `<a data-part="` + html.EscapeString(name) + `" href="` + html.EscapeString(s.Sites[name]) + `"></a>`
	}
	first = bytes.Replace(first, []byte("<!--parts-->"), []byte(links), 1)
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(first) //nolint:errcheck // the reader has gone away
	})
	page, _ := fs.Sub(files, ".")
	for path, name := range map[string]string{"GET /app.js": "app.js", "GET /style.css": "style.css"} {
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
			reply(w, r, nil, desk.Refusal{Status: 403, Code: "only_here", Text: "This program answers only on this computer."})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if f := r.Header.Get("Sec-Fetch-Site"); f != "" && f != "same-origin" {
				reply(w, r, nil, desk.Refusal{Status: 403, Code: "other_site", Text: "Another web site may not write here."})
				return
			}
			if t, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); t != "application/json" {
				reply(w, r, nil, desk.Refusal{Status: 415, Code: "send_json", Text: "Send JSON, with Content-Type application/json."})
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
		var x desk.Refusal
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

// Access tells the sign-in part whose records were shown.
func Access(url, key string) func(ctx context.Context, user, agency string, trips []string, what string) error {
	if url == "" || key == "" {
		return nil
	}
	h := &http.Client{Timeout: 3 * time.Second}
	return func(ctx context.Context, user, agency string, trips []string, what string) error {
		b, err := json.Marshal(map[string]any{"user_id": user, "agency_id": agency, "trip_ids": trips, "changed": false, "what": what})
		if err != nil {
			return err
		}
		r, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(url, "/")+"/v1/seen", bytes.NewReader(b))
		if err != nil {
			return err
		}
		r.Header.Set("Authorization", "Bearer "+key)
		res, err := h.Do(r)
		if err != nil {
			return err
		}
		res.Body.Close()
		if res.StatusCode != 200 {
			return fmt.Errorf("it answered with status %d", res.StatusCode)
		}
		return nil
	}
}

// Privacy asks the part privacy what a patient wanted, ride by ride. It gives nothing when that part is not connected.
func Privacy(at, key string) func(ctx context.Context, agency string, q []desk.Question) ([]desk.Wish, error) {
	if at == "" || key == "" {
		return nil
	}
	h := &http.Client{Timeout: 3 * time.Second}
	return func(ctx context.Context, agency string, q []desk.Question) ([]desk.Wish, error) {
		ctx, stop := context.WithTimeout(ctx, 4*time.Second) // somebody is on the line
		defer stop()
		out := make([]desk.Wish, len(q))
		for i := range q {
			b, err := json.Marshal(q[i])
			if err != nil {
				return nil, err
			}
			r, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(at, "/")+"/v1/agencies/"+url.PathEscape(agency)+"/may", bytes.NewReader(b))
			if err != nil {
				return nil, err
			}
			r.Header.Set("Content-Type", "application/json")
			r.SetBasicAuth("calls", key)
			res, err := h.Do(r)
			if err != nil {
				return nil, err
			}
			err = json.NewDecoder(res.Body).Decode(&out[i])
			res.Body.Close()
			if res.StatusCode != 200 {
				return nil, fmt.Errorf("it answered with status %d", res.StatusCode)
			}
			if err != nil {
				return nil, err
			}
		}
		return out, nil
	}
}
