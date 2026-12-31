// Package hub is the sign-in itself: the pages people see, and the JSON the other
// parts ask.
package hub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5/pgconn"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"rsc.io/qr"

	"loadedmile/access/door"
	"loadedmile/access/gate"
	"loadedmile/access/pass"
)

// Hub is the first site: sign-in, people, log and alerts.
type Hub struct {
	Door   *door.Door
	Gates  []*gate.Gate // in the order they are shown
	Site   string
	Secure bool
	Sample bool // made-up people: letters can be read on a page
	From   func(*http.Request) string
	Public pass.Keys
	Web    fs.FS
	pages  *template.Template
	cross  *http.CrossOriginProtection
	mu     sync.Mutex
	up     map[string]bool
	asked  time.Time
	counts map[string]*counted // by session
}

type navItem struct {
	At, Name string
	Here     bool
	N        int
}

type card struct {
	ID, Name, Text, At string
	Up                 bool
}

// few parts need no headings.
const few = 6

// cards is one group of parts on the first page.
type cards struct {
	Group string // empty: too few to need a heading
	Cards []card
}

// view is everything any page may show.
type view struct {
	Title, Err, Done, Next, Text, Life, SecretText, Older string
	Slim, Sample, CanLog, CanCheck, CanClose, All         bool
	Who                                                   *door.Who
	Me, P                                                 *door.Person
	Nav                                                   []navItem
	F                                                     url.Values
	Link                                                  *door.Link
	QR                                                    template.URL
	Spares, PartIDs                                       []string
	Cards                                                 []cards
	Agencies                                              map[string]string
	AgencyList                                            []door.Agency
	Names                                                 map[string]string
	Roles                                                 []door.Role
	People                                                []door.Person
	Lines                                                 []door.Line
	Open, Closed                                          []door.Alert
	Letters                                               []door.Letter
	Actions                                               [][2]string
	Samples                                               []door.SamplePerson
	Passkeys                                              []door.Passkey
	Browsers                                              []door.Browser
	CanPasskey                                            bool // browsers allow them at this address
}

var actions = [][2]string{{"look", "Opened a record"}, {"list", "Was shown a list"}, {"change", "Asked for a change"}, {"changed", "Changed"}, {"not_changed", "Change did not happen"}, {"not_shown", "Asked, and got nothing"}, {"refused", "Turned away"}, {"emergency", "Emergency access"},
	{"sign_in", "Signed in"}, {"sign_in_failed", "Wrong sign-in"}, {"sign_out", "Signed out"}, {"sign_in_changed", "Password, phone or codes"}, {"forgot", "Asked for a link"}, {"person_added", "Added a person"}, {"person_changed", "Changed a person"}, {"alert_closed", "Closed an alert"}, {"read_log", "Read the log"}, {"agency", "Saved an agency"}, {"service", "Key for a part"}}

var central = func() *time.Location {
	if l, err := time.LoadLocation("America/Chicago"); err == nil {
		return l
	}
	return time.UTC
}()

var aLink = regexp.MustCompile(`https?://\S+`)

// jobRow gives one line of the jobs form.
type jobRow struct {
	Roles    []door.Role
	Agencies []door.Agency
	All      bool
	G        door.Grant
}

func funcs() template.FuncMap {
	return template.FuncMap{
		"when": func(_ any, v any) (string, error) {
			var t time.Time
			switch x := v.(type) {
			case time.Time:
				t = x
			case *time.Time:
				t = *x
			case string:
				var err error
				if t, err = time.Parse(time.RFC3339, strings.Replace(x, "+00:00", "Z", 1)); err != nil {
					return x, nil
				}
			}
			return t.In(central).Format("Jan 2, 2006, 3:04:05 PM MST"), nil
		},
		"jobName": func(id string) string {
			for _, r := range door.Roles {
				if r.Role == id {
					return r.Name
				}
			}
			return id
		},
		"agencyName": func(v any, id string) string {
			if id == door.Everywhere {
				return "every agency"
			}
			if n := v.(*view).Agencies[id]; n != "" {
				return n
			}
			return id
		},
		"who": func(v any, id string) string {
			if n := v.(*view).Names[id]; n != "" {
				return n + " (" + id + ")"
			}
			return id
		},
		"action": func(id string) string {
			for _, a := range actions {
				if a[0] == id {
					return a[1]
				}
			}
			return id
		},
		"jobRow": func(v any, role, agency string) jobRow {
			x := v.(*view)
			return jobRow{x.Roles, x.AgencyList, x.All, door.Grant{Role: role, AgencyID: agency}}
		},
		"links": func(s string) template.HTML {
			var b strings.Builder
			at := 0
			for _, m := range aLink.FindAllStringIndex(s, -1) {
				b.WriteString(template.HTMLEscapeString(s[at:m[0]]))
				u := template.HTMLEscapeString(s[m[0]:m[1]])
				b.WriteString(`<a href="` + u + `">` + u + `</a>`)
				at = m[1]
			}
			b.WriteString(template.HTMLEscapeString(s[at:]))
			return template.HTML(b.String())
		},
	}
}

func (h *Hub) cookie(kind string) string {
	if h.Secure {
		return "__Host-lm_" + kind
	}
	return "lm_" + kind
}

func (h *Hub) setCookie(w http.ResponseWriter, kind, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: h.cookie(kind), Value: value, Path: "/", HttpOnly: true, Secure: h.Secure, SameSite: http.SameSiteLaxMode, MaxAge: age})
}

func read(r *http.Request, name string) string {
	if c, err := r.Cookie(name); err == nil {
		return c.Value
	}
	return ""
}

func (h *Hub) render(w http.ResponseWriter, status int, name string, v *view) {
	v.Sample, v.CanPasskey = h.Sample, h.Door.PasskeySite() != ""
	if v.F == nil {
		v.F = url.Values{}
	}
	var b bytes.Buffer
	if err := h.pages.ExecuteTemplate(&b, name, v); err != nil {
		slog.Error("page", "page", name, "error", err)
		http.Error(w, "Something went wrong. Try again in a minute.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	b.WriteTo(w) //nolint:errcheck // the reader has gone away
}

func explain(err error) (int, string) {
	var p *door.Problem
	if errors.As(err, &p) {
		return p.Status, p.Text
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && strings.HasPrefix(pg.Code, "22") {
		return http.StatusBadRequest, "Something in it cannot be kept, such as a zero byte or broken letters."
	}
	slog.Error("request", "error", err)
	return http.StatusServiceUnavailable, "Something went wrong here, and nothing was changed. Try again in a minute."
}

type handler func(w http.ResponseWriter, r *http.Request, v *view)

// in is for signed-in people. can names a permission they need somewhere.
func (h *Hub) in(can, title string, f handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		who, err := h.Door.Session(r.Context(), read(r, h.cookie("in")), true)
		if errors.Is(err, door.ErrOut) {
			http.Redirect(w, r, "/signin?"+url.Values{"next": {r.URL.RequestURI()}}.Encode(), http.StatusSeeOther)
			return
		}
		if err != nil {
			status, text := explain(err)
			h.render(w, status, "note", &view{Title: "Try again", Text: text, Slim: true})
			return
		}
		if err := r.ParseForm(); err != nil {
			h.render(w, http.StatusBadRequest, "note", &view{Title: "That did not arrive whole", Text: "Go back and send it again.", Slim: true})
			return
		}
		v := &view{Title: title, Who: who, F: r.Form, Roles: door.Roles, Actions: actions}
		if err := h.fill(r.Context(), v, r.URL.Path); err != nil {
			status, text := explain(err)
			h.render(w, status, "note", &view{Title: "Try again", Text: text, Slim: true})
			return
		}
		if can != "" && !who.Anywhere(can) {
			h.render(w, http.StatusForbidden, "note", h.with(v, "Not part of your job", "If you need this page, ask the person who manages your access."))
			return
		}
		f(w, r, v)
	}
}

func (h *Hub) with(v *view, title, text string) *view { v.Title, v.Text = title, text; return v }

func (h *Hub) fill(ctx context.Context, v *view, at string) error {
	list, err := h.Door.Agencies(ctx)
	if err != nil {
		return err
	}
	v.Agencies, v.Names = map[string]string{}, map[string]string{"server": "The server"}
	for _, a := range list {
		v.Agencies[a.AgencyID] = a.Name
	}
	v.AgencyList = list
	v.All = v.Who.Can(door.PeopleManage, door.Everywhere)
	v.CanLog = v.Who.Anywhere(door.LogLook)
	v.CanCheck = v.Who.Can(door.LogLook, door.Everywhere)
	v.CanClose = v.Who.Anywhere(door.PeopleManage)
	for _, g := range h.Gates {
		v.PartIDs = append(v.PartIDs, g.Part.ID)
	}
	if v.CanLog || v.Who.Anywhere(door.PeopleManage) {
		if v.Names, err = h.Door.NamesOf(ctx); err != nil {
			return err
		}
	}
	add := func(to, name string, n int) {
		v.Nav = append(v.Nav, navItem{to, name, at == to || to != "/" && strings.HasPrefix(at, to+"/"), n})
	}
	add("/", "First page", 0)
	if v.Who.Anywhere(door.PeopleManage) {
		add("/people", "People", 0)
	}
	if v.CanLog {
		open, err := h.Door.Alerts(ctx, v.Who, false)
		if err != nil {
			return err
		}
		add("/log", "Log", 0)
		add("/alerts", "Alerts", len(open))
		v.Open = open
	}
	if v.Who.Anywhere(door.EmergencyOpen) {
		add("/emergency", "Emergency", 0)
	}
	add("/account", "My sign-in", 0)
	return nil
}

// confirm takes the code from a form when the last one was a while ago.
func (h *Hub) confirm(r *http.Request, v *view) error {
	if v.Who.Fresh {
		return nil
	}
	return h.Door.Confirm(r.Context(), v.Who, r.PostForm.Get("code"))
}

// Handler serves the hub.
func (h *Hub) Handler() (http.Handler, error) {
	var err error
	if h.pages, err = template.New("").Funcs(funcs()).ParseFS(h.Web, "pages.html"); err != nil {
		return nil, err
	}
	h.cross, h.up = http.NewCrossOriginProtection(), map[string]bool{}
	files, err := fs.Sub(h.Web, "static")
	if err != nil {
		return nil, err
	}
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := h.Door.DB.Ping(r.Context()); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprintln(w, `{"ok":false}`)
			return
		}
		fmt.Fprintln(w, `{"ok":true,"part":"access"}`)
	})
	m.HandleFunc("GET /static/{file}", func(w http.ResponseWriter, r *http.Request) {
		if path.Ext(r.PathValue("file")) == ".woff2" {
			w.Header().Set("Content-Type", "font/woff2")
		}
		w.Header().Set("Cache-Control", "public, max-age=3600")
		http.ServeFileFS(w, r, files, r.PathValue("file"))
	})
	m.HandleFunc("GET /signin", func(w http.ResponseWriter, r *http.Request) {
		if _, err := h.Door.Session(r.Context(), read(r, h.cookie("in")), true); err == nil {
			http.Redirect(w, r, gate.Inside(r.FormValue("next")), http.StatusSeeOther)
			return
		}
		h.render(w, 200, "signin", &view{Title: "Sign in", Slim: true, Next: gate.Inside(r.FormValue("next"))})
	})
	m.HandleFunc("POST /signin", h.signIn)
	m.HandleFunc("GET /forgot", func(w http.ResponseWriter, r *http.Request) {
		h.render(w, 200, "forgot", &view{Title: "New password", Slim: true})
	})
	m.HandleFunc("POST /forgot", func(w http.ResponseWriter, r *http.Request) {
		email, from := r.PostFormValue("email"), h.From(r)
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
			defer cancel()
			if err := h.Door.Forgot(ctx, email, from); err != nil {
				slog.Error("a letter was not written", "error", err)
			}
		}()
		h.render(w, 200, "forgot", &view{Title: "New password", Slim: true, Done: "If that email has a sign-in here, a link is on its way. It works for 30 minutes."})
	})
	h.passkeys(m)
	m.HandleFunc("GET /set", func(w http.ResponseWriter, r *http.Request) { h.set(w, r, r.URL.Query().Get("link"), 200, "") })
	m.HandleFunc("POST /set", h.useLink)
	m.HandleFunc("GET /letters", h.letters)

	m.HandleFunc("GET /{$}", h.in("", "First page", h.home))
	m.HandleFunc("GET /waiting", h.in("", "What waits", h.waiting))
	m.HandleFunc("GET /go", h.in("", "Open a part", h.goTo))
	m.HandleFunc("GET /account", h.in("", "My sign-in", h.account))
	m.HandleFunc("POST /account", h.in("", "My sign-in", h.changeAccount))
	m.HandleFunc("GET /people", h.in(door.PeopleManage, "People", h.people))
	m.HandleFunc("POST /people", h.in(door.PeopleManage, "People", h.invite))
	m.HandleFunc("GET /people/{user_id}", h.in(door.PeopleManage, "Person", h.person))
	m.HandleFunc("POST /people/{user_id}", h.in(door.PeopleManage, "Person", h.changePerson))
	m.HandleFunc("GET /log", h.in(door.LogLook, "Who looked at what", h.log))
	m.HandleFunc("GET /log.csv", h.in(door.LogLook, "Log", h.logFile))
	m.HandleFunc("POST /log/check", h.in(door.LogLook, "Who looked at what", h.checkLog))
	m.HandleFunc("GET /alerts", h.in(door.LogLook, "Alerts", h.alerts))
	m.HandleFunc("POST /alerts", h.in(door.LogLook, "Alerts", h.closeAlert))
	m.HandleFunc("GET /emergency", h.in(door.EmergencyOpen, "Emergency access", h.emergency))
	m.HandleFunc("POST /emergency", h.in(door.EmergencyOpen, "Emergency access", h.openEmergency))
	h.service(m)

	forms := "'self'"
	for _, g := range h.Gates {
		forms += " " + g.Site // a sign-in ends on the part the person was going to
	}
	csp := "default-src 'none'; style-src 'self'; font-src 'self'; script-src 'self'; connect-src 'self'; img-src data:; form-action " + forms + "; base-uri 'none'; frame-ancestors 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Content-Security-Policy", csp)
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "same-origin")
		hd.Set("Cache-Control", "no-store")
		hd.Set("Cross-Origin-Opener-Policy", "same-origin")
		if h.Secure {
			hd.Set("Strict-Transport-Security", "max-age=31536000")
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if gate.Keeper(w, r, h.Door, h.cross, h.Site, func(used bool) (*door.Who, error) {
			return h.Door.Session(r.Context(), read(r, h.cookie("in")), used)
		}, func() { h.setCookie(w, "in", "", -1) }) {
			return
		}
		if err := h.cross.Check(r); err != nil {
			http.Error(w, "That came from another web site, so it was not done.", http.StatusForbidden)
			return
		}
		m.ServeHTTP(w, r)
	}), nil
}

func (h *Hub) signIn(w http.ResponseWriter, r *http.Request) {
	next := gate.Inside(r.PostFormValue("next"))
	token, device, err := h.Door.SignIn(r.Context(), door.Try{Email: r.PostFormValue("email"), Password: r.PostFormValue("password"), Code: r.PostFormValue("code"), Device: read(r, h.cookie("device")), Address: h.From(r), Browser: r.UserAgent()})
	if err != nil {
		status, text := explain(err)
		h.render(w, status, "signin", &view{Title: "Sign in", Slim: true, Next: next, Err: text, F: url.Values{"email": {r.PostFormValue("email")}}})
		return
	}
	h.begin(w, r, token, device)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// begin gives the browser its new session, and never carries on with an older one.
func (h *Hub) begin(w http.ResponseWriter, r *http.Request, token, device string) {
	if old := read(r, h.cookie("in")); old != "" {
		if who, err := h.Door.Session(r.Context(), old, false); err == nil {
			h.Door.SignOut(r.Context(), who) //nolint:errcheck // it ends by itself soon
		}
	}
	h.setCookie(w, "in", token, 0)
	h.setCookie(w, "device", device, 400*24*3600)
}

func (h *Hub) set(w http.ResponseWriter, r *http.Request, token string, status int, problem string) {
	l, err := h.Door.Link(r.Context(), token)
	if err != nil {
		status, text := explain(err)
		h.render(w, status, "note", &view{Title: "This link does not work", Text: text, Slim: true})
		return
	}
	v := &view{Title: map[string]string{"invite": "Welcome", "password": "New password", "phone": "New phone"}[l.Kind], Slim: true, Link: l, Err: problem, F: url.Values{"link": {token}}}
	if l.Secret != "" {
		u := "otpauth://totp/" + url.PathEscape("Loaded Mile:"+l.Email) + "?" + url.Values{"secret": {l.Secret}, "issuer": {"Loaded Mile"}}.Encode()
		c, err := qr.Encode(strings.ReplaceAll(u, "+", "%20"), qr.M)
		if err != nil {
			slog.Error("the picture for the phone was not made", "error", err)
		} else {
			c.Scale = 4
			v.QR = template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(c.PNG()))
		}
		for i := 0; i < len(l.Secret); i += 4 {
			v.SecretText += l.Secret[i:min(i+4, len(l.Secret))] + " "
		}
	}
	h.render(w, status, "set", v)
}

func (h *Hub) useLink(w http.ResponseWriter, r *http.Request) {
	token := r.PostFormValue("link")
	spares, err := h.Door.UseLink(r.Context(), token, r.PostFormValue("password"), r.PostFormValue("code"), h.From(r))
	if err != nil {
		status, text := explain(err)
		h.set(w, r, token, status, text)
		return
	}
	h.setCookie(w, "in", "", -1)
	if len(spares) == 0 {
		h.render(w, 200, "note", &view{Title: "Your new password is set", Text: "Every browser was signed out. Sign in with the new one.", Slim: true})
		return
	}
	h.render(w, 200, "spares", &view{Title: "Save your spare codes", Slim: true, Spares: spares})
}

func (h *Hub) letters(w http.ResponseWriter, r *http.Request) {
	if !h.Sample {
		http.NotFound(w, r)
		return
	}
	l, err := h.Door.Letters(r.Context(), r.URL.Query().Get("email"), 50)
	if err != nil {
		status, text := explain(err)
		h.render(w, status, "note", &view{Title: "Try again", Text: text, Slim: true})
		return
	}
	codes, err := h.Door.SampleCodes(r.Context())
	if err != nil {
		slog.Error("the sample codes", "error", err)
	}
	h.render(w, 200, "letters", &view{Title: "Letters and codes", Letters: l, Samples: codes})
}

// running asks each part whether it is there, at most every five seconds.
func (h *Hub) running(ctx context.Context) map[string]bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if time.Since(h.asked) < 5*time.Second {
		return h.up
	}
	var wg sync.WaitGroup
	ok := make([]bool, len(h.Gates))
	for i, g := range h.Gates {
		wg.Go(func() { ok[i] = g.Running(ctx) })
	}
	wg.Wait()
	h.up, h.asked = map[string]bool{}, time.Now()
	for i, g := range h.Gates {
		h.up[g.Part.ID] = ok[i]
	}
	return h.up
}

func (h *Hub) home(w http.ResponseWriter, r *http.Request, v *view) {
	v.Title = "Hello, " + v.Who.Name
	up := h.running(r.Context())
	var on, off []*gate.Gate
	for _, g := range h.Gates {
		if g.MayOpen(v.Who) && up[g.Part.ID] {
			on = append(on, g)
		} else if g.MayOpen(v.Who) {
			off = append(off, g)
		}
	}
	add := func(name, group string, list []*gate.Gate) {
		x := cards{Group: name}
		for _, g := range list {
			if group == "" || g.Part.Group == group {
				x.Cards = append(x.Cards, card{g.Part.ID, g.Part.Name, g.Part.Text, g.Site + g.Part.Home + map[bool]string{true: "/"}[g.Part.Home == ""], up[g.Part.ID]})
			}
		}
		if len(x.Cards) > 0 {
			v.Cards = append(v.Cards, x)
		}
	}
	if len(on)+len(off) <= few {
		add("", "", append(on, off...))
	} else {
		for _, name := range gate.Groups {
			add(name, name, on)
		}
		add("Not running now", "", off)
	}
	h.render(w, 200, "home", v)
}

func (h *Hub) goTo(w http.ResponseWriter, r *http.Request, v *view) {
	q := r.URL.Query()
	i := slices.IndexFunc(h.Gates, func(g *gate.Gate) bool { return g.Part.ID == q.Get("part") })
	if i < 0 || len(q.Get("state")) != 43 {
		h.render(w, http.StatusNotFound, "note", h.with(v, "There is no such part", "Open it from the first page."))
		return
	}
	g := h.Gates[i]
	if !g.MayOpen(v.Who) {
		h.render(w, http.StatusForbidden, "note", h.with(v, "Not part of your job", "Your job does not include "+g.Part.Name+". If you need it, ask the person who manages your access."))
		return
	}
	code, err := h.Door.Carry(r.Context(), v.Who, g.Part.ID, q.Get("state"))
	if err != nil {
		status, text := explain(err)
		h.render(w, status, "note", h.with(v, "Try again", text))
		return
	}
	http.Redirect(w, r, g.Site+"/_access/enter?"+url.Values{"code": {code}, "back": {gate.Inside(q.Get("back"))}}.Encode(), http.StatusSeeOther)
}

func (h *Hub) account(w http.ResponseWriter, r *http.Request, v *view) { h.showAccount(w, r, v, nil) }

func (h *Hub) showAccount(w http.ResponseWriter, r *http.Request, v *view, err error) {
	status := 200
	if err != nil {
		status, v.Err = explain(err)
	}
	me, err := h.Door.Person(r.Context(), v.Who, v.Who.UserID)
	if err != nil {
		status, text := explain(err)
		h.render(w, status, "note", h.with(v, "Try again", text))
		return
	}
	if v.Browsers, err = h.Door.Browsers(r.Context(), v.Who); err == nil {
		v.Passkeys, err = h.Door.Passkeys(r.Context(), v.Who.UserID)
	}
	if err != nil {
		status, text := explain(err)
		h.render(w, status, "note", h.with(v, "Try again", text))
		return
	}
	v.Me = me
	if v.Done == "" && r.URL.Query().Get("done") == "passkey" {
		v.Done = "Your passkey is saved. Next time, choose Use a passkey."
	}
	h.render(w, status, "account", v)
}

func (h *Hub) changeAccount(w http.ResponseWriter, r *http.Request, v *view) {
	do := r.PostForm.Get("do")
	var err error
	if do != "others" && do != "browser" {
		err = h.confirm(r, v)
	}
	if err == nil {
		switch do {
		case "password", "phone":
			err = h.Door.OwnLink(r.Context(), v.Who, do)
			v.Done = "The link is on its way to " + v.Who.Email + "."
		case "spares":
			var spares []string
			if spares, err = h.Door.NewSpares(r.Context(), v.Who); err == nil {
				v.Title, v.Slim, v.Spares = "Save your spare codes", true, spares
				h.render(w, 200, "spares", v)
				return
			}
		case "passkey":
			err = h.Door.RemovePasskey(r.Context(), v.Who, r.PostForm.Get("id"))
			v.Done = "That passkey no longer works here."
		case "browser":
			err = h.Door.SignOutOne(r.Context(), v.Who, r.PostForm.Get("id"))
			v.Done = "That browser is signed out."
		case "others":
			err = h.Door.SignOutOthers(r.Context(), v.Who)
			v.Done = "Every other browser is signed out."
		}
	}
	if err != nil {
		v.Done = ""
	}
	h.showAccount(w, r, v, err)
}

func grants(f url.Values) []door.Grant {
	out := []door.Grant{}
	for i, role := range f["role"] {
		if role != "" && i < len(f["agency_id"]) {
			if g := (door.Grant{Role: role, AgencyID: f["agency_id"][i]}); !slices.Contains(out, g) {
				out = append(out, g)
			}
		}
	}
	return out
}

// mine keeps the choices to what the person may hand out.
func mine(v *view) {
	if v.All {
		return
	}
	v.Roles = slices.DeleteFunc(slices.Clone(v.Roles), func(r door.Role) bool { return r.Role != "dispatcher" && r.Role != "crew" })
	v.AgencyList = slices.DeleteFunc(slices.Clone(v.AgencyList), func(a door.Agency) bool { return !v.Who.Can(door.PeopleManage, a.AgencyID) })
}

func (h *Hub) people(w http.ResponseWriter, r *http.Request, v *view) { h.showPeople(w, r, v, 200) }

func (h *Hub) showPeople(w http.ResponseWriter, r *http.Request, v *view, status int) {
	mine(v)
	var err error
	if v.People, err = h.Door.People(r.Context(), v.Who); err != nil {
		status, text := explain(err)
		h.render(w, status, "note", h.with(v, "Try again", text))
		return
	}
	if v.Done == "" && r.URL.Query().Get("done") != "" {
		v.Done = "Added. The link is on its way to them."
	}
	h.render(w, status, "people", v)
}

func (h *Hub) invite(w http.ResponseWriter, r *http.Request, v *view) {
	err := h.confirm(r, v)
	if err == nil {
		_, err = h.Door.Invite(r.Context(), v.Who, strings.TrimSpace(r.PostForm.Get("user_id")), r.PostForm.Get("email"), r.PostForm.Get("name"), grants(r.PostForm))
	}
	if err != nil {
		status, text := explain(err)
		v.Err = text
		h.showPeople(w, r, v, status)
		return
	}
	http.Redirect(w, r, "/people?done=1", http.StatusSeeOther)
}

func (h *Hub) person(w http.ResponseWriter, r *http.Request, v *view) { h.showPerson(w, r, v, nil) }

func (h *Hub) showPerson(w http.ResponseWriter, r *http.Request, v *view, err error) {
	status := 200
	if err != nil {
		status, v.Err = explain(err)
	}
	p, err := h.Door.Person(r.Context(), v.Who, r.PathValue("user_id"))
	if err != nil {
		status, text := explain(err)
		h.render(w, status, "note", h.with(v, "Person", text))
		return
	}
	mine(v)
	v.P, v.Title = p, p.Name
	if v.Err == "" && r.URL.Query().Get("done") != "" {
		v.Done = "Done."
	}
	h.render(w, status, "person", v)
}

func (h *Hub) changePerson(w http.ResponseWriter, r *http.Request, v *view) {
	id, f, ctx := r.PathValue("user_id"), r.PostForm, r.Context()
	err := h.confirm(r, v)
	if err == nil {
		switch f.Get("do") {
		case "jobs":
			err = h.Door.SetJobs(ctx, v.Who, id, grants(f))
		case "names":
			names := []door.PartName{}
			for i := range f["their_id"] {
				if i < len(f["part"]) && i < len(f["agency_id"]) && strings.TrimSpace(f["their_id"][i]) != "" {
					names = append(names, door.PartName{Part: strings.TrimSpace(f["part"][i]), AgencyID: strings.TrimSpace(f["agency_id"][i]), TheirID: f["their_id"][i]})
				}
			}
			err = h.Door.SetNames(ctx, v.Who, id, names)
		case "phone", "invite":
			err = h.Door.SendLink(ctx, v.Who, id, f.Get("do"))
		case "remove":
			if f.Get("confirm") != id {
				err = &door.Problem{Status: 400, Code: "confirm", Text: "Type their user ID exactly, so nobody is removed by a slip."}
				break
			}
			err = h.Door.Remove(ctx, v.Who, id)
		default:
			err = &door.Problem{Status: 400, Code: "do", Text: "Choose what to do."}
		}
	}
	if err != nil {
		h.showPerson(w, r, v, err)
		return
	}
	http.Redirect(w, r, "/people/"+url.PathEscape(id)+"?done=1", http.StatusSeeOther)
}

func find(f url.Values) door.Find {
	before, _ := strconv.ParseInt(f.Get("before"), 10, 64)
	return door.Find{UserID: strings.TrimSpace(f.Get("user_id")), AgencyID: f.Get("agency_id"), TripID: strings.TrimSpace(f.Get("trip_id")), Action: f.Get("action"), From: f.Get("from"), To: f.Get("to"), Before: before}
}

func (h *Hub) log(w http.ResponseWriter, r *http.Request, v *view) { h.showLog(w, r, v) }

func (h *Hub) showLog(w http.ResponseWriter, r *http.Request, v *view) {
	v.AgencyList = slices.DeleteFunc(slices.Clone(v.AgencyList), func(a door.Agency) bool { return !v.Who.Can(door.LogLook, a.AgencyID) })
	status := 200
	lines, err := h.Door.Lines(r.Context(), v.Who, find(v.F))
	if err != nil {
		status, v.Err = explain(err)
	}
	v.Lines = lines
	if len(lines) == 100 {
		q := url.Values{}
		for k, x := range v.F {
			q[k] = x
		}
		q.Set("before", strconv.FormatInt(lines[len(lines)-1].Seq, 10))
		v.Older = "/log?" + q.Encode()
	}
	h.render(w, status, "log", v)
}

func (h *Hub) checkLog(w http.ResponseWriter, r *http.Request, v *view) {
	if !v.CanCheck {
		h.render(w, http.StatusForbidden, "note", h.with(v, "Not part of your job", "Only someone who may read the log of every agency can check it."))
		return
	}
	_, err := h.Door.Seal(r.Context())
	var got *door.Verified
	if err == nil {
		got, err = h.Door.Verify(r.Context(), h.Public, h.Door.SealFile())
	}
	var t *door.ErrTampered
	switch {
	case errors.As(err, &t):
		v.Err = "Someone changed the log: " + t.What + "."
	case err != nil:
		_, v.Err = explain(err)
	default:
		v.Done = fmt.Sprintf("All %d lines are as they were written. %d seals agree.", got.Lines, got.Seals)
	}
	h.showLog(w, r, v)
}

// logFile gives the same lines for a spreadsheet, up to 50,000.
func (h *Hub) logFile(w http.ResponseWriter, r *http.Request, v *view) {
	f := find(v.F)
	f.Limit = 1000
	var all []door.Line
	for len(all) < 50_000 {
		l, err := h.Door.Lines(r.Context(), v.Who, f)
		if err != nil {
			status, text := explain(err)
			h.render(w, status, "note", h.with(v, "The file was not made", text))
			return
		}
		all = append(all, l...)
		if len(l) < f.Limit {
			break
		}
		f.Before = l[len(l)-1].Seq
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="access-log.csv"`)
	c := csv.NewWriter(w)
	c.Write([]string{"line", "at_utc", "user_id", "name", "action", "what", "part", "agency_id", "trip_id", "trips_in_list", "emergency", "address"}) //nolint:errcheck // the reader has gone away
	for _, l := range all {
		row := []string{strconv.FormatInt(l.Seq, 10), l.At.UTC().Format(time.RFC3339), l.UserID, v.Names[l.UserID], l.Action, l.What, l.Part, l.AgencyID, l.TripID, strings.Join(l.Trips, " "), l.Emergency, l.Address}
		for i, s := range row {
			if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
				row[i] = "'" + s // a spreadsheet would run it as a formula
			}
		}
		c.Write(row) //nolint:errcheck // the reader has gone away
	}
	c.Flush()
}

func (h *Hub) alerts(w http.ResponseWriter, r *http.Request, v *view) { h.showAlerts(w, r, v, nil) }

func (h *Hub) showAlerts(w http.ResponseWriter, r *http.Request, v *view, err error) {
	status := 200
	if err != nil {
		status, v.Err = explain(err)
	}
	if v.Closed, err = h.Door.Alerts(r.Context(), v.Who, true); err != nil {
		status, v.Err = explain(err)
	}
	h.render(w, status, "alerts", v)
}

func (h *Hub) closeAlert(w http.ResponseWriter, r *http.Request, v *view) {
	id, _ := strconv.ParseInt(r.PostForm.Get("alert_id"), 10, 64)
	if err := h.Door.CloseAlert(r.Context(), v.Who, id, r.PostForm.Get("note")); err != nil {
		h.showAlerts(w, r, v, err)
		return
	}
	http.Redirect(w, r, "/alerts", http.StatusSeeOther)
}

func (h *Hub) emergency(w http.ResponseWriter, _ *http.Request, v *view) { h.showEmergency(w, v, nil) }

func (h *Hub) showEmergency(w http.ResponseWriter, v *view, err error) {
	status := 200
	if err != nil {
		status, v.Err = explain(err)
	}
	v.Life = "one hour"
	h.render(w, status, "emergency", v)
}

func (h *Hub) openEmergency(w http.ResponseWriter, r *http.Request, v *view) {
	err := h.confirm(r, v)
	if err == nil {
		_, err = h.Door.OpenEmergency(r.Context(), v.Who, r.PostForm.Get("agency_id"), r.PostForm.Get("reason"))
	}
	if err != nil {
		h.showEmergency(w, v, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

/* ---- the JSON the other parts ask ---- */

func (h *Hub) service(m *http.ServeMux) {
	say := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v) //nolint:errcheck // the reader has gone away
	}
	fail := func(w http.ResponseWriter, err error) {
		status, text := explain(err)
		code := "try_again"
		var p *door.Problem
		if errors.As(err, &p) {
			code = p.Code
		}
		say(w, status, map[string]string{"code": code, "error": text})
	}
	on := func(route string, f func(r *http.Request, part string) (any, error)) {
		m.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			part, err := h.Door.Service(r.Context(), key)
			if err != nil {
				fail(w, err)
				return
			}
			out, err := f(r, part)
			if err != nil {
				fail(w, err)
				return
			}
			say(w, 200, out)
		})
	}
	m.HandleFunc("GET /v1/keys", func(w http.ResponseWriter, _ *http.Request) {
		out := map[string]string{}
		for id, k := range h.Public {
			out[id] = base64.StdEncoding.EncodeToString(k)
		}
		say(w, 200, map[string]any{"keys": out})
	})
	on("POST /v1/check", func(r *http.Request, part string) (any, error) {
		in, err := body[struct {
			Pass   string `json:"pass"`
			Method string `json:"method"`
			Path   string `json:"path"`
		}](r)
		if err != nil {
			return nil, err
		}
		u, err := url.ParseRequestURI(in.Path)
		if err != nil {
			return nil, &door.Problem{Status: 400, Code: "path", Text: "Send the path of the request, such as /api/inbox."}
		}
		p, err := pass.Check(in.Pass, part, &http.Request{Method: in.Method, URL: u}, h.Public, h.Door.Now())
		if err != nil {
			return nil, &door.Problem{Status: 401, Code: "no_pass", Text: err.Error()}
		}
		return p, nil
	})
	on("POST /v1/may", func(r *http.Request, part string) (any, error) {
		in, err := body[struct {
			UserID     string `json:"user_id"`
			Permission string `json:"permission"`
			AgencyID   string `json:"agency_id"`
		}](r)
		if err != nil {
			return nil, err
		}
		var who *door.Who
		id, err := h.Door.OurID(r.Context(), in.UserID, part, in.AgencyID)
		if err == nil {
			who, err = h.Door.Lookup(r.Context(), id)
		}
		var p *door.Problem
		if errors.As(err, &p) && p.Status == 404 {
			left, err := h.Door.Ended(r.Context(), id)
			out := map[string]any{"allowed": false, "emergency": "", "ended_at": nil}
			if !left.IsZero() {
				out["ended_at"] = left.UTC()
			}
			return out, err
		}
		if err != nil {
			return nil, err
		}
		ok, emergency := who.Allowed(in.Permission, in.AgencyID)
		return map[string]any{"allowed": ok, "emergency": emergency, "ended_at": nil}, nil
	})
	on("POST /v1/seen", func(r *http.Request, part string) (any, error) {
		in, err := body[struct {
			UserID   string   `json:"user_id"`
			AgencyID string   `json:"agency_id"`
			TripIDs  []string `json:"trip_ids"`
			Changed  bool     `json:"changed"`
			What     string   `json:"what"`
		}](r)
		if err != nil {
			return nil, err
		}
		if in.UserID == "" || in.AgencyID == "" || in.What == "" || len(in.TripIDs) > 5000 {
			return nil, &door.Problem{Status: 400, Code: "seen", Text: "Send user_id, agency_id, what, and up to 5,000 trip_ids."}
		}
		var p *door.Problem
		id, err := h.Door.OurID(r.Context(), in.UserID, part, in.AgencyID)
		if errors.As(err, &p) {
			id, err = in.UserID, nil // whoever it was, the look is written down
		}
		if err != nil {
			return nil, err
		}
		l := door.Line{UserID: id, AgencyID: in.AgencyID, Part: part, Action: "look", What: in.What, Address: "service"}
		if len(in.TripIDs) == 1 {
			l.TripID = in.TripIDs[0]
		} else {
			l.Action = "list"
			for _, t := range in.TripIDs {
				l.Trips = append(l.Trips, in.AgencyID+"/"+t)
			}
		}
		if in.Changed {
			l.Action = "changed"
		}
		return map[string]bool{"written": true}, h.Door.Write(r.Context(), l)
	})
	on("GET /v1/proof", func(r *http.Request, part string) (any, error) {
		if part != "safeguards" {
			return nil, &door.Problem{Status: 403, Code: "not_yours", Text: "Only the part safeguards may ask this."}
		}
		var keys pass.Keys
		if r.URL.Query().Get("check") == "yes" {
			keys = h.Public
		}
		return h.Door.Prove(r.Context(), keys)
	})
	on("GET /v1/people", func(r *http.Request, _ string) (any, error) {
		list, err := h.Door.Staff(r.Context(), r.URL.Query().Get("agency_id"))
		return map[string]any{"people": list}, err
	})
}

func body[T any](r *http.Request) (T, error) {
	var in T
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return in, &door.Problem{Status: 400, Code: "bad_json", Text: "That JSON cannot be read: " + err.Error()}
	}
	return in, nil
}
