// Package store keeps trips, facts and what happened with VA in PostgreSQL.
package store

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/veterans/way"
)

//go:embed schema.sql
var schema string

// Store is the database.
type Store struct {
	DB  *pgxpool.Pool
	Now func() time.Time
}

// Problem is an answer to a request that can not be done, and why.
type Problem struct {
	Status     int
	Code, Text string
}

func (p Problem) Error() string { return p.Text }

var errNoTrip = Problem{404, "no_trip", "There is no such trip."}

// Open connects and makes the tables.
func Open(ctx context.Context, dsn string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = max(cfg.MaxConns, 8)
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203871);\n"+schema+"\nCOMMIT;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("making the tables: %w", err)
	}
	return &Store{DB: db, Now: time.Now}, nil
}

func (s *Store) Close() { s.DB.Close() }

type reader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Sent is a trip as billing sends it. A trip with an older version than the one kept is
// left alone.
type Sent struct {
	way.Trip
	Version int64 `json:"version,omitempty"`
}

// Case is a trip with all that is known.
type Case struct {
	Trip    way.Trip    `json:"trip"`
	Version int64       `json:"version"`
	Veteran way.Veteran `json:"veteran"`
	Stay    way.Stay    `json:"stay"`
	Events  []Line      `json:"events"`
	Answer  way.Answer  `json:"answer"`
	stage   string
	may     string
	first   string
	active  bool
}

// Line is an event, perhaps one that was taken back.
type Line struct {
	way.Event
	BackBy string `json:"taken_back_by,omitempty"`
}

func (c *Case) look(now time.Time) {
	es := []way.Event{}
	for _, e := range c.Events {
		if e.BackBy == "" {
			es = append(es, e.Event)
		}
	}
	c.Answer = way.Look(&c.Trip, &c.Veteran, &c.Stay, es, now)
}

const cases = `SELECT t.body, t.version, t.stay, t.stage, t.may, t.first, t.active, coalesce(p.body, '{}'),
	coalesce((SELECT jsonb_agg(e.body || CASE WHEN e.back_by IS NULL THEN '{}' ELSE jsonb_build_object('taken_back_by', e.back_by) END ORDER BY e.line) FROM veterans.event e WHERE e.agency_id = t.agency_id AND e.trip_id = t.trip_id), '[]')
	FROM veterans.trip t LEFT JOIN veterans.person p USING (agency_id, patient_id) WHERE t.agency_id = $1 AND `

func (s *Store) read(ctx context.Context, db reader, where string, args ...any) ([]*Case, error) {
	rows, err := db.Query(ctx, cases+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out, now := []*Case{}, s.Now()
	for rows.Next() {
		var trip, stay, person, events []byte
		c := &Case{}
		if err := rows.Scan(&trip, &c.Version, &stay, &c.stage, &c.may, &c.first, &c.active, &person, &events); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal(trip, &c.Trip), json.Unmarshal(stay, &c.Stay), json.Unmarshal(person, &c.Veteran), json.Unmarshal(events, &c.Events)); err != nil {
			return nil, err
		}
		c.look(now)
		out = append(out, c)
	}
	return out, rows.Err()
}

// job is one change to one agency's trips, alone.
type job struct {
	ctx    context.Context
	s      *Store
	tx     pgx.Tx
	agency string
	by     string
}

func (s *Store) change(ctx context.Context, agency, by string, do func(*job) error) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // after a commit this does nothing
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('veterans ' || $1, 0))", agency); err != nil {
		return err
	}
	if err := do(&job{ctx, s, tx, agency, by}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (j *job) log(about, what string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = j.tx.Exec(j.ctx, "INSERT INTO veterans.log (agency_id, about, what, detail, by, at) VALUES ($1, $2, $3, $4, $5, $6)", j.agency, about, what, b, j.by, j.s.Now())
	return err
}

// News is one line for the other parts. It is written when one of its answers changes.
type News struct {
	Seq      int64  `json:"seq"`
	TripID   string `json:"trip_id"`
	Stage    string `json:"stage"`
	MayBill  string `json:"may_bill"`
	Why      string `json:"why"`
	First    string `json:"first"`
	FirstWhy string `json:"first_why"`
	At       string `json:"at"`
}

func news(c *Case, seq int64, now time.Time) News {
	a := &c.Answer
	return News{seq, c.Trip.TripID, a.Stage, a.Bill.May, a.Bill.Why, a.Order.First, a.Order.Why, now.UTC().Format(time.RFC3339)}
}

// settle writes down where trips stand, and tells the other parts what changed.
func (j *job) settle(cs []*Case) error {
	for _, c := range cs {
		a := &c.Answer
		active := a.Stage != "none" && a.Stage != "unasked" && a.Stage != "finished" && (a.Stage != "paid" || len(a.Tasks) > 0)
		if c.stage == a.Stage && c.may == a.Bill.May && c.first == a.Order.First && c.active == active {
			continue
		}
		if _, err := j.tx.Exec(j.ctx, "UPDATE veterans.trip SET stage = $3, may = $4, first = $5, active = $6 WHERE agency_id = $1 AND trip_id = $2", j.agency, c.Trip.TripID, a.Stage, a.Bill.May, a.Order.First, active); err != nil {
			return err
		}
		// A trip that never had anything to do with VA is no news.
		if (c.may != "" || a.Stage != "none" && a.Stage != "unasked") && (c.stage != a.Stage || c.may != a.Bill.May || c.first != a.Order.First) {
			var seq int64
			if err := j.tx.QueryRow(j.ctx, "SELECT coalesce(max(seq), 0) + 1 FROM veterans.news WHERE agency_id = $1", j.agency).Scan(&seq); err != nil {
				return err
			}
			b, err := json.Marshal(news(c, seq, j.s.Now()))
			if err != nil {
				return err
			}
			if _, err := j.tx.Exec(j.ctx, "INSERT INTO veterans.news VALUES ($1, $2, $3)", j.agency, seq, b); err != nil {
				return err
			}
		}
		c.stage, c.may, c.first, c.active = a.Stage, a.Bill.May, a.Order.First, active
	}
	return nil
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	var p, q any
	return json.Unmarshal(x, &p) == nil && json.Unmarshal(y, &q) == nil && reflect.DeepEqual(p, q)
}

func key(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// Put takes trips. Sending one again changes only what is new in it.
func (s *Store) Put(ctx context.Context, agency string, ts []Sent, by string) ([]News, error) {
	seen := map[string]bool{}
	for i := range ts {
		ts[i].AgencyID = agency
		if err := ts[i].Check(); err != nil {
			return nil, fmt.Errorf("trip %d (%.64q): %w", i+1, ts[i].TripID, err)
		}
		if ts[i].Version < 0 {
			return nil, way.Refused("version is below zero")
		}
		if seen[ts[i].TripID] {
			return nil, way.Refused("trip " + ts[i].TripID + " is there twice")
		}
		seen[ts[i].TripID] = true
	}
	var out []News
	err := s.change(ctx, agency, by, func(j *job) error {
		out = []News{}
		for i := range ts {
			t := &ts[i]
			was, err := s.read(ctx, j.tx, "t.trip_id = $2", agency, t.TripID)
			if err != nil {
				return err
			}
			if len(was) == 1 && (t.Version < was[0].Version || same(was[0].Trip, t.Trip)) {
				out = append(out, news(was[0], 0, s.Now()))
				continue
			}
			b, err := json.Marshal(t.Trip)
			if err != nil {
				return err
			}
			if _, err := j.tx.Exec(ctx, `INSERT INTO veterans.trip (agency_id, trip_id, patient_id, version, day, name_key, body, active, stage, may, first) VALUES ($1, $2, $3, $4, $5, $6, $7, false, '', '', '')
				ON CONFLICT (agency_id, trip_id) DO UPDATE SET patient_id = $3, version = $4, day = $5, name_key = $6, body = $7`,
				agency, t.TripID, t.PatientID, t.Version, t.Day(), key(t.LastName+", "+t.FirstName), b); err != nil {
				return err
			}
			c, err := s.read(ctx, j.tx, "t.trip_id = $2", agency, t.TripID)
			if err != nil {
				return err
			}
			if err := j.settle(c); err != nil {
				return err
			}
			if len(was) == 1 {
				if err := j.log("trip "+t.TripID, "trip_changed", t); err != nil {
					return err
				}
			}
			out = append(out, news(c[0], 0, s.Now()))
		}
		return nil
	})
	return out, err
}

// Trip gives one trip with all that is known.
func (s *Store) Trip(ctx context.Context, agency, trip string) (*Case, error) {
	c, err := s.read(ctx, s.DB, "t.trip_id = $2", agency, trip)
	if err != nil {
		return nil, err
	}
	if len(c) == 0 {
		return nil, errNoTrip
	}
	return c[0], nil
}

// Person keeps what is known of a person at VA. Every trip of the person is looked at again.
func (s *Store) Person(ctx context.Context, agency, patient string, v *way.Veteran, by string) ([]News, error) {
	if err := v.Check(); err != nil {
		return nil, err
	}
	var out []News
	err := s.change(ctx, agency, by, func(j *job) error {
		out = []News{}
		var n int
		if err := j.tx.QueryRow(ctx, "SELECT count(*) FROM veterans.trip WHERE agency_id = $1 AND patient_id = $2", agency, patient).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return Problem{404, "no_patient", "No trip of this patient is here."}
		}
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if _, err := j.tx.Exec(ctx, "INSERT INTO veterans.person VALUES ($1, $2, $3, $4, $5) ON CONFLICT (agency_id, patient_id) DO UPDATE SET body = $3, by = $4, at = $5", agency, patient, b, by, s.Now()); err != nil {
			return err
		}
		if err := j.log("patient "+patient, "facts", v); err != nil {
			return err
		}
		cs, err := s.read(ctx, j.tx, "t.patient_id = $2 ORDER BY t.day, t.trip_id", agency, patient)
		if err != nil {
			return err
		}
		if err := j.settle(cs); err != nil {
			return err
		}
		for _, c := range cs {
			out = append(out, news(c, 0, s.Now()))
		}
		return nil
	})
	return out, err
}

func (s *Store) touch(ctx context.Context, agency, trip, by string, do func(*job, *Case) error) (*Case, error) {
	var out *Case
	err := s.change(ctx, agency, by, func(j *job) error {
		cs, err := s.read(ctx, j.tx, "t.trip_id = $2", agency, trip)
		if err != nil {
			return err
		}
		if len(cs) == 0 {
			return errNoTrip
		}
		if err := do(j, cs[0]); err != nil {
			return err
		}
		if cs, err = s.read(ctx, j.tx, "t.trip_id = $2", agency, trip); err != nil {
			return err
		}
		out = cs[0]
		return j.settle(cs)
	})
	return out, err
}

// Stay keeps what is known of the hospital's side of a trip.
func (s *Store) Stay(ctx context.Context, agency, trip string, y *way.Stay, by string) (*Case, error) {
	if err := y.Check(); err != nil {
		return nil, err
	}
	return s.touch(ctx, agency, trip, by, func(j *job, c *Case) error {
		if y.LeftOn != "" && y.LeftOn < c.Trip.Day() {
			return way.Refused("the patient can not have left the hospital before the trip")
		}
		b, err := json.Marshal(y)
		if err != nil {
			return err
		}
		if _, err := j.tx.Exec(ctx, "UPDATE veterans.trip SET stay = $3 WHERE agency_id = $1 AND trip_id = $2", agency, trip, b); err != nil {
			return err
		}
		return j.log("trip "+trip, "stay", y)
	})
}

// Event writes down one thing that happened with VA.
func (s *Store) Event(ctx context.Context, agency, trip string, e *way.Event, by string) (*Case, error) {
	if err := e.Check(); err != nil {
		return nil, err
	}
	given := e.EventID != ""
	if !given {
		b := make([]byte, 5)
		rand.Read(b) //nolint:errcheck // it never fails
		e.EventID = "E-" + strings.ToUpper(hex.EncodeToString(b))
	}
	e.By, e.WrittenAt = by, s.Now().UTC().Format(time.RFC3339)
	return s.touch(ctx, agency, trip, by, func(j *job, c *Case) error {
		for _, l := range c.Events {
			if l.EventID != e.EventID {
				continue
			}
			w, x := l.Event, *e
			w.By, w.WrittenAt, x.By, x.WrittenAt = "", "", "", ""
			if w != x || l.BackBy != "" {
				return Problem{409, "event_exists", "There is another entry with this number."}
			}
			return nil
		}
		on := e.On[:10]
		if on < c.Trip.Day() {
			return way.Refused("that is before the trip")
		}
		if at, err := time.Parse(time.RFC3339, e.On); on > way.Add(s.Now().UTC().Format(way.Day), 1) || err == nil && at.After(s.Now().Add(5*time.Minute)) {
			return way.Refused("that day is still to come")
		}
		has := func(kind string) bool {
			return slices.ContainsFunc(c.Events, func(l Line) bool { return l.Kind == kind && l.BackBy == "" })
		}
		switch e.Kind {
		case "asked", "paid", "refused":
			if !has("claim") {
				return Problem{409, "no_claim", "Write down first when the claim went to VA."}
			}
		case "answered":
			if !has("asked") {
				return Problem{409, "not_asked", "Nobody wrote down that VA asked for something."}
			}
		case "refunded":
			if !has("paid") {
				return Problem{409, "not_paid", "There is no payment to send back."}
			}
		case "review":
			if !has("paid") && !has("refused") {
				return Problem{409, "no_decision", "VA has decided nothing yet."}
			}
			if e.Review == "higher" && slices.ContainsFunc(c.Events, func(l Line) bool {
				return l.BackBy == "" && l.Kind == "review" && (l.Review == "higher" || l.Review == "board")
			}) {
				return Problem{409, "no_second_review", "VA gives no higher-level review after another one, or after an appeal to the Board."}
			}
		}
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if _, err := j.tx.Exec(ctx, "INSERT INTO veterans.event (agency_id, trip_id, event_id, body) VALUES ($1, $2, $3, $4)", agency, trip, e.EventID, b); err != nil {
			return err
		}
		return j.log("trip "+trip, e.Kind, e)
	})
}

// TakeBack strikes an entry that was a mistake.
func (s *Store) TakeBack(ctx context.Context, agency, trip, event, by string) (*Case, error) {
	return s.touch(ctx, agency, trip, by, func(j *job, c *Case) error {
		tag, err := j.tx.Exec(ctx, "UPDATE veterans.event SET back_by = $4, back_at = $5 WHERE agency_id = $1 AND trip_id = $2 AND event_id = $3 AND back_by IS NULL", agency, trip, event, by, s.Now())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			if slices.ContainsFunc(c.Events, func(l Line) bool { return l.EventID == event }) {
				return nil
			}
			return Problem{404, "no_event", "There is no such entry."}
		}
		return j.log("trip "+trip, "taken_back", map[string]string{"event_id": event})
	})
}

// Row is a trip in a list.
type Row struct {
	TripID  string     `json:"trip_id"`
	Name    string     `json:"name"`
	Day     string     `json:"day"`
	Stage   string     `json:"stage"`
	MayBill string     `json:"may_bill"`
	Charge  int64      `json:"charge_cents"`
	Expect  int64      `json:"expect_cents"`
	Paid    int64      `json:"paid_cents"`
	Tasks   []way.Task `json:"tasks"`
}

func row(c *Case) Row {
	r := Row{TripID: c.Trip.TripID, Name: strings.TrimSuffix(c.Trip.LastName+", "+c.Trip.FirstName, ", "), Day: c.Trip.Day(), Stage: c.Answer.Stage, MayBill: c.Answer.Bill.May, Charge: c.Trip.ChargeCents, Expect: c.Answer.Expect, Tasks: c.Answer.Tasks}
	for _, e := range c.Events {
		if e.BackBy == "" && e.Kind == "paid" {
			r.Paid = e.Cents
		} else if e.BackBy == "" && e.Kind == "refunded" {
			r.Paid = 0
		}
	}
	return r
}

// Board is everything somebody has to do, the first last day first.
type Board struct {
	Today  string           `json:"today"`
	Do     []Row            `json:"do"`
	Total  int              `json:"total"` // trips with something to do; do holds the first 500
	Stages map[string]int   `json:"stages"`
	Open   int64            `json:"open_cents"` // what VA may still pay
	Paid   map[string]int64 `json:"paid_cents"` // what it paid, by year of the payment
}

// Zone is where the agencies are, for the day on the page.
var Zone = func() *time.Location {
	z, err := time.LoadLocation("America/Chicago")
	if err != nil {
		return time.UTC
	}
	return z
}()

// Board gives what there is to do.
func (s *Store) Board(ctx context.Context, agency string) (*Board, error) {
	b := &Board{Today: s.Now().In(Zone).Format(way.Day), Do: []Row{}, Stages: map[string]int{}, Paid: map[string]int64{}}
	cs, err := s.read(ctx, s.DB, "t.active", agency)
	if err != nil {
		return nil, err
	}
	for _, c := range cs {
		if c.Answer.Stage != "paid" {
			b.Open += c.Answer.Expect
		}
		if len(c.Answer.Tasks) > 0 {
			b.Do = append(b.Do, row(c))
		}
	}
	slices.SortStableFunc(b.Do, func(x, y Row) int { return strings.Compare(x.Tasks[0].By+x.TripID, y.Tasks[0].By+y.TripID) })
	b.Total = len(b.Do)
	b.Do = b.Do[:min(len(b.Do), 500)]
	rows, err := s.DB.Query(ctx, "SELECT stage, count(*) FROM veterans.trip WHERE agency_id = $1 AND stage <> 'none' GROUP BY 1", agency)
	if err != nil {
		return nil, err
	}
	var k string
	var n int64
	if _, err := pgx.ForEachRow(rows, []any{&k, &n}, func() error { b.Stages[k] = int(n); return nil }); err != nil {
		return nil, err
	}
	// The newest payment of a trip says what VA has paid for it in all, unless it went back.
	rows, err = s.DB.Query(ctx, `SELECT left(body->>'on', 4), sum((body->>'cents')::bigint)::bigint FROM (
		SELECT DISTINCT ON (trip_id) body FROM veterans.event WHERE agency_id = $1 AND back_by IS NULL AND body->>'kind' IN ('paid', 'refunded') ORDER BY trip_id, body->>'on' DESC, line DESC) q
		WHERE body->>'kind' = 'paid' GROUP BY 1`, agency)
	if err != nil {
		return nil, err
	}
	_, err = pgx.ForEachRow(rows, []any{&k, &n}, func() error { b.Paid[k] = n; return nil })
	return b, err
}

// Find lists trips by stage and name or number, the newest first.
func (s *Store) Find(ctx context.Context, agency, stage, find string, limit int) ([]Row, int, error) {
	where, args := "($2 = '' AND (t.stage NOT IN ('none', 'unasked') OR $3 <> '') OR t.stage = $2) AND ($3 = '' OR t.trip_id = $4 OR t.name_key LIKE $3 || '%')", []any{agency, stage, like(key(find)), strings.TrimSpace(find)}
	var n int
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM veterans.trip t WHERE t.agency_id = $1 AND "+where, args...).Scan(&n); err != nil {
		return nil, 0, err
	}
	cs, err := s.read(ctx, s.DB, where+" ORDER BY t.day DESC, t.trip_id LIMIT $5", append(args, limit)...)
	if err != nil {
		return nil, 0, err
	}
	out := []Row{}
	for _, c := range cs {
		out = append(out, row(c))
	}
	return out, n, nil
}

func like(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// News gives the lines after one, in order.
func (s *Store) News(ctx context.Context, agency string, after int64) ([]News, error) {
	rows, err := s.DB.Query(ctx, "SELECT body FROM veterans.news WHERE agency_id = $1 AND seq > $2 ORDER BY seq LIMIT 1000", agency, after)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[News])
	if out == nil {
		out = []News{}
	}
	return out, err
}

// Agencies are those with trips here.
func (s *Store) Agencies(ctx context.Context) ([]string, error) {
	rows, err := s.DB.Query(ctx, "SELECT DISTINCT agency_id FROM veterans.trip ORDER BY 1")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Tick looks at every open trip again, because last days pass while nobody writes anything.
func (s *Store) Tick(ctx context.Context) error {
	as, err := s.Agencies(ctx)
	if err != nil {
		return err
	}
	for _, a := range as {
		if err := s.change(ctx, a, "the clock", func(j *job) error {
			cs, err := s.read(ctx, j.tx, "t.active ORDER BY t.trip_id", a)
			if err != nil {
				return err
			}
			return j.settle(cs)
		}); err != nil {
			return err
		}
	}
	return nil
}
