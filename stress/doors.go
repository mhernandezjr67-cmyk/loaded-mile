package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"loadedmile/stress/mangle"
)

// entry says how to get past the front door of a part, so the attack reaches
// more than the sign-in. The keys and PINs are the parts' own made-up ones.
type entry struct {
	prefix string            // what its README leaves out of every address
	ids    map[string]string // what to put in an address before anything better was seen
	run    [][]string        // commands of the part that make a key; the last word printed is the key
	signin string            // an address that gives a token for the example in the README
	body   string            // what to send there
	header map[string]string
	desk   string // for another person, who may use the addresses with /desk in them
}

var entries = map[string]entry{
	"core":      {ids: map[string]string{"agency": "BAY"}, run: [][]string{{"add-agency", "BAY", "Bayline EMS", "9000000015"}, {"add-key", "BAY", "stress"}}},
	"patients":  {ids: map[string]string{"agency": "BAY"}, run: [][]string{{"add-agency", "BAY", "Bayline EMS", "(555) 555-0100", "12 Dock St, Houston, TX 77089"}, {"add-key", "BAY", "stress"}}},
	"clients":   {ids: map[string]string{"agency": "BAY"}, run: [][]string{{"add-agency", "-id", "BAY", "-name", "Bayline EMS", "-contact", "Pat Example", "-email", "pat@example.com", "-first", "2026-01"}, {"add-key", "BAY", "stress"}}},
	"charting":  {signin: "/api/v1/sign-in", body: `{"user_id":"BAY-101","pin":"246810","device_id":"stress-1"}`},
	"crew":      {signin: "/api/v1/sign-in", body: `{"staff_id":"CRW-CEDAR-01","pin":"246810","phone_id":"0b9f0c0e-6a55-4d0e-9d39-0d8f7a9f3c11"}`, desk: `{"staff_id":"DSP-CEDAR-1","pin":"246810","phone_id":"0b9f0c0e-6a55-4d0e-9d39-0d8f7a9f3c12"}`},
	"workspace": {header: map[string]string{"X-User-Id": "kpham"}},
	"dispatch":  {prefix: "/api/agencies/{agency_id}", ids: map[string]string{"agency_id": "AGY-CEDAR"}, header: map[string]string{"X-User-Id": "DSP-CEDAR-1"}},
}

// Fault is one thing a door did wrong.
type Fault struct {
	Part   string `json:"part"`
	Kind   string `json:"kind"`
	Route  string `json:"route"`
	Words  string `json:"words"`
	Send   string `json:"send"` // what to send to see it again
	Times  int    `json:"times"`
	Status int    `json:"status"`
}

type door struct {
	name, base, folder string
	pid                int
	entry
	token string

	deskToken string
	r         *rand.Rand
	frozen    bool
	seen      map[string][]string // values for the names in addresses, taken from answers
	faults    map[string]*Fault
	deep      map[string]int // how often a changed or plain example was accepted, by address
	open      map[string]int // addresses that answered 200 to somebody who never signed in
	sent      int
	codes     map[int]int
	c         *http.Client
}

type route struct {
	method, path string
	bodies       [][]byte
}

func (r route) String() string { return r.method + " " + r.path }

var (
	inCode   = regexp.MustCompile("[\"`](GET|POST|PUT|PATCH|DELETE) (/[^\"`\\s]*)[\"`]")
	bare     = regexp.MustCompile("[\"'`](/(?:api|v1|desk|sim|staff|bill|pages|letters|a)[A-Za-z0-9/_{}.?=-]*)[\"'`]")
	inWords  = regexp.MustCompile("`?\\b(GET|POST|PUT|PATCH|DELETE) (/[^\\s`,;)|]*)`?")
	holder   = regexp.MustCompile(`\{([a-z_]+)(?:\.\.\.)?\}|\{\$\}`)
	cellBody = regexp.MustCompile("`(\\{.*?\\})`")
)

// routes reads a part's addresses out of its code and its README, with the
// README's own examples as the first thing to send.
func routes(folder, prefix string) []route {
	at := map[string]*route{}
	var order []string
	add := func(method, path string, bodies ...[]byte) {
		path, _, _ = strings.Cut(path, "#")
		path = strings.ReplaceAll(path, "{$}", "")
		k := method + " " + path
		if at[k] == nil {
			at[k] = &route{method: method, path: path}
			order = append(order, k)
		}
		at[k].bodies = append(at[k].bodies, bodies...)
	}
	_ = filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if slices.Contains([]string{"node_modules", "test", "tools", "pretend", "sim", "results"}, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, "_test.go") || !slices.Contains([]string{".go", ".js", ".html"}, filepath.Ext(p)) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil || len(b) > 4<<20 {
			return nil
		}
		for _, m := range inCode.FindAllStringSubmatch(string(b), -1) {
			add(m[1], m[2])
		}
		for _, m := range bare.FindAllStringSubmatch(string(b), -1) {
			add("GET", m[1])
		}
		return nil
	})
	b, _ := os.ReadFile(filepath.Join(folder, "README.md"))
	var now []string // the addresses of the section being read
	var block *strings.Builder
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "```") {
			if block == nil {
				block = &strings.Builder{}
			} else {
				if raw := []byte(block.String()); json.Valid(raw) {
					for _, k := range now {
						if !strings.HasPrefix(k, "GET ") {
							at[k].bodies = append(at[k].bodies, raw)
						}
					}
				}
				block = nil
			}
			continue
		}
		if block != nil {
			block.WriteString(l + "\n")
			continue
		}
		found := inWords.FindAllStringSubmatch(l, -1)
		if strings.HasPrefix(l, "#") {
			now = nil
		}
		for _, m := range found {
			p := m[2]
			if prefix != "" && !strings.HasPrefix(p, "/api/") {
				p = prefix + p
			}
			add(m[1], p)
			k := m[1] + " " + p
			if strings.HasPrefix(l, "#") {
				now = append(now, k)
			}
			if strings.HasPrefix(l, "|") {
				if c := cellBody.FindStringSubmatch(l); c != nil && json.Valid([]byte(c[1])) {
					at[k].bodies = append(at[k].bodies, []byte(c[1]))
				}
			}
		}
	}
	var out []route
	for _, k := range order {
		out = append(out, *at[k])
	}
	return out
}

var badIDs = []string{"1", "0", "-1", "../../etc/passwd", "%2e%2e%2f", "%00", "%ff%fe", "a%00b", "'%20OR%201=1--", "%22", "<b>x</b>", "9223372036854775808", "null", strings.Repeat("a", 6000), "%F0%9F%98%80", " ", "%0d%0aX-Bad:%201"}

func (d *door) fill(path string) string {
	return holder.ReplaceAllStringFunc(path, func(m string) string {
		n := strings.Trim(strings.TrimSuffix(strings.Trim(m, "{}"), "..."), "$")
		if v := d.seen[n]; len(v) > 0 && d.r.IntN(10) < 7 {
			return url.PathEscape(v[d.r.IntN(len(v))])
		}
		if v := d.ids[n]; v != "" && d.r.IntN(10) < 7 {
			return v
		}
		return strings.ReplaceAll(badIDs[d.r.IntN(len(badIDs))], " ", "%20")
	})
}

// learn keeps every ID in an answer, so later requests ask for real things.
func (d *door) learn(raw []byte) {
	var v any
	if d.frozen || json.Unmarshal(raw, &v) != nil {
		return
	}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, y := range x {
				if s, ok := y.(string); ok && s != "" && len(s) < 120 && strings.HasSuffix(k, "_id") {
					if l := d.seen[k]; len(l) < 40 && !slices.Contains(l, s) {
						d.seen[k] = append(l, s)
						short := strings.TrimSuffix(k, "_id")
						d.seen[short] = append(d.seen[short], s)
						d.seen["id"] = append(d.seen["id"], s)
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
}

var leak = regexp.MustCompile(`SQLSTATE|pgx|pq: |goroutine \d+|panic:|runtime error|/home/|/tmp/|[a-z_]+\.go:\d+|syntax error at or near|violates (?:foreign|unique|check|not-null)|no rows in result set`)

type ask struct {
	route  string
	method string
	path   string
	body   []byte
	head   map[string]string
	signed bool
	what   string
	bad    bool // the request is broken on purpose, so 200 would be wrong for some checks
}

func (d *door) note(kind string, a ask, status int, words string) {
	k := kind + a.route + strings.Join(strings.Fields(regexp.MustCompile(`\d+`).ReplaceAllString(words, "#")), " ")[:min(60, len(strings.Join(strings.Fields(regexp.MustCompile(`\d+`).ReplaceAllString(words, "#")), " ")))]
	f := d.faults[k]
	if f == nil {
		body := a.body
		if len(body) > 1500 {
			body = append(slices.Clone(body[:1500]), fmt.Sprintf("... (%d bytes)", len(a.body))...)
		}
		f = &Fault{Part: d.name, Kind: kind, Route: a.route, Words: fmt.Sprintf("%.400s", words), Send: fmt.Sprintf("%s %.300s (%s, signed in: %v) %s", a.method, a.path, a.what, a.signed, body), Status: status}
		d.faults[k] = f
	}
	f.Times++
}

// send asks once and judges the answer.
func (d *door) send(ctx context.Context, a ask) (int, []byte) {
	d.sent++
	u := d.base + a.path
	req, err := http.NewRequestWithContext(ctx, a.method, u, bytes.NewReader(a.body))
	if err != nil {
		return 0, nil // an address no browser could send either
	}
	if a.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.signed {
		if t := d.token; t != "" {
			if d.deskToken != "" && strings.Contains(a.path, "/desk") {
				t = d.deskToken
			}
			req.Header.Set("Authorization", "Bearer "+t)
		}
		for k, v := range d.header {
			req.Header.Set(k, v)
		}
	}
	for k, v := range a.head {
		if k == "Host" {
			req.Host = v
		} else {
			req.Header.Set(k, v)
		}
	}
	start := time.Now()
	res, err := d.c.Do(req)
	took := time.Since(start)
	if err != nil {
		if ctx.Err() == nil {
			// One more look: a server that closes an idle line is not a crash.
			if !errors.Is(err, io.EOF) && !strings.Contains(err.Error(), "EOF") || len(a.body) < 1<<20 {
				d.note("no answer", a, 0, strings.ReplaceAll(err.Error(), u, "the address"))
			}
		}
		return 0, nil
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	d.codes[res.StatusCode]++
	switch {
	case res.StatusCode == 500 && bytes.Contains(b, []byte("<soapenv:Fault>")):
		// The SOAP standard asks for 500 when a request is refused.
	case res.StatusCode >= 500 && res.StatusCode != 501 && res.StatusCode != 503 && res.StatusCode != 505:
		if low := strings.ToLower(a.path + string(a.body)); strings.Contains(low, "%00") || strings.Contains(low, "%ff") || strings.Contains(low, `\u0000`) {
			a.route = "every address"
			d.note("500 for a zero byte or broken letters", a, res.StatusCode, string(b)) // one cause, so one fault
		} else {
			d.note("server error", a, res.StatusCode, string(b))
		}
	case res.StatusCode == 200:
		d.learn(b)
	}
	if m := leak.Find(b); m != nil && !strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") && !strings.Contains(string(a.body)+a.path, string(m)) {
		i := bytes.Index(b, m)
		d.note("shows its insides", a, res.StatusCode, string(b[max(0, i-80):min(len(b), i+160)]))
	}
	if took > 5*time.Second {
		d.note("slow", a, res.StatusCode, "it took more than 5 seconds")
	}
	return res.StatusCode, b
}

var bodies = map[string]func() []byte{
	"nothing":         func() []byte { return []byte{} },
	"empty object":    func() []byte { return []byte("{}") },
	"a list":          func() []byte { return []byte("[]") },
	"null":            func() []byte { return []byte("null") },
	"a number":        func() []byte { return []byte("1e999") },
	"cut off":         func() []byte { return []byte(`{"a":`) },
	"not text":        func() []byte { return []byte{0xff, 0xfe, 0, 1, 2} },
	"nested deep":     func() []byte { return bytes.Repeat([]byte("["), 200_000) },
	"nested in field": func() []byte { return append(bytes.Repeat([]byte(`{"a":`), 9000), '1') },
	"30 MB":           func() []byte { return append([]byte(`{"a":"`), bytes.Repeat([]byte("a"), 30<<20)...) },
	"same key twice":  func() []byte { return []byte(`{"agency_id":"BAY","agency_id":"CFA"}`) },
	"zero byte":       func() []byte { return []byte(`{"agency_id":"BAY\u0000","trip_id":"\u0000","note":"\ud800"}`) },
}

func (d *door) attack(ctx context.Context, list []route, each int) {
	// What a stranger can see.
	for _, r := range list {
		if r.method == "GET" {
			p := d.fill(r.path)
			if code, b := d.send(ctx, ask{route: r.String(), method: "GET", path: p, what: "a plain look"}); code == 200 {
				d.open[r.path] = len(b)
			}
		}
	}
	if d.token != "" || len(d.header) > 0 {
		for range 2 { // twice: the first round finds the IDs the second one uses
			for _, r := range list {
				if r.method == "GET" {
					d.send(ctx, ask{route: r.String(), method: "GET", path: d.fill(r.path), signed: true, what: "a signed-in look"})
				}
			}
		}
	}
	names := make([]string, 0, len(bodies))
	for n := range bodies {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, r := range list {
		if ctx.Err() != nil {
			return
		}
		if strings.Contains(r.path, "sign-out") || strings.Contains(r.path, "signout") {
			continue
		}
		if r.method == "GET" {
			for range max(8, each/8) {
				p := d.fill(r.path)
				if d.r.IntN(2) == 0 {
					sep := "?"
					if strings.Contains(p, "?") {
						sep = "&"
					}
					p += sep + []string{"limit=-1", "limit=99999999999999999999", "limit=x", "page=-5", "date=2026-02-30", "date=%00", "from=9999-12-31&to=0001-01-01", "from=x&to=y", "q=%00", "q=" + strings.Repeat("a", 5000), "q=%25%5f", "q=%ff", "after=-1", "offset=9223372036854775807", "status=%27", "month=2026-13", "sort=;"}[d.r.IntN(17)]
				}
				d.send(ctx, ask{route: r.String(), method: "GET", path: p, signed: d.r.IntN(4) > 0, what: "an odd address", bad: true})
			}
			continue
		}
		for _, n := range names {
			d.send(ctx, ask{route: r.String(), method: r.method, path: d.fill(r.path), body: bodies[n](), signed: true, what: n, bad: true})
		}
		d.send(ctx, ask{route: r.String(), method: r.method, path: d.fill(r.path), body: []byte("a=1&b=2"), head: map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}, signed: true, what: "a form on another site", bad: true})
		for i := range each {
			if len(r.bodies) == 0 {
				break
			}
			b := r.bodies[d.r.IntN(len(r.bodies))]
			b = d.known(b)
			if i > 2 {
				b = mangle.JSON(d.r, b)
			}
			if code, _ := d.send(ctx, ask{route: r.String(), method: r.method, path: d.fill(r.path), body: b, signed: true, what: "a changed example"}); code/100 == 2 {
				d.deep[r.String()]++
			} else {
				d.deep[r.String()] += 0
			}
		}
		for _, b := range r.bodies[:min(1, len(r.bodies))] {
			if code, _ := d.send(ctx, ask{route: r.String(), method: r.method, path: d.fill(r.path), body: b, what: "without signing in"}); code/100 == 2 {
				d.open[r.String()] = 1
			}
		}
	}
	d.strangers(ctx, list)
}

// These work out an answer from what is sent and keep nothing, so there is nothing for a stranger to read or change.
var keepsNothing = map[string]bool{"coding": true, "owed": true, "series": true}

// strangers plays a web page on another site that is open in the same browser.
// It can send a plain form or text without asking, and with a trick of names it
// can read what a part on this computer shows to anybody.
func (d *door) strangers(ctx context.Context, list []route) {
	for _, r := range list {
		if r.method == "GET" && !keepsNothing[d.name] && d.open[r.path] > 300 && !strings.Contains(r.path, ".") && !strings.Contains(r.path, "signin") && !strings.Contains(r.path, "health") {
			if code, b := d.send(ctx, ask{route: r.String(), method: "GET", path: d.fill(r.path), head: map[string]string{"Host": "evil.example"}, what: "under another site's name"}); code == 200 && len(b) > 300 && json.Valid(b) { // a page without data gives nothing away
				d.note("another site can read it", ask{route: r.String(), method: "GET", path: r.path, what: "Host: evil.example"}, code, "it answers under any name, so a web page elsewhere that points its own name at 127.0.0.1 can read this")
			}
		}
		if r.method != "POST" || strings.Contains(r.path, "sign") || keepsNothing[d.name] {
			continue
		}
		for _, b := range r.bodies[:min(1, len(r.bodies))] {
			if code, _ := d.send(ctx, ask{route: r.String(), method: "POST", path: d.fill(r.path), body: d.known(b), head: map[string]string{"Content-Type": "text/plain", "Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}, what: "plain text from another site"}); code/100 == 2 {
				d.note("another site can change it", ask{route: r.String(), method: "POST", path: r.path, body: b, what: "Content-Type: text/plain, Origin: https://evil.example"}, code, "a web page elsewhere can make this change from the browser of somebody who works here")
			}
		}
	}
}

// known puts IDs the part really has into an example, some of the time.
func (d *door) known(raw []byte) []byte {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, y := range x {
				if a := d.ids["agency"]; k == "agency_id" && a != "" && d.r.IntN(20) > 0 {
					x[k] = a // the agency the key belongs to
					continue
				}
				// A program sends each message once, under a number of its own.
				if slices.Contains([]string{"message_id", "event_id", "entry_id", "key", "request_id"}, k) && d.r.IntN(20) > 0 {
					x[k] = fmt.Sprintf("s%d-%d", d.r.IntN(1<<30), d.r.IntN(1<<30))
					if s, _ := y.(string); len(s) == 36 {
						x[k] = fmt.Sprintf("%08x-%04x-4%03x-a%03x-%012x", d.r.Uint32(), d.r.IntN(1<<16), d.r.IntN(1<<12), d.r.IntN(1<<12), d.r.Uint64()>>16)
					}
					continue
				}
				if l := d.seen[k]; len(l) > 0 && d.r.IntN(2) == 0 {
					if _, ok := y.(string); ok {
						x[k] = l[d.r.IntN(len(l))]
						continue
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

// lines talks to the port below HTTP: nonsense, and many callers that never
// finish their sentence. The part must still answer everybody else.
func (d *door) lines(ctx context.Context) {
	host := strings.TrimPrefix(d.base, "http://")
	for _, raw := range []string{"\x16\x03\x01\x02\x00\x01\x00", "GET\r\n\r\n", "GET / HTTP/9.9\r\n\r\n", "POST / HTTP/1.1\r\nHost: a\r\nContent-Length: -1\r\n\r\n", "POST / HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: chunked\r\nContent-Length: 5\r\n\r\nzz\r\n", "GET / HTTP/1.1\r\nHost: a\r\n" + strings.Repeat("X-A: b\r\n", 100_000) + "\r\n"} {
		if c, err := net.DialTimeout("tcp", host, 5*time.Second); err == nil {
			_ = c.SetDeadline(time.Now().Add(3 * time.Second))
			_, _ = io.WriteString(c, raw)
			_, _ = io.Copy(io.Discard, io.LimitReader(c, 1<<16))
			c.Close()
		}
	}
	var held []net.Conn
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	for range 600 {
		c, err := net.DialTimeout("tcp", host, 5*time.Second)
		if err != nil {
			d.note("does not take calls", ask{route: "every address", method: "GET", path: "/", what: "600 callers who never finish"}, 0, err.Error())
			break
		}
		_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: "+host+"\r\nX-Slow: ")
		held = append(held, c)
	}
	start := time.Now()
	if code, _ := d.send(ctx, ask{route: "every address", method: "GET", path: "/", what: "while 600 callers never finish their request"}); code != 0 && time.Since(start) > 2*time.Second {
		d.note("slow", ask{route: "every address", method: "GET", path: "/"}, code, "one answer took "+time.Since(start).Round(time.Second).String()+" with 600 unfinished requests open")
	}
	// A caller that never finishes must be cut off in the end, or they pile up.
	if len(held) > 0 {
		_ = held[0].SetReadDeadline(time.Now().Add(45 * time.Second))
		if _, err := bufio.NewReader(held[0]).ReadByte(); err != nil && errors.Is(err, os.ErrDeadlineExceeded) {
			d.note("never hangs up", ask{route: "every address", method: "GET", path: "/", what: "headers that never end"}, 0, "a caller who sends half a request is still connected after 45 seconds, so enough of them use up every connection")
		}
	}
}

// enter gets a key or a token the way a real user of the part would.
func (d *door) enter(ctx context.Context) error {
	if len(d.run) > 0 {
		env, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", d.pid))
		if err != nil {
			return err
		}
		exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", d.pid))
		if err != nil {
			return err
		}
		for i, args := range d.run {
			c := exec.CommandContext(ctx, exe, args...)
			c.Env = strings.Split(strings.TrimRight(string(env), "\x00"), "\x00")
			c.Dir, _ = os.Readlink(fmt.Sprintf("/proc/%d/cwd", d.pid))
			out, err := c.CombinedOutput()
			if i == len(d.run)-1 {
				if err != nil {
					return fmt.Errorf("%s: %w: %s", strings.Join(args, " "), err, out)
				}
				w := strings.Fields(string(out))
				if len(w) == 0 {
					return errors.New("no key was printed")
				}
				d.token = w[len(w)-1]
			}
		}
		return nil
	}
	if d.signin == "" {
		return nil
	}
	var err error
	if d.token, err = d.sign(ctx, d.body); err == nil && d.desk != "" {
		d.deskToken, err = d.sign(ctx, d.desk)
	}
	return err
}

func (d *door) sign(ctx context.Context, body string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", d.base+d.signin, strings.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := d.c.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var got struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(b, &got) != nil || got.Token == "" {
		return "", fmt.Errorf("sign-in answered %d: %.200s", res.StatusCode, b)
	}
	return got.Token, nil
}

func newRand(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, 11)) }

type standing struct {
	Overall string    `json:"overall"`
	Parts   []running `json:"parts"`
	Sites   []struct {
		Name string `json:"name"`
		To   string `json:"to"`
	} `json:"sites"`
}

type running struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	Page     string `json:"page"`
	Pid      int    `json:"pid"`
	Restarts int    `json:"restarts"`
}

// site is where people open a part, behind the sign-in.
func (s *standing) site(part string) string {
	for _, x := range s.Sites {
		if x.Name == part {
			return "http://" + x.To
		}
	}
	return ""
}

func look(ctx context.Context, page string) (s standing, err error) {
	req, err := http.NewRequestWithContext(ctx, "GET", page+"/status.json", nil)
	if err != nil {
		return s, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return s, err
	}
	defer res.Body.Close()
	return s, json.NewDecoder(res.Body).Decode(&s)
}

// What a stranger may see: that a part is alive, how to sign in, and pages without data.
var forAll = regexp.MustCompile(`health|sign-?in|/hello|/forgot|/v1/keys|/jwks\.json$|/rights|\.(css|js|webmanifest|svg|png|html)$|^/$|^/desk$`)

// doors attacks every part that ops is running. page is the ops status page.
func doors(ctx context.Context, root, page, out string, each int, seed uint64, only []string, closed bool) error {
	s, err := look(ctx, page)
	if err != nil {
		return fmt.Errorf("start everything first, with ops up: %w", err)
	}
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}
	var all []*Fault
	before := map[string]int{}
	type seen struct {
		d    *door
		note string
		n    int
	}
	var list []seen
	for _, p := range s.Parts {
		if len(only) > 0 && !slices.Contains(only, p.Name) || p.Page == "" {
			continue
		}
		folder := filepath.Join(root, p.Name)
		if _, err := os.Stat(folder); err != nil {
			continue // a pretend payer
		}
		before[p.Name] = p.Restarts
		d := newDoor(p.Name, p.Page, folder, p.Pid, entries[p.Name], seed)
		note := "no sign-in"
		if err := d.enter(ctx); err != nil {
			note = "COULD NOT SIGN IN: " + err.Error()
		} else if d.token != "" || len(d.header) > 0 {
			note = "signed in"
		}
		all := routes(folder, d.prefix)
		d.attack(ctx, all, each)
		list = append(list, seen{d, note, len(all)})
	}
	// The callers who never finish take most of a minute, so many parts get them at the same time.
	// Not all, because a program may hold only so many lines open.
	var slowly sync.WaitGroup
	room := make(chan bool, 15)
	for _, x := range list {
		slowly.Go(func() {
			room <- true
			defer func() { <-room }()
			x.d.lines(ctx)
		})
	}
	slowly.Wait()
	for _, x := range list {
		d := x.d
		if closed && !keepsNothing[d.name] {
			for k := range d.open {
				if d.name == "access" && k == "/letters" { // stands in for real mail, only on a computer for testing
					continue
				}
				if !forAll.MatchString(k) {
					d.note("open to strangers", ask{route: k, method: "", path: k, what: "without signing in"}, 200, "it answers somebody who never signed in, while the shared sign-in is on")
				}
			}
		}
		if code, _ := d.send(ctx, ask{route: "every address", method: "GET", path: "/", what: "after everything"}); code == 0 {
			d.note("is gone", ask{route: "every address", method: "GET", path: "/"}, 0, "it no longer answers after the attack")
		}
		codes := []string{}
		for c, n := range d.codes {
			codes = append(codes, fmt.Sprintf("%d×%d", c, n))
		}
		slices.Sort(codes)
		fmt.Printf("%-12s %d addresses, %d requests (%s): %s\n", d.name, x.n, d.sent, x.note, strings.Join(codes, " "))
		mine := []*Fault{}
		for _, f := range d.faults {
			mine = append(mine, f)
		}
		slices.SortFunc(mine, func(a, b *Fault) int {
			return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.Route, b.Route))
		})
		for _, f := range mine {
			fmt.Printf("    %-18s %4dx %s\n        got  %d %.260s\n        send %.400s\n", f.Kind, f.Times, f.Route, f.Status, strings.Join(strings.Fields(f.Words), " "), f.Send)
		}
		shown := []string{}
		for k, n := range d.deep {
			shown = append(shown, fmt.Sprintf("%s ×%d", k, n))
		}
		slices.Sort(shown)
		fmt.Printf("    examples accepted: %s\n", strings.Join(shown, "  "))
		shown = shown[:0]
		for k := range d.open {
			shown = append(shown, k)
		}
		slices.Sort(shown)
		fmt.Printf("    open without signing in: %s\n", strings.Join(shown, "  "))
		all = append(all, mine...)
	}
	time.Sleep(3 * time.Second)
	if after, err := look(ctx, page); err == nil {
		for _, p := range after.Parts {
			if n, ok := before[p.Name]; ok && p.Restarts > n {
				all = append(all, &Fault{Part: p.Name, Kind: "crashed", Route: "unknown", Words: fmt.Sprintf("it was restarted %d times during the attack", p.Restarts-n), Times: p.Restarts - n})
				fmt.Printf("%-12s CRASHED: restarted %d times during the attack\n", p.Name, p.Restarts-n)
			}
		}
	}
	raw, err := json.MarshalIndent(all, "", " ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "doors.json"), raw, 0o600); err != nil {
		return err
	}
	if len(all) > 0 {
		return fmt.Errorf("%d faults, also in %s", len(all), filepath.Join(out, "doors.json"))
	}
	return nil
}
