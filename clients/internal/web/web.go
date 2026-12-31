// Package web serves the pages agencies and billing staff use, and the JSON
// interface the other parts use.
package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"loadedmile/clients/internal/books"
	"loadedmile/clients/internal/pass"
)

//go:embed templates/*.html static/*
var files embed.FS

const cookie = "lm_clients"

type tab struct {
	K, L string
	N    int
}

type server struct {
	s      *books.Service
	secure bool
	keys   pass.Keys // the shared sign-in's keys. With them, our own sign-in is off
	pages  map[string]*template.Template
}

// page is what every template gets.
type page struct {
	V      *books.Viewer
	Agency *books.Agency
	At     string // which menu line is current
	Title  string
	Err    string
	Done   string
	D      any
	Form   url.Values
	base   string
	Shared bool // the shared sign-in is on, so there is no sign-out here
}

// Path is the start of every address of the agency on the page.
func (p page) Path() string { return p.base }

// Can says what the reader may do at the agency on the page.
func (p page) Can(what string) bool { return p.Agency != nil && p.V.Can(p.Agency.ID, what) }

var months = func(m string) string {
	t, err := time.Parse("2006-01", m)
	if err != nil {
		return m
	}
	return t.Format("January 2006")
}

func day(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return "Not known"
	}
	return t.Format("Jan 2, 2006")
}

var kindWords = map[string]string{"charge": "Charged", "payer_payment": "Paid by payers", "patient_payment": "Paid by patients", "contractual": "Contract and Medicare discounts",
	"written_off": "Written off", "collections": "Sent to collections", "payer_adjustment": "Interest and other payer adjustments"}

// Part is this part's name at the shared sign-in.
const Part = "clients"

// New builds the handler for everything. company is the name on our invoices, and secure is for a site behind https.
// With keys, only people the shared sign-in let through get in, and our own sign-in is off.
func New(s *books.Service, company string, secure bool, keys pass.Keys) http.Handler {
	w := &server{s: s, secure: secure, keys: keys, pages: map[string]*template.Template{}}
	funcs := template.FuncMap{
		"money": books.Dollars, "neg": func(c int64) string { return books.Dollars(-c) }, "month": months, "day": day,
		"status": func(k string) string { return books.StatusWords[k] }, "paper": func(k string) string { return books.PaperWords[k] },
		"payer": func(k string) string { return books.PayerKinds[k] }, "role": func(k string) string { return books.RoleWords[k] }, "kind": func(k string) string { return kindWords[k] },
		"statuses": func() []string {
			return []string{"waiting_for_chart", "checking", "waiting_for_paper", "sent", "denied", "patient_billed", "closed", "not_billed"}
		},
		"papers": func() []string {
			return []string{"chart", "signature", "pcs", "authorization", "face_sheet", "dispatch_record", "insurance_card", "other"}
		},
		"payerKinds": func() []string { return books.Kinds },
		"many": func(n int, one, more string) string {
			if n == 1 {
				return "1 " + one
			}
			return strconv.Itoa(n) + " " + more
		},
		"company": func() string { return company },
		"next":    books.NextMonth, "plain": func(c int64) string { return strings.NewReplacer("$", "", ",", "").Replace(books.Dollars(c)) },
		"pair": func(p page, l []books.Paper) any {
			p.base = "/a/" + p.Agency.ID
			return struct {
				P page
				L []books.Paper
			}{p, l}
		},
		"dayPicks": func() []int { return []int{0, 7, 30, 90, 365} },
		"tabs": func(c map[string]int, all int) []tab {
			return []tab{{"missing", "Not accounted for", c["missing"]}, {"working", "Being worked", c["working"]}, {"reason", "Not billed, with a reason", c["reason"]}, {"billed", "Billed", c["billed"]}, {"all", "All", all}}
		},
		"bytes": func(n int) string { return strconv.Itoa(n/1024+1) + " KB" },
	}
	for _, name := range []string{"signin", "clients", "overview", "trips", "trip", "papers", "paper", "runs", "statements", "statement", "invoices", "invoice", "contracts", "log", "problem"} {
		w.pages[name] = template.Must(template.New("layout.html").Funcs(funcs).ParseFS(files, "templates/layout.html", "templates/"+name+".html"))
	}
	outer, m := http.NewServeMux(), http.NewServeMux()
	outer.HandleFunc("GET /static/site.css", func(r http.ResponseWriter, _ *http.Request) {
		b, _ := files.ReadFile("static/site.css")
		r.Header().Set("Content-Type", "text/css; charset=utf-8")
		r.Header().Set("Cache-Control", "max-age=300")
		r.Write(b) //nolint:errcheck // the reader has gone away
	})
	m.HandleFunc("GET /{$}", w.home)
	if keys == nil {
		m.HandleFunc("POST /signin", w.signIn)
		m.HandleFunc("POST /signout", w.signOut)
	}
	m.HandleFunc("GET /clients", w.clients)
	for path, f := range map[string]func(*visit) error{
		"GET /a/{agency}/{$}": w.overview, "GET /a/{agency}/trips": w.trips, "GET /a/{agency}/trips/{id}": w.trip,
		"GET /a/{agency}/papers": w.papers, "POST /a/{agency}/papers": w.askPaper, "GET /a/{agency}/papers/{id}": w.paper,
		"POST /a/{agency}/papers/{id}/send": w.sendPaper, "POST /a/{agency}/papers/{id}/decide": w.decidePaper, "GET /a/{agency}/files/{id}": w.file,
		"GET /a/{agency}/runs": w.runs, "POST /a/{agency}/runs/{id}": w.explainRun,
		"GET /a/{agency}/statements": w.statements, "GET /a/{agency}/statements/{id}": w.statement, "GET /a/{agency}/statements/{id}/csv": w.statementCSV,
		"GET /a/{agency}/invoices": w.invoices, "GET /a/{agency}/invoices/{id}": w.invoice, "POST /a/{agency}/invoices/{id}": w.actInvoice,
		"GET /a/{agency}/contracts": w.contracts, "POST /a/{agency}/contracts": w.propose, "POST /a/{agency}/contracts/{id}": w.decideContract,
		"GET /a/{agency}/log": w.log,
	} {
		m.HandleFunc(path, w.agencyPage(f))
	}
	w.api(outer)
	if keys != nil {
		outer.Handle("/", pass.Guard(Part, keys, nil, m))
	} else {
		outer.Handle("/", m)
	}
	return headers(http.NewCrossOriginProtection().Handler(outer))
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

func (w *server) show(r http.ResponseWriter, status int, name string, p page) {
	if p.Agency != nil {
		p.base = "/a/" + p.Agency.ID
	}
	p.Shared = w.keys != nil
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

func (w *server) who(q *http.Request) (*books.Viewer, error) {
	if w.keys != nil {
		p := pass.From(q.Context())
		v, err := w.s.FromAccess(q.Context(), "access:"+p.UserID, p.Name, p.May)
		if err != nil {
			return nil, err
		}
		if q.Method == http.MethodPost {
			err = w.s.Remember(q.Context(), v)
		}
		return v, err
	}
	c, err := q.Cookie(cookie)
	if err != nil {
		return nil, nil
	}
	return w.s.Who(q.Context(), c.Value)
}

func (w *server) setCookie(r http.ResponseWriter, v string, age int) {
	http.SetCookie(r, &http.Cookie{Name: cookie, Value: v, Path: "/", HttpOnly: true, Secure: w.secure, SameSite: http.SameSiteLaxMode, MaxAge: age})
}

func firstPage(v *books.Viewer) string {
	if v.Side == "agency" && len(v.Agencies) == 1 {
		return "/a/" + v.Agencies[0] + "/"
	}
	return "/clients"
}

func (w *server) home(r http.ResponseWriter, q *http.Request) {
	v, err := w.who(q)
	if err != nil {
		w.fail(r, q, nil, nil, err)
		return
	}
	if v != nil {
		http.Redirect(r, q, firstPage(v), http.StatusSeeOther)
		return
	}
	p := page{Title: "Sign in", Form: url.Values{}}
	if q.URL.Query().Has("out") {
		p.Done = "You are signed out."
	}
	w.show(r, 200, "signin", p)
}

func (w *server) signIn(r http.ResponseWriter, q *http.Request) {
	q.Body = http.MaxBytesReader(r, q.Body, 1<<14)
	if err := q.ParseForm(); err != nil || !keepable(q.PostForm) {
		w.fail(r, q, nil, nil, &books.Problem{Status: 400, Text: "That form could not be read."})
		return
	}
	token, err := w.s.SignIn(q.Context(), q.PostForm.Get("email"), q.PostForm.Get("password"), q.PostForm.Get("code"))
	var pr *books.Problem
	if errors.As(err, &pr) {
		w.show(r, pr.Status, "signin", page{Title: "Sign in", Err: pr.Text, Form: url.Values{"email": {q.PostForm.Get("email")}}})
		return
	}
	if err != nil {
		w.fail(r, q, nil, nil, err)
		return
	}
	w.setCookie(r, token, 0)
	http.Redirect(r, q, "/", http.StatusSeeOther)
}

func (w *server) signOut(r http.ResponseWriter, q *http.Request) {
	if c, err := q.Cookie(cookie); err == nil {
		if err := w.s.SignOut(q.Context(), c.Value); err != nil {
			w.fail(r, q, nil, nil, err)
			return
		}
	}
	w.setCookie(r, "", -1)
	http.Redirect(r, q, "/?out", http.StatusSeeOther)
}

func (w *server) fail(r http.ResponseWriter, q *http.Request, v *books.Viewer, a *books.Agency, err error) {
	var pr *books.Problem
	if !errors.As(err, &pr) {
		if q.Context().Err() == nil {
			slog.Error("request", "path", q.URL.Path, "error", err)
		}
		pr = &books.Problem{Status: 503, Text: "The system did not answer. Nothing was changed. Try again in a minute."}
	}
	w.show(r, pr.Status, "problem", page{V: v, Agency: a, Title: "That did not work", Err: pr.Text})
}

// visit is one signed-in person opening one page of one agency.
type visit struct {
	r http.ResponseWriter
	q *http.Request
	v *books.Viewer
	a *books.Agency
}

func (x *visit) ctx() context.Context { return x.q.Context() }
func (x *visit) id() string           { return x.q.PathValue("id") }

// agencyPage lets a person in only to an agency of theirs. Everything behind it
// checks the role again, and the database checks the agency a third time.
func (w *server) agencyPage(f func(*visit) error) http.HandlerFunc {
	return func(r http.ResponseWriter, q *http.Request) {
		v, err := w.who(q)
		if err != nil {
			w.fail(r, q, nil, nil, err)
			return
		}
		if v == nil {
			http.Redirect(r, q, "/", http.StatusSeeOther)
			return
		}
		x := &visit{r: r, q: q, v: v}
		id := q.PathValue("agency")
		if !v.Can(id, "see") {
			w.fail(r, q, v, nil, books.ErrNotFound)
			return
		}
		if x.a, err = w.s.Agency(q.Context(), id); err != nil {
			w.fail(r, q, v, nil, err)
			return
		}
		if q.Method == http.MethodPost {
			q.Body = http.MaxBytesReader(r, q.Body, books.MaxFile+1<<20)
			if err := q.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
				var big *http.MaxBytesError
				text := "That form could not be read. Try again."
				if errors.As(err, &big) {
					text = "That file is over 20 MB. Scan it in black and white, or send it in parts."
				}
				w.fail(r, q, v, x.a, &books.Problem{Status: 400, Text: text})
				return
			}
			if q.MultipartForm != nil {
				defer q.MultipartForm.RemoveAll() //nolint:errcheck // only temporary files
			}
			if !keepable(q.Form) {
				w.fail(r, q, v, x.a, &books.Problem{Status: 400, Text: "That form has characters in it that cannot be saved. Take them out and try again."})
				return
			}
		}
		if err := f(x); err != nil {
			w.fail(r, q, v, x.a, err)
		}
	}
}

func (w *server) put(x *visit, name, at, title string, d any) error {
	p := page{V: x.v, Agency: x.a, At: at, Title: title, D: d, Form: x.q.URL.Query()}
	p.Done = map[string]string{"sent": "We have it. We will look at it and tell you if something is wrong.", "asked": "Asked.", "accepted": "Accepted.", "back": "Sent back to the agency.",
		"cancelled": "Request cancelled.", "saved": "Saved.", "proposed": "Saved. Someone else has to approve it.", "approved": "Approved.", "dropped": "Dropped."}[x.q.URL.Query().Get("done")]
	w.show(x.r, 200, name, p)
	return nil
}

func (x *visit) back(path, done string) error {
	http.Redirect(x.r, x.q, "/a/"+x.a.ID+path+"?done="+done, http.StatusSeeOther)
	return nil
}

func (w *server) clients(r http.ResponseWriter, q *http.Request) {
	v, err := w.who(q)
	if err != nil {
		w.fail(r, q, nil, nil, err)
		return
	}
	if v == nil {
		http.Redirect(r, q, "/", http.StatusSeeOther)
		return
	}
	type totals struct {
		Missing, Sent, Late, Drafts, Trips int
		Collected, Owed                    int64
	}
	d := struct {
		Rows []*books.Overview
		Sum  totals
	}{}
	for _, id := range v.Agencies {
		o, err := w.s.Overview(q.Context(), v, id)
		if err != nil {
			w.fail(r, q, v, nil, err)
			return
		}
		d.Rows = append(d.Rows, o)
		d.Sum.Missing, d.Sum.Sent, d.Sum.Late, d.Sum.Drafts, d.Sum.Trips = d.Sum.Missing+o.Missing, d.Sum.Sent+o.PapersSent, d.Sum.Late+o.PapersLate, d.Sum.Drafts+o.Drafts, d.Sum.Trips+o.Trips
		if o.SoFar != nil {
			d.Sum.Collected += o.SoFar.CollectedCents
		}
		d.Sum.Owed += o.OwedUs
	}
	worst(d.Rows)
	w.show(r, 200, "clients", page{V: v, At: "clients", Title: "Agencies", D: d})
}

func (w *server) overview(x *visit) error {
	o, err := w.s.Overview(x.ctx(), x.v, x.a.ID)
	if err != nil {
		return err
	}
	papers, err := w.s.Papers(x.ctx(), x.v, x.a.ID)
	if err != nil {
		return err
	}
	open := []books.Paper{}
	want := "sent"
	if x.v.Side == "agency" {
		want = "open"
	}
	for _, p := range papers {
		if p.Status == want && len(open) < 8 {
			open = append(open, p)
		}
	}
	trips, _, err := w.s.Trips(x.ctx(), x.v, x.a.ID, books.Search{})
	if err != nil {
		return err
	}
	return w.put(x, "overview", "overview", x.a.Name, struct {
		O     *books.Overview
		Open  []books.Paper
		Trips []books.TripLine
	}{o, open, trips[:min(8, len(trips))]})
}

func (w *server) trips(x *visit) error {
	f := x.q.URL.Query()
	n, _ := strconv.Atoi(f.Get("page"))
	s := books.Search{Text: strings.TrimSpace(f.Get("q")), Status: f.Get("status"), From: f.Get("from"), To: f.Get("to"), Page: n}
	l, total, err := w.s.Trips(x.ctx(), x.v, x.a.ID, s)
	if err != nil {
		return err
	}
	link := func(p int) string {
		q := url.Values{}
		for _, k := range []string{"q", "status", "from", "to"} {
			if f.Get(k) != "" {
				q.Set(k, f.Get(k))
			}
		}
		q.Set("page", strconv.Itoa(p))
		return "?" + q.Encode()
	}
	d := struct {
		Trips       []books.TripLine
		Total       int
		First, Last int
		Prev, Next  string
	}{Trips: l, Total: total, First: n*books.PageSize + 1, Last: n*books.PageSize + len(l)}
	if n > 0 {
		d.Prev = link(n - 1)
	}
	if d.Last < total {
		d.Next = link(n + 1)
	}
	return w.put(x, "trips", "trips", "Trips", d)
}

func (w *server) trip(x *visit) error {
	p, err := w.s.Trip(x.ctx(), x.v, x.a.ID, x.id())
	if err != nil {
		return err
	}
	return w.put(x, "trip", "trips", p.Trip.Patient, p)
}

func (w *server) papers(x *visit) error {
	l, err := w.s.Papers(x.ctx(), x.v, x.a.ID)
	if err != nil {
		return err
	}
	d := map[string][]books.Paper{}
	for _, p := range l {
		k := p.Status
		if k == "cancelled" {
			k = "accepted"
		}
		if k != "accepted" || len(d[k]) < 50 {
			d[k] = append(d[k], p)
		}
	}
	return w.put(x, "papers", "papers", "Papers", d)
}

func (w *server) askPaper(x *visit) error {
	f := x.q.PostForm
	err := w.s.AskPaper(x.ctx(), x.v, x.a.ID, books.Request{TripID: f.Get("trip_id"), RunID: f.Get("run_id"), Kind: f.Get("kind"), Why: strings.TrimSpace(f.Get("why"))})
	if err != nil {
		return err
	}
	if f.Get("run_id") != "" {
		return x.back("/runs", "asked")
	}
	return x.back("/trips/"+url.PathEscape(f.Get("trip_id")), "asked")
}

func (w *server) paper(x *visit) error {
	p, l, err := w.s.PaperPage(x.ctx(), x.v, x.a.ID, x.id())
	if err != nil {
		return err
	}
	return w.put(x, "paper", "papers", books.PaperWords[p.Kind], struct {
		P     *books.Paper
		Files []books.FileInfo
	}{p, l})
}

func (w *server) sendPaper(x *visit) error {
	f, h, err := x.q.FormFile("file")
	if err != nil {
		return &books.Problem{Status: 400, Text: "Choose a file to send."}
	}
	defer f.Close() //nolint:errcheck // only read
	b, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	if err := w.s.SendPaper(x.ctx(), x.v, x.a.ID, x.id(), h.Filename, strings.TrimSpace(x.q.PostFormValue("note")), b); err != nil {
		return err
	}
	return x.back("/papers/"+url.PathEscape(x.id()), "sent")
}

func (w *server) decidePaper(x *visit) error {
	var err error
	done := map[string]string{"accept": "accepted", "back": "back", "cancel": "cancelled"}[x.q.PostForm.Get("do")]
	switch done {
	case "accepted":
		err = w.s.DecidePaper(x.ctx(), x.v, x.a.ID, x.id(), true, "")
	case "back":
		err = w.s.DecidePaper(x.ctx(), x.v, x.a.ID, x.id(), false, strings.TrimSpace(x.q.PostForm.Get("note")))
	case "cancelled":
		err = w.s.CancelPaper(x.ctx(), x.v, x.a.ID, x.id())
	default:
		err = &books.Problem{Status: 400, Text: "Pick what to do with it."}
	}
	if err != nil {
		return err
	}
	return x.back("/papers", done)
}

func (w *server) file(x *visit) error {
	f, b, err := w.s.OpenFile(x.ctx(), x.v, x.a.ID, x.id())
	if err != nil {
		return err
	}
	x.r.Header().Set("Content-Type", f.Type)
	x.r.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
	x.r.Write(b) //nolint:errcheck // the reader has gone away
	return nil
}

func (w *server) runs(x *visit) error {
	f := x.q.URL.Query()
	loc, err := time.LoadLocation(x.a.Timezone)
	if err != nil {
		return err
	}
	now := w.s.Clock().In(loc)
	days, _ := strconv.Atoi(f.Get("days"))
	from := "2000-01-01"
	if days < 1 || days > 5000 {
		days = 0 // any date, so an old one cannot drop out of sight
	} else {
		from = now.AddDate(0, 0, -days).Format(time.DateOnly)
	}
	c, err := w.s.Runs(x.ctx(), x.v, x.a.ID, from, now.Format(time.DateOnly))
	if err != nil {
		return err
	}
	show := f.Get("show")
	if show == "" {
		show = "missing"
	}
	list := []books.RunState{}
	for _, r := range c.Runs {
		if (show == "all" || r.State == show) && len(list) < 300 {
			list = append(list, r)
		}
	}
	return w.put(x, "runs", "runs", "Dispatch check", struct {
		C    *books.RunCheck
		List []books.RunState
		Show string
		Days int
	}{c, list, show, days})
}

func (w *server) explainRun(x *visit) error {
	if err := w.s.ExplainRun(x.ctx(), x.v, x.a.ID, x.id(), strings.TrimSpace(x.q.PostForm.Get("reason"))); err != nil {
		return err
	}
	return x.back("/runs", "saved")
}

func (w *server) statements(x *visit) error {
	l, err := w.s.Statements(x.ctx(), x.v, x.a.ID)
	if err != nil {
		return err
	}
	now, err := w.s.SoFar(x.ctx(), x.v, x.a.ID)
	if err != nil {
		return err
	}
	return w.put(x, "statements", "statements", "Monthly statements", struct {
		List []books.StatementLine
		Now  *books.Statement
	}{l, now})
}

var moveOrder = []string{"charge", "contractual", "payer_payment", "patient_payment", "written_off", "collections"}

type move struct {
	Kind  string
	Cents int64
}

func moves(st *books.Statement) (out []move) {
	for _, k := range moveOrder {
		n := st.Moves[k]
		if k != "charge" {
			n = -n
		}
		if n != 0 || k == "charge" {
			out = append(out, move{k, n})
		}
	}
	return
}

func (w *server) statement(x *visit) error {
	var st *books.Statement
	var err error
	open := x.id() == "now"
	if open {
		st, err = w.s.SoFar(x.ctx(), x.v, x.a.ID)
	} else {
		st, err = w.s.Statement(x.ctx(), x.v, x.a.ID, x.id())
	}
	if err != nil {
		return err
	}
	return w.put(x, "statement", "statements", months(st.Month), struct {
		S     *books.Statement
		Moves []move
		Open  bool
	}{st, moves(st), open})
}

// safeCell keeps a spreadsheet from running text that starts like a formula.
func safeCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func (w *server) statementCSV(x *visit) error {
	st, err := w.s.Statement(x.ctx(), x.v, x.a.ID, x.id())
	if err != nil {
		return err
	}
	var b bytes.Buffer
	c := csv.NewWriter(&b)
	amount := func(n int64) string {
		s := ""
		if n < 0 {
			s, n = "-", -n
		}
		return fmt.Sprintf("%s%d.%02d", s, n/100, n%100)
	}
	row := func(a ...string) { c.Write(a) } //nolint:errcheck // a buffer never fails
	row(safeCell(st.AgencyName), st.Month)
	row("Open balance at the start", amount(st.OpeningCents))
	for _, m := range moves(st) {
		row(kindWords[m.Kind], amount(m.Cents))
	}
	row("Open balance at the end", amount(st.ClosingCents))
	row("Collected", amount(st.CollectedCents))
	row("Interest and other payer adjustments", amount(st.AdjustmentCents))
	row("")
	row("Payer", "Trips billed", "Charged", "Collected")
	for _, p := range st.ByPayer {
		row(books.PayerKinds[p.PayerKind], strconv.Itoa(p.TripsBilled), amount(p.ChargeCents), amount(p.CollectedCents))
	}
	c.Flush()
	x.r.Header().Set("Content-Type", "text/csv; charset=utf-8")
	x.r.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": x.a.ID + "-" + st.Month + ".csv"}))
	x.r.Write(b.Bytes()) //nolint:errcheck // the reader has gone away
	return nil
}

func (w *server) invoices(x *visit) error {
	l, err := w.s.Invoices(x.ctx(), x.v, x.a.ID)
	if err != nil {
		return err
	}
	return w.put(x, "invoices", "invoices", "Invoices", l)
}

func (w *server) invoice(x *visit) error {
	i, paid, credits, err := w.s.Invoice(x.ctx(), x.v, x.a.ID, x.id())
	if err != nil {
		return err
	}
	return w.put(x, "invoice", "invoices", "Invoice", struct {
		I       *books.Invoice
		Paid    []books.Receipt
		Credits []books.Invoice
	}{i, paid, credits})
}

// cents reads an amount a person typed, such as 1,250.5 or $12.
func cents(s string) (int64, error) {
	s = strings.NewReplacer("$", "", ",", "", " ", "").Replace(s)
	a, b, _ := strings.Cut(s, ".")
	n, err := strconv.ParseUint(a, 10, 40)
	if err != nil || len(b) > 2 {
		return 0, &books.Problem{Status: 400, Code: "bad_amount", Text: "Write the amount in dollars, such as 125.50."}
	}
	c, err := strconv.ParseUint((b + "00")[:2], 10, 8)
	if err != nil {
		return 0, &books.Problem{Status: 400, Code: "bad_amount", Text: "Write the amount in dollars, such as 125.50."}
	}
	return int64(n)*100 + int64(c), nil
}

func (w *server) actInvoice(x *visit) error {
	f, id := x.q.PostForm, x.id()
	to, done := "/invoices/"+url.PathEscape(id), "saved"
	switch f.Get("do") {
	case "approve":
		if _, err := w.s.Approve(x.ctx(), x.v, x.a.ID, id); err != nil {
			return err
		}
		done = "approved"
	case "receive", "credit":
		n, err := cents(f.Get("amount"))
		if err != nil {
			return err
		}
		if f.Get("do") == "credit" {
			err, done = w.s.Credit(x.ctx(), x.v, x.a.ID, id, n, strings.TrimSpace(f.Get("why"))), "proposed"
		} else {
			err = w.s.Receive(x.ctx(), x.v, x.a.ID, id, f.Get("date"), n, strings.TrimSpace(f.Get("reference")))
		}
		if err != nil {
			return err
		}
	case "drop":
		if err := w.s.DropCredit(x.ctx(), x.v, x.a.ID, id); err != nil {
			return err
		}
		to, done = "/invoices", "dropped"
	default:
		return &books.Problem{Status: 400, Text: "Pick what to do."}
	}
	return x.back(to, done)
}

func (w *server) contracts(x *visit) error {
	if !x.v.Can(x.a.ID, "money") {
		return books.ErrNotAllowed
	}
	l, err := w.s.Contracts(x.ctx(), x.a.ID)
	if err != nil {
		return err
	}
	return w.put(x, "contracts", "contracts", "Contract", l)
}

// readTerms turns the form's one line for each payer into fees, joining payers with the same fee.
func readTerms(f url.Values) (t books.Terms, err error) {
	t.MoneyGoesTo = f.Get("money_goes_to")
	if t.MinimumCents, err = cents(f.Get("minimum")); err != nil {
		return
	}
	if t.DueDays, err = strconv.Atoi(strings.TrimSpace(f.Get("due_days"))); err != nil {
		return t, &books.Problem{Status: 400, Text: "Write the time to pay as a number of days."}
	}
	at := map[string]int{}
	for _, k := range books.Kinds {
		fee := books.Fee{Type: f.Get("type_" + k)}
		if fee.Type == "percent" || fee.Type == "per_trip" {
			n, err := cents(f.Get("amount_" + k))
			if err != nil {
				return t, &books.Problem{Status: 400, Text: "Write the fee for " + books.PayerKinds[k] + " as a number, such as 6 or 32.50."}
			}
			if fee.Type == "percent" {
				fee.Bps = n // 6.25 percent is 625 of a hundredth of a percent
			} else {
				fee.Cents = n
			}
		}
		key := fmt.Sprint(fee.Type, fee.Bps, fee.Cents)
		i, ok := at[key]
		if !ok {
			i = len(t.Fees)
			at[key] = i
			t.Fees = append(t.Fees, fee)
		}
		t.Fees[i].PayerKinds = append(t.Fees[i].PayerKinds, k)
	}
	return
}

func (w *server) propose(x *visit) error {
	t, err := readTerms(x.q.PostForm)
	if err != nil {
		return err
	}
	if _, err := w.s.ProposeContract(x.ctx(), x.v, x.a.ID, x.q.PostForm.Get("starts"), t); err != nil {
		return err
	}
	return x.back("/contracts", "proposed")
}

func (w *server) decideContract(x *visit) error {
	yes := x.q.PostForm.Get("do") == "approve"
	if !yes && x.q.PostForm.Get("do") != "drop" {
		return &books.Problem{Status: 400, Text: "Pick what to do."}
	}
	if err := w.s.DecideContract(x.ctx(), x.v, x.a.ID, x.id(), yes); err != nil {
		return err
	}
	return x.back("/contracts", map[bool]string{true: "approved", false: "dropped"}[yes])
}

func (w *server) log(x *visit) error {
	l, err := w.s.Log(x.ctx(), x.v, x.a.ID)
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
		answer(r, 200, map[string]any{"ok": true, "mode": "test"})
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
			var pr *books.Problem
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
			return nil, &books.Problem{Status: 400, Code: "too_big", Text: "The message could not be read, or it is over 32 MB."}
		}
		f, err := books.ReadFeed(raw)
		if err != nil {
			return nil, err
		}
		if f.AgencyID != agency {
			return nil, &books.Problem{Status: 403, Code: "wrong_agency", Text: "This key belongs to another agency."}
		}
		return w.s.Take(q.Context(), f)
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
	m.HandleFunc("GET /v1/statements/{month}", keyed(func(q *http.Request, agency string) (any, error) {
		return w.s.KeyStatement(q.Context(), agency, q.PathValue("month"))
	}))
}
