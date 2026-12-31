// Package books keeps the billing company's side with its ambulance agencies:
// what each agency may see, its monthly statement, and our own invoices to it.
package books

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
	if err := c.QueryRow(ctx, "SELECT to_regclass('clients.built') IS NOT NULL AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname='clients_app' AND pg_has_role(current_user, oid, 'SET'))").Scan(&there); err != nil {
		return err
	}
	if there {
		if err := c.QueryRow(ctx, "SELECT hash FROM clients.built").Scan(&have); err == nil && have == want {
			return nil
		}
	}
	for try := 1; ; try++ {
		_, err = c.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203155);\n"+schema+"\nCREATE TABLE IF NOT EXISTS clients.built (one boolean PRIMARY KEY DEFAULT true CHECK (one), hash text NOT NULL);\n"+
			"INSERT INTO clients.built (hash) VALUES ('"+want+"') ON CONFLICT (one) DO UPDATE SET hash=excluded.hash;\nCOMMIT;")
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
		_, err := c.Exec(ctx, "SET ROLE clients_app; SET search_path = clients; SET timezone = 'UTC'")
		return err
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Service{DB: db, Clock: clock}, db.Ping(ctx)
}

// Agency is one client.
type Agency struct {
	ID            string `json:"agency_id"`
	Name          string `json:"name"`
	Contact       string `json:"contact"`
	Email         string `json:"email"`
	Timezone      string `json:"timezone"`
	CloseDay      int    `json:"close_day"`
	ClosedThrough string `json:"closed_through"` // YYYY-MM
}

const agencyColumns = "agency_id, name, contact, email, timezone, close_day, to_char(closed_through,'YYYY-MM')"

func scanAgency(row pgx.Row) (*Agency, error) {
	a := &Agency{}
	err := row.Scan(&a.ID, &a.Name, &a.Contact, &a.Email, &a.Timezone, &a.CloseDay, &a.ClosedThrough)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// Agencies lists every client by name.
func (s *Service) Agencies(ctx context.Context) ([]*Agency, error) {
	rows, err := s.DB.Query(ctx, "SELECT "+agencyColumns+" FROM agencies ORDER BY name")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Agency, error) { return scanAgency(r) })
}

// AddAgency starts a client. first is the first month we will make a statement for.
func (s *Service) AddAgency(ctx context.Context, a Agency, first string) error {
	m, err := time.Parse("2006-01", first)
	if err != nil {
		return bad("bad_month", "The first month must be written YYYY-MM.")
	}
	if !goodID(a.ID) || strings.TrimSpace(a.Name) == "" {
		return bad("bad_agency", "An agency needs a name and an ID of letters, digits, - or _.")
	}
	if a.Timezone == "" {
		a.Timezone = "America/Chicago"
	}
	if _, err := time.LoadLocation(a.Timezone); err != nil {
		return bad("bad_timezone", "Unknown time zone %q.", a.Timezone)
	}
	if a.CloseDay == 0 {
		a.CloseDay = 5
	}
	if a.CloseDay < 1 || a.CloseDay > 28 {
		return bad("bad_close_day", "The closing day must be 1 to 28.")
	}
	tag, err := s.DB.Exec(ctx, "INSERT INTO agencies (agency_id, name, contact, email, timezone, close_day, closed_through) VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING",
		a.ID, a.Name, a.Contact, a.Email, a.Timezone, a.CloseDay, m.AddDate(0, -1, 0))
	if err == nil && tag.RowsAffected() == 0 {
		return clash("agency_exists", "There is already an agency %s.", a.ID)
	}
	return err
}

// PutAgency starts an agency, or corrects the name, the contact and the time zone of one that is here.
// closed_through counts only at the start: the month before the first one we account for.
func (s *Service) PutAgency(ctx context.Context, a Agency) error {
	old, err := s.Agency(ctx, a.ID)
	if errors.Is(err, ErrNotFound) {
		m, err := time.Parse("2006-01", a.ClosedThrough)
		if err != nil {
			return bad("bad_month", "closed_through must be written YYYY-MM.")
		}
		return s.AddAgency(ctx, a, m.AddDate(0, 1, 0).Format("2006-01"))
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
	if strings.TrimSpace(a.Name) == "" || strings.ContainsAny(a.Name+a.Contact+a.Email, "\x00\r\n") {
		return bad("bad_agency", "An agency needs a name, and no text may hold a line break.")
	}
	_, err = s.DB.Exec(ctx, "UPDATE agencies SET name=$2, contact=$3, email=$4, timezone=$5 WHERE agency_id=$1", a.ID, a.Name, a.Contact, a.Email, a.Timezone)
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
			if _, err := tx.Exec(ctx, "SELECT set_config('clients.agency_id', $1, true)", agency); err != nil {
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

// lockMonth holds the agency's closing still until this transaction ends, and
// returns the last closed month. A closing takes it alone; money coming in shares it.
func (t *Tx) lockMonth(alone bool) (string, error) {
	how := "SHARE"
	if alone {
		how = "UPDATE"
	}
	m := ""
	_, err := t.one("SELECT to_char(closed_through,'YYYY-MM') FROM agencies WHERE agency_id=$1 FOR "+how, []any{t.Agency.ID}, &m)
	return m, err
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

// NextMonth and the like work on months written YYYY-MM.
func NextMonth(m string) string { return addMonths(m, 1) }

func addMonths(m string, n int) string {
	d, _ := time.Parse("2006-01", m)
	return d.AddDate(0, n, 0).Format("2006-01")
}

func addDays(day string, n int) string {
	d, _ := time.Parse(time.DateOnly, day)
	return d.AddDate(0, 0, n).Format(time.DateOnly)
}

// LastDay is the last date of a month.
func LastDay(m string) string { return addDays(NextMonth(m)+"-01", -1) }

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

// Agency reads one client.
func (s *Service) Agency(ctx context.Context, id string) (*Agency, error) {
	return scanAgency(s.DB.QueryRow(ctx, "SELECT "+agencyColumns+" FROM agencies WHERE agency_id=$1", id))
}
