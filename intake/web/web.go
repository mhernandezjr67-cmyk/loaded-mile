// Package web is the door of intake: the NEMSIS web service, the JSON for our own
// parts, the same API that charting has for reading finished charts, and a screen.
package web

import (
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"loadedmile/intake/care"
	"loadedmile/intake/desk"
	"loadedmile/intake/pass"
)

//go:embed index.html
var page []byte

// Server is everything the door needs.
type Server struct {
	Desk *desk.Desk
	Door *desk.Door
	Keys *pass.File // the sign-in's public keys, or nil when intake runs alone on one computer
	// BehindHTTPS is true when a door in front takes the HTTPS off and says so.
	BehindHTTPS bool

	mu     sync.Mutex
	tokens map[string]token
}

type token struct {
	p     *desk.Program
	until time.Time
}

// Handler gives every address.
func (s *Server) Handler() http.Handler {
	in := http.NewServeMux()
	look, work := "trips.look", "trips.work"
	in.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self' 'sha256-"+pageScript+"'; style-src 'unsafe-inline'; connect-src 'self'; img-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'")
		w.Write(page) //nolint:errcheck // the caller has gone
	})
	in.HandleFunc("GET /v1/me", func(w http.ResponseWriter, r *http.Request) {
		all, err := s.Desk.Agencies(r.Context())
		if err != nil {
			fail(w, r, err)
			return
		}
		out := []map[string]any{}
		for _, a := range all {
			if s.may(r, look, a.AgencyID) {
				out = append(out, map[string]any{"agency_id": a.AgencyID, "name": a.Name, "work": s.may(r, work, a.AgencyID)})
			}
		}
		answer(w, 200, map[string]any{"name": s.name(r), "agencies": out, "kinds": desk.Kinds, "everything": s.may(r, work, "*")})
	})
	agency := func(pattern, need string, do func(w http.ResponseWriter, r *http.Request, agency string) (any, error)) {
		in.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			a := r.PathValue("agency_id")
			if !s.may(r, need, a) {
				fail(w, r, desk.Problem{Status: 403, Code: "not_allowed", Text: "You may not do that for this agency."})
				return
			}
			v, err := do(w, r, a)
			if err != nil {
				fail(w, r, err)
				return
			}
			if v != nil {
				answer(w, 200, v)
			}
		})
	}
	agency("GET /v1/agencies/{agency_id}", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		return s.Desk.Settings(r.Context(), a)
	})
	in.HandleFunc("PUT /v1/agencies/{agency_id}", func(w http.ResponseWriter, r *http.Request) {
		a := r.PathValue("agency_id")
		if !s.may(r, work, "*") { // a new agency, and which state number is whose, are for whoever runs everything
			fail(w, r, desk.Problem{Status: 403, Code: "not_allowed", Text: "Only someone who works for every agency may change this."})
			return
		}
		var set desk.Settings
		if err := read(w, r, &set); err != nil {
			fail(w, r, err)
			return
		}
		set.AgencyID = a
		if err := s.Desk.SaveAgency(r.Context(), set, s.name(r)); err != nil {
			fail(w, r, err)
			return
		}
		answer(w, 200, map[string]any{"saved": true})
	})
	agency("PUT /v1/agencies/{agency_id}/staff", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			Staff []care.Person `json:"staff"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		return map[string]any{"saved": len(x.Staff)}, s.Desk.SavePeople(r.Context(), a, x.Staff, s.name(r))
	})
	agency("PUT /v1/agencies/{agency_id}/places", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			Places []care.Place `json:"places"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		return map[string]any{"saved": len(x.Places)}, s.Desk.SavePlaces(r.Context(), a, x.Places, s.name(r))
	})
	agency("PUT /v1/agencies/{agency_id}/runs", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			Runs []desk.Run `json:"runs"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		n, err := s.Desk.SaveRuns(r.Context(), a, x.Runs, s.name(r))
		return map[string]any{"runs": len(x.Runs), "added": n}, err
	})
	agency("GET /v1/agencies/{agency_id}/runs", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		state := r.URL.Query().Get("state")
		if state != "" && !slices.Contains([]string{"reported", "late", "not_yet_due", "excused", "cancelled"}, state) {
			return nil, desk.Problem{Status: 400, Code: "bad_state", Text: "state must be reported, late, not_yet_due, excused or cancelled."}
		}
		runs, err := s.Desk.Runs(r.Context(), a, state, number(r, "limit", 500, 5000))
		return map[string]any{"runs": runs}, err
	})
	agency("POST /v1/agencies/{agency_id}/runs/excuse", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			Key    string `json:"run_key"`
			Reason string `json:"reason"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		return map[string]any{"saved": true}, s.Desk.Excuse(r.Context(), a, x.Key, x.Reason, s.name(r))
	})
	agency("POST /v1/agencies/{agency_id}/files", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEnvelope))
		if err != nil {
			return nil, desk.Problem{Status: 413, Code: "too_large", Text: "The file is larger than 64 MB, or was cut off."}
		}
		name := r.URL.Query().Get("name")
		if name == "" {
			name = "upload.xml"
		}
		files, err := desk.Files(name, b)
		if err != nil {
			return nil, err
		}
		names := []string{}
		for n := range files {
			names = append(names, n)
		}
		slices.Sort(names)
		out := []*desk.Receipt{}
		for _, n := range names {
			got, err := s.Desk.Receive(r.Context(), desk.Incoming{Channel: "upload", Sender: s.name(r), Name: n, Agency: a, Body: files[n]})
			if err != nil {
				return nil, err
			}
			out = append(out, got)
		}
		return map[string]any{"files": out}, nil
	})
	agency("GET /v1/agencies/{agency_id}/files", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		f, err := s.Desk.FileList(r.Context(), a, number(r, "limit", 100, 1000))
		return map[string]any{"files": f}, err
	})
	agency("GET /v1/agencies/{agency_id}/files/{file_id}", look, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		b, err := s.Desk.File(r.Context(), a, r.PathValue("file_id"))
		if err != nil {
			return nil, err
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8") // so that a browser shows it and never runs it
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Write(b) //nolint:errcheck // the caller has gone
		return nil, nil
	})
	agency("GET /v1/agencies/{agency_id}/summary", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		return s.Desk.Summary(r.Context(), a)
	})
	agency("GET /v1/agencies/{agency_id}/messages", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		m, err := s.Desk.Messages(r.Context(), a)
		return map[string]any{"messages": m}, err
	})
	agency("GET /v1/agencies/{agency_id}/trips", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		q := r.URL.Query()
		if st := q.Get("status"); st != "" && !slices.Contains([]string{desk.Waiting, desk.Ready, desk.Released, desk.Changed, desk.SetAside}, st) {
			return nil, desk.Problem{Status: 400, Code: "bad_status", Text: "status must be waiting, ready, released, changed or set_aside."}
		}
		t, n, err := s.Desk.Trips(r.Context(), a, q.Get("status"), q.Get("find"), number(r, "offset", 0, 1<<30), number(r, "limit", 100, 1000))
		return map[string]any{"trips": t, "total": n}, err
	})
	agency("GET /v1/agencies/{agency_id}/trips/{trip_id}", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		return s.Desk.Trip(r.Context(), a, r.PathValue("trip_id"))
	})
	agency("POST /v1/agencies/{agency_id}/trips/{trip_id}/answers", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x desk.Reply
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		if err := s.Desk.Reply(r.Context(), a, r.PathValue("trip_id"), x, s.name(r)); err != nil {
			return nil, err
		}
		return s.Desk.Trip(r.Context(), a, r.PathValue("trip_id"))
	})
	agency("GET /v1/agencies/{agency_id}/feed", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		after, err := strconv.ParseInt(or(r.URL.Query().Get("after"), "0"), 10, 64)
		if err != nil {
			return nil, desk.Problem{Status: 400, Code: "bad_after", Text: "after must be a number."}
		}
		limit := number(r, "limit", 200, 1000)
		f, err := s.Desk.Feed(r.Context(), a, after, limit)
		next := after
		if len(f) > 0 {
			next = f[len(f)-1].Seq
		}
		return map[string]any{"lines": f, "next": next, "more": len(f) == limit}, err
	})
	all := func(pattern string, do func(w http.ResponseWriter, r *http.Request) (any, error)) {
		in.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !s.may(r, work, "*") {
				fail(w, r, desk.Problem{Status: 403, Code: "not_allowed", Text: "Only someone who works for every agency may do that."})
				return
			}
			v, err := do(w, r)
			if err != nil {
				fail(w, r, err)
				return
			}
			answer(w, 200, v)
		})
	}
	all("GET /v1/programs", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		p, err := s.Desk.Programs(r.Context())
		return map[string]any{"programs": p}, err
	})
	all("POST /v1/programs", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var p desk.Program
		if err := read(w, r, &p); err != nil {
			return nil, err
		}
		pw, err := s.Desk.AddProgram(r.Context(), p, s.name(r))
		return map[string]any{"username": p.Username, "password": pw}, err
	})
	all("POST /v1/programs/{username}/stop", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return map[string]any{"stopped": true}, s.Desk.StopProgram(r.Context(), r.PathValue("username"))
	})

	var guarded http.Handler = in
	if s.Keys != nil {
		guarded = s.Keys.Guard(nil, in)
	} else {
		guarded = alone(in)
	}
	m := http.NewServeMux()
	m.Handle("/", guarded)
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Desk.DB.Ping(r.Context()); err != nil {
			answer(w, 503, map[string]any{"ok": false, "error": "the database does not answer"})
			return
		}
		answer(w, 200, map[string]any{"ok": true})
	})
	// Programs sign in for themselves, so these stand outside the sign-in for people.
	m.HandleFunc("POST /nemsis", s.nemsisService)
	m.HandleFunc("POST /api/v1/sign-in", s.readerSignIn)
	m.HandleFunc("GET /api/v1/agencies/{agency_id}/trips", s.readerTrips)
	m.HandleFunc("GET /api/v1/agencies/{agency_id}/trips/{trip_id}", s.readerTrip)
	return m
}

var pageScript = func() string {
	_, s, _ := strings.Cut(string(page), "<script>")
	s, _, _ = strings.Cut(s, "</script>")
	h := sha256.Sum256([]byte(s))
	return base64.StdEncoding.EncodeToString(h[:])
}()

// alone lets only this computer in, and only pages of our own change anything.
func alone(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := strings.Cut(strings.TrimPrefix(r.Host, "[::1]"), ":")
		if r.Host != "" && host != "" && host != "localhost" && host != "127.0.0.1" || !(&Server{}).Private(r) {
			answer(w, 403, map[string]any{"code": "only_here", "error": "Without the sign-in this screen opens only on the computer it runs on."})
			return
		}
		if o := r.Header.Get("Origin"); r.Method != "GET" && o != "" && o != "http://"+r.Host {
			answer(w, 403, map[string]any{"code": "other_site", "error": "Another site may not do that."})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) may(r *http.Request, what, agency string) bool {
	if s.Keys == nil {
		return true
	}
	p := pass.From(r.Context())
	if agency == "*" {
		_, all := p.Agencies(what)
		return all
	}
	return p.Can(what, agency)
}

func (s *Server) name(r *http.Request) string {
	if s.Keys == nil {
		return "this computer"
	}
	p := pass.From(r.Context())
	return or(p.Name, p.UserID)
}

// ---- the door that looks like charting ----

func (s *Server) readerSignIn(w http.ResponseWriter, r *http.Request) {
	if !s.Private(r) {
		fail(w, r, desk.Problem{Status: 403, Code: "not_private", Text: "Passwords are only taken over HTTPS."})
		return
	}
	var x struct {
		UserID   string `json:"user_id"`
		PIN      string `json:"pin"`
		DeviceID string `json:"device_id"`
	}
	if err := read(w, r, &x); err != nil {
		fail(w, r, err)
		return
	}
	p, err := s.Door.SignIn(r.Context(), "reader", x.UserID, x.PIN)
	if errors.Is(err, desk.ErrSignIn) {
		fail(w, r, desk.Problem{Status: 401, Code: "sign_in", Text: "The user name or password is wrong."})
		return
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	b := make([]byte, 32)
	rand.Read(b) //nolint:errcheck // it never fails
	t := hex.EncodeToString(b)
	now := time.Now()
	s.mu.Lock()
	if s.tokens == nil {
		s.tokens = map[string]token{}
	}
	for k, v := range s.tokens {
		if now.After(v.until) {
			delete(s.tokens, k)
		}
	}
	s.tokens[mark(t)] = token{p, now.Add(12 * time.Hour)}
	s.mu.Unlock()
	answer(w, 200, map[string]any{"token": t, "user_id": p.Username, "role": "billing", "agency_ids": p.Agencies})
}

func mark(t string) string { h := sha256.Sum256([]byte(t)); return string(h[:]) }

func (s *Server) reader(r *http.Request) (string, error) {
	t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	s.mu.Lock()
	k := s.tokens[mark(t)]
	s.mu.Unlock()
	if !ok || k.p == nil || time.Now().After(k.until) {
		return "", desk.Problem{Status: 401, Code: "sign_in", Text: "Sign in again."}
	}
	a := r.PathValue("agency_id")
	var active bool
	if err := s.Desk.DB.QueryRow(r.Context(), "SELECT active FROM intake.program WHERE username = $1", k.p.Username).Scan(&active); err != nil {
		return "", err
	}
	if !active {
		return "", desk.Problem{Status: 401, Code: "sign_in", Text: "This sign-in was stopped."}
	}
	if !slices.Contains(k.p.Agencies, a) {
		return "", desk.Problem{Status: 403, Code: "not_allowed", Text: "This sign-in may not read that agency."}
	}
	return a, nil
}

func (s *Server) readerTrips(w http.ResponseWriter, r *http.Request) {
	a, err := s.reader(r)
	if err != nil {
		fail(w, r, err)
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after_seq"), 10, 64)
	t, err := s.Desk.AsCharting(r.Context(), a, after)
	if err != nil {
		fail(w, r, err)
		return
	}
	answer(w, 200, map[string]any{"agency_id": a, "trips": t})
}

func (s *Server) readerTrip(w http.ResponseWriter, r *http.Request) {
	a, err := s.reader(r)
	if err != nil {
		fail(w, r, err)
		return
	}
	d, err := s.Desk.AsChartingTrip(r.Context(), a, r.PathValue("trip_id"))
	if err != nil {
		fail(w, r, err)
		return
	}
	answer(w, 200, d)
}

// ---- small helpers ----

func or(s, other string) string {
	if s == "" {
		return other
	}
	return s
}

func number(r *http.Request, key string, usual, most int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(key))
	if err != nil || n < 0 {
		return usual
	}
	return min(n, most)
}

func read(w http.ResponseWriter, r *http.Request, into any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return desk.Problem{Status: 400, Code: "bad_json", Text: "The request can not be read: " + err.Error()}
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
	var p desk.Problem
	if errors.As(err, &p) {
		answer(w, p.Status, map[string]any{"code": p.Code, "error": p.Text})
		return
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && strings.HasPrefix(pg.Code, "22") { // text or numbers no database can keep
		answer(w, 400, map[string]any{"code": "bad_value", "error": "The request has a value that can not be kept, such as a zero byte or broken letters."})
		return
	}
	slog.Error("a request failed", "path", r.URL.Path, "error", err)
	answer(w, 500, map[string]any{"code": "server", "error": "Something went wrong here. It was written in the log."})
}
