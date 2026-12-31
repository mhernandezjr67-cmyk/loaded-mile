// Package gate stands in front of every other part. It lets a request through only
// when it is on the list in parts.json, the person is signed in, and their job
// covers it at that agency. It writes down every look before the answer leaves.
package gate

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"loadedmile/access/door"
	"loadedmile/access/pass"
)

//go:embed parts.json
var partsJSON []byte

// Part is one other program and everything it may be asked.
type Part struct {
	ID         string            `json:"-"`
	Place      int               `json:"place"` // its port: the first after the sign-in is 1
	Name       string            `json:"name"`
	Text       string            `json:"text"`
	Group      string            `json:"group"`      // where it stands on the first page
	Opens      string            `json:"opens"`      // who sees it on the first page
	Everywhere bool              `json:"everywhere"` // it mixes agencies, so a person needs all of them
	Names      string            `json:"names"`      // the header in which it takes a name
	Keys       bool              `json:"keys"`       // it wants each person's own key
	Home       string            `json:"home"`
	Routes     []*Route          `json:"routes"`
	Waits      []*Wait           `json:"waits"`  // how to count what waits for a person
	Knows      string            `json:"knows"`  // where the part lists the agencies it knows, as {"agencies": [{"agency_id"}]}
	Closed     map[string]string `json:"closed"` // routes that exist and stay shut, and why
}

// Route is one thing a part may be asked.
type Route struct {
	On        string   `json:"on"`
	Act       string   `json:"act"`        // open: no patient in it. look. change
	Need      string   `json:"need"`       // a permission; a|b is either
	Agency    string   `json:"agency"`     // empty: it is in the address. all: every agency. pass: the part itself keeps to the pass
	Record    string   `json:"record"`     // where the one trip is in the answer
	Shows     []string `json:"shows"`      // where lists of trips are in the answer
	Keep      *Keep    `json:"keep"`       // a list to shorten to the person's own agencies
	WriteName string   `json:"write_name"` // a field that says who did it. The gate fills it in, whatever was typed
	Say       string   `json:"say"`
}

type Keep struct {
	List string `json:"list"`
	Need string `json:"need"`
}

// Groups are the headings of the first page, in order.
var Groups = []string{"Every day", "Trips", "Money", "Agencies", "Letters, audits and privacy", "This program"}

// Parts reads the list and checks that it makes sense.
func Parts() (map[string]*Part, error) { return understand(partsJSON) }

func understand(text []byte) (map[string]*Part, error) {
	out, places := map[string]*Part{}, map[int]string{}
	d := json.NewDecoder(bytes.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(&out); err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, r := range door.Roles {
		for _, m := range r.May {
			known[m] = true
		}
	}
	for id, p := range out {
		if p == nil {
			return nil, fmt.Errorf("%s is empty", id)
		}
		p.ID = id
		if was, twice := places[p.Place]; twice || p.Place < 1 || p.Place > len(out) {
			return nil, fmt.Errorf("%s has place %d in the row of %d parts, and so has %q", id, p.Place, len(out), was)
		}
		places[p.Place] = id
		if !slices.Contains(Groups, p.Group) {
			return nil, fmt.Errorf("%s: there is no group %q", id, p.Group)
		}
		if !known[p.Opens] {
			return nil, fmt.Errorf("%s: nobody has %q", id, p.Opens)
		}
		for _, r := range p.Routes {
			inAddress := strings.Contains(r.On, "{agency_id}") || strings.Contains(r.On, "{agency}")
			if r.Act != "open" && r.Agency == "" && !inAddress {
				r.Agency = "all" // nothing says which agency, so it takes a person who works for all of them
			}
			switch {
			case r.Act != "open" && r.Act != "look" && r.Act != "change":
				return nil, fmt.Errorf("%s %s: act is %q", id, r.On, r.Act)
			case r.Act != "open" && (r.Need == "" || r.Say == ""):
				return nil, fmt.Errorf("%s %s: it needs a permission and words for the log", id, r.On)
			case r.Agency != "" && r.Agency != "all" && r.Agency != "pass":
				return nil, fmt.Errorf("%s %s: agency is %q", id, r.On, r.Agency)
			case r.Act == "open" && inAddress:
				return nil, fmt.Errorf("%s %s: an address with an agency is never open", id, r.On)
			}
			for m := range strings.SplitSeq(r.Need, "|") {
				if m != "" && !known[m] {
					return nil, fmt.Errorf("%s %s: nobody has %q", id, r.On, m)
				}
			}
		}
		for _, w := range p.Waits {
			if err := w.check(p); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// Gate is the door to one part.
type Gate struct {
	Part   *Part
	Door   *door.Door
	To     *url.URL                                 // where the part listens
	Site   string                                   // the address people use, such as https://dispatch.example.com
	Hub    string                                   // the address of the sign-in
	Secure bool                                     // the site is on HTTPS
	From   func(*http.Request) string               // the address of the browser
	Key    func(part, agency, person string) string // a person's own key for a part
	Doors  Doors                                    // where the other parts' doors are
	mux    *http.ServeMux
	routes map[string]*Route
	proxy  *httputil.ReverseProxy
	cross  *http.CrossOriginProtection
	mu     sync.Mutex
	probed time.Time
	keeps  bool                 // the part was seen refusing a request without a pass
	shown  map[string]time.Time // lists written down lately, so a screen that refreshes itself does not fill the log
}

// New makes a gate.
func New(g *Gate) (*Gate, error) {
	host := g.To.Hostname()
	ip := net.ParseIP(host)
	if g.To.Scheme != "https" && host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return nil, fmt.Errorf("%s is at %s. Patient records may cross a network only over https", g.Part.ID, g.To)
	}
	g.mux, g.routes, g.cross, g.shown = http.NewServeMux(), map[string]*Route{}, http.NewCrossOriginProtection(), map[string]time.Time{}
	for _, r := range g.Part.Routes {
		g.mux.HandleFunc(r.On, func(http.ResponseWriter, *http.Request) {})
		g.routes[r.On] = r
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy, t.DisableCompression, t.ResponseHeaderTimeout, t.MaxIdleConnsPerHost = nil, true, time.Minute, 64
	g.proxy = &httputil.ReverseProxy{Transport: t, Rewrite: g.rewrite, ModifyResponse: g.answer, ErrorHandler: g.failed, ErrorLog: slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn)}
	return g, nil
}

// Doors knows the door of each part by the address where the part listens. A link from one part to
// another then leads through the sign-in, and not to an address that turns everyone away.
type Doors map[string]string

// Add puts in one part.
func (d Doors) Add(to *url.URL, site string) { d[to.Scheme+"://"+hostPort(to)] = site }

var aLink = regexp.MustCompile(`(?i)(\shref\s*=\s*["'])(https?://[^"'/?#\s<>]+)`)

func (d Doors) in(page []byte) []byte {
	if len(d) == 0 {
		return page
	}
	return aLink.ReplaceAllFunc(page, func(m []byte) []byte {
		p := aLink.FindSubmatch(m)
		u, err := url.Parse(string(p[2]))
		if err != nil {
			return m
		}
		if site := d[strings.ToLower(u.Scheme)+"://"+hostPort(u)]; site != "" {
			return append(slices.Clone(p[1]), site...)
		}
		return m
	})
}

// asking is one request on its way through.
type asking struct {
	who       *door.Who
	route     *Route
	agency    string
	trip      string
	emergency string
	theirID   string
	key       string
	say       string
}

type inContext struct{}

func (g *Gate) cookie(kind string) string {
	name := "lm_" + kind + "_" + g.Part.ID
	if g.Secure {
		name = "__Host-" + name
	}
	return name
}

func (g *Gate) setCookie(w http.ResponseWriter, kind, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: g.cookie(kind), Value: value, Path: "/", HttpOnly: true, Secure: g.Secure, SameSite: http.SameSiteLaxMode, MaxAge: age})
}

func read(r *http.Request, name string) string {
	if c, err := r.Cookie(name); err == nil {
		return c.Value
	}
	return ""
}

// page says whether the browser is opening a page, rather than a script fetching data.
func page(r *http.Request) bool {
	if m := r.Header.Get("Sec-Fetch-Mode"); m != "" {
		return m == "navigate"
	}
	return r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html")
}

func (g *Gate) refuse(w http.ResponseWriter, r *http.Request, status int, code, text string) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	if page(r) {
		h.Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		fmt.Fprintf(w, "<!DOCTYPE html><html lang=\"en\"><meta charset=\"utf-8\"><title>Loaded Mile</title><h1>%s</h1><p><a href=\"%s/\">Back to the first page</a></p>", text, g.Hub)
		return
	}
	h.Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"code": code, "error": text, "message": text})
}

func (g *Gate) trouble(w http.ResponseWriter, r *http.Request, err error) {
	var p *door.Problem
	if errors.As(err, &p) {
		g.refuse(w, r, p.Status, p.Code, p.Text)
		return
	}
	if r.Context().Err() == nil {
		slog.Error("the gate stopped a request", "part", g.Part.ID, "error", err)
	}
	g.refuse(w, r, http.StatusServiceUnavailable, "try_again", "The sign-in service did not answer, so nothing was opened. Try again in a minute.")
}

// Ours are the names of headers only the gate may set.
var ours = []string{pass.Header, "X-User-Id", "Authorization", "Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-Port", "X-Real-Ip", "X-Http-Method-Override", "X-Original-Url", "X-Rewrite-Url"}

// ownCookie matches the sign-in's cookies. lm_clients belongs to the clients part.
var ownCookie = regexp.MustCompile(`^(__Host-)?lm_(in|state|device)(_|$)`)

var goodValue = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.@~-]{0,127}$`)

func (g *Gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/_access/") {
		g.own(w, r)
		return
	}
	if err := g.cross.Check(r); err != nil {
		g.refuse(w, r, http.StatusForbidden, "other_site", "That came from another web site, so it was not done.")
		return
	}
	if r.Header.Get("Upgrade") != "" || r.Method == http.MethodConnect || r.Method == http.MethodTrace {
		g.refuse(w, r, http.StatusBadRequest, "bad_request", "The gate does not pass that kind of request.")
		return
	}
	token := read(r, g.cookie("in"))
	who, err := g.Door.AtDoor(r.Context(), token, g.Part.ID, page(r) || r.Method != http.MethodGet && r.Method != http.MethodHead)
	if token == "" || errors.Is(err, door.ErrOut) {
		if page(r) && r.Method == http.MethodGet {
			g.toHub(w, r)
			return
		}
		g.refuse(w, r, http.StatusUnauthorized, "signed_out", "You are signed out. Load the page again to sign in.")
		return
	}
	if err != nil {
		g.trouble(w, r, err)
		return
	}

	h, pattern := g.mux.Handler(r)
	route := g.routes[pattern]
	if route == nil || h == nil {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if err := g.write(r, &asking{who: who, say: r.Method + " " + r.URL.Path + ": not on the list"}, "refused", nil); err != nil {
				g.trouble(w, r, err)
				return
			}
		}
		g.refuse(w, r, http.StatusNotFound, "not_found", "There is nothing at this address.")
		return
	}
	g.mux.ServeHTTP(discard{}, r) // fills in the path values
	a := &asking{who: who, route: route, say: route.Say}
	a.agency, a.trip = r.PathValue("agency_id")+r.PathValue("agency"), r.PathValue("trip_id")+r.PathValue("trip")
	inAddress := a.agency
	if route.Agency == "pass" { // some parts take the agency after the question mark
		q := r.URL.Query()
		a.agency = q.Get("agency_id")
		if a.trip == "" {
			a.trip = q.Get("trip_id")
		}
	}
	for _, v := range []string{a.agency, a.trip} {
		if v != "" && !goodValue.MatchString(v) {
			g.refuse(w, r, http.StatusBadRequest, "bad_request", "That address is not written the usual way.")
			return
		}
	}
	if !g.allowed(a) {
		if err := g.write(r, a, "refused", nil); err != nil {
			g.trouble(w, r, err)
			return
		}
		g.refuse(w, r, http.StatusForbidden, "not_allowed", "Your job does not include that. If you need it, ask the person who manages your access.")
		return
	}
	if g.Part.Names != "" {
		at := inAddress
		if at == "" {
			at = door.Everywhere
		}
		if a.theirID, err = g.Door.TheirID(r.Context(), who.UserID, g.Part.ID, at); err != nil {
			g.trouble(w, r, err)
			return
		}
	}
	if g.Part.Keys && a.agency != "" {
		if a.key = g.Key(g.Part.ID, a.agency, who.UserID); a.key == "" {
			g.refuse(w, r, http.StatusForbidden, "no_key", "That part wants a key of your own, and none is on file for you.")
			return
		}
	}
	if route.WriteName != "" {
		if err := writeName(r, route.WriteName, who.Name+" ("+who.UserID+")"); err != nil {
			g.refuse(w, r, http.StatusBadRequest, "bad_json", "The request is not valid JSON.")
			return
		}
	}
	// A change is written down before it is sent. If the program dies in between,
	// the log says it was asked for, never the other way around.
	if route.Act == "change" {
		if err := g.write(r, a, "change", nil); err != nil {
			g.trouble(w, r, err)
			return
		}
	}
	g.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), inContext{}, a)))
}

type discard struct{}

func (discard) Header() http.Header         { return http.Header{} }
func (discard) Write(b []byte) (int, error) { return len(b), nil }
func (discard) WriteHeader(int)             {}

// allowed decides. Everything it does not know is a no.
func (g *Gate) allowed(a *asking) bool {
	if a.route.Act == "open" {
		if g.Part.Everywhere {
			return a.who.Can(g.Part.Opens, door.Everywhere)
		}
		return a.who.Anywhere(g.Part.Opens)
	}
	for need := range strings.SplitSeq(a.route.Need, "|") {
		switch a.route.Agency {
		case "all":
			if a.who.Can(need, door.Everywhere) {
				return true
			}
		case "pass":
			// Only the part itself can keep these lists apart. Until it has been seen
			// refusing a request without a pass, a person needs every agency.
			ok, emergency := true, ""
			if a.agency != "" {
				ok, emergency = a.who.Allowed(need, a.agency)
			}
			if ok && (a.who.Can(need, door.Everywhere) || a.who.Anywhere(need) && g.keepsPass()) {
				a.emergency = emergency
				return true
			}
		default:
			ok, emergency := a.who.Allowed(need, a.agency)
			if ok {
				a.emergency = emergency
				return true
			}
		}
	}
	return false
}

// keepsPass asks the part something without a pass, and sees whether it says no.
func (g *Gate) keepsPass() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Since(g.probed) < time.Minute {
		return g.keeps
	}
	g.keeps, g.probed = false, time.Now()
	c := http.Client{Timeout: 3 * time.Second, Transport: g.proxy.Transport}
	i := slices.IndexFunc(g.Part.Routes, func(r *Route) bool {
		return r.Agency == "pass" && strings.HasPrefix(r.On, "GET ") && !strings.Contains(r.On, "{")
	})
	if i < 0 {
		return false
	}
	res, err := c.Get(g.To.JoinPath(strings.TrimPrefix(g.Part.Routes[i].On, "GET ")).String())
	if err != nil {
		g.probed = time.Time{}
		return false
	}
	defer res.Body.Close()
	var said struct {
		Code string `json:"code"`
	}
	json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&said) //nolint:errcheck // anything else is a no
	g.keeps = res.StatusCode == http.StatusUnauthorized && said.Code == "no_pass"
	return g.keeps
}

func (g *Gate) write(r *http.Request, a *asking, action string, trips []string) error {
	return g.Door.Write(r.Context(), door.Line{UserID: a.who.UserID, SessionID: a.who.SessionID, AgencyID: a.agency, TripID: a.trip, Part: g.Part.ID, Action: action, What: a.say, Trips: trips, Emergency: a.emergency, Address: g.From(r)})
}

// rewrite takes off everything the browser might have made up, and puts on who it is.
func (g *Gate) rewrite(p *httputil.ProxyRequest) {
	a := p.In.Context().Value(inContext{}).(*asking)
	p.SetURL(g.To)
	p.Out.Host = g.To.Host
	h := p.Out.Header
	for _, name := range ours {
		h.Del(name)
	}
	h.Del("Accept-Encoding")
	if a.route.Act != "open" {
		h.Del("If-None-Match")
		h.Del("If-Modified-Since")
		h.Del("Range")
	}
	// Our cookies stay here. A part never sees them.
	keep := []string{}
	for _, c := range p.In.Cookies() {
		if !ownCookie.MatchString(c.Name) {
			keep = append(keep, c.Name+"="+c.Value)
		}
	}
	h.Del("Cookie")
	if len(keep) > 0 {
		h.Set("Cookie", strings.Join(keep, "; "))
	}
	if h.Get("Origin") != "" {
		h.Set("Origin", g.To.Scheme+"://"+g.To.Host) // it was checked against our own address
	}
	h.Set("X-Forwarded-Proto", map[bool]string{true: "https", false: "http"}[g.Secure])
	if g.Part.Names != "" {
		h.Set(g.Part.Names, a.theirID)
	}
	if a.key != "" {
		h.Set("Authorization", "Bearer "+a.key)
	}
	id := a.theirID
	if id == "" {
		id = a.who.UserID
	}
	h.Set(pass.Header, pass.Sign(pass.Pass{Part: g.Part.ID, UserID: id, Name: a.who.Name, SessionID: a.who.SessionID, May: a.who.May(), Emergency: a.emergency, Method: p.Out.Method, Path: p.Out.URL.EscapedPath(), Expires: g.Door.Now().Add(pass.Life).Unix()}, g.Door.Keys.ID, g.Door.Keys.Sign))
}

const most = 32 << 20 // the largest answer that is read for trips

// answer writes down what is about to be shown. If that fails, nothing is shown.
func (g *Gate) answer(res *http.Response) error {
	a := res.Request.Context().Value(inContext{}).(*asking)
	h := res.Header
	h.Del("Server")
	// Nor may a part write one of ours.
	if set := h["Set-Cookie"]; len(set) > 0 {
		h["Set-Cookie"] = slices.DeleteFunc(set, func(v string) bool {
			name, _, _ := strings.Cut(v, "=")
			return ownCookie.MatchString(strings.TrimSpace(name))
		})
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		g.redirect(h)
	}
	good := res.StatusCode >= 200 && res.StatusCode < 300
	var body any
	r := a.route
	if good && (r.Record != "" || len(r.Shows) > 0 || r.Keep != nil) {
		b, err := io.ReadAll(io.LimitReader(res.Body, most+1))
		if err != nil {
			return err
		}
		if len(b) > most {
			return errors.New("the answer is too large to write down")
		}
		res.Body.Close()
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		if err := d.Decode(&body); err != nil {
			return fmt.Errorf("the part did not answer in JSON: %w", err)
		}
		if r.Keep != nil {
			if b, err = keep(body, r.Keep, a.who); err != nil {
				return err
			}
		}
		res.Body = io.NopCloser(bytes.NewReader(b))
		res.ContentLength = int64(len(b))
		h.Set("Content-Length", strconv.Itoa(len(b)))
	}
	if r.Act != "open" {
		if err := g.tell(res.Request, a, res.StatusCode, body); err != nil {
			return err
		}
		h.Set("Cache-Control", "no-store")
	}
	if good && strings.HasPrefix(h.Get("Content-Type"), "text/html") {
		return g.addKeeper(res)
	}
	return nil
}

func (g *Gate) tell(r *http.Request, a *asking, status int, body any) error {
	trips := []string{}
	add := func(agency, trip string) {
		if agency == "" {
			agency = a.agency
		}
		if trip != "" && !slices.Contains(trips, agency+"/"+trip) {
			trips = append(trips, agency+"/"+trip)
		}
	}
	b := *a
	if a.route.Record != "" {
		for _, o := range at(body, a.route.Record) {
			if t := text(o, "trip_id"); t != "" {
				b.trip = t
				if x := text(o, "agency_id"); x != "" {
					b.agency = x
				}
			}
		}
	}
	for _, path := range a.route.Shows {
		for _, o := range at(body, path) {
			add(text(o, "agency_id"), text(o, "trip_id"))
		}
	}
	if status >= 300 {
		b.say += fmt.Sprintf(" (the part answered %d)", status)
	}
	if a.route.Act == "change" {
		return g.write(r, &b, map[bool]string{true: "changed", false: "not_changed"}[status < 300], trips)
	}
	action := "look"
	if b.trip == "" {
		if action = "list"; g.lately(&b, trips) {
			return nil
		}
	}
	if status >= 400 {
		action = "not_shown"
	}
	return g.write(r, &b, action, trips)
}

// lately says whether this browser was shown the very same list in the last five minutes.
func (g *Gate) lately(a *asking, trips []string) bool {
	h := sha256.New()
	fmt.Fprintf(h, "%q %q %q %q %q", a.who.SessionID, a.agency, a.say, a.emergency, trips)
	k, now := string(h.Sum(nil)), time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.shown) > 20_000 {
		clear(g.shown)
	}
	if t, ok := g.shown[k]; ok && now.Sub(t) < 5*time.Minute {
		return true
	}
	g.shown[k] = now
	return false
}

// redirect keeps a part's own redirects on our address.
func (g *Gate) redirect(h http.Header) {
	u, err := url.Parse(h.Get("Location"))
	if err == nil && u.Host == g.To.Host {
		h.Set("Location", g.Site+u.RequestURI())
	}
}

func (g *Gate) failed(w http.ResponseWriter, r *http.Request, err error) {
	a, _ := r.Context().Value(inContext{}).(*asking)
	if r.Context().Err() == nil {
		slog.Warn("a part did not answer", "part", g.Part.ID, "error", err)
	}
	if a != nil && a.route.Act == "change" {
		b := *a
		b.say += " (no answer, so it may or may not have been done)"
		if err := g.Door.Write(context.WithoutCancel(r.Context()), door.Line{UserID: b.who.UserID, SessionID: b.who.SessionID, AgencyID: b.agency, TripID: b.trip, Part: g.Part.ID, Action: "not_changed", What: b.say, Address: g.From(r)}); err != nil {
			slog.Error("the log did not take a line", "error", err)
		}
	}
	g.refuse(w, r, http.StatusBadGateway, "part_down", g.Part.Name+" is not answering. Try again in a minute.")
}

/* ---- reading answers ---- */

// at finds the objects a path such as rows[].match points to.
func at(v any, path string) []map[string]any {
	now := []any{v}
	if path != "." {
		for step := range strings.SplitSeq(path, ".") {
			name, list := strings.CutSuffix(step, "[]")
			next := []any{}
			for _, x := range now {
				m, _ := x.(map[string]any)
				if l, ok := m[name].([]any); ok && list {
					next = append(next, l...)
				} else if !list && m[name] != nil {
					next = append(next, m[name])
				}
			}
			now = next
		}
	}
	out := []map[string]any{}
	for _, x := range now {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func text(m map[string]any, name string) string { s, _ := m[name].(string); return s }

func keep(body any, k *Keep, who *door.Who) ([]byte, error) {
	m, ok := body.(map[string]any)
	list, isList := m[k.List].([]any)
	if !ok || !isList {
		return nil, fmt.Errorf("the answer has no list called %s", k.List)
	}
	m[k.List] = slices.DeleteFunc(list, func(x any) bool {
		o, _ := x.(map[string]any)
		ok, _ := who.Allowed(k.Need, text(o, "agency_id"))
		return !ok
	})
	return json.Marshal(m)
}

func writeName(r *http.Request, field, name string) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	// JSON names match in any case, so a second spelling would win or lose by luck.
	for k := range m {
		if strings.EqualFold(k, field) {
			delete(m, k)
		}
	}
	m[field], _ = json.Marshal(name)
	b, _ = json.Marshal(m)
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
	r.Header.Set("Content-Length", strconv.Itoa(len(b)))
	return nil
}

// MayOpen says whether the part belongs on a person's first page.
func (g *Gate) MayOpen(who *door.Who) bool {
	return g.allowed(&asking{who: who, route: &Route{Act: "open"}})
}

// Running says whether anything answers where the part should be.
func (g *Gate) Running(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", hostPort(g.To))
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func hostPort(u *url.URL) string {
	if u.Port() != "" {
		return u.Host
	}
	return net.JoinHostPort(u.Hostname(), map[string]string{"https": "443", "http": "80"}[u.Scheme])
}
