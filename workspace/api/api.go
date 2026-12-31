// Package api serves the screen and its JSON. It answers only on this computer
// unless told otherwise, and it has no sign-in: see the README.
package api

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/workspace/desk"
	"loadedmile/workspace/pass"
	"loadedmile/workspace/records"
)

type server struct {
	d     *desk.Desk
	hosts []string  // names this server answers to, besides local ones
	keys  pass.Keys // when set, every request needs a pass from the gate
}

// Handler serves the API and the files of the screen.
func Handler(d *desk.Desk, web fs.FS, hosts ...string) http.Handler {
	s := &server{d: d, hosts: hosts}
	// LM_ACCESS_KEYS names the gate's public.txt. With it, this server believes only the
	// gate about who is asking, and shows only the agencies in the pass.
	if file := os.Getenv("LM_ACCESS_KEYS"); file != "" {
		k, err := pass.ReadKeys(file)
		if err != nil {
			log.Printf("nothing is shown until the gate's keys can be read: %v", err)
			k = pass.Keys{}
		}
		s.keys = k
	}
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		send(w, r, map[string]any{"ok": true, "part": "workspace"})
	})
	m.HandleFunc("GET /api/session", s.session)
	m.HandleFunc("GET /api/inbox", s.inbox)
	m.HandleFunc("GET /api/items/{item_id}", s.item)
	m.HandleFunc("GET /api/trips", s.trips)
	m.HandleFunc("GET /api/trips/{agency_id}/{trip_id}", s.trip)
	m.HandleFunc("GET /api/activity", s.activity)
	m.HandleFunc("GET /api/decisions", s.decisions)
	m.HandleFunc("POST /api/changes", s.change)
	m.HandleFunc("POST /api/undo", s.undo)
	m.HandleFunc("POST /api/ask", s.ask)
	m.HandleFunc("POST /api/decisions/collect", s.collect)
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { fail(w, 404, "There is nothing at this address.") })
	m.Handle("/", files(web))
	if s.keys != nil {
		return s.guard(pass.Guard("workspace", s.keys, []string{"/healthz"}, m))
	}
	return s.guard(m)
}

// may gives the agencies the pass opens for one kind of thing. Without a gate, all.
func (s *server) may(r *http.Request, what string) desk.May {
	if s.keys == nil {
		return nil
	}
	p := pass.From(r.Context())
	return func(agencyID string) bool { return p.Can(what, agencyID) }
}

const look, work = "trips.look", "trips.work"

// guard keeps other web sites out. A page on the internet cannot send our
// headers, and a name that was pointed at this computer is not one of ours.
func (s *server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		host := r.Host
		if n, _, err := net.SplitHostPort(host); err == nil {
			host = n
		}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		if host != "localhost" && !(ip != nil && ip.IsLoopback()) && !slices.Contains(s.hosts, host) {
			fail(w, http.StatusMisdirectedRequest, "This server does not answer to that name.")
			return
		}
		if r.Method == http.MethodPost {
			if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
				fail(w, 403, "Changes have to come from the screen itself.")
				return
			}
			if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
				fail(w, http.StatusUnsupportedMediaType, "Send JSON.")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
		next.ServeHTTP(w, r)
	})
}

func fail(w http.ResponseWriter, code int, why string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": why})
}

func send(w http.ResponseWriter, r *http.Request, v any) {
	var b bytes.Buffer
	if err := json.NewEncoder(&b).Encode(v); err != nil {
		log.Print(err)
		fail(w, 500, "Something went wrong here.")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(b.Bytes())
}

// problem says what went wrong in words the screen can show.
func problem(w http.ResponseWriter, err error) {
	var no *desk.Refused
	switch {
	case errors.As(err, &no) && no.Conflict:
		fail(w, http.StatusConflict, no.Why)
	case errors.As(err, &no):
		fail(w, http.StatusBadRequest, no.Why)
	case errors.Is(err, records.ErrNotFound):
		fail(w, 404, "There is no such trip.")
	case errors.Is(err, desk.ErrNoItem):
		fail(w, 404, "There is no such item.")
	default:
		log.Print(err)
		fail(w, 500, "Something went wrong here, and nothing was changed.")
	}
}

func (s *server) me(w http.ResponseWriter, r *http.Request) (string, bool) {
	if p := pass.From(r.Context()); p != nil {
		return p.UserID, true // the desk still refuses changes by someone it does not know
	}
	id := r.Header.Get("X-User-Id")
	for _, u := range s.d.About().Users {
		if u.UserID == id {
			return id, true
		}
	}
	fail(w, 401, "Say who is asking with an X-User-Id header.")
	return "", false
}

func body(w http.ResponseWriter, r *http.Request, into any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		fail(w, 400, "That JSON cannot be read: "+err.Error())
		return false
	}
	if _, err := d.Token(); err != io.EOF {
		fail(w, 400, "Send one JSON object.")
		return false
	}
	return true
}

func number(w http.ResponseWriter, r *http.Request, name string, def, top int) (int, bool) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > top {
		fail(w, 400, name+" has to be a whole number from 0 to "+strconv.Itoa(top)+".")
		return 0, false
	}
	return n, true
}

func page(w http.ResponseWriter, r *http.Request, def int) (offset, limit int, ok bool) {
	if offset, ok = number(w, r, "offset", 0, 1<<31-1); ok {
		limit, ok = number(w, r, "limit", def, 500)
	}
	return
}

func (s *server) session(w http.ResponseWriter, r *http.Request) {
	a, may, you := s.d.About(), s.may(r, look), ""
	if p := pass.From(r.Context()); p != nil {
		you = p.UserID
	}
	if may != nil {
		a.Agencies = slices.DeleteFunc(slices.Clone(a.Agencies), func(x records.Agency) bool { return !may(x.AgencyID) })
	}
	send(w, r, map[string]any{"you": you, "as_of": a.AsOf, "made_up": a.MadeUp, "agencies": a.Agencies, "users": a.Users, "queues": records.Queues, "statuses": records.Statuses, "activity_kinds": desk.ActivityKinds, "hold_seconds": int(desk.Hold / time.Second)})
}

func (s *server) inbox(w http.ResponseWriter, r *http.Request) {
	me, ok := s.me(w, r)
	if !ok {
		return
	}
	offset, limit, ok := page(w, r, 100)
	if !ok {
		return
	}
	q := r.URL.Query()
	f := desk.Filter{May: s.may(r, look), Queue: q.Get("queue"), Kind: q.Get("kind"), AgencyID: q.Get("agency_id"), Payer: q.Get("payer"), Owner: q.Get("owner"), State: q.Get("state"), Q: q.Get("q"), Due: q.Get("due"), Sort: q.Get("sort")}
	if !slices.Contains([]string{"", "open", "parked", "waiting", "done", "all"}, f.State) {
		fail(w, 400, "state has to be open, parked, waiting, done or all.")
		return
	}
	if !slices.Contains([]string{"", "money", "oldest", "due"}, f.Sort) {
		fail(w, 400, "sort has to be money, oldest or due.")
		return
	}
	send(w, r, s.d.List(f, me, offset, limit, q.Get("at")))
}

func (s *server) item(w http.ResponseWriter, r *http.Request) {
	it, err := s.d.Item(r.PathValue("item_id"))
	if may := s.may(r, look); err == nil && may != nil && !may(it.AgencyID) {
		err = desk.ErrNoItem
	}
	if err != nil {
		problem(w, err)
		return
	}
	send(w, r, it)
}

func (s *server) trips(w http.ResponseWriter, r *http.Request) {
	offset, limit, ok := page(w, r, 50)
	if ok {
		q := r.URL.Query()
		send(w, r, s.d.Search(s.may(r, look), q.Get("q"), q.Get("agency_id"), q.Get("status"), offset, limit))
	}
}

func (s *server) trip(w http.ResponseWriter, r *http.Request) {
	if may := s.may(r, look); may != nil && !may(r.PathValue("agency_id")) {
		problem(w, records.ErrNotFound)
		return
	}
	t, err := s.d.Trip(r.PathValue("agency_id"), r.PathValue("trip_id"))
	if err != nil {
		problem(w, err)
		return
	}
	send(w, r, t)
}

func (s *server) activity(w http.ResponseWriter, r *http.Request) {
	offset, limit, ok := page(w, r, 50)
	if !ok {
		return
	}
	q := r.URL.Query()
	a, err := s.d.Activity(s.may(r, look), q.Get("kind"), q.Get("agency_id"), q.Get("q"), offset, limit)
	if err != nil {
		problem(w, err)
		return
	}
	send(w, r, a)
}

func (s *server) change(w http.ResponseWriter, r *http.Request) {
	me, ok := s.me(w, r)
	if !ok {
		return
	}
	var a desk.Ask
	if !body(w, r, &a) {
		return
	}
	a.May = s.may(r, work)
	res, err := s.d.Do(me, a)
	if err != nil {
		problem(w, err)
		return
	}
	send(w, r, res)
}

func (s *server) undo(w http.ResponseWriter, r *http.Request) {
	me, ok := s.me(w, r)
	if !ok {
		return
	}
	var a struct {
		RequestID string `json:"request_id"`
		ChangeID  string `json:"change_id"`
	}
	if !body(w, r, &a) {
		return
	}
	res, err := s.d.Undo(s.may(r, work), me, a.ChangeID, a.RequestID)
	if err != nil {
		problem(w, err)
		return
	}
	send(w, r, res)
}

func (s *server) ask(w http.ResponseWriter, r *http.Request) {
	me, ok := s.me(w, r)
	if !ok {
		return
	}
	var q desk.Question
	if !body(w, r, &q) {
		return
	}
	q.May = s.may(r, look)
	a, err := s.d.Ask(q, me)
	if err != nil {
		problem(w, err)
		return
	}
	send(w, r, a)
}

func (s *server) collect(w http.ResponseWriter, r *http.Request) {
	n, err := s.d.Collect()
	if err != nil {
		problem(w, err)
		return
	}
	send(w, r, map[string]int{"through": n})
}

func (s *server) decisions(w http.ResponseWriter, r *http.Request) {
	after, ok := number(w, r, "after", 0, 1<<31-1)
	if !ok {
		return
	}
	limit, ok := number(w, r, "limit", 100, 500)
	if ok {
		send(w, r, map[string]any{"decisions": s.d.Decisions(after, limit)})
	}
}

// files serves the screen, squeezed once at start.
func files(web fs.FS) http.Handler {
	type file struct {
		plain, small []byte
		kind, tag    string
	}
	all := map[string]file{}
	fs.WalkDir(web, ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := fs.ReadFile(web, p)
		if err != nil {
			return err
		}
		f := file{plain: b, kind: mime.TypeByExtension(path.Ext(p)), tag: `"` + tag(b) + `"`}
		if path.Ext(p) == ".woff2" {
			f.kind = "font/woff2"
		} else {
			var z bytes.Buffer
			g := gzip.NewWriter(&z)
			g.Write(b)
			g.Close()
			f.small = z.Bytes()
		}
		all["/"+p] = f
		return nil
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			fail(w, http.StatusMethodNotAllowed, "This address can only be read.")
			return
		}
		p := r.URL.Path
		if p == "/" {
			p = "/index.html"
		}
		f, ok := all[p]
		if !ok {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", f.kind)
		h.Set("ETag", f.tag)
		h.Set("Cache-Control", "no-cache")
		h.Set("Vary", "Accept-Encoding")
		if r.Header.Get("If-None-Match") == f.tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if f.small != nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			h.Set("Content-Encoding", "gzip")
			w.Write(f.small)
			return
		}
		w.Write(f.plain)
	})
}
