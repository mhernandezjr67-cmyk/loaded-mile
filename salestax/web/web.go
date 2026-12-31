// Package web is the door of salestax: JSON for the other parts, and a screen.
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
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"loadedmile/salestax/pass"
	"loadedmile/salestax/store"
	"loadedmile/salestax/tax"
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
		answer(w, 200, map[string]any{"name": s.name(r), "work": s.may(r, work, "*"), "today": s.Store.Today()})
	})
	// The books are the billing company's own, so only people who may see every agency get in.
	all := func(pattern, need string, do func(w http.ResponseWriter, r *http.Request) (any, error)) {
		in.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !s.may(r, need, "*") {
				fail(w, r, store.Problem{Status: 403, Code: "not_allowed", Text: "This is for people who may work for every agency."})
				return
			}
			v, err := do(w, r)
			if err != nil {
				fail(w, r, err)
			} else if v != nil {
				answer(w, 200, v)
			}
		})
	}
	all("GET /v1/works", look, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		c, _, err := s.Store.Company(r.Context())
		var p store.Problem
		if errors.As(err, &p) {
			c = &tax.Company{}
		} else if err != nil {
			return nil, err
		}
		out := []map[string]any{}
		for _, w := range tax.Works {
			how, open, why := c.Treat(&w)
			out = append(out, map[string]any{"work": w, "how": how, "open": open, "why": why})
		}
		return map[string]any{"works": out, "kinds": tax.Kinds}, nil
	})
	all("GET /v1/company", look, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		c, v, err := s.Store.Company(r.Context())
		return map[string]any{"company": c, "version": v}, err
	})
	all("PUT /v1/company", work, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var x struct {
			Version int         `json:"version"`
			Company tax.Company `json:"company"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		return map[string]any{"version": x.Version + 1}, s.Store.SaveCompany(r.Context(), &x.Company, x.Version, s.name(r))
	})
	all("GET /v1/customers", look, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		l, err := s.Store.Customers(r.Context())
		return map[string]any{"customers": l}, err
	})
	all("PUT /v1/customers/{agency_id}", work, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var x struct {
			Version  int          `json:"version"`
			Customer tax.Customer `json:"customer"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		x.Customer.AgencyID = r.PathValue("agency_id")
		return map[string]any{"version": x.Version + 1}, s.Store.SaveCustomer(r.Context(), &x.Customer, x.Version, s.name(r))
	})
	all("POST /v1/try", look, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var v tax.Invoice
		if err := read(w, r, &v); err != nil {
			return nil, err
		}
		return s.Store.Try(r.Context(), &v)
	})
	all("GET /v1/invoices", look, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		n, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil || n < 1 {
			n = 100
		}
		l, err := s.Store.Invoices(r.Context(), r.URL.Query().Get("agency_id"), min(n, 500))
		return map[string]any{"invoices": l}, err
	})
	all("POST /v1/invoices", work, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var v tax.Invoice
		if err := read(w, r, &v); err != nil {
			return nil, err
		}
		return s.Store.Keep(r.Context(), &v, s.name(r))
	})
	all("GET /v1/invoices/{invoice_id}", look, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Store.Invoice(r.Context(), r.PathValue("invoice_id"))
	})
	all("POST /v1/invoices/{invoice_id}/payments", work, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var p store.Payment
		if err := read(w, r, &p); err != nil {
			return nil, err
		}
		return s.Store.Pay(r.Context(), r.PathValue("invoice_id"), &p, s.name(r))
	})
	all("GET /v1/returns", look, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		l, err := s.Store.Sheets(r.Context())
		return map[string]any{"returns": l}, err
	})
	all("GET /v1/returns/{period}", look, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Store.Sheet(r.Context(), r.PathValue("period"))
	})
	all("POST /v1/returns/{period}/filed", work, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var x struct {
			On           string `json:"on"`
			Confirmation string `json:"confirmation"`
			Tax          int64  `json:"tax_cents"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		return s.Store.File(r.Context(), r.PathValue("period"), x.On, x.Confirmation, x.Tax, s.name(r))
	})
	return s.guard(in)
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
	var c tax.Refused
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &p):
		answer(w, p.Status, map[string]any{"code": p.Code, "error": p.Text})
	case errors.As(err, &c):
		answer(w, 400, map[string]any{"code": "refused", "error": string(c)})
	case errors.As(err, &pg) && strings.HasPrefix(pg.Code, "22"): // text or numbers no database can keep
		answer(w, 400, map[string]any{"code": "bad_value", "error": "The request has a value that can not be kept, such as a zero byte or broken letters."})
	default:
		slog.Error("a request failed", "path", r.URL.Path, "error", err)
		answer(w, 500, map[string]any{"code": "server", "error": "Something went wrong here. It was written in the log."})
	}
}
