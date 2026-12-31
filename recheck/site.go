package main

import (
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"loadedmile/recheck/door"
)

//go:embed page.html style.css
var files embed.FS

var page = template.Must(template.New("page.html").Funcs(template.FuncMap{
	"day": func(s string) string {
		if t, err := time.Parse(time.DateOnly, s); err == nil {
			return t.Format("Mon Jan 2, 2006")
		}
		return s
	},
	"join":  func(s []string) string { return strings.Join(s, ", ") },
	"title": func(k string) string { return titles[k] },
}).ParseFS(files, "page.html"))

// titles are the findings in a person's words.
var titles = map[string]string{
	"changed": "The insurance changed", "ended": "The insurance ended", "found": "Insurance was found", "new_number": "New member number", "pays_first": "Another insurance may pay first",
	"hospice": "Hospice", "died": "The patient may have died", "person": "A person has to ask", "no_answer": "No answer from the payer",
}

const look, work = "bills.look", "bills.work" // the words of the shared sign-in

// site is the page for people, and the same list as JSON for programs.
func (d *Desk) site(gate *door.Door, lacks string) http.Handler {
	send := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v) //nolint:errcheck // the reader has gone away
	}
	show := func(w http.ResponseWriter, r *http.Request, code int, trouble string) {
		p := struct {
			Work
			Lacks, Error, Name string
			Signed             bool
			May                map[string]bool
		}{Lacks: lacks, Error: trouble, Signed: door.Signed(r.Context()), May: map[string]bool{}}
		p.Work = d.work(func(a string) bool { return door.Person(r.Context(), a, look, work) })
		for _, a := range d.conf.Agencies {
			p.May[a.AgencyID] = door.Person(r.Context(), a.AgencyID, work)
		}
		if c, err := r.Cookie("recheck_name"); err == nil {
			p.Name, _ = url.QueryUnescape(c.Value)
		}
		var b strings.Builder
		if err := page.Execute(&b, p); err != nil {
			http.Error(w, "the page could not be made", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(code)
		w.Write([]byte(b.String())) //nolint:errcheck // the reader has gone away
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { send(w, 200, map[string]bool{"ok": true, "test": true}) })
	mux.HandleFunc("GET /style.css", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "style.css") })
	mux.HandleFunc("GET /v1/work", func(w http.ResponseWriter, r *http.Request) {
		if !door.Program(r.Context()) {
			send(w, 403, map[string]string{"code": "not_allowed", "message": "This address is for programs."})
			return
		}
		send(w, 200, d.work(func(string) bool { return true }))
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { show(w, r, 200, "") })
	mux.HandleFunc("POST /checks/{check_id}/done", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		if err := r.ParseForm(); err != nil {
			show(w, r, 400, "The form could not be read.")
			return
		}
		id := r.PathValue("check_id")
		d.mu.Lock()
		c := d.checks[id]
		d.mu.Unlock()
		if c == nil || !door.Person(r.Context(), c.AgencyID, work) {
			show(w, r, 404, "There is no such check for you.")
			return
		}
		by, note := strings.TrimSpace(door.Name(r.Context(), r.PostForm.Get("by"))), strings.TrimSpace(r.PostForm.Get("note"))
		if by == "" || note == "" {
			show(w, r, 422, "Give your name, and say what you found out.")
			return
		}
		switch err := d.done(id, by, note, r.PostForm.Get("asked_at")); {
		case errors.Is(err, errGone):
			show(w, r, 409, "Somebody was faster, or the payer was asked again meanwhile. Look at the list as it is now.")
			return
		case err != nil:
			show(w, r, 503, "It could not be saved. Try again.")
			return
		}
		if !door.Signed(r.Context()) {
			http.SetCookie(w, &http.Cookie{Name: "recheck_name", Value: url.QueryEscape(by), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 12 * 3600})
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	return local(gate.Guard([]string{"/healthz", "/style.css"}, mux))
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
