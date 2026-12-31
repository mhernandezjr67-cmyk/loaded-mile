// Package web is the door of audits: JSON for the other parts, and a screen.
package web

import (
	"cmp"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"loadedmile/audits/cases"
	"loadedmile/audits/pass"
	"loadedmile/audits/rules"
	"loadedmile/audits/store"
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

// Line is a case in a list.
type Line struct {
	AgencyID  string        `json:"agency_id"`
	CaseID    string        `json:"case_id"`
	Name      string        `json:"name"`
	Kind      string        `json:"kind"`
	Reviewer  string        `json:"reviewer,omitempty"`
	Payer     string        `json:"payer"`
	Stage     string        `json:"stage"`
	NextDue   string        `json:"next_due,omitempty"`
	Next      string        `json:"next,omitempty"` // what is due then
	Claims    int           `json:"claims"`
	Principal int64         `json:"principal_cents"`
	Balance   int64         `json:"balance_cents"`
	Taking    *cases.Taking `json:"taking,omitempty"`
	ToDo      int           `json:"to_do"` // remarks that ask for something
}

func line(f *store.Full) Line {
	c, v := f.Case, f.View
	l := Line{AgencyID: c.AgencyID, CaseID: c.CaseID, Name: c.Name, Kind: c.Kind, Reviewer: c.Reviewer, Payer: c.Payer, Stage: v.Stage, NextDue: v.NextDue, Claims: len(c.Claims), Taking: v.Taking}
	if v.Money != nil {
		l.Principal, l.Balance = v.Money.PrincipalCents, v.Money.BalanceCents
	}
	for _, d := range v.Due {
		if d.State == "open" && d.Kind != "watch" && d.On == v.NextDue && l.Next == "" {
			l.Next = d.What
		}
	}
	for _, r := range v.Remarks {
		if r.Weight == "act" {
			l.ToDo++
		}
	}
	return l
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
		if s.Keys != nil { // an agency with no case yet is known from the pass
			mine, _ := pass.From(r.Context()).Agencies(look)
			for _, a := range mine {
				if !slices.Contains(names, a) {
					names = append(names, a)
				}
			}
		}
		slices.Sort(names)
		out := []map[string]any{}
		for _, a := range names {
			if s.may(r, look, a) {
				out = append(out, map[string]any{"agency_id": a, "work": s.may(r, work, a)})
			}
		}
		answer(w, 200, map[string]any{"name": s.name(r), "agencies": out, "any_agency": s.may(r, work, "*"), "today": s.Store.Today()})
	})
	in.HandleFunc("GET /v1/rules", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, 200, map[string]any{"rules": rules.All, "events": cases.Types, "papers": cases.Papers})
	})
	in.HandleFunc("GET /v1/cases", func(w http.ResponseWriter, r *http.Request) {
		get := s.Store.Open
		switch r.URL.Query().Get("state") {
		case "", "open":
		case "all":
			get = s.Store.All
		default:
			fail(w, r, store.Problem{Status: 400, Code: "bad_state", Text: "state must be open or all."})
			return
		}
		list, err := s.reach(r, get)
		if err != nil {
			fail(w, r, err)
			return
		}
		out := []Line{}
		for _, f := range list {
			out = append(out, line(f))
		}
		slices.SortStableFunc(out, func(a, b Line) int {
			return cmp.Or(cmp.Compare(cmp.Or(a.NextDue, "9"), cmp.Or(b.NextDue, "9")), cmp.Compare(a.CaseID, b.CaseID))
		})
		answer(w, 200, map[string]any{"today": s.Store.Today(), "cases": out})
	})
	in.HandleFunc("GET /v1/due", func(w http.ResponseWriter, r *http.Request) {
		until := r.URL.Query().Get("until")
		if until == "" {
			until = rules.Add(s.Store.Today(), 14)
		} else if _, err := rules.Parse(until); err != nil {
			fail(w, r, store.Problem{Status: 400, Code: "bad_date", Text: "until: " + err.Error() + "."})
			return
		}
		list, err := s.reach(r, s.Store.Open)
		if err != nil {
			fail(w, r, err)
			return
		}
		type due struct {
			AgencyID string `json:"agency_id"`
			CaseID   string `json:"case_id"`
			Name     string `json:"name"`
			cases.Due
		}
		out := []due{}
		for _, f := range list {
			for _, d := range f.View.Due {
				if d.Kind != "watch" && d.On <= until && (d.State == "open" || d.State == "missed" && d.Kind == "must" && d.DoneOn == "") {
					out = append(out, due{f.Case.AgencyID, f.Case.CaseID, f.Case.Name, d})
				}
			}
		}
		slices.SortStableFunc(out, func(a, b due) int { return cmp.Or(cmp.Compare(a.On, b.On), cmp.Compare(a.CaseID, b.CaseID)) })
		answer(w, 200, map[string]any{"today": s.Store.Today(), "until": until, "due": out})
	})
	in.HandleFunc("POST /v1/look", func(w http.ResponseWriter, r *http.Request) {
		// Works a case out without keeping it, for any day.
		var x struct {
			Today string     `json:"today"`
			Case  cases.Case `json:"case"`
		}
		if err := read(w, r, &x); err != nil {
			fail(w, r, err)
			return
		}
		x.Today = cmp.Or(x.Today, s.Store.Today())
		if _, err := rules.Parse(x.Today); err != nil {
			fail(w, r, store.Problem{Status: 400, Code: "bad_date", Text: "today: " + err.Error() + "."})
			return
		}
		x.Case.AgencyID, x.Case.CaseID = cmp.Or(x.Case.AgencyID, "none"), cmp.Or(x.Case.CaseID, "none")
		todo := x.Case.Events
		x.Case.Events = nil
		if err := x.Case.Check(); err != nil {
			fail(w, r, err)
			return
		}
		for _, e := range todo {
			if err := x.Case.Take(e, x.Today); err != nil {
				fail(w, r, err)
				return
			}
		}
		answer(w, 200, x.Case.Look(x.Today))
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
				return
			}
			answer(w, 200, v)
		})
	}
	agency("POST /v1/agencies/{agency_id}/cases", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var c cases.Case
		if err := read(w, r, &c); err != nil {
			return nil, err
		}
		if c.AgencyID != "" && c.AgencyID != a {
			return nil, store.Problem{Status: 400, Code: "other_agency", Text: "The case names another agency."}
		}
		c.AgencyID = a
		return s.Store.Make(r.Context(), &c, nil, s.name(r))
	})
	agency("POST /v1/agencies/{agency_id}/draw", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var d store.Drawing
		if err := read(w, r, &d); err != nil {
			return nil, err
		}
		return s.Store.Draw(r.Context(), a, d, s.name(r))
	})
	agency("GET /v1/agencies/{agency_id}/cases/{case_id}", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		return s.Store.Get(r.Context(), a, r.PathValue("case_id"))
	})
	agency("POST /v1/agencies/{agency_id}/cases/{case_id}/claims", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			Claims []cases.Claim `json:"claims"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		return s.Store.Claims(r.Context(), a, r.PathValue("case_id"), x.Claims)
	})
	agency("POST /v1/agencies/{agency_id}/cases/{case_id}/events", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			Key string `json:"key"`
			cases.Event
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		return s.Store.Add(r.Context(), a, r.PathValue("case_id"), x.Key, s.name(r), x.Event)
	})
	agency("POST /v1/agencies/{agency_id}/cases/{case_id}/strike", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			Seq int    `json:"seq"`
			Why string `json:"why"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		return s.Store.Strike(r.Context(), a, r.PathValue("case_id"), x.Seq, s.name(r), x.Why)
	})
	agency("GET /v1/agencies/{agency_id}/claims/{claim_id}", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		list, err := s.Store.ByClaim(r.Context(), a, r.PathValue("claim_id"))
		if err != nil {
			return nil, err
		}
		type in struct {
			CaseID   string    `json:"case_id"`
			Name     string    `json:"name"`
			Reviewer string    `json:"reviewer,omitempty"`
			Stage    string    `json:"stage"`
			Claim    cases.Now `json:"claim"`
		}
		out, hold := []in{}, false
		for _, f := range list {
			i := slices.IndexFunc(f.View.Claims, func(n cases.Now) bool { return n.ClaimID == r.PathValue("claim_id") })
			out = append(out, in{f.Case.CaseID, f.Case.Name, f.Case.Reviewer, f.View.Stage, f.View.Claims[i]})
			hold = hold || !slices.Contains([]string{"closed", "settled", "returned", "nothing_found"}, f.View.Stage)
		}
		// hold tells other parts not to correct or bill the claim again meanwhile.
		return map[string]any{"claim_id": r.PathValue("claim_id"), "hold": hold, "cases": out}, nil
	})
	return s.guard(in)
}

// reach reads cases of the agencies this person may see.
func (s *Server) reach(r *http.Request, get func(ctx context.Context, agencies []string) ([]*store.Full, error)) ([]*store.Full, error) {
	var want []string
	if a := r.URL.Query().Get("agency_id"); a != "" {
		want = []string{a}
		if !s.may(r, look, a) {
			return nil, store.Problem{Status: 403, Code: "not_allowed", Text: "You may not do that for this agency."}
		}
	} else if !s.may(r, look, "*") {
		all, err := s.Store.Agencies(r.Context())
		if err != nil {
			return nil, err
		}
		want = []string{}
		for _, a := range all {
			if s.may(r, look, a) {
				want = append(want, a)
			}
		}
	}
	return get(r.Context(), want)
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
		if r.Method == http.MethodPost {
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
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20))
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
	var c cases.Refused
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &p):
		answer(w, p.Status, map[string]any{"code": p.Code, "error": p.Text})
	case errors.As(err, &c):
		s := string(c)
		answer(w, 400, map[string]any{"code": "refused", "error": strings.ToUpper(s[:1]) + s[1:] + "."})
	case errors.As(err, &pg) && strings.HasPrefix(pg.Code, "22"): // text or numbers no database can keep
		answer(w, 400, map[string]any{"code": "bad_value", "error": "The request has a value that can not be kept, such as a zero byte or broken letters."})
	default:
		slog.Error("a request failed", "path", r.URL.Path, "error", err)
		answer(w, 500, map[string]any{"code": "server", "error": "Something went wrong here. It was written in the log."})
	}
}
