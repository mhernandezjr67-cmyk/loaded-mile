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
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"loadedmile/costs/calc"
	"loadedmile/costs/check"
	"loadedmile/costs/desk"
	"loadedmile/costs/pass"
)

// Rough is how the proof treats the program.
type Rough struct {
	Exe, DSN, Dir string
	KillEvery     time.Duration // on average; 0 never kills it
	Say           func(string, ...any)
}

// Report counts what happened.
type Report struct {
	Rides, Calls, Months                  int
	Messages, Repeats                     int
	Typed, Files, Questions, Taken, Again int
	Prices                                int
	Kills, Retries                        int
	Cost                                  int64
	Most                                  float64 // cents between a ride here and in exact fractions
	Faults                                []string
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
	kills, retries atomic.Int64
}

func (d *driver) clock(t time.Time) error {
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
	c := exec.Command(d.r.Exe, "serve", "-addr", d.addr, "-every", "100ms", "-clock-file", filepath.Join(d.r.Dir, "clock"))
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

// ask repeats a request until the program answers, across its deaths.
func (d *driver) ask(ctx context.Context, make func() *http.Request) (int, []byte, error) {
	for try := 0; try < 1500; try++ {
		if try > 0 {
			d.retries.Add(1)
			select {
			case <-ctx.Done():
				return 0, nil, ctx.Err()
			case <-time.After(60 * time.Millisecond):
			}
		}
		resp, err := client.Do(make().WithContext(ctx))
		if err != nil {
			continue
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close() //nolint:errcheck // read already
		if err != nil || resp.StatusCode == 503 {
			continue
		}
		return resp.StatusCode, b, nil
	}
	return 0, nil, errors.New("the program stopped answering")
}

func (d *driver) api(ctx context.Context, method, path string, in, out any) error {
	b, _ := json.Marshal(in)
	code, body, err := d.ask(ctx, func() *http.Request {
		q, _ := http.NewRequest(method, "http://"+d.addr+path, bytes.NewReader(b))
		q.Header.Set("Authorization", "Bearer "+key)
		return q
	})
	if err == nil && code != 200 {
		err = fmt.Errorf("%s %s: status %d: %.500s", method, path, code, body)
	}
	if err == nil && out != nil {
		err = json.Unmarshal(body, out)
	}
	return err
}

// person opens a page or sends a form with a pass signed the way the sign-in signs it.
func (d *driver) person(ctx context.Context, method, path, kind string, body []byte) (int, string, error) {
	code, b, err := d.ask(ctx, func() *http.Request {
		q, _ := http.NewRequest(method, "http://"+d.addr+path, bytes.NewReader(body))
		q.Header.Set("Content-Type", kind)
		q.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "costs", UserID: "u1", Name: "Morgan Sample", May: map[string][]string{"*": {"bills.look", "people.manage"}}, Method: method, Path: q.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", d.sign))
		return q
	})
	return code, string(b), err
}

func (d *driver) form(ctx context.Context, path string, f url.Values, fine ...string) error {
	code, body, err := d.person(ctx, "POST", path, "application/x-www-form-urlencoded", []byte(f.Encode()))
	if err != nil || code == 303 || slices.ContainsFunc(fine, func(s string) bool { return strings.Contains(body, s) }) {
		return err
	}
	return fmt.Errorf("%s %v: status %d: %s", path, f, code, regexp.MustCompile(`role="alert">[^<]*`).FindString(body))
}

// office is one agency with its people, while the program runs.
type office struct {
	d      *driver
	a      *Agency
	r      *mrand.Rand
	rep    Report
	faults []string
	prices func(agency string) string
}

func (o *office) fault(f string, a ...any) {
	o.faults = append(o.faults, o.a.A.ID+": "+fmt.Sprintf(f, a...))
}

func usd(c int64) string {
	if c < 0 {
		return "-" + usd(-c)
	}
	return fmt.Sprintf("%d.%02d", c/100, c%100)
}

// send hands over one kind of thing in parts, some of them twice, and old versions late.
func send[T any](ctx context.Context, o *office, what string, l []T, old func(T) T) error {
	path := "/v1/agencies/" + o.a.A.ID + "/" + what
	var parts [][]T
	for len(l) > 0 {
		n := min(len(l), 1+o.r.IntN(200))
		parts = append(parts, l[:n])
		if o.r.IntN(4) == 0 {
			parts = append(parts, l[:n])
			o.rep.Repeats++
		}
		if o.r.IntN(3) == 0 {
			var late []T
			for _, x := range l[:n] {
				late = append(late, old(x))
			}
			at := o.r.IntN(len(parts) + 1)
			parts = slices.Insert(parts, at, late)
			o.rep.Repeats++
		}
		l = l[n:]
	}
	for _, p := range parts {
		in := map[string]any{what: p}
		if what == "costs" {
			in["source"] = "ledger"
		}
		if err := o.d.api(ctx, "POST", path, in, nil); err != nil {
			return err
		}
		o.rep.Messages++
	}
	return nil
}

func (o *office) typed(ctx context.Context, m string, l desk.Line) error {
	f := url.Values{"once": {desk.Once()}, "kind": {l.Kind}, "amount": {usd(l.Cents)}, "months": {fmt.Sprint(l.Months)}, "note": {l.Note}, "share": {usd(int64(l.Share()))}}
	o.rep.Typed++
	return o.d.form(ctx, "/a/"+o.a.A.ID+"/m/"+m+"/costs", f)
}

func (o *office) file(ctx context.Context, m string, l []desk.Line) error {
	var text bytes.Buffer
	text.WriteString("Month,Kind,Amount,Months,Share,Note\r\n")
	for _, x := range l {
		fmt.Fprintf(&text, "%s,%s,\"%s\",%d,%s%%,\"%s\"\r\n", x.First, desk.Words(x.Kind)+"", desk.Dollars(x.Cents), x.Months, usd(int64(x.Share())), x.Note)
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	w.WriteField("once", desk.Once()) //nolint:errcheck // into memory
	p, _ := w.CreateFormFile("file", "costs.csv")
	p.Write(quoteKinds(text.Bytes(), l)) //nolint:errcheck // into memory
	w.Close()                            //nolint:errcheck // into memory
	code, body, err := o.d.person(ctx, "POST", "/a/"+o.a.A.ID+"/m/"+m+"/file", w.FormDataContentType(), b.Bytes())
	if err == nil && code != 303 {
		err = fmt.Errorf("the file: status %d: %s", code, regexp.MustCompile(`role="alert">[^<]*`).FindString(body))
	}
	o.rep.Files++
	return err
}

// quoteKinds puts names with a comma in quotes, as a spreadsheet does.
func quoteKinds(b []byte, l []desk.Line) []byte {
	s := string(b)
	for _, x := range l {
		if w := desk.Words(x.Kind); strings.Contains(w, ",") {
			s = strings.ReplaceAll(s, ","+w+",", ",\""+w+"\",")
		}
	}
	return []byte(s)
}

var (
	askRe  = regexp.MustCompile(`(?s)<input type="hidden" name="question" value="([^"]*)">`)
	seenRe = regexp.MustCompile(`name="seen" value="([0-9a-f]+)"`)
	costRe = regexp.MustCompile(`name="cost" value="([^"]*)"`)
)

// close goes through a month's page until it can be approved, the way a manager does.
func (o *office) close(ctx context.Context, m *Month, fix func(question string) (bool, error)) error {
	path := "/a/" + o.a.A.ID + "/m/" + m.Month
	for range 40 {
		code, body, err := o.d.person(ctx, "GET", path, "", nil)
		if err != nil || code != 200 {
			return fmt.Errorf("%s: status %d, %w", path, code, err)
		}
		if q := askRe.FindStringSubmatch(body); q != nil {
			o.rep.Questions++
			k := html.UnescapeString(q[1])
			done, err := fix(k)
			if err != nil {
				return err
			}
			if !done {
				if err := o.d.form(ctx, path+"/answer", url.Values{"question": {k}, "answer": {"We looked, and it is right"}}, "not there anymore"); err != nil {
					return err
				}
			}
			continue
		}
		s := seenRe.FindStringSubmatch(body)
		if s == nil {
			if strings.Contains(body, ">Approved<") {
				return nil
			}
			return fmt.Errorf("%s offers nothing to do", path)
		}
		return o.d.form(ctx, path+"/approve", url.Values{"seen": {s[1]}})
	}
	return fmt.Errorf("%s: questions without end", path)
}

// live is one month from its first call to its approval.
func (o *office) live(ctx context.Context, m *Month) error {
	if err := send(ctx, o, "duties", m.Duties, func(d desk.Duty) desk.Duty { d.Version, d.Minutes = 0, 1; return d }); err != nil {
		return err
	}
	open := slices.Clone(m.Trips) // first nothing is paid
	for i := range open {
		open[i].Paid, open[i].Open = 0, open[i].Charge
	}
	if err := send(ctx, o, "trips", open, func(t desk.Trip) desk.Trip { t.Version, t.Minutes, t.Pool = 0, 9999, "wrong"; return t }); err != nil {
		return err
	}
	paid := slices.Clone(m.Trips)
	for i := range paid {
		paid[i].Version = 2
	}
	return send(ctx, o, "trips", paid, func(t desk.Trip) desk.Trip { t.Version, t.Paid = 1, 77; return t })
}

func (o *office) end(ctx context.Context, m *Month) error {
	if err := send(ctx, o, "costs", m.Books, func(l desk.Line) desk.Line { l.Version, l.Cents = 0, 5; return l }); err != nil {
		return err
	}
	typed := slices.Clone(m.Typed)
	var later *desk.Line
	i := slices.IndexFunc(typed, func(l desk.Line) bool { return l.Kind == "medical_supplies" })
	slip := false
	switch {
	case m.Forgot:
		later = &m.Typed[i]
		typed = slices.Delete(typed, i, i+1)
	case m.Slip:
		typed[i].Cents *= 10
		slip = true
	}
	if o.r.IntN(3) == 0 {
		if err := o.file(ctx, m.Month, typed); err != nil {
			return err
		}
	} else {
		for _, l := range typed {
			if err := o.typed(ctx, m.Month, l); err != nil {
				return err
			}
		}
	}
	right := m.Typed[i]
	repair := func() error { // take the wrong one back and write the right one
		_, body, err := o.d.person(ctx, "GET", "/a/"+o.a.A.ID+"/m/"+m.Month, "", nil)
		if err != nil {
			return err
		}
		_, body, _ = strings.Cut(body, "<h2>Costs</h2>")
		at := strings.Index(body, desk.Dollars(right.Cents*10))
		if at < 0 {
			return errors.New("the wrong amount is not on the page")
		}
		id := costRe.FindStringSubmatch(body[at:])
		o.rep.Taken++
		undo := func(id string) error {
			return o.d.form(ctx, "/a/"+o.a.A.ID+"/m/"+m.Month+"/undo", url.Values{"cost": {html.UnescapeString(id)}, "why": {"A zero too many"}}, "taken back already")
		}
		if first := costRe.FindStringSubmatch(body); first[1] != id[1] && o.r.IntN(2) == 0 { // the wrong line first, and back again
			if err := undo(first[1]); err != nil {
				return err
			}
			if err := o.d.form(ctx, "/a/"+o.a.A.ID+"/m/"+m.Month+"/restore", url.Values{"cost": {html.UnescapeString(first[1])}}, "is not taken back"); err != nil {
				return err
			}
		}
		if err := undo(id[1]); err != nil {
			return err
		}
		return o.typed(ctx, m.Month, right)
	}
	err := o.close(ctx, m, func(q string) (bool, error) {
		switch {
		case q == "missing medical_supplies" && later != nil:
			l := *later
			later = nil
			return true, o.typed(ctx, m.Month, l)
		case q == "amount medical_supplies" && slip:
			slip = false
			return true, repair()
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if later != nil {
		o.fault("%s: nobody asked about the supplies that were forgotten", m.Month)
	}
	if slip { // in the first months nothing is usual yet, so the person finds it alone
		if err := repair(); err != nil {
			return err
		}
		if err := o.close(ctx, m, func(string) (bool, error) { return false, nil }); err != nil {
			return err
		}
	}
	if m.Late > 0 {
		var late []desk.Trip
		for i := range m.Trips[:min(m.Late, len(m.Trips))] {
			t := &m.Trips[i]
			t.Minutes += 7
			x := *t
			x.Version = 3
			late = append(late, x)
		}
		if err := o.d.api(ctx, "POST", "/v1/agencies/"+o.a.A.ID+"/trips", map[string]any{"trips": late}, nil); err != nil {
			return err
		}
		o.rep.Again++
		if _, body, err := o.d.person(ctx, "GET", "/a/"+o.a.A.ID+"/m/"+m.Month, "", nil); err != nil || !strings.Contains(body, "Changed since it was approved") {
			o.fault("%s: a trip's time changed, and the month still says approved (%v)", m.Month, err)
		}
		return o.close(ctx, m, func(string) (bool, error) { return false, nil })
	}
	return nil
}

// truth is a month as calc wants it, made from what the world knows.
func (a *Agency) truth(n int) *calc.Month {
	m := a.Months[n]
	out := &calc.Month{Duty: map[string]int64{}}
	for _, d := range m.Duties {
		out.Duty[d.Pool] += d.Minutes
	}
	for _, t := range m.Trips {
		out.Calls = append(out.Calls, calc.Call{ID: t.ID, Pool: t.Pool, Level: t.Level, Minutes: t.Minutes, Miles: t.Miles, Empty: t.Empty, Payer: t.Payer, Contract: t.Contract, Charge: t.Charge, Paid: t.Paid, Open: t.Open})
	}
	for k, x := range a.Months[:n+1] {
		for _, l := range slices.Concat(x.Books, x.Typed) {
			if l.Income() || k+l.Months <= n {
				continue
			}
			// This proof's own way to cut a cost into months: what is due by the end of this month, less what was before.
			whole := (l.Cents*int64(l.Share()) + 5000) / 10000
			if l.Cents < 0 {
				whole = l.Cents
			}
			each, rest := whole/int64(l.Months), whole%int64(l.Months)
			if int64(n-k) < rest {
				each++
			}
			out.Lines = append(out.Lines, calc.Line{Kind: l.Kind, Cents: each})
		}
	}
	return out
}

func (o *office) audit(ctx context.Context) error {
	got, cost := map[string]*[3]float64{}, map[string]int{}
	for n, m := range o.a.Months {
		var x struct {
			State string                `json:"state"`
			Cost  int64                 `json:"cost_cents"`
			Rides map[string]*calc.Cost `json:"rides"`
		}
		if err := o.d.api(ctx, "GET", "/v1/agencies/"+o.a.A.ID+"/months/"+m.Month+"?rides=1", nil, &x); err != nil {
			return err
		}
		t := o.a.truth(n)
		total, sum := int64(0), int64(0)
		for _, l := range t.Lines {
			total += l.Cents
		}
		exact, _ := check.Slow(t)
		rides := 0
		for _, c := range t.Calls {
			o.rep.Calls++
			if !c.Carried() {
				continue
			}
			rides++
			y := x.Rides[c.ID]
			if y == nil {
				o.fault("%s: ride %s is not there", m.Month, c.ID)
				continue
			}
			sum += y.All
			far := check.Far(check.All(exact[c.ID]), y.All)
			o.rep.Most = max(o.rep.Most, far)
			if far > 1 {
				o.fault("%s: ride %s costs %d, and should cost %s", m.Month, c.ID, y.All, check.All(exact[c.ID]).FloatString(3))
			}
			if c.Contract != "" {
				if got[c.Contract] == nil {
					got[c.Contract] = &[3]float64{}
				}
				full, _ := check.All(exact[c.ID]).Float64()
				only, _ := exact[c.ID][calc.Ride].Float64()
				g := got[c.Contract]
				g[0], g[1], g[2] = g[0]+float64(c.Paid), g[1]+only, g[2]+full
				cost[c.Contract]++
			}
		}
		if x.State != desk.Good || x.Cost != total || sum != total || len(x.Rides) != rides {
			o.fault("%s is %s: it cost %d and %d by ride, and should cost %d; %d rides of %d", m.Month, x.State, x.Cost, sum, total, len(x.Rides), rides)
		}
		o.rep.Rides += rides
		o.rep.Months++
		o.rep.Cost += total
	}
	// What the page says about contracts, held against the same sums in fractions, and against how they were made up.
	if len(o.a.Months) <= 12 {
		var y struct {
			Contracts []calc.Sum `json:"contracts"`
		}
		if err := o.d.api(ctx, "GET", "/v1/agencies/"+o.a.A.ID+"/year", nil, &y); err != nil {
			return err
		}
		if len(y.Contracts) != len(got) {
			o.fault("%d contracts, and should be %d", len(y.Contracts), len(got))
		}
		for _, c := range y.Contracts {
			g := got[c.Name]
			want := calc.Earns
			switch {
			case cost[c.Name] < calc.Few:
				want = calc.TooFew
			case g[0] < g[1]:
				want = calc.Loses
			case g[0] < g[2]:
				want = calc.Helps
			}
			i := slices.IndexFunc(contracts, func(x contract) bool { return x.name == c.Name })
			if c.Verdict != want || want != calc.TooFew && want != contracts[i].verdict {
				o.fault("%s is said to be %s, and is %s; it was made to be %s", c.Name, c.Verdict, want, contracts[i].verdict)
			}
		}
		// The other part has the newest prices.
		var p json.RawMessage
		if err := o.d.api(ctx, "GET", "/v1/agencies/"+o.a.A.ID+"/prices", nil, &p); err != nil {
			return err
		}
		for range 200 {
			if same(o.prices(o.a.A.ID), string(p)) {
				o.rep.Prices++
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		o.fault("the facilities part has %s, and should have %s", o.prices(o.a.A.ID), p)
	}
	return nil
}

// same says whether two texts are the same JSON.
func same(a, b string) bool {
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return false
	}
	p, _ := json.Marshal(x)
	q, _ := json.Marshal(y)
	return bytes.Equal(p, q)
}

// Prove plays the world against the real program and says everything that is wrong.
func Prove(ctx context.Context, p Plan, r Rough) (*Report, error) {
	for _, n := range []string{"program.log", "clock"} {
		os.Remove(filepath.Join(r.Dir, n)) //nolint:errcheck // it may not be there
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	addr := l.Addr().String()
	l.Close() //nolint:errcheck // only its number was needed
	pub, sign, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(r.Dir, "keys.txt"), []byte("k1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		return nil, err
	}
	// The facilities part of this world refuses every third time.
	var mu sync.Mutex
	prices, n := map[string]string{}, 0
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		mu.Lock()
		defer mu.Unlock()
		if n++; n%3 == 0 || q.Header.Get("Authorization") != "Bearer "+key {
			http.Error(w, "busy", 503)
			return
		}
		prices[strings.Split(q.URL.Path, "/")[3]] = string(b)
	}))
	defer other.Close()
	d := &driver{r: r, addr: addr, sign: sign, env: []string{"DATABASE_URL=" + r.DSN, "LM_TEST=1", "LM_ACCESS_KEYS=" + filepath.Join(r.Dir, "keys.txt"), "LM_COSTS_KEY=" + key, "FACILITIES_URL=" + other.URL, "LM_FACILITIES_KEY=" + key}}
	world := New(p)
	end := func(m string) time.Time { // the 5th of the month after, when people do this
		t, _ := time.Parse("2006-01", desk.Months(m, 1))
		return t.AddDate(0, 0, 4).Add(16 * time.Hour)
	}
	if err := d.clock(end(desk.Months(p.First, -1))); err != nil {
		return nil, err
	}
	if err := d.start(); err != nil {
		return nil, err
	}
	halt, killer := make(chan struct{}), sync.WaitGroup{}
	stop := sync.OnceFunc(func() {
		close(halt)
		killer.Wait()
		d.mu.Lock()
		d.over = true
		d.mu.Unlock()
	})
	defer d.kill()
	defer stop()
	if r.KillEvery > 0 {
		killer.Go(func() {
			dice := mrand.New(mrand.NewPCG(p.Seed, 99))
			for {
				select {
				case <-halt:
					return
				case <-time.After(r.KillEvery/2 + time.Duration(dice.Int64N(int64(r.KillEvery)))):
				}
				d.kill()
				d.kills.Add(1)
				if err := d.start(); err != nil {
					r.Say("start: %v", err)
				}
			}
		})
	}
	var offices []*office
	for i, a := range world {
		offices = append(offices, &office{d: d, a: a, r: mrand.New(mrand.NewPCG(p.Seed+7, uint64(i))), prices: func(id string) string { mu.Lock(); defer mu.Unlock(); return prices[id] }})
		if err := d.api(ctx, "PUT", "/v1/agencies/"+a.A.ID, a.A, nil); err != nil {
			return nil, err
		}
	}
	all := func(f func(*office) error) error {
		errs := make([]error, len(offices))
		var w sync.WaitGroup
		for i, o := range offices {
			w.Go(func() { errs[i] = f(o) })
		}
		w.Wait()
		return errors.Join(errs...)
	}
	for n := range p.Months {
		m := desk.Months(p.First, n)
		if err := all(func(o *office) error { return o.live(ctx, o.a.Months[n]) }); err != nil {
			return nil, fmt.Errorf("%s: %w", m, err)
		}
		if err := d.clock(end(m)); err != nil {
			return nil, err
		}
		if err := all(func(o *office) error { return o.end(ctx, o.a.Months[n]) }); err != nil {
			return nil, fmt.Errorf("the end of %s: %w", m, err)
		}
		r.Say("%s is closed, %d deaths so far", m, d.kills.Load())
	}
	// The prices wait longer after each refusal, so time goes on.
	last := end(desk.Months(p.First, p.Months-1))
	for i := range 12 {
		if err := d.clock(last.Add(time.Duration(i+1) * 2 * time.Hour)); err != nil {
			return nil, err
		}
		time.Sleep(300 * time.Millisecond)
	}
	stop()
	d.mu.Lock()
	d.over = false
	d.mu.Unlock()
	rep := &Report{}
	if err := all(func(o *office) error { return o.audit(ctx) }); err != nil {
		return nil, err
	}
	for _, o := range offices {
		x := o.rep
		rep.Rides, rep.Calls, rep.Months, rep.Messages, rep.Repeats = rep.Rides+x.Rides, rep.Calls+x.Calls, rep.Months+x.Months, rep.Messages+x.Messages, rep.Repeats+x.Repeats
		rep.Typed, rep.Files, rep.Questions, rep.Taken, rep.Again, rep.Prices = rep.Typed+x.Typed, rep.Files+x.Files, rep.Questions+x.Questions, rep.Taken+x.Taken, rep.Again+x.Again, rep.Prices+x.Prices
		rep.Cost, rep.Most = rep.Cost+x.Cost, max(rep.Most, x.Most)
		rep.Faults = append(rep.Faults, o.faults...)
	}
	rep.Kills, rep.Retries = int(d.kills.Load()), int(d.retries.Load())
	return rep, nil
}

// Demo writes a small world into a database to look at. The last months wait for a person.
func Demo(ctx context.Context, s *desk.Service, p Plan, say func(string, ...any)) error {
	w := &desk.Who{ID: "demo", Name: "Morgan Sample", Agencies: []string{"*"}}
	for i, a := range New(p) {
		if err := s.PutAgency(ctx, a.A); err != nil {
			return err
		}
		for n, m := range a.Months {
			if n >= len(a.Months)-2 { // money still comes in
				for j := range m.Trips {
					if j%3 == 0 {
						m.Trips[j].Paid, m.Trips[j].Open = 0, m.Trips[j].Charge
					}
				}
			}
			for t := range slices.Chunk(m.Trips, 500) {
				if _, err := s.TakeTrips(ctx, a.A.ID, t); err != nil {
					return err
				}
			}
			if _, err := s.TakeDuties(ctx, a.A.ID, m.Duties); err != nil {
				return err
			}
			if n == len(a.Months)-1 { // the newest one is not done: the fuel is missing
				m.Books = slices.DeleteFunc(m.Books, func(l desk.Line) bool { return l.Kind == "fuel" })
			}
			if _, err := s.TakeLines(ctx, a.A.ID, "ledger", m.Books); err != nil {
				return err
			}
			if err := s.AddLines(ctx, w, a.A.ID, "typed", "", m.Typed); err != nil {
				return err
			}
			if n >= len(a.Months)-1-i%2 {
				continue
			}
			x, _, err := s.Of(ctx, w, a.A.ID, m.Month)
			if err != nil {
				return err
			}
			for _, q := range x.Questions {
				if err := s.Answer(ctx, w, a.A.ID, m.Month, q.Key, "We looked, and it is right"); err != nil {
					return err
				}
			}
			if err := s.Approve(ctx, w, a.A.ID, m.Month, x.Hash()); err != nil {
				return err
			}
		}
		say("%s has %d months", a.A.Name, len(a.Months))
	}
	return nil
}
