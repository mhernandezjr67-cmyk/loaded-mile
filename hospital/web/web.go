// Package web is the door of hospital: JSON for the other parts, and a screen.
package web

import (
	"cmp"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"loadedmile/hospital/fhir"
	"loadedmile/hospital/hl7"
	"loadedmile/hospital/listen"
	"loadedmile/hospital/match"
	"loadedmile/hospital/pass"
	"loadedmile/hospital/store"
	"loadedmile/hospital/visit"
)

//go:embed index.html
var page []byte

var pageScript = func() string {
	s := string(page)
	a := strings.Index(s, "<script>") + len("<script>")
	h := sha256.Sum256([]byte(s[a:strings.LastIndex(s, "</script>")]))
	return base64.StdEncoding.EncodeToString(h[:])
}()

const look, work = "trips.look", "trips.work"

// Server is everything the door needs.
type Server struct {
	Store    *store.Store
	Key      *fhir.Key  // what we sign in to hospitals with, or nil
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
	limit := func(r *http.Request, most int) int {
		n, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil || n < 1 {
			n = 100
		}
		return min(n, most)
	}
	after := func(r *http.Request) (int64, error) {
		q := r.URL.Query().Get("after")
		if q == "" {
			return 0, nil
		}
		n, err := strconv.ParseInt(q, 10, 64)
		if err != nil || n < 0 {
			return 0, store.Problem{Status: 400, Code: "bad_after", Text: "after has to be a number."}
		}
		return n, nil
	}
	all("GET /v1/hospitals", look, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		l, strangers, err := s.Store.Lines(r.Context())
		return map[string]any{"hospitals": l, "unknown_senders": strangers, "kept_fields": visit.What, "kinds": visit.Kinds}, err
	})
	all("PUT /v1/hospitals/{hospital_id}", work, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var x struct {
			Version  int            `json:"version"`
			Hospital visit.Hospital `json:"hospital"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		x.Hospital.HospitalID = r.PathValue("hospital_id")
		if err := s.Store.SaveHospital(r.Context(), &x.Hospital, x.Version, s.name(r)); err != nil {
			return nil, err
		}
		return map[string]any{"version": x.Version + 1}, nil
	})
	// Some hospitals send over the web instead of a plain socket. The answer is HL7 too.
	in.HandleFunc("POST /v1/messages", func(w http.ResponseWriter, r *http.Request) {
		if !s.may(r, work, "*") {
			fail(w, r, store.Problem{Status: 403, Code: "not_allowed", Text: "This is for programs that may work for every agency."})
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, hl7.MaxMessage))
		if err != nil {
			fail(w, r, store.Problem{Status: 413, Code: "too_long", Text: "The message is too long."})
			return
		}
		a, err := listen.Answer(r.Context(), s.Store, b)
		if err != nil {
			fail(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/hl7-v2; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(a) //nolint:errcheck // the caller has gone
	})
	// To set up a hospital: how its messages are built, without what is in them.
	all("POST /v1/shape", work, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var x struct {
			Text string `json:"text"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		out := []map[string]any{}
		for i, b := range hl7.Split([]byte(x.Text)) {
			if i == 50 {
				break
			}
			m, err := hl7.Parse(b)
			if err != nil {
				out = append(out, map[string]any{"problem": err.Error()})
				continue
			}
			h, from, err := s.Store.Whose(r.Context(), m)
			if err != nil {
				return nil, err
			}
			one := map[string]any{"sender": from, "shape": m.Shape()}
			if h == nil {
				h = &visit.Hospital{}
			} else {
				one["hospital_name"] = h.Name
			}
			if e, err := visit.From(m, h); err != nil {
				one["problem"] = err.Error()
			} else {
				has := map[string]bool{"name": !e.Person.Unnamed(), "birth date": e.Person.DOB != "", "patient number": e.MRN != "", "visit number": e.Visit != "", "time of arrival": e.Admit != "", "address": e.Person.Address != nil, "phone": e.Person.Phone != "", "kind of visit": e.Class != ""}
				cards := []string{}
				for _, c := range e.Cards {
					cards = append(cards, c.Payer+" ("+c.Kind+")"+map[bool]string{true: "", false: ", no number"}[c.Member != ""])
				}
				one["found"], one["insurance"] = has, cards
			}
			out = append(out, one)
		}
		return map[string]any{"messages": out}, nil
	})
	in.HandleFunc("POST /v1/trips", func(w http.ResponseWriter, r *http.Request) {
		var x struct {
			Trips []match.Trip `json:"trips"`
		}
		if err := read(w, r, &x); err != nil {
			fail(w, r, err)
			return
		}
		if len(x.Trips) > 1000 {
			fail(w, r, store.Problem{Status: 400, Code: "too_many", Text: "Send at most 1,000 trips at a time."})
			return
		}
		for _, t := range x.Trips {
			if !s.may(r, work, t.AgencyID) {
				fail(w, r, store.Problem{Status: 403, Code: "not_allowed", Text: "You may not do that for this agency."})
				return
			}
		}
		l, err := s.Store.Trips(r.Context(), x.Trips, s.name(r))
		if err != nil {
			fail(w, r, err)
			return
		}
		answer(w, 200, map[string]any{"trips": l})
	})
	all("GET /v1/news", look, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		n, err := after(r)
		if err != nil {
			return nil, err
		}
		l, err := s.Store.News(r.Context(), "", n, limit(r, 1000))
		return map[string]any{"news": l}, err
	})
	const at = "/v1/agencies/{agency_id}"
	agency("GET "+at+"/news", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		n, err := after(r)
		if err != nil {
			return nil, err
		}
		l, err := s.Store.News(r.Context(), a, n, limit(r, 1000))
		return map[string]any{"news": l}, err
	})
	agency("GET "+at+"/trips", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		q := r.URL.Query()
		l, n, err := s.Store.List(r.Context(), a, q.Get("state"), q.Get("find"), limit(r, 500))
		return map[string]any{"trips": l, "total": n}, err
	})
	agency("GET "+at+"/trips/{trip_id}", look, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		return s.Store.Trip(r.Context(), a, r.PathValue("trip_id"))
	})
	agency("POST "+at+"/trips/{trip_id}/decide", work, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			Key string `json:"key"`
			Yes bool   `json:"yes"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		return s.Store.Decide(r.Context(), a, r.PathValue("trip_id"), x.Key, x.Yes, s.name(r))
	})
	in.HandleFunc("GET /.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		if s.Key == nil {
			answer(w, 404, map[string]any{"code": "no_key", "error": "There is no key."})
			return
		}
		answer(w, 200, s.Key.JWKS())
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
			if t, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); r.URL.Path == "/v1/messages" && t != "application/hl7-v2" {
				fail(w, r, store.Problem{Status: 415, Code: "send_hl7", Text: "Send one HL7 message, with Content-Type application/hl7-v2."})
				return
			} else if r.URL.Path != "/v1/messages" && t != "application/json" {
				fail(w, r, store.Problem{Status: 415, Code: "send_json", Text: "Send JSON, with Content-Type application/json."})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
	if s.Keys != nil {
		people := s.Keys.Guard([]string{"/healthz", "/.well-known/jwks.json"}, tell)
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
