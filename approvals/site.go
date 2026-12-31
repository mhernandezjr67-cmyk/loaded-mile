package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"loadedmile/approvals/door"
)

const look, work = "bills.look", "bills.work" // the words of the shared sign-in

func answer(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v) //nolint:errcheck // the reader has gone away
}

// codeFor turns our own errors into an answer: whose fault it is, and the words.
func codeFor(err error) (int, string) {
	var no *notReady
	var other *refusal
	switch {
	case errors.As(err, &no):
		return 422, "missing"
	case errors.Is(err, errNoSuch):
		return 404, "not_found"
	case errors.Is(err, errGone):
		return 409, "gone"
	case errors.As(err, &other) && other.Status == 403:
		return 403, "not_allowed"
	case errors.As(err, &other) && other.Status < 500:
		return 422, "refused"
	}
	return 503, "try_again"
}

type board struct {
	Series []Series          `json:"series"`
	Asks   []Ask             `json:"requests"`
	Looked map[string]string `json:"dispatch_read_on"`
	Away   map[string]string `json:"dispatch_trouble"`
}

// list gives what a reader may see: rides nobody asked about, the first ones to be
// driven first, and the questions, open ones first.
func (d *Desk) list(may func(agency string) bool) board {
	d.book.mu.Lock()
	defer d.book.mu.Unlock()
	out := board{Series: []Series{}, Asks: []Ask{}, Looked: map[string]string{}, Away: map[string]string{}}
	for i := range d.book.series {
		s := d.book.series[i]
		if may(s.AgencyID) {
			p, ends := d.known(&s)
			s.Missing = missing(&s, p, ends, d.today(s.AgencyID))
			out.Series = append(out.Series, s)
		}
	}
	slices.SortStableFunc(out.Series, func(a, b Series) int { return strings.Compare(a.From, b.From) })
	for _, a := range d.book.Asks {
		if may(a.AgencyID) {
			out.Asks = append(out.Asks, *a)
		}
	}
	rank := func(a *Ask) int { // what waits for somebody comes first
		if i := slices.Index([]string{"needs_person", "unsure", "pending", "asking", "not_sent"}, a.Status); i >= 0 {
			return i
		}
		return 5
	}
	slices.SortStableFunc(out.Asks, func(a, b Ask) int {
		if x := rank(&a) - rank(&b); x != 0 {
			return x
		}
		return strings.Compare(b.On, a.On)
	})
	for _, a := range d.conf.Agencies {
		if may(a.AgencyID) {
			if v := d.book.looked[a.AgencyID]; v != "" {
				out.Looked[a.AgencyID] = v
			}
			if v := d.book.away[a.AgencyID]; v != "" {
				out.Away[a.AgencyID] = v
			}
		}
	}
	return out
}

func (d *Desk) site(g *door.Door, lacks string) http.Handler {
	m := http.NewServeMux()
	may := func(r *http.Request) func(string) bool {
		return func(agency string) bool {
			return door.Program(r.Context()) || door.Person(r.Context(), agency, look)
		}
	}
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, 200, map[string]bool{"ok": true, "test": true})
	})
	fail := func(w http.ResponseWriter, err error) {
		code, name := codeFor(err)
		if code == 503 {
			slog.Error("request", "error", err)
		}
		answer(w, code, map[string]string{"code": name, "message": err.Error()})
	}
	// whose finds the agency behind a series or a request, so that nobody reaches
	// into another one. Both look the same as something that does not exist.
	series := func(r *http.Request, key string) (*Series, *Person, [2]*Place) {
		s, p, ends := d.find(key)
		if s == nil || !may(r)(s.AgencyID) {
			return nil, nil, ends
		}
		return s, p, ends
	}
	asked := func(r *http.Request, id string) *Ask {
		if a := d.ask(id); a != nil && may(r)(a.AgencyID) {
			return a
		}
		return nil
	}
	who := func(r *http.Request, agency, typed string) (string, error) {
		name := strings.TrimSpace(door.Name(r.Context(), typed))
		if !door.Person(r.Context(), agency, work) {
			return "", &refusal{403, "You may look at this and not change it."}
		}
		if name == "" || len(name) > 100 {
			return "", &notReady{[]string{"your name"}}
		}
		return name, nil
	}

	m.HandleFunc("GET /v1/work", func(w http.ResponseWriter, r *http.Request) { answer(w, 200, d.list(may(r))) })
	// Look again now, without waiting for the next round.
	again := func(r *http.Request) {
		if lacks == "" {
			if err := d.look(r.Context()); err != nil {
				slog.Warn("not everything worked; trying again", "why", err)
			}
		}
	}
	m.HandleFunc("POST /v1/look", func(w http.ResponseWriter, r *http.Request) {
		again(r)
		answer(w, 200, d.list(may(r)))
	})
	m.HandleFunc("GET /v1/series/{id}", func(w http.ResponseWriter, r *http.Request) {
		s, p, ends := series(r, r.PathValue("id"))
		if s == nil {
			fail(w, errNoSuch)
			return
		}
		answer(w, 200, map[string]any{"series": s, "patient": p, "places": ends})
	})
	take := func(w http.ResponseWriter, r *http.Request, v any) bool {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<18))
		dec.DisallowUnknownFields()
		if err := dec.Decode(v); err != nil {
			answer(w, 400, map[string]string{"code": "bad_json", "message": "This is not JSON we can read: " + err.Error()})
			return false
		}
		return true
	}
	m.HandleFunc("PUT /v1/series/{id}", func(w http.ResponseWriter, r *http.Request) {
		s, _, _ := series(r, r.PathValue("id"))
		if s == nil {
			fail(w, errNoSuch)
			return
		}
		var in struct {
			By      string   `json:"by"`
			Patient Person   `json:"patient"`
			Places  [2]Place `json:"places"`
		}
		if !take(w, r, &in) {
			return
		}
		if _, err := who(r, s.AgencyID, in.By); err != nil {
			fail(w, err)
			return
		}
		if err := d.keep(s, tidy(in.Patient), [2]Place{tidyPlace(in.Places[0]), tidyPlace(in.Places[1])}); err != nil {
			fail(w, err)
			return
		}
		s, p, ends := series(r, s.Key)
		answer(w, 200, map[string]any{"series": s, "patient": p, "places": ends})
	})
	m.HandleFunc("POST /v1/series/{id}/ask", func(w http.ResponseWriter, r *http.Request) {
		s, _, _ := series(r, r.PathValue("id"))
		if s == nil {
			fail(w, errNoSuch)
			return
		}
		var in struct {
			By string `json:"by"`
		}
		if !take(w, r, &in) {
			return
		}
		by, err := who(r, s.AgencyID, in.By)
		if err == nil {
			var a *Ask
			if a, err = d.open(r.Context(), s.Key, by); err == nil {
				answer(w, 200, a)
				return
			}
		}
		fail(w, err)
	})
	m.HandleFunc("GET /v1/requests/{id}", func(w http.ResponseWriter, r *http.Request) {
		if a := asked(r, r.PathValue("id")); a != nil {
			answer(w, 200, a)
			return
		}
		fail(w, errNoSuch)
	})
	m.HandleFunc("POST /v1/requests/{id}/decision", func(w http.ResponseWriter, r *http.Request) {
		a := asked(r, r.PathValue("id"))
		if a == nil {
			fail(w, errNoSuch)
			return
		}
		var in Word
		if !take(w, r, &in) {
			return
		}
		by, err := who(r, a.AgencyID, in.By)
		if err == nil {
			in.By = by
			if a, err = d.decide(r.Context(), a.ID, in); err == nil {
				answer(w, 200, a)
				return
			}
		}
		fail(w, err)
	})

	// ---- the pages ----
	show := func(w http.ResponseWriter, code int, name string, v map[string]any) {
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		w.WriteHeader(code)
		if err := pages.ExecuteTemplate(w, name, v); err != nil {
			slog.Error("page", "error", err)
		}
	}
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		names := map[string]string{}
		for _, a := range d.conf.Agencies {
			names[a.AgencyID] = d.conf.name(a.AgencyID)
		}
		l := d.list(may(r))
		show(w, 200, "list", map[string]any{"Work": l, "Names": names, "Lacks": lacks, "Done": r.URL.Query().Get("done")})
	})
	m.HandleFunc("POST /{$}", func(w http.ResponseWriter, r *http.Request) {
		again(r)
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	form := func(w http.ResponseWriter, r *http.Request, code int, key, wrong string) {
		s, p, ends := series(r, key)
		if s == nil {
			show(w, 404, "gone", nil)
			return
		}
		show(w, code, "form", map[string]any{"S": s, "P": p, "Ends": ends, "Agency": d.conf.name(s.AgencyID), "Wrong": wrong, "Signed": door.Signed(r.Context()), "May": door.Person(r.Context(), s.AgencyID, work), "Kinds": kinds})
	}
	m.HandleFunc("GET /series/{id}", func(w http.ResponseWriter, r *http.Request) { form(w, r, 200, r.PathValue("id"), "") })
	m.HandleFunc("POST /series/{id}", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<18)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "That form could not be read.", 400)
			return
		}
		s, _, _ := series(r, r.PathValue("id"))
		if s == nil {
			show(w, 404, "gone", nil)
			return
		}
		f := r.PostForm.Get
		on := func(k string) bool { return f(k) != "" }
		p := Person{LastName: f("last_name"), FirstName: f("first_name"), BirthDate: f("birth_date"), Sex: f("sex"), MemberID: f("member_id"), Diagnoses: strings.FieldsFunc(f("diagnoses"), func(c rune) bool { return c == ',' || c == ' ' || c == ';' }),
			Reason: f("reason"), Stretcher: on("stretcher"), Bed: on("bed"), Restraint: on("restraint"), Cert: Cert{f("document_id"), f("signer_name"), f("signed_on"), on("certifies")}}
		ends := [2]Place{}
		for i, n := range []string{"from_", "to_"} {
			ends[i] = tidyPlace(Place{f(n + "letter"), f(n + "name"), f(n + "street"), f(n + "city"), f(n + "state"), f(n + "zip")})
		}
		by, err := who(r, s.AgencyID, f("by"))
		if err == nil {
			err = d.keep(s, tidy(p), ends)
		}
		if err == nil && f("do") == "ask" {
			var a *Ask
			if a, err = d.open(r.Context(), s.Key, by); err == nil {
				http.Redirect(w, r, "/requests/"+url.PathEscape(a.ID), http.StatusSeeOther)
				return
			}
		}
		if err != nil {
			code, _ := codeFor(err)
			form(w, r, code, s.Key, err.Error())
			return
		}
		http.Redirect(w, r, "/series/"+url.PathEscape(s.Key), http.StatusSeeOther)
	})
	one := func(w http.ResponseWriter, r *http.Request, code int, id, wrong string) {
		a := asked(r, id)
		if a == nil {
			show(w, 404, "gone", nil)
			return
		}
		show(w, code, "ask", map[string]any{"A": a, "Agency": d.conf.name(a.AgencyID), "Wrong": wrong, "Signed": door.Signed(r.Context()), "May": door.Person(r.Context(), a.AgencyID, work), "Waits": slices.Contains([]string{"pending", "needs_person", "unsure"}, a.Status)})
	}
	m.HandleFunc("GET /requests/{id}", func(w http.ResponseWriter, r *http.Request) { one(w, r, 200, r.PathValue("id"), "") })
	m.HandleFunc("POST /requests/{id}", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "That form could not be read.", 400)
			return
		}
		a := asked(r, r.PathValue("id"))
		if a == nil {
			show(w, 404, "gone", nil)
			return
		}
		f := r.PostForm.Get
		by, err := who(r, a.AgencyID, f("by"))
		if err == nil {
			_, err = d.decide(r.Context(), a.ID, Word{f("decision"), strings.TrimSpace(f("number")), f("valid_from"), f("valid_to"), by, f("reason")})
		}
		if err != nil {
			code, _ := codeFor(err)
			one(w, r, code, a.ID, err.Error())
			return
		}
		http.Redirect(w, r, "/requests/"+url.PathEscape(a.ID), http.StatusSeeOther)
	})
	inner := g.Guard([]string{"/healthz"}, http.NewCrossOriginProtection().Handler(m))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Without passes, a page elsewhere could give its own name the address of this
		// computer and read the list from the browser.
		if os.Getenv("LM_ACCESS_KEYS") == "" {
			h, _, err := net.SplitHostPort(r.Host)
			if err != nil {
				h = r.Host
			}
			if h != "localhost" && net.ParseIP(strings.Trim(h, "[]")) == nil {
				answer(w, 403, map[string]string{"code": "wrong_name", "message": "Open this program at its number, such as 127.0.0.1."})
				return
			}
		}
		inner.ServeHTTP(w, r)
	})
}

func tidy(p Person) Person {
	t := strings.TrimSpace
	p.LastName, p.FirstName, p.BirthDate, p.MemberID, p.Reason = t(p.LastName), t(p.FirstName), t(p.BirthDate), t(p.MemberID), t(p.Reason)
	p.Sex = strings.ToUpper(t(p.Sex))
	p.Cert.DocumentID, p.Cert.Signer, p.Cert.SignedOn = t(p.Cert.DocumentID), t(p.Cert.Signer), t(p.Cert.SignedOn)
	list := []string{}
	for _, c := range p.Diagnoses {
		if c = strings.ToUpper(t(c)); c != "" {
			list = append(list, c)
		}
	}
	p.Diagnoses = list
	return p
}

func tidyPlace(p Place) Place {
	t := strings.TrimSpace
	return Place{strings.ToUpper(t(p.Letter)), t(p.Name), t(p.Street), t(p.City), strings.ToUpper(t(p.State)), t(p.Zip)}
}

type kind struct{ Letter, Words string }

// kinds are the letters a claim uses for the two ends of a ride.
var kinds = []kind{{"R", "Home"}, {"H", "Hospital"}, {"N", "Skilled nursing facility"}, {"E", "Assisted living or care home"}, {"J", "Dialysis center"}, {"G", "Dialysis in a hospital"}, {"D", "Clinic or treatment place"}, {"P", "Doctor's office"}, {"I", "Transfer point"}, {"S", "Scene"}}

var words = map[string]string{"asking": "Being sent", "not_sent": "Never went out", "approved": "Approved", "denied": "Denied", "not_needed": "No approval needed", "pending": "The plan is looking", "needs_person": "Needs a person", "unsure": "Nobody knows whether it arrived", "never_arrived": "The plan never got it"}

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"status": func(s string) string {
		if w := words[s]; w != "" {
			return w
		}
		return s
	},
	"date": func(s string) string {
		if t, err := time.Parse(time.DateOnly, s); err == nil {
			return t.Format("Jan 2, 2006")
		}
		return s
	},
	"join": strings.Join,
	"pack": func(k []kind, p *Place, n, legend string) map[string]any {
		return map[string]any{"Kinds": k, "P": p, "N": n, "Legend": legend}
	},
	"miles": func(n int64) string {
		return strings.TrimSuffix(fmt.Sprintf("%d.%d", n/10, n%10), ".0")
	},
	"first": func(n int, l []string) []string { return l[:min(n, len(l))] },
	"plural": func(n int, one, many string) string {
		if n == 1 {
			return one
		}
		return many
	},
}).Parse(`{{define "top"}}<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{{.}}, Loaded Mile approvals</title><style>
:root{--ink:#1c2430;--soft:#55606f;--line:#d9dee5;--paper:#fff;--tint:#f4f6f8;--blue:#0a4a9e;--warm:#b3380a;--good:#0b6b3a}
@media(prefers-color-scheme:dark){:root{--ink:#e8ecf1;--soft:#a9b4c2;--line:#323b47;--paper:#12171d;--tint:#1b222b;--blue:#8dbdff;--warm:#ffab7a;--good:#7fd8a6}}
body{font:16px/1.5 system-ui,sans-serif;color:var(--ink);background:var(--paper);margin:0;border-top:4px solid #ea580c}main{max-width:52rem;margin:auto;padding:1rem}
h1{font-size:1.5rem;margin:.3rem 0}h2{font-size:1.15rem;margin:1.8rem 0 .6rem}a{color:var(--blue)}.soft{color:var(--soft);font-size:.9rem}
.card{border:1px solid var(--line);border-radius:8px;padding:.8rem 1rem;margin:0 0 .8rem}.card p{margin:.2rem 0}.warm{color:var(--warm);font-weight:600}.good{color:var(--good);font-weight:600}
.box{background:var(--tint);border-radius:6px;padding:.7rem .9rem;margin:.8rem 0}fieldset{border:1px solid var(--line);border-radius:8px;margin:0 0 1rem;padding:.6rem 1rem 1rem}legend{font-weight:600;padding:0 .3rem}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(13rem,1fr));gap:.7rem}label{display:block;font-size:.9rem}label.tick{display:flex;gap:.5rem;align-items:center;margin:.4rem 0}
input:not([type=checkbox]):not([type=radio]),select,textarea{font:inherit;width:100%;box-sizing:border-box;padding:.4rem .5rem;border:1px solid var(--soft);border-radius:6px;background:var(--paper);color:inherit}
button{font:inherit;font-weight:600;padding:.5rem 1rem;border-radius:6px;border:1px solid var(--blue);background:var(--paper);color:var(--blue);cursor:pointer;margin:0 .5rem .5rem 0}button.main{background:var(--blue);color:var(--paper)}
:focus-visible{outline:3px solid #ea580c;outline-offset:2px}ul{margin:.3rem 0;padding-left:1.2rem}</style></head><body><main><p class="soft">Test system. Every patient, plan and agency here is made up.</p>{{end}}
{{define "end"}}</main></body></html>{{end}}
{{define "list"}}{{$n := .Names}}{{template "top" "Rides that need a plan's yes"}}<h1>Rides that need a plan's yes</h1>
{{with .Lacks}}<p class="box"><b>Nothing is read yet.</b> {{.}}</p>{{end}}
{{range $a, $w := .Work.Away}}<p class="box warm">{{index $n $a}}: dispatch cannot be read now, so this list may be old. {{$w}}</p>{{end}}
<h2>Not asked yet</h2>{{if not .Lacks}}<form method="post" action="/"><button>Look in dispatch again</button></form>{{end}}{{range .Work.Series}}<section class="card"><p><a href="/series/{{.Key}}"><b>{{.Patient}}</b></a>, {{.Payer}} <span class="soft">{{index $n .AgencyID}}</span></p>
<p>{{len .Trips}} {{plural (len .Trips) "ride" "rides"}}{{if .RoundTrip}}, there and back{{end}}: {{(index .Ends 0).Name}} to {{(index .Ends 1).Name}}. First on <b>{{date .From}}</b>{{if ne .From .To}}, last on {{date .To}}{{end}}.</p>
{{if .Closed}}<p class="soft">Not from here. {{.Closed}}.</p>{{else if .Missing}}<p class="warm">{{len .Missing}} {{plural (len .Missing) "thing is" "things are"}} missing</p>{{else}}<p class="good">Ready to ask</p>{{end}}</section>{{else}}{{if and .Work.Looked (not .Work.Away)}}<p>Every planned ride that needs a plan's yes has one, or was asked about.</p>{{else}}<p>Dispatch was not read yet, so nobody knows.</p>{{end}}{{end}}
<h2>Asked</h2>{{range .Work.Asks}}<section class="card"><p><a href="/requests/{{.ID}}"><b>{{.Series.Patient}}</b></a>, {{.Series.Payer}} <span class="soft">{{index $n .AgencyID}}</span></p>
<p><span class="{{if eq .Status "approved"}}good{{else if ne .Status "asking"}}warm{{end}}">{{status .Status}}</span>{{with .Number}}, number {{.}}{{end}}. {{len .Series.Trips}} {{plural (len .Series.Trips) "ride" "rides"}} from {{date .Series.From}}.</p>{{with .Trouble}}<p class="warm">{{.}}</p>{{end}}</section>{{else}}<p>Nothing was asked yet.</p>{{end}}{{template "end"}}{{end}}
{{define "place"}}{{$k := .Kinds}}{{$p := .P}}{{$n := .N}}<fieldset><legend>{{.Legend}}</legend><div class="grid"><label>What kind of place<select name="{{$n}}letter"><option value=""></option>{{range $k}}<option value="{{.Letter}}"{{if eq .Letter $p.Letter}} selected{{end}}>{{.Words}}</option>{{end}}</select></label>
<label>Name<input name="{{$n}}name" value="{{$p.Name}}" maxlength="60"></label><label>Street<input name="{{$n}}street" value="{{$p.Street}}" maxlength="55"></label><label>City<input name="{{$n}}city" value="{{$p.City}}" maxlength="30"></label>
<label>State<input name="{{$n}}state" value="{{$p.State}}" maxlength="2"></label><label>ZIP code<input name="{{$n}}zip" value="{{$p.Zip}}" maxlength="10" inputmode="numeric"></label></div></fieldset>{{end}}
{{define "form"}}{{template "top" .S.Patient}}<p><a href="/">All rides</a></p><h1>{{.S.Patient}}</h1><p>{{.S.Payer}} <span class="soft">{{.Agency}}</span></p>
<p>{{len .S.Trips}} {{plural (len .S.Trips) "ride" "rides"}}{{if .S.RoundTrip}}, there and back{{end}}, level {{.S.Level}}, {{miles .S.Miles}} miles each way. First on <b>{{date .S.From}}</b>{{if ne .S.From .S.To}}, last on {{date .S.To}}{{end}}.</p>
<p class="soft">Trips {{join (first 8 .S.Trips) ", "}}{{if gt (len .S.Trips) 8}} and more{{end}}</p>
{{with .Wrong}}<p class="box warm" role="alert">{{.}}</p>{{end}}
{{if .S.Closed}}<p class="box">This cannot be asked from here. {{.S.Closed}}.</p>{{else}}{{if .S.Missing}}<div class="box"><b>Before the plan can be asked, add:</b><ul>{{range .S.Missing}}<li>{{.}}</li>{{end}}</ul></div>{{else}}<p class="box good">Everything is here. The plan can be asked.</p>{{end}}
{{if .May}}<form method="post"><fieldset><legend>Patient</legend><div class="grid"><label>First name<input name="first_name" value="{{.P.FirstName}}" maxlength="35"></label><label>Last name<input name="last_name" value="{{.P.LastName}}" maxlength="60"></label>
<label>Birth date<input type="date" name="birth_date" value="{{.P.BirthDate}}"></label><label>Sex on the plan's card<select name="sex"><option value=""></option><option value="F"{{if eq .P.Sex "F"}} selected{{end}}>Female</option><option value="M"{{if eq .P.Sex "M"}} selected{{end}}>Male</option><option value="U"{{if eq .P.Sex "U"}} selected{{end}}>Not stated</option></select></label>
<label>Member number<input name="member_id" value="{{.P.MemberID}}" maxlength="80"></label><label>Diagnosis codes, from the doctor's papers<input name="diagnoses" value="{{join .P.Diagnoses ", "}}" placeholder="N18.6, Z99.2"></label></div>
<label>Why this patient needs an ambulance, in the words of the papers<textarea name="reason" rows="2" maxlength="250">{{.P.Reason}}</textarea></label>
<label class="tick"><input type="checkbox" name="stretcher"{{if .P.Stretcher}} checked{{end}}>The papers say the patient has to be moved on a stretcher</label><label class="tick"><input type="checkbox" name="bed"{{if .P.Bed}} checked{{end}}>The papers say the patient is confined to bed</label><label class="tick"><input type="checkbox" name="restraint"{{if .P.Restraint}} checked{{end}}>The papers say the patient has to be restrained</label></fieldset>
{{template "place" (pack .Kinds (index .Ends 0) "from_" "From")}}{{template "place" (pack .Kinds (index .Ends 1) "to_" "To")}}
<fieldset><legend>Physician certification</legend><div class="grid"><label>Number of the paper<input name="document_id" value="{{.P.Cert.DocumentID}}" maxlength="80"></label><label>Who signed<input name="signer_name" value="{{.P.Cert.Signer}}" maxlength="80"></label><label>Signed on<input type="date" name="signed_on" value="{{.P.Cert.SignedOn}}"></label></div>
<label class="tick"><input type="checkbox" name="certifies"{{if .P.Cert.Certifies}} checked{{end}}>It says that other transport would not be safe</label></fieldset>
{{if not .Signed}}<label>Your name<input name="by" required maxlength="100" autocomplete="name"></label>{{end}}<p><button name="do" value="save">Save</button><button class="main" name="do" value="ask">Save and ask the plan</button></p><p class="soft">Asking sends the question to the plan. It is sent once, and only when nothing is missing.</p></form>{{end}}{{end}}{{template "end"}}{{end}}
{{define "ask"}}{{template "top" .A.Series.Patient}}<p><a href="/">All rides</a></p><h1>{{.A.Series.Patient}}: {{status .A.Status}}</h1><p>{{.A.Series.Payer}} <span class="soft">{{.Agency}}</span></p>{{with .Wrong}}<p class="box warm" role="alert">{{.}}</p>{{end}}
<p>{{.A.Why}}</p>{{with .A.Trouble}}<p class="box warm">{{.}}</p>{{end}}{{if .A.Number}}<p>Number <b>{{.A.Number}}</b>, good from {{date .A.ValidFrom}} to {{date .A.ValidTo}}. {{if .A.InBook}}Dispatch has it.{{else}}It is on its way to dispatch.{{end}}</p>{{end}}{{with .A.PlanFile}}<p>The plan's own file number is {{.}}.</p>{{end}}
<p>{{len .A.Series.Trips}} {{plural (len .A.Series.Trips) "ride" "rides"}} from {{date .A.Series.From}}{{if ne .A.Series.From .A.Series.To}} to {{date .A.Series.To}}{{end}}, {{(index .A.Series.Ends 0).Name}} to {{(index .A.Series.Ends 1).Name}}.</p><p class="soft">Asked by {{.A.By}}. Request {{.A.ID}}.{{with .A.Decided}} Entered by {{.By}}: {{.Reason}}{{end}}</p>
{{if .Waits}}{{with .A.Looked}}<p class="box">Asked again on {{date $.A.LookedOn}}: {{.}}</p>{{end}}{{end}}{{if and .Waits .May}}<h2>What did the plan say?</h2><form method="post"><fieldset><legend>From its letter, or by phone</legend><label class="tick"><input type="radio" name="decision" value="approved" required>Yes, approved</label><label class="tick"><input type="radio" name="decision" value="denied">No</label><label class="tick"><input type="radio" name="decision" value="never_arrived">It never got the question</label>
<div class="grid"><label>Approval number<input name="number" maxlength="50"></label><label>Good from<input type="date" name="valid_from" value="{{.A.Series.From}}"></label><label>Good to<input type="date" name="valid_to" value="{{.A.Series.To}}"></label></div><label>How you know<input name="reason" required maxlength="500" placeholder="Letter of June 3"></label></fieldset>{{if not .Signed}}<label>Your name<input name="by" required maxlength="100" autocomplete="name"></label>{{end}}<p><button class="main">Save</button></p></form>{{end}}{{template "end"}}{{end}}
{{define "gone"}}{{template "top" "Not here"}}<h1>This is not waiting any more</h1><p>Somebody asked the plan already, or dispatch changed the rides. <a href="/">See all rides</a>.</p>{{template "end"}}{{end}}`))
