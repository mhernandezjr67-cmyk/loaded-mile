package carry

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/links/books"
)

//go:embed schema.sql
var schema string

// Names of the parts that can be connected.
const (
	Veterans = "veterans"
	Hospitl  = "hospital"
	Estates  = "estates"
	Members  = "members"
)

// Order is how the parts are listed.
var Order = []string{Veterans, Hospitl, Estates, Members}

// Part is one connected program.
type Part struct {
	Name, URL, Key string

	mu      sync.Mutex
	okAt    time.Time
	badAt   time.Time
	trouble string
}

// State is how a part is doing.
type State struct {
	Name    string `json:"name"`
	Set     bool   `json:"connected"`
	OkAt    string `json:"answered_at,omitempty"`
	Trouble string `json:"trouble,omitempty"`
}

// State says when the part last answered, and what is wrong now.
func (p *Part) State() State {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := State{Name: p.Name, Set: p.URL != "", Trouble: p.trouble}
	if !p.okAt.IsZero() {
		s.OkAt = p.okAt.UTC().Format(time.RFC3339)
	}
	return s
}

// no is a clear answer that the part does not take a message as it is. Everything else
// that goes wrong is tried again.
type no struct {
	status     int
	code, text string
}

func (n no) Error() string { return n.text }

var client = &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (p *Part) call(ctx context.Context, method, at string, body, into any) (err error) {
	defer func() {
		var n no
		p.mu.Lock()
		defer p.mu.Unlock()
		if err == nil || errors.As(err, &n) && n.status != 401 && n.status != 403 {
			p.okAt, p.trouble = time.Now(), ""
		} else if ctx.Err() == nil {
			p.badAt, p.trouble = time.Now(), err.Error()
		}
	}()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	q, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(p.URL, "/")+at, r)
	if err != nil {
		return err
	}
	q.Header.Set("Content-Type", "application/json")
	if p.Key != "" {
		q.SetBasicAuth("links", p.Key)
	}
	x, err := client.Do(q)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) { // without the address, which can hold a key
			err = u.Err
		}
		return fmt.Errorf("%s does not answer: %w", p.Name, err)
	}
	defer x.Body.Close()
	b, err := io.ReadAll(io.LimitReader(x.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("%s broke off its answer: %w", p.Name, err)
	}
	if x.StatusCode != 200 {
		var e struct{ Code, Error string }
		json.Unmarshal(b, &e) //nolint:errcheck // then the status alone has to do
		if e.Error == "" {
			e.Error = http.StatusText(x.StatusCode)
		}
		if x.StatusCode >= 400 && x.StatusCode < 500 && x.StatusCode != 408 && x.StatusCode != 429 {
			return no{x.StatusCode, e.Code, e.Error}
		}
		return fmt.Errorf("%s answered %d: %s", p.Name, x.StatusCode, e.Error)
	}
	if into == nil {
		return nil
	}
	if err := json.Unmarshal(b, into); err != nil {
		return fmt.Errorf("%s gave an answer that can not be read: %w", p.Name, err)
	}
	return nil
}

// Books are the books of app.
type Books interface {
	Reload() error
	Agencies() []books.Agency
	Prints(ctx context.Context, agency string) (map[string]string, error)
	Trips(ctx context.Context, agency string, ids []string) ([]*books.Trip, error)
	Person(ctx context.Context, agency string, people []string) ([]*books.Trip, error)
}

// Carrier carries.
type Carrier struct {
	Books Books
	DB    *pgxpool.Pool
	Parts map[string]*Part
	Now   func() time.Time

	mu   sync.Mutex
	last map[string]Round
}

// Round is what one look at an agency did.
type Round struct {
	At      string         `json:"at"`
	Changed int            `json:"changed"`
	Sent    map[string]int `json:"sent"`
	Trouble string         `json:"trouble,omitempty"`
}

// Open makes the tables.
func Open(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7204011);\n"+schema+"\nCOMMIT;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("making the tables: %w", err)
	}
	return db, nil
}

const week = 7 * 24 * time.Hour

func hash(v any) string {
	b, _ := json.Marshal(v) // maps are written in the order of their keys
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:12])
}

// Rounds are the last rounds by agency.
func (c *Carrier) Rounds() map[string]Round {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.last)
}

// Run looks at every agency once. A second copy of the program waits.
func (c *Carrier) Run(ctx context.Context) error {
	conn, err := c.DB.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var mine bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(7204012)").Scan(&mine); err != nil || !mine {
		return err
	}
	defer conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock(7204012)") //nolint:errcheck // it goes with the connection
	all := c.Books.Reload()
	for _, a := range c.Books.Agencies() {
		w := &work{c: c, ctx: ctx, a: a, today: c.day(a), sent: map[string]int{}, down: map[string]bool{}}
		err := w.round()
		r := Round{At: c.Now().UTC().Format(time.RFC3339), Changed: w.changed, Sent: w.sent}
		if err != nil {
			r.Trouble = err.Error()
			all = errors.Join(all, fmt.Errorf("%s: %w", a.AgencyID, err))
		}
		c.mu.Lock()
		if c.last == nil {
			c.last = map[string]Round{}
		}
		c.last[a.AgencyID] = r
		c.mu.Unlock()
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return all
}

func (c *Carrier) day(a books.Agency) string {
	z, err := time.LoadLocation(a.Timezone)
	if err != nil {
		z = time.UTC
	}
	return c.Now().In(z).Format(time.DateOnly)
}

// work is one round for one agency.
type work struct {
	c         *Carrier
	ctx       context.Context
	a         books.Agency
	today     string
	hospitals Hospitals
	touched   []string // trips a part said something new about
	changed   int
	sent      map[string]int
	down      map[string]bool // parts that do not answer in this round
	noProgram bool            // members has no program for this agency
	program   bool            // members answered about a trip, so there is one
}

// part gives a connected part that answered so far in this round, or nil.
func (w *work) part(name string) *Part {
	p := w.c.Parts[name]
	if p == nil || p.URL == "" || w.down[name] {
		return nil
	}
	return p
}

func (w *work) at(s string, a ...any) string {
	return "/v1/agencies/" + url.PathEscape(w.a.AgencyID) + fmt.Sprintf(s, a...)
}

// failed notes that a part does not answer. A clear no is not that.
func (w *work) failed(name string, err error) bool {
	var n no
	if errors.As(err, &n) && n.status != 401 && n.status != 403 {
		return false
	}
	w.down[name] = true
	return true
}

func one(yes bool) int64 {
	if yes {
		return 1
	}
	return 0
}

func (w *work) round() error {
	if p := w.part(Hospitl); p != nil {
		var l struct {
			Hospitals []struct {
				Hospital struct {
					ID   string `json:"hospital_id"`
					Name string `json:"name"`
				} `json:"hospital"`
			} `json:"hospitals"`
		}
		if err := p.call(w.ctx, "GET", "/v1/hospitals", nil, &l); err != nil {
			w.failed(Hospitl, err)
		}
		w.hospitals = Hospitals{}
		for _, h := range l.Hospitals {
			w.hospitals[key(h.Hospital.Name)] = h.Hospital.ID
		}
	}
	if err := w.settings(); err != nil {
		return err
	}
	prints, err := w.c.Books.Prints(w.ctx, w.a.AgencyID)
	if err != nil {
		return err
	}
	ids, err := w.news(prints)
	if err != nil {
		return err
	}
	w.changed = len(ids)
	for part := range slices.Chunk(ids, 200) {
		if err := w.trips(part, prints); err != nil {
			return err
		}
	}
	if err := w.listen(); err != nil {
		return err
	}
	slices.Sort(w.touched)
	for part := range slices.Chunk(slices.Compact(w.touched), 200) {
		ts, err := w.c.Books.Trips(w.ctx, w.a.AgencyID, part)
		if err != nil {
			return err
		}
		if err := w.compare(ts); err != nil {
			return err
		}
	}
	// A part that was connected and answered through the whole round has everything now.
	for _, n := range Order {
		if w.part(n) != nil {
			if _, err := w.c.DB.Exec(w.ctx, "INSERT INTO links.cursor VALUES ($1, $2, $3) ON CONFLICT DO NOTHING", w.a.AgencyID, n, one(n == Members && w.program)); err != nil {
				return err
			}
		}
	}
	// The agency has begun to sell memberships: every open bill is asked about in the next round.
	if w.program {
		t, err := w.c.DB.Exec(w.ctx, "UPDATE links.cursor SET seq = 1 WHERE agency_id = $1 AND part = $2 AND seq = 0", w.a.AgencyID, Members)
		if err == nil && t.RowsAffected() > 0 {
			_, err = w.c.DB.Exec(w.ctx, "DELETE FROM links.seen WHERE agency_id = $1", w.a.AgencyID)
		}
		if err != nil {
			return err
		}
	}
	var out []string
	for _, n := range Order {
		if w.down[n] {
			out = append(out, w.c.Parts[n].State().Trouble)
		}
	}
	if len(out) > 0 {
		return errors.New(strings.Join(out, "; "))
	}
	return nil
}

// settings tells estates the agency's name and address, once, unless somebody wrote them.
func (w *work) settings() error {
	p := w.part(Estates)
	if p == nil || w.a.Billing.Name == "" {
		return nil
	}
	b := w.a.Billing.Address
	m := J{"name": w.a.Billing.Name, "address": fmt.Sprintf("%s, %s, %s %s", b.Street, b.City, b.State, b.Zip), "phone": w.a.Phone, "government": false, "small_cents": 15_000}
	h, err := w.hash(Estates, "settings")
	if err != nil || h != "" {
		return err
	}
	var now struct {
		Settings struct{ Name string } `json:"settings"`
	}
	if err := p.call(w.ctx, "GET", w.at(""), nil, &now); err != nil {
		w.failed(Estates, err)
		return nil
	}
	if now.Settings.Name == "" {
		if err := p.call(w.ctx, "PUT", w.at("/settings"), m, nil); err != nil {
			w.failed(Estates, err)
			return nil
		}
	}
	return w.done(Estates, "settings", hash(m))
}

// news gives the trips that changed since they were carried, or all of them when a part
// was connected for the first time.
func (w *work) news(prints map[string]string) ([]string, error) {
	have := map[string]bool{}
	rows, err := w.c.DB.Query(w.ctx, "SELECT part FROM links.cursor WHERE agency_id = $1", w.a.AgencyID)
	if err != nil {
		return nil, err
	}
	var s, t string
	if _, err := pgx.ForEachRow(rows, []any{&s}, func() error { have[s] = true; return nil }); err != nil {
		return nil, err
	}
	fresh := slices.ContainsFunc(Order, func(n string) bool { return w.part(n) != nil && !have[n] })
	old := map[string]string{}
	if !fresh {
		rows, err := w.c.DB.Query(w.ctx, "SELECT trip_id, print FROM links.seen WHERE agency_id = $1", w.a.AgencyID)
		if err != nil {
			return nil, err
		}
		if _, err := pgx.ForEachRow(rows, []any{&s, &t}, func() error { old[s] = t; return nil }); err != nil {
			return nil, err
		}
		// What a part refused is tried again after a day: somebody may have changed something there.
		rows, err = w.c.DB.Query(w.ctx, "SELECT about FROM links.refused WHERE agency_id = $1 AND at < $2", w.a.AgencyID, w.c.Now().Add(-24*time.Hour))
		if err != nil {
			return nil, err
		}
		if _, err := pgx.ForEachRow(rows, []any{&s}, func() error { delete(old, s); return nil }); err != nil {
			return nil, err
		}
		// Members is asked again after a week, as long as the bill is open: a fee may have come since.
		rows, err = w.c.DB.Query(w.ctx, "SELECT about FROM links.sent WHERE agency_id = $1 AND part = $2 AND at < $3", w.a.AgencyID, Members, w.c.Now().Add(-week))
		if err != nil {
			return nil, err
		}
		if _, err := pgx.ForEachRow(rows, []any{&s}, func() error { delete(old, s); return nil }); err != nil {
			return nil, err
		}
	}
	var ids []string
	for id, p := range prints {
		if old[id] != p {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

func (w *work) hash(part, about string) (h string, err error) {
	err = w.c.DB.QueryRow(w.ctx, "SELECT hash FROM links.sent WHERE agency_id = $1 AND part = $2 AND about = $3", w.a.AgencyID, part, about).Scan(&h)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return h, err
}

func (w *work) done(part, about, h string) error {
	w.sent[part]++
	_, err := w.c.DB.Exec(w.ctx, "INSERT INTO links.sent VALUES ($1, $2, $3, $4, $5) ON CONFLICT (agency_id, part, about) DO UPDATE SET hash = $4, at = $5", w.a.AgencyID, part, about, h, w.c.Now())
	if err == nil {
		_, err = w.c.DB.Exec(w.ctx, "DELETE FROM links.refused WHERE agency_id = $1 AND part = $2 AND about = $3", w.a.AgencyID, part, about)
	}
	return err
}

func (w *work) refused(part, about, h, why string) error {
	_, err := w.c.DB.Exec(w.ctx, "INSERT INTO links.refused VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (agency_id, part, about) DO UPDATE SET why = $4, hash = $5, at = $6", w.a.AgencyID, part, about, why, h, w.c.Now())
	return err
}

// send gives one message to a part, unless the part has it already.
func (w *work) send(part, about, method, at string, m, into any) (bool, error) {
	p := w.part(part)
	if p == nil {
		return false, nil
	}
	h := hash(m)
	if was, err := w.hash(part, about); err != nil || was == h {
		return false, err
	}
	err := p.call(w.ctx, method, at, m, into)
	if err == nil {
		return true, w.done(part, about, h)
	}
	if w.failed(part, err) {
		return false, nil
	}
	return false, w.refused(part, about, h, err.Error())
}

// many sends trips in one message. When the part refuses the whole, each goes alone, so
// that one bad trip does not hold up the others.
func (w *work) many(part, at string, ms map[string]J, answer func([]byte) error) error {
	p := w.part(part)
	if p == nil {
		return nil
	}
	var ids []string
	var list []J
	for _, id := range slices.Sorted(maps.Keys(ms)) {
		was, err := w.hash(part, id)
		if err != nil {
			return err
		}
		if was != hash(ms[id]) {
			ids, list = append(ids, id), append(list, ms[id])
		}
	}
	if len(list) == 0 {
		return nil
	}
	var raw json.RawMessage
	err := p.call(w.ctx, "POST", at, J{"trips": list}, &raw)
	switch {
	case err == nil:
		for i, id := range ids {
			if err := w.done(part, id, hash(list[i])); err != nil {
				return err
			}
		}
		return answer(raw)
	case w.failed(part, err):
		return nil
	case len(list) == 1:
		return w.refused(part, ids[0], hash(list[0]), err.Error())
	}
	for i, id := range ids {
		if err := w.many(part, at, map[string]J{id: list[i]}, answer); err != nil {
			return err
		}
	}
	return nil
}

func (w *work) trips(ids []string, prints map[string]string) error {
	ts, err := w.c.Books.Trips(w.ctx, w.a.AgencyID, ids)
	if err != nil {
		return err
	}
	vet, hos := map[string]J{}, map[string]J{}
	people := []string{}
	for _, t := range ts {
		if m := Veteran(t, w.today); m != nil {
			vet[t.ID] = m
		}
		if m := Hospital(t, w.hospitals, w.a.AgencyID, w.today); m != nil {
			hos[t.ID] = m
		}
		if t.Person != "" {
			people = append(people, t.Person)
		}
	}
	if err := w.many(Veterans, w.at("/trips"), vet, func(b []byte) error {
		var x struct{ Trips []json.RawMessage }
		if err := json.Unmarshal(b, &x); err != nil {
			return err
		}
		return w.said(Veterans, x.Trips)
	}); err != nil {
		return err
	}
	if err := w.many(Hospitl, "/v1/trips", hos, func([]byte) error { return nil }); err != nil {
		return err
	}
	slices.Sort(people)
	if err := w.matters(slices.Compact(people), ts); err != nil {
		return err
	}
	if err := w.membership(ts); err != nil {
		return err
	}
	if err := w.compare(ts); err != nil {
		return err
	}
	// Only now are these trips done with. While a part does not answer, they come again.
	if len(w.down) > 0 {
		return nil
	}
	for _, t := range ts {
		if _, err := w.c.DB.Exec(w.ctx, "INSERT INTO links.seen VALUES ($1, $2, $3, $4) ON CONFLICT (agency_id, trip_id) DO UPDATE SET person = $3, print = $4", w.a.AgencyID, t.ID, t.Person, prints[t.ID]); err != nil {
			return err
		}
	}
	return nil
}

// said keeps the newest thing a part said about trips, and notes which trips it was about.
func (w *work) said(part string, items []json.RawMessage) error {
	for _, b := range items {
		var x struct {
			TripID string `json:"trip_id"`
			Seq    int64  `json:"seq"`
		}
		if err := json.Unmarshal(b, &x); err != nil {
			return err
		}
		if x.TripID == "" {
			continue
		}
		if _, err := w.c.DB.Exec(w.ctx, "INSERT INTO links.said VALUES ($1, $2, $3, $4, $5) ON CONFLICT (agency_id, part, trip_id) DO UPDATE SET body = $4, at = $5", w.a.AgencyID, part, x.TripID, b, w.c.Now()); err != nil {
			return err
		}
		w.touched = append(w.touched, x.TripID)
	}
	return nil
}

// matters tells estates of deaths and bankruptcies that billing knows, and of what those
// people owe now.
func (w *work) matters(people []string, changed []*books.Trip) error {
	if w.part(Estates) == nil || len(people) == 0 {
		return nil
	}
	rows, err := w.c.DB.Query(w.ctx, "SELECT person FROM links.matter WHERE agency_id = $1 AND person = ANY($2)", w.a.AgencyID, people)
	if err != nil {
		return err
	}
	want, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, t := range changed {
		if t.Person != "" && !slices.Contains(want, t.Person) && len(Matters([]*books.Trip{t})) > 0 {
			want = append(want, t.Person)
		}
	}
	if len(want) == 0 {
		return nil
	}
	ts, err := w.c.Books.Person(w.ctx, w.a.AgencyID, want)
	if err != nil {
		return err
	}
	by := map[string][]*books.Trip{}
	for _, t := range ts {
		by[t.Person] = append(by[t.Person], t)
	}
	for _, person := range slices.Sorted(maps.Keys(by)) {
		for _, m := range Matters(by[person]) {
			about := person + " " + m["kind"].(string)
			if b, ok := m["bankruptcy"].(J); ok {
				about += " " + b["filed_on"].(string)
			}
			if _, err := w.send(Estates, about, "POST", w.at("/matters"), m, nil); err != nil {
				return err
			}
			if err := w.knows(person, ""); err != nil {
				return err
			}
		}
		if _, err := w.send(Estates, person+" debts", "PUT", w.at("/patients/%s/debts", url.PathEscape(person)), J{"debts": Debts(by[person])}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (w *work) knows(person, toldBy string) error {
	_, err := w.c.DB.Exec(w.ctx, "INSERT INTO links.matter VALUES ($1, $2, $3) ON CONFLICT DO NOTHING", w.a.AgencyID, person, toldBy)
	return err
}

// membership asks members about open bills.
func (w *work) membership(ts []*books.Trip) error {
	for _, t := range ts {
		m := Member(t)
		if m == nil { // not owed any more, so there is nothing to ask again
			if _, err := w.c.DB.Exec(w.ctx, "DELETE FROM links.sent WHERE agency_id = $1 AND part = $2 AND about = $3", w.a.AgencyID, Members, t.ID); err != nil {
				return err
			}
			continue
		}
		if w.noProgram {
			continue
		}
		var a map[string]any
		p := w.part(Members)
		if p == nil {
			return nil
		}
		h := hash(m)
		var fresh bool
		if err := w.c.DB.QueryRow(w.ctx, "SELECT EXISTS (SELECT 1 FROM links.sent WHERE agency_id = $1 AND part = $2 AND about = $3 AND hash = $4 AND at >= $5)", w.a.AgencyID, Members, t.ID, h, w.c.Now().Add(-week)).Scan(&fresh); err != nil {
			return err
		}
		if fresh {
			continue
		}
		err := p.call(w.ctx, "POST", w.at("/trips"), m, &a)
		var n no
		switch {
		case err == nil:
			w.program = true
			a["trip_id"] = t.ID
			b, _ := json.Marshal(a)
			if err := errors.Join(w.done(Members, t.ID, h), w.said(Members, []json.RawMessage{b})); err != nil {
				return err
			}
		case errors.As(err, &n) && n.code == "no_program":
			w.noProgram = true // this agency sells no memberships
		case w.failed(Members, err):
			return nil
		default:
			if err := w.refused(Members, t.ID, h, err.Error()); err != nil {
				return err
			}
		}
	}
	return nil
}

// listen reads what the parts have to say since the last time.
func (w *work) listen() error {
	for _, name := range []string{Veterans, Estates, Hospitl} {
		p := w.part(name)
		if p == nil {
			continue
		}
		var after int64
		err := w.c.DB.QueryRow(w.ctx, "SELECT seq FROM links.cursor WHERE agency_id = $1 AND part = $2", w.a.AgencyID, name).Scan(&after)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		for {
			var x struct {
				News []json.RawMessage `json:"news"`
			}
			if err := p.call(w.ctx, "GET", w.at("/news?after=%d", after), nil, &x); err != nil {
				if !w.failed(name, err) {
					w.down[name] = true
				}
				break
			}
			if len(x.News) == 0 {
				break
			}
			before := after
			for i, b := range x.News {
				var n struct {
					Seq    int64           `json:"seq"`
					Person string          `json:"patient_id"`
					Answer json.RawMessage `json:"answer"`
				}
				if err := json.Unmarshal(b, &n); err != nil {
					return fmt.Errorf("news of %s: %w", name, err)
				}
				after = max(after, n.Seq)
				if name == Estates && n.Person != "" { // a matter that somebody wrote down there
					if err := w.knows(n.Person, ""); err != nil {
						return err
					}
				}
				if name == Hospitl {
					if x.News[i], err = slim(n.Answer); err != nil {
						return err
					}
					if err := w.stay(n.Answer); err != nil {
						return err
					}
				}
			}
			if err := w.said(name, x.News); err != nil {
				return err
			}
			// Hospital news waits when it could not be passed on. It comes again next time.
			if name == Hospitl && (w.down[Veterans] || w.down[Estates]) {
				break
			}
			if _, err := w.c.DB.Exec(w.ctx, "INSERT INTO links.cursor VALUES ($1, $2, $3) ON CONFLICT (agency_id, part) DO UPDATE SET seq = $3", w.a.AgencyID, name, after); err != nil {
				return err
			}
			if after == before {
				break
			}
		}
	}
	return nil
}

// slim leaves out of a hospital's answer what this part has no use for: name, address,
// birth date and everything else about the patient.
func slim(b json.RawMessage) (json.RawMessage, error) {
	var x struct {
		TripID string `json:"trip_id"`
		hospitalSaid
	}
	if err := json.Unmarshal(b, &x); err != nil {
		return nil, fmt.Errorf("news of hospital: %w", err)
	}
	return json.Marshal(x)
}

// stay passes on what a hospital says: the day the patient left to veterans, whose last
// days run from it, and a death to estates.
func (w *work) stay(b json.RawMessage) error {
	var h struct {
		TripID  string `json:"trip_id"`
		Tied    bool   `json:"tied"`
		LeftAt  string `json:"left_at"`
		Patient struct {
			DiedAt string `json:"died_at"`
		} `json:"patient"`
	}
	if err := json.Unmarshal(b, &h); err != nil {
		return err
	}
	if !h.Tied || h.TripID == "" {
		return nil
	}
	if p := w.part(Veterans); p != nil && len(h.LeftAt) >= 10 {
		var c struct {
			Stay map[string]any `json:"stay"`
		}
		at := w.at("/trips/%s", url.PathEscape(h.TripID))
		if err := p.call(w.ctx, "GET", at, nil, &c); err != nil {
			w.failed(Veterans, err) // a trip it does not have is no trouble
		} else {
			// What a person wrote stays. What was carried earlier follows the hospital.
			day, about := h.LeftAt[:10], "stay "+h.TripID
			was, err := w.hash(Veterans, about)
			if err != nil {
				return err
			}
			if s, _ := c.Stay["left_on"].(string); s != day && (s == "" || s == was) {
				if c.Stay == nil {
					c.Stay = map[string]any{}
				}
				c.Stay["left_on"] = day
				if err := p.call(w.ctx, "PUT", at+"/stay", c.Stay, nil); err == nil {
					if err := w.done(Veterans, about, day); err != nil {
						return err
					}
				} else if !w.failed(Veterans, err) {
					if err := w.refused(Veterans, about, day, err.Error()); err != nil {
						return err
					}
				}
			}
		}
	}
	if w.part(Estates) != nil && len(h.Patient.DiedAt) >= 10 {
		ts, err := w.c.Books.Trips(w.ctx, w.a.AgencyID, []string{h.TripID})
		if err != nil || len(ts) == 0 || ts[0].Person == "" {
			return err
		}
		t := ts[0]
		st := state(t.Home.State)
		if st == "" {
			st = "TX"
		}
		m := J{"kind": "estate", "patient_id": t.Person, "last_name": t.Last, "first_name": t.First, "estate": J{"died_on": h.Patient.DiedAt[:10], "proof": "hospital", "county": "", "state": st}}
		if _, err := w.send(Estates, t.Person+" estate", "POST", w.at("/matters"), m, nil); err != nil || w.down[Estates] {
			return err
		}
		if err := w.knows(t.Person, t.ID); err != nil {
			return err
		}
		return w.matters([]string{t.Person}, nil)
	}
	return nil
}

// compare holds the trips against what the parts said, and writes down where a person has
// to put something right. What is right again goes away by itself.
func (w *work) compare(ts []*books.Trip) error {
	for _, t := range ts {
		rows, err := w.c.DB.Query(w.ctx, "SELECT part, body FROM links.said WHERE agency_id = $1 AND trip_id = $2", w.a.AgencyID, t.ID)
		if err != nil {
			return err
		}
		s := &Said{}
		var part string
		var b []byte
		if _, err := pgx.ForEachRow(rows, []any{&part, &b}, func() error {
			switch part {
			case Veterans:
				return json.Unmarshal(b, &s.Veterans)
			case Estates:
				return json.Unmarshal(b, &s.Estates)
			case Members:
				return json.Unmarshal(b, &s.Members)
			case Hospitl:
				return json.Unmarshal(b, &s.Hospital)
			}
			return nil
		}); err != nil {
			return err
		}
		if t.Person != "" {
			if err := w.c.DB.QueryRow(w.ctx, "SELECT EXISTS (SELECT 1 FROM links.matter WHERE agency_id = $1 AND person = $2 AND told_by = $3)", w.a.AgencyID, t.Person, t.ID).Scan(&s.Told); err != nil {
				return err
			}
		}
		now := Look(t, s)
		kinds := []string{}
		for _, f := range now {
			kinds = append(kinds, f.Kind)
			b, err := json.Marshal(f)
			if err != nil {
				return err
			}
			// Setting something aside holds as long as the reason stays the same.
			if _, err := w.c.DB.Exec(w.ctx, `INSERT INTO links.found AS x (agency_id, trip_id, kind, body, opened_at) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (agency_id, trip_id, kind) DO UPDATE SET body = $4, closed_at = NULL,
					opened_at = CASE WHEN x.closed_at IS NULL THEN x.opened_at ELSE $5 END,
					aside_by = CASE WHEN x.body->>'text' = $6 THEN x.aside_by END, aside_why = CASE WHEN x.body->>'text' = $6 THEN x.aside_why END, aside_at = CASE WHEN x.body->>'text' = $6 THEN x.aside_at END`,
				w.a.AgencyID, t.ID, f.Kind, b, w.c.Now(), f.Text); err != nil {
				return err
			}
		}
		if _, err := w.c.DB.Exec(w.ctx, "UPDATE links.found SET closed_at = $4 WHERE agency_id = $1 AND trip_id = $2 AND kind <> ALL($3) AND closed_at IS NULL", w.a.AgencyID, t.ID, kinds, w.c.Now()); err != nil {
			return err
		}
	}
	return nil
}
