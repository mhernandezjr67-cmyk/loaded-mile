package world

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"loadedmile/orders/desk"
	"loadedmile/orders/need"
	"loadedmile/orders/pass"
)

// Plan is how big the made-up world is.
type Plan struct {
	Agencies int
	Days     int // on which people order
	Orders   int // a day, at each agency
	Seed     uint64
}

// Rough is how the proof treats the program.
type Rough struct {
	Exe, DSN, Dir string
	KillEvery     time.Duration // on average; 0 never kills it
	Say           func(string, ...any)
}

// Report counts what happened.
type Report struct {
	Orders, Series, Vans, Cancelled, Lost, TooLate         int
	Rides                                                  int
	Physician, Nurse, Paper, Said, Missing, Again, Changed int
	Refused                                                int // things the program had to say no to, and did
	Mails, Events                                          int
	Kills, Retries, LostAnswers, Calls                     int
	Faults                                                 []string
}

// Words says it for people.
func (r *Report) Words(took time.Duration) string {
	return fmt.Sprintf(`%d orders, %d of them again and again, %d for a wheelchair van, in %s
%d rides in dispatch. %d orders were cancelled, %d by dispatch itself. %d could not be handed over before the pickup, and the facility was told
%d certifications signed by a physician with a link, %d by a nurse on the page, %d on paper. %d times somebody said it is not right
%d signatures never came. %d orders were covered by a signature from before, %d needed the physician only after a later order
%d times the program had to say no, and did. %d mails, %d messages for other parts
Dispatch lost %d answers in %d calls. The program was killed %d times, and %d requests had to be sent again
`, r.Orders, r.Series, r.Vans, took.Round(time.Second), r.Rides, r.Cancelled, r.Lost, r.TooLate, r.Physician, r.Nurse, r.Paper, r.Said, r.Missing, r.Again, r.Changed, r.Refused, r.Mails, r.Events, r.LostAnswers, r.Calls, r.Kills, r.Retries)
}

const key = "a-made-up-key-for-the-proof-only"

type driver struct {
	r              Rough
	addr           string
	sign           ed25519.PrivateKey
	env            []string
	mu             sync.Mutex
	proc           *exec.Cmd
	over           bool
	now            atomic.Pointer[time.Time]
	kills, retries atomic.Int64
}

func (d *driver) clock(t time.Time) error {
	d.now.Store(&t)
	tmp := filepath.Join(d.r.Dir, "clock.new")
	if err := os.WriteFile(tmp, []byte(t.UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(d.r.Dir, "clock"))
}

func (d *driver) start() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.over {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(d.r.Dir, "program.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck // the child has its own copy
	c := exec.Command(d.r.Exe, "serve", "-addr", d.addr, "-every", "50ms", "-clock-file", filepath.Join(d.r.Dir, "clock"))
	c.Env = append(os.Environ(), d.env...)
	c.Stdout, c.Stderr = f, f
	if err := c.Start(); err != nil {
		return err
	}
	d.proc = c
	return nil
}

func (d *driver) kill() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.proc != nil {
		d.proc.Process.Kill() //nolint:errcheck // it may be gone already
		d.proc.Wait()         //nolint:errcheck // killed on purpose
		d.proc = nil
	}
}

var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: time.Minute}

type answer struct {
	code   int
	body   string
	header http.Header
}

// ask repeats a request until the program answers, across its deaths.
func (d *driver) ask(ctx context.Context, make func() *http.Request) (*answer, error) {
	for try := range 1500 {
		if try > 0 {
			d.retries.Add(1)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(40 * time.Millisecond):
			}
		}
		r, err := client.Do(make().WithContext(ctx))
		if err != nil {
			continue
		}
		b, err := io.ReadAll(r.Body)
		r.Body.Close() //nolint:errcheck // read already
		if err != nil || r.StatusCode == 503 {
			continue
		}
		return &answer{r.StatusCode, string(b), r.Header}, nil
	}
	return nil, errors.New("the program stopped answering")
}

func (d *driver) api(ctx context.Context, method, path string, in, out any) error {
	b, _ := json.Marshal(in)
	a, err := d.ask(ctx, func() *http.Request {
		q, _ := http.NewRequest(method, "http://"+d.addr+path, bytes.NewReader(b))
		q.Header.Set("Authorization", "Bearer "+key)
		return q
	})
	if err == nil && a.code != 200 {
		err = fmt.Errorf("%s %s: status %d: %.300s", method, path, a.code, a.body)
	}
	if err == nil && out != nil {
		err = json.Unmarshal([]byte(a.body), out)
	}
	return err
}

// office opens a page with a pass signed the way the sign-in signs it.
func (d *driver) office(ctx context.Context, method, path string, f url.Values) (*answer, error) {
	return d.ask(ctx, func() *http.Request {
		q, _ := http.NewRequest(method, "http://"+d.addr+path, strings.NewReader(f.Encode()))
		q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "orders", UserID: "u1", Name: "Billie Sample", May: map[string][]string{"*": {"bills.look", "bills.work", "people.manage"}}, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", d.sign))
		return q
	})
}

// page opens a page of a facility with a session.
func (d *driver) page(ctx context.Context, session, method, path string, f url.Values) (*answer, error) {
	return d.ask(ctx, func() *http.Request {
		q, _ := http.NewRequest(method, "http://"+d.addr+path, strings.NewReader(f.Encode()))
		q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if session != "" {
			q.AddCookie(&http.Cookie{Name: "lm_orders", Value: session})
		}
		return q
	})
}

// settle waits for a round with dispatch that began at the present time and went well.
func (d *driver) settle(ctx context.Context) error {
	for range 4000 {
		a, err := d.ask(ctx, func() *http.Request { q, _ := http.NewRequest("GET", "http://"+d.addr+"/healthz", nil); return q })
		if err != nil {
			return err
		}
		var h struct {
			At time.Time `json:"last_round_at"`
		}
		json.Unmarshal([]byte(a.body), &h) //nolint:errcheck // then there was none yet
		if !h.At.Before(*d.now.Load()) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(15 * time.Millisecond):
		}
	}
	return errors.New("no round with dispatch went well for a minute")
}

var alert = regexp.MustCompile(`role="alert">([^<]*)`)

func (a *answer) says() string {
	if m := alert.FindStringSubmatch(a.body); m != nil {
		return html.UnescapeString(m[1])
	}
	return fmt.Sprintf("status %d", a.code)
}

type staff struct {
	name, email, credential, password, secret, session string
	at                                                 *house
}

type house struct {
	id, place string
	staff     []*staff
	patients  []*patient
	dr        map[string]string // physician's name by email
}

type patient struct {
	name, born string
	id         string // here
	a          need.Answers
	orders     []*made
	dr         int
}

// signature is one that the world gave and the program took.
type signature struct {
	name, credential, how, on string
}

// made is an order as the made-up people know it.
type made struct {
	id, from, to   string
	who            *staff
	p              *patient
	a              need.Answers
	days           []string
	clock, back    string
	series, round  bool
	level          string
	needed, only   bool // a certification; and only the physician may sign
	changed        bool // it needed the physician only after a later order
	placed, called bool // called off by the facility
	lost           bool // called off by dispatch
	sig            *signature
	said           bool // somebody said it is not right
	why            string
}

func (m *made) last() string { return m.days[len(m.days)-1] }

type town struct {
	d       *driver
	id      string
	play    *Dispatch
	r       *mrand.Rand
	loc     *time.Location
	houses  []*house
	orders  []*made
	links   []*letter
	events  map[string]string
	missing map[string]int
	signed  map[string]int
	rep     Report
}

type letter struct {
	token, email string
	due          time.Time
	refuse       bool
}

func (t *town) fault(f string, a ...any) {
	t.rep.Faults = append(t.rep.Faults, t.id+": "+fmt.Sprintf(f, a...))
}

func (t *town) now() time.Time { return t.d.now.Load().In(t.loc) }

// truth is what answers lead to, thought out once more from the other end.
func truth(a *need.Answers) (vehicle, level string) {
	has := func(l ...string) bool {
		return slices.ContainsFunc(l, func(k string) bool { return slices.Contains(a.Needs, k) })
	}
	level = "BLS"
	if has("monitor", "iv") {
		level = "ALS"
	}
	if has("vent", "drip") {
		level = "CCT"
	}
	said := a.Sit + a.Up + a.Walk
	switch {
	case strings.Contains(said, "unsure"), a.Sit == "yes" && has("still", "wound"), said == "nonoyes":
		return "ask", level
	case len(a.Needs) == 0 && a.Sit == "yes":
		return "van", "WC"
	case len(a.Needs) == 0 && said != "nonono":
		return "ask", level
	}
	return "ambulance", level
}

// often says it straight from the words of the rule: three in ten days, or one in each of three weeks.
func often(days []string) bool {
	n := map[int]bool{}
	for _, d := range days {
		x, _ := time.Parse(time.DateOnly, d)
		n[int(x.Unix()/86400)] = true
	}
	for a := range n {
		ten := 0
		week := [3]bool{}
		for i := range 21 {
			if n[a+i] {
				week[i/7] = true
				if i < 10 {
					ten++
				}
			}
		}
		if ten >= 3 || week == [3]bool{true, true, true} {
			return true
		}
	}
	return false
}

func (t *town) often(m *made) bool {
	if !m.round {
		return false
	}
	lo, hi := shift(m.days[0], -21), shift(m.last(), 21)
	l := slices.Clone(m.days)
	for _, x := range m.p.orders {
		if x != m && x.placed && !x.called && !x.lost && x.round {
			for _, d := range x.days {
				if d >= lo && d <= hi {
					l = append(l, d)
				}
			}
		}
	}
	return often(l)
}

func shift(day string, n int) string {
	x, _ := time.Parse(time.DateOnly, day)
	return x.AddDate(0, 0, n).Format(time.DateOnly)
}

var reasons = []string{"Dialysis", "Wound care", "CT of the chest", "Follow-up after surgery", "Admission", "Ultraschall & \"mehr\"", "Radiation"}
var conditions = []string{"Stroke in spring, cannot hold herself upright", "Left hip broken, cannot bear any weight", "Heart failure, short of breath lying flat", "Très faible après l'opération, <très> fatiguée", "Deep wound at the tail bone, turns every hour", "Confused, tries to climb out of every chair"}

func (t *town) answers() need.Answers {
	a := need.Answers{Needs: []string{}, Lives: "here", Why: conditions[t.r.IntN(len(conditions))]}
	yn := []string{"yes", "no"}
	switch t.r.IntN(10) {
	case 0, 1: // rides sitting
		a.Sit, a.Up, a.Walk = "yes", yn[t.r.IntN(2)], yn[t.r.IntN(2)]
	case 2:
		a.Sit, a.Up, a.Walk = yn[t.r.IntN(2)], yn[t.r.IntN(2)], []string{"yes", "no", "unsure"}[t.r.IntN(3)]
	default:
		a.Sit, a.Up, a.Walk = "no", "no", "no"
	}
	for range t.r.IntN(3) {
		if t.r.IntN(2) == 0 {
			k := need.Needs[t.r.IntN(len(need.Needs))].Key
			if !slices.Contains(a.Needs, k) {
				a.Needs = append(a.Needs, k)
			}
		}
	}
	if t.r.IntN(6) == 0 {
		a.Lives = "home"
	}
	return a
}

// signIn gets a session. A code works once, so after a lost answer the next one is taken.
func (t *town) signIn(ctx context.Context, p *staff) error {
	for _, off := range []time.Duration{-30 * time.Second, 0, 30 * time.Second} {
		a, err := t.d.page(ctx, "", "POST", "/signin", url.Values{"email": {p.email}, "password": {p.password}, "code": {desk.Code(p.secret, t.now().Add(off))}})
		if err != nil {
			return err
		}
		if a.code == 303 {
			for _, c := range (&http.Response{Header: a.header}).Cookies() {
				if c.Name == "lm_orders" {
					p.session = c.Value
				}
			}
			return nil
		}
	}
	return fmt.Errorf("%s cannot sign in", p.email)
}

func (t *town) setUp(ctx context.Context, n int) error {
	if err := t.d.api(ctx, "PUT", "/v1/agencies/"+t.id, map[string]any{"agency_id": t.id, "name": fmt.Sprintf("Sample EMS %d", n), "phone": "555-0100", "dispatcher": Dispatcher}, nil); err != nil {
		return err
	}
	if err := errors.Join(t.d.clock(t.now().Add(time.Second)), t.d.settle(ctx)); err != nil { // a round that knows the agency
		return err
	}
	secret := regexp.MustCompile(`class="mono">([^<]+)</b>`)
	for i, place := range []string{"PLC-CEDAR", "PLC-MERCY", "PLC-RIVER"} {
		path := "/office/" + t.id + "/facilities"
		a, err := t.d.office(ctx, "POST", path, url.Values{"place": {place}, "phone": {"555-0110"}})
		if err != nil {
			return err
		}
		h := &house{place: place, dr: map[string]string{}}
		if a.code == 303 {
			h.id = strings.TrimSuffix(strings.TrimPrefix(a.header.Get("Location"), path+"/"), "?done=saved")
		} else { // the answer to the first try was lost
			b, err := t.d.office(ctx, "GET", "/office/"+t.id, nil)
			if err != nil {
				return err
			}
			m := regexp.MustCompile(`facilities/(FAC-[A-Z2-7]+)">` + regexp.QuoteMeta(Places[slices.IndexFunc(Places, func(p Place) bool { return p.ID == place })].Name)).FindStringSubmatch(b.body)
			if m == nil {
				return fmt.Errorf("%s was not added: %s", place, a.says())
			}
			h.id = m[1]
		}
		for j, credential := range []string{[]string{"RN", "CM", "LPN"}[i], ""} {
			for try := 0; ; try++ { // after a lost answer the password is lost, too, so another email is taken
				p := &staff{name: fmt.Sprintf("%s Sample", []string{"Nora", "Casey", "Lena", "Carl", "Omar", "Pia"}[i+3*j]), email: fmt.Sprintf("p%d-%d-%d@%s.example", i, j, try, strings.ToLower(t.id)), credential: credential, at: h}
				a, err := t.d.office(ctx, "POST", path+"/"+h.id, url.Values{"name": {p.name}, "email": {p.email}, "credential": {credential}})
				if err != nil {
					return err
				}
				if m := secret.FindAllStringSubmatch(a.body, 2); a.code == 200 && len(m) == 2 {
					p.password, p.secret = m[0][1], m[1][1]
					h.staff = append(h.staff, p)
					break
				}
				if try > 5 {
					return fmt.Errorf("no login for %s: %s", p.email, a.says())
				}
			}
		}
		for j := range 9 {
			h.patients = append(h.patients, &patient{name: []string{"Ada", "Ben", "Cora", "Drew", "Eli", "Fay", "Gus", "Hana", "Ines"}[j] + " Sample", born: fmt.Sprintf("19%d-0%d-1%d", 30+j, 1+j, j), a: t.answers(), dr: t.r.IntN(2)})
		}
		t.houses = append(t.houses, h)
	}
	return nil
}

var orderPath = regexp.MustCompile(`^/orders/(ORD-[A-Z2-7]+)$`)

// newOrder fills in the form, looks at what it leads to and orders.
func (t *town) newOrder(ctx context.Context) error {
	h := t.houses[t.r.IntN(len(t.houses))]
	who, p := h.staff[t.r.IntN(2)], h.patients[t.r.IntN(len(h.patients))]
	if t.r.IntN(7) == 0 {
		p.a = t.answers()
	}
	now := t.now()
	first := now.AddDate(0, 0, 1+t.r.IntN(9))
	hour := 6 + t.r.IntN(10)
	m := &made{who: who, p: p, a: p.a, round: t.r.IntN(5) > 0, clock: fmt.Sprintf("%02d:%02d", hour, 5*t.r.IntN(12)), from: h.place}
	for m.to = h.place; m.to == h.place; m.to = Places[1+t.r.IntN(len(Places)-1)].ID {
	}
	form := url.Values{"once": {rand.Text()}, "way": {"out"}, "place": {m.to}, "day": {first.Format(time.DateOnly)}, "pickup": {m.clock}, "reason": {reasons[t.r.IntN(len(reasons))]},
		"sit": {m.a.Sit}, "up": {m.a.Up}, "walk": {m.a.Walk}, "need": m.a.Needs, "why": {m.a.Why}, "lives": {m.a.Lives}, "payer": {"PAY-MCR"}}
	if t.r.IntN(4) == 0 {
		form.Set("way", "in")
		m.from, m.to = m.to, m.from
	}
	if p.id != "" && t.r.IntN(2) == 0 {
		form.Set("patient", p.id)
	} else {
		form.Set("name", strings.ReplaceAll(p.name, " ", strings.Repeat(" ", 1+t.r.IntN(2))))
		form.Set("born", p.born)
	}
	m.days = []string{first.Format(time.DateOnly)}
	if m.round {
		m.back = fmt.Sprintf("%02d:%02d", hour+4, 5*t.r.IntN(12))
		form.Set("back", "time")
		form.Set("return", m.back)
	}
	if t.r.IntN(5) == 0 {
		m.series = true
		form.Set("appointment", fmt.Sprintf("%02d:58", hour))
		week := []int{int(first.Weekday())}
		for range t.r.IntN(3) {
			if d := t.r.IntN(7); !slices.Contains(week, d) {
				week = append(week, d)
			}
		}
		until := first.AddDate(0, 0, t.r.IntN(29))
		form.Set("until", until.Format(time.DateOnly))
		m.days = nil
		for x := first; !x.After(until); x = x.AddDate(0, 0, 1) {
			if slices.Contains(week, int(x.Weekday())) {
				m.days = append(m.days, x.Format(time.DateOnly))
			}
		}
		for _, d := range week {
			form.Add("weekday", fmt.Sprint(d))
		}
	}
	// One patient rides from one place once a day, or dispatch rightly asks whether it is a mistake.
	for _, x := range p.orders {
		if !x.called && slices.ContainsFunc(m.days, func(d string) bool { return slices.Contains(x.days, d) }) {
			return nil
		}
	}
	a, err := t.d.page(ctx, who.session, "POST", "/new", form)
	if err != nil {
		return err
	}
	g := orderPath.FindStringSubmatch(a.header.Get("Location"))
	if a.code != 303 || g == nil {
		return fmt.Errorf("a good form is not taken: %s, %v", a.says(), form)
	}
	m.id = g[1]
	vehicle, level := truth(&m.a)
	m.level = level
	a, err = t.d.page(ctx, who.session, "POST", "/orders/"+m.id+"/order", url.Values{"version": {"1"}})
	if err != nil {
		return err
	}
	if vehicle == "ask" {
		if t.rep.Refused++; a.code != 409 {
			t.fault("%s: answers that do not fit together are ordered: %+v", m.id, m.a)
		}
		p.a = t.answers()
		return nil
	}
	if a.code != 303 {
		return fmt.Errorf("a good order is not taken: %s", a.says())
	}
	m.placed = true
	t.rep.Orders++
	if m.series {
		t.rep.Series++
	}
	if level == "WC" {
		t.rep.Vans++
	}
	// What has to be signed, for this one and now for the others.
	again := t.often(m)
	m.only = again && level != "WC"
	m.needed = m.only || level != "WC" && m.a.Lives != "home"
	others := p.orders
	p.orders, t.orders = append(p.orders, m), append(t.orders, m)
	if again {
		for _, x := range others {
			start, _ := time.ParseInLocation("2006-01-02 15:04", x.days[0]+" "+x.clock, t.loc)
			if x.called || x.lost || x.only || x.level == "WC" || !start.After(now) || !t.often(x) || x.sig != nil && need.Physician(x.sig.credential) {
				continue
			}
			x.needed, x.only, x.sig, x.said, x.changed = true, true, nil, false, true
			t.rep.Changed++
		}
	}
	if p.id == "" {
		b, err := t.d.page(ctx, who.session, "GET", "/new", nil)
		if err != nil {
			return err
		}
		if g := regexp.MustCompile(`value="(PAT-[A-Z2-7]+)">` + regexp.QuoteMeta(p.name)).FindStringSubmatch(b.body); g != nil {
			p.id = g[1]
		}
	}
	return nil
}

var (
	statementRe = regexp.MustCompile(`name="statement" value="(CRT-[A-Z2-7]+)"`)
	hashRe      = regexp.MustCompile(`name="hash" value="([0-9a-f]{64})"`)
	physicianRe = regexp.MustCompile(`<option value="(PHY-[A-Z2-7]+)"[^>]*>([^,<]+), `)
)

var doctors = []struct{ name, npi string }{{"Dana Sample", "1234567893"}, {"Mel Sample", "1003000126"}}

// paper does something about the certification of one order: signs it, asks the physician, takes in a paper, or lets it be.
func (t *town) paper(ctx context.Context, m *made) error {
	if !m.needed || m.sig != nil || m.said || m.called || m.lost {
		return nil
	}
	who := m.who.at.staff[t.r.IntN(2)]
	path := "/orders/" + m.id
	a, err := t.d.page(ctx, who.session, "GET", path, nil)
	if err != nil {
		return err
	}
	st := statementRe.FindStringSubmatch(a.body)
	if st == nil {
		return nil // covered by a signature from before, or over. The end looks at it
	}
	switch what := t.r.IntN(10); {
	case what < 4: // on the page
		f := url.Values{"statement": {st[1]}, "agree": {"yes"}, "typed": {strings.ToUpper(who.name)}, "employer": {"facility"}, "firsthand": {"yes"}, "physician": {"Dana Sample"}, "whynot": {"In surgery until tomorrow"}}
		h := hashRe.FindStringSubmatch(a.body)
		if may := who.credential != "" && !m.only; may != (h != nil) {
			t.fault("%s: the page offers a signature: %v, should be %v", m.id, h != nil, may)
		}
		if h != nil {
			f.Set("hash", h[1])
		} else { // somebody tries it anyway
			sum := t.words(ctx, m)
			f.Set("hash", sum)
		}
		a, err := t.d.page(ctx, who.session, "POST", path+"/sign", f)
		if err != nil {
			return err
		}
		if h == nil {
			if t.rep.Refused++; a.code == 303 {
				t.fault("%s: somebody signed who may not", m.id)
			}
			return nil
		}
		if a.code != 303 {
			return fmt.Errorf("%s: a good signature is not taken: %s", m.id, a.says())
		}
		m.sig = &signature{who.name, who.credential, "login", t.now().Format(time.DateOnly)}
	case what < 8: // a link for the physician
		dr := doctors[m.p.dr]
		email := fmt.Sprintf("dr%d@%s.example", m.p.dr, strings.ToLower(m.who.at.id))
		id := ""
		for _, g := range physicianRe.FindAllStringSubmatch(a.body, -1) {
			if g[2] == dr.name {
				id = g[1]
			}
		}
		if id == "" {
			a, err = t.d.page(ctx, who.session, "POST", path+"/physician", url.Values{"statement": {st[1]}, "name": {dr.name}, "credential": {"MD"}, "npi": {dr.npi}, "email": {email}})
		} else {
			a, err = t.d.page(ctx, who.session, "POST", path+"/ask", url.Values{"statement": {st[1]}, "physician": {id}})
		}
		if err != nil {
			return err
		}
		if a.code != 303 {
			return fmt.Errorf("%s: the physician is not asked: %s", m.id, a.says())
		}
	case what == 8: // on paper
		on := t.now().Format(time.DateOnly)
		f := url.Values{"statement": {st[1]}, "name": {doctors[m.p.dr].name}, "credential": {"MD"}, "on": {on}}
		s := signature{doctors[m.p.dr].name, "MD", "paper", on}
		if t.r.IntN(3) == 0 {
			f.Set("name", "Kim Sample")
			f.Set("credential", "NP")
			f.Set("employer", "physician")
			f.Set("firsthand", "yes")
			f.Set("physician", "Dana Sample")
			f.Set("whynot", "On leave this week")
			s.name, s.credential = "Kim Sample", "NP"
		}
		may := !m.only || s.credential == "MD" && m.last() >= on
		a, err := t.d.office(ctx, "POST", "/office/"+t.id+"/orders/"+m.id+"/paper", f)
		switch {
		case err != nil:
			return err
		case may && a.code == 303, may && strings.Contains(a.says(), "signed already"): // the answer to the first try was lost
			m.sig = &s
		case may:
			return fmt.Errorf("%s: a good paper is not taken: %s", m.id, a.says())
		default:
			if t.rep.Refused++; a.code == 303 {
				t.fault("%s: a paper counts that may not", m.id)
			}
		}
	}
	return nil
}

// words finds the fingerprint of a certification through the office, for somebody who tries to go around the page.
func (t *town) words(ctx context.Context, m *made) string {
	a, err := t.d.office(ctx, "GET", "/office/"+t.id+"/orders/"+m.id, nil)
	if err != nil {
		return ""
	}
	g := regexp.MustCompile(`(?s)class="paperwords">(.*?)</p>`).FindStringSubmatch(a.body)
	if g == nil {
		return ""
	}
	return sum(html.UnescapeString(g[1]))
}

// mail takes the messages of all agencies and hands them to whom they are for.
func mail(ctx context.Context, d *driver, towns []*town) error {
	for {
		var in struct{ Events []desk.Event }
		if err := d.api(ctx, "GET", "/v1/events?limit=500", nil, &in); err != nil {
			return err
		}
		for _, e := range in.Events {
			i := slices.IndexFunc(towns, func(t *town) bool { return t.id == e.Agency })
			t := towns[i]
			b, _ := json.Marshal(e.Body)
			if old, ok := t.events[e.ID]; ok && old != string(b) {
				t.fault("message %s changed", e.ID)
			} else if !ok {
				t.events[e.ID] = string(b)
				t.take(e, string(b))
			}
			if err := d.api(ctx, "POST", "/v1/agencies/"+e.Agency+"/events/"+url.PathEscape(e.ID)+"/ack", nil, nil); err != nil {
				return err
			}
		}
		if len(in.Events) < 500 {
			return nil
		}
	}
}

func (t *town) take(e desk.Event, body string) {
	switch e.Type {
	case "mail":
		t.rep.Mails++
		for _, name := range []string{"Ada", "Ben", "Cora", "Drew", "Eli", "Fay", "Gus", "Hana", "Ines", "PAT-"} {
			if strings.Contains(body, name) {
				t.fault("a mail names a patient: %s", body)
			}
		}
		if g := regexp.MustCompile(`/sign/([A-Za-z0-9_-]{43})`).FindStringSubmatch(body); g != nil && t.r.IntN(3) > 0 { // one of three is never opened
			t.links = append(t.links, &letter{token: g[1], email: fmt.Sprint(e.Body["to"]), due: t.now().Add(time.Duration(t.r.IntN(90)) * time.Hour), refuse: t.r.IntN(12) == 0})
		}
	case "statement_missing":
		t.rep.Events++
		t.missing[fmt.Sprint(e.Body["order_id"])]++
	case "statement_signed":
		t.rep.Events++
		t.signed[fmt.Sprint(e.Body["order_id"])]++
	default:
		t.rep.Events++
	}
}

// open is a physician who opens a link.
func (t *town) open(ctx context.Context, l *letter) error {
	a, err := t.d.page(ctx, "", "GET", "/sign/"+l.token, nil)
	if err != nil {
		return err
	}
	if a.code != 200 {
		return nil // signed in another way by now, or a newer link was sent
	}
	h := hashRe.FindStringSubmatch(a.body)
	g := regexp.MustCompile(`(?s)class="paperwords">(.*?)</p>`).FindStringSubmatch(a.body)
	if h == nil || g == nil || sum(html.UnescapeString(g[1])) != h[1] {
		return errors.New("the physician's page does not show the words that are signed")
	}
	i := strings.TrimSuffix(strings.TrimPrefix(l.email, "dr"), l.email[3:])
	n, _ := strconv.Atoi(i)
	var m *made
	for _, x := range t.orders { // the words tell which ride it is
		if x.needed && x.sig == nil && !x.said && !x.lost && strings.Contains(l.email, strings.ToLower(x.who.at.id)) && strings.Contains(html.UnescapeString(g[1]), "Patient: "+x.p.name) && regexp.MustCompile(`, (on|from) `+nice(x.days[0])).MatchString(g[1]) {
			m = x
		}
	}
	if m == nil {
		t.fault("a link for a ride nobody waits for: %.300s", g[1])
		return nil
	}
	today := t.now().Format(time.DateOnly)
	if l.refuse {
		a, err := t.d.page(ctx, "", "POST", "/sign/"+l.token, url.Values{"do": {"refuse"}, "why": {"The patient sits well in a chair"}})
		if err != nil {
			return err
		}
		if a.code != 200 && a.code != 410 {
			return fmt.Errorf("%s: a physician cannot say no: %d %s", m.id, a.code, a.says())
		}
		m.said = true
		t.rep.Said++
		return nil
	}
	a, err = t.d.page(ctx, "", "POST", "/sign/"+l.token, url.Values{"do": {"sign"}, "agree": {"yes"}, "typed": {doctors[n].name}, "hash": {h[1]}})
	if err != nil {
		return err
	}
	took := a.code == 200 || a.code == 410
	switch late := m.only && m.last() < today; {
	case took && late:
		t.fault("%s: signed after the last ride, though it had to be before", m.id)
	case !took && !late && !(m.only && m.last() == today):
		return fmt.Errorf("%s: the physician's signature is not taken: %d %s. %v on %s", m.id, a.code, a.says(), m, today)
	case !took:
		t.rep.Refused++
	}
	if took {
		m.sig = &signature{doctors[n].name, "MD", "link", today}
	}
	return nil
}

func nice(day string) string {
	x, _ := time.Parse(time.DateOnly, day)
	return x.Format("January 2, 2006")
}

// day is what people do around noon.
func (t *town) day(ctx context.Context, orders int) error {
	for _, h := range t.houses {
		for _, p := range h.staff {
			if err := t.signIn(ctx, p); err != nil {
				return err
			}
		}
	}
	for range orders {
		if err := t.newOrder(ctx); err != nil {
			return err
		}
	}
	for _, m := range t.orders {
		switch n := t.r.IntN(100); {
		case n < 18:
			if err := t.paper(ctx, m); err != nil {
				return err
			}
		case n == 99 && !m.called && !m.lost && m.last() > t.now().Format(time.DateOnly) && (m.series || m.days[0] > t.now().Format(time.DateOnly)):
			a, err := t.d.page(ctx, m.who.session, "POST", "/orders/"+m.id+"/cancel", url.Values{"why": {"The patient went to the hospital"}})
			if err != nil {
				return err
			}
			if a.code != 303 {
				return fmt.Errorf("%s cannot be cancelled: %s", m.id, a.says())
			}
			m.called = true
			t.rep.Cancelled++
		}
	}
	// Somebody from another facility tries to look.
	if n := len(t.orders); n > 0 {
		m := t.orders[t.r.IntN(n)]
		for _, h := range t.houses {
			if h != m.who.at {
				a, err := t.d.page(ctx, h.staff[0].session, "GET", "/orders/"+m.id, nil)
				if err != nil {
					return err
				}
				if t.rep.Refused++; a.code != 404 || strings.Contains(a.body, m.a.Why) {
					t.fault("%s can be seen by another facility", m.id)
				}
			}
		}
	}
	return nil
}

// Prove runs the real program in a made-up world, kills it at random, and compares at the end.
func Prove(ctx context.Context, p Plan, r Rough) (*Report, error) {
	if err := desk.Migrate(ctx, r.DSN); err != nil {
		return nil, err
	}
	var now time.Time
	s, err := desk.Open(ctx, r.DSN, func() time.Time { return now })
	if err != nil {
		return nil, err
	}
	defer s.DB.Close()
	if l, err := s.Agencies(ctx); err != nil || len(l) > 0 {
		return nil, errors.Join(err, errors.New("the database is not empty"))
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	addr := ln.Addr().String()
	ln.Close() //nolint:errcheck // only the number was wanted
	pub, sign, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	keys := filepath.Join(r.Dir, "keys")
	if err := os.WriteFile(keys, []byte("k1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		return nil, err
	}
	d := &driver{r: r, addr: addr, sign: sign}
	loc, _ := time.LoadLocation("America/Chicago")
	begin := time.Date(2026, 9, 28, 7, 0, 0, 0, loc) // the clocks change on November 1
	if err := d.clock(begin); err != nil {
		return nil, err
	}
	play := NewDispatch(func() time.Time { return *d.now.Load() })
	play.Drive, play.Dice = true, mrand.New(mrand.NewPCG(p.Seed, 5))
	at, stop, err := play.Listen()
	if err != nil {
		return nil, err
	}
	defer stop()
	d.env = []string{"DATABASE_URL=" + r.DSN, "LM_ACCESS_KEYS=" + keys, "LM_ORDERS_KEY=" + key, "LM_TEST=1", "DISPATCH_URL=" + at, "SITE_URL=http://" + addr, "LM_TRIAL="}
	if err := d.start(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	killer := make(chan struct{})
	defer func() {
		cancel()
		<-killer
		d.mu.Lock()
		d.over = true
		d.mu.Unlock()
		d.kill()
	}()
	go func() {
		defer close(killer)
		dice := mrand.New(mrand.NewPCG(p.Seed, 99))
		for r.KillEvery > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(dice.ExpFloat64() * float64(r.KillEvery))):
			}
			d.kill()
			d.kills.Add(1)
			if err := d.start(); err != nil {
				return
			}
		}
	}()
	var towns []*town
	for i := range p.Agencies {
		towns = append(towns, &town{d: d, id: fmt.Sprintf("AG%02d", i+1), play: play, r: mrand.New(mrand.NewPCG(p.Seed, uint64(i))), loc: loc, events: map[string]string{}, missing: map[string]int{}, signed: map[string]int{}})
	}
	each := func(f func(t *town) error) error {
		errs := make([]error, len(towns))
		var wg sync.WaitGroup
		for i, t := range towns {
			wg.Go(func() {
				if err := f(t); err != nil {
					errs[i] = fmt.Errorf("%s: %w", t.id, err)
				}
			})
		}
		wg.Wait()
		return errors.Join(errs...)
	}
	for i, t := range towns { // one after the other, so that settle has a quiet moment
		if err := t.setUp(ctx, i+1); err != nil {
			return nil, err
		}
	}
	play.Rough(6, 0)
	last := p.Days + 65 // everything rides, and the 21 days run out
	for day := range last {
		hours := []int{7, 12, 17, 22}
		if day >= p.Days+12 {
			hours = []int{12}
		}
		for _, h := range hours {
			at := time.Date(begin.Year(), begin.Month(), begin.Day()+day, h, 0, 0, 0, loc)
			if err := each(func(t *town) error { return t.loses(at) }); err != nil {
				return nil, err
			}
			for _, wait := range []time.Duration{0, time.Minute, 5 * time.Minute} { // so that what failed can be tried again
				if err := errors.Join(d.clock(at.Add(wait)), d.settle(ctx)); err != nil {
					return nil, err
				}
			}
			if err := mail(ctx, d, towns); err != nil {
				return nil, err
			}
			if err := each(func(t *town) error {
				for i := 0; i < len(t.links); i++ {
					if l := t.links[i]; !l.due.After(t.now()) {
						t.links = slices.Delete(t.links, i, i+1)
						i--
						if err := t.open(ctx, l); err != nil {
							return err
						}
					}
				}
				if h != 12 {
					return nil
				}
				n := p.Orders
				if day >= p.Days {
					n = 0
				}
				return t.day(ctx, n)
			}); err != nil {
				return nil, err
			}
		}
		if (day+1)%20 == 0 {
			r.Say("%s: day %d of %d, killed %d times", time.Now().Format("15:04:05"), day+1, last, d.kills.Load())
		}
	}
	play.Rough(0, 0)
	end := *d.now.Load()
	for i := range 3 {
		if err := errors.Join(d.clock(end.Add(time.Duration(i+1)*20*time.Minute)), d.settle(ctx), mail(ctx, d, towns)); err != nil {
			return nil, err
		}
	}
	now = *d.now.Load()
	lost, calls := play.Count()
	rep := &Report{Kills: int(d.kills.Load()), Retries: int(d.retries.Load()), LostAnswers: lost, Calls: calls}
	for _, t := range towns {
		if err := t.compare(ctx, s); err != nil {
			return nil, err
		}
		rep.add(&t.rep)
	}
	return rep, nil
}
