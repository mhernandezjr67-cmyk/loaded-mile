// Package desk is the screen where people keep an agency's enrollments and
// licenses, and see what runs out next.
package desk

import (
	"cmp"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/enroll"
	"loadedmile/enroll/door"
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
	"seg":  url.PathEscape,
	"list": func(s ...string) []string { return s },
	"join": func(s []string) string { return strings.Join(s, ", ") },
	"dict": func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	},
	"newPayer":   func() enroll.Payer { return enroll.Payer{} },
	"newLicense": func() enroll.License { return enroll.License{} },
}).ParseFS(files, "pages.html"))

// Handler serves the screens, and to other programs the JSON addresses of
// package enroll. gate may be nil: then everybody on this computer gets in.
func Handler(s *enroll.Store, now func() time.Time, gate *door.Door) http.Handler {
	d := &desk{s, now}
	json := enroll.Handler(s, now)
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", json)
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		if !door.Program(r.Context()) {
			http.Error(w, "this address is for programs", http.StatusForbidden)
			return
		}
		json.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /style.css", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "style.css") })
	mux.HandleFunc("GET /{$}", d.home)
	mux.HandleFunc("POST /agencies", d.create)
	mux.HandleFunc("GET /agencies/{agency_id}", d.agency)
	mux.HandleFunc("GET /agencies/{agency_id}/check", d.check)
	mux.HandleFunc("POST /agencies/{agency_id}/{kind}", d.write)
	return local(gate.Guard([]string{"/healthz", "/style.css"}, mux))
}

// local answers only on this computer's own names, and takes a form only from our
// own pages. The gate in access sends its forms the same way.
func local(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		ip, from := net.ParseIP(strings.Trim(host, "[]")), r.Header.Get("Origin")
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) || from != "" && from != "http://"+r.Host {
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

type desk struct {
	s   *enroll.Store
	now func() time.Time
}

type work struct {
	Agency string
	enroll.Due
}

type page struct {
	Title, Name, Error string
	Signed, May        bool // signed in through the gate; may change things
	Today              string
	Agencies           []string
	Work               []work
	R                  *enroll.Record
	Answer             *enroll.Answer
	Trip               enroll.Trip
}

func (d *desk) today(r *enroll.Record) string {
	z, err := time.LoadLocation(r.TimeZone)
	if err != nil {
		z = time.UTC
	}
	return d.now().In(z).Format(time.DateOnly)
}

func (d *desk) show(w http.ResponseWriter, r *http.Request, status int, name string, p page) {
	p.Signed = door.Signed(r.Context())
	if p.Signed {
		p.Name = door.Name(r.Context(), "")
	} else if c, err := r.Cookie("enroll_name"); err == nil && p.Name == "" {
		p.Name, _ = url.QueryUnescape(c.Value)
	}
	if p.R != nil {
		p.May = door.Person(r.Context(), p.R.AgencyID, "bills.work")
	} else {
		p.May = door.Person(r.Context(), "", "bills.work")
	}
	var b strings.Builder
	if err := pages.ExecuteTemplate(&b, name, p); err != nil {
		http.Error(w, "the page could not be made", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	io.WriteString(w, b.String())
}

func (d *desk) home(w http.ResponseWriter, r *http.Request) {
	p := page{Title: "Enrollments and licenses", Today: d.now().UTC().Format(time.DateOnly)}
	for _, id := range d.s.Agencies() {
		if !door.Person(r.Context(), id, "bills.look", "bills.work") {
			continue
		}
		p.Agencies = append(p.Agencies, id)
		rec := d.s.Get(id)
		p.Today = d.today(rec)
		for _, x := range rec.Deadlines(p.Today) {
			p.Work = append(p.Work, work{id, x})
		}
	}
	rank := map[string]int{"late": 0, "now": 1, "soon": 2, "later": 3}
	slices.SortStableFunc(p.Work, func(a, b work) int {
		return cmp.Or(rank[a.Level]-rank[b.Level], cmp.Compare(a.DueDate, b.DueDate))
	})
	d.show(w, r, 200, "home", p)
}

// load finds the agency of the address, when the person may see it.
func (d *desk) load(w http.ResponseWriter, r *http.Request, what ...string) *enroll.Record {
	id := r.PathValue("agency_id")
	if !door.Person(r.Context(), id, what...) {
		http.Error(w, "you may not do that for this agency", http.StatusForbidden)
		return nil
	}
	rec := d.s.Get(id)
	if rec == nil {
		http.Error(w, "nothing is on file for this agency", http.StatusNotFound)
	}
	return rec
}

func (d *desk) of(rec *enroll.Record) page {
	p := page{Title: "Agency " + rec.AgencyID, R: rec, Today: d.today(rec)}
	for _, x := range rec.Deadlines(p.Today) {
		p.Work = append(p.Work, work{rec.AgencyID, x})
	}
	return p
}

func (d *desk) agency(w http.ResponseWriter, r *http.Request) {
	if rec := d.load(w, r, "bills.look", "bills.work"); rec != nil {
		d.show(w, r, 200, "agency", d.of(rec))
	}
}

// check answers for one trip typed into the page.
func (d *desk) check(w http.ResponseWriter, r *http.Request) {
	rec := d.load(w, r, "bills.look", "bills.work")
	if rec == nil {
		return
	}
	p, status := d.of(rec), 200
	p.Trip = enroll.Trip{AgencyID: rec.AgencyID, TripID: "the trip", PayerID: r.FormValue("payer_id"), ServiceDate: r.FormValue("service_date"), PickupState: strings.ToUpper(strings.TrimSpace(r.FormValue("pickup_state"))), VehicleID: strings.TrimSpace(r.FormValue("vehicle_id"))}
	var err error
	if p.Answer, err = rec.Check(p.Trip, p.Today); err != nil {
		p.Error, status = err.Error(), http.StatusUnprocessableEntity
	}
	d.show(w, r, status, "agency", p)
}

func (d *desk) name(r *http.Request) string {
	return strings.TrimSpace(door.Name(r.Context(), r.PostForm.Get("by")))
}

func (d *desk) create(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form could not be read", http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(r.PostForm.Get("agency_id"))
	if !door.Person(r.Context(), cmp.Or(id, "*"), "bills.work") {
		http.Error(w, "you may not do that for this agency", http.StatusForbidden)
		return
	}
	_, err := d.s.Save(enroll.Record{AgencyID: id, TimeZone: r.PostForm.Get("time_zone"), SavedBy: d.name(r), Why: "first entry"})
	if errors.Is(err, enroll.ErrVersion) {
		err = fmt.Errorf("agency %s is on file already", id)
	}
	if err != nil {
		p := page{Title: "Enrollments and licenses", Error: err.Error(), Name: r.PostForm.Get("by"), Today: d.now().UTC().Format(time.DateOnly)}
		d.show(w, r, http.StatusUnprocessableEntity, "home", p)
		return
	}
	d.keep(w, r)
	http.Redirect(w, r, "/agencies/"+url.PathEscape(id), http.StatusSeeOther)
}

func (d *desk) keep(w http.ResponseWriter, r *http.Request) {
	if !door.Signed(r.Context()) {
		http.SetCookie(w, &http.Cookie{Name: "enroll_name", Value: url.QueryEscape(d.name(r)), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 12 * 3600})
	}
}

// put replaces the entry with the same ID, or adds it.
func put[T any](list []T, x T, same func(T) bool) []T {
	list = slices.Clone(list)
	if i := slices.IndexFunc(list, same); i >= 0 {
		list[i] = x
		return list
	}
	return append(list, x)
}

func find[T any](list []T, same func(T) bool) (x T) {
	if i := slices.IndexFunc(list, same); i >= 0 {
		return list[i]
	}
	return x
}

// write changes one thing in the record and saves the whole as a new version.
func (d *desk) write(w http.ResponseWriter, r *http.Request) {
	old := d.load(w, r, "bills.work")
	if old == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form could not be read", http.StatusBadRequest)
		return
	}
	f := r.PostForm
	rec := *old
	version, err := strconv.Atoi(f.Get("version"))
	rec.Version, rec.SavedBy, rec.Why = version, d.name(r), strings.TrimSpace(f.Get("why"))
	id := strings.TrimSpace(f.Get("id"))
	switch r.PathValue("kind") {
	case "payer":
		same := func(p enroll.Payer) bool { return p.PayerID == id }
		p := find(rec.Payers, same)
		p.PayerID = id
		if err == nil {
			err = fill(&p, f)
		}
		if err == nil && p.Name == "" {
			err = errors.New("the payer needs a name")
		}
		p.AlsoNeeds = nil
		for _, x := range strings.Split(f.Get("also"), ",") {
			if x = strings.TrimSpace(x); x != "" {
				p.AlsoNeeds = append(p.AlsoNeeds, x)
			}
		}
		rec.Payers = put(rec.Payers, p, same)
	case "gap":
		same := func(p enroll.Payer) bool { return p.PayerID == id }
		p := find(rec.Payers, same)
		if p.PayerID == "" {
			err = errors.New("no such payer")
			break
		}
		var g enroll.Gap
		if err == nil {
			err = fill(&g, f)
		}
		// The same first day means the same gap: this is how its end is entered.
		p.Gaps = put(p.Gaps, g, func(x enroll.Gap) bool { return x.From == g.From })
		rec.Payers = put(rec.Payers, p, same)
	case "license":
		same := func(l enroll.License) bool { return l.LicenseID == id }
		l := find(rec.Licenses, same)
		l.LicenseID = id
		if err == nil {
			err = fill(&l, f)
		}
		l.State = strings.ToUpper(l.State)
		rec.Licenses = put(rec.Licenses, l, same)
	case "suspension":
		same := func(l enroll.License) bool { return l.LicenseID == id }
		l := find(rec.Licenses, same)
		if l.LicenseID == "" {
			err = errors.New("no such license")
			break
		}
		var s enroll.Span
		if err == nil {
			err = fill(&s, f)
		}
		l.Suspended = put(l.Suspended, s, func(x enroll.Span) bool { return x.From == s.From })
		rec.Licenses = put(rec.Licenses, l, same)
	case "change":
		same := func(c enroll.Change) bool { return c.ChangeID == id }
		c := find(rec.Changes, same)
		c.ChangeID = id
		if err == nil {
			err = fill(&c, f)
		}
		rec.Changes = put(rec.Changes, c, same)
	default:
		http.NotFound(w, r)
		return
	}
	status := http.StatusUnprocessableEntity
	if err == nil {
		_, err = d.s.Save(rec)
		switch {
		case errors.Is(err, enroll.ErrVersion):
			status, err = http.StatusConflict, errors.New("Somebody else changed this agency while you were typing. The page now shows their change. Enter yours again.")
		case err != nil && !errors.Is(err, enroll.ErrRecord):
			status, err = http.StatusServiceUnavailable, errors.New("It could not be saved. Try again.")
		}
	}
	if err != nil {
		p := d.of(d.s.Get(rec.AgencyID))
		p.Error, p.Name = err.Error(), f.Get("by")
		d.show(w, r, status, "agency", p)
		return
	}
	d.keep(w, r)
	http.Redirect(w, r, "/agencies/"+url.PathEscape(rec.AgencyID), http.StatusSeeOther)
}

// fill takes the fields of a form into a struct by their JSON names.
func fill(v any, form url.Values) error {
	x := reflect.ValueOf(v).Elem()
	for i := range x.NumField() {
		name, _, _ := strings.Cut(x.Type().Field(i).Tag.Get("json"), ",")
		t := strings.TrimSpace(form.Get(name))
		switch f := x.Field(i); {
		case f.Kind() == reflect.Bool:
			f.SetBool(t == "yes")
		case !form.Has(name):
		case f.Kind() == reflect.String:
			f.SetString(t)
		case f.Kind() == reflect.Int:
			n := 0
			if t != "" {
				var err error
				if n, err = strconv.Atoi(t); err != nil {
					return errors.New(strings.ReplaceAll(name, "_", " ") + " must be a whole number")
				}
			}
			f.SetInt(int64(n))
		}
	}
	return nil
}
