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
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/series"
	"loadedmile/series/door"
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
	"facts": facts,
	"seg":   url.PathEscape,
}).ParseFS(files, "pages.html"))

// Handler serves the screens and the JSON addresses to everybody on this computer.
func Handler(s *Store) http.Handler { return Guarded(s, nil) }

// Guarded serves the same behind the sign-in: the screens to people who may see
// an agency's bills, the JSON addresses to other programs.
func Guarded(s *Store, gate *door.Door) http.Handler {
	d := &desk{s}
	mux, v1 := http.NewServeMux(), http.NewServeMux()
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		if !door.Program(r.Context()) {
			send(w, http.StatusForbidden, map[string]string{"error": "this address is for programs"})
			return
		}
		v1.ServeHTTP(w, r)
	})
	v1.Handle("POST /v1/series", series.Handler(s.now))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { send(w, 200, map[string]string{"status": "ok"}) })
	v1.HandleFunc("GET /v1/cases", func(w http.ResponseWriter, r *http.Request) {
		send(w, 200, series.All(s.Batch(r.FormValue("agency_id")), s.today()))
	})
	v1.HandleFunc("GET /v1/rides/{agency_id}/{trip_id}", func(w http.ResponseWriter, r *http.Request) {
		x, err := s.Ride(r.PathValue("agency_id"), r.PathValue("trip_id"))
		if err != nil {
			fail(w, err)
			return
		}
		send(w, 200, x)
	})
	v1.HandleFunc("POST /v1/entries", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Entries []Entry `json:"entries"`
		}
		b, ok := body(w, r)
		if !ok {
			return
		}
		if err := strict(b, &in); err != nil {
			fail(w, fmt.Errorf("%w: %v", ErrEntry, err))
			return
		}
		if err := s.Save(in.Entries...); err != nil {
			fail(w, err)
			return
		}
		send(w, 200, map[string]int{"saved": len(in.Entries)})
	})
	v1.HandleFunc("POST /v1/dispatch", func(w http.ResponseWriter, r *http.Request) {
		var f Feed
		b, ok := body(w, r)
		if !ok {
			return
		}
		if err := json.Unmarshal(b, &f); err != nil {
			fail(w, fmt.Errorf("%w: %v", ErrEntry, err))
			return
		}
		out, err := s.Take(f, "dispatch")
		if err != nil {
			fail(w, err)
			return
		}
		send(w, 200, out)
	})
	mux.HandleFunc("GET /style.css", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "style.css") })
	mux.HandleFunc("GET /{$}", d.home)
	look, work := []string{"bills.look", "bills.work"}, []string{"bills.work"}
	mux.HandleFunc("GET /patients/{agency_id}/{patient_id}", may(d.patient, look))
	mux.HandleFunc("GET /patients/{agency_id}/{patient_id}/request", may(d.draft, look))
	mux.HandleFunc("GET /agencies/{agency_id}", may(d.agency, look))
	mux.HandleFunc("POST /agencies/{agency_id}", may(d.write, work))
	mux.HandleFunc("POST /patients/{agency_id}/{patient_id}/{kind}", may(d.write, work))
	return local(gate.Guard([]string{"/healthz", "/style.css"}, mux))
}

// may lets a person through who has one of the rights at the agency in the address.
func may(next http.HandlerFunc, what []string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !door.Person(r.Context(), r.PathValue("agency_id"), what...) {
			http.Error(w, "you may not do that for this agency", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// local answers only on this computer's own names, and takes a form only from our
// own pages. Programs send no Origin.
func local(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		ip, from := net.ParseIP(strings.Trim(host, "[]")), r.Header.Get("Origin")
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) || from != "" && from != "http://"+r.Host {
			send(w, http.StatusForbidden, map[string]string{"error": "this answers only on this computer, and only its own pages"})
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin") // with no-referrer a browser sends "Origin: null" and our own forms are refused
		h.Set("Cache-Control", "no-store")
		if from != "" {
			r.Header.Del("Origin") // it was checked here; the handler inside knows only programs
		}
		next.ServeHTTP(w, r)
	})
}

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	status := http.StatusServiceUnavailable
	say := "it could not be written to disk; try again"
	switch {
	case errors.Is(err, ErrEntry):
		status, say = http.StatusUnprocessableEntity, err.Error()
	case errors.Is(err, errNoRide):
		status, say = http.StatusNotFound, err.Error()
	}
	send(w, status, map[string]string{"error": say})
}

func body(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if k, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); k != "application/json" {
		send(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Content-Type must be application/json"})
		return nil, false
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
	if err != nil {
		send(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "the request is too big or was cut off"})
		return nil, false
	}
	return b, true
}

type desk struct{ s *Store }

// page is what every page can show.
type page struct {
	Title, Name, Error string
	Signed, May        bool // signed in through the gate; may change things at Agency
	Today              string
	Agencies           []string
	Agency             string
	Work               []series.AllWork
	Names              map[string]string // agency/patient to name
	Patients           []row
	Refused            []series.Refusal
	Case               *series.Case
	Result             *series.Result
	History            []Entry
	Facts              series.Agency
	Next               string // a free ID for the next request
}

type row struct {
	Agency, Patient, Name string
	Waiting, Lost         int
	Left                  string
}

func (d *desk) show(w http.ResponseWriter, r *http.Request, status int, name string, p page) {
	p.May = door.Person(r.Context(), p.Agency, "bills.work")
	if p.Signed = door.Signed(r.Context()); p.Signed {
		p.Name = door.Name(r.Context(), "")
	} else if c, err := r.Cookie("series_name"); err == nil && p.Name == "" {
		p.Name, _ = url.QueryUnescape(c.Value)
	}
	p.Today = d.s.today()
	var b strings.Builder
	if err := pages.ExecuteTemplate(&b, name, p); err != nil {
		http.Error(w, "the page could not be made", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	io.WriteString(w, b.String())
}

func full(p series.Patient) string {
	return strings.TrimSpace(p.LastName + ", " + p.FirstName)
}

func (d *desk) home(w http.ResponseWriter, r *http.Request) {
	p := page{Title: "Repeat riders", Agency: r.FormValue("agency_id"), Agencies: d.s.Agencies(), Names: map[string]string{}}
	hidden := func(id string) bool { return !door.Person(r.Context(), id, "bills.look", "bills.work") }
	p.Agencies = slices.DeleteFunc(p.Agencies, hidden)
	b := d.s.Batch(p.Agency)
	b.Cases = slices.DeleteFunc(b.Cases, func(c series.Case) bool { return hidden(c.Agency.AgencyID) })
	a := series.All(b, b.AsOf)
	for _, c := range b.Cases {
		p.Names[c.Agency.AgencyID+"/"+c.Patient.PatientID] = full(c.Patient)
	}
	p.Work, p.Refused = a.Work, a.NotJudged
	for _, x := range a.Results {
		if !x.Repeating {
			continue
		}
		o := row{Agency: x.AgencyID, Patient: x.PatientID, Name: p.Names[x.AgencyID+"/"+x.PatientID], Left: "none"}
		for _, y := range x.Rides {
			if y.Billing == "wait" && y.ServiceDate <= b.AsOf {
				o.Waiting++
			}
			if y.Billing == "no_certification" {
				o.Lost++
			}
		}
		for _, y := range x.Approvals {
			if y.From <= b.AsOf && b.AsOf <= y.To {
				o.Left = fmt.Sprintf("%d rides until %s", y.Given-y.Used, y.To)
			}
		}
		p.Patients = append(p.Patients, o)
	}
	d.show(w, r, 200, "home", p)
}

func (d *desk) load(w http.ResponseWriter, r *http.Request) (page, bool) {
	c, h := d.s.Case(r.PathValue("agency_id"), r.PathValue("patient_id"))
	if c == nil {
		d.show(w, r, http.StatusNotFound, "missing", page{Title: "Not found"})
		return page{}, false
	}
	p := page{Title: full(c.Patient), Case: c, History: h, Agency: c.Agency.AgencyID}
	slices.Reverse(p.History)
	for n := len(c.Requests) + 1; ; n++ {
		p.Next = fmt.Sprintf("R%d", n)
		if !slices.ContainsFunc(c.Requests, func(q series.Request) bool { return q.RequestID == p.Next }) {
			break
		}
	}
	var err error
	if p.Result, err = series.Look(*c, d.s.today()); err != nil {
		p.Error = err.Error()
		p.Result = &series.Result{}
	}
	return p, true
}

func (d *desk) patient(w http.ResponseWriter, r *http.Request) {
	if p, ok := d.load(w, r); ok {
		d.show(w, r, 200, "patient", p)
	}
}

func (d *desk) draft(w http.ResponseWriter, r *http.Request) {
	p, ok := d.load(w, r)
	if !ok {
		return
	}
	if p.Result.NewRequest == nil {
		d.show(w, r, http.StatusNotFound, "missing", page{Title: "No request is needed now"})
		return
	}
	d.show(w, r, 200, "draft", p)
}

func (d *desk) agency(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("agency_id")
	d.show(w, r, 200, "agency", page{Title: "Agency " + id, Agency: id, Facts: d.s.Agency(id)})
}

// fill takes the fields of a form into a struct by their JSON names.
func fill(v any, form url.Values) error {
	x := reflect.ValueOf(v).Elem()
	for i := range x.NumField() {
		name, _, _ := strings.Cut(x.Type().Field(i).Tag.Get("json"), ",")
		if !form.Has(name) && x.Field(i).Kind() != reflect.Bool {
			continue
		}
		t := strings.TrimSpace(form.Get(name))
		switch f := x.Field(i); f.Kind() {
		case reflect.String:
			f.SetString(t)
		case reflect.Bool:
			f.SetBool(t == "yes")
		case reflect.Int:
			n := 0
			if t != "" {
				var err error
				if n, err = strconv.Atoi(t); err != nil {
					return fmt.Errorf("%w: %s must be a whole number", ErrEntry, strings.ReplaceAll(name, "_", " "))
				}
			}
			f.SetInt(int64(n))
		}
	}
	return nil
}

// write saves one form.
func (d *desk) write(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form could not be read", http.StatusBadRequest)
		return
	}
	e := Entry{By: strings.TrimSpace(door.Name(r.Context(), r.PostForm.Get("by"))), AgencyID: r.PathValue("agency_id"), PatientID: r.PathValue("patient_id"), Kind: r.PathValue("kind")}
	back := "/patients/" + url.PathEscape(e.AgencyID) + "/" + url.PathEscape(e.PatientID)
	var v any
	switch e.Kind {
	case "":
		e.Kind, back = "agency", "/"
		v = &series.Agency{AgencyID: e.AgencyID}
	case "patient":
		v = &series.Patient{PatientID: e.PatientID}
	case "certification":
		v = &series.Certification{}
	case "record":
		v = &series.Record{}
	case "request":
		// The letter is entered on top of what was asked.
		q := &series.Request{}
		if c, _ := d.s.Case(e.AgencyID, e.PatientID); c != nil {
			for _, x := range c.Requests {
				if x.RequestID == r.PostForm.Get("request_id") {
					*q = x
				}
			}
		}
		v = q
	default:
		http.NotFound(w, r)
		return
	}
	err := fill(v, r.PostForm)
	if err == nil {
		e.Data, _ = json.Marshal(v)
		err = d.s.Save(e)
	}
	if err != nil {
		status, say := http.StatusServiceUnavailable, "It could not be saved. Try again."
		if errors.Is(err, ErrEntry) {
			status, say = http.StatusUnprocessableEntity, err.Error()
		}
		if e.Kind == "agency" {
			d.show(w, r, status, "agency", page{Title: "Agency " + e.AgencyID, Agency: e.AgencyID, Facts: *v.(*series.Agency), Error: say, Name: e.By})
		} else if p, ok := d.load(w, r); ok {
			p.Error, p.Name = say, e.By
			d.show(w, r, status, "patient", p)
		}
		return
	}
	if !door.Signed(r.Context()) {
		http.SetCookie(w, &http.Cookie{Name: "series_name", Value: url.QueryEscape(e.By), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 12 * 3600})
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// facts lists what an entry says, for the history.
func facts(e Entry) string {
	var m map[string]any
	json.Unmarshal(e.Data, &m)
	var out []string
	for k, v := range m {
		if s := fmt.Sprint(v); s != "" && s != "false" && s != "0" {
			out = append(out, strings.ReplaceAll(k, "_", " ")+": "+s)
		}
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}
