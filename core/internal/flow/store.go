// Package flow is the heart of billing: it holds trips, moves them from stage
// to stage, and asks a person only when a rule cannot decide.
package flow

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	dice "math/rand/v2"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

// Problem is an error that is safe to show. Code is a stable name.
type Problem struct {
	Status int    `json:"-"`
	Code   string `json:"error"`
	Text   string `json:"message"`
}

func (p *Problem) Error() string { return p.Text }

func bad(code, text string, a ...any) error { return &Problem{400, code, fmt.Sprintf(text, a...)} }
func conflict(code, text string, a ...any) error {
	return &Problem{409, code, fmt.Sprintf(text, a...)}
}
func forbidden(code, text string) error { return &Problem{403, code, text} }
func notFound(what string) error        { return &Problem{404, "not_found", "No such " + what + "."} }

func isNotFound(err error) bool {
	var p *Problem
	return errors.As(err, &p) && p.Status == 404
}

// Service is the whole of core.
type Service struct {
	DB   *pgxpool.Pool
	Now  func() time.Time // business time; tests can run it fast
	Out  Partners         // outside services
	Tune Tune
	down breaker
	rest rests
}

// Tune holds the real-time limits that crash safety rests on.
type Tune struct {
	Lease  time.Duration // how long a worker may hold a trip while it waits for an outside service
	Send   time.Duration // longest a send may take; must be well under Lease
	Margin time.Duration // extra time before "not received" is believed
	Cool   time.Duration // how long to leave a service alone after it goes down
}

// DefaultTune suits normal running.
var DefaultTune = Tune{Lease: 2 * time.Minute, Send: 30 * time.Second, Margin: 2 * time.Minute, Cool: time.Minute}

// Migrate builds or updates the database. It needs an owner login.
func Migrate(ctx context.Context, dsn string) error {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer c.Close(ctx)
	// The program may be at work in these tables. We hold some and wait for others,
	// and so may it. PostgreSQL breaks such a knot after a second by stopping either
	// side, so we let go much sooner than that and start over. Live work never loses.
	// Nearly all work begins by reading its agency, so holding that table first makes
	// new work wait its turn instead of tangling.
	const first = `
DO $$ BEGIN IF to_regclass('core.agencies') IS NOT NULL THEN LOCK TABLE core.agencies IN ACCESS EXCLUSIVE MODE; END IF; END $$;
`
	for try := 1; ; try++ {
		_, err = c.Exec(ctx, "BEGIN; SET LOCAL lock_timeout = 0; SELECT pg_advisory_xact_lock(7203112); SET LOCAL lock_timeout = '250ms';"+first+schema+"\nCOMMIT;")
		var pg *pgconn.PgError
		if err == nil || try == 200 || !errors.As(err, &pg) || pg.Code != "55P03" && pg.Code != "40P01" && !roleClash(pg) {
			return err
		}
		if _, err := c.Exec(ctx, "ROLLBACK"); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50*time.Millisecond + dice.N(150*time.Millisecond)):
		}
	}
}

// roleClash is another program making the same login role at the same moment.
// Roles belong to the whole server, so the lock on our own database does not help.
func roleClash(e *pgconn.PgError) bool {
	return e.Code == "42710" || e.Code == "23505" && (e.TableName == "pg_authid" || e.TableName == "pg_auth_members") ||
		e.Code == "XX000" && strings.HasPrefix(e.Message, "tuple concurrently")
}

// Open connects with the limited role, so agency separation and the locked
// audit log apply to everything the program does.
func Open(ctx context.Context, dsn string) (*Service, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, "SET ROLE core_app; SET search_path = core; SET timezone = 'UTC'")
		return err
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Service{DB: db, Now: time.Now, Tune: DefaultTune}, db.Ping(ctx)
}

// Agency is one ambulance service.
type Agency struct {
	ID, Name, Timezone, NPI string
	Prices                  map[string]int64
	Plans                   []Plan   // what its contracts say
	ALS, BLS                []string // the skills its State reserves for ALS staff, and those it does not
}

// Tx is one database transaction that can see one agency.
type Tx struct {
	pgx.Tx
	ctx    context.Context
	svc    *Service
	Agency Agency
	Now    time.Time // local time at the agency
	Today  time.Time // that day, at midnight UTC, the way dates are stored
}

// In runs f for one agency. An error undoes everything f did. If two of them
// deadlock, PostgreSQL undoes one and we run it again, so f must not change
// anything outside the database.
func (s *Service) In(ctx context.Context, agencyID string, f func(*Tx) error) error {
	for try := 1; ; try++ {
		err := s.in(ctx, agencyID, f)
		var pg *pgconn.PgError
		if try < 4 && errors.As(err, &pg) && (pg.Code == "40P01" || pg.Code == "40001") {
			continue
		}
		return err
	}
}

func (s *Service) in(ctx context.Context, agencyID string, f func(*Tx) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		t := &Tx{Tx: tx, ctx: ctx, svc: s}
		a := &t.Agency
		var prices, als, bls, plans []byte
		// One round trip: name the agency for row security and read its settings.
		err := tx.QueryRow(ctx, `SELECT a.agency_id, a.name, a.timezone, a.npi, a.prices_cents, a.als_procedures, a.bls_procedures, a.plans
			FROM (SELECT set_config('app.agency_id', $1, true)) x, agencies a WHERE a.agency_id = $1`, agencyID).
			Scan(&a.ID, &a.Name, &a.Timezone, &a.NPI, &prices, &als, &bls, &plans)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("agency")
		}
		if err != nil {
			return err
		}
		loc, err := time.LoadLocation(a.Timezone)
		if err := errors.Join(err, json.Unmarshal(prices, &a.Prices), json.Unmarshal(als, &a.ALS), json.Unmarshal(bls, &a.BLS), json.Unmarshal(plans, &a.Plans)); err != nil {
			return err
		}
		t.Now = s.Now().In(loc)
		t.Today = time.Date(t.Now.Year(), t.Now.Month(), t.Now.Day(), 0, 0, 0, 0, time.UTC)
		return f(t)
	})
}

// AgencyIDs lists every agency, for the worker.
func (s *Service) AgencyIDs(ctx context.Context) ([]string, error) {
	rows, err := s.DB.Query(ctx, "SELECT agency_id FROM agencies ORDER BY agency_id")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (t *Tx) exec(sql string, args ...any) error {
	_, err := t.Exec(t.ctx, sql, args...)
	return err
}

func collect[T any](t *Tx, into *[]T, sql string, args ...any) error {
	rows, err := t.Query(t.ctx, sql, args...)
	if err != nil {
		return err
	}
	*into, err = pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	return err
}

func (t *Tx) audit(trip, who, action string, detail any) error {
	j, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	return t.exec(`INSERT INTO audit_log (at, agency_id, trip_id, who, action, detail) VALUES ($1,$2,$3,$4,$5,$6)`,
		t.Now, t.Agency.ID, trip, who, action, j)
}

// emit queues an event for other parts of the system.
func (t *Tx) emit(trip, typ string, extra map[string]any) error {
	id := NewID("evt")
	body := map[string]any{"event_id": id, "type": typ, "agency_id": t.Agency.ID, "trip_id": trip, "date": t.Today.Format(time.DateOnly)}
	for k, v := range extra {
		body[k] = v
	}
	j, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return t.exec(`INSERT INTO outbox (event_id, agency_id, trip_id, type, body, created_at) VALUES ($1,$2,$3,$4,$5,$6)`,
		id, t.Agency.ID, trip, typ, j, t.Now)
}

const plainLetters = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func randomLetters(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	for i := range b {
		b[i] = plainLetters[b[i]&31]
	}
	return string(b)
}

// NewID makes an ID such as "evt_7KQ2...".
func NewID(prefix string) string { return prefix + "_" + randomLetters(20) }

func hash(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }

// Events lists what other systems have not picked up yet, oldest first.
func (s *Service) Events(ctx context.Context, agencyID string, limit int) (out []json.RawMessage, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		rows, err := t.Query(ctx, "SELECT body FROM outbox WHERE agency_id=$1 AND acked_at IS NULL ORDER BY seq LIMIT $2", agencyID, limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
		return err
	})
	return
}

// Ack marks an event as picked up. Doing it twice is fine.
func (s *Service) Ack(ctx context.Context, agencyID, eventID string) error {
	return s.In(ctx, agencyID, func(t *Tx) error {
		tag, err := t.Exec(ctx, "UPDATE outbox SET acked_at = coalesce(acked_at, $3) WHERE agency_id=$1 AND event_id=$2", agencyID, eventID, t.Now)
		if err == nil && tag.RowsAffected() == 0 {
			return notFound("event")
		}
		return err
	})
}

// Dollars writes cents as $1,234.56.
func Dollars(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	s := fmt.Sprint(c / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, s, c%100)
}

func oneOf(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}

func words(s string) string { return strings.ReplaceAll(s, "_", " ") }

// ExamplePrices are made up.
var ExamplePrices = map[string]int64{"A0425": 2200, "A0426": 110000, "A0427": 165000, "A0428": 87500, "A0429": 115000, "A0433": 195000, "A0434": 230000}

// SetSkills replaces one of an agency's two lists of procedures: "als" for
// those its State reserves for ALS staff, "bls" for the rest.
func (s *Service) SetSkills(ctx context.Context, id, list string, names []string) error {
	column := map[string]string{"als": "als_procedures", "bls": "bls_procedures"}[list]
	if column == "" {
		return bad("bad_value", "The list is als or bls.")
	}
	for i, n := range names {
		if skill(n) == "" {
			return bad("bad_value", "Name %d is empty.", i+1)
		}
	}
	raw, _ := json.Marshal(names)
	tag, err := s.DB.Exec(ctx, "UPDATE agencies SET "+column+"=$2 WHERE agency_id=$1", id, raw)
	if err == nil && tag.RowsAffected() == 0 {
		return notFound("agency")
	}
	return err
}

// AddAgency adds an ambulance service.
func (s *Service) AddAgency(ctx context.Context, id, name, npi string, prices map[string]int64, als []string) error {
	p, _ := json.Marshal(prices)
	a, _ := json.Marshal(als)
	_, err := s.DB.Exec(ctx, "INSERT INTO agencies (agency_id, name, npi, prices_cents, als_procedures) VALUES ($1,$2,$3,$4,$5)", id, name, npi, p, a)
	return err
}
