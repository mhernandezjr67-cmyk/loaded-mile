// Package web shows what a ride costs to an agency's managers, and talks JSON with the other parts.
package web

import (
	"bytes"
	"cmp"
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

	"loadedmile/costs/calc"
	"loadedmile/costs/desk"
	"loadedmile/costs/pass"
)

//go:embed templates/*.html static/*
var files embed.FS

// Part is this part's name at the gate.
const Part = "costs"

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

func day(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return "Not known"
	}
	return t.Format("January 2, 2006")
}

func month(m string) string {
	t, err := time.Parse("2006-01", m)
	if err != nil {
		return m
	}
	return t.Format("January 2006")
}

var verdictWords = map[string]string{calc.Loses: "Loses money", calc.Helps: "Helps, below its share", calc.Earns: "Carries its share", calc.TooFew: "Too few to say"}

func state(m *desk.Month) string {
	switch m.State {
	case desk.Good:
		return "Approved"
	case desk.Changed:
		return "Changed since it was approved"
	case desk.Asking:
		if n := m.Open(); n > 1 {
			return fmt.Sprintf("%d questions", n)
		}
		return "1 question"
	case desk.Ready:
		return "Ready to approve"
	}
	return "Not over yet"
}

// bar is a drawn line, as long as its share. The page has the number beside it.
func bar(part, all int64) template.HTML {
	w := int64(0)
	if all > 0 {
		w = min(100, max(0, part*100/all))
	}
	return template.HTML(fmt.Sprintf(`<svg class="bar" viewBox="0 0 100 4" preserveAspectRatio="none" aria-hidden="true"><rect class="back" width="100" height="4"/><rect width="%d" height="4"/></svg>`, w)) //nolint:gosec // only a number goes in
}

// norm says what others of the same kind spend, as Medicare's advisers published it.
func norm(y *desk.Year) string {
	m := map[string]string{"for_profit": "$563 for companies", "nonprofit": "$830 for nonprofits", "government": "$1,626 for government agencies"}[y.Agency.Owner]
	if m == "" {
		return ""
	}
	return "For comparison: in 2022 and 2023 a ride cost " + m + " on average, in dollars of 2022. Small agencies are far above that, and big ones below."
}

func tenths(n int64) string { return fmt.Sprintf("%d.%d", n/10, n%10) }

// New builds the handler. With keys, only requests with a pass from the sign-in in front get in.
// demo, only for a computer of one's own, lists made-up people to pick from instead. key is for
// other programs; without 24 letters or more their addresses stay shut.
func New(s *desk.Service, keys pass.Keys, demo []*desk.Who, key string) http.Handler {
	w := &server{s: s, keys: keys, demo: demo, pages: map[string]*template.Template{}}
	level := func(l string) string {
		if x := calc.LevelWords[l]; x != "" {
			return x
		}
		return l
	}
	funcs := template.FuncMap{
		"day": day, "month": month, "money": desk.Dollars, "hours": desk.Hours, "kind": desk.Words, "state": state, "bar": bar, "norm": norm, "tenths": tenths, "level": level,
		"verdict": func(v string) string { return verdictWords[v] }, "avg": calc.Avg, "kinds": func() []calc.Kind { return calc.Kinds }, "incomes": func() []calc.Kind { return calc.Incomes }, "levels": func() []string { return calc.Levels },
		"partWords": func() []string { return calc.PartWords[:] },
		"part":      func(c any, i int) int64 { return costOf(c).Part[i] }, "gone": func(c any, i int) int64 { return costOf(c).Gone[i] },
		"percent": func(bps int64) string { return fmt.Sprintf("%d%%", (bps+50)/100) },
		"prev":    func(m string) string { return desk.Months(m, -1) }, "next": func(m string) string { return desk.Months(m, 1) },
		"last": func(l []*desk.Month) *desk.Month { return l[len(l)-1] }, "back": func(l []*desk.Month) []*desk.Month { l = slices.Clone(l); slices.Reverse(l); return l },
		"before": func(l []*desk.Month) string { return desk.Months(l[0].Month, -1) },
		"sub":    func(a, b int) int { return a - b }, "add": func(a, b int) int { return a + b }, "sub64": func(a, b int64) int64 { return a - b }, "add64": func(a, b int64) int64 { return a + b }, "neg": func(a int64) int64 { return -a },
		"label": func(what, name string) string {
			if what == "level" {
				return level(name)
			}
			return name
		},
		"todo": func(y *desk.Year) (n int) {
			for _, m := range y.Months {
				if m.State != desk.Good && m.State != desk.Running && len(m.In.Calls) > 0 {
					n++
				}
			}
			return n
		},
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
	}
	for _, name := range []string{"people", "list", "year", "month", "rides", "ride", "offer", "prices", "groups", "log", "problem"} {
		w.pages[name] = template.Must(template.New("layout.html").Funcs(funcs).ParseFS(files, "templates/layout.html", "templates/"+name+".html"))
	}
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", w.list)
	m.HandleFunc("POST /person", w.pickPerson)
	for path, f := range map[string]func(*visit) error{
		"GET /a/{agency}": w.year, "GET /a/{agency}/m/{month}": w.month, "POST /a/{agency}/m/{month}/costs": w.add, "POST /a/{agency}/m/{month}/file": w.file,
		"POST /a/{agency}/m/{month}/undo": w.undo, "POST /a/{agency}/m/{month}/restore": w.restore, "POST /a/{agency}/m/{month}/answer": w.answer, "POST /a/{agency}/m/{month}/approve": w.approve,
		"GET /a/{agency}/by/{what}": w.rides, "GET /a/{agency}/rides/{trip}": w.ride, "GET /a/{agency}/offer": w.offer, "GET /a/{agency}/prices": w.prices, "GET /a/{agency}/groups": w.groups, "GET /a/{agency}/log": w.log,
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

func costOf(c any) *calc.Cost {
	switch x := c.(type) {
	case *calc.Cost:
		return x
	case calc.Cost:
		return &x
	}
	return &calc.Cost{}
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

// from turns what the sign-in lets a person do into what this part knows. Costs show what an
// agency pays its people, so only those who manage an agency's people see them.
func from(p *pass.Pass) *desk.Who {
	if p == nil {
		return nil
	}
	who := &desk.Who{ID: p.UserID, Name: p.Name}
	for agency, may := range p.May {
		if slices.Contains(may, "people.manage") {
			who.Agencies = append(who.Agencies, agency)
		}
	}
	return who
}

const demoCookie = "lm_costs_demo"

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

func problem(q *http.Request, err error) *desk.Problem {
	var pr *desk.Problem
	if !errors.As(err, &pr) {
		if q.Context().Err() == nil {
			slog.Error("request", "path", q.URL.Path, "error", err)
		}
		pr = &desk.Problem{Status: 503, Code: "try_again", Text: "The system did not answer. Nothing was changed. Try again in a minute."}
	}
	return pr
}

func (w *server) fail(r http.ResponseWriter, q *http.Request, who *desk.Who, err error) {
	pr := problem(q, err)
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
			err := q.ParseForm()
			if err == nil && strings.HasPrefix(q.Header.Get("Content-Type"), "multipart/") {
				err = q.ParseMultipartForm(4 << 20)
			}
			if err != nil || !keepable(q.PostForm) {
				w.fail(r, q, who, wrong("That form could not be read, or it has characters in it that cannot be saved. A file may have 4 MB."))
				return
			}
		}
		if err := f(&visit{r, q, who}); err != nil {
			w.fail(r, q, who, err)
		}
	}
}

func wrong(text string) error { return &desk.Problem{Status: 400, Code: "bad_form", Text: text} }

var doneWords = map[string]string{"saved": "Saved.", "file": "The costs in the file were taken in.", "undone": "Taken back.", "restored": "It counts again.", "answered": "Saved.", "approved": "Approved."}

func (w *server) put(x *visit, name, title string, d any) error {
	w.show(x.r, 200, name, page{W: x.w, Title: title, D: d, Demo: w.demo, Done: doneWords[x.q.URL.Query().Get("done")]})
	return nil
}

func (x *visit) back(done string) error {
	http.Redirect(x.r, x.q, "/a/"+url.PathEscape(x.id())+"/m/"+url.PathEscape(x.q.PathValue("month"))+"?done="+done, http.StatusSeeOther)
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
	all, err := w.s.Agencies(q.Context())
	var l []*desk.Year
	for _, a := range all {
		if err != nil || !who.Can(a.ID) {
			continue
		}
		var y *desk.Year
		y, err = w.s.Year(q.Context(), who, a.ID, "")
		l = append(l, y)
	}
	if err != nil {
		w.fail(r, q, who, err)
		return
	}
	w.show(r, 200, "list", page{W: who, Title: "What a ride costs", D: l, Demo: w.demo})
}

func (w *server) year(x *visit) error {
	y, err := w.s.Year(x.q.Context(), x.w, x.id(), x.q.URL.Query().Get("to"))
	if err != nil {
		return err
	}
	l, err := w.s.Sources(x.q.Context(), x.id())
	if err != nil {
		return err
	}
	return w.put(x, "year", y.Agency.Name, map[string]any{"Y": y, "Sources": l})
}

type shownLine struct {
	L     desk.Line
	Part  int64
	Whole string // how it is a part of something bigger
	Gone  bool
}

type monthPage struct {
	A     *desk.Agency
	M     *desk.Month
	Lines []shownLine
	F     url.Values
	Once  string // so that a form sent twice counts once
}

func (w *server) monthPage(x *visit, f url.Values) (*monthPage, error) {
	m, a, err := w.s.Of(x.q.Context(), x.w, x.id(), x.q.PathValue("month"))
	if err != nil {
		return nil, err
	}
	d := &monthPage{A: a, M: m, F: f, Once: cmp.Or(f.Get("once"), desk.Once())}
	for _, l := range m.Lines {
		s := shownLine{L: l, Part: m.Part[l.ID], Gone: l.UndoneBy != nil}
		if s.Gone {
			s.Part = l.Cents
		}
		if l.Months > 1 || l.Share() != 10000 {
			s.Whole = "Of " + desk.Dollars(l.Cents)
			if l.Months > 1 {
				s.Whole += fmt.Sprintf(" for %d months from %s", l.Months, month(l.First))
			}
			if l.Share() != 10000 {
				s.Whole += fmt.Sprintf(", %s%% for ambulances", strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", float64(l.Share())/100), "0"), "."))
			}
			s.Whole += "."
		}
		d.Lines = append(d.Lines, s)
	}
	slices.SortStableFunc(d.Lines, func(a, b shownLine) int { return order(a.L.Kind) - order(b.L.Kind) })
	return d, nil
}

func order(kind string) int {
	if i := slices.IndexFunc(calc.Kinds, func(k calc.Kind) bool { return k.Key == kind }); i >= 0 {
		return i
	}
	return 100 + slices.IndexFunc(calc.Incomes, func(k calc.Kind) bool { return k.Key == kind })
}

func (w *server) month(x *visit) error {
	d, err := w.monthPage(x, url.Values{})
	if err != nil {
		return err
	}
	return w.put(x, "month", month(d.M.Month)+", "+d.A.Name, d)
}

// again shows the month with what was typed, and what is wrong with it.
func (w *server) again(x *visit, err error) error {
	var pr *desk.Problem
	if !errors.As(err, &pr) || pr.Status == 404 {
		return err
	}
	d, e := w.monthPage(x, x.q.PostForm)
	if e != nil {
		return e
	}
	w.show(x.r, pr.Status, "month", page{W: x.w, Title: "That did not work", Err: pr.Text, D: d, Demo: w.demo})
	return nil
}

func (w *server) add(x *visit) error {
	if !x.w.Can(x.id()) {
		return desk.ErrNotFound
	}
	l := desk.Line{Kind: x.form("kind"), Pool: x.form("pool"), First: x.q.PathValue("month"), Note: x.form("note"), Months: 1}
	var err error
	if l.Cents, err = desk.Cents(x.form("amount")); err != nil {
		return w.again(x, wrong(upper(err.Error())+"."))
	}
	if v := x.form("months"); v != "" {
		if l.Months, err = strconv.Atoi(v); err != nil || l.Months < 1 {
			return w.again(x, wrong("The number of months must be a whole number from 1 to 600."))
		}
	}
	if v := strings.TrimSuffix(x.form("share"), "%"); v != "" {
		c, err := desk.Cents(v)
		if err != nil || c < 0 || c > 10000 {
			return w.again(x, wrong("The percent for ambulances must be 0 to 100."))
		}
		l.ShareBps = new(int(c))
	}
	if err := w.s.AddLines(x.q.Context(), x.w, x.id(), "typed", x.form("once"), []desk.Line{l}); err != nil {
		return w.again(x, err)
	}
	return x.back("saved")
}

func upper(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func (w *server) file(x *visit) error {
	if !x.w.Can(x.id()) {
		return desk.ErrNotFound
	}
	f, _, err := x.q.FormFile("file")
	if err != nil {
		return w.again(x, wrong("Pick a file first."))
	}
	defer f.Close() //nolint:errcheck // it was only read
	l, err := desk.ReadFile(f)
	if err == nil {
		err = w.s.AddLines(x.q.Context(), x.w, x.id(), "file", x.form("once"), l)
	}
	if err != nil {
		return w.again(x, err)
	}
	return x.back("file")
}

func (w *server) undo(x *visit) error {
	if err := w.s.Undo(x.q.Context(), x.w, x.id(), x.form("cost"), x.form("why")); err != nil {
		return w.again(x, err)
	}
	return x.back("undone")
}

func (w *server) restore(x *visit) error {
	if err := w.s.Restore(x.q.Context(), x.w, x.id(), x.form("cost")); err != nil {
		return w.again(x, err)
	}
	return x.back("restored")
}

func (w *server) answer(x *visit) error {
	if err := w.s.Answer(x.q.Context(), x.w, x.id(), x.q.PathValue("month"), x.q.PostForm.Get("question"), x.form("answer")); err != nil {
		return w.again(x, err)
	}
	return x.back("answered")
}

func (w *server) approve(x *visit) error {
	if err := w.s.Approve(x.q.Context(), x.w, x.id(), x.q.PathValue("month"), x.form("seen")); err != nil {
		return w.again(x, err)
	}
	return x.back("approved")
}

const shown = 200

func (w *server) rides(x *visit) error {
	what, name := x.q.PathValue("what"), x.q.URL.Query().Get("name")
	y, err := w.s.Year(x.q.Context(), x.w, x.id(), "")
	if err != nil {
		return err
	}
	l := y.Rides(what, name)
	if len(l) == 0 {
		return desk.ErrNotFound
	}
	n := len(l)
	return w.put(x, "rides", "Rides", map[string]any{"A": y.Agency, "What": what, "Name": name, "All": n, "Rides": l[:min(n, shown)]})
}

func (w *server) ride(x *visit) error {
	r, a, err := w.s.Ride(x.q.Context(), x.w, x.id(), x.q.PathValue("trip"))
	if err != nil {
		return err
	}
	return w.put(x, "ride", "Trip "+r.Trip.ID, map[string]any{"A": a, "R": r})
}

func (w *server) offer(x *visit) error {
	y, err := w.s.Year(x.q.Context(), x.w, x.id(), "")
	if err != nil {
		return err
	}
	f := x.q.URL.Query()
	d := map[string]any{"Y": y, "F": f}
	if !f.Has("rides") {
		f.Set("level", "A0428")
		return w.put(x, "offer", "Try out a price", d)
	}
	o, err := readOffer(f)
	if err == nil {
		var a *calc.Answer
		if a, err = y.Weigh(o); err == nil {
			d["X"] = a
			return w.put(x, "offer", "Try out a price", d)
		}
	}
	pr := problem(x.q, err)
	w.show(x.r, pr.Status, "offer", page{W: x.w, Title: "Try out a price", Err: pr.Text, D: d, Demo: w.demo})
	return nil
}

func readOffer(f url.Values) (*calc.Offer, error) {
	o := &calc.Offer{Level: f.Get("level"), Pool: f.Get("pool")}
	var err error
	if o.Rides, err = strconv.Atoi(strings.TrimSpace(f.Get("rides"))); err != nil {
		return nil, wrong("The number of rides must be a whole number.")
	}
	if o.Minutes, err = strconv.ParseInt(strings.TrimSpace(f.Get("minutes")), 10, 64); err != nil {
		return nil, wrong("The minutes must be a whole number.")
	}
	for _, v := range []struct {
		name, words string
		to          *int64
	}{{"miles", "miles with the patient", &o.Miles}, {"empty", "miles without", &o.Empty}, {"base", "price a ride", &o.Base}, {"mile", "price a mile", &o.Mile}} {
		c, err := desk.Cents(f.Get(v.name))
		if err != nil {
			return nil, wrong("The " + v.words + " must be a number, such as 12.5.")
		}
		if *v.to = c; v.name == "miles" || v.name == "empty" {
			*v.to = (c + 5) / 10 // tenths of a mile
		}
	}
	return o, nil
}

func (w *server) prices(x *visit) error {
	y, err := w.s.Year(x.q.Context(), x.w, x.id(), "")
	if err != nil {
		return err
	}
	sent, err := w.s.Sent(x.q.Context(), x.id())
	if err != nil {
		return err
	}
	return w.put(x, "prices", "The lowest prices", map[string]any{"Y": y, "Sent": sent})
}

var groupWords = map[string]string{"labor_response": "People on the ambulance", "labor_other": "Other people", "facilities": "Buildings", "vehicles": "Vehicles", "equipment": "Equipment", "supplies": "Supplies", "other": "Other costs"}

type groupRow struct {
	Group, What string
	Cents       int64
	Sum         bool
}

func (w *server) groups(x *visit) error {
	y, err := w.s.Year(x.q.Context(), x.w, x.id(), "")
	if err != nil {
		return err
	}
	sum := map[string]int64{}
	miles := int64(0)
	for _, m := range y.Used {
		for id, c := range m.Part {
			i := slices.IndexFunc(m.Lines, func(l desk.Line) bool { return l.ID == id })
			sum[m.Lines[i].Kind] += c
		}
		for _, c := range m.In.Calls {
			miles += c.Miles + c.Empty
		}
	}
	var rows, in []groupRow
	for _, g := range calc.Groups {
		all := int64(0)
		for _, k := range calc.Kinds {
			if c := sum[k.Key]; k.Group == g && c != 0 {
				rows = append(rows, groupRow{Group: groupWords[g], What: k.Words, Cents: c})
				all += c
			}
		}
		if all != 0 {
			rows = append(rows, groupRow{Group: groupWords[g], What: "Together", Cents: all, Sum: true})
		}
	}
	rows = append(rows, groupRow{Group: "All costs", What: "", Cents: y.Cost, Sum: true})
	for _, k := range calc.Incomes {
		if c := sum[k.Key]; c != 0 {
			in = append(in, groupRow{What: k.Words, Cents: c})
		}
	}
	return w.put(x, "groups", "The costs in Medicare's groups", map[string]any{"Y": y, "Rows": rows, "Incomes": in, "Miles": miles})
}

func (w *server) log(x *visit) error {
	l, err := w.s.Log(x.q.Context(), x.w, x.id())
	if err != nil {
		return err
	}
	a, err := w.s.Agency(x.q.Context(), x.id())
	if err != nil {
		return err
	}
	return w.put(x, "log", "Who did what", map[string]any{"A": a, "L": l})
}
