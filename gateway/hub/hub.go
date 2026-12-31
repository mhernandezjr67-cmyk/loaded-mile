package hub

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

type Hub struct {
	DB    *pgxpool.Pool
	Set   *Setup
	Now   func() time.Time
	Quiet bool // a trial on a copy of the data: nothing leaves

	Crash func(where string) // the proof kills the program here
}

// Open connects and keeps every query inside this part's own schema.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	c, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("DATABASE_URL cannot be read")
	}
	c.ConnConfig.RuntimeParams["search_path"] = "gateway"
	return pgxpool.NewWithConfig(ctx, c)
}

func Migrate(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, "SELECT pg_advisory_lock(727001);"+schema+";SELECT pg_advisory_unlock(727001)")
	return err
}

func (h *Hub) crash(where string) {
	if h.Crash != nil {
		h.Crash(where)
	}
}

func (h *Hub) tx(ctx context.Context, f func(pgx.Tx) error) error { return pgx.BeginFunc(ctx, h.DB, f) }

// No is an answer that says no. Code is stable and Text is for people.
type No struct {
	Status int
	Code   string
	Text   string
}

func (n *No) Error() string { return n.Text }

func no(status int, code, format string, a ...any) error {
	return &No{status, code, fmt.Sprintf(format, a...)}
}

var ErrNotConnected = &No{503, "not_connected", "This connection has not been set up yet."}

func newID(prefix string) string {
	b := make([]byte, 9)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// ask opens a question for a person, or refreshes the one that is open.
func (h *Hub) ask(ctx context.Context, tx pgx.Tx, agency, kind, subject, trip, text string) error {
	_, err := tx.Exec(ctx, `INSERT INTO questions (agency_id, kind, subject, trip_id, text, opened_at) VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT (agency_id, kind, subject) WHERE closed_at IS NULL DO UPDATE SET text=excluded.text`, agency, kind, subject, trip, text, h.Now())
	return err
}

func (h *Hub) settle(ctx context.Context, tx pgx.Tx, agency, kind, subject, by, note string) error {
	_, err := tx.Exec(ctx, `UPDATE questions SET closed_at=$4, closed_by=$5, note=$6 WHERE agency_id=$1 AND kind=$2 AND subject=$3 AND closed_at IS NULL`, agency, kind, subject, h.Now(), by, note)
	return err
}

type Question struct {
	QuestionID int64     `json:"question_id"`
	AgencyID   string    `json:"agency_id"`
	Kind       string    `json:"kind"`
	Subject    string    `json:"subject"`
	TripID     string    `json:"trip_id"`
	Text       string    `json:"text"`
	OpenedAt   time.Time `json:"opened_at"`
}

// Questions lists what waits for a person: one agency's, or the billing company's own when agency is empty.
func (h *Hub) Questions(ctx context.Context, agency string) ([]Question, error) {
	rows, err := h.DB.Query(ctx, `SELECT question_id, agency_id, kind, subject, trip_id, text, opened_at FROM questions WHERE closed_at IS NULL AND agency_id=$1 ORDER BY opened_at, question_id`, agency)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Question])
	if out == nil {
		out = []Question{}
	}
	return out, err
}

// CloseQuestion is for bank and setup questions, which a person settles outside this program.
func (h *Hub) CloseQuestion(ctx context.Context, agency string, id int64, by, note string) error {
	if by == "" || note == "" {
		return no(400, "missing", "Say who settles this, and how.")
	}
	tag, err := h.DB.Exec(ctx, `UPDATE questions SET closed_at=$3, closed_by=$4, note=$5 WHERE question_id=$1 AND agency_id=$2 AND closed_at IS NULL AND kind IN ('bank','setup')`, id, agency, h.Now(), by, note)
	if err == nil && tag.RowsAffected() == 0 {
		return no(404, "not_found", "There is no such open question that can be settled here.")
	}
	return err
}

// Work runs the parts that do not wait to be asked: second looks at coverage, and letters.
func (h *Hub) Work(ctx context.Context) (did int, err error) {
	a, e1 := h.recheck(ctx)
	b, e2 := h.deliver(ctx)
	return a + b, errors.Join(e1, e2)
}

func (h *Hub) Run(ctx context.Context, every time.Duration) {
	for {
		if _, err := h.Work(ctx); err != nil && ctx.Err() == nil {
			slog.Error("work", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
