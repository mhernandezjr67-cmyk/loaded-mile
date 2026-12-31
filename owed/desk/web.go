package desk

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"loadedmile/owed"
	"loadedmile/owed/door"
)

//go:embed pages.html style.css
var files embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"words": func(s string) string { return strings.ReplaceAll(s, "_", " ") },
	"day": func(s string) string {
		if t, err := time.Parse(time.DateOnly, s); err == nil {
			return t.Format("Mon Jan 2, 2006")
		}
		return s
	},
	"when": func(s string) string {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.In(texas).Format("Jan 2, 2006 15:04")
		}
		return s
	},
	"money": money, "say": say,
	"yes": func(b *bool) string {
		if b == nil {
			return ""
		}
		return map[bool]string{true: "yes", false: "no"}[*b]
	},
	"list": func(s ...string) []string { return s },
}).ParseFS(files, "pages.html"))

func money(c int64) string {
	s := fmt.Sprint(c / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("$%s.%02d", s, c%100)
}

// titles are the statuses in a person's words.
var titles = map[string]string{"decide": "To decide", "find_out": "To find out", "appeal": "Appeal or arrange", "send": "To send", "wait": "Waiting", "answer_overdue": "To follow up", "settled": "To close", "closed": "Closed"}

func say(s string) string { return titles[s] }

const look, work = "bills.look", "bills.work" // the words of the shared sign-in

type page struct {
	Title, Error, Name, Today string
	Signed, May               bool
	Todo, Waiting, Closed     []*View
	Open                      int64
	V                         *View
	T                         owed.Takeback
	Kinds                     []string
}

type web struct {
	s *Store
}

// Handler puts the desk next to the addresses for programs in api. What programs
// ask there is kept when they show their key, and answered either way.
func Handler(s *Store, api http.Handler, gate *door.Door) http.Handler {
	d := &web{s}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /style.css", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "style.css") })
	mux.HandleFunc("GET /v1/work", func(w http.ResponseWriter, r *http.Request) {
		list := []*View{}
		for _, v := range s.All(func(a string) bool {
			return door.Program(r.Context()) || door.Person(r.Context(), a, look, work)
		}) {
			if v.Status != "closed" && v.Status != "wait" {
				list = append(list, v)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"work": list}) //nolint:errcheck // the reader has gone away
	})
	mux.HandleFunc("GET /{$}", d.home)
	mux.HandleFunc("GET /items/{item_id}", d.item)
	mux.HandleFunc("POST /items/{item_id}/step", d.step)
	mux.HandleFunc("POST /items/{item_id}/facts", d.facts)
	mux.HandleFunc("GET /takebacks/new", func(w http.ResponseWriter, r *http.Request) {
		d.show(w, r, 200, "new", page{Title: "A plan wants money back"})
	})
	mux.HandleFunc("POST /takebacks", d.add)
	people := gate.Guard([]string{"/style.css"}, mux)
	return local(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ask := r.Method == "POST" && (r.URL.Path == "/v1/owed" || r.URL.Path == "/v1/takebacks")
		if !ask && r.URL.Path != "/healthz" {
			people.ServeHTTP(w, r)
			return
		}
		if !ask || !gate.Known(r) {
			api.ServeHTTP(w, r)
			return
		}
		d.keep(w, r, api)
	}))
}

// keep answers a program and writes down what a person has to look at.
func (d *web) keep(w http.ResponseWriter, r *http.Request, api http.Handler) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
	if err != nil {
		http.Error(w, "the request is too big or was cut off", http.StatusRequestEntityTooLarge)
		return
	}
	r.Body = io.NopCloser(strings.NewReader(string(raw)))
	a := &answer{h: http.Header{}, code: 200}
	api.ServeHTTP(a, r)
	if a.code == 200 {
		if r.URL.Path == "/v1/owed" {
			var q owed.Request
			var out owed.Response
			if err = errors.Join(json.Unmarshal(raw, &q), json.Unmarshal([]byte(a.b.String()), &out)); err == nil {
				err = d.s.TakeCases("books", q.Cases, out.Results)
			}
		} else {
			var q owed.TakebackRequest
			if err = json.Unmarshal(raw, &q); err == nil {
				err = d.s.TakeTakebacks("books", q.Takebacks)
			}
		}
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			json.NewEncoder(w).Encode(map[string]string{"error": "the answer could not be kept; send it again"}) //nolint:errcheck // as above
			return
		}
	}
	for k, v := range a.h {
		w.Header()[k] = v
	}
	w.WriteHeader(a.code)
	io.WriteString(w, a.b.String()) //nolint:errcheck // as above
}

type answer struct {
	h    http.Header
	code int
	b    strings.Builder
}

func (a *answer) Header() http.Header         { return a.h }
func (a *answer) WriteHeader(c int)           { a.code = c }
func (a *answer) Write(b []byte) (int, error) { return a.b.Write(b) }

// local answers only on this computer's own names, and takes a form only from
// our own pages. Programs send no Origin.
func local(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		ip, from := net.ParseIP(strings.Trim(host, "[]")), r.Header.Get("Origin")
		kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) || from != "" && (from != "http://"+r.Host || kind == "application/json") {
			http.Error(w, "this answers only on this computer, and only its own pages", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin") // with no-referrer a browser sends "Origin: null" and our own forms are refused
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (d *web) show(w http.ResponseWriter, r *http.Request, status int, name string, p page) {
	p.Signed, p.Today = door.Signed(r.Context()), d.s.today()
	p.Kinds = []string{"texas_hmo", "texas_ppo", "texas_opted_in", "texas_state_employees", "texas_retired_teachers", "texas_active_teachers", "self_funded", "other_state", "unknown"}
	if c, err := r.Cookie("owed_name"); err == nil && p.Name == "" {
		p.Name, _ = url.QueryUnescape(c.Value)
	}
	if p.V != nil {
		p.May = door.Person(r.Context(), p.V.AgencyID, work)
		if p.V.Item.Takeback != nil {
			p.T = *p.V.Item.Takeback
		}
	}
	var b strings.Builder
	if err := pages.ExecuteTemplate(&b, name, p); err != nil {
		http.Error(w, "the page could not be made", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	io.WriteString(w, b.String()) //nolint:errcheck // as above
}

func (d *web) home(w http.ResponseWriter, r *http.Request) {
	p := page{Title: "Letters to private plans"}
	for _, v := range d.s.All(func(a string) bool { return door.Person(r.Context(), a, look, work) }) {
		switch v.Status {
		case "closed":
			p.Closed = append(p.Closed, v)
			continue
		case "wait":
			p.Waiting = append(p.Waiting, v)
		default:
			p.Todo = append(p.Todo, v)
		}
		if v.Status != "settled" {
			p.Open += v.Cents
		}
	}
	d.show(w, r, 200, "home", p)
}

// load finds the item of the address, when the person may see it.
func (d *web) load(w http.ResponseWriter, r *http.Request, what ...string) *View {
	v := d.s.Get(r.PathValue("item_id"))
	if v == nil || !door.Person(r.Context(), v.AgencyID, what...) {
		http.Error(w, "there is no such letter for you", http.StatusNotFound)
		return nil
	}
	return v
}

func (d *web) item(w http.ResponseWriter, r *http.Request) {
	if v := d.load(w, r, look, work); v != nil {
		d.show(w, r, 200, "item", page{Title: v.Payer + ", claim " + v.ClaimID, V: v})
	}
}

// form reads a form and says who sent it and which state of the item was shown.
func form(w http.ResponseWriter, r *http.Request) (by string, seen int, ok bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form could not be read", http.StatusBadRequest)
		return
	}
	seen, _ = strconv.Atoi(r.PostForm.Get("seen"))
	return strings.TrimSpace(door.Name(r.Context(), r.PostForm.Get("by"))), seen, true
}

// back shows the item again: as it is now, or with what was wrong.
func (d *web) back(w http.ResponseWriter, r *http.Request, itemID, by string, err error) {
	if err == nil {
		if !door.Signed(r.Context()) {
			http.SetCookie(w, &http.Cookie{Name: "owed_name", Value: url.QueryEscape(by), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 12 * 3600})
		}
		http.Redirect(w, r, "/items/"+itemID, http.StatusSeeOther)
		return
	}
	status, words := http.StatusServiceUnavailable, "It could not be saved. Try again."
	switch {
	case errors.Is(err, ErrBusy):
		status, words = http.StatusConflict, "Somebody else changed this meanwhile. The page shows it as it is now."
	case errors.Is(err, ErrStep):
		status, words = http.StatusUnprocessableEntity, strings.TrimPrefix(err.Error(), ErrStep.Error()+": ")
	}
	v := d.s.Get(itemID)
	d.show(w, r, status, "item", page{Title: v.Payer + ", claim " + v.ClaimID, V: v, Error: words, Name: by})
}

func (d *web) step(w http.ResponseWriter, r *http.Request) {
	v := d.load(w, r, work)
	if v == nil {
		return
	}
	by, seen, ok := form(w, r)
	if !ok {
		return
	}
	f := r.PostForm
	st := Step{Kind: f.Get("step"), Date: f.Get("date"), Note: strings.TrimSpace(f.Get("note"))}
	if st.Date == "" {
		st.Date = d.s.today()
	}
	cents, err := dollars(f.Get("money"))
	if st.Cents = cents; err == nil {
		err = d.s.DoStep(by, v.ItemID, seen, st)
	}
	d.back(w, r, v.ItemID, by, err)
}

func (d *web) facts(w http.ResponseWriter, r *http.Request) {
	v := d.load(w, r, work)
	if v == nil {
		return
	}
	by, seen, ok := form(w, r)
	if !ok {
		return
	}
	d.back(w, r, v.ItemID, by, d.s.Learn(by, v.ItemID, seen, func(t *owed.Takeback) error { return fill(t, r.PostForm) }))
}

func (d *web) add(w http.ResponseWriter, r *http.Request) {
	by, _, ok := form(w, r)
	if !ok {
		return
	}
	var t owed.Takeback
	err := fill(&t, r.PostForm)
	for _, f := range []*string{&t.AgencyID, &t.ClaimID, &t.PayerID, &t.PayerName, &t.PlanKind, &t.MoneyCame} {
		*f = strings.TrimSpace(*f)
	}
	if err == nil && !door.Person(r.Context(), t.AgencyID, work) {
		http.Error(w, "you may not do that for this agency", http.StatusForbidden)
		return
	}
	id := ""
	if err == nil {
		id, err = d.s.Add(by, t)
	} else {
		err = fmt.Errorf("%w: %v", ErrStep, err)
	}
	if err != nil && errors.Is(err, ErrStep) {
		d.show(w, r, http.StatusUnprocessableEntity, "new", page{Title: "A plan wants money back", Error: strings.TrimPrefix(err.Error(), ErrStep.Error()+": "), T: t, Name: by})
		return
	}
	if err != nil {
		http.Error(w, "it could not be saved; go back and try again", http.StatusServiceUnavailable)
		return
	}
	d.back(w, r, id, by, nil)
}

// dollars reads "1,234.50" as cents. Anything unusual is refused, not guessed.
func dollars(s string) (int64, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "$")
	if s == "" {
		return 0, nil
	}
	whole, part, dot := strings.Cut(s, ".")
	groups := strings.Split(whole, ",")
	bad := dot && len(part) != 2 || len(whole) > 9
	for i, g := range groups {
		bad = bad || g == "" || len(groups) > 1 && (i > 0 && len(g) != 3 || len(g) > 3)
	}
	if part == "" {
		part = "00"
	}
	n, err := strconv.ParseUint(strings.Join(groups, "")+part, 10, 63)
	if bad || err != nil {
		return 0, fmt.Errorf("%w: write money like 1,234.50", ErrStep)
	}
	return int64(n), nil
}

// fill takes the fields of a form into a struct by their JSON names. A field the
// form does not have stays as it is.
func fill(v any, f url.Values) error {
	x := reflect.ValueOf(v).Elem()
	for i := range x.NumField() {
		name, _, _ := strings.Cut(x.Type().Field(i).Tag.Get("json"), ",")
		if !f.Has(name) {
			continue
		}
		t := strings.TrimSpace(f.Get(name))
		switch y := x.Field(i); y.Kind() {
		case reflect.Bool:
			y.SetBool(t == "yes")
		case reflect.String:
			y.SetString(t)
		case reflect.Int64:
			n, err := dollars(t)
			if err != nil {
				return errors.New("write money like 1,234.50")
			}
			y.SetInt(n)
		case reflect.Pointer: // a yes, a no, or nobody knows
			switch t {
			case "":
				y.SetZero()
			case "yes", "no":
				b := t == "yes"
				y.Set(reflect.ValueOf(&b))
			default:
				return fmt.Errorf("%s must be yes or no", strings.ReplaceAll(name, "_", " "))
			}
		}
	}
	return nil
}
