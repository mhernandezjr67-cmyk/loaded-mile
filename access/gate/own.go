package gate

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"loadedmile/access/door"
)

//go:embed keeper.js
var keeperJS []byte

// toHub sends a browser to the sign-in, with something that ties the way back to it.
func (g *Gate) toHub(w http.ResponseWriter, r *http.Request) {
	state := door.Token()
	g.setCookie(w, "state", state, 600)
	back := r.URL.RequestURI()
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, g.Hub+"/go?"+url.Values{"part": {g.Part.ID}, "state": {state}, "back": {back}}.Encode(), http.StatusSeeOther)
}

// Inside keeps a way back on this site: a path, never another address.
func Inside(back string) string {
	u, err := url.Parse(back)
	if err != nil || u.Host != "" || u.Scheme != "" || !strings.HasPrefix(back, "/") || strings.HasPrefix(back, "//") || strings.ContainsAny(back, "\\\r\n\t") || strings.HasPrefix(u.Path, "/_access/") {
		return "/"
	}
	return back
}

// Keeper answers what the script on every page asks: its own text, whether the person
// is still signed in, and to be signed out. It says false for any other address.
func Keeper(w http.ResponseWriter, r *http.Request, d *door.Door, cross *http.CrossOriginProtection, hub string, who func(used bool) (*door.Who, error), forget func()) bool {
	h := w.Header()
	get := r.Method == http.MethodGet
	if r.URL.Path == "/_access/keeper.js" && get {
		h.Set("Content-Type", "text/javascript; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		w.Write(keeperJS) //nolint:errcheck // the reader has gone away
		return true
	}
	out := r.URL.Path == "/_access/out" && r.Method == http.MethodPost
	if !out && (r.URL.Path != "/_access/ping" || !get && r.Method != http.MethodPost) {
		return false
	}
	fail := func(err error) {
		status, code, text := http.StatusServiceUnavailable, "try_again", "The sign-in service did not answer."
		var p *door.Problem
		if errors.As(err, &p) {
			status, code, text = p.Status, p.Code, p.Text
		}
		h.Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]string{"code": code, "error": text})
	}
	if err := cross.Check(r); err != nil {
		fail(&door.Problem{Status: http.StatusForbidden, Code: "other_site", Text: "That came from another web site."})
		return true
	}
	p, err := who(!get && !out)
	if err != nil {
		fail(err)
		return true
	}
	if out {
		if err := d.SignOut(r.Context(), p); err != nil {
			fail(err)
			return true
		}
		forget()
		h.Set("Clear-Site-Data", `"cache"`)
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	left, err := d.Left(r.Context(), p)
	if err != nil {
		fail(err)
		return true
	}
	h.Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"name": p.Name, "left_seconds": max(0, int(left.Seconds())), "home": hub + "/"})
	return true
}

// own answers the gate's own few addresses on a part's site.
func (g *Gate) own(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	get := r.Method == http.MethodGet
	switch {
	case r.URL.Path == "/_access/enter" && get:
		q := r.URL.Query()
		token, err := g.Door.Arrive(r.Context(), q.Get("code"), g.Part.ID, read(r, g.cookie("state")))
		if err != nil {
			// A used or late link: go and get another. The first page breaks any circle.
			http.Redirect(w, r, g.Hub+"/", http.StatusSeeOther)
			return
		}
		g.setCookie(w, "state", "", -1)
		g.setCookie(w, "in", token, 0)
		http.Redirect(w, r, Inside(q.Get("back")), http.StatusSeeOther)
	case Keeper(w, r, g.Door, g.cross, g.Hub, func(used bool) (*door.Who, error) {
		return g.Door.AtDoor(r.Context(), read(r, g.cookie("in")), g.Part.ID, used)
	}, func() { g.setCookie(w, "in", "", -1) }):
	default:
		g.refuse(w, r, http.StatusNotFound, "not_found", "There is nothing at this address.")
	}
}

// addKeeper puts one small script on a part's pages. It shows who is signed in, warns
// before the sign-out, and covers the page once it has happened.
func (g *Gate) addKeeper(res *http.Response) error {
	b, err := io.ReadAll(io.LimitReader(res.Body, most))
	if err != nil {
		return err
	}
	res.Body.Close()
	b = g.Doors.in(b)
	tag := []byte(`<script src="/_access/keeper.js" defer></script>`)
	low := bytes.ToLower(b)
	if at := bytes.Index(low, []byte("</head>")); at >= 0 {
		b = bytes.Join([][]byte{b[:at], tag, b[at:]}, nil)
	} else if at := bytes.LastIndex(low, []byte("</body>")); at >= 0 {
		b = bytes.Join([][]byte{b[:at], tag, b[at:]}, nil)
	} else {
		b = append(b, tag...)
	}
	h := res.Header
	if csp := h.Get("Content-Security-Policy"); csp != "" {
		h.Set("Content-Security-Policy", Let(csp, g.Site))
	}
	h.Del("ETag") // it names the page without the script
	h.Del("Last-Modified")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	res.Body, res.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
	return nil
}

// Let opens a page's own rules just wide enough for the script and its two addresses.
func Let(csp, site string) string {
	type rule struct{ name, value string }
	rules := []rule{}
	find := func(name string) int {
		for i, r := range rules {
			if r.name == name {
				return i
			}
		}
		return -1
	}
	for p := range strings.SplitSeq(csp, ";") {
		name, value, _ := strings.Cut(strings.TrimSpace(p), " ")
		if name = strings.ToLower(name); name != "" && find(name) < 0 {
			rules = append(rules, rule{name, value})
		}
	}
	for _, need := range [][2]string{{"script-src", site + "/_access/keeper.js"}, {"connect-src", site + "/_access/ping " + site + "/_access/out"}} {
		i, value := find(need[0]), ""
		if i >= 0 {
			value = rules[i].value
		} else if d := find("default-src"); d >= 0 {
			value = rules[d].value
		} else {
			continue // nothing limits it
		}
		if strings.Contains(value, "'self'") {
			continue
		}
		value = strings.TrimSpace(strings.ReplaceAll(value, "'none'", "") + " " + need[1])
		if i >= 0 {
			rules[i].value = value
		} else {
			rules = append(rules, rule{need[0], value})
		}
	}
	out := []string{}
	for _, r := range rules {
		out = append(out, strings.TrimSpace(r.name+" "+r.value))
	}
	return strings.Join(out, "; ")
}
