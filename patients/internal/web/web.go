// Package web serves three things from one address: the patient website, the
// staff pages, and the JSON interface.
package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"loadedmile/patients/internal/bill"
	"loadedmile/patients/internal/i18n"
	"loadedmile/patients/internal/pass"
	"loadedmile/patients/internal/qr"
	"loadedmile/patients/internal/rules"
)

//go:embed templates/*.html static/*
var files embed.FS

// Server answers web requests.
type Server struct {
	S      *bill.Service
	Secure bool // cookies only over https
	pages  map[string]*template.Template
	gate   *pass.File // when set, only people the access folder signed in get to the staff pages
}

// New builds the handler for everything.
func New(s *bill.Service) http.Handler {
	w := &Server{S: s, Secure: strings.HasPrefix(s.SiteURL, "https://"), pages: map[string]*template.Template{}, gate: pass.FromEnv("patients")}
	funcs := template.FuncMap{
		"t": i18n.T, "money": bill.Dollars, "day": i18n.Day, "code": bill.ShowCode, "law": func(k string) rules.Law { return rules.Laws[k] },
		"iso":    func(t time.Time) string { return t.Format(time.DateOnly) },
		"stamp":  func(t time.Time) string { return t.Format("2006-01-02 15:04") },
		"list":   func(s ...string) []string { return s },
		"words":  func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "_", " "), "approval:", "") },
		"starts": strings.HasPrefix,
		"trim":   strings.TrimPrefix,
		"plain":  func(c int64) string { return strings.NewReplacer("$", "", ",", "").Replace(bill.Dollars(c)) },
		"zones":  func() [][2]string { return zoneNames }, "roles": func() [][2]string { return roleNames }, "changed": changed,
		"short": func(s string) string { s, _, _ = strings.Cut(s, ":"); return s },
		"changeword": func(s string) string {
			_, last, _ := strings.Cut(s, ".")
			if w := map[string]string{"settings.agency": "What letters say", "settings.terms": "How patients are billed", "person.added": "Person added", "person.removed": "Person removed",
				"person.changed": "What a person may do", "person.new_link": "New link for a person", "person.joined": "Set up their sign-in", "key.made": "Key made", "key.ended": "Key ended", "agency.added": "Agency added"}[s]; w != "" {
				return w
			}
			return strings.ReplaceAll(last, "_", " ")
		},
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
		"otp": otp,
		"scan": func(email, secret string) template.HTML {
			pic, err := qr.SVG(string(otp(email, secret)), "Square code for your authenticator app")
			if err != nil { // a very long email address; the key can be typed
				return ""
			}
			return pic
		},
		"spaced": func(s string) string { // easier to type
			var b strings.Builder
			for i, r := range s {
				if i > 0 && i%4 == 0 {
					b.WriteByte(' ')
				}
				b.WriteRune(r)
			}
			return b.String()
		},
		"fields": func(j json.RawMessage) map[string]any { m := map[string]any{}; json.Unmarshal(j, &m); return m },
		"cents":  func(v any) string { f, _ := v.(float64); return bill.Dollars(int64(f)) },
	}
	for name, layout := range map[string]string{"signin": "layout", "bill": "layout", "pay": "layout", "insurance": "layout", "plan": "layout",
		"help": "layout", "dispute": "layout", "tell": "layout", "contact": "layout", "address": "layout", "rights": "layout", "photo": "layout", "payall": "layout",
		"staff_signin": "staff_layout", "staff_work": "staff_layout", "staff_find": "staff_layout", "staff_trip": "staff_layout",
		"staff_settings": "staff_layout", "staff_message": "staff_layout", "staff_agency": "staff_layout", "staff_join": "staff_layout"} {
		w.pages[name] = template.Must(template.New(layout+".html").Funcs(funcs).ParseFS(files, "templates/"+layout+".html", "templates/"+name+".html"))
	}
	m := http.NewServeMux()
	m.HandleFunc("GET /static/{file}", w.static)
	m.HandleFunc("GET /{$}", w.signInPage)
	m.HandleFunc("POST /{$}", w.signIn)
	m.HandleFunc("GET /rights", w.rights)
	m.HandleFunc("POST /signout", w.signOut)
	m.HandleFunc("GET /bill", w.patient(w.show("bill")))
	m.HandleFunc("GET /bill/letter/{id}", w.patient(w.letter))
	for name, post := range map[string]patientFunc{"pay": w.pay, "insurance": w.insurance, "plan": w.plan, "help": w.help,
		"dispute": w.dispute, "tell": w.tell, "contact": w.contact, "address": w.address, "payall": w.payAll} {
		m.HandleFunc("GET /bill/"+name, w.patient(w.show(name)))
		m.HandleFunc("POST /bill/"+name, w.patient(post))
	}
	m.HandleFunc("POST /bill/open", w.patient(w.open))
	m.HandleFunc("GET /bill/photo", w.patient(func(rw http.ResponseWriter, r *http.Request, v visit) { w.photoPage(rw, r, v, 200, "") }))
	m.HandleFunc("POST /bill/photo", w.patient(w.photo))
	w.staffRoutes(m)
	w.apiRoutes(m)
	return safeHeaders(cleanText(http.NewCrossOriginProtection().Handler(m)))
}

func safeHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Robots-Tag", "noindex")
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			h.Set("Cache-Control", "no-store")
		}
		most := int64(1 << 20)
		if isPhoto(r) {
			most = allPhotos
		}
		r.Body = http.MaxBytesReader(w, r.Body, most)
		next.ServeHTTP(w, r)
	})
}

func (w *Server) static(rw http.ResponseWriter, r *http.Request) {
	http.ServeFileFS(rw, r, files, "static/"+r.PathValue("file"))
}

func (w *Server) render(rw http.ResponseWriter, status int, page string, data any) {
	var b bytes.Buffer
	if err := w.pages[page].Execute(&b, data); err != nil {
		slog.Error("page", "page", page, "error", err)
		http.Error(rw, "Something went wrong. Try again in a minute.", 500)
		return
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.WriteHeader(status)
	b.WriteTo(rw)
}

func (w *Server) setCookie(rw http.ResponseWriter, name, value, path string, age time.Duration) {
	http.SetCookie(rw, &http.Cookie{Name: name, Value: value, Path: path, HttpOnly: true, Secure: w.Secure,
		SameSite: http.SameSiteLaxMode, MaxAge: int(age.Seconds())})
}

func cookie(r *http.Request, name string) string {
	if c, err := r.Cookie(name); err == nil {
		return c.Value
	}
	return ""
}

// problem turns any error into a page status and a phrase the patient can use.
func problem(err error) (int, string) {
	var p *bill.Problem
	if errors.As(err, &p) {
		if _, ok := i18n.Words["en"]["err."+p.Code]; ok {
			return p.Status, "err." + p.Code
		}
		return p.Status, "err.other"
	}
	slog.Error("request", "error", err)
	return 500, "err.other"
}

// page is what every patient page gets.
type page struct {
	L, Name, Err, Done string
	V                  *bill.PatientView
	F                  url.Values // what was typed, so an error never loses it
	Once, Path         string
	Reasons            []string
	Rights             []string
}

func (w *Server) lang(rw http.ResponseWriter, r *http.Request, fallback string) string {
	if l := r.URL.Query().Get("lang"); l == "en" || l == "es" {
		w.setCookie(rw, "lang", l, "/", 365*24*time.Hour)
		return l
	}
	if l := cookie(r, "lang"); l == "en" || l == "es" {
		return l
	}
	if fallback != "" {
		return fallback
	}
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Accept-Language")), "es") {
		return "es"
	}
	return "en"
}

func (w *Server) signInPage(rw http.ResponseWriter, r *http.Request) {
	p := page{L: w.lang(rw, r, ""), Name: "signin", Path: "/", F: url.Values{"code": {r.URL.Query().Get("code")}}}
	if r.URL.Query().Has("out") {
		p.Done = "in.out"
	}
	w.render(rw, 200, "signin", p)
}

func (w *Server) signIn(rw http.ResponseWriter, r *http.Request) {
	token, err := w.S.PatientSignIn(r.Context(), r.FormValue("code"), r.FormValue("birth"))
	if err != nil {
		status, msg := problem(err)
		w.render(rw, status, "signin", page{L: w.lang(rw, r, ""), Name: "signin", Path: "/", Err: msg, F: r.PostForm})
		return
	}
	w.setCookie(rw, "bill", token, "/", 12*time.Hour)
	http.Redirect(rw, r, "/bill", http.StatusSeeOther)
}

func (w *Server) signOut(rw http.ResponseWriter, r *http.Request) {
	for _, c := range []string{"bill", "staff"} {
		if v := cookie(r, c); v != "" {
			if err := w.S.SignOut(r.Context(), v); err != nil {
				slog.Error("sign out", "error", err)
			}
			w.setCookie(rw, c, "", "/", -time.Second)
		}
	}
	http.Redirect(rw, r, "/?out", http.StatusSeeOther)
}

func (w *Server) rights(rw http.ResponseWriter, r *http.Request) {
	p := page{L: w.lang(rw, r, ""), Name: "rights", Path: "/rights", Rights: []string{"medicaid_full", "qmb", "medicare_assignment",
		"tx_ground", "nsa_air", "workers_comp", "bankruptcy", "estate"}}
	if _, _, err := w.S.PatientSession(r.Context(), cookie(r, "bill")); err == nil {
		p.V = &bill.PatientView{}
	}
	w.render(rw, 200, "rights", p)
}

type visit struct{ agency, trip string }
type patientFunc func(http.ResponseWriter, *http.Request, visit)

// patient lets only a signed-in patient through.
func (w *Server) patient(f patientFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		agency, trip, err := w.S.PatientSession(r.Context(), cookie(r, "bill"))
		if errors.Is(err, bill.ErrSignIn) {
			http.Redirect(rw, r, "/", http.StatusSeeOther)
			return
		}
		if err != nil {
			w.fail(rw, r, err)
			return
		}
		f(rw, r, visit{agency, trip})
	}
}

func (w *Server) fail(rw http.ResponseWriter, r *http.Request, err error) {
	status, msg := problem(err)
	w.render(rw, status, "signin", page{L: w.lang(rw, r, ""), Name: "signin", Path: "/", Err: msg, F: url.Values{}})
}

func (w *Server) show(name string) patientFunc {
	return func(rw http.ResponseWriter, r *http.Request, v visit) { w.showWith(rw, r, v, name, 200, "") }
}

var doneKeys = map[string]string{"insurance": "ins.done", "plan": "plan.done", "help": "help.done", "dispute": "dis.done",
	"tell": "tell.done", "contact": "con.done", "address": "adr.done", "photo": "photo.done", "payall": "pay.done", "pay": "pay.done"}

func (w *Server) showWith(rw http.ResponseWriter, r *http.Request, v visit, name string, status int, errKey string) {
	view, err := w.S.View(r.Context(), v.agency, v.trip)
	if err != nil {
		w.fail(rw, r, err)
		return
	}
	p := page{L: w.lang(rw, r, view.A.Language), Name: name, V: &view, Err: errKey, F: r.PostForm, Path: r.URL.Path,
		Done: doneKeys[r.URL.Query().Get("done")], Once: rand.Text(), Reasons: bill.DisputeReasons}
	if p.F == nil {
		p.F = url.Values{}
	}
	if once := p.F.Get("once"); once != "" && errKey != "err.declined" {
		p.Once = once
	}
	w.render(rw, status, name, p)
}

// finish sends the patient back to the bill with a thank-you, or shows the
// same form again with what went wrong.
func (w *Server) finish(rw http.ResponseWriter, r *http.Request, v visit, name string, err error) {
	if err != nil {
		status, msg := problem(err)
		w.showWith(rw, r, v, name, status, msg)
		return
	}
	http.Redirect(rw, r, "/bill?done="+name, http.StatusSeeOther)
}

var moneyPattern = regexp.MustCompile(`^\$?\s*(\d{1,3}(?:,\d{3})+|\d{1,9})(?:\.(\d{1,2}))?$`)

// Cents reads an amount such as 25, 25.5 or $1,234.56.
func Cents(s string) (int64, bool) {
	m := moneyPattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	whole, err := strconv.ParseInt(strings.ReplaceAll(m[1], ",", ""), 10, 64)
	part, _ := strconv.ParseInt((m[2] + "00")[:2], 10, 64)
	return whole*100 + part, err == nil
}

func (w *Server) pay(rw http.ResponseWriter, r *http.Request, v visit) {
	c, ok := Cents(r.FormValue("amount"))
	if !ok {
		c = -1
	}
	w.finish(rw, r, v, "pay", w.S.Pay(r.Context(), v.agency, v.trip, c, r.FormValue("card"), r.FormValue("once")))
}

func (w *Server) payAll(rw http.ResponseWriter, r *http.Request, v visit) {
	c, ok := Cents(r.FormValue("total"))
	if !ok {
		c = -1
	}
	w.finish(rw, r, v, "payall", w.S.PayAll(r.Context(), v.agency, v.trip, c, r.FormValue("card"), r.FormValue("once")))
}

// open shows another bill of the same person.
func (w *Server) open(rw http.ResponseWriter, r *http.Request, v visit) {
	token, err := w.S.OpenOther(r.Context(), v.agency, v.trip, r.FormValue("trip"), cookie(r, "bill"))
	if err == nil {
		w.setCookie(rw, "bill", token, "/", 12*time.Hour)
	} else if status, _ := problem(err); status != http.StatusNotFound {
		w.fail(rw, r, err)
		return
	}
	http.Redirect(rw, r, "/bill", http.StatusSeeOther)
}

func (w *Server) insurance(rw http.ResponseWriter, r *http.Request, v visit) {
	var err error
	if r.FormValue("all") != "" {
		_, err = w.S.AddInsuranceToAll(r.Context(), v.agency, v.trip, insuranceOf(r))
	} else {
		_, err = w.S.AddInsurance(r.Context(), v.agency, v.trip, insuranceOf(r))
	}
	w.finish(rw, r, v, "insurance", err)
}

func (w *Server) plan(rw http.ResponseWriter, r *http.Request, v visit) {
	n, _ := strconv.Atoi(r.FormValue("months"))
	w.finish(rw, r, v, "plan", w.S.StartPlan(r.Context(), v.agency, v.trip, n))
}

func helpOf(r *http.Request) bill.Help {
	n, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("people")))
	c, ok := Cents(r.FormValue("income"))
	if !ok {
		c = -1
	}
	return bill.Help{Household: n, YearlyIncomeCents: c, Situation: r.FormValue("story")}
}

func (w *Server) help(rw http.ResponseWriter, r *http.Request, v visit) {
	var err error
	if r.FormValue("all") != "" {
		_, err = w.S.AskForHelpWithAll(r.Context(), v.agency, v.trip, helpOf(r))
	} else {
		err = w.S.AskForHelp(r.Context(), v.agency, v.trip, helpOf(r))
	}
	w.finish(rw, r, v, "help", err)
}

func (w *Server) dispute(rw http.ResponseWriter, r *http.Request, v visit) {
	w.finish(rw, r, v, "dispute", w.S.Dispute(r.Context(), v.agency, v.trip, bill.Dispute{Reason: r.FormValue("reason"), Text: r.FormValue("more")}))
}

func (w *Server) address(rw http.ResponseWriter, r *http.Request, v visit) {
	w.finish(rw, r, v, "address", w.S.SetAddress(r.Context(), v.agency, v.trip, addressOf(r), false))
}

func addressOf(r *http.Request) bill.Address {
	return bill.Address{Line1: r.FormValue("line1"), Line2: r.FormValue("line2"), City: r.FormValue("city"), State: r.FormValue("state"), Zip: r.FormValue("zip")}
}

func insuranceOf(r *http.Request) bill.Insurance {
	return bill.Insurance{Kind: r.FormValue("kind"), PayerName: r.FormValue("payer"),
		MemberID: r.FormValue("member"), GroupNumber: r.FormValue("group"), Relationship: r.FormValue("who"),
		HolderName: r.FormValue("holder"), HolderBirth: r.FormValue("holder_birth"), StartedOn: r.FormValue("start")}
}

func (w *Server) tell(rw http.ResponseWriter, r *http.Request, v visit) {
	what := r.FormValue("what")
	if what == bill.PauseAddress { // for the office only: it holds the person's other bills too
		what = ""
	}
	w.finish(rw, r, v, "tell", w.S.TakeNotice(r.Context(), v.agency, "patient", bill.Notice{TripID: v.trip, Type: what, Date: r.FormValue("date"), Detail: r.FormValue("more")}))
}

func (w *Server) contact(rw http.ResponseWriter, r *http.Request, v visit) {
	l := r.FormValue("language")
	err := w.S.SetContact(r.Context(), v.agency, v.trip, l, r.FormValue("email") != "", r.FormValue("text") != "")
	if err == nil {
		w.setCookie(rw, "lang", l, "/", 365*24*time.Hour)
	}
	w.finish(rw, r, v, "contact", err)
}

func (w *Server) letter(rw http.ResponseWriter, r *http.Request, v visit) {
	body, err := w.S.Letter(r.Context(), v.agency, v.trip, r.PathValue("id"))
	if err != nil {
		http.Redirect(rw, r, "/bill", http.StatusSeeOther)
		return
	}
	writeLetter(rw, body)
}

func writeLetter(rw http.ResponseWriter, body string) {
	rw.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(rw, body)
}

// ---- JSON interface ----

func writeJSON(rw http.ResponseWriter, status int, v any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	json.NewEncoder(rw).Encode(v)
}

func jsonError(rw http.ResponseWriter, err error) {
	var p *bill.Problem
	if !errors.As(err, &p) {
		slog.Error("api", "error", err)
		p = &bill.Problem{Status: 500, Code: "server_error", Text: "Something went wrong here. Nothing was saved. Send it again."}
	}
	writeJSON(rw, p.Status, p)
}

func (w *Server) apiRoutes(m *http.ServeMux) {
	key := func(f func(ctx context.Context, r *http.Request, agency string, body []byte) (any, error)) http.HandlerFunc {
		return func(rw http.ResponseWriter, r *http.Request) {
			k, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok {
				jsonError(rw, &bill.Problem{Status: 401, Code: "bad_key", Text: "Send the key as Authorization: Bearer <key>."})
				return
			}
			agency, err := w.S.KeyAgency(r.Context(), k)
			var body []byte
			if err == nil {
				if body, err = io.ReadAll(r.Body); err != nil {
					err = &bill.Problem{Status: 413, Code: "too_big", Text: "Send less than 1 MB."}
				}
			}
			var out any
			if err == nil {
				out, err = f(r.Context(), r, agency, body)
			}
			if err != nil {
				jsonError(rw, err)
				return
			}
			writeJSON(rw, 200, out)
		}
	}
	m.HandleFunc("GET /v1/health", func(rw http.ResponseWriter, r *http.Request) {
		if err := w.S.DB.Ping(r.Context()); err != nil {
			jsonError(rw, err)
			return
		}
		writeJSON(rw, 200, map[string]any{"ok": true, "mode": "test"})
	})
	m.HandleFunc("POST /v1/balances", key(func(ctx context.Context, r *http.Request, agency string, body []byte) (any, error) {
		return w.S.TakeBalance(ctx, agency, body)
	}))
	m.HandleFunc("GET /v1/trips/{trip_id}", key(func(ctx context.Context, r *http.Request, agency string, _ []byte) (any, error) {
		return w.S.Trip(ctx, agency, r.PathValue("trip_id"))
	}))
	m.HandleFunc("POST /v1/notices", key(func(ctx context.Context, r *http.Request, agency string, body []byte) (any, error) {
		var n bill.Notice
		if err := bill.Strict(body, &n); err != nil {
			return nil, err
		}
		if err := w.S.TakeNotice(ctx, agency, "system", n); err != nil {
			return nil, err
		}
		return w.S.Trip(ctx, agency, n.TripID)
	}))
	m.HandleFunc("GET /v1/events", key(func(ctx context.Context, r *http.Request, agency string, _ []byte) (any, error) {
		n, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil || n < 1 || n > 500 {
			n = 100
		}
		ev, err := w.S.Events(ctx, agency, n)
		if ev == nil {
			ev = []json.RawMessage{}
		}
		return map[string]any{"events": ev}, err
	}))
	m.HandleFunc("POST /v1/events/{event_id}/ack", key(func(ctx context.Context, r *http.Request, agency string, _ []byte) (any, error) {
		return map[string]any{"event_id": r.PathValue("event_id"), "acked": true}, w.S.Ack(ctx, agency, r.PathValue("event_id"))
	}))
	m.HandleFunc("POST /v1/texts/inbound", key(func(ctx context.Context, r *http.Request, agency string, body []byte) (any, error) {
		var in struct {
			Phone string `json:"phone"`
			Body  string `json:"body"`
		}
		if err := bill.Strict(body, &in); err != nil {
			return nil, err
		}
		stopped, err := w.S.TextReply(ctx, agency, in.Phone, in.Body)
		return map[string]any{"texts_stopped": stopped}, err
	}))
}
