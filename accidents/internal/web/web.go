// Package web shows the accidents, their liens and their offers, and talks JSON with the other parts.
package web

import (
	"bytes"
	"context"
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

	"loadedmile/accidents/internal/desk"
	"loadedmile/accidents/internal/pass"
	"loadedmile/accidents/internal/pays"
)

//go:embed templates/*.html static/*
var files embed.FS

// Part is this part's name at the gate.
const Part = "accidents"

type server struct {
	s     *desk.Service
	keys  pass.Keys
	demo  []*desk.Who
	pages map[string]*template.Template
}

type page struct {
	W      *desk.Who
	Agency *desk.Agency
	At     string
	Title  string
	Err    string
	Done   string
	D      any
	Q      url.Values
	Many   bool // the person has more than one agency
	Demo   []*desk.Who
}

// Path is the start of every address of the agency on the page.
func (p page) Path() string { return "/a/" + p.Agency.ID }

// Can says what the reader may do at the agency on the page.
func (p page) Can(what string) bool { return p.Agency != nil && p.W.Can(p.Agency.ID, what) }

func day(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return "Not known"
	}
	return t.Format("Jan 2, 2006")
}

func plain(c int64) string { return strings.NewReplacer("$", "", ",", "").Replace(desk.Dollars(c)) }

var kindWords = map[string]string{"vehicle": "Car crash", "fall": "Fall", "assault": "Hurt by a person on purpose", "animal": "Hurt by an animal", "product": "Hurt by a faulty thing", "other": "Another accident"}
var placeWords = map[string]string{"own_home": "At the patient's own home", "other_home": "At somebody else's home", "business": "In a shop or another business", "street": "On a street", "health_facility": "In a hospital or nursing home", "work": "At a work site", "school": "At a school", "other": "Somewhere else"}
var roleWords = map[string]string{"driver": "Driving", "passenger": "A passenger", "on_foot_or_bike": "On foot or on a bicycle"}
var faultWords = map[string]string{"other": "Somebody else", "self": "The patient", "nobody": "Nobody", "unknown": "Nobody can say"}
var hasWords = map[string]string{"yes": "Yes", "no": "No", "unknown": "Nobody could find out"}
var healthWords = map[string]string{"medicare": "Medicare", "medicare_and_medicaid": "Medicare and Medicaid", "medicare_advantage": "Medicare Advantage", "medicaid": "Texas Medicaid", "commercial": "Health plan", "federal": "VA or TRICARE", "none": "No coverage"}
var billWords = map[string]string{"workers_comp": "Workers' compensation", "auto_no_fault": "The car's own insurance", "liability": "The other side", "health": "The patient's own coverage", "patient": "The patient"}
var statusWords = map[string]string{"sent": "Sent", "paid": "Paid", "denied": "Refused", "withdrawn": "Taken back"}
var letterWords = map[string]string{"questions": "Questions to the patient", "status": "Question about the claim", "lien_patient": "Notice of our lien to the patient"}
var fieldWords = map[string]string{"happened": "Was it an accident", "date": "Day of the accident", "time": "Time of the accident", "at_work": "At work", "comp": "Employer's insurance", "employer": "Employer", "kind": "What happened", "place": "Where", "role": "The patient was", "auto": "The car's insurance",
	"fault": "Whose fault", "other_name": "Who is at fault", "liable": "Insurance of the other side", "attorney": "Patient's lawyer", "choice": "Medicare or the claim", "suit": "Lawsuit filed in time", "settled_on": "The patient was paid", "county": "County", "stop_waiting": "Stop waiting for answers", "nobody_else": "Nobody else pays"}

func words(m map[string]string) func(string) string {
	return func(k string) string {
		if w := m[k]; w != "" {
			return w
		}
		return k
	}
}

// New builds the handler. With keys, only requests with a pass from the sign-in in front get in.
// demo, only for a computer of one's own, lists made-up people to pick from instead.
func New(s *desk.Service, keys pass.Keys, demo []*desk.Who) http.Handler {
	w := &server{s: s, keys: keys, demo: demo, pages: map[string]*template.Template{}}
	list := func(l []string) func() []string { return func() []string { return l } }
	funcs := template.FuncMap{
		"money": desk.Dollars, "plain": plain, "day": day, "state": words(desk.StateWords), "kind": words(kindWords), "place": words(placeWords), "role": words(roleWords), "fault": words(faultWords), "has": words(hasWords), "health": words(healthWords),
		"bill": words(billWords), "payer": func(k string) string { w := words(billWords)(k); return strings.ToLower(w[:1]) + w[1:] }, "status": words(statusWords), "field": words(fieldWords), "said": said,
		"letter": func(k string) string { a, _, _ := strings.Cut(k, " "); return words(letterWords)(a) },
		"kinds":  list(pays.Kinds), "places": list(pays.Places), "roles": list(pays.Roles), "faults": list(pays.Faults),
		"states": func() []string {
			return []string{"ask", "choice", "person", "comp", "no_fault", "liability", "health", "patient", "done"}
		},
		"many": func(n int, one, more string) string {
			if n == 1 {
				return "1 " + one
			}
			return strconv.Itoa(n) + " " + more
		},
		"list": func(l ...string) []string { return l },
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
	}
	for _, name := range []string{"people", "agencies", "home", "cases", "case", "trip", "lien", "log", "problem"} {
		w.pages[name] = template.Must(template.New("layout.html").Funcs(funcs).ParseFS(files, "templates/layout.html", "templates/"+name+".html"))
	}
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", w.home)
	m.HandleFunc("POST /person", w.pickPerson)
	for path, f := range map[string]func(*visit) error{
		"GET /a/{agency}/{$}": w.agency, "GET /a/{agency}/cases": w.cases, "GET /a/{agency}/cases/{id}": w.oneCase, "POST /a/{agency}/cases/{id}/offers": w.propose, "POST /a/{agency}/offers/{id}": w.offer,
		"GET /a/{agency}/trips/{id}": w.trip, "POST /a/{agency}/trips/{id}": w.answerTrip, "GET /a/{agency}/liens/{id}": w.lien, "POST /a/{agency}/liens/{id}": w.actLien, "GET /a/{agency}/log": w.log,
	} {
		m.HandleFunc(path, w.agencyPage(f))
	}
	outer := http.NewServeMux()
	outer.HandleFunc("GET /static/site.css", func(r http.ResponseWriter, _ *http.Request) {
		b, _ := files.ReadFile("static/site.css")
		r.Header().Set("Content-Type", "text/css; charset=utf-8")
		r.Write(b) //nolint:errcheck // the reader has gone away
	})
	w.api(outer)
	if keys != nil {
		outer.Handle("/", pass.Guard(Part, keys, nil, m))
	} else {
		outer.Handle("/", m)
	}
	return headers(http.NewCrossOriginProtection().Handler(outer))
}

// said writes the stored answer of a person in words.
func said(field, raw string) string {
	var s string
	if json.Unmarshal([]byte(raw), &s) == nil {
		switch field {
		case "kind":
			return words(kindWords)(s)
		case "place":
			return words(placeWords)(s)
		case "role":
			return words(roleWords)(s)
		case "fault":
			return words(faultWords)(s)
		case "date", "settled_on":
			return day(s)
		case "choice":
			return map[string]string{"medicare": "Bill Medicare", "keep_claim": "Keep the claim"}[s]
		}
		return words(hasWords)(s)
	}
	c := pays.Cover{}
	if json.Unmarshal([]byte(raw), &c) != nil {
		return ""
	}
	out := words(hasWords)(c.Has)
	for _, x := range []string{c.Name, c.Claim} {
		if x != "" {
			out += ", " + x
		}
	}
	if c.PIP == "no" {
		out += ", injury protection refused in writing"
	}
	if c.Accepted {
		out += ", agreed to pay"
	}
	return out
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

// from turns what the sign-in lets a person do into what this part knows. Nobody has a
// "may approve" of their own there yet, so it takes both working bills and managing people.
func from(p *pass.Pass) *desk.Who {
	if p == nil {
		return nil
	}
	who := &desk.Who{ID: p.UserID, Name: p.Name, May: map[string][]string{}}
	for agency, may := range p.May {
		if slices.Contains(may, "bills.look") {
			who.May[agency] = append(who.May[agency], desk.Look)
		}
		if slices.Contains(may, "bills.work") {
			who.May[agency] = append(who.May[agency], desk.Work)
			if slices.Contains(may, "people.manage") {
				who.May[agency] = append(who.May[agency], desk.Approve)
			}
		}
	}
	return who
}

const demoCookie = "lm_accidents_demo"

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

func (w *server) fail(r http.ResponseWriter, q *http.Request, who *desk.Who, a *desk.Agency, err error) {
	var pr *desk.Problem
	if !errors.As(err, &pr) {
		if q.Context().Err() == nil {
			slog.Error("request", "path", q.URL.Path, "error", err)
		}
		pr = &desk.Problem{Status: 503, Text: "The system did not answer. Nothing was changed. Try again in a minute."}
	}
	w.show(r, pr.Status, "problem", page{W: who, Agency: a, Title: "That did not work", Err: pr.Text, Demo: w.demo})
}

// visit is one person opening one page of one agency.
type visit struct {
	r http.ResponseWriter
	q *http.Request
	w *desk.Who
	a *desk.Agency
}

func (x *visit) ctx() context.Context { return x.q.Context() }
func (x *visit) id() string           { return x.q.PathValue("id") }
func (x *visit) form(k string) string { return strings.TrimSpace(x.q.PostForm.Get(k)) }

func (w *server) agencyPage(f func(*visit) error) http.HandlerFunc {
	return func(r http.ResponseWriter, q *http.Request) {
		who := w.who(q)
		if who == nil {
			http.Redirect(r, q, "/", http.StatusSeeOther)
			return
		}
		x := &visit{r: r, q: q, w: who}
		id := q.PathValue("agency")
		if !who.Can(id, desk.Look) {
			w.fail(r, q, who, nil, desk.ErrNotFound)
			return
		}
		var err error
		if x.a, err = w.s.Agency(q.Context(), id); err != nil {
			w.fail(r, q, who, nil, err)
			return
		}
		if q.Method == http.MethodPost {
			q.Body = http.MaxBytesReader(r, q.Body, 1<<20)
			if err := q.ParseForm(); err != nil {
				w.fail(r, q, who, x.a, &desk.Problem{Status: 400, Text: "That form could not be read. Try again."})
				return
			}
			if !keepable(q.PostForm) {
				w.fail(r, q, who, x.a, &desk.Problem{Status: 400, Text: "That form has characters in it that cannot be saved. Take them out and try again."})
				return
			}
		}
		if err := f(x); err != nil {
			w.fail(r, q, who, x.a, err)
		}
	}
}

func wrong(text string) error { return &desk.Problem{Status: 400, Code: "bad_form", Text: text} }

// cents reads an amount a person typed, such as 1,250.5 or $12.
func cents(s string) (int64, error) {
	s = strings.NewReplacer("$", "", ",", "", " ", "").Replace(s)
	a, b, _ := strings.Cut(s, ".")
	n, err := strconv.ParseUint(a, 10, 40)
	if err != nil || len(b) > 2 {
		return 0, wrong("Write the amount in dollars, such as 125.50.")
	}
	c, err := strconv.ParseUint((b + "00")[:2], 10, 8)
	if err != nil {
		return 0, wrong("Write the amount in dollars, such as 125.50.")
	}
	return int64(n)*100 + int64(c), nil
}

var doneWords = map[string]string{"answered": "Saved, and decided again.", "signed": "Signed. Print it and send it to the county clerk.", "dropped": "Dropped.", "recorded": "Saved. Now the patient has to be told.", "told": "Saved.", "ending": "Signed. Print it and send it to the county clerk.",
	"ended": "The lien is over.", "offered": "Saved. Someone else has to approve it.", "approved": "Approved.", "refused": "Refused."}

func (w *server) put(x *visit, name, at, title string, d any) error {
	n := 0
	l, err := w.s.Agencies(x.ctx())
	if err != nil {
		return err
	}
	for _, a := range l {
		if x.w.Can(a.ID, desk.Look) {
			n++
		}
	}
	w.show(x.r, 200, name, page{W: x.w, Agency: x.a, At: at, Title: title, D: d, Q: x.q.URL.Query(), Done: doneWords[x.q.URL.Query().Get("done")], Many: n > 1, Demo: w.demo})
	return nil
}

func (x *visit) back(path, done string) error {
	http.Redirect(x.r, x.q, "/a/"+x.a.ID+path+"?done="+done, http.StatusSeeOther)
	return nil
}

func (w *server) home(r http.ResponseWriter, q *http.Request) {
	who := w.who(q)
	if who == nil {
		if len(w.demo) > 0 {
			w.show(r, 200, "people", page{Title: "Who are you?", Demo: w.demo})
			return
		}
		w.show(r, 403, "problem", page{Title: "Sign in first", Err: "Open this from the Loaded Mile start page, where you sign in."})
		return
	}
	l, err := w.s.All(q.Context(), who)
	if err != nil {
		w.fail(r, q, who, nil, err)
		return
	}
	if len(l) == 1 {
		http.Redirect(r, q, "/a/"+l[0].Agency.ID+"/", http.StatusSeeOther)
		return
	}
	w.show(r, 200, "agencies", page{W: who, Title: "Agencies", D: l, Many: true, Demo: w.demo})
}

func (w *server) agency(x *visit) error {
	h, err := w.s.Home(x.ctx(), x.w, x.a.ID)
	if err != nil {
		return err
	}
	return w.put(x, "home", "home", "To do", h)
}

func (w *server) cases(x *visit) error {
	q := x.q.URL.Query()
	state := q.Get("state")
	if state == "" {
		state = "open"
	}
	l, err := w.s.Cases(x.ctx(), x.w, x.a.ID, state, q.Get("q"))
	if err != nil {
		return err
	}
	return w.put(x, "cases", "cases", "Accidents", l)
}

func (w *server) oneCase(x *visit) error {
	v, err := w.s.Case(x.ctx(), x.w, x.a.ID, x.id())
	if err != nil {
		return err
	}
	title := "Accident"
	if len(v.Trips) > 0 && v.Trips[0].Trip.Patient != "" {
		title = v.Trips[0].Trip.Patient
	}
	return w.put(x, "case", "cases", title, v)
}

// trip leads to the accident of a trip, or asks whether there was one.
func (w *server) trip(x *visit) error {
	cid, err := w.s.CaseOf(x.ctx(), x.w, x.a.ID, x.id())
	if err != nil {
		return err
	}
	if cid == "" {
		return w.put(x, "trip", "cases", "Trip "+x.id(), x.id())
	}
	to := "/a/" + x.a.ID + "/cases/" + cid
	if d := x.q.URL.Query().Get("done"); doneWords[d] != "" {
		to += "?done=" + d
	}
	http.Redirect(x.r, x.q, to, http.StatusSeeOther)
	return nil
}

// answers turns a form into answers. One form can answer two things that belong together.
func (x *visit) answers() []desk.Answer {
	why := x.form("why")
	add := func(f string, v any) desk.Answer {
		b, _ := json.Marshal(v) // texts and yes or no
		return desk.Answer{Field: f, Value: b, Why: why}
	}
	f := x.form("field")
	switch f {
	case "comp", "auto", "liable", "attorney":
		return []desk.Answer{add(f, pays.Cover{Has: x.form("value"), Name: x.form("name"), Claim: x.form("claim"), Address: x.form("address"), Phone: x.form("phone"), PIP: x.form("pip"), MedPay: x.form("medpay"), Accepted: x.form("accepted") == "yes"})}
	case "fault":
		out := []desk.Answer{add(f, x.form("value"))}
		if n := x.form("other_name"); n != "" {
			out = append(out, add("other_name", n))
		}
		return out
	}
	return []desk.Answer{add(f, x.form("value"))}
}

func (w *server) answerTrip(x *visit) error {
	if err := w.s.AnswerTrip(x.ctx(), x.w, x.a.ID, x.id(), x.answers()...); err != nil {
		return err
	}
	return x.back("/trips/"+url.PathEscape(x.id()), "answered")
}

func (w *server) lien(x *visit) error {
	p, err := w.s.LienPaper(x.ctx(), x.w, x.a.ID, x.id())
	if err != nil {
		return err
	}
	return w.put(x, "lien", "cases", "Lien papers", p)
}

func (w *server) actLien(x *visit) (err error) {
	a, id, done := x.a.ID, x.id(), ""
	switch x.form("do") {
	case "sign":
		done, err = "signed", w.s.SignLien(x.ctx(), x.w, a, id)
	case "drop":
		done, err = "dropped", w.s.DropLien(x.ctx(), x.w, a, id, x.form("why"))
	case "record":
		done, err = "recorded", w.s.RecordLien(x.ctx(), x.w, a, id, x.form("filed"), x.form("number"), x.form("heard"))
	case "told":
		done, err = "told", w.s.ToldPatient(x.ctx(), x.w, a, id, x.form("on"))
	case "end":
		done, err = "ending", w.s.EndLien(x.ctx(), x.w, a, id, x.form("why"))
	case "ended":
		done, err = "ended", w.s.LienEnded(x.ctx(), x.w, a, id, x.form("on"))
	default:
		return wrong("Pick what happened.")
	}
	if err != nil {
		return err
	}
	return x.back("/liens/"+id, done)
}

func (w *server) propose(x *visit) error {
	c, err := cents(x.form("amount"))
	if err != nil {
		return err
	}
	if _, err := w.s.Propose(x.ctx(), x.w, x.a.ID, x.id(), x.form("from"), c, x.form("rest"), x.form("why")); err != nil {
		return err
	}
	return x.back("/cases/"+x.id(), "offered")
}

func (w *server) offer(x *visit) error {
	do := x.form("do")
	if do != "approve" && do != "refuse" {
		return wrong("Approve it or refuse it.")
	}
	if err := w.s.DecideOffer(x.ctx(), x.w, x.a.ID, x.id(), do == "approve"); err != nil {
		return err
	}
	return x.back("/", map[bool]string{true: "approved", false: "refused"}[do == "approve"])
}

func (w *server) log(x *visit) error {
	l, err := w.s.Log(x.ctx(), x.w, x.a.ID)
	if err != nil {
		return err
	}
	return w.put(x, "log", "log", "Who did what", l)
}

// ---- JSON for the other parts ----

func answer(r http.ResponseWriter, status int, v any) {
	r.Header().Set("Content-Type", "application/json")
	r.WriteHeader(status)
	json.NewEncoder(r).Encode(v) //nolint:errcheck // the reader has gone away
}

func (w *server) api(m *http.ServeMux) {
	m.HandleFunc("GET /healthz", func(r http.ResponseWriter, q *http.Request) {
		var n int
		if err := w.s.DB.QueryRow(q.Context(), "SELECT count(*) FROM agencies").Scan(&n); err != nil {
			answer(r, 503, map[string]any{"ok": false})
			return
		}
		answer(r, 200, map[string]any{"ok": true, "part": Part, "mode": "test"})
	})
	keyed := func(f func(q *http.Request, agency string) (any, error)) http.HandlerFunc {
		return func(r http.ResponseWriter, q *http.Request) {
			key, _ := strings.CutPrefix(q.Header.Get("Authorization"), "Bearer ")
			agency, err := w.s.KeyAgency(q.Context(), key)
			var out any
			if err == nil {
				q.Body = http.MaxBytesReader(r, q.Body, 32<<20)
				out, err = f(q, agency)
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
	m.HandleFunc("POST /v1/feed", keyed(func(q *http.Request, agency string) (any, error) {
		raw, err := io.ReadAll(q.Body)
		if err != nil {
			return nil, &desk.Problem{Status: 400, Code: "too_big", Text: "The message could not be read, or it is over 32 MB."}
		}
		f, err := desk.ReadFeed(raw)
		if err != nil {
			return nil, err
		}
		if f.AgencyID != agency {
			return nil, &desk.Problem{Status: 403, Code: "wrong_agency", Text: "This key belongs to another agency."}
		}
		return w.s.Take(q.Context(), f)
	}))
	// Ask without storing anything: who pays, and is a lien possible?
	m.HandleFunc("POST /v1/decide", keyed(func(q *http.Request, _ string) (any, error) {
		f := struct {
			Today    string        `json:"today"`
			Accident pays.Accident `json:"accident"`
			Trips    []*pays.Trip  `json:"trips"`
			Case     pays.Case     `json:"case"`
		}{}
		d := json.NewDecoder(q.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(&f); err != nil {
			return nil, &desk.Problem{Status: 400, Code: "bad_json", Text: "This is not JSON we can read: " + err.Error()}
		}
		plans, lien, err := desk.Decide(&f.Accident, f.Trips, &f.Case, f.Today)
		return map[string]any{"trips": plans, "lien": lien}, err
	}))
	m.HandleFunc("GET /v1/events", keyed(func(q *http.Request, agency string) (any, error) {
		n, err := strconv.Atoi(q.URL.Query().Get("limit"))
		if err != nil || n < 1 || n > 1000 {
			n = 100
		}
		l, err := w.s.Events(q.Context(), agency, n)
		return map[string]any{"events": l}, err
	}))
	m.HandleFunc("POST /v1/events/{id}/ack", keyed(func(q *http.Request, agency string) (any, error) {
		return map[string]bool{"done": true}, w.s.Ack(q.Context(), agency, q.PathValue("id"))
	}))
}
