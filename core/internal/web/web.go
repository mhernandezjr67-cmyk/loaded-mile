// Package web serves the browser work queues and the JSON interface.
package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/core/internal/flow"
	"loadedmile/core/internal/pass"
	"loadedmile/core/internal/qr"
)

//go:embed templates/*.html static/*
var files embed.FS

type server struct {
	s      *flow.Service
	secure bool
	pages  map[string]*template.Template
	gate   *pass.File // when set, only people the access folder signed in get to the pages
}

var kindNames = [][2]string{{flow.Medicare, "Medicare"}, {flow.Advantage, "Medicare Advantage"}, {flow.Supplement, "Medicare supplement"},
	{flow.TexasMedicaid, "Texas Medicaid"}, {flow.OtherMedicaid, "Another state's Medicaid"}, {flow.Commercial, "Commercial or employer plan"},
	{flow.Auto, "Auto insurance"}, {flow.Liability, "Liability"}, {flow.WorkersComp, "Workers' compensation"}, {flow.VA, "Veterans Affairs"}}

var placeNames = [][2]string{{"residence", "Home"}, {"scene", "Scene"}, {"hospital", "Hospital"}, {"skilled_nursing", "Skilled nursing facility"},
	{"custodial_facility", "Assisted living or custodial"}, {"dialysis_center", "Dialysis center"}, {"hospital_dialysis", "Hospital dialysis"},
	{"physician_office", "Doctor's office"}, {"diagnostic_site", "Diagnostic or treatment site"}, {"transfer_point", "Transfer point"}}

var levels = [][2]string{{"A0429", "Basic, emergency"}, {"A0428", "Basic, not an emergency"}, {"A0427", "Advanced, emergency"}, {"A0426", "Advanced, not an emergency"},
	{"A0433", "Advanced, level 2"}, {"A0434", "Specialty care"}}

// StageNames are the words people see.
var StageNames = map[string]string{flow.Received: "Received", flow.QA: "QA", flow.Authorization: "Authorization", flow.InsuranceReview: "Insurance review",
	flow.Coding: "Coding", flow.Filing: "Filing", flow.Transmission: "Transmission", flow.AwaitingPayment: "Awaiting payment", flow.Appeal: "Appeal",
	flow.Invoicing: "Invoicing", flow.Finished: "Finished"}

// New builds the handler for everything.
func New(s *flow.Service) http.Handler {
	w := &server{s: s, pages: map[string]*template.Template{}, gate: pass.FromEnv("core")}
	pick := func(pairs [][2]string) func() [][2]string { return func() [][2]string { return pairs } }
	funcs := template.FuncMap{
		"money": flow.Dollars, "stage": func(s string) string { return StageNames[s] }, "title": func(r string) string { return flow.Reasons[r].Title },
		"actions": func(r string) []string { return flow.Reasons[r].Actions }, "words": func(s string) string { return strings.NewReplacer("_", " ", ".", " ").Replace(s) },
		"day": func(v any) string {
			switch d := v.(type) {
			case time.Time:
				return d.Format(time.DateOnly)
			case *time.Time:
				if d != nil {
					return d.Format(time.DateOnly)
				}
			}
			return ""
		},
		"stamp": func(t time.Time) string { return t.Format("2006-01-02 15:04") },
		"kinds": pick(kindNames), "places": pick(placeNames), "levels": pick(levels), "stages": func() []string { return flow.Stages },
		"truth": func(b *bool) string {
			if b == nil {
				return "not charted"
			}
			return map[bool]string{true: "yes", false: "no"}[*b]
		},
		"codes": func() [][2]string {
			var out [][2]string
			for _, c := range flow.Codes {
				out = append(out, [2]string{c, flow.CodeName(c)})
			}
			return out
		},
		"plain": func(cents int64) string { // for a box where a price is typed
			if cents == 0 {
				return ""
			}
			return strings.TrimPrefix(flow.Dollars(cents), "$")
		},
		"shared": flow.Shared,
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
		"otp": otp,
		"scan": func(email, secret string) template.HTML {
			pic, err := qr.SVG(string(otp(email, secret)), "Square code for your authenticator app")
			if err != nil { // a very long email address; the key can be typed
				return ""
			}
			return pic
		},
		"spaced": func(s string) string { // easier to type
			var b strings.Builder
			for i, r := range s {
				if i > 0 && i%4 == 0 {
					b.WriteByte(' ')
				}
				b.WriteRune(r)
			}
			return b.String()
		},
		"plankinds": func() [][2]string {
			return slices.DeleteFunc(slices.Clone(kindNames), func(k [2]string) bool { return !slices.Contains(flow.PlanKinds, k[0]) })
		},
		"num": func(n *int) string {
			if n == nil {
				return ""
			}
			return strconv.Itoa(*n)
		},
		"yesno": func(b *bool) string {
			if b == nil {
				return ""
			}
			return map[bool]string{true: "yes", false: "no"}[*b]
		},
		"lines": func(l []string) string { return strings.Join(l, "\n") },
		"short": func(s string) string { s, _, _ = strings.Cut(s, ":"); return s },
		"zones": pick(zoneNames), "roles": pick(roleNames),
		"detail": func(s string) string { return readable(s) },
		"saying": func(s string) string { // a note's own words
			var m struct{ Words string }
			if json.Unmarshal([]byte(s), &m) != nil {
				return ""
			}
			return m.Words
		},
	}
	for _, name := range []string{"signin", "board", "queue", "trip", "find", "audit", "settings", "agency", "join", "message"} {
		w.pages[name] = template.Must(template.New("layout.html").Funcs(funcs).ParseFS(files, "templates/layout.html", "templates/"+name+".html"))
	}
	m := http.NewServeMux()
	m.HandleFunc("GET /static/{file}", func(rw http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(rw, r, files, "static/"+r.PathValue("file"))
	})
	if w.gate == nil { // behind the gate there is one sign-in, and it is not here
		m.HandleFunc("GET /signin", func(rw http.ResponseWriter, r *http.Request) {
			p := page{Title: "Sign in"}
			if r.URL.Query().Has("joined") {
				p.Done = "Your sign-in is ready. Use your new password, and the next code from the app."
			}
			w.render(rw, 200, "signin", p)
		})
		m.HandleFunc("POST /signin", w.signIn)
		m.HandleFunc("POST /signout", w.signOut)
		m.HandleFunc("GET /join", w.join)
		m.HandleFunc("POST /join", w.join)
	}
	m.HandleFunc("GET /{$}", w.user(func(rw http.ResponseWriter, r *http.Request, p page) {
		if len(p.Places) == 0 {
			w.nowhere(rw, r, p)
			return
		}
		http.Redirect(rw, r, "/a/"+p.Places[0].ID, http.StatusSeeOther)
	}))
	m.HandleFunc("GET /a/{agency}", w.user(w.board))
	m.HandleFunc("GET /a/{agency}/queue", w.user(w.queue))
	m.HandleFunc("GET /a/{agency}/find", w.user(w.find))
	m.HandleFunc("GET /a/{agency}/audit", w.user(w.audit))
	m.HandleFunc("GET /a/{agency}/settings", w.user(func(rw http.ResponseWriter, r *http.Request, p page) { w.settings(rw, r, p, 200) }))
	m.HandleFunc("POST /a/{agency}/settings/{what}", w.user(w.change))
	m.HandleFunc("GET /new-agency", w.user(w.newAgency))
	m.HandleFunc("POST /new-agency", w.user(w.newAgency))
	m.HandleFunc("GET /a/{agency}/trip/{trip}", w.user(func(rw http.ResponseWriter, r *http.Request, p page) { w.trip(rw, r, p, 200) }))
	m.HandleFunc("POST /a/{agency}/trip/{trip}/{action}", w.user(w.act))
	m.HandleFunc("POST /a/{agency}/queue/again", w.user(w.again))
	w.api(m)
	return safeHeaders(cleanText(http.NewCrossOriginProtection().Handler(m)))
}

func safeHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Robots-Tag", "noindex")
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			h.Set("Cache-Control", "no-store")
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		next.ServeHTTP(w, r)
	})
}

type page struct {
	Title, Err, Done, Here string
	Who                    flow.User
	Places                 []flow.Workplace
	Place                  flow.Workplace
	Board                  flow.Board
	Tasks                  []flow.Task
	Stage, Mine            string
	Reason                 string // only this kind of work
	Aside                  bool   // only what was put aside
	Kinds                  []flow.Kind
	Again                  int        // how many can be started again at once
	Next                   *flow.Task // after saving
	D                      *flow.Detail
	CanWork                bool
	MayNote                bool // write notes
	MayLog                 bool // read the audit log
	Gate                   bool // signed in at the gate, which has its own way out
	Owner                  bool // may add agencies
	Alike                  []flow.Alike
	Set                    *flow.Settings
	Link, Key              string // shown once
	For                    string // whose link, or which program's key
	Join                   *flow.Joining
	F                      url.Values
	Q                      string
	Found                  []flow.Found
	Log                    []flow.Entry
}

func (w *server) render(rw http.ResponseWriter, status int, name string, p page) {
	if p.F == nil {
		p.F = url.Values{}
	}
	var b bytes.Buffer
	if err := w.pages[name].Execute(&b, p); err != nil {
		slog.Error("page", "page", name, "error", err)
		http.Error(rw, "Something went wrong. Try again in a minute.", 500)
		return
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.WriteHeader(status)
	b.WriteTo(rw)
}

func problem(err error) (int, string) {
	var p *flow.Problem
	if errors.As(err, &p) {
		return p.Status, p.Text
	}
	slog.Error("request", "error", err)
	return 500, "Something went wrong. Nothing was saved. Try again."
}

func (w *server) cookie(rw http.ResponseWriter, r *http.Request, value string, age time.Duration) {
	http.SetCookie(rw, &http.Cookie{Name: "core", Value: value, Path: "/", HttpOnly: true, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
		SameSite: http.SameSiteLaxMode, MaxAge: int(age.Seconds())})
}

func token(r *http.Request) string {
	if c, err := r.Cookie("core"); err == nil {
		return c.Value
	}
	return ""
}

func (w *server) signIn(rw http.ResponseWriter, r *http.Request) {
	t, err := w.s.SignIn(r.Context(), r.FormValue("email"), r.FormValue("password"), r.FormValue("code"))
	if err != nil {
		status, msg := problem(err)
		w.render(rw, status, "signin", page{Title: "Sign in", Err: msg, F: url.Values{"email": {r.FormValue("email")}}})
		return
	}
	w.cookie(rw, r, t, 8*time.Hour)
	http.Redirect(rw, r, "/", http.StatusSeeOther)
}

func (w *server) signOut(rw http.ResponseWriter, r *http.Request) {
	if err := w.s.SignOut(r.Context(), token(r)); err != nil {
		slog.Error("sign out", "error", err)
	}
	w.cookie(rw, r, "", -time.Second)
	http.Redirect(rw, r, "/signin", http.StatusSeeOther)
}

// user lets signed-in people through, and only to agencies they work for.
func (w *server) user(f func(http.ResponseWriter, *http.Request, page)) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		if w.gate != nil {
			w.fromGate(rw, r, f)
			return
		}
		who, places, err := w.s.Session(r.Context(), token(r))
		if err != nil || len(places) == 0 {
			if err != nil && !errors.Is(err, flow.ErrSignIn) {
				problem(err)
			}
			http.Redirect(rw, r, "/signin", http.StatusSeeOther)
			return
		}
		w.enter(rw, r, page{Who: who, Places: places}, f)
	}
}

// What the gate's permissions mean here. Closing a trip without billing it gives up
// money, so it takes someone who may also read the log: a billing company owner.
const mayLook, mayWork, mayLog = "trips.look", "trips.work", "log.look"

// fromGate believes the signed pass and nothing else the browser sends.
func (w *server) fromGate(rw http.ResponseWriter, r *http.Request, f func(http.ResponseWriter, *http.Request, page)) {
	p, err := w.gate.Who(r)
	if err != nil {
		writeJSON(rw, http.StatusUnauthorized, map[string]string{"code": "no_pass", "error": err.Error()})
		return
	}
	who := flow.User{ID: "acc_" + p.UserID, Name: p.Name}
	if who.Name == "" {
		who.Name = p.UserID
	}
	all, err := w.s.Agencies(r.Context())
	if err == nil {
		err = w.s.Guest(r.Context(), who.ID, who.Name)
	}
	if err != nil {
		status, msg := problem(err)
		http.Error(rw, msg, status)
		return
	}
	in := page{Who: who, Gate: true}
	for _, a := range all {
		if !p.Can(mayLook, a.ID) {
			continue
		}
		a.Role = "viewer"
		if p.Can(mayWork, a.ID) {
			if a.Role = "biller"; p.Can(mayLog, a.ID) {
				a.Role = "manager"
			}
		}
		in.Places = append(in.Places, a)
	}
	in.Owner = p.Can(mayLog, "*") && p.Can(mayWork, "*")
	if len(in.Places) == 0 && r.PathValue("agency") != "" {
		http.NotFound(rw, r)
		return
	}
	in.MayLog = p.Can(mayLog, r.PathValue("agency"))
	w.enter(rw, r, in, f)
}

// enter opens one agency, if it is one of the person's own.
func (w *server) enter(rw http.ResponseWriter, r *http.Request, p page, f func(http.ResponseWriter, *http.Request, page)) {
	if id := r.PathValue("agency"); id != "" {
		for _, a := range p.Places {
			if a.ID == id {
				p.Place, p.Who.Role = a, a.Role
			}
		}
		if p.Place.ID == "" {
			http.NotFound(rw, r)
			return
		}
		p.MayLog = p.MayLog || p.Who.Role == "manager"
	}
	switch q := r.URL.Query(); {
	case q.Get("done") == "note":
		p.Done = "The note is saved."
	case q.Get("done") == "aside":
		p.Done = "Saved. It comes back to the list on that day."
	case q.Get("done") == "back":
		p.Done = "It is back on the list."
	case q.Get("saved") == "new":
		p.Done = "The agency is added. Fill in its prices and both lists of procedures before it bills."
	case saved[q.Get("saved")] != "":
		p.Done = saved[q.Get("saved")]
	case q.Has("done"):
		p.Done = "Saved. The trip is moving again."
		if n, _ := strconv.Atoi(q.Get("done")); n > 1 {
			p.Done = fmt.Sprintf("Saved for %d trips. They are moving again.", n)
		}
		if left, _ := strconv.Atoi(q.Get("left")); left > 0 {
			p.Done += fmt.Sprintf(" %d changed in the meantime and still waits for you.", left)
		}
	}
	f(rw, r, p)
}

func (w *server) board(rw http.ResponseWriter, r *http.Request, p page) {
	b, err := w.s.Board(r.Context(), p.Place.ID)
	if err != nil {
		_, p.Err = problem(err)
	}
	p.Title, p.Here, p.Board = "Work", "board", b
	w.render(rw, 200, "board", p)
}

func (w *server) queue(rw http.ResponseWriter, r *http.Request, p page) {
	p.Stage = r.URL.Query().Get("stage")
	if StageNames[p.Stage] == "" {
		p.Stage = ""
	}
	p.Title, p.Here = "Waiting for a person", "queue"
	q := r.URL.Query()
	f := flow.Filter{Stage: p.Stage, Aside: q.Has("aside")}
	if _, ok := flow.Reasons[q.Get("reason")]; ok {
		f.Reason = q.Get("reason")
	}
	p.Reason, p.Aside = f.Reason, f.Aside
	switch {
	case q.Has("mine"):
		f.Mine, p.Mine, p.Title, p.Here = p.Who.ID, "1", "My work", "mine"
	case f.Aside:
		p.Title = "Put aside until a later day"
	case p.Stage != "":
		p.Title = StageNames[p.Stage] + ": waiting for a person"
	}
	if n := q.Get("started"); n != "" {
		started, _ := strconv.Atoi(n)
		left, _ := strconv.Atoi(q.Get("left"))
		p.Done = fmt.Sprintf("%d started again.", started)
		if left > 0 {
			p.Done += fmt.Sprintf(" %d could not be, because somebody has them or they changed.", left)
		}
	}
	var err error
	if p.Tasks, err = w.s.Waiting(r.Context(), p.Place.ID, f, 200); err == nil && p.Mine == "" && !p.Aside {
		p.Kinds, err = w.s.Kinds(r.Context(), p.Place.ID, p.Stage)
	}
	if err != nil {
		_, p.Err = problem(err)
	}
	for _, k := range p.Kinds {
		if k.Reason == p.Reason && k.Count > 1 && flow.Again(k.Reason) != "" && len(p.Tasks) > 0 && p.Who.CanWork(p.Tasks[0].Stage) {
			p.Again = min(k.Count, 1000)
		}
	}
	w.render(rw, 200, "queue", p)
}

// again starts every trip of one kind again.
func (w *server) again(rw http.ResponseWriter, r *http.Request, p page) {
	reason, stage := r.PostFormValue("reason"), r.PostFormValue("stage")
	done, left, err := w.s.StartAgain(r.Context(), p.Place.ID, p.Who, reason, stage)
	if err != nil {
		status, msg := problem(err)
		http.Error(rw, msg, status)
		return
	}
	http.Redirect(rw, r, "/a/"+p.Place.ID+"/queue?"+url.Values{"stage": {stage}, "started": {strconv.Itoa(done)}, "left": {strconv.Itoa(left)}}.Encode(), http.StatusSeeOther)
}

func (w *server) find(rw http.ResponseWriter, r *http.Request, p page) {
	p.Title, p.Here, p.Q = "Find a trip", "find", strings.TrimSpace(r.URL.Query().Get("q"))
	if p.Q != "" {
		var err error
		if p.Found, err = w.s.Find(r.Context(), p.Place.ID, p.Q); err != nil {
			_, p.Err = problem(err)
		}
	}
	w.render(rw, 200, "find", p)
}

func (w *server) audit(rw http.ResponseWriter, r *http.Request, p page) {
	if !p.MayLog {
		http.NotFound(rw, r)
		return
	}
	p.Title, p.Here = "Audit log", "audit"
	var err error
	if p.Log, err = w.s.Audit(r.Context(), p.Place.ID, r.URL.Query().Get("who"), 300); err != nil {
		_, p.Err = problem(err)
	}
	w.render(rw, 200, "audit", p)
}

func (w *server) trip(rw http.ResponseWriter, r *http.Request, p page, status int) {
	d, err := w.s.Detail(r.Context(), p.Place.ID, r.PathValue("trip"))
	if err != nil {
		if s, _ := problem(err); s == 404 {
			http.NotFound(rw, r)
			return
		}
		http.Error(rw, "Something went wrong. Try again in a minute.", 500)
		return
	}
	p.Title, p.D, p.F = "Trip "+d.Trip.ID, &d, r.PostForm
	p.CanWork = d.Task != nil && p.Who.CanWork(d.Task.Stage)
	p.MayNote = p.Who.Role != "viewer"
	if p.CanWork {
		if p.Alike, err = w.s.AlikeTrips(r.Context(), p.Place.ID, d.Trip.ID, p.Who); err != nil {
			problem(err) // the page is fine without them
		}
	}
	if q := r.URL.Query(); q.Has("done") && q.Get("done") != "note" && q.Get("done") != "back" && p.MayNote {
		if p.Next, err = w.s.Next(r.Context(), p.Place.ID, p.Who, q.Get("stage")); err != nil {
			problem(err) // the page is fine without it
		}
	}
	w.render(rw, status, "trip", p)
}

func (w *server) act(rw http.ResponseWriter, r *http.Request, p page) {
	if err := r.ParseForm(); err != nil {
		http.Error(rw, "That form could not be read.", 400)
		return
	}
	f := flow.Form{}
	for k := range r.PostForm {
		f[k] = r.PostFormValue(k)
	}
	trip, action := r.PathValue("trip"), r.PathValue("action")
	back := "/a/" + p.Place.ID + "/trip/" + trip
	var err error
	switch action {
	case "note":
		err = w.s.Note(r.Context(), p.Place.ID, trip, p.Who, f["words"])
		back += "?done=note"
	case "aside":
		err = w.s.PutAside(r.Context(), p.Place.ID, trip, p.Who, f["until"], f["words"])
		back += "?done=aside&stage=" + url.QueryEscape(f["stage"])
		if f["until"] == "" {
			back = strings.Replace(back, "done=aside", "done=back", 1)
		}
	case "take", "give_back":
		err = w.s.Take(r.Context(), p.Place.ID, trip, p.Who, action == "take")
	default:
		if f["alike"] == "" {
			err = w.s.Act(r.Context(), p.Place.ID, trip, p.Who, action, f)
			back += "?done&stage=" + url.QueryEscape(f["stage"])
			break
		}
		delete(f, "alike")
		var n, left int
		n, left, err = w.s.ActAlike(r.Context(), p.Place.ID, trip, p.Who, action, f)
		back += fmt.Sprintf("?done=%d&left=%d&stage=%s", n, left, url.QueryEscape(f["stage"]))
	}
	if err != nil {
		var status int
		status, p.Err = problem(err)
		w.trip(rw, r, p, status)
		return
	}
	http.Redirect(rw, r, back, http.StatusSeeOther)
}

// readable turns an audit entry's JSON into a short line.
func readable(s string) string {
	var m map[string]any
	if json.Unmarshal([]byte(s), &m) != nil {
		return s
	}
	str := func(k string) string {
		switch v := m[k].(type) {
		case string:
			return v
		case float64:
			if strings.HasSuffix(k, "_cents") {
				return flow.Dollars(int64(v))
			}
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
		return ""
	}
	if after, ok := m["after"]; ok { // a change of the settings
		say := func(v any) string {
			switch v := v.(type) {
			case []any:
				var out []string
				for _, x := range v {
					if x != "" {
						out = append(out, fmt.Sprint(x))
					}
				}
				return strings.Join(out, ", ")
			case map[string]any:
				var out []string
				for _, k := range slices.Sorted(maps.Keys(v)) {
					out = append(out, fmt.Sprint(k, " ", v[k]))
				}
				return strings.Join(out, ", ")
			}
			return fmt.Sprint(v)
		}
		before := say(m["before"])
		if before == "" {
			before = "nothing"
		}
		return strings.TrimPrefix(str("person")+". ", ". ") + "Before: " + before + ". Now: " + say(after) + "."
	}
	if to := str("to"); to != "" {
		return strings.TrimSuffix(StageNames[str("from")]+" to "+StageNames[to]+". "+str("note"), " ")
	}
	var out []string
	if v := str("until"); v != "" {
		out = append(out, "until "+v)
	}
	for _, k := range []string{"stage", "from", "reason", "outcome", "payer", "person", "role", "label", "claim_id", "paid_cents", "denial_reason", "detail", "note", "times"} {
		if v := str(k); v != "" && v != "$0.00" {
			if k == "stage" || k == "from" {
				v = StageNames[v]
			}
			out = append(out, strings.ReplaceAll(v, "_", " "))
		}
	}
	if v := str("words"); v != "" { // a person's own words, as they are
		out = append(out, v)
	}
	return strings.Join(out, ". ")
}

// ---- JSON interface ----

func writeJSON(rw http.ResponseWriter, status int, v any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	json.NewEncoder(rw).Encode(v)
}

func jsonError(rw http.ResponseWriter, err error) {
	var p *flow.Problem
	if !errors.As(err, &p) {
		slog.Error("api", "error", err)
		p = &flow.Problem{Status: 500, Code: "server_error", Text: "Something went wrong here. Nothing was saved. Send it again."}
	}
	writeJSON(rw, p.Status, p)
}

func (w *server) api(m *http.ServeMux) {
	key := func(f func(ctx context.Context, r *http.Request, agency string, body []byte) (any, error)) http.HandlerFunc {
		return func(rw http.ResponseWriter, r *http.Request) {
			k, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok {
				jsonError(rw, &flow.Problem{Status: 401, Code: "bad_key", Text: "Send the key as Authorization: Bearer <key>."})
				return
			}
			agency, err := w.s.KeyAgency(r.Context(), k)
			var body []byte
			if err == nil {
				if body, err = io.ReadAll(r.Body); err != nil {
					err = &flow.Problem{Status: 413, Code: "too_big", Text: "Send less than 1 MB."}
				}
			}
			var out any
			if err == nil {
				out, err = f(r.Context(), r, agency, body)
			}
			if err != nil {
				jsonError(rw, err)
				return
			}
			writeJSON(rw, 200, out)
		}
	}
	m.HandleFunc("GET /v1/health", func(rw http.ResponseWriter, r *http.Request) {
		if err := w.s.DB.Ping(r.Context()); err != nil {
			jsonError(rw, err)
			return
		}
		writeJSON(rw, 200, map[string]any{"ok": true, "mode": "test"})
	})
	m.HandleFunc("POST /v1/trips", key(func(ctx context.Context, r *http.Request, agency string, body []byte) (any, error) {
		return w.s.TakeTrip(ctx, agency, body)
	}))
	m.HandleFunc("GET /v1/trips/{trip_id}", key(func(ctx context.Context, r *http.Request, agency string, _ []byte) (any, error) {
		return w.s.Status(ctx, agency, r.PathValue("trip_id"))
	}))
	m.HandleFunc("POST /v1/answers", key(func(ctx context.Context, r *http.Request, agency string, body []byte) (any, error) {
		return w.s.TakeAnswer(ctx, agency, body)
	}))
	m.HandleFunc("GET /v1/events", key(func(ctx context.Context, r *http.Request, agency string, _ []byte) (any, error) {
		n, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil || n < 1 || n > 500 {
			n = 100
		}
		ev, err := w.s.Events(ctx, agency, n)
		if ev == nil {
			ev = []json.RawMessage{}
		}
		return map[string]any{"events": ev}, err
	}))
	m.HandleFunc("POST /v1/events/{event_id}/ack", key(func(ctx context.Context, r *http.Request, agency string, _ []byte) (any, error) {
		return map[string]any{"event_id": r.PathValue("event_id"), "acked": true}, w.s.Ack(ctx, agency, r.PathValue("event_id"))
	}))
}
