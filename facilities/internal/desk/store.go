// Package desk keeps what hospitals, nursing homes and hospices owe an ambulance
// agency: the trips, the contracts, the invoices, the disputes and the payments.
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
	"slices"
	"strings"
	"time"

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

func bad(code, text string, a ...any) error { return &Problem{400, code, fmt.Sprintf(text, a...)} }
func clash(code, text string, a ...any) error {
	return &Problem{409, code, fmt.Sprintf(text, a...)}
}

// ErrNotFound is also the answer for something that belongs to another agency,
// so nobody can learn that it exists.
var ErrNotFound = &Problem{404, "not_found", "There is nothing here by that name."}

// ErrNotAllowed is for a person whose role does not reach this far.
var ErrNotAllowed = &Problem{403, "not_allowed", "Your role does not allow that."}

// Migrate builds or updates the tables. When they are as this version wants them it only looks:
// building takes every table for itself for a moment, and a backup that is running would hold up the start.
func Migrate(ctx context.Context, dsn string) error {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer c.Close(ctx) //nolint:errcheck // the statement below has its own answer
	h := sha256.Sum256([]byte(schema))
	want, have := hex.EncodeToString(h[:]), ""
	there := false
	if err := c.QueryRow(ctx, "SELECT to_regclass('facilities.built') IS NOT NULL AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname='facilities_app' AND pg_has_role(current_user, oid, 'SET'))").Scan(&there); err != nil {
		return err
	}
	if there {
		if err := c.QueryRow(ctx, "SELECT hash FROM facilities.built").Scan(&have); err == nil && have == want {
			return nil
		}
	}
	for try := 1; ; try++ {
		_, err = c.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203157);\n"+schema+"\nCREATE TABLE IF NOT EXISTS facilities.built (one boolean PRIMARY KEY DEFAULT true CHECK (one), hash text NOT NULL);\n"+
			"INSERT INTO facilities.built (hash) VALUES ('"+want+"') ON CONFLICT (one) DO UPDATE SET hash=excluded.hash;\nCOMMIT;")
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
}

// Open connects with the limited role.
func Open(ctx context.Context, dsn string, clock func() time.Time) (*Service, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, "SET ROLE facilities_app; SET search_path = facilities; SET timezone = 'UTC'")
		return err
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Service{DB: db, Clock: clock}, db.Ping(ctx)
}

// Agency is one ambulance agency we bill for.
type Agency struct {
	ID            string `json:"agency_id"`
	Name          string `json:"name"`
	Timezone      string `json:"timezone"`
	RemitTo       string `json:"remit_to"` // where facilities send the money
	Phone         string `json:"phone"`
	BillEvery     string `json:"bill_every"` // week or month
	BilledThrough string `json:"billed_through"`
}

const agencyColumns = "agency_id, name, timezone, remit_to, phone, bill_every, billed_through::text"

func scanAgency(row pgx.Row) (*Agency, error) {
	a := &Agency{}
	err := row.Scan(&a.ID, &a.Name, &a.Timezone, &a.RemitTo, &a.Phone, &a.BillEvery, &a.BilledThrough)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// Agencies lists every agency by name.
func (s *Service) Agencies(ctx context.Context) ([]*Agency, error) {
	rows, err := s.DB.Query(ctx, "SELECT "+agencyColumns+" FROM agencies ORDER BY name")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Agency, error) { return scanAgency(r) })
}

// AddAgency starts an agency. Trips after a.BilledThrough go on its first invoices.
func (s *Service) AddAgency(ctx context.Context, a Agency) error {
	if a.Timezone == "" {
		a.Timezone = "America/Chicago"
	}
	if a.BillEvery == "" {
		a.BillEvery = "month"
	}
	if _, err := time.LoadLocation(a.Timezone); err != nil {
		return bad("bad_timezone", "Unknown time zone %q.", a.Timezone)
	}
	if !goodID(a.ID) || strings.TrimSpace(a.Name) == "" || !goodDay(a.BilledThrough) || !oneOf(a.BillEvery, "week", "month") {
		return bad("bad_agency", "An agency needs an ID of letters, digits, - or _, a name, the day it was billed through, and week or month.")
	}
	tag, err := s.DB.Exec(ctx, "INSERT INTO agencies (agency_id, name, timezone, remit_to, phone, bill_every, billed_through) VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING",
		a.ID, a.Name, a.Timezone, a.RemitTo, a.Phone, a.BillEvery, a.BilledThrough)
	if err == nil && tag.RowsAffected() == 0 {
		return clash("agency_exists", "There is already an agency %s.", a.ID)
	}
	return err
}

// PutAgency starts an agency, or corrects the name, the address, the phone number and the time zone of one
// that is here. How often it bills and the day it was billed through count only at the start.
func (s *Service) PutAgency(ctx context.Context, a Agency) error {
	old, err := s.Agency(ctx, a.ID)
	if errors.Is(err, ErrNotFound) {
		return s.AddAgency(ctx, a)
	}
	if err != nil {
		return err
	}
	if a.Timezone == "" {
		a.Timezone = old.Timezone
	}
	if _, err := time.LoadLocation(a.Timezone); err != nil {
		return bad("bad_timezone", "Unknown time zone %q.", a.Timezone)
	}
	if strings.TrimSpace(a.Name) == "" || !short(300, a.Name, a.RemitTo, a.Phone) {
		return bad("bad_agency", "An agency needs a name, and texts of at most 300 letters.")
	}
	_, err = s.DB.Exec(ctx, "UPDATE agencies SET name=$2, timezone=$3, remit_to=$4, phone=$5 WHERE agency_id=$1", a.ID, a.Name, a.Timezone, a.RemitTo, a.Phone)
	return err
}

// Tx is one database transaction that can see one agency.
type Tx struct {
	pgx.Tx
	ctx    context.Context
	Agency *Agency
	Now    time.Time // at the agency
	Today  string
}

// In runs f for one agency. An error undoes everything f did.
func (s *Service) In(ctx context.Context, agency string, f func(*Tx) error) error {
	for try := 1; ; try++ {
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('facilities.agency_id', $1, true)", agency); err != nil {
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
			now := s.Clock().In(loc)
			return f(&Tx{Tx: tx, ctx: ctx, Agency: a, Now: now, Today: now.Format(time.DateOnly)})
		})
		var pg *pgconn.PgError
		if try < 5 && errors.As(err, &pg) && (pg.Code == "40P01" || pg.Code == "40001") {
			continue
		}
		return err
	}
}

func (t *Tx) exec(sql string, a ...any) error { _, err := t.Exec(t.ctx, sql, a...); return err }

// one reads a single row, and says whether there was one.
func (t *Tx) one(sql string, a []any, to ...any) (bool, error) {
	err := t.QueryRow(t.ctx, sql, a...).Scan(to...)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func rowsOf[T any](t *Tx, sql string, a ...any) ([]T, error) {
	rows, err := t.Query(t.ctx, sql, a...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if out == nil {
		out = []T{}
	}
	return out, err
}

func (t *Tx) log(who, what, about string, detail any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	return t.exec("INSERT INTO log (agency_id, at, who, what, about, detail) VALUES ($1,$2,$3,$4,$5,$6)", t.Agency.ID, t.Now, who, what, about, mustJSON(detail))
}

// tell leaves a message for another part or for a person. The same id is one message.
func (t *Tx) tell(id, typ string, body any) error {
	return t.exec("INSERT INTO outbox (agency_id, event_id, type, body, at) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING", t.Agency.ID, id, typ, mustJSON(body), t.Now)
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // plain data always turns into JSON
	}
	return b
}

func newID(prefix string) string {
	b := make([]byte, 15)
	rand.Read(b)
	return prefix + "_" + strings.ToLower(base32.StdEncoding.EncodeToString(b))
}

func hash(b []byte) []byte { h := sha256.Sum256(b); return h[:] }

func goodID(s string) bool {
	return s != "" && len(s) <= 64 && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) < 0
}

func goodDay(s string) bool {
	d, err := time.Parse(time.DateOnly, s)
	return err == nil && d.Year() > 1999
}

func addDays(day string, n int) string {
	d, _ := time.Parse(time.DateOnly, day)
	return d.AddDate(0, 0, n).Format(time.DateOnly)
}

// Dollars writes cents for people.
func Dollars(c int64) string {
	s := ""
	if c < 0 {
		s, c = "-", -c
	}
	d := fmt.Sprint(c / 100)
	for i := len(d) - 3; i > 0; i -= 3 {
		d = d[:i] + "," + d[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", s, d, c%100)
}

func oneOf(s string, list ...string) bool { return slices.Contains(list, s) }

// Agency reads one agency.
func (s *Service) Agency(ctx context.Context, id string) (*Agency, error) {
	return scanAgency(s.DB.QueryRow(ctx, "SELECT "+agencyColumns+" FROM agencies WHERE agency_id=$1", id))
}
