// Package web is the door of deployments: the office's page, the crews' page for the phone, and the
// JSON behind both.
package web

import (
	"cmp"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"loadedmile/deployments/papers"
	"loadedmile/deployments/pass"
	"loadedmile/deployments/rules"
	"loadedmile/deployments/store"
)

//go:embed index.html log.html sw.js
var files embed.FS

// opened is a page with the sum of its script, the only one the browser may run.
type opened struct {
	body   []byte
	script string
}

func open(name string) opened {
	b, err := files.ReadFile(name)
	if err != nil {
		panic(err)
	}
	s := string(b)
	a := strings.Index(s, "<script>") + len("<script>")
	h := sha256.Sum256([]byte(s[a:strings.LastIndex(s, "</script>")]))
	return opened{b, base64.StdEncoding.EncodeToString(h[:])}
}

var office, phone = open("index.html"), open("log.html")

// manage sees what people are paid, so nobody but the agency's managers and the owner has it.
const manage = "people.manage"

// Server is everything the door needs.
type Server struct {
	Store    *store.Store
	Keys     *pass.File // the sign-in's public keys, or nil when this runs alone on one computer
	Programs string     // the key of other programs while the sign-in is on; empty lets none in
}

// Mission is what the office sees of one.
type Mission struct {
	*store.Whole
	View  *rules.View              `json:"view"`
	Days  map[string][]rules.Today `json:"days"`
	Files map[string]string        `json:"files"` // names
	Rests map[string]string        `json:"rests"` // until when somebody has to rest after an earlier mission
}

func (s *Server) mission(ctx context.Context, w *store.Whole, agency string) (*Mission, error) {
	now := s.Store.Now()
	m := &Mission{Whole: w, View: w.Look(w.Packets, now), Days: map[string][]rules.Today{}, Rests: map[string]string{}}
	ids := []string{w.Settings.PolicyFile, w.Mission.SMAFile, w.Mission.Tasking}
	for i := range w.Mission.People {
		p := &w.Mission.People[i]
		m.Days[p.ID] = w.Days(p, now)
	}
	for _, r := range w.Receipts {
		ids = append(ids, r.File, r.Agreement)
	}
	for _, r := range w.Backfill {
		ids = append(ids, r.File)
	}
	for _, r := range w.Stubs {
		ids = append(ids, r.File)
	}
	for i := range w.Packets { // the office reads the lines in the packet itself
		w.Packets[i].Lines = nil
	}
	others, err := s.Store.Missions(ctx, agency)
	if err != nil {
		return nil, err
	}
	for _, p := range w.Mission.People {
		for _, o := range others {
			for _, q := range o.Mission.People {
				if o.ID != w.ID && q.ID == p.ID && q.From < p.From {
					if t, ok := rules.Rest(&q); ok && p.From < t {
						m.Rests[p.ID] = t
					}
				}
			}
		}
	}
	m.Files, err = s.Store.Names(ctx, agency, ids)
	return m, err
}

// Handler gives every address.
func (s *Server) Handler() http.Handler {
	in := http.NewServeMux()
	show := func(at string, p opened) {
		in.HandleFunc("GET "+at, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self' 'sha256-"+p.script+"'; worker-src 'self'; style-src 'unsafe-inline'; connect-src 'self'; img-src data: blob:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'")
			w.Write(p.body) //nolint:errcheck // the caller has gone
		})
	}
	show("/{$}", office)
	show("/log", phone)
	in.HandleFunc("GET /sw.js", func(w http.ResponseWriter, _ *http.Request) {
		b, _ := files.ReadFile("sw.js")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(b) //nolint:errcheck // the caller has gone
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
			mine, _ := pass.From(r.Context()).Agencies(manage)
			for _, a := range mine {
				if !slices.Contains(names, a) {
					names = append(names, a)
				}
			}
			slices.Sort(names)
		}
		out := []map[string]string{}
		for _, a := range names {
			if s.may(r, manage, a) {
				out = append(out, map[string]string{"agency_id": a})
			}
		}
		answer(w, 200, map[string]any{"name": s.name(r), "agencies": out, "any_agency": s.may(r, manage, "*"), "units": rules.UnitWords, "roles": rules.RoleWords, "kinds": rules.KindWords, "tabs": rules.Tabs, "tab_words": rules.TabWords, "guide": rules.Guide})
	})
	agency := func(pattern string, do func(w http.ResponseWriter, r *http.Request, agency string) (any, error)) {
		in.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			a := r.PathValue("agency_id")
			if !s.may(r, manage, a) {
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
	const one = at + "/missions/{mission_id}"
	again := func(r *http.Request, a string) (any, error) {
		w, err := s.Store.Mission(r.Context(), a, r.PathValue("mission_id"))
		if err != nil {
			return nil, err
		}
		return s.mission(r.Context(), w, a)
	}
	agency("GET "+at, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		set, err := s.Store.Settings(r.Context(), a)
		if err != nil {
			return nil, err
		}
		l, err := s.Store.Missions(r.Context(), a)
		if err != nil {
			return nil, err
		}
		out, waits := []map[string]any{}, 0
		soon := (&rules.Book{Settings: *set}).Now(s.Store.Now().AddDate(0, 0, 7))[:10]
		for _, w := range l {
			v := w.Look(w.Packets, s.Store.Now())
			for _, t := range v.Todo {
				if t.By != "" && t.By <= soon {
					waits++
				}
			}
			var next any
			if len(v.Todo) > 0 {
				next = v.Todo[0]
			}
			out = append(out, map[string]any{"mission_id": w.ID, "name": w.Mission.Name, "sma": w.Mission.SMA, "place": w.Mission.Place, "stage": v.Stage, "people": len(w.Mission.People), "units": len(w.Mission.Units), "called_on": v.Called, "home_on": v.Home, "packet_due": v.Due,
				"ready_cents": v.Ready, "waiting_cents": v.Waiting, "asked_cents": v.Asked, "approved_cents": v.Agreed, "paid_cents": v.Paid, "todo": len(v.Todo), "next": next})
		}
		names, err := s.Store.Names(r.Context(), a, []string{set.PolicyFile})
		return map[string]any{"settings": set, "missions": out, "waits": waits, "files": names, "today": (&rules.Book{Settings: *set}).Now(s.Store.Now())[:10]}, err
	})
	agency("PUT "+at+"/settings", func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x rules.Settings
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		if err := s.Store.SaveSettings(r.Context(), a, &x, s.name(r)); err != nil {
			return nil, err
		}
		return x, nil
	})
	agency("POST "+at+"/missions", func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x rules.Mission
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		id, err := s.Store.SaveMission(r.Context(), a, "", 0, &x, s.name(r))
		return map[string]any{"mission_id": id}, err
	})
	agency("GET "+one, func(_ http.ResponseWriter, r *http.Request, a string) (any, error) { return again(r, a) })
	agency("PUT "+one, func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			Version int           `json:"version"`
			Mission rules.Mission `json:"mission"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		if _, err := s.Store.SaveMission(r.Context(), a, r.PathValue("mission_id"), x.Version, &x.Mission, s.name(r)); err != nil {
			return nil, err
		}
		return again(r, a)
	})
	agency("GET "+one+"/log", func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
		l, err := s.Store.Log(r.Context(), a, r.PathValue("mission_id"))
		return map[string]any{"log": l}, err
	})
	agency("POST "+one+"/days/{person_id}", func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			Did []rules.Did `json:"did"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		for _, d := range x.Did {
			if d.Do == "sign" && s.Keys != nil && pass.From(r.Context()).UserID != r.PathValue("person_id") {
				return nil, store.Problem{Status: 403, Code: "own_name", Text: "Only the person can sign their own day."}
			}
		}
		if _, err := s.Store.Did(r.Context(), a, r.PathValue("mission_id"), r.PathValue("person_id"), x.Did, s.name(r)); err != nil {
			return nil, err
		}
		return again(r, a)
	})
	agency("GET "+one+"/days/{person_id}/{day}", func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		m, err := s.Store.Mission(r.Context(), a, r.PathValue("mission_id"))
		if err != nil {
			return nil, err
		}
		for i, p := range m.Mission.People {
			if p.ID != r.PathValue("person_id") {
				continue
			}
			for _, t := range m.Days(&m.Mission.People[i], s.Store.Now()) {
				if t.Day == r.PathValue("day") {
					give(w, "ICS-214-"+t.Day+".pdf", "application/pdf", papers.Form214(&m.Book, &p, &t))
					return nil, nil
				}
			}
		}
		return nil, store.Problem{Status: 404, Code: "no_day", Text: "There is no such day."}
	})
	for kind, made := range map[string]func() store.Item{
		"receipt": func() store.Item { return &rules.Receipt{} }, "drive": func() store.Item { return &rules.Drive{} }, "home": func() store.Item { return &rules.Home{} },
		"backfill": func() store.Item { return &rules.Backfill{} }, "stub": func() store.Item { return &rules.Stub{} },
	} {
		put := func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
			x := made()
			if err := read(w, r, x); err != nil {
				return nil, err
			}
			if v, ok := x.(*rules.Receipt); ok {
				v.By = cmp.Or(v.By, s.name(r))
			}
			if _, err := s.Store.Put(r.Context(), a, r.PathValue("mission_id"), kind, r.PathValue("item_id"), x, s.name(r)); err != nil {
				return nil, err
			}
			return again(r, a)
		}
		agency("POST "+one+"/"+kind+"s", put)
		agency("PUT "+one+"/"+kind+"s/{item_id...}", put)
		agency("DELETE "+one+"/"+kind+"s/{item_id...}", func(_ http.ResponseWriter, r *http.Request, a string) (any, error) {
			if err := s.Store.Drop(r.Context(), a, r.PathValue("mission_id"), kind, r.PathValue("item_id"), s.name(r)); err != nil {
				return nil, err
			}
			return again(r, a)
		})
	}
	agency("POST "+at+"/files", func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x upload
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		id, err := s.Store.Upload(r.Context(), a, x.Name, x.Body, s.name(r))
		return map[string]any{"file_id": id}, err
	})
	agency("GET "+at+"/files/{file_id}", func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		f, err := s.Store.File(r.Context(), a, r.PathValue("file_id"))
		if err != nil {
			return nil, err
		}
		give(w, f.Name, f.Type, f.Body)
		return nil, nil
	})
	agency("GET "+one+"/draft", func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		m, err := s.Store.Mission(r.Context(), a, r.PathValue("mission_id"))
		if err != nil {
			return nil, err
		}
		q := r.URL.Query()
		but, _ := strconv.Atoi(q.Get("again")) // the packet that is being corrected
		z, _, _, err := s.Store.Draft(r.Context(), m, a, q.Get("from"), q.Get("until"), q.Get("kind"), but)
		if err != nil {
			return nil, err
		}
		give(w, zipName(m, q.Get("from"), q.Get("until"), "DRAFT"), "application/zip", z)
		return nil, nil
	})
	agency("POST "+one+"/packets", func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x struct {
			From   string `json:"from"`
			Until  string `json:"until"`
			Kind   string `json:"kind"`
			SentOn string `json:"sent_on"`
			Cents  int64  `json:"cents"`
		}
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		if _, err := s.Store.Send(r.Context(), a, r.PathValue("mission_id"), x.From, x.Until, x.Kind, x.SentOn, x.Cents, s.name(r)); err != nil {
			return nil, err
		}
		return again(r, a)
	})
	number := func(r *http.Request) int { n, _ := strconv.Atoi(r.PathValue("number")); return n }
	agency("POST "+one+"/packets/{number}/news", func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		var x rules.News
		if err := read(w, r, &x); err != nil {
			return nil, err
		}
		if _, err := s.Store.News(r.Context(), a, r.PathValue("mission_id"), number(r), x, s.name(r)); err != nil {
			return nil, err
		}
		return again(r, a)
	})
	agency("GET "+one+"/packets/{number}/file", func(w http.ResponseWriter, r *http.Request, a string) (any, error) {
		m, err := s.Store.Mission(r.Context(), a, r.PathValue("mission_id"))
		if err != nil {
			return nil, err
		}
		z, err := s.Store.Sent(r.Context(), a, m.ID, number(r))
		if err != nil {
			return nil, err
		}
		p := m.Packets[number(r)-1]
		give(w, zipName(m, p.From, p.Until, strconv.Itoa(p.Number)), "application/zip", z)
		return nil, nil
	})
	s.mine(in)
	return s.guard(in)
}

type upload struct {
	Name string `json:"name"`
	Body []byte `json:"body"` // base64
}

var plain = regexp.MustCompile(`[^A-Za-z0-9]+`)

// zipName is what the guide wants in the subject: incident, organization, days.
func zipName(m *store.Whole, from, until, last string) string {
	return strings.Join([]string{strings.Trim(plain.ReplaceAllString(m.Mission.Name, "-"), "-"), strings.Trim(plain.ReplaceAllString(m.Settings.Name, "-"), "-"), from, until, last}, "_") + ".zip"
}

func give(w http.ResponseWriter, name, kind string, body []byte) {
	h := w.Header()
	h.Set("Content-Type", kind)
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.Write(body) //nolint:errcheck // the caller has gone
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
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 24<<20))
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

// said turns an error into its status and words for a person. 500 is ours to look into.
func said(err error) (int, string) {
	var p store.Problem
	var c rules.Refused
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &p):
		return p.Status, p.Text
	case errors.As(err, &c):
		t := strings.TrimSuffix(string(c), ".")
		return 400, strings.ToUpper(t[:1]) + t[1:] + "."
	case errors.As(err, &pg) && strings.HasPrefix(pg.Code, "22"): // text or numbers no database can keep
		return 400, "The request has a value that can not be kept, such as a zero byte or broken letters."
	}
	return 500, "Something went wrong here. It was written in the log."
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	status, text := said(err)
	code := map[int]string{400: "refused", 500: "server"}[status]
	var p store.Problem
	if errors.As(err, &p) {
		code = p.Code
	}
	if status == 500 {
		slog.Error("a request failed", "path", r.URL.Path, "error", err)
	}
	answer(w, status, map[string]any{"code": code, "error": text})
}
