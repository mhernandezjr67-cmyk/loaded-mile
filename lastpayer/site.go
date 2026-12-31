package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"maps"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"loadedmile/lastpayer/door"
)

//go:embed pages.html style.css
var files embed.FS

const look, work = "bills.look", "bills.work" // the words of the shared sign-in

// words are what a person reads for the short names in the file.
var words = map[string]string{
	"custody": "The jail or the police", "emergency_detention": "Emergency detention", "medicaid": "Texas Medicaid, given afterwards",
	"county": "The county's program for people without money", "crime_victims": "The crime victims' fund",
	"do": "To do", "ask": "To ask", "wait": "Waiting", "granted": "Said yes", "refused": "Said no", "late": "Too late", "no": "Does not fit", "unlikely": "No sign of it",
	"applied": "The patient applied", "phoned": "We called", "written": "We wrote", "billed": "We sent the bill",
	"none": "No", "county_jail": "In a county jail, or guarded by its officers", "city_police": "Under arrest by the police", "state_prison": "In a state prison", "federal": "Held for the federal government",
	"assault": "Attacked or abused", "drunk_driver": "Hit by a drunk driver", "hit_and_run": "Hit by a driver who drove away", "other": "Another crime",
	"pregnant": "Was the patient pregnant?", "disabled": "Does the patient have a disability?", "cares_for_child": "Does the patient care for a child at home?", "cannot_pay": "Does the patient have almost no money?",
	"detention_agreement": "Is there a written agreement with that police department?", "reported_to_police": "Was the crime reported to the police?",
}

var isoDay = regexp.MustCompile(`\b20\d\d-\d\d-\d\d\b`)

// questions are those whose short name already means something else above.
var questions = map[string]string{
	"custody": "Was the patient held by somebody, such as a jail or the police?", "emergency_detention": "Did a peace officer have the patient taken under emergency detention?",
	"crime": "Was the patient hurt by a crime?", "county": "Which county does the patient live in, and on which day did we learn it?",
}

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"day": func(s string) string {
		if t, err := time.Parse(time.DateOnly, s); err == nil {
			return t.Format("Mon Jan 2, 2006")
		}
		return s
	},
	"days": func(s string) string { // the days inside a sentence, as people write them
		return isoDay.ReplaceAllStringFunc(s, func(x string) string {
			if t, err := time.Parse(time.DateOnly, x); err == nil {
				return t.Format("January 2, 2006")
			}
			return x
		})
	},
	"clock": func(s string) string {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.In(texas).Format("Mon Jan 2, 2006, 3:04 PM")
		}
		return s
	},
	"question": func(s string) string {
		if q := questions[s]; q != "" {
			return q
		}
		return words[s]
	},
	"first": func(l []Option) []Option { // what needs somebody stands above the rest
		l = slices.Clone(l)
		rank := func(o Option) int { return slices.Index([]string{"do", "ask", "wait", "granted"}, o.State) & 7 }
		slices.SortStableFunc(l, func(a, b Option) int { return rank(a) - rank(b) })
		return l
	},
	"money": func(c int64) string {
		s := strconv.FormatInt(c/100, 10)
		for i := len(s) - 3; i > 0; i -= 3 {
			s = s[:i] + "," + s[i:]
		}
		return fmt.Sprintf("$%s.%02d", s, c%100)
	},
	"word": func(s string) string {
		if w := words[s]; w != "" {
			return w
		}
		return s
	},
	"kinds":   func(s string) []string { return kinds[s] },
	"path":    func(v *View) string { return "/rides/" + url.PathEscape(v.AgencyID) + "/" + url.PathEscape(v.TripID) },
	"choices": func(l ...string) []string { return l },
	"q": func(name string, v *bool) map[string]any {
		s := ""
		if v != nil {
			s = map[bool]string{true: "yes", false: "no"}[*v]
		}
		return map[string]any{"Name": name, "Is": s}
	},
	"pick": func(name, ask, is string, of []string) map[string]any {
		return map[string]any{"Name": name, "Ask": ask, "Is": is, "Of": of}
	},
}).ParseFS(files, "pages.html"))

type view struct {
	Error, Lacks, Name, Today, Show string
	Signed, May                     bool
	Trouble                         map[string]string
	List                            []*View
	Counts                          map[string]int
	Ride                            *View
	Agencies                        []string
	Counties                        map[string][]County
}

func (d *Desk) site(gate *door.Door, lacks string) http.Handler {
	send := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v) //nolint:errcheck // the reader has gone away
	}
	show := func(w http.ResponseWriter, r *http.Request, code int, name string, p view) {
		p.Lacks, p.Today, p.Signed = lacks, d.today(), door.Signed(r.Context())
		d.mu.Lock()
		p.Trouble = map[string]string{}
		for a, t := range d.trouble {
			if a == "app" || door.Person(r.Context(), a, look, work) {
				p.Trouble[a] = t
			}
		}
		d.mu.Unlock()
		if c, err := r.Cookie("lastpayer_name"); err == nil {
			p.Name, _ = url.QueryUnescape(c.Value)
		}
		var b strings.Builder
		if err := pages.ExecuteTemplate(&b, name, p); err != nil {
			http.Error(w, "the page could not be made", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(code)
		w.Write([]byte(b.String())) //nolint:errcheck // the reader has gone away
	}
	home := func(w http.ResponseWriter, r *http.Request, code int, trouble string) {
		p := view{Error: trouble, Counts: map[string]int{"do": 0, "ask": 0, "wait": 0, "nothing": 0, "more": 0}, Show: r.URL.Query().Get("show")}
		if !one(p.Show, "do", "ask", "wait", "nothing") {
			p.Show = ""
		}
		for _, v := range d.all(func(a string) bool { return door.Person(r.Context(), a, look, work) }) {
			p.Counts[v.Next]++
			if v.Next == p.Show || p.Show == "" && one(v.Next, "do", "ask") {
				p.List = append(p.List, v)
			}
		}
		if len(p.List) > 200 {
			p.Counts["more"] = len(p.List) - 200
			p.List = p.List[:200]
		}
		show(w, r, code, "list", p)
	}
	ride := func(w http.ResponseWriter, r *http.Request, code int, trouble string) {
		a := r.PathValue("agency_id")
		v := d.get(a, r.PathValue("trip_id"))
		if v == nil || !door.Person(r.Context(), a, look, work) {
			home(w, r, 404, "There is no such ride for you.")
			return
		}
		show(w, r, code, "ride", view{Error: trouble, Ride: v, May: door.Person(r.Context(), a, work)})
	}
	counties := func(w http.ResponseWriter, r *http.Request, code int, trouble string) {
		p := view{Error: trouble, Counties: map[string][]County{}}
		seen := map[string]bool{}
		for _, v := range d.all(func(a string) bool { return door.Person(r.Context(), a, look, work) }) {
			seen[v.AgencyID] = true
		}
		for _, a := range slices.Sorted(maps.Keys(seen)) {
			p.Counties[a] = d.known(a)
			if door.Person(r.Context(), a, work) {
				p.Agencies = append(p.Agencies, a)
			}
		}
		show(w, r, code, "counties", p)
	}
	// form reads a form, does what it says and goes back to a page.
	form := func(again func(http.ResponseWriter, *http.Request, int, string), do func(r *http.Request, by string) (string, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
			if err := r.ParseForm(); err != nil {
				again(w, r, 400, "The form could not be read.")
				return
			}
			a := r.PathValue("agency_id")
			if a == "" {
				a = r.PostForm.Get("agency_id")
			}
			if a == "" || !door.Person(r.Context(), a, work) {
				again(w, r, 403, "You may not change anything here.")
				return
			}
			by := strings.TrimSpace(door.Name(r.Context(), r.PostForm.Get("by")))
			to, err := do(r, by)
			switch {
			case errors.Is(err, errBusy):
				again(w, r, 409, "Somebody else changed this meanwhile. Look at it as it is now.")
				return
			case errors.Is(err, errStep):
				again(w, r, 422, sentence(err))
				return
			case err != nil:
				again(w, r, 503, "It could not be saved. Try again.")
				return
			}
			if !door.Signed(r.Context()) {
				http.SetCookie(w, &http.Cookie{Name: "lastpayer_name", Value: url.QueryEscape(by), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 12 * 3600})
			}
			http.Redirect(w, r, to, http.StatusSeeOther)
		}
	}
	onRide := func(do func(r *http.Request, by, agency, trip string, seen int) error) http.HandlerFunc {
		return form(ride, func(r *http.Request, by string) (string, error) {
			a, t := r.PathValue("agency_id"), r.PathValue("trip_id")
			seen, err := strconv.Atoi(r.PostForm.Get("seen"))
			if err != nil {
				return "", errBusy
			}
			return "/rides/" + url.PathEscape(a) + "/" + url.PathEscape(t), do(r, by, a, t, seen)
		})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { send(w, 200, map[string]bool{"ok": true, "test": true}) })
	mux.HandleFunc("GET /style.css", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "style.css") })
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { home(w, r, 200, "") })
	mux.HandleFunc("GET /rides/{agency_id}/{trip_id}", func(w http.ResponseWriter, r *http.Request) { ride(w, r, 200, "") })
	mux.HandleFunc("GET /counties", func(w http.ResponseWriter, r *http.Request) { counties(w, r, 200, "") })
	mux.HandleFunc("GET /v1/work", func(w http.ResponseWriter, r *http.Request) {
		l := d.all(func(a string) bool { return door.Program(r.Context()) || door.Person(r.Context(), a, look, work) })
		due := slices.DeleteFunc(slices.Clone(l), func(v *View) bool { return !one(v.Next, "do", "ask") })
		hold := slices.DeleteFunc(l, func(v *View) bool { return !v.Hold })
		send(w, 200, map[string]any{"today": d.today(), "due": due, "hold": hold})
	})
	mux.HandleFunc("POST /v1/rides", func(w http.ResponseWriter, r *http.Request) {
		if !door.Program(r.Context()) {
			send(w, 403, map[string]string{"code": "programs_only", "message": "Only another program may send rides."})
			return
		}
		var in struct {
			Rides []Ride `json:"rides"`
		}
		j := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20))
		j.DisallowUnknownFields()
		if err := j.Decode(&in); err != nil {
			send(w, 400, map[string]string{"code": "bad_json", "message": "The JSON cannot be read: " + err.Error()})
			return
		}
		if _, err := j.Token(); err != io.EOF {
			send(w, 400, map[string]string{"code": "bad_json", "message": "Something follows the JSON."})
			return
		}
		n, err := d.take("another program", in.Rides)
		switch {
		case errors.Is(err, errStep):
			send(w, 422, map[string]string{"code": "refused", "message": sentence(err)})
		case err != nil:
			send(w, 503, map[string]string{"code": "not_saved", "message": "It could not be saved. Try again."})
		default:
			send(w, 200, map[string]int{"news": n})
		}
	})
	mux.HandleFunc("POST /rides/{agency_id}/{trip_id}/facts", onRide(func(r *http.Request, by, a, t string, seen int) error {
		g, bad := r.PostForm.Get, error(nil)
		yes := func(k string) *bool {
			switch v := g(k); v {
			case "yes", "no":
				b := v == "yes"
				return &b
			case "":
			default:
				bad = refuse("the answer to a question is yes, no or nothing")
			}
			return nil
		}
		f := Facts{Pregnant: yes("pregnant"), Disabled: yes("disabled"), Parent: yes("cares_for_child"), CannotPay: yes("cannot_pay"), Custody: g("custody"), Detained: yes("emergency_detention"), Agreement: yes("detention_agreement"), Crime: g("crime"), Police: yes("reported_to_police"), County: g("county"), CountyOn: g("county_known_on")}
		if bad != nil {
			return bad
		}
		return d.learn(by, a, t, seen, f)
	}))
	mux.HandleFunc("POST /rides/{agency_id}/{trip_id}/steps", onRide(func(r *http.Request, by, a, t string, seen int) error {
		g := r.PostForm.Get
		c, err := cents(g("amount"))
		if err != nil {
			return err
		}
		return d.step(by, a, t, seen, Step{Source: g("source"), Kind: g("kind"), Date: g("date"), Cents: c, Note: strings.TrimSpace(g("note"))})
	}))
	mux.HandleFunc("POST /rides/{agency_id}/{trip_id}/close", onRide(func(r *http.Request, by, a, t string, seen int) error {
		return d.shut(by, a, t, seen, strings.TrimSpace(r.PostForm.Get("why")), r.PostForm.Get("again") == "yes")
	}))
	mux.HandleFunc("POST /counties", form(counties, func(r *http.Request, by string) (string, error) {
		g := r.PostForm.Get
		return "/counties", d.setCounty(by, g("agency_id"), County{Name: g("county"), PaysEMS: g("pays_ambulances"), District: g("hospital_district") == "yes", Phone: strings.TrimSpace(g("phone"))})
	}))
	return local(gate.Guard([]string{"/healthz", "/style.css"}, mux))
}

func sentence(err error) string {
	s := strings.TrimPrefix(err.Error(), errStep.Error()+": ")
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

var amount = regexp.MustCompile(`^\$?(\d{1,3}(?:,\d{3})+|\d{1,9})(?:\.(\d{2}))?$`)

// cents reads an amount as a person types it.
func cents(s string) (int64, error) {
	if s = strings.TrimSpace(s); s == "" {
		return 0, nil
	}
	m := amount.FindStringSubmatch(s)
	if m == nil {
		return 0, refuse("write the amount like 1,250.00")
	}
	d, err := strconv.ParseInt(strings.ReplaceAll(m[1], ",", ""), 10, 64)
	if err != nil || d > math.MaxInt64/200 {
		return 0, refuse("the amount is too big")
	}
	c, _ := strconv.ParseInt("0"+m[2], 10, 64)
	return d*100 + c, nil
}

// local answers only on this computer's own names, and takes a form only from our
// own page.
func local(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if from := r.Header.Get("Origin"); !here(host) || from != "" && from != "http://"+r.Host {
			http.Error(w, "this answers only on this computer, and only its own page", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin") // with no-referrer a browser sends "Origin: null" and our own form is refused
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}
