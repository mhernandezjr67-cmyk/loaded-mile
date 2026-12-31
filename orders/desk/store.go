// Package desk keeps facilities, their people and their orders, gets certifications signed, and chases the ones that are missing.
package desk

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	dice "math/rand/v2"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

// Problem is an answer for the person or program that asked.
type Problem struct {
	Status int
	Code   string
	Text   string
}

func (p *Problem) Error() string { return p.Text }

func bad(code, text string, a ...any) error {
	return &Problem{400, code, fmt.Sprintf(text, a...)}
}

func clash(code, text string, a ...any) error {
	return &Problem{409, code, fmt.Sprintf(text, a...)}
}

// The two answers for someone who may not.
var (
	ErrNotFound   = &Problem{404, "not_found", "There is nothing here, or you may not see it."}
	ErrNotAllowed = &Problem{403, "not_allowed", "You may not do this."}
)

// Migrate builds or updates the tables.
func Migrate(ctx context.Context, dsn string) error {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer c.Close(ctx) //nolint:errcheck // the statement below has its own answer
	h := sha256.Sum256([]byte(schema))
	want, have, there := hex.EncodeToString(h[:]), "", false
	if err := c.QueryRow(ctx, "SELECT to_regclass('orders.built') IS NOT NULL AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname='orders_app' AND pg_has_role(current_user, oid, 'SET'))").Scan(&there); err != nil {
		return err
	}
	if there {
		if err := c.QueryRow(ctx, "SELECT hash FROM orders.built").Scan(&have); err == nil && have == want {
			return nil
		}
	}
	for try := 1; ; try++ {
		_, err = c.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203166);\n"+schema+"\nCREATE TABLE IF NOT EXISTS orders.built (one boolean PRIMARY KEY DEFAULT true CHECK (one), hash text NOT NULL);\n"+
			"INSERT INTO orders.built (hash) VALUES ('"+want+"') ON CONFLICT (one) DO UPDATE SET hash=excluded.hash;\nCOMMIT;")
		if err == nil || try == 200 || !roleClash(err) {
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

// roleClash is another program changing the same login role at the same moment.
// Roles belong to the whole server, so the lock on our own database does not keep it out.
func roleClash(err error) bool {
	var e *pgconn.PgError
	return errors.As(err, &e) && (e.Code == "42710" || e.Code == "23505" && (e.TableName == "pg_authid" || e.TableName == "pg_auth_members") ||
		e.Code == "XX000" && strings.HasPrefix(e.Message, "tuple concurrently"))
}

// Service is the running program.
type Service struct {
	DB    *pgxpool.Pool
	Clock func() time.Time
	Site  string // the address people open, for the links in mail

	Rounded atomic.Pointer[time.Time] // when the last round with dispatch began in which nothing went wrong
}

// Open connects with the limited role.
func Open(ctx context.Context, dsn string, clock func() time.Time) (*Service, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, "SET ROLE orders_app; SET search_path = orders; SET timezone = 'UTC'")
		return err
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Service{DB: db, Clock: clock}, db.Ping(ctx)
}

// Agency is one ambulance agency that takes orders here.
type Agency struct {
	ID         string     `json:"agency_id"`
	Name       string     `json:"name"`
	Timezone   string     `json:"timezone"`
	Phone      string     `json:"phone"`
	DispatchID string     `json:"dispatch_id"`
	Dispatcher string     `json:"dispatcher"`
	Notice     int        `json:"notice_minutes"`
	PlacesAt   *time.Time `json:"-"`
	Trouble    string     `json:"-"`
}

const agencyColumns = "agency_id, name, timezone, phone, dispatch_id, dispatcher, notice_minutes, places_at, trouble"

func scanAgency(row pgx.Row) (*Agency, error) {
	a := &Agency{}
	err := row.Scan(&a.ID, &a.Name, &a.Timezone, &a.Phone, &a.DispatchID, &a.Dispatcher, &a.Notice, &a.PlacesAt, &a.Trouble)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// Agency finds one.
func (s *Service) Agency(ctx context.Context, id string) (*Agency, error) {
	return scanAgency(s.DB.QueryRow(ctx, "SELECT "+agencyColumns+" FROM agencies WHERE agency_id=$1", id))
}

// Agencies lists every agency by name.
func (s *Service) Agencies(ctx context.Context) ([]*Agency, error) {
	rows, err := s.DB.Query(ctx, "SELECT "+agencyColumns+" FROM agencies ORDER BY name, agency_id")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Agency, error) { return scanAgency(r) })
}

var idForm = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// PutAgency starts an agency, or corrects one. dispatcher and notice_minutes that are left out stay as they are.
func (s *Service) PutAgency(ctx context.Context, a Agency) error {
	if a.Timezone == "" {
		a.Timezone = "America/Chicago"
	}
	if _, err := time.LoadLocation(a.Timezone); err != nil || a.Timezone == "Local" {
		return bad("bad_timezone", "Unknown time zone %q.", a.Timezone)
	}
	if !idForm.MatchString(a.ID) || !text(a.Name, 1, 200) || !text(a.Phone, 3, 40) || !text(a.DispatchID, 0, 64) || !text(a.Dispatcher, 0, 64) || a.Notice < 0 || a.Notice > 10080 {
		return bad("bad_agency", "An agency needs an ID of letters, digits, - or _, a name, and the phone number for rides that cannot wait.")
	}
	_, err := s.DB.Exec(ctx, `INSERT INTO agencies (agency_id, name, timezone, phone, dispatch_id, dispatcher, notice_minutes) VALUES ($1,$2,$3,$4,coalesce(nullif($5,''),$1),$6,coalesce(nullif($7::int,0),60))
		ON CONFLICT (agency_id) DO UPDATE SET name=excluded.name, timezone=excluded.timezone, phone=excluded.phone, dispatch_id=CASE WHEN $5='' THEN agencies.dispatch_id ELSE $5 END,
		dispatcher=CASE WHEN $6='' THEN agencies.dispatcher ELSE $6 END, notice_minutes=CASE WHEN $7::int=0 THEN agencies.notice_minutes ELSE $7 END`, a.ID, strings.TrimSpace(a.Name), a.Timezone, strings.TrimSpace(a.Phone), a.DispatchID, a.Dispatcher, a.Notice)
	return err
}

// text says whether words can be kept: some, not too many, and only letters the database takes.
func text(s string, least, most int) bool {
	n := utf8.RuneCountInString(strings.TrimSpace(s))
	return n >= least && utf8.RuneCountInString(s) <= most && utf8.ValidString(s) && !strings.Contains(s, "\x00")
}

// Tx is one database transaction that can see one agency.
type Tx struct {
	pgx.Tx
	ctx    context.Context
	Agency *Agency
	Now    time.Time // at the agency
	site   string
}

// In runs f for one agency. An error undoes everything f did.
func (s *Service) In(ctx context.Context, agency string, f func(*Tx) error) error {
	for try := 1; ; try++ {
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('orders.agency_id', $1, true)", agency); err != nil {
				return err
			}
			a, err := scanAgency(tx.QueryRow(ctx, "SELECT "+agencyColumns+" FROM agencies WHERE agency_id=$1", agency))
			if err != nil {
				return err
			}
			loc, err := time.LoadLocation(a.Timezone)
			if err != nil {
				return err
			}
			return f(&Tx{Tx: tx, ctx: ctx, Agency: a, Now: s.Clock().In(loc), site: strings.TrimRight(s.Site, "/")})
		})
		var pg *pgconn.PgError
		if try < 5 && errors.As(err, &pg) && (pg.Code == "40P01" || pg.Code == "40001") {
			continue
		}
		return err
	}
}

func (t *Tx) exec(sql string, a ...any) error { _, err := t.Exec(t.ctx, sql, a...); return err }

// log writes down who did what. facility is empty for what only the office sees.
func (t *Tx) log(facility, who, what, about string) error {
	return t.exec("INSERT INTO log (agency_id, facility_id, at, who, what, about) VALUES ($1,$2,$3,$4,$5,$6)", t.Agency.ID, facility, t.Now, who, what, about)
}

// tell puts a message for another part, or mail for a person, in the outbox. The same id twice is one message.
func (t *Tx) tell(id, kind string, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return t.exec("INSERT INTO outbox (agency_id, event_id, type, body, at) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING", t.Agency.ID, id, kind, b, t.Now)
}

// lock makes everybody else who changes this agency's orders wait.
func (t *Tx) lock() error {
	return t.exec("SELECT pg_advisory_xact_lock(hashtextextended('orders ' || $1, 0))", t.Agency.ID)
}

// one reads a single row, and says whether there was one.
func (t *Tx) one(sql string, a []any, to ...any) (bool, error) {
	err := t.QueryRow(t.ctx, sql, a...).Scan(to...)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func hash(b []byte) []byte { h := sha256.Sum256(b); return h[:] }

func newID(prefix string) string {
	b := make([]byte, 10)
	rand.Read(b) //nolint:errcheck // it never fails
	return prefix + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}
