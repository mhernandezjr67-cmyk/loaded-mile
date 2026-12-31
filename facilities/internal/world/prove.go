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
	"io"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/facilities/internal/desk"
	"loadedmile/facilities/internal/pass"
)

// Rough is how the proof treats the program.
type Rough struct {
	Exe, DSN, Dir string
	KillEvery     time.Duration // on average; 0 never kills it
	Say           func(string, ...any)
}

// Report is what the proof found.
type Report struct {
	Messages, Repeats, Answers, Kills, Retries           int
	Trips, ByFacility, Invoices, Payments, Returned      int
	Disputes, Stood, TakenBack, Credits                  int
	Billed, Paid, Credited, Interest, StillOpen, ToMatch int64
	Kinds                                                map[string]int
	Faults                                               []string
}

type driver struct {
	r       Rough
	addr    string
	keys    map[string]string
	sign    ed25519.PrivateKey
	clock   atomic.Int64
	mu      sync.Mutex
	proc    *exec.Cmd
	stop    bool
	kills   atomic.Int64
	retries atomic.Int64
}

func (d *driver) now() time.Time { return time.Unix(0, d.clock.Load()) }

func (d *driver) setClock(day string, hour int) error {
	loc, _ := time.LoadLocation("America/Chicago")
	t, _ := time.ParseInLocation(time.DateOnly, day, loc)
	t = time.Date(t.Year(), t.Month(), t.Day(), hour, 0, 0, 0, loc) // the hour on the wall, also on the days the clocks change
	if t.Before(d.now()) {
		return nil
	}
	d.clock.Store(t.UnixNano())
	tmp := filepath.Join(d.r.Dir, "clock.new")
	if err := os.WriteFile(tmp, []byte(t.UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(d.r.Dir, "clock"))
}

func (d *driver) start() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stop {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(d.r.Dir, "program.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck // the child has its own copy
	c := exec.Command(d.r.Exe, "serve", "-addr", d.addr, "-every", "100ms", "-clock-file", filepath.Join(d.r.Dir, "clock"))
	c.Env = append(os.Environ(), "DATABASE_URL="+d.r.DSN, "LM_TEST=1", "LM_ACCESS_KEYS="+filepath.Join(d.r.Dir, "keys.txt"))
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

var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// ask repeats a request until the program answers, across its deaths.
func (d *driver) ask(ctx context.Context, make func() *http.Request) (int, []byte, error) {
	for try := 0; ; try++ {
		if try > 0 {
			d.retries.Add(1)
			select {
			case <-ctx.Done():
				return 0, nil, ctx.Err()
			case <-time.After(60 * time.Millisecond):
			}
		}
		if try > 1500 {
			return 0, nil, errors.New("the program stopped answering")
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
}

func (d *driver) deliver(ctx context.Context, f desk.Feed) error {
	b, _ := json.Marshal(f)
	code, out, err := d.ask(ctx, func() *http.Request {
		r, _ := http.NewRequest("POST", "http://"+d.addr+"/v1/feed", bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer "+d.keys[f.AgencyID])
		return r
	})
	if err == nil && code != 200 {
		err = fmt.Errorf("message %s: status %d: %s", f.MessageID, code, out)
	}
	return err
}

// post sends a form as a person, with a pass signed the way the sign-in signs it.
// fine lists answers that mean an earlier try, before a crash, did the work.
func (d *driver) post(ctx context.Context, who, path string, form url.Values, fine ...string) error {
	code, body, err := d.ask(ctx, func() *http.Request {
		r, _ := http.NewRequest("POST", "http://"+d.addr+path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "facilities", UserID: who, Name: "Person " + who, May: map[string][]string{"*": {"bills.look", "bills.work", "people.manage"}},
			Method: "POST", Path: r.URL.EscapedPath(), Expires: time.Now().Add(pass.Life).Unix()}, "k1", d.sign))
		return r
	})
	if err != nil || code == 303 {
		return err
	}
	for _, f := range fine {
		if bytes.Contains(body, []byte(f)) {
			return nil
		}
	}
	return fmt.Errorf("%s %v: status %d: %.1200s", path, form, code, body)
}

func (d *driver) propose(ctx context.Context, agency, facility, starts string, t desk.Terms) error {
	usd := func(c int64) string { return fmt.Sprintf("%d.%02d", c/100, c%100) }
	f := url.Values{"facility": {facility}, "starts": {starts}, "due_days": {fmt.Sprint(t.DueDays)}, "interest": {usd(int64(t.InterestBps))}, "mile": {usd(t.MileCents)}, "cost_mile": {usd(t.CostMileCents)}}
	if facility != "" {
		f.Del("cost_mile")
	}
	for k, v := range t.LevelCents {
		f.Set("price_"+k, usd(v))
	}
	for k, v := range t.CostCents {
		f.Set("cost_"+k, usd(v))
	}
	return d.post(ctx, "u1", "/a/"+agency+"/contracts", f)
}

// line is this proof's own account of one line on a facility's bill.
type line struct {
	x        *Truth
	charge   string
	invoice  string
	cents    int64
	paid     []desk.DayCents
	released bool
	argued   bool // in dispute right now
}

func (l *line) open() int64 {
	if l.released {
		return 0
	}
	n := l.cents
	for _, p := range l.paid {
		n -= p.Cents
	}
	return n
}

type bill struct {
	agency, facility, cut, id string
	number                    int64
	sent                      string
	lines                     []*line
}

// Prove plays a world against the real program, killing it as it goes, and then
// holds every row against the world's own answers and this proof's own sums.
func Prove(ctx context.Context, w *World, r Rough) (*Report, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for range 2 {
		if err := desk.Migrate(ctx, r.DSN); err != nil {
			return nil, err
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	d := &driver{r: r, addr: l.Addr().String(), keys: map[string]string{}}
	l.Close() //nolint:errcheck // only its number was needed
	pub, sign, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	d.sign = sign
	if err := os.WriteFile(filepath.Join(r.Dir, "keys.txt"), []byte("k1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		return nil, err
	}
	if err := d.setClock(w.First, 1); err != nil {
		return nil, err
	}
	s, err := desk.Open(ctx, r.DSN, d.now)
	if err != nil {
		return nil, err
	}
	defer s.DB.Close()
	for y := 2025; y < 2030; y++ {
		if err := s.SetPrime(ctx, y, 700+25*(y-2025), "Made up for the proof"); err != nil {
			return nil, err
		}
	}
	for _, a := range w.Agencies {
		if err := s.AddAgency(ctx, a); err != nil {
			return nil, err
		}
		if d.keys[a.ID], err = s.AddKey(ctx, a.ID, "proof"); err != nil {
			return nil, err
		}
	}
	src, err := pgx.Connect(ctx, r.DSN)
	if err != nil {
		return nil, err
	}
	defer src.Close(context.Background()) //nolint:errcheck // only read
	// Read as the program does, one agency at a time. A superuser would skip the row rules and see everything.
	if _, err := src.Exec(ctx, "SET ROLE facilities_app; SET search_path = facilities"); err != nil {
		return nil, err
	}
	if err := d.start(); err != nil {
		return nil, err
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	defer func() { d.mu.Lock(); d.stop = true; d.mu.Unlock(); d.kill(); cancel() }()
	if r.KillEvery > 0 {
		wg.Go(func() {
			for ctx.Err() == nil {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Duration(float64(r.KillEvery) * (0.3 + 1.4*mrand.Float64()))):
				}
				d.kill()
				d.kills.Add(1)
				if err := d.start(); err != nil {
					r.Say("start: %v", err)
				}
			}
		})
	}
	rep := &Report{Kinds: map[string]int{}}
	told := map[string][]func() error{}
	for _, x := range w.Truths {
		for _, t := range x.Told {
			f := url.Values{}
			for k, v := range t.Form {
				f.Set(k, v)
			}
			told[t.Day] = append(told[t.Day], func() error {
				return d.post(ctx, "u3", "/a/"+x.Agency+"/trips/"+x.Trip, f, "The rules already answer this one") // the only answer that cannot be given twice
			})
			rep.Answers++
		}
	}
	bills := []*bill{}
	random := mrand.New(mrand.NewPCG(w.Plan.Seed, 99))
	todo := map[string][]func(day string) error{} // what people do on later days
	begun := time.Now()
	at := 0
	for day := w.First; day <= w.LastDay; day = add(day, 1) {
		if err := d.setClock(day, 2); err != nil {
			return rep, err
		}
		by := map[string][]Delivery{}
		for ; at < len(w.Deliveries) && w.Deliveries[at].Day <= day; at++ {
			x := w.Deliveries[at]
			by[x.Feed.AgencyID] = append(by[x.Feed.AgencyID], x)
			rep.Messages++
			if x.Repeat {
				rep.Repeats++
			}
		}
		errs := make(chan error, 4096)
		var g sync.WaitGroup
		for _, l := range by { // agencies all at once, and some messages twice at the same moment
			g.Go(func() {
				for i, x := range l {
					if i%4 == 0 {
						g.Go(func() { errs <- d.deliver(ctx, x.Feed) })
					}
					if err := d.deliver(ctx, x.Feed); err != nil {
						errs <- err
						return
					}
				}
			})
		}
		g.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				return rep, err
			}
		}
		if day == w.First { // one person writes the prices, another approves them
			if err := d.prices(ctx, w, src); err != nil {
				return rep, err
			}
		}
		if day[8:] == "01" && day != w.First {
			cut := add(day, -1)
			if err := d.setClock(day, 6); err != nil {
				return rep, err
			}
			if err := wait(ctx, src, "SELECT count(*) FROM agencies WHERE billed_through < $1", cut); err != nil {
				return rep, err
			}
		}
		if err := d.setClock(day, 10); err != nil {
			return rep, err
		}
		if day[8:] == "01" && day != w.First {
			more, err := d.send(ctx, w, src, day)
			if err != nil {
				return rep, err
			}
			bills = append(bills, more...)
			d.later(ctx, more, todo, random, src, rep)
			r.Say("%s billed. %d messages, %d kills, %s", day[:7], rep.Messages, d.kills.Load(), time.Since(begun).Round(time.Second))
		}
		for _, f := range told[day] {
			if err := f(); err != nil {
				return rep, err
			}
		}
		for _, f := range todo[day] {
			if err := f(day); err != nil {
				return rep, err
			}
		}
		delete(todo, day)
	}
	// Interest on everything late, put on a bill by a person.
	day := w.LastDay
	want := map[string]int64{}
	for _, b := range bills {
		n := naive(w, b, day)
		if n == 0 {
			continue
		}
		want[b.agency+" "+b.id] = n
		if err := d.post(ctx, "u1", "/a/"+b.agency+"/invoices/"+b.id, url.Values{"do": {"interest"}}, "There is no new interest"); err != nil {
			return rep, err
		}
	}
	d.mu.Lock()
	d.stop = true
	d.mu.Unlock()
	d.kill()
	rep.Kills, rep.Retries = int(d.kills.Load()), int(d.retries.Load())
	return rep, w.audit(ctx, src, rep, bills, want)
}

func wait(ctx context.Context, src *pgx.Conn, sql string, a ...any) error {
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(30 * time.Millisecond) {
		var n int
		if err := src.QueryRow(ctx, sql, a...).Scan(&n); err != nil || n == 0 {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the program did not finish: %s", sql)
		}
	}
}

func as(ctx context.Context, c *pgx.Conn, agency string) error {
	_, err := c.Exec(ctx, "SELECT set_config('facilities.agency_id',$1,false)", agency)
	return err
}

func (d *driver) prices(ctx context.Context, w *World, src *pgx.Conn) error {
	approve := func(agency string) error {
		rows, err := src.Query(ctx, "SELECT contract_id, facility_id, starts_on::text, approved_at IS NOT NULL FROM contracts WHERE dropped_at IS NULL ORDER BY facility_id, approved_at NULLS LAST, made_at")
		if err != nil {
			return err
		}
		type row struct {
			ID, F, S string
			Done     bool
		}
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, c := range l {
			do := "approve"
			if seen[c.F+c.S] { // a crash made the writer send it twice
				do = "drop"
			}
			seen[c.F+c.S] = true
			if !c.Done {
				if err := d.post(ctx, "u2", "/a/"+agency+"/contracts/"+c.ID, url.Values{"do": {do}}, "already approved", "nothing here"); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, a := range w.Agencies {
		if err := as(ctx, src, a.ID); err != nil {
			return err
		}
		if err := d.propose(ctx, a.ID, "", w.First, w.Lists[a.ID]); err != nil {
			return err
		}
		if err := approve(a.ID); err != nil {
			return err
		}
		for _, f := range w.Facilities[a.ID] {
			if t, ok := w.Contracts[a.ID][f.FacilityID]; ok {
				if err := d.propose(ctx, a.ID, f.FacilityID, w.First, t); err != nil {
					return err
				}
			}
		}
		if err := approve(a.ID); err != nil {
			return err
		}
	}
	return nil
}

// send looks at the drafts, sends each, and notes what the world says must be on it.
func (d *driver) send(ctx context.Context, w *World, src *pgx.Conn, day string) (out []*bill, err error) {
	for _, a := range w.Agencies {
		if err := as(ctx, src, a.ID); err != nil {
			return nil, err
		}
		rows, err := src.Query(ctx, "SELECT invoice_id, facility_id, through::text FROM invoices WHERE number IS NULL ORDER BY invoice_id")
		if err != nil {
			return nil, err
		}
		type row struct{ ID, F, T string }
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
		if err != nil {
			return nil, err
		}
		for _, r := range l {
			if err := d.post(ctx, "u3", "/a/"+a.ID+"/invoices/"+r.ID, url.Values{"do": {"send"}}, "already gone out"); err != nil {
				return nil, err
			}
			b := &bill{agency: a.ID, facility: r.F, cut: r.T, id: r.ID, sent: day}
			if err := src.QueryRow(ctx, "SELECT number FROM invoices WHERE invoice_id=$1", r.ID).Scan(&b.number); err != nil {
				return nil, err
			}
			ids := map[string]string{}
			rows, err := src.Query(ctx, "SELECT trip_id, charge_id FROM charges WHERE invoice_id=$1 AND kind='trip'", r.ID)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var t, c string
				if err := rows.Scan(&t, &c); err != nil {
					return nil, err
				}
				ids[t] = c
			}
			if rows.Err() != nil {
				return nil, rows.Err()
			}
			for _, x := range w.Truths {
				if x.Agency == a.ID && x.Facility == r.F && x.Stuck == "" && x.Cut() == r.T {
					b.lines = append(b.lines, &line{x: x, charge: ids[x.Trip], invoice: r.ID, cents: x.Cents})
				}
			}
			slices.SortFunc(b.lines, func(x, y *line) int { return strings.Compare(x.x.Day+x.x.Trip, y.x.Day+y.x.Trip) })
			out = append(out, b)
		}
	}
	return out, nil
}

// later plans what the facility and our people do with each bill: disputes, credits, checks that bounce, part payments.
func (d *driver) later(ctx context.Context, bills []*bill, todo map[string][]func(string) error, r *mrand.Rand, src *pgx.Conn, rep *Report) {
	plan := func(day string, f func(string) error) { todo[day] = append(todo[day], f) }
	for _, b := range bills {
		base := "/a/" + b.agency
		usd := func(c int64) string { return fmt.Sprintf("%d.%02d", c/100, c%100) }
		pay := func(day, ref string, lines []*line, cents int64, count bool) error {
			f := url.Values{"amount": {usd(cents)}, "date": {day}, "reference": {ref}}
			for _, l := range lines {
				f.Add("charge", l.charge)
			}
			if count {
				rep.Payments++
				rep.Paid += cents
			}
			return d.post(ctx, "u3", base+"/facilities/"+b.facility+"/payments", f, "already written down")
		}
		var good, argued []*line
		for _, l := range b.lines {
			if l.charge != "" && r.IntN(8) == 0 {
				argued = append(argued, l)
			} else {
				good = append(good, l)
			}
		}
		for i, l := range argued {
			rep.Disputes++
			opened := add(b.sent, 3+r.IntN(10))
			plan(opened, func(day string) error {
				l.argued = true
				return d.post(ctx, "u3", base+"/charges/"+l.charge, url.Values{"do": {"dispute"}, "invoice": {b.id}, "reason": {"stay_not_covered"}, "says": {"Not ours, made up"}, "date": {day}}, "already in dispute")
			})
			if i%2 == 0 {
				rep.Stood++
				plan(add(opened, 5+r.IntN(20)), func(string) error {
					l.argued = false
					return d.post(ctx, "u3", base+"/charges/"+l.charge, url.Values{"do": {"stand"}, "invoice": {b.id}, "why": {"The coverage check shows it"}}, "not in dispute")
				})
				continue
			}
			rep.TakenBack++
			plan(add(opened, 5+r.IntN(20)), func(string) error {
				if err := d.post(ctx, "u3", base+"/charges/"+l.charge, url.Values{"do": {"release"}, "invoice": {b.id}, "why": {"They were right, made up"}}, "already waits for approval"); err != nil {
					return err
				}
				if err := as(ctx, src, b.agency); err != nil {
					return err
				}
				var id string
				if err := src.QueryRow(ctx, "SELECT credit_id FROM credits WHERE charge_id=$1 AND dropped_at IS NULL", l.charge).Scan(&id); err != nil {
					return err
				}
				l.released, l.argued = true, false
				return d.post(ctx, "u2", base+"/credits/"+id, url.Values{"do": {"approve"}}, "already approved")
			})
		}
		if len(good) == 0 {
			continue
		}
		var sum int64
		for _, l := range good {
			sum += l.cents
		}
		when := add(b.sent, 14+r.IntN(60))
		ref := fmt.Sprintf("CHK-%d", b.number)
		put := func(day string, cents int64) { // oldest trip first, as the page promises for ticked lines
			for _, l := range good {
				n := min(cents, l.open())
				if n > 0 {
					l.paid = append(l.paid, desk.DayCents{Day: day, Cents: n})
					cents -= n
				}
			}
		}
		switch r.IntN(6) {
		case 0, 1, 2: // paid in full
			plan(when, func(day string) error { put(day, sum); return pay(day, ref, good, sum, true) })
		case 3: // in two parts
			half := sum / 3
			plan(when, func(day string) error { put(day, half); return pay(day, ref+"-A", good, half, true) })
			plan(add(when, 11), func(day string) error { put(day, sum-half); return pay(day, ref+"-B", good, sum-half, true) })
		case 4: // the check comes back, and a new one arrives
			plan(when, func(day string) error { put(day, sum); return pay(day, ref+"-A", good, sum, false) })
			plan(add(when, 6), func(string) error {
				if err := as(ctx, src, b.agency); err != nil {
					return err
				}
				var id string
				if err := src.QueryRow(ctx, "SELECT payment_id FROM payments WHERE facility_id=$1 AND reference=$2 AND undoes=''", b.facility, ref+"-A").Scan(&id); err != nil {
					return err
				}
				rep.Returned++
				for _, l := range good {
					l.paid = nil // the money never came
				}
				return d.post(ctx, "u3", base+"/payments/"+id, url.Values{"do": {"return"}, "facility": {b.facility}, "why": {"No funds, made up"}}, "already returned")
			})
			plan(add(when, 20), func(day string) error { put(day, sum); return pay(day, ref+"-B", good, sum, true) })
		default: // never paid
		}
	}
}

// naive counts interest one day at a time, in whole units of cents, days and rate.
func naive(w *World, b *bill, today string) (total int64) {
	var rate int64
	var from string
	t, contract := w.Contracts[b.agency][b.facility]
	public, monthly := false, false
	for _, f := range w.Facilities[b.agency] {
		if f.FacilityID == b.facility {
			public, monthly = f.PublicEntity, f.MonthlyBoard
		}
	}
	switch {
	case public:
		from = add(b.sent, 5+30+1)
		if monthly {
			from = add(from, 15)
		}
		year := 0
		fmt.Sscan(from[:4], &year)
		if from[5:7] >= "09" {
			year++
		}
		rate = int64(700+25*(year-2025)) + 100
	case contract && t.InterestBps > 0:
		from, rate = add(b.sent, t.DueDays+1), int64(t.InterestBps)
	default:
		return 0
	}
	for _, l := range b.lines {
		if l.released || l.argued {
			continue
		}
		var units int64
		for day := from; day <= today; day = add(day, 1) {
			left := l.cents
			for _, p := range l.paid {
				if p.Day <= day {
					left -= p.Cents
				}
			}
			units += left * rate
		}
		cents := units / 3650000
		if units%3650000*2 >= 3650000 {
			cents++
		}
		total += cents
	}
	return total
}

// audit reads the tables with plain SQL.
func (w *World) audit(ctx context.Context, c *pgx.Conn, rep *Report, bills []*bill, interest map[string]int64) error {
	bad := func(f string, a ...any) {
		if len(rep.Faults) < 60 {
			rep.Faults = append(rep.Faults, fmt.Sprintf(f, a...))
		}
	}
	mine := map[string]*line{}
	for _, b := range bills {
		for _, l := range b.lines {
			mine[b.agency+" "+l.x.Trip] = l
		}
	}
	for _, a := range w.Agencies {
		if err := as(ctx, c, a.ID); err != nil {
			return err
		}
		type tripRow struct{ ID, State, Facility string }
		rows, err := c.Query(ctx, "SELECT trip_id, state, facility_id FROM trips")
		if err != nil {
			return err
		}
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[tripRow])
		if err != nil {
			return err
		}
		got := map[string]tripRow{}
		for _, r := range l {
			got[r.ID] = r
		}
		n := 0
		for _, x := range w.Truths {
			if x.Agency != a.ID {
				continue
			}
			n++
			rep.Trips++
			rep.Kinds[x.Kind]++
			g, ok := got[x.Trip]
			lin := mine[a.ID+" "+x.Trip]
			want := "insurer"
			switch {
			case add(x.Day, 2) > w.LastDay && !ok, x.Ready >= w.LastDay: // still on its way when the world ended
				continue
			case x.Stuck != "":
				want = x.Stuck
			case x.Facility != "" && lin != nil && lin.released:
			case x.Facility != "" && lin != nil:
				want = "billed"
			case x.Facility != "":
				want = "ready"
			}
			if x.Facility != "" && x.Stuck == "" {
				rep.ByFacility++
			}
			if g.State != want || want != "insurer" && want != "question" && g.Facility != x.Facility {
				bad("%s, %s: it is %q at %q, should be %q at %q", x.Trip, x.Kind, g.State, g.Facility, want, x.Facility)
			}
		}
		if len(l) > n {
			bad("%s has %d trips, and %d were made up", a.ID, len(l), n)
		}
		// Every line on every bill that went out.
		type chargeRow struct {
			Trip, Invoice, Facility string
			Cents, Credited, Paid   int64
		}
		rows, err = c.Query(ctx, `SELECT c.trip_id, c.invoice_id, c.facility_id, c.cents, (SELECT coalesce(sum(cents),0) FROM credits k WHERE k.agency_id=c.agency_id AND k.charge_id=c.charge_id AND k.number IS NOT NULL)::bigint,
			(SELECT coalesce(sum(cents),0) FROM applied p WHERE p.agency_id=c.agency_id AND p.charge_id=c.charge_id)::bigint
			FROM charges c JOIN invoices i USING (agency_id, invoice_id) WHERE i.number IS NOT NULL AND c.kind='trip'`)
		if err != nil {
			return err
		}
		cs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[chargeRow])
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, r := range cs {
			l := mine[a.ID+" "+r.Trip]
			if l == nil || seen[r.Trip] {
				bad("%s was billed %s for %s, and should not have been", r.Facility, desk.Dollars(r.Cents), r.Trip)
				continue
			}
			seen[r.Trip] = true
			rep.Billed += r.Cents
			rep.Credited += r.Credited
			rep.StillOpen += r.Cents - r.Credited - r.Paid
			if r.Cents != l.cents || r.Invoice != l.invoice || r.Facility != l.x.Facility {
				bad("%s (%s) is %s on %s, should be %s on %s", r.Trip, l.x.Kind, desk.Dollars(r.Cents), r.Invoice, desk.Dollars(l.cents), l.invoice)
			}
			if r.Cents-r.Credited-r.Paid != l.open() || l.released != (r.Credited == r.Cents) {
				bad("%s has %s open, should be %s", r.Trip, desk.Dollars(r.Cents-r.Credited-r.Paid), desk.Dollars(l.open()))
			}
		}
		for _, b := range bills {
			if b.agency != a.ID {
				continue
			}
			rep.Invoices++
			for _, l := range b.lines {
				if !seen[l.x.Trip] {
					bad("%s (%s) is missing from %s", l.x.Trip, l.x.Kind, b.id)
				}
			}
			var booked int64
			if err := c.QueryRow(ctx, "SELECT coalesce(sum(b.cents),0)::bigint FROM interest_booked b JOIN charges c USING (agency_id, charge_id) WHERE c.invoice_id=$1", b.id).Scan(&booked); err != nil {
				return err
			}
			if booked != interest[a.ID+" "+b.id] {
				bad("%s %s: interest is %s, should be %s", a.ID, b.id, desk.Dollars(booked), desk.Dollars(interest[a.ID+" "+b.id]))
			}
			rep.Interest += booked
		}
		var numbers []int64
		rows, err = c.Query(ctx, "SELECT number FROM invoices WHERE number IS NOT NULL UNION ALL SELECT number FROM credits WHERE number IS NOT NULL ORDER BY 1")
		if err != nil {
			return err
		}
		if numbers, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
			return err
		}
		for i, n := range numbers {
			if n != int64(1001+i) {
				bad("%s: the numbers of invoices and credits have a gap or a double at %d", a.ID, n)
				break
			}
		}
		var credits int
		var money, applied, odd int64
		if err := c.QueryRow(ctx, `SELECT (SELECT count(*) FROM credits WHERE number IS NOT NULL), (SELECT coalesce(sum(cents),0) FROM payments)::bigint, (SELECT coalesce(sum(cents),0) FROM applied)::bigint,
			(SELECT count(*) FROM charges c JOIN trips t USING (agency_id, trip_id) WHERE c.void_at IS NULL AND NOT c.released AND t.state='insurer')`).Scan(&credits, &money, &applied, &odd); err != nil {
			return err
		}
		rep.Credits += credits
		rep.ToMatch += money - applied
		if odd > 0 {
			bad("%s: %d trips are billed to a facility and left to the insurance too", a.ID, odd)
		}
	}
	slices.Sort(rep.Faults)
	return nil
}
