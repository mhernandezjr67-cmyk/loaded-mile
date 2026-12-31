package world

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/cookiejar"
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

	"loadedmile/clients/internal/books"
)

// Rough is how the proof treats the program.
type Rough struct {
	Exe, DSN, Dir string
	KillEvery     time.Duration // on average; 0 never kills it
	Say           func(string, ...any)
}

// Report is what the proof found.
type Report struct {
	Messages, Repeats, Kills, Retries          int
	Trips, Entries, Statements, Invoices, Late int
	Collected, Billed, Paid                    int64
	Faults                                     []string
}

type driver struct {
	w       *World
	r       Rough
	addr    string
	keys    map[string]string
	mail    [2]string // two managers, so one can approve what the other wrote
	pass    [2]string
	secret  [2]string
	clock   atomic.Int64
	mu      sync.Mutex
	proc    *exec.Cmd
	stop    bool
	kills   atomic.Int64
	retries atomic.Int64
	last    [2]int64
}

func (d *driver) now() time.Time { return time.Unix(0, d.clock.Load()) }

func (d *driver) setClock(day string, hour int) error {
	loc, _ := time.LoadLocation("America/Chicago")
	t, _ := time.ParseInLocation(time.DateOnly, day, loc)
	t = t.Add(time.Duration(hour) * time.Hour)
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
	c := exec.Command(d.r.Exe, "serve", "-addr", d.addr, "-every", "150ms", "-clock-file", filepath.Join(d.r.Dir, "clock"))
	c.Env = append(os.Environ(), "DATABASE_URL="+d.r.DSN, "LM_TEST=1", "MAILROOM_DIR="+filepath.Join(d.r.Dir, "mailroom"))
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

// ask repeats a request until the program answers, across its deaths.
func (d *driver) ask(ctx context.Context, c *http.Client, make func() *http.Request) (int, []byte, error) {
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
		resp, err := c.Do(make().WithContext(ctx))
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

func (d *driver) deliver(ctx context.Context, f books.Feed) error {
	b, _ := json.Marshal(f)
	code, out, err := d.ask(ctx, http.DefaultClient, func() *http.Request {
		r, _ := http.NewRequest("POST", "http://"+d.addr+"/v1/feed", bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer "+d.keys[f.AgencyID])
		return r
	})
	if err == nil && code != 200 {
		err = fmt.Errorf("message %s: status %d: %s", f.MessageID, code, out)
	}
	return err
}

// signIn goes through the real page with a password and a code.
func (d *driver) signIn(ctx context.Context, who int) (*http.Client, error) {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	for range 5 {
		if step := d.now().Unix() / 30; step <= d.last[who] { // a code works once, so wait for the next
			d.clock.Add(int64(time.Duration(d.last[who]-step+1) * 30 * time.Second))
			if err := os.WriteFile(filepath.Join(d.r.Dir, "clock"), []byte(d.now().UTC().Format(time.RFC3339Nano)), 0o600); err != nil {
				return nil, err
			}
			time.Sleep(400 * time.Millisecond)
		}
		d.last[who] = d.now().Unix() / 30
		form := url.Values{"email": {d.mail[who]}, "password": {d.pass[who]}, "code": {books.Code(d.secret[who], d.now())}}
		code, body, err := d.ask(ctx, c, func() *http.Request {
			r, _ := http.NewRequest("POST", "http://"+d.addr+"/signin", bytes.NewBufferString(form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			return r
		})
		if err != nil {
			return nil, err
		}
		if code == 200 && !bytes.Contains(body, []byte("autocomplete=\"one-time-code\"")) {
			return c, nil
		}
	}
	return nil, fmt.Errorf("%s could not sign in", d.mail[who])
}

func (d *driver) post(ctx context.Context, c *http.Client, path string, form url.Values, fine ...string) error {
	code, body, err := d.ask(ctx, c, func() *http.Request {
		r, _ := http.NewRequest("POST", "http://"+d.addr+path, bytes.NewBufferString(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return r
	})
	if err != nil || code == 200 {
		return err
	}
	for _, f := range fine { // a repeat after a crash finds its work done
		if bytes.Contains(body, []byte(f)) {
			return nil
		}
	}
	return fmt.Errorf("%s: status %d: %.900s", path, code, body)
}

// Prove plays a world against the real program, killing it as it goes, and then
// holds every row against the world's own sums.
func Prove(ctx context.Context, w *World, r Rough) (*Report, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := books.Migrate(ctx, r.DSN); err != nil {
		return nil, err
	}
	if err := books.Migrate(ctx, r.DSN); err != nil { // twice is harmless
		return nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	d := &driver{w: w, r: r, addr: l.Addr().String(), keys: map[string]string{}}
	l.Close() //nolint:errcheck // only its number was needed
	if err := d.setClock(w.First+"-01", 1); err != nil {
		return nil, err
	}
	s, err := books.Open(ctx, r.DSN, d.now)
	if err != nil {
		return nil, err
	}
	defer s.DB.Close()
	for _, a := range w.Agencies {
		if err := s.AddAgency(ctx, a, w.First); err != nil {
			return nil, err
		}
		if d.keys[a.ID], err = s.AddKey(ctx, a.ID, "proof"); err != nil {
			return nil, err
		}
	}
	for i := range 2 {
		d.mail[i] = fmt.Sprintf("manager%d@company.example", i)
		if d.pass[i], d.secret[i], err = s.AddPerson(ctx, d.mail[i], fmt.Sprintf("Manager %d", i), "manager", nil); err != nil {
			return nil, err
		}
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
				case <-time.After(time.Duration(float64(r.KillEvery) * (0.3 + 1.4*rand.Float64()))):
				}
				d.kill()
				d.kills.Add(1)
				if err := d.start(); err != nil {
					r.Say("start: %v", err)
				}
			}
		})
	}
	// One manager writes the contracts, the other approves them.
	one, err := d.signIn(ctx, 0)
	if err != nil {
		return nil, err
	}
	two, err := d.signIn(ctx, 1)
	if err != nil {
		return nil, err
	}
	me := &books.Viewer{}
	if err := s.DB.QueryRow(ctx, "SELECT person_id FROM people WHERE email=$1", d.mail[0]).Scan(&me.ID); err != nil {
		return nil, err
	}
	for _, a := range w.Agencies {
		for _, c := range w.Contracts[a.ID] {
			f := url.Values{"starts": {c.StartsOn}, "money_goes_to": {c.Terms.MoneyGoesTo}, "minimum": {fmt.Sprintf("%d.%02d", c.Terms.MinimumCents/100, c.Terms.MinimumCents%100)}, "due_days": {fmt.Sprint(c.Terms.DueDays)}}
			for _, fee := range c.Terms.Fees {
				n := fee.Bps + fee.Cents
				for _, k := range fee.PayerKinds {
					f.Set("type_"+k, fee.Type)
					f.Set("amount_"+k, fmt.Sprintf("%d.%02d", n/100, n%100))
				}
			}
			if err := d.post(ctx, one, "/a/"+a.ID+"/contracts", f); err != nil {
				return nil, err
			}
		}
	}
	approveContracts := func() error {
		for _, a := range w.Agencies {
			l, err := s.Contracts(ctx, a.ID)
			if err != nil {
				return err
			}
			seen := map[string]bool{}
			for _, c := range l {
				if c.ApprovedBy != "" {
					seen[c.StartsOn] = true
				}
			}
			for _, c := range l {
				if c.ApprovedBy != "" {
					continue
				}
				do := "approve"
				if seen[c.StartsOn] { // a crash made the writer send it twice
					do = "drop"
				}
				seen[c.StartsOn] = true
				if err := d.post(ctx, two, "/a/"+a.ID+"/contracts/"+c.ID, url.Values{"do": {do}}, "already approved", "nothing here"); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := approveContracts(); err != nil {
		return nil, err
	}

	rep := &Report{}
	src, err := pgx.Connect(ctx, r.DSN)
	if err != nil {
		return nil, err
	}
	defer src.Close(ctx) //nolint:errcheck // only read
	// Read as the program does, one agency at a time. A superuser would skip the row rules and see everything.
	if _, err := src.Exec(ctx, "SET ROLE clients_app"); err != nil {
		return nil, err
	}
	paid := map[string]int64{}
	started := time.Now()
	for at := 0; at < len(w.Deliveries); {
		day := w.Deliveries[at].Day
		if err := d.setClock(day, 2); err != nil {
			return nil, err
		}
		by := map[string][]Delivery{}
		for ; at < len(w.Deliveries) && w.Deliveries[at].Day == day; at++ {
			x := w.Deliveries[at]
			by[x.Feed.AgencyID] = append(by[x.Feed.AgencyID], x)
			rep.Messages++
			if x.Repeat {
				rep.Repeats++
			}
		}
		errs := make(chan error, len(by)*2)
		var g sync.WaitGroup
		for _, l := range by { // agencies all at once, and each message twice at the same moment now and then
			g.Go(func() {
				for i, x := range l {
					if i%5 == 0 {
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
		if day[8:] != "05" {
			continue
		}
		// The month closes at 6. Then a person approves what is waiting, and some agencies pay.
		month := addMonth(day[:7], -1)
		if month < w.First {
			continue
		}
		if err := d.setClock(day, 6); err != nil {
			return rep, err
		}
		for deadline := time.Now().Add(2 * time.Minute); ; {
			var n int
			if err := src.QueryRow(ctx, "SELECT count(*) FROM clients.agencies WHERE to_char(closed_through,'YYYY-MM') < $1", month).Scan(&n); err != nil {
				return rep, err
			}
			if n == 0 {
				break
			}
			if time.Now().After(deadline) {
				return rep, fmt.Errorf("%s did not close at %d agencies", month, n)
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err := d.setClock(day, 9); err != nil {
			return rep, err
		}
		if two, err = d.signIn(ctx, 1); err != nil {
			return rep, err
		}
		for i, a := range w.Agencies {
			if err := as(ctx, src, a.ID); err != nil {
				return rep, err
			}
			var n int
			if err := src.QueryRow(ctx, "SELECT count(*) FROM clients.invoices WHERE agency_id=$1 AND number IS NULL", a.ID).Scan(&n); err != nil {
				return rep, err
			}
			if n == 0 {
				continue
			}
			id := "/a/" + a.ID + "/invoices/inv-" + month
			if err := d.post(ctx, two, id, url.Values{"do": {"approve"}}, "already approved"); err != nil {
				return rep, err
			}
			var total int64
			if err := src.QueryRow(ctx, "SELECT total_cents FROM clients.invoices WHERE agency_id=$1 AND invoice_id=$2", a.ID, "inv-"+month).Scan(&total); err != nil {
				return rep, err
			}
			if pay := total / int64(1+i%2); i%3 != 2 && pay > 0 {
				if err := d.post(ctx, two, id, url.Values{"do": {"receive"}, "date": {day}, "amount": {fmt.Sprintf("%d.%02d", pay/100, pay%100)}, "reference": {"CHK-" + month}}, "already on this invoice"); err != nil {
					return rep, err
				}
				paid[a.ID+month] = pay
			}
		}
		r.Say("%s closed. %d messages, %d kills, %s", month, rep.Messages, d.kills.Load(), time.Since(started).Round(time.Second))
	}
	d.mu.Lock()
	d.stop = true
	d.mu.Unlock()
	d.kill()
	rep.Kills, rep.Retries = int(d.kills.Load()), int(d.retries.Load())
	return rep, w.audit(ctx, src, rep, paid)
}

func as(ctx context.Context, c *pgx.Conn, agency string) error {
	_, err := c.Exec(ctx, "SELECT set_config('clients.agency_id',$1,false)", agency)
	return err
}

func addMonth(m string, n int) string {
	t, _ := time.Parse("2006-01", m)
	return t.AddDate(0, n, 0).Format("2006-01")
}

// audit reads the tables with plain SQL and compares them with Expect.
func (w *World) audit(ctx context.Context, c *pgx.Conn, rep *Report, paid map[string]int64) error {
	bad := func(f string, a ...any) {
		if len(rep.Faults) < 40 {
			rep.Faults = append(rep.Faults, fmt.Sprintf(f, a...))
		}
	}
	want := map[string]books.Entry{}
	trips := map[string]int64{}
	for _, d := range w.Deliveries {
		for _, e := range d.Feed.Entries {
			want[d.Feed.AgencyID+" "+e.EntryID] = e
		}
		for _, t := range d.Feed.Trips {
			trips[d.Feed.AgencyID+" "+t.TripID] = max(trips[d.Feed.AgencyID+" "+t.TripID], t.Version)
		}
	}
	rep.Trips, rep.Entries = len(trips), len(want)
	entries, stored := 0, 0
	var numbers []int64
	for _, a := range w.Agencies {
		if err := as(ctx, c, a.ID); err != nil {
			return err
		}
		rows, err := c.Query(ctx, "SELECT agency_id || ' ' || entry_id, trip_id, on_date::text, kind, cents FROM clients.entries")
		if err != nil {
			return err
		}
		for rows.Next() {
			var k, trip, on, kind string
			var n int64
			if err := rows.Scan(&k, &trip, &on, &kind, &n); err != nil {
				return err
			}
			entries++
			if e := want[k]; !strings.HasPrefix(k, a.ID+" ") || e.TripID != trip || e.Date != on || e.Kind != kind || e.Cents != n {
				bad("entry %s, read as %s, is %s %s %s %d", k, a.ID, trip, on, kind, n)
			}
		}
		if rows.Err() != nil {
			return rows.Err()
		}
		rows, err = c.Query(ctx, "SELECT agency_id || ' ' || trip_id, version FROM clients.trips")
		if err != nil {
			return err
		}
		for rows.Next() {
			var k string
			var v int64
			if err := rows.Scan(&k, &v); err != nil {
				return err
			}
			stored++
			if !strings.HasPrefix(k, a.ID+" ") || trips[k] != v {
				bad("trip %s, read as %s, is at version %d, and %d was sent", k, a.ID, v, trips[k])
			}
		}
		if rows.Err() != nil {
			return rows.Err()
		}
		nr, err := c.Query(ctx, "SELECT number FROM clients.invoices WHERE number IS NOT NULL")
		if err != nil {
			return err
		}
		l, err := pgx.CollectRows(nr, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		numbers = append(numbers, l...)
	}
	if entries != len(want) {
		bad("%d money entries are stored, and %d were sent", entries, len(want))
	}
	if stored != len(trips) {
		bad("%d trips are stored, and %d were sent", stored, len(trips))
	}
	slices.Sort(numbers)
	for _, x := range w.Expect() {
		at := x.Agency + " " + x.Month
		if err := as(ctx, c, x.Agency); err != nil {
			return err
		}
		var raw []byte
		if err := c.QueryRow(ctx, "SELECT body FROM clients.statements WHERE agency_id=$1 AND to_char(period,'YYYY-MM')=$2", x.Agency, x.Month).Scan(&raw); err != nil {
			bad("%s has no statement: %v", at, err)
			continue
		}
		rep.Statements++
		var st books.Statement
		if err := json.Unmarshal(raw, &st); err != nil {
			return err
		}
		same := func(what string, a, b any) {
			if fmt.Sprint(a) != fmt.Sprint(b) {
				bad("%s: %s is %v, should be %v", at, what, a, b)
			}
		}
		same("opening", st.OpeningCents, x.Opening)
		same("closing", st.ClosingCents, x.Closing)
		same("collected", st.CollectedCents, x.Collected)
		same("late entries", st.LateCount, x.Late)
		same("aging", st.AgingCents, x.Aging)
		for k, v := range st.Moves {
			same(k, v, x.Moves[k])
		}
		for k, v := range st.Runs {
			same("runs "+k, v, x.Runs[k])
		}
		by := map[string][3]int64{}
		for _, p := range st.ByPayer {
			by[p.PayerKind] = [3]int64{int64(p.TripsBilled), p.ChargeCents, p.CollectedCents}
		}
		if !maps.Equal(by, x.ByPayer) {
			bad("%s: by payer is %v, should be %v", at, by, x.ByPayer)
		}
		rep.Late += x.Late
		rep.Collected += x.Collected
		var n int
		var total, carried, received, number int64
		if err := c.QueryRow(ctx, `SELECT count(*), coalesce(sum(total_cents),0)::bigint, coalesce(sum(carried_cents),0)::bigint, coalesce(max(number),0),
			(SELECT coalesce(sum(cents),0) FROM clients.receipts r WHERE r.agency_id=$1 AND r.invoice_id='inv-'||$2)::bigint
			FROM clients.invoices WHERE agency_id=$1 AND to_char(period,'YYYY-MM')=$2`, x.Agency, x.Month).Scan(&n, &total, &carried, &number, &received); err != nil {
			return err
		}
		if (n == 1) != x.HasInvoice || n > 1 {
			bad("%s has %d invoices", at, n)
		}
		same("invoice", total, x.Total)
		same("carried credit", carried, x.Carried)
		same("paid on the invoice", received, paid[x.Agency+x.Month])
		if x.HasInvoice {
			rep.Invoices++
			if number == 0 {
				bad("%s: the invoice was never approved", at)
			}
		}
		rep.Billed += total
		rep.Paid += received
	}
	for i, n := range numbers {
		if n != int64(1001+i) {
			bad("invoice numbers have a gap at %d", n)
			break
		}
	}
	slices.Sort(rep.Faults)
	return nil
}
