package book

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/collections/door"
	"loadedmile/collections/layout"
)

//go:embed schema.sql
var schema string

type Book struct {
	DB       *pgxpool.Pool
	Patients *pgxpool.Pool // the database of the patients part, read only. Nil: another program sends placements and news
	Set      *Setup
	Now      func() time.Time
	Folder   string     // files for and from the collection agencies lie here. Empty: only the page and the JSON interface
	Quiet    bool       // a trial on a copy of the data: nothing is put in the folder or read from it
	Door     *door.Door // who gets in. Without one, everybody on this computer

	Crash func(where string) // the proof kills the program here
}

// Open connects and keeps every query inside this part's own schema.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	c, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("DATABASE_URL cannot be read")
	}
	c.ConnConfig.RuntimeParams["search_path"] = "collections"
	return pgxpool.NewWithConfig(ctx, c)
}

func Migrate(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, "SELECT pg_advisory_xact_lock(727005);"+schema)
	return err
}

func (b *Book) crash(where string) {
	if b.Crash != nil {
		b.Crash(where)
	}
}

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

// Tx is one piece of work on one agency's books, all of it or nothing. Work on one agency takes turns, so what is read
// is still true when it is written.
type Tx struct {
	pgx.Tx
	ctx   context.Context
	b     *Book
	A     *Agency
	Now   time.Time
	Today string
}

func (b *Book) do(ctx context.Context, agency string, f func(*Tx) error) error {
	a := b.Set.agency(agency)
	if a == nil {
		return no(404, "no_agency", "There is no agency %q in the setup.", agency)
	}
	return pgx.BeginFunc(ctx, b.DB, func(p pgx.Tx) error {
		if _, err := p.Exec(ctx, `SELECT pg_advisory_xact_lock(727005, hashtext($1))`, agency); err != nil {
			return err
		}
		now := b.Now()
		return f(&Tx{p, ctx, b, a, now, now.In(a.zone).Format(time.DateOnly)})
	})
}

func (t *Tx) exec(sql string, a ...any) error { _, err := t.Exec(t.ctx, sql, a...); return err }

// ask opens a question for a person, or refreshes the one that is open.
func (t *Tx) ask(kind, subject, due, text string) error {
	return t.exec(`INSERT INTO questions (agency_id, kind, subject, text, due_on, opened_at) VALUES ($1,$2,$3,$4,nullif($5,'')::date,$6)
		ON CONFLICT (agency_id, kind, subject) WHERE closed_at IS NULL DO UPDATE SET text=excluded.text, due_on=excluded.due_on`, t.A.AgencyID, kind, subject, text, due, t.Now)
}

func (t *Tx) settle(kind, subject, by, note string) error {
	return t.exec(`UPDATE questions SET closed_at=$4, closed_by=$5, note=$6 WHERE agency_id=$1 AND kind=$2 AND subject=$3 AND closed_at IS NULL`, t.A.AgencyID, kind, subject, t.Now, by, note)
}

// tell leaves news for the billing side.
func (t *Tx) tell(kind string, a *Account, more map[string]any) error {
	m := map[string]any{"account_ref": a.Ref, "claim_id": a.ClaimID, "collector_id": a.CollectorID}
	if _, ok := more["date"]; !ok {
		m["date"] = t.Today
	}
	for k, v := range more {
		m[k] = v
	}
	return t.exec(`INSERT INTO events (agency_id, type, trip_id, body) VALUES ($1,$2,$3,$4)`, t.A.AgencyID, kind, a.TripID, m)
}

// Account is one debt, once with a collection agency.
type Account struct {
	Ref         string   `json:"account_ref"`
	AgencyID    string   `json:"agency_id"`
	TripID      string   `json:"trip_id"`
	Round       int      `json:"round"`
	ClaimID     string   `json:"claim_id"`
	CollectorID string   `json:"collector_id"`
	Status      string   `json:"status"`
	Outcome     string   `json:"outcome"`
	Reasons     []Reason `json:"reasons"`
	AllowedBy   string   `json:"allowed_by"`
	PlacedOn    string   `json:"placed_on"`
	AcceptedOn  string   `json:"accepted_on"`
	StoppedOn   string   `json:"stopped_on"`
	StopReason  string   `json:"stop_reason"`
	ClosedOn    string   `json:"closed_on"`
	DisputedOn  string   `json:"disputed_on"`
	Dispute     string   `json:"dispute"`
	Name        string   `json:"name"`
	Owed        int64    `json:"owed_cents"` // what we were asked to place, with the news before it went
	WithThem    int64    `json:"with_them_cents"`
	Placed      int64    `json:"placed_cents"`
	Collected   int64    `json:"collected_cents"`

	req     Request
	allowed []string
}

const accountSQL = `SELECT a.account_ref, a.agency_id, a.trip_id, a.round, a.claim_id, a.collector_id, a.status, a.outcome, a.reasons, a.allowed_by, a.allowed, a.request,
	coalesce(a.placed_on::text,''), coalesce(a.accepted_on::text,''), coalesce(a.stopped_on::text,''), a.stop_reason, coalesce(a.closed_on::text,''), coalesce(a.disputed_on::text,''), a.dispute,
	coalesce(e.with_them,0), coalesce(e.placed,0), coalesce(e.collected,0)
	FROM accounts a LEFT JOIN LATERAL (SELECT sum(cents)::bigint with_them, sum(cents) FILTER (WHERE kind='placed')::bigint placed, -sum(cents) FILTER (WHERE kind='collected')::bigint collected
		FROM entries WHERE account_ref=a.account_ref) e ON true `

func scan(row pgx.CollectableRow) (*Account, error) {
	a := &Account{}
	err := row.Scan(&a.Ref, &a.AgencyID, &a.TripID, &a.Round, &a.ClaimID, &a.CollectorID, &a.Status, &a.Outcome, &a.Reasons, &a.AllowedBy, &a.allowed, &a.req,
		&a.PlacedOn, &a.AcceptedOn, &a.StoppedOn, &a.StopReason, &a.ClosedOn, &a.DisputedOn, &a.Dispute, &a.WithThem, &a.Placed, &a.Collected)
	a.Owed = a.req.Amounts.Owed
	a.Name = strings.TrimSpace(a.req.Debtor.FirstName + " " + a.req.Debtor.LastName)
	return a, err
}

// one finds an account, or gives nil.
func (t *Tx) one(where string, args ...any) (*Account, error) {
	rows, err := t.Query(t.ctx, accountSQL+where, args...)
	if err != nil {
		return nil, err
	}
	a, err := pgx.CollectOneRow(rows, scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

func (t *Tx) byRef(ref string) (*Account, error) {
	return t.one(`WHERE a.agency_id=$1 AND a.account_ref=$2`, t.A.AgencyID, ref)
}

func (t *Tx) save(a *Account) error {
	if a.Reasons == nil {
		a.Reasons = []Reason{}
	}
	if a.allowed == nil {
		a.allowed = []string{}
	}
	return t.exec(`UPDATE accounts SET collector_id=$2, status=$3, outcome=$4, reasons=$5, allowed_by=$6, allowed=$7, placed_on=nullif($8,'')::date, accepted_on=nullif($9,'')::date,
		stopped_on=nullif($10,'')::date, stop_reason=$11, closed_on=nullif($12,'')::date, disputed_on=nullif($13,'')::date, dispute=$14, request=$15 WHERE account_ref=$1`,
		a.Ref, a.CollectorID, a.Status, a.Outcome, a.Reasons, a.AllowedBy, a.allowed, a.PlacedOn, a.AcceptedOn, a.StoppedOn, a.StopReason, a.ClosedOn, a.DisputedOn, a.Dispute, a.req)
}

func (t *Tx) step(a *Account, by, what, words string) error {
	return t.exec(`INSERT INTO steps (account_ref, at, by, what, words) VALUES ($1,$2,$3,$4,$5)`, a.Ref, t.Now, by, what, words)
}

// entry books money on an account and keeps its sum in step. The same key counts once.
func (t *Tx) entry(a *Account, key, day, kind string, cents int64) error {
	if cents == 0 {
		return nil
	}
	if err := t.exec(`INSERT INTO entries (account_ref, date, kind, cents, once_key, made_at) VALUES ($1,$2,$3,$4,$5,$6)`, a.Ref, day, kind, cents, key, t.Now); err != nil {
		return err
	}
	a.WithThem += cents
	switch kind {
	case "placed":
		a.Placed += cents
	case "collected":
		a.Collected -= cents
	}
	return nil
}

func (t *Tx) line(a *Account, kind string, r layout.Row) error {
	r["type"], r["account_ref"] = kind, a.Ref
	if r["date"] == "" {
		r["date"] = t.Today
	}
	return t.exec(`INSERT INTO outbox (agency_id, collector_id, account_ref, type, body) VALUES ($1,$2,$3,$4,$5)`, t.A.AgencyID, a.CollectorID, a.Ref, kind, r)
}

// newRef is a number that says nothing about the trip or the patient. It has no letters that look alike.
func newRef() string {
	const letters = "ABCDEFGHJKMNPQRTUVWXYZ2346789"
	raw := make([]byte, 0, 10)
	buf := make([]byte, 32)
	for len(raw) < 10 {
		rand.Read(buf)
		for _, c := range buf {
			if int(c) < 256/len(letters)*len(letters) && len(raw) < 10 {
				raw = append(raw, letters[int(c)%len(letters)])
			}
		}
	}
	return "LM" + string(raw)
}

func sum(raw []byte) string { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }

// once runs f for a message, or gives the answer it gave before. Another message under the same number is refused.
func (t *Tx) once(id string, msg any, f func() (*Account, error)) (*Account, error) {
	raw, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	var before, ref string
	err = t.QueryRow(t.ctx, `SELECT sha256, answer->>'account_ref' FROM messages WHERE agency_id=$1 AND message_id=$2`, t.A.AgencyID, id).Scan(&before, &ref)
	if err == nil {
		if before != sum(raw) {
			return nil, no(409, "other_message", "Another message came under the number %s before.", id)
		}
		return t.byRef(ref)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	a, err := f()
	if err != nil {
		return nil, err
	}
	if err := t.exec(`INSERT INTO messages (agency_id, message_id, sha256, answer) VALUES ($1,$2,$3,$4)`, t.A.AgencyID, id, sum(raw), map[string]string{"account_ref": a.Ref}); err != nil {
		return nil, err
	}
	return t.byRef(a.Ref) // as it stands now
}

// Work does what is due: files, news that waited too long, money at the bank.
func (b *Book) Work(ctx context.Context) error {
	var errs []error
	for _, a := range b.Set.Agencies {
		errs = append(errs, b.link(ctx, a.AgencyID), b.daily(ctx, a.AgencyID))
		for _, c := range a.Collectors {
			errs = append(errs, b.makeFile(ctx, a.AgencyID, c.CollectorID))
		}
		errs = append(errs, b.exchange(ctx, a), b.bank(ctx, a.AgencyID))
	}
	return errors.Join(errs...)
}

func (b *Book) Run(ctx context.Context, every time.Duration) {
	for {
		if err := b.Work(ctx); err != nil && ctx.Err() == nil {
			slog.Error("work", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
