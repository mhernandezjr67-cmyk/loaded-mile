// Package web is the door of members: JSON for the other parts, and a screen.
package web

import (
	"cmp"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"loadedmile/members/pass"
	"loadedmile/members/plan"
	"loadedmile/members/store"
)

//go:embed index.html
var page []byte

var pageScript = func() string {
	s := string(page)
	a := strings.Index(s, "<script>") + len("<script>")
	h := sha256.Sum256([]byte(s[a:strings.LastIndex(s, "</script>")]))
	return base64.StdEncoding.EncodeToString(h[:])
}()

const look, work = "bills.look", "bills.work"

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
		names, err := s.Store.Agencies(r.Context())
		if err != nil {
			fail(w, r, err)
			return
		}
		if s.Keys != nil {
			mine, _ := pass.From(r.Context()).Agencies(look)
			for _, a := range mine {
				if !slices.Contains(names, a) {
					names = append(names, a)
				}
			}
			slices.Sort(names)
		}
		out := []map[string]any{}
		for _, a := range names {
			if s.may(r, look, a) {
				out = append(out, map[string]any{"agency_id": a, "work": s.may(r, work, a)})
			}
		}
		answer(w, 200, map[string]any{"name": s.name(r), "agencies": out, "any_agency": s.may(r, work, "*"), "today": s.Store.Today()})
	})
	agency := func(pattern, need string, do func(w http.ResponseWriter, r *http.Request, agency string) (any, error)) {
		in.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			a := r.PathValue("agency_id")
			if !s.may(r, need, a) {
				fail(w, r, store.Problem{Status: 403, Code: "not_allowed", Text: "You may not do that for this agency."})
				return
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
	agency("GET "+at, look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		return s.Store.Look(r.Context(), a)
	})
	agency("PUT "+at+"/program", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			Version int          `json:"version"`
			Program plan.Program `json:"program"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		x.Program.AgencyID = a
		if err := s.Store.Save(r.Context(), &x.Program, x.Version, s.name(r)); err != nil {
			return nil, err
		}
		return s.Store.Look(r.Context(), a)
	})
	agency("GET "+at+"/memberships", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		q := r.URL.Query()
		limit, err := strconv.Atoi(q.Get("limit"))
		if err != nil || limit < 1 {
			limit = 100
		}
		l, n, err := s.Store.Find(r.Context(), a, q.Get("period_id"), q.Get("find"), min(limit, 1000))
		return map[string]any{"memberships": l, "total": n}, err
	})
	agency("POST "+at+"/memberships", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var m plan.Membership
		if err := read(w, r, &m); err != nil {
			return nil, err
		}
		m.AgencyID = a
		return s.Store.Enroll(r.Context(), &m, s.name(r))
	})
	agency("GET "+at+"/memberships/{membership_id}", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		return s.Store.Membership(r.Context(), a, r.PathValue("membership_id"))
	})
	agency("POST "+at+"/memberships/{membership_id}/payments", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			PaymentID string `json:"payment_id"`
			PaidOn    string `json:"paid_on"`
			Cents     int64  `json:"cents"`
			How       string `json:"how"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		return s.Store.Pay(r.Context(), a, r.PathValue("membership_id"), x.PaymentID, x.PaidOn, x.How, x.Cents, s.name(r))
	})
	agency("POST "+at+"/memberships/{membership_id}/leave", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			PersonID string `json:"person_id"`
			On       string `json:"on"`
			Why      string `json:"why"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		return s.Store.Leave(r.Context(), a, r.PathValue("membership_id"), x.PersonID, x.On, x.Why, s.name(r))
	})
	ask := func(keep bool) func(http.ResponseWriter, *http.Request, string) (any, error) {
		return func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
			var t plan.Trip
			if err := read(w, r, &t); err != nil {
				return nil, err
			}
			return s.Store.Ask(r.Context(), a, &t, keep, s.name(r))
		}
	}
	agency("POST "+at+"/trips", work, ask(true))
	agency("POST "+at+"/trips/look", look, ask(false))
	agency("GET "+at+"/renewals", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		days, err := strconv.Atoi(r.URL.Query().Get("days"))
		if err != nil || days < 0 || days > 400 {
			days = 60
		}
		l, err := s.Store.Renewals(r.Context(), a, days)
		return map[string]any{"memberships": l}, err
	})
	agency("GET "+at+"/periods/{period_id}/list", look, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		l, err := s.Store.List(r.Context(), a, r.PathValue("period_id"))
		if err != nil || r.URL.Query().Get("as") != "csv" {
			return map[string]any{"members": l}, err
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="members.csv"`)
		w.Header().Set("Cache-Control", "no-store")
		c := csv.NewWriter(w)
		c.UseCRLF = true
		rows := [][]string{{"Name", "Address", "Enrollment date", "Fee paid", "Membership"}}
		for _, m := range l {
			fee := ""
			if m.FeeCents != 0 {
				fee = strings.ReplaceAll(strings.TrimPrefix(plan.Dollars(m.FeeCents), "$"), ",", "")
			}
			rows = append(rows, []string{safe(m.Name), safe(m.Address), m.EnrolledOn, fee, m.MembershipID})
		}
		c.WriteAll(rows) //nolint:errcheck // the caller has gone
		return nil, nil
	})
	return s.guard(in)
}

// safe keeps a spreadsheet from taking a name for a formula.
func safe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func (s *Server) may(r *http.Request, what, agency string) bool {
	return s.Keys == nil || from(r) != "" || pass.From(r.Context()).Can(what, agency)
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
	var c plan.Refused
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &p):
		answer(w, p.Status, map[string]any{"code": p.Code, "error": p.Text})
	case errors.As(err, &c):
		s := strings.TrimSuffix(string(c), ".")
		answer(w, 400, map[string]any{"code": "refused", "error": strings.ToUpper(s[:1]) + s[1:] + "."})
	case errors.As(err, &pg) && strings.HasPrefix(pg.Code, "22"): // text or numbers no database can keep
		answer(w, 400, map[string]any{"code": "bad_value", "error": "The request has a value that can not be kept, such as a zero byte or broken letters."})
	default:
		slog.Error("a request failed", "path", r.URL.Path, "error", err)
		answer(w, 500, map[string]any{"code": "server", "error": "Something went wrong here. It was written in the log."})
	}
}
