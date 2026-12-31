// Package desk keeps what an agency spent and drove, asks about what is missing, and answers what a ride costs.
package desk

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	dice "math/rand/v2"
	"regexp"
	"slices"
	"strings"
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
	ErrNotAllowed = &Problem{403, "not_allowed", "Costs show what an agency pays its people. Only its managers see them."}
)

// Who is the person asking. The sign-in in front of this part names them.
type Who struct {
	ID       string
	Name     string
	Agencies []string // where they are a manager; "*" is every agency
}

// Can says whether this person manages an agency.
func (w *Who) Can(agency string) bool {
	return w != nil && w.ID != "" && agency != "" && agency != "*" && (slices.Contains(w.Agencies, agency) || slices.Contains(w.Agencies, "*"))
}

func (w *Who) must(agency string) error {
	if !w.Can(agency) {
		return ErrNotFound // so nobody learns that the agency exists
	}
	return nil
}

// Migrate builds or updates the tables.
func Migrate(ctx context.Context, dsn string) error {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer c.Close(ctx) //nolint:errcheck // the statement below has its own answer
	h := sha256.Sum256([]byte(schema))
	want, have, there := hex.EncodeToString(h[:]), "", false
	if err := c.QueryRow(ctx, "SELECT to_regclass('costs.built') IS NOT NULL AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname='costs_app' AND pg_has_role(current_user, oid, 'SET'))").Scan(&there); err != nil {
		return err
	}
	if there {
		if err := c.QueryRow(ctx, "SELECT hash FROM costs.built").Scan(&have); err == nil && have == want {
			return nil
		}
	}
	for try := 1; ; try++ {
		_, err = c.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203164);\n"+schema+"\nCREATE TABLE IF NOT EXISTS costs.built (one boolean PRIMARY KEY DEFAULT true CHECK (one), hash text NOT NULL);\n"+
			"INSERT INTO costs.built (hash) VALUES ('"+want+"') ON CONFLICT (one) DO UPDATE SET hash=excluded.hash;\nCOMMIT;")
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
	Send  Sender // nil when no other part wants the prices
}

// Open connects with the limited role.
func Open(ctx context.Context, dsn string, clock func() time.Time) (*Service, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, "SET ROLE costs_app; SET search_path = costs; SET timezone = 'UTC'")
		return err
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Service{DB: db, Clock: clock}, db.Ping(ctx)
}

// Agency is one ambulance agency.
type Agency struct {
	ID       string `json:"agency_id"`
	Name     string `json:"name"`
	Timezone string `json:"timezone"`
	Owner    string `json:"owner"` // for_profit, nonprofit, government, or empty
}

const agencyColumns = "agency_id, name, timezone, owner"

func scanAgency(row pgx.Row) (*Agency, error) {
	a := &Agency{}
	err := row.Scan(&a.ID, &a.Name, &a.Timezone, &a.Owner)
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

// PutAgency starts an agency, or corrects one.
func (s *Service) PutAgency(ctx context.Context, a Agency) error {
	if a.Timezone == "" {
		a.Timezone = "America/Chicago"
	}
	if _, err := time.LoadLocation(a.Timezone); err != nil || a.Timezone == "Local" {
		return bad("bad_timezone", "Unknown time zone %q.", a.Timezone)
	}
	if !idForm.MatchString(a.ID) || !text(a.Name, 1, 200) || !slices.Contains([]string{"", "for_profit", "nonprofit", "government"}, a.Owner) {
		return bad("bad_agency", "An agency needs an ID of letters, digits, - or _, and a name. owner is for_profit, nonprofit, government, or left out.")
	}
	_, err := s.DB.Exec(ctx, "INSERT INTO agencies ("+agencyColumns+") VALUES ($1,$2,$3,$4) ON CONFLICT (agency_id) DO UPDATE SET name=excluded.name, timezone=excluded.timezone, owner=excluded.owner", a.ID, strings.TrimSpace(a.Name), a.Timezone, a.Owner)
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
}

// In runs f for one agency. An error undoes everything f did.
func (s *Service) In(ctx context.Context, agency string, f func(*Tx) error) error {
	for try := 1; ; try++ {
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('costs.agency_id', $1, true)", agency); err != nil {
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
			return f(&Tx{Tx: tx, ctx: ctx, Agency: a, Now: s.Clock().In(loc)})
		})
		var pg *pgconn.PgError
		if try < 5 && errors.As(err, &pg) && (pg.Code == "40P01" || pg.Code == "40001") {
			continue
		}
		return err
	}
}

func (t *Tx) exec(sql string, a ...any) error { _, err := t.Exec(t.ctx, sql, a...); return err }

func (t *Tx) log(who, what, about string) error {
	return t.exec("INSERT INTO log (agency_id, at, who, what, about) VALUES ($1,$2,$3,$4,$5)", t.Agency.ID, t.Now, who, what, about)
}

// lock makes everybody else who changes this agency's costs wait.
func (t *Tx) lock() error {
	return t.exec("SELECT pg_advisory_xact_lock(hashtextextended('costs ' || $1, 0))", t.Agency.ID)
}

func newID(prefix string) string {
	b := make([]byte, 10)
	rand.Read(b) //nolint:errcheck // it never fails
	return prefix + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}

// Entry is one line of the log.
type Entry struct {
	At        time.Time
	Who, What string
	About     string
}

// Log is the newest entries.
func (s *Service) Log(ctx context.Context, w *Who, agency string) (out []Entry, err error) {
	if err := w.must(agency); err != nil {
		return nil, err
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		rows, err := t.Query(ctx, "SELECT at, who, what, about FROM log WHERE agency_id=$1 ORDER BY id DESC LIMIT 300", agency)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Entry])
		for i := range out {
			out[i].At = out[i].At.In(t.Now.Location())
		}
		return err
	})
	return out, err
}
