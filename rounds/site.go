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
	"strings"
	"time"

	"loadedmile/app/parts"
	"loadedmile/rounds/door"
)

const look, work = "bills.look", "bills.work" // the words of the shared sign-in

func answer(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v) //nolint:errcheck // the reader has gone away
}

func problem(w http.ResponseWriter, code int, name, say string) {
	answer(w, code, map[string]string{"code": name, "message": say})
}

func (w *Walker) site(d *door.Door) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(rw http.ResponseWriter, _ *http.Request) {
		answer(rw, 200, map[string]bool{"ok": true, "test": true})
	})
	// mine leaves out what the reader may not see. Trouble of a whole errand has no agency.
	mine := func(r *http.Request, agency string, all bool) ([]Finding, []Visit) {
		list, visits := w.book.list(agency, all)
		out := list[:0]
		for _, f := range list {
			if door.Program(r.Context()) || door.Person(r.Context(), f.AgencyID, look) {
				out = append(out, f)
			}
		}
		return out, visits
	}
	m.HandleFunc("GET /v1/findings", func(rw http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		list, visits := mine(r, q.Get("agency_id"), q.Get("all") == "true")
		answer(rw, 200, map[string]any{"findings": list, "errands": visits})
	})
	settle := func(r *http.Request, id string, x Done) (int, string, string) {
		x.By, x.Note = strings.TrimSpace(door.Name(r.Context(), x.By)), strings.TrimSpace(x.Note)
		var f *Finding
		for _, y := range func() []Finding { l, _ := mine(r, "", true); return l }() {
			if y.ID == id {
				f = &y
			}
		}
		switch {
		case f == nil:
			return 404, "not_found", errNoSuch.Error()
		case !door.Person(r.Context(), f.AgencyID, work):
			return 403, "not_allowed", "You may look at this and not settle it."
		case x.By == "" || len(x.By) > 100:
			return 422, "who", "Say who you are."
		case len(x.Note) > 2000:
			return 422, "too_long", "Keep the note under 2,000 letters."
		}
		x.On = w.now().UTC().Format(time.RFC3339)
		if err := w.book.done(id, x); errors.Is(err, errNoSuch) {
			return 404, "not_found", err.Error()
		} else if err != nil {
			slog.Error("saving", "error", err)
			return 503, "try_again", "It could not be written to disk. Nothing was changed."
		}
		return 200, "", ""
	}
	m.HandleFunc("POST /v1/findings/{id}/done", func(rw http.ResponseWriter, r *http.Request) {
		var x struct{ By, Note string }
		dec := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 1<<16))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&x); err != nil {
			problem(rw, 400, "bad_json", "This is not JSON we can read: "+err.Error())
			return
		}
		if code, name, say := settle(r, r.PathValue("id"), Done{By: x.By, Note: x.Note}); code != 200 {
			problem(rw, code, name, say)
			return
		}
		answer(rw, 200, map[string]bool{"done": true})
	})
	m.HandleFunc("POST /done/{id}", func(rw http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(rw, r.Body, 1<<16)
		if err := r.ParseForm(); err != nil {
			http.Error(rw, "That form could not be read.", 400)
			return
		}
		if code, _, say := settle(r, r.PathValue("id"), Done{By: r.PostForm.Get("by"), Note: r.PostForm.Get("note")}); code != 200 {
			http.Error(rw, say, code)
			return
		}
		q := url.Values{}
		if a := r.PostForm.Get("agency"); a != "" {
			q.Set("agency_id", a)
		}
		http.Redirect(rw, r, "/?"+q.Encode(), http.StatusSeeOther)
	})
	m.HandleFunc("GET /{$}", func(rw http.ResponseWriter, r *http.Request) {
		agency := r.URL.Query().Get("agency_id")
		list, visits := mine(r, agency, false)
		names := map[string]string{}
		type choice struct {
			ID, Name string
			On       bool
		}
		agencies := []choice{}
		if set, err := parts.ReadSetup(w.conf.AppSetup); err == nil {
			for i := range set.Agencies {
				a := &set.Agencies[i]
				names[a.AgencyID] = a.Billing.Name
				if door.Person(r.Context(), a.AgencyID, look) {
					agencies = append(agencies, choice{a.AgencyID, a.Billing.Name, a.AgencyID == agency})
				}
			}
		}
		type card struct {
			Finding
			Agency, Money, By string
			Some              []string
			More              int
			May               bool
		}
		cards := []card{}
		for _, f := range list {
			c := card{Finding: f, Agency: first(names[f.AgencyID], f.AgencyID), May: door.Person(r.Context(), f.AgencyID, work)}
			if f.Cents > 0 {
				c.Money = dollars(f.Cents)
			}
			if t, err := time.Parse(time.DateOnly, f.Due); err == nil {
				c.By = t.Format("January 2, 2006")
			}
			c.Some = f.Trips[:min(12, len(f.Trips))]
			c.More = len(f.Trips) - len(c.Some)
			cards = append(cards, c)
		}
		h := rw.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		if err := page.Execute(rw, map[string]any{"Cards": cards, "Visits": visits, "Agencies": agencies, "Agency": agency, "Signed": door.Signed(r.Context()), "Missing": w.missing}); err != nil {
			slog.Error("page", "error", err)
		}
	})
	inner := d.Guard([]string{"/healthz"}, http.NewCrossOriginProtection().Handler(m))
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		// Without passes, a page elsewhere could give its own name the address of this
		// computer and read the list from the browser.
		if os.Getenv("LM_ACCESS_KEYS") == "" {
			h, _, err := net.SplitHostPort(r.Host)
			if err != nil {
				h = r.Host
			}
			if h != "localhost" && net.ParseIP(strings.Trim(h, "[]")) == nil {
				problem(rw, 403, "wrong_name", "Open this program at its number, such as 127.0.0.1.")
				return
			}
		}
		inner.ServeHTTP(rw, r)
	})
}

func dollars(c int64) string {
	s := fmt.Sprintf("%d", c/100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("$%s.%02d", s, c%100)
}

var errandNames = map[string]string{"enroll": "Enrollments and licenses", "coding": "Codes", "series": "Repeating rides", "owed": "Private plans and Texas law", "facilities": "Hospitals and nursing homes"}

var page = template.Must(template.New("").Funcs(template.FuncMap{
	"errand": func(s string) string {
		if n := errandNames[s]; n != "" {
			return n
		}
		return strings.ReplaceAll(s, "_", " ")
	},
	"when": func(s string) string {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return "never"
		}
		if z, err := time.LoadLocation("America/Chicago"); err == nil {
			t = t.In(z)
		}
		return t.Format("Jan 2, 3:04 PM")
	},
}).Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{{len .Cards}} to look at, Loaded Mile rounds</title>
<style>
:root{--ink:#1c2430;--soft:#55606f;--line:#d9dee5;--paper:#fff;--tint:#f4f6f8;--blue:#0a4a9e;--warm:#c2410c}
@media(prefers-color-scheme:dark){:root{--ink:#e8ecf1;--soft:#a9b4c2;--line:#323b47;--paper:#12171d;--tint:#1b222b;--blue:#8dbdff;--warm:#ffab7a}}
body{font:16px/1.5 system-ui,sans-serif;color:var(--ink);background:var(--paper);margin:0}main,header{max-width:52rem;margin:auto;padding:1rem}
header{border-top:4px solid #ea580c}h1{font-size:1.5rem;margin:.2rem 0}h2{font-size:1.05rem;margin:0}a{color:var(--blue)}
.card{border:1px solid var(--line);border-radius:8px;padding:1rem;margin:0 0 1rem}.top{display:flex;gap:1rem;justify-content:space-between;flex-wrap:wrap;color:var(--soft);font-size:.9rem}
.due{color:var(--warm);font-weight:600}.do{background:var(--tint);border-radius:6px;padding:.6rem .8rem;margin:.6rem 0}.trips{font-size:.85rem;color:var(--soft);overflow-wrap:anywhere}
pre{white-space:pre-wrap;background:var(--tint);padding:.8rem;border-radius:6px;font-size:.85rem}label{font-size:.9rem;margin-right:.6rem}
input,select{font:inherit;padding:.35rem .5rem;border:1px solid var(--soft);border-radius:6px;background:var(--paper);color:inherit;max-width:100%}
button{font:inherit;font-weight:600;padding:.4rem .9rem;border-radius:6px;border:1px solid var(--blue);background:var(--paper);color:var(--blue);cursor:pointer}
:focus-visible{outline:3px solid #ea580c;outline-offset:2px}table{border-collapse:collapse;width:100%;font-size:.9rem}td,th{text-align:left;padding:.4rem .5rem;border-bottom:1px solid var(--line);vertical-align:top}.bad{color:var(--warm)}
.wide{overflow-x:auto}@media(max-width:34rem){label{display:block;margin:0 0 .6rem}label input,label select{display:block;width:100%;box-sizing:border-box}}</style></head><body>
<header><p class="trips">Test system. Every patient, payer and agency here is made up.</p><h1>{{if .Cards}}{{len .Cards}} to look at{{else}}Nothing to look at{{end}}</h1>
{{if gt (len .Agencies) 1}}<form method="get"><label>Agency <select name="agency_id"><option value="">All</option>{{range .Agencies}}<option value="{{.ID}}"{{if .On}} selected{{end}}>{{.Name}}</option>{{end}}</select></label><button>Show</button></form>{{end}}</header>
<main>{{with .Missing}}<p class="do"><b>No errand goes yet.</b> {{.}}</p>{{end}}{{$signed := .Signed}}{{$agency := .Agency}}{{range .Cards}}<section class="card"><div class="top"><span>{{errand .Errand}}{{with .Agency}}, {{.}}{{end}}</span><span>{{with .Money}}{{.}} {{end}}{{with .By}}<span class="due">by {{.}}</span>{{end}}</span></div>
<h2>{{.Say}}</h2><p class="do">{{.Do}}</p>{{if .Trips}}<p class="trips">{{len .Trips}} {{if eq (len .Trips) 1}}trip{{else}}trips{{end}}: {{range $i, $t := .Some}}{{if $i}}, {{end}}{{$t}}{{end}}{{if .More}} and {{.More}} more{{end}}</p>{{end}}
{{range .Papers}}<details><summary>Draft for {{.TripID}}</summary><pre>{{.Text}}</pre></details>{{end}}
{{if .May}}<form method="post" action="/done/{{.ID}}"><input type="hidden" name="agency" value="{{$agency}}">{{if not $signed}}<label>Your name <input name="by" required maxlength="100" autocomplete="name"></label>{{end}}<label>Note <input name="note" maxlength="2000"></label><button>Dealt with</button></form>{{end}}</section>{{end}}
<h2>The rounds</h2><div class="wide"><table><tr><th>Errand</th><th>Last worked</th><th>What it did</th></tr>{{range .Visits}}<tr><td>{{errand .Errand}}</td><td>{{when .Good}}</td><td>{{if .Why}}<span class="bad">Not working since then: {{.Why}}</span>{{else}}{{.Told}}{{end}}</td></tr>{{end}}</table></div></main></body></html>`))
