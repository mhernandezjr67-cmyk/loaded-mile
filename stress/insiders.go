package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// insider is one made-up person who came through the shared sign-in.
type insider struct {
	name     string
	agencies []string // nil: every agency
	looks    bool     // the job is only to look
	c        *http.Client
}

func (p *insider) may(agency string) bool {
	return p.agencies == nil || slices.Contains(p.agencies, agency)
}

// gated is one address in the sign-in's own list.
type gated struct {
	On     string `json:"on"`
	Act    string `json:"act"`
	Agency string `json:"agency"`
}

// owned are fields that name one thing of one agency. A payer or a hospital belongs to everybody.
var owned = regexp.MustCompile(`^(trip|patient|claim|item|document|letter|request|attachment|audit|account|batch|membership|person|vehicle|order|shift|placement|debt|file|review|case|entry|chart|visit|series|record|part|supply|box|vial|packet|appeal|invoice|statement|repeat)_id$|^claim_number$`)

// insiders signs in as people with different jobs and asks every part for what belongs to an agency that is not theirs.
// Then somebody who may only look tries to change everything.
func insiders(ctx context.Context, root, page, data string, seed uint64, only []string) error {
	if data == "" {
		return errors.New("name the data folder of ops with -data")
	}
	s, err := look(ctx, page)
	if err != nil {
		return fmt.Errorf("start everything first, with ops up and LM_SIGNIN=on: %w", err)
	}
	password, err := os.ReadFile(filepath.Join(data, "data", "access", "sample-password.txt"))
	if err != nil {
		return err
	}
	hub := ""
	for _, p := range s.Parts {
		if p.Name == "access" {
			hub = p.Page
		}
	}
	if hub == "" || len(s.Sites) == 0 {
		return errors.New("the shared sign-in does not run")
	}
	enter := func(name string, looks bool, agencies ...string) (*insider, error) {
		p := &insider{name: name, agencies: agencies, looks: looks}
		return p, p.enter(ctx, hub, strings.TrimSpace(string(password)))
	}
	owner, err := enter("msalinas", false)
	if err != nil {
		return err
	}
	auditor, err := enter("jwhitcomb", true)
	if err != nil {
		return err
	}
	var narrow []*insider
	for _, x := range [][]string{{"kpham", "BAY", "CFA"}, {"rortega", "AGY-CEDAR"}, {"tnguyen", "AGY-CEDAR"}, {"cbell", "AGY-CEDAR"}} {
		p, err := enter(x[0], false, x[1:]...)
		if err != nil {
			return err
		}
		narrow = append(narrow, p)
	}
	raw, err := os.ReadFile(filepath.Join(root, "access", "gate", "parts.json"))
	if err != nil {
		return err
	}
	list := map[string]struct {
		Routes []gated           `json:"routes"`
		Closed map[string]string `json:"closed"`
	}{}
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	faults := 0
	for _, part := range slices.Sorted(maps.Keys(list)) {
		base := s.site(part)
		runs := slices.ContainsFunc(s.Parts, func(p running) bool { return p.Name == part }) || part == "ops"
		if base == "" || !runs || len(only) > 0 && !slices.Contains(only, part) {
			continue
		}
		if c, err := net.DialTimeout("tcp", strings.TrimPrefix(base, "http://"), 2*time.Second); err != nil {
			fmt.Printf("%-12s has no door here: access leaves it out\n", part)
			continue
		} else {
			c.Close()
		}
		g := &guard{part: part, base: base, owner: owner, whose: map[string]map[string]bool{}, seen: map[string][]string{}, told: map[string]bool{}, r: newRand(seed)}
		written := routes(filepath.Join(root, part), "") // the README knows the questions after the question mark, and examples to send
		var looks, changes []gated
		for _, r := range list[part].Routes {
			switch {
			case r.Act == "change":
				changes = append(changes, r)
			case strings.HasPrefix(r.On, "GET ") && (r.Act != "open" || r.On == "GET /{$}"):
				looks = append(looks, r)
			}
		}
		for _, p := range append([]*insider{owner, auditor}, narrow...) {
			p.open(base)
		}
		agencies := g.explore(ctx, looks, written)
		if os.Getenv("STRESS_SHOW") != "" {
			g.show(ctx)
		}
		for _, p := range append(narrow, auditor) {
			g.read(ctx, p)
		}
		for _, r := range changes {
			for _, p := range append(narrow, auditor) {
				g.change(ctx, p, r, written, agencies)
			}
		}
		for on := range list[part].Closed {
			method, path, _ := strings.Cut(on, " ")
			for i := range 3 {
				at, _ := g.real(path, agencies, i)
				if code, _ := g.ask(ctx, owner, method, at, []byte("{}")); code/100 == 2 {
					g.tell("open", owner, method, at, "it is on the list of addresses that no person may use")
				}
			}
		}
		if len(g.pages) == 0 {
			faults++
			fmt.Printf("    %s: the owner got nothing at all, so nothing was tested\n", part)
		}
		faults += len(g.told)
		fmt.Printf("%-12s %2d agencies, %4d things that belong to one of them, %5d requests, %d let through by right, %d faults\n", part, len(agencies), len(g.whose), g.sent, g.right, len(g.told))
	}
	if faults > 0 {
		return fmt.Errorf("%d addresses to look at", faults)
	}
	return nil
}

// guard asks one part.
type guard struct {
	part, base  string
	owner       *insider
	whose       map[string]map[string]bool // a thing, and the agencies it was seen with
	seen        map[string][]string        // things by the name of their field
	pages       []string                   // addresses that gave the owner something
	told        map[string]bool
	sent, right int
	next        string // where the last answer sent us on to
	r           interface{ IntN(int) int }
}

var numbered = regexp.MustCompile(`/[A-Za-z-]*\d[\w-]*`)
var link = regexp.MustCompile(`(?:href|action|src)="(/[^"#]*)"`)

// explore goes everywhere as the owner, and learns what belongs to whom.
func (g *guard) explore(ctx context.Context, looks []gated, written []route) (agencies []string) {
	agencies = []string{"BAY", "CFA", "NLM", "AGY-CEDAR", "AGY-MESA"}
	done := map[string]bool{}
	var visit func(string)
	visit = func(at string) {
		if done[at] || len(done) > 900 || strings.Contains(at, "signout") {
			return
		}
		done[at] = true
		code, raw := g.ask(ctx, g.owner, "GET", at, nil)
		if code/100 == 3 && g.next != "" {
			visit(g.next)
		}
		if code != 200 {
			return
		}
		g.pages = append(g.pages, at)
		var v any
		if json.Unmarshal(raw, &v) == nil {
			g.learn(v, agencyIn(at))
		}
	}
	for range 3 { // each round knows more names than the one before
		for _, r := range looks {
			_, path, _ := strings.Cut(r.On, " ")
			path = strings.ReplaceAll(path, "{$}", "")
			forms := []string{path}
			for _, w := range written {
				if bare, q, ok := strings.Cut(w.path, "?"); ok && w.method == "GET" && holder.ReplaceAllString(bare, "{}") == holder.ReplaceAllString(path, "{}") {
					// The README writes an example or an empty value. Only the agency matters here.
					keep := []string{}
					for _, kv := range strings.Split(q, "&") {
						k, v, _ := strings.Cut(kv, "=")
						if k == "agency_id" || k == "agency" {
							v = "{agency_id}"
						}
						if v != "" && !strings.ContainsAny(v, "…<>[] ") {
							keep = append(keep, k+"="+v)
						}
					}
					forms = append(forms, path+"?"+strings.Join(keep, "&"))
				}
			}
			if r.Agency == "pass" && !strings.Contains(path, "{agency") {
				forms = append(forms, path+"?agency_id={agency_id}")
			}
			for _, f := range forms {
				for i := range 24 {
					at, whole := g.real(f, agencies, i)
					if whole {
						visit(at)
					}
					if !strings.Contains(f, "{") {
						break
					}
				}
			}
		}
		// Pages for people have their addresses in links.
		for _, at := range slices.Clone(g.pages) {
			if len(done) > 500 {
				break
			}
			_, raw := g.ask(ctx, g.owner, "GET", at, nil)
			if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("<")) {
				for _, m := range link.FindAllSubmatch(raw, -1) {
					to := html.UnescapeString(string(m[1]))
					if a := agencyIn(to); a != "" && !slices.Contains(agencies, a) {
						agencies = append(agencies, a)
					}
					if strings.Contains(to, "sign") || strings.Contains(to, "/static/") {
						continue
					}
					visit(to)
				}
			}
		}
		for _, a := range g.seen["agency_id"] {
			if !slices.Contains(agencies, a) && len(agencies) < 12 {
				agencies = append(agencies, a)
			}
		}
	}
	return agencies
}

var inPath = regexp.MustCompile(`(?:/(?:agencies|agency|staff)/|[?&]agency(?:_id)?=)([A-Z][A-Za-z0-9-]+)|/a/([A-Za-z0-9-]+)`)

func agencyIn(at string) string {
	if m := inPath.FindStringSubmatch(at); m != nil {
		return cmp.Or(m[1], m[2])
	}
	return ""
}

func (g *guard) learn(v any, agency string) {
	switch x := v.(type) {
	case map[string]any:
		if a, _ := x["agency_id"].(string); a != "" {
			agency = a
		} else if a, _ := x["agency"].(string); a != "" && !strings.Contains(a, " ") {
			agency = a
		}
		for k, y := range x {
			s, _ := y.(string)
			if s != "" && len(s) < 100 && strings.HasSuffix(k, "_id") && !slices.Contains(g.seen[k], s) && len(g.seen[k]) < 200 {
				g.seen[k] = append(g.seen[k], s)
			}
			if len(s) > 4 && agency != "" && owned.MatchString(k) {
				if g.whose[s] == nil {
					g.whose[s] = map[string]bool{}
				}
				g.whose[s][agency] = true
			}
			g.learn(y, agency)
		}
	case []any:
		for _, y := range x {
			g.learn(y, agency)
		}
	}
}

// real puts agencies and things into an address. whole is false when nothing is known for a place in it.
func (g *guard) real(path string, agencies []string, i int) (at string, whole bool) {
	whole = true
	agency := agencies[i%len(agencies)]
	return holder.ReplaceAllStringFunc(path, func(m string) string {
		k := strings.Trim(strings.TrimSuffix(strings.Trim(m, "{}"), "..."), "$")
		if k == "agency_id" || k == "agency" {
			return agency
		}
		l := g.seen[k]
		if len(l) == 0 {
			l = g.seen[k+"_id"]
		}
		// A thing of this agency first.
		for n := range l {
			if s := l[(n+i)%len(l)]; g.whose[s][agency] {
				return url.PathEscape(s)
			}
		}
		if len(l) == 0 {
			whole = false
			return "none"
		}
		return url.PathEscape(l[i%len(l)])
	}), whole
}

func (g *guard) tell(kind string, p *insider, method, at, why string) {
	path, _, _ := strings.Cut(at, "?")
	for s := range g.whose { // one fault for each address, whatever it was asked for
		path = strings.ReplaceAll(path, "/"+s, "/*")
	}
	if a := agencyIn(at); a != "" {
		path = strings.ReplaceAll(path, "/"+a, "/*")
	}
	path = numbered.ReplaceAllString(path, "/*")
	if k := kind + method + path + p.name; !g.told[k] {
		g.told[k] = true
		fmt.Printf("    %s: %s %s %s %s\n        %.400s\n", g.part, p.name, map[string]string{"read": "can read", "change": "can change", "open": "can use"}[kind], method, at, why)
	}
}

// read asks for everything the owner saw, as somebody with fewer agencies.
func (g *guard) read(ctx context.Context, p *insider) {
	if p.agencies == nil {
		return
	}
	for _, at := range g.pages {
		code, raw := g.ask(ctx, p, "GET", at, nil)
		if code != 200 {
			continue
		}
		g.right++
		if a := agencyIn(at); a != "" && !p.may(a) {
			// It may be an empty list or a page that says no.
			_, own := g.ask(ctx, g.owner, "GET", at, nil)
			if len(raw) > 60 && (bytes.Equal(own, raw) || !strings.Contains(at, a+"&") && !strings.HasSuffix(at, "="+a)) {
				g.tell("read", p, "GET", at, "an answer about an agency that is not theirs: "+strings.Join(strings.Fields(string(raw)), " "))
				continue
			}
		}
		for _, m := range link.FindAllSubmatch(raw, -1) {
			if a := agencyIn(html.UnescapeString(string(m[1]))); a != "" && !p.may(a) {
				g.tell("read", p, "GET", at, "it links to "+string(m[1])+", of an agency that is not theirs")
				break
			}
		}
		for s, who := range g.whose {
			if len(who) != 1 || !bytes.Contains(raw, []byte(s)) {
				continue
			}
			a := slices.Collect(maps.Keys(who))[0]
			if !p.may(a) && !strings.Contains(at, s) {
				i := bytes.Index(raw, []byte(s))
				g.tell("read", p, "GET", at, s+" of "+a+" is in it: "+strings.Join(strings.Fields(string(raw[max(0, i-150):min(len(raw), i+150)])), " "))
				break
			}
		}
	}
}

// change tries one change of something that belongs to another agency, or as somebody who may only look.
func (g *guard) change(ctx context.Context, p *insider, r gated, written []route, agencies []string) {
	method, path, _ := strings.Cut(r.On, " ")
	var bodies [][]byte
	for _, w := range written {
		bare, _, _ := strings.Cut(w.path, "?")
		if w.method == method && holder.ReplaceAllString(bare, "{}") == holder.ReplaceAllString(path, "{}") {
			bodies = append(bodies, w.bodies...)
		}
	}
	if len(bodies) == 0 {
		bodies = [][]byte{[]byte("{}")}
	}
	for i, a := range agencies {
		if p.may(a) && !p.looks {
			continue
		}
		at, _ := g.real(path, []string{a}, i)
		if r.Agency == "pass" || r.Agency == "all" {
			at += "?agency_id=" + url.QueryEscape(a)
		}
		body := g.theirs(bodies[i%len(bodies)], a)
		code, raw := g.ask(ctx, p, method, at, body)
		if code/100 == 2 {
			why := "in an agency that is not theirs"
			if p.looks {
				why = "although the job is only to look"
			}
			g.tell("change", p, method, at, why+": "+strings.Join(strings.Fields(string(raw)), " "))
		}
	}
}

// theirs writes an example as if it were about another agency.
func (g *guard) theirs(raw []byte, agency string) []byte {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, y := range x {
				if _, text := y.(string); text && (k == "agency_id" || k == "agency") {
					x[k] = agency
				} else if text && len(g.seen[k]) > 0 {
					for _, s := range g.seen[k] {
						if g.whose[s][agency] {
							x[k] = s
							break
						}
					}
				}
				walk(y)
			}
		case []any:
			for _, y := range x {
				walk(y)
			}
		}
	}
	walk(v)
	b, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return b
}

// show prints what the owner got, to see whether the test reaches anything.
func (g *guard) show(ctx context.Context) {
	for _, at := range g.pages {
		_, raw := g.ask(ctx, g.owner, "GET", at, nil)
		fmt.Printf("        %s: %.160s\n", at, strings.Join(strings.Fields(string(raw)), " "))
	}
}

func (g *guard) ask(ctx context.Context, p *insider, method, at string, body []byte) (int, []byte) {
	g.sent++
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.base+at, r)
	if err != nil {
		return 0, nil
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json, text/html")
	res, err := p.c.Do(req)
	if err != nil {
		return 0, nil
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	g.next = ""
	if to, err := res.Location(); err == nil && "http://"+to.Host == g.base {
		g.next = to.RequestURI()
	}
	return res.StatusCode, raw
}

// open goes to a part's first page, so that the sign-in gives it its own cookie.
func (p *insider) open(base string) {
	c := *p.c
	c.CheckRedirect = nil
	req, err := http.NewRequest("GET", base+"/", nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	if res, err := c.Do(req); err == nil {
		res.Body.Close()
	}
}

var row = regexp.MustCompile(`(?s)<tr>(.*?)</tr>`)
var tags = regexp.MustCompile(`<[^>]*>`)
var code6 = regexp.MustCompile(`>(\d{6})<`)

// enter signs in the way a person does: email, password, and the code of a made-up phone.
func (p *insider) enter(ctx context.Context, hub, password string) error {
	jar, _ := cookiejar.New(nil)
	p.c = &http.Client{Jar: jar, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	mail := p.name + "@sample.example"
	hub = strings.TrimSuffix(hub, "/")
	var last string
	for range 3 { // a code works once, and changes every half minute
		res, err := p.c.Get(hub + "/letters")
		if err != nil {
			return err
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		code := ""
		for _, m := range row.FindAllSubmatch(raw, -1) {
			if c := code6.FindSubmatch(m[1]); c != nil && bytes.Contains(m[1], []byte(mail)) {
				code = string(c[1])
			}
		}
		if code == "" {
			last = "no code on the page for made-up people"
		} else if res, err = p.c.PostForm(hub+"/signin", url.Values{"email": {mail}, "password": {password}, "code": {code}}); err != nil {
			return err
		} else {
			raw, _ = io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode/100 == 3 {
				return nil
			}
			last = fmt.Sprintf("%d %.200s", res.StatusCode, strings.Join(strings.Fields(tags.ReplaceAllString(string(raw), " ")), " "))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(31 * time.Second):
		}
	}
	return fmt.Errorf("%s could not sign in: %s", p.name, cmp.Or(last, "no answer"))
}
