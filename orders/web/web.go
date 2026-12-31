// Package web is where facilities order rides, where physicians sign, and where the office looks after both.
package web

import (
	"bytes"
	"crypto/rand"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"loadedmile/orders/desk"
	"loadedmile/orders/need"
	"loadedmile/orders/pass"
)

//go:embed templates/*.html static/*
var files embed.FS

// Part is this part's name at the gate.
const Part = "orders"

type server struct {
	s      *desk.Service
	keys   pass.Keys
	demo   []*desk.Office
	secure bool
	pages  map[string]*template.Template
}

type page struct {
	P      *desk.Person
	O      *desk.Office
	Title  string
	Head   string
	Narrow bool
	Err    string
	Done   string
	D      any
	Form   url.Values
	Demo   []*desk.Office
}

func day(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return "not known"
	}
	return t.Format("January 2, 2006")
}

var rideWords = map[string]string{"booked": "Booked", "assigned": "Ambulance planned", "enroute": "On its way to you", "on_scene": "At the patient", "transporting": "Patient aboard", "arrived": "Arrived", "completed": "Done", "cancelled": "Cancelled"}
var howWords = map[string]string{"email": "Email", "phone": "Phone", "fax": "Fax", "certified_mail": "Certified mail", "none": "Not asked", "login": "signed here", "link": "signed with a link", "paper": "signed on paper"}
var vehicleWords = map[string]string{"ambulance": "an ambulance", "van": "a wheelchair van", "ask": "a question", "call": "a call"}

func words(m map[string]string) func(string) string {
	return func(k string) string {
		if w := m[k]; w != "" {
			return w
		}
		return k
	}
}

func credential(c string) string {
	for _, x := range need.Credentials {
		if x.Key == c {
			return x.Words
		}
	}
	return c
}

// New builds the handler. Facilities sign in here by themselves. The office comes through the shared
// sign-in when keys are given; demo, only for a computer of one's own, lists made-up people instead.
// key is for other programs; without 24 letters or more their addresses stay shut.
func New(s *desk.Service, keys pass.Keys, demo []*desk.Office, key string, secure bool) http.Handler {
	w := &server{s: s, keys: keys, demo: demo, secure: secure, pages: map[string]*template.Template{}}
	funcs := template.FuncMap{
		"day": day, "ride": words(rideWords), "how": words(howWords), "vehicle": words(vehicleWords), "credential": credential, "physician": need.Physician,
		"when": func(t time.Time) string { return t.Format("Monday, January 2, 3:04 PM") }, "clock": func(t *time.Time) string { return t.Format("3:04 PM") },
		"deref": func(p *string) string {
			if p == nil {
				return ""
			}
			return *p
		},
		"span": func(m int) string {
			if m%60 == 0 && m > 0 {
				return many(m/60, "hour", "hours")
			}
			return many(m, "minute", "minutes")
		},
		"weekdays": func(l []int) string {
			var out []string
			for _, d := range slices.Sorted(slices.Values(l)) {
				out = append(out, time.Weekday(d).String())
			}
			return strings.Join(out, ", ")
		},
		"week": func() []string {
			return []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
		}, "needs": func() []need.Need { return need.Needs },
		"credentials": func() any { return need.Credentials }, "yesno": func() [][2]string { return [][2]string{{"yes", "Yes"}, {"no", "No"}, {"unsure", "Not sure"}} },
		"once": rand.Text,
		"has":  func(l []string, v any) bool { return slices.Contains(l, fmt.Sprint(v)) }, "many": many,
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
	}
	all, _ := files.ReadDir("templates")
	for _, f := range all {
		if n := strings.TrimSuffix(f.Name(), ".html"); n != "layout" {
			w.pages[n] = template.Must(template.New("layout.html").Funcs(funcs).ParseFS(files, "templates/layout.html", "templates/"+n+".html"))
		}
	}
	outer := http.NewServeMux()
	outer.HandleFunc("GET /static/site.css", func(r http.ResponseWriter, _ *http.Request) {
		b, _ := files.ReadFile("static/site.css")
		r.Header().Set("Content-Type", "text/css; charset=utf-8")
		r.Write(b) //nolint:errcheck // the reader has gone away
	})
	outer.HandleFunc("GET /{$}", w.home)
	outer.HandleFunc("POST /signin", w.signIn)
	outer.HandleFunc("POST /signout", w.signOut)
	outer.HandleFunc("GET /sign/{token}", w.linked)
	outer.HandleFunc("POST /sign/{token}", w.signLinked)
	for path, f := range map[string]func(*visit) error{
		"GET /new": w.blank, "POST /new": w.save, "GET /orders/{id}": w.order, "GET /orders/{id}/edit": w.edit, "POST /orders/{id}/edit": w.save, "POST /orders/{id}/order": w.place, "POST /orders/{id}/cancel": w.cancel,
		"POST /orders/{id}/sign": w.sign, "POST /orders/{id}/refuse": w.refuse, "POST /orders/{id}/ask": w.ask, "POST /orders/{id}/physician": w.physician, "GET /orders/{id}/print": w.print,
		"GET /people": w.people, "POST /people": w.addPerson, "POST /people/remove": w.removePerson,
	} {
		outer.HandleFunc(path, w.person(f))
	}
	office := http.NewServeMux()
	office.HandleFunc("GET /office", w.offices)
	office.HandleFunc("POST /office/person", w.pickOffice)
	for path, f := range map[string]func(*visit) error{
		"GET /office/{agency}": w.board, "GET /office/{agency}/orders/{id}": w.officeOrder, "POST /office/{agency}/orders/{id}/paper": w.paper, "POST /office/{agency}/orders/{id}/try": w.try,
		"GET /office/{agency}/facilities": w.freePlaces, "POST /office/{agency}/facilities": w.addFacility, "GET /office/{agency}/facilities/{facility}": w.facility, "POST /office/{agency}/facilities/{facility}": w.officePerson,
		"POST /office/{agency}/facilities/{facility}/remove": w.officeRemove, "POST /office/{agency}/facilities/{facility}/active": w.active, "GET /office/{agency}/settings": w.settings, "POST /office/{agency}/settings": w.saveSettings,
	} {
		office.HandleFunc(path, w.officer(f))
	}
	var guarded http.Handler = office
	if keys != nil {
		guarded = pass.Guard(Part, keys, nil, office)
	}
	outer.Handle("/office", guarded)
	outer.Handle("/office/", guarded)
	w.api(outer, key)
	return headers(http.NewCrossOriginProtection().Handler(outer))
}

func many(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + more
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
func from(p *pass.Pass) *desk.Office {
	if p == nil {
		return nil
	}
	o := &desk.Office{ID: p.UserID, Name: p.Name}
	for agency, may := range p.May {
		has := func(l ...string) bool {
			return slices.ContainsFunc(l, func(x string) bool { return slices.Contains(may, x) })
		}
		if has("dispatch.look", "dispatch.work", "bills.look", "bills.work", "people.manage") {
			o.Look = append(o.Look, agency)
		}
		if has("dispatch.work", "bills.work") {
			o.Work = append(o.Work, agency)
		}
		if has("people.manage") {
			o.Manage = append(o.Manage, agency)
		}
	}
	return o
}

const (
	cookie     = "lm_orders"
	demoCookie = "lm_orders_office"
)

func (w *server) token(q *http.Request) string {
	c, err := q.Cookie(cookie)
	if err != nil {
		return ""
	}
	return c.Value
}

func (w *server) setCookie(r http.ResponseWriter, v string, age int) {
	http.SetCookie(r, &http.Cookie{Name: cookie, Value: v, Path: "/", HttpOnly: true, Secure: w.secure, SameSite: http.SameSiteStrictMode, MaxAge: age})
}

func (w *server) show(r http.ResponseWriter, status int, name string, p page) {
	var b bytes.Buffer
	if p.Form == nil {
		p.Form = url.Values{}
	}
	p.Demo = w.demo
	if err := w.pages[name].Execute(&b, p); err != nil {
		slog.Error("page", "name", name, "error", err)
		http.Error(r, "This page could not be made. Nothing was changed.", 500)
		return
	}
	r.Header().Set("Content-Type", "text/html; charset=utf-8")
	r.WriteHeader(status)
	r.Write(b.Bytes()) //nolint:errcheck // the reader has gone away
}

// route is the address without what is secret or personal in it, for our own log.
func route(q *http.Request) string {
	if strings.HasPrefix(q.URL.Path, "/sign/") {
		return "/sign/{token}"
	}
	return q.URL.Path
}

func problem(q *http.Request, err error) *desk.Problem {
	var pr *desk.Problem
	if !errors.As(err, &pr) {
		if q.Context().Err() == nil {
			slog.Error("request", "path", route(q), "error", err)
		}
		pr = &desk.Problem{Status: 503, Code: "try_again", Text: "The system did not answer. Nothing was changed. Try again in a minute."}
	}
	return pr
}

// visit is one person opening one page. Either p or o is set.
type visit struct {
	r http.ResponseWriter
	q *http.Request
	p *desk.Person
	o *desk.Office
}

func (x *visit) form(k string) string { return strings.TrimSpace(x.q.PostForm.Get(k)) }
func (x *visit) id() string           { return x.q.PathValue("id") }
func (x *visit) agency() string       { return x.q.PathValue("agency") }

func wrong(text string) error { return &desk.Problem{Status: 400, Code: "bad_form", Text: text} }

// readForm reads what was sent. It says no to what could not be kept anyway.
func readForm(r http.ResponseWriter, q *http.Request) error {
	if q.Method != http.MethodPost {
		return nil
	}
	q.Body = http.MaxBytesReader(r, q.Body, 1<<18)
	if err := q.ParseForm(); err != nil || !keepable(q.PostForm) {
		return wrong("That form could not be read, or it has characters in it that cannot be saved.")
	}
	return nil
}

func (w *server) run(x *visit, f func(*visit) error) {
	err := readForm(x.r, x.q)
	if err == nil {
		err = f(x)
	}
	if err != nil {
		pr := problem(x.q, err)
		w.show(x.r, pr.Status, "problem", page{P: x.p, O: x.o, Title: "That did not work", Err: pr.Text})
	}
}

func (w *server) person(f func(*visit) error) http.HandlerFunc {
	return func(r http.ResponseWriter, q *http.Request) {
		p, err := w.s.Who(q.Context(), w.token(q))
		if err != nil {
			pr := problem(q, err)
			w.show(r, pr.Status, "problem", page{Title: "That did not work", Err: pr.Text})
			return
		}
		if p == nil {
			http.Redirect(r, q, "/", http.StatusSeeOther)
			return
		}
		w.run(&visit{r: r, q: q, p: p}, f)
	}
}

func (w *server) who(q *http.Request) *desk.Office {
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

func (w *server) officer(f func(*visit) error) http.HandlerFunc {
	return func(r http.ResponseWriter, q *http.Request) {
		o := w.who(q)
		if o == nil {
			http.Redirect(r, q, "/office", http.StatusSeeOther)
			return
		}
		w.run(&visit{r: r, q: q, o: o}, f)
	}
}

var doneWords = map[string]string{"ordered": "Ordered. Dispatch has it in a moment.", "saved": "Saved.", "cancelled": "Cancelled.", "signed": "Signed. Thank you.", "refused": "The office hears of it.", "asked": "The link is on its way to the physician.", "removed": "The login is shut.", "paper": "The signed paper is on file.", "try": "Written down."}

func (w *server) put(x *visit, name, title, head string, d any) error {
	w.show(x.r, 200, name, page{P: x.p, O: x.o, Title: title, Head: head, D: d, Done: doneWords[x.q.URL.Query().Get("done")]})
	return nil
}

func (x *visit) to(path, done string) error {
	http.Redirect(x.r, x.q, path+"?done="+done, http.StatusSeeOther)
	return nil
}
