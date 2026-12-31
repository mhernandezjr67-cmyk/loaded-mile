// Package web shows the agencies and takes new ones, and talks JSON with the other parts.
package web

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"loadedmile/agencies/desk"
	"loadedmile/agencies/pass"
	"loadedmile/agencies/profile"
)

//go:embed templates/*.html static/*
var files embed.FS

// Part is this part's name at the gate.
const Part = "agencies"

type server struct {
	s     *desk.Service
	keys  pass.Keys
	demo  []*desk.Who
	pages map[string]*template.Template
}

type page struct {
	W     *desk.Who
	Title string
	Err   string
	Done  string
	D     any
	Demo  []*desk.Who
}

// Can says what the reader may do at an agency.
func (p page) Can(agency, what string) bool { return p.W.Can(agency, what) }

func day(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return "Not known"
	}
	return t.Format("Jan 2, 2006")
}

func words(m map[string]string) func(string) string {
	return func(k string) string {
		if w := m[k]; w != "" {
			return w
		}
		return k
	}
}

var kindWords = map[string]string{"medicare": "Medicare", "medicare_advantage": "Medicare Advantage", "medicare_supplement": "Medicare supplement", "texas_medicaid": "Texas Medicaid", "other_medicaid": "Another state's Medicaid, or a Medicaid plan", "commercial": "Health plan", "auto_no_fault": "Auto insurance", "liability": "Liability insurance", "workers_comp": "Workers' compensation", "va": "VA", "tricare": "TRICARE"}
var homeWords = map[string]string{"nearest_facility": "To the nearest place", "preferred_physician": "The patient's own doctor", "near_family": "To be near family", "specialized_care": "Special care", "rehabilitation": "Rehabilitation"}
var stateWords = map[string]string{"waiting": "Not written yet", "written": "Up to date", "away": "Not set up here", "trying": "Does not answer", "broken": "Needs a person"}
var zones = []string{"America/Chicago", "America/Denver", "America/New_York", "America/Phoenix", "America/Los_Angeles", "America/Anchorage", "Pacific/Honolulu"}

// New builds the handler. With keys, only requests with a pass from the sign-in in front get in.
// demo, only for a computer of one's own, lists made-up people to pick from instead. key is for
// other programs; without 24 letters or more their addresses stay shut.
func New(s *desk.Service, keys pass.Keys, demo []*desk.Who, key string) http.Handler {
	w := &server{s: s, keys: keys, demo: demo, pages: map[string]*template.Template{}}
	list := func(l []string) func() []string { return func() []string { return l } }
	funcs := template.FuncMap{
		"day": day, "kind": words(kindWords), "home": words(homeWords), "pstate": words(stateWords), "code": words(profile.CodeWords), "at": where,
		"kinds": list(profile.PayerKinds), "homes": list(profile.HomeReasons), "codes": list(profile.Codes), "zones": list(zones),
		"many": func(n int, one, more string) string {
			if n == 1 {
				return "1 " + one
			}
			return strconv.Itoa(n) + " " + more
		},
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
		"count": func(s string) []int { n, _ := strconv.Atoi(s); return make([]int, max(0, min(n, 100))) },
	}
	for _, name := range []string{"people", "list", "form", "agency", "problem"} {
		w.pages[name] = template.Must(template.New("layout.html").Funcs(funcs).ParseFS(files, "templates/layout.html", "templates/"+name+".html"))
	}
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", w.list)
	m.HandleFunc("POST /person", w.pickPerson)
	for path, f := range map[string]func(*visit) error{
		"GET /new": w.blank, "POST /new": w.save, "GET /a/{agency}": w.agency, "GET /a/{agency}/edit": w.edit, "POST /a/{agency}/edit": w.save, "POST /a/{agency}/decide": w.decide,
		"POST /a/{agency}/steps/{step}": w.step, "GET /a/{agency}/steps/{step}/file": w.stepFile, "POST /a/{agency}/parts/{part}": w.again, "POST /a/{agency}/start": w.start,
	} {
		m.HandleFunc(path, w.person(f))
	}
	outer := http.NewServeMux()
	outer.HandleFunc("GET /static/site.css", func(r http.ResponseWriter, _ *http.Request) {
		b, _ := files.ReadFile("static/site.css")
		r.Header().Set("Content-Type", "text/css; charset=utf-8")
		r.Write(b) //nolint:errcheck // the reader has gone away
	})
	w.api(outer, key)
	if keys != nil {
		outer.Handle("/", pass.Guard(Part, keys, nil, m))
	} else {
		outer.Handle("/", m)
	}
	return headers(http.NewCrossOriginProtection().Handler(outer))
}

// where turns the place of a value in a profile into words.
func where(path string) string {
	for _, x := range [][2]string{{"_", " "}, {".", ", "}, {" bps", ""}, {" cents", ""}} {
		path = strings.ReplaceAll(path, x[0], x[1])
	}
	if path != "" {
		path = strings.ToUpper(path[:1]) + path[1:]
	}
	return path
}

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if !keepable(url.Values{"": {r.URL.Path}}) || !keepable(r.URL.Query()) {
			http.Error(w, "That address has characters in it that nobody types.", 400)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// keepable says whether text can be kept: the database takes no zero bytes and no broken letters.
func keepable(v url.Values) bool {
	for k, l := range v {
		if t := k + strings.Join(l, ""); !utf8.ValidString(t) || strings.Contains(t, "\x00") {
			return false
		}
	}
	return true
}

// from turns what the sign-in lets a person do into what this part knows.
func from(p *pass.Pass) *desk.Who {
	if p == nil {
		return nil
	}
	who := &desk.Who{ID: p.UserID, Name: p.Name, May: map[string][]string{}}
	for agency, may := range p.May {
		if slices.Contains(may, "bills.look") {
			who.May[agency] = append(who.May[agency], desk.Look)
			if slices.Contains(may, "people.manage") {
				who.May[agency] = append(who.May[agency], desk.Work)
				if agency == "*" {
					who.May[agency] = append(who.May[agency], desk.Approve)
				}
			}
		}
	}
	return who
}

const demoCookie = "lm_agencies_demo"

func (w *server) who(q *http.Request) *desk.Who {
	if w.keys != nil {
		return from(pass.From(q.Context()))
	}
	if c, err := q.Cookie(demoCookie); err == nil {
		for _, d := range w.demo {
			if d.ID == c.Value {
				return d
			}
		}
	}
	return nil
}

func (w *server) pickPerson(r http.ResponseWriter, q *http.Request) {
	if w.keys != nil || len(w.demo) == 0 {
		http.NotFound(r, q)
		return
	}
	http.SetCookie(r, &http.Cookie{Name: demoCookie, Value: q.PostFormValue("id"), Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(r, q, "/", http.StatusSeeOther)
}

func (w *server) show(r http.ResponseWriter, status int, name string, p page) {
	var b bytes.Buffer
	if err := w.pages[name].Execute(&b, p); err != nil {
		slog.Error("page", "name", name, "error", err)
		http.Error(r, "This page could not be made. Nothing was changed.", 500)
		return
	}
	r.Header().Set("Content-Type", "text/html; charset=utf-8")
	r.WriteHeader(status)
	r.Write(b.Bytes()) //nolint:errcheck // the reader has gone away
}

func (w *server) fail(r http.ResponseWriter, q *http.Request, who *desk.Who, err error) {
	var pr *desk.Problem
	if !errors.As(err, &pr) {
		if q.Context().Err() == nil {
			slog.Error("request", "path", q.URL.Path, "error", err)
		}
		pr = &desk.Problem{Status: 503, Text: "The system did not answer. Nothing was changed. Try again in a minute."}
	}
	w.show(r, pr.Status, "problem", page{W: who, Title: "That did not work", Err: pr.Text, Demo: w.demo})
}

// visit is one person opening one page.
type visit struct {
	r http.ResponseWriter
	q *http.Request
	w *desk.Who
}

func (x *visit) id() string           { return x.q.PathValue("agency") }
func (x *visit) form(k string) string { return strings.TrimSpace(x.q.PostForm.Get(k)) }

func (w *server) person(f func(*visit) error) http.HandlerFunc {
	return func(r http.ResponseWriter, q *http.Request) {
		who := w.who(q)
		if who == nil {
			http.Redirect(r, q, "/", http.StatusSeeOther)
			return
		}
		if q.Method == http.MethodPost {
			q.Body = http.MaxBytesReader(r, q.Body, 4<<20)
			if err := q.ParseForm(); err != nil || !keepable(q.PostForm) {
				w.fail(r, q, who, wrong("That form could not be read, or it has characters in it that cannot be saved."))
				return
			}
		}
		if err := f(&visit{r, q, who}); err != nil {
			w.fail(r, q, who, err)
		}
	}
}

func wrong(text string) error { return &desk.Problem{Status: 400, Code: "bad_form", Text: text} }

var doneWords = map[string]string{"saved": "Saved. Somebody else has to approve it.", "approved": "Approved. The other parts get it within a minute.", "dropped": "Dropped.", "ticked": "Saved.", "again": "It will be written again within a minute.", "started": "Billing has started."}

func (w *server) put(x *visit, name, title string, d any) error {
	w.show(x.r, 200, name, page{W: x.w, Title: title, D: d, Demo: w.demo, Done: doneWords[x.q.URL.Query().Get("done")]})
	return nil
}

func (x *visit) back(agency, done string) error {
	http.Redirect(x.r, x.q, "/a/"+url.PathEscape(agency)+"?done="+done, http.StatusSeeOther)
	return nil
}

func (w *server) list(r http.ResponseWriter, q *http.Request) {
	who := w.who(q)
	if who == nil {
		if len(w.demo) > 0 {
			w.show(r, 200, "people", page{Title: "Who are you?", Demo: w.demo})
			return
		}
		w.show(r, 403, "problem", page{Title: "Sign in first", Err: "Open this from the Loaded Mile start page, where you sign in."})
		return
	}
	l, err := w.s.List(q.Context(), who)
	if err != nil {
		w.fail(r, q, who, err)
		return
	}
	w.show(r, 200, "list", page{W: who, Title: "Agencies", D: l, Demo: w.demo})
}

type formPage struct {
	F        url.Values
	Base     int
	New      bool
	ID       string
	Findings []profile.Finding
}

func (w *server) blank(x *visit) error {
	if !x.w.Can("*", desk.Work) {
		return desk.ErrNotAllowed
	}
	return w.put(x, "form", "A new agency", formPage{F: toForm(profile.Blank()), New: true})
}

func (w *server) edit(x *visit) error {
	v, err := w.s.One(x.q.Context(), x.w, x.id())
	if err != nil {
		return err
	}
	if !x.w.Can(x.id(), desk.Work) {
		return desk.ErrNotAllowed
	}
	return w.put(x, "form", "Change "+v.Name, formPage{F: toForm(v.Profile()), Base: v.Newest, ID: x.id(), Findings: v.Findings})
}

// save keeps what was typed. When something cannot be read or somebody else was faster, the page comes back as it was typed.
func (w *server) save(x *visit) error {
	f, id := x.q.PostForm, x.id()
	if !x.w.Can(map[bool]string{true: "*", false: id}[id == ""], desk.Look) {
		return desk.ErrNotFound
	}
	p, faults := fromForm(f)
	if id != "" {
		p.AgencyID = id
	}
	base, _ := strconv.Atoi(f.Get("base"))
	if id == "" {
		base = 0
	} else if base < 1 {
		return wrong("Open the page again. Its version is missing.")
	}
	again := func(status int, text string) error {
		title := "A new agency"
		if id != "" {
			title = "Change " + p.Name
		}
		w.show(x.r, status, "form", page{W: x.w, Title: title, Err: text, Demo: w.demo, D: formPage{F: f, Base: base, New: id == "", ID: id, Findings: append(faults, p.Check(w.s.Today())...)}})
		return nil
	}
	if f.Get("do") == "add" {
		n, _ := strconv.Atoi(f.Get("payers"))
		f.Set("payers", strconv.Itoa(max(0, min(n, 99))+1))
		return again(200, "")
	}
	if len(faults) > 0 {
		return again(400, "Nothing was saved. "+faults[0].Text)
	}
	if _, err := w.s.Save(x.q.Context(), x.w, p, base, f.Get("why")); err != nil {
		var pr *desk.Problem
		if errors.As(err, &pr) && pr.Status != 403 && pr.Status != 404 {
			return again(pr.Status, "Nothing was saved. "+pr.Text)
		}
		return err
	}
	return x.back(p.AgencyID, "saved")
}

func (w *server) agency(x *visit) error {
	v, err := w.s.One(x.q.Context(), x.w, x.id())
	if err != nil {
		return err
	}
	return w.put(x, "agency", v.Name, v)
}

func (w *server) decide(x *visit) error {
	n, err := strconv.Atoi(x.form("version"))
	do := x.form("do")
	if err != nil || do != "approve" && do != "drop" {
		return wrong("Approve it or drop it.")
	}
	if err := w.s.Decide(x.q.Context(), x.w, x.id(), n, do == "approve"); err != nil {
		return err
	}
	return x.back(x.id(), map[bool]string{true: "approved", false: "dropped"}[do == "approve"])
}

func (w *server) step(x *visit) error {
	if err := w.s.Mark(x.q.Context(), x.w, x.id(), x.q.PathValue("step"), x.form("do") != "undo", x.form("note")); err != nil {
		return err
	}
	return x.back(x.id(), "ticked")
}

func (w *server) stepFile(x *visit) error {
	v, err := w.s.One(x.q.Context(), x.w, x.id())
	if err != nil {
		return err
	}
	for _, s := range v.Steps {
		if s.ID == x.q.PathValue("step") && s.File != "" {
			x.r.Header().Set("Content-Type", "application/json")
			x.r.Header().Set("Content-Disposition", `attachment; filename="`+v.ID+`.json"`)
			_, err := io.WriteString(x.r, s.File)
			return err
		}
	}
	return desk.ErrNotFound
}

func (w *server) again(x *visit) error {
	if err := w.s.Again(x.q.Context(), x.w, x.id(), x.q.PathValue("part")); err != nil {
		return err
	}
	return x.back(x.id(), "again")
}

func (w *server) start(x *visit) error {
	if err := w.s.Start(x.q.Context(), x.w, x.id()); err != nil {
		return err
	}
	return x.back(x.id(), "started")
}

// ---- JSON for the other parts ----

func answer(r http.ResponseWriter, status int, v any) {
	r.Header().Set("Content-Type", "application/json")
	r.WriteHeader(status)
	json.NewEncoder(r).Encode(v) //nolint:errcheck // the reader has gone away
}

func (w *server) api(m *http.ServeMux, key string) {
	m.HandleFunc("GET /healthz", func(r http.ResponseWriter, q *http.Request) {
		var n int
		if err := w.s.DB.QueryRow(q.Context(), "SELECT count(*) FROM agencies").Scan(&n); err != nil {
			answer(r, 503, map[string]any{"ok": false})
			return
		}
		answer(r, 200, map[string]any{"ok": true, "part": Part, "mode": "test"})
	})
	// The program works for the whole office, so one key is enough.
	robot := &desk.Who{ID: "program", Name: "Another program", May: map[string][]string{"*": {desk.Look, desk.Work}}}
	keyed := func(f func(q *http.Request) (any, error)) http.HandlerFunc {
		want := sha256.Sum256([]byte(key))
		return func(r http.ResponseWriter, q *http.Request) {
			t, _ := strings.CutPrefix(q.Header.Get("Authorization"), "Bearer ")
			got := sha256.Sum256([]byte(t))
			var out any
			err := error(&desk.Problem{Status: 401, Code: "bad_key", Text: "This key does not open anything."})
			if len(key) >= 24 && subtle.ConstantTimeCompare(want[:], got[:]) == 1 {
				q.Body = http.MaxBytesReader(r, q.Body, 4<<20)
				out, err = f(q)
			}
			var pr *desk.Problem
			switch {
			case err == nil:
				answer(r, 200, out)
			case errors.As(err, &pr):
				answer(r, pr.Status, map[string]string{"code": pr.Code, "message": pr.Text})
			default:
				if q.Context().Err() == nil {
					slog.Error("request", "path", q.URL.Path, "error", err)
				}
				answer(r, 503, map[string]string{"code": "try_again", "message": "Nothing was changed. Send it again."})
			}
		}
	}
	read := func(q *http.Request, to any) error {
		d := json.NewDecoder(q.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(to); err != nil {
			return &desk.Problem{Status: 400, Code: "bad_json", Text: "This is not JSON we can read: " + err.Error()}
		}
		return nil
	}
	m.HandleFunc("GET /v1/agencies", keyed(func(q *http.Request) (any, error) {
		l, err := w.s.List(q.Context(), robot)
		out := []map[string]any{}
		for _, a := range l {
			out = append(out, map[string]any{"agency_id": a.ID, "name": a.Name, "version": a.Version, "started_on": a.Started})
		}
		return map[string]any{"agencies": out}, err
	}))
	m.HandleFunc("GET /v1/agencies/{id}", keyed(func(q *http.Request) (any, error) {
		v, err := w.s.One(q.Context(), robot, q.PathValue("id"))
		if err != nil {
			return nil, err
		}
		if v.Approved == nil {
			return nil, desk.ErrNotFound
		}
		return map[string]any{"version": v.Approved.Version, "profile": v.Approved.Body, "started_on": v.Started, "missing": append([]string{}, v.Missing...)}, nil
	}))
	// A program may write a draft, such as a sales form or an import. Only a person approves it.
	m.HandleFunc("POST /v1/drafts", keyed(func(q *http.Request) (any, error) {
		in := struct {
			Profile *profile.Profile `json:"profile"`
			Base    int              `json:"base_version"`
			Why     string           `json:"why"`
		}{}
		if err := read(q, &in); err != nil {
			return nil, err
		}
		if in.Profile == nil {
			return nil, &desk.Problem{Status: 400, Code: "bad_json", Text: "The profile is missing."}
		}
		n, err := w.s.Save(q.Context(), robot, in.Profile, in.Base, in.Why)
		return map[string]any{"version": n, "findings": in.Profile.Check(w.s.Today())}, err
	}))
	m.HandleFunc("POST /v1/check", keyed(func(q *http.Request) (any, error) {
		p := &profile.Profile{}
		if err := read(q, p); err != nil {
			return nil, err
		}
		l := p.Check(w.s.Today())
		return map[string]any{"can_be_approved": !profile.Stops(l), "findings": l}, nil
	}))
	m.HandleFunc("GET /v1/events", keyed(func(q *http.Request) (any, error) {
		n, err := strconv.Atoi(q.URL.Query().Get("limit"))
		if err != nil || n < 1 || n > 1000 {
			n = 100
		}
		l, err := w.s.Events(q.Context(), n)
		return map[string]any{"events": l}, err
	}))
	m.HandleFunc("POST /v1/events/{id}/ack", keyed(func(q *http.Request) (any, error) {
		return map[string]bool{"done": true}, w.s.Ack(q.Context(), q.PathValue("id"))
	}))
}
