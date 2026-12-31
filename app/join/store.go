// Package join is the joined program: it takes trips from dispatch and charting,
// hands them to core, stands behind core as its payers and clearinghouse, and
// keeps the books for every cent.
package join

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
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/app/parts"
)

//go:embed schema.sql
var schema string

// Migrate builds or updates the joined program's own tables.
func Migrate(ctx context.Context, dsn string) error {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer c.Close(ctx) //nolint:errcheck // the statement below has its own answer
	_, err = c.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203120);\n"+schema+"\nCOMMIT;")
	return err
}

func openPool(ctx context.Context, dsn string, conns int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = conns
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, "SET ROLE join_app; SET search_path = app; SET timezone = 'UTC'")
		return err
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return db, db.Ping(ctx)
}

// Tx is one database transaction that can see one agency.
type Tx struct {
	pgx.Tx
	ctx    context.Context
	a      *App
	Agency *parts.Agency
	Now    time.Time // at the agency
	Today  string    // that date, YYYY-MM-DD
	terms  *[]planTerm
}

// In runs f for one agency. An error undoes everything f did, so f must not
// change anything outside the database.
func (a *App) In(ctx context.Context, agency string, f func(*Tx) error) error {
	ag := a.agency(agency)
	if ag == nil {
		return fmt.Errorf("no such agency %q", agency)
	}
	for try := 1; ; try++ {
		err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", agency); err != nil {
				return err
			}
			now := a.Clock.Now().In(ag.Location())
			return f(&Tx{Tx: tx, ctx: ctx, a: a, Agency: ag, Now: now, Today: now.Format(time.DateOnly)})
		})
		var pg *pgconn.PgError
		if try < 5 && errors.As(err, &pg) && (pg.Code == "40P01" || pg.Code == "40001") {
			continue
		}
		return err
	}
}

func (t *Tx) exec(sql string, args ...any) error {
	_, err := t.Exec(t.ctx, sql, args...)
	return err
}

// one reads a single row, and says whether there was one.
func (t *Tx) one(sql string, args []any, to ...any) (bool, error) {
	err := t.QueryRow(t.ctx, sql, args...).Scan(to...)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func rowsOf[T any](t *Tx, sql string, args ...any) ([]T, error) {
	rows, err := t.Query(t.ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[T])
}

func newID(prefix string) string {
	b := make([]byte, 15)
	rand.Read(b)
	return prefix + "_" + strings.ToLower(base32.StdEncoding.EncodeToString(b))
}

func sum(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return hex.EncodeToString(h[:10])
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // plain data always turns into JSON
	}
	return b
}

func addDays(day string, n int) string {
	d, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return ""
	}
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

// cursor remembers how far we have read somewhere.
func (t *Tx) cursor(name string) (string, error) {
	v := ""
	_, err := t.one("SELECT value FROM cursors WHERE agency_id=$1 AND name=$2", []any{t.Agency.AgencyID, name}, &v)
	return v, err
}

func (t *Tx) setCursor(name, v string) error {
	return t.exec(`INSERT INTO cursors (agency_id, name, value) VALUES ($1,$2,$3) ON CONFLICT (agency_id, name) DO UPDATE SET value=excluded.value`, t.Agency.AgencyID, name, v)
}

// send puts a message in the outbox. The same message_id is one message.
func (t *Tx) send(kind, id, trip string, body any) error {
	return t.exec(`INSERT INTO outbox (agency_id, message_id, kind, trip_id, body, made_at, next_at) VALUES ($1,$2,$3,$4,$5,$6,$6) ON CONFLICT DO NOTHING`,
		t.Agency.AgencyID, id, kind, trip, mustJSON(body), t.Now)
}

func (t *Tx) route(kind, key string) error {
	return t.exec("INSERT INTO routes (kind, key, agency_id) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING", kind, key, t.Agency.AgencyID)
}
