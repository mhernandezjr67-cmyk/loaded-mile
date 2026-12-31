// Package bill holds patient balances: taking them in, pausing them, sending
// statements, and carrying out what patients and staff decide.
package bill

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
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

	"loadedmile/patients/internal/rules"
)

//go:embed schema.sql
var schema string

// Problem is an error that is safe to show to the caller. Code is a stable name.
type Problem struct {
	Status int    `json:"-"`
	Code   string `json:"error"`
	Text   string `json:"message"`
}

func (p *Problem) Error() string { return p.Text }

func bad(code, text string, a ...any) error {
	return &Problem{400, code, fmt.Sprintf(text, a...)}
}
func conflict(code, text string, a ...any) error {
	return &Problem{409, code, fmt.Sprintf(text, a...)}
}
func notFound(what string) error { return &Problem{404, "not_found", "No such " + what + "."} }

// Service is the whole of patient billing.
type Service struct {
	DB      *pgxpool.Pool
	Now     func() time.Time
	SiteURL string // printed on statements
}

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
DO $$ BEGIN IF to_regclass('patients.agencies') IS NOT NULL THEN LOCK TABLE patients.agencies IN ACCESS EXCLUSIVE MODE; END IF; END $$;
`
	for try := 1; ; try++ {
		_, err = c.Exec(ctx, "BEGIN; SET LOCAL lock_timeout = 0; SELECT pg_advisory_xact_lock(7203111); SET LOCAL lock_timeout = '250ms';"+first+schema+"\nCOMMIT;")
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

// Open connects with the limited role, so agency separation and the
// append-only tables apply to everything the program does.
func Open(ctx context.Context, dsn, siteURL string) (*Service, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, "SET ROLE patients_app; SET search_path = patients; SET timezone = 'UTC'")
		return err
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Service{DB: db, Now: time.Now, SiteURL: siteURL}, db.Ping(ctx)
}

// Agency is one ambulance service.
type Agency struct {
	ID, Name, Phone, Address, Timezone string
	EveryDays, BeforeFinal             int
	CollectionsAfter                   int
	PlanMinCents                       int64
	PlanMaxMonths                      int
}

// Tx is one database transaction that can see one agency.
type Tx struct {
	pgx.Tx
	ctx    context.Context
	Agency Agency
	Now    time.Time // local time at the agency
	Today  time.Time // that day, at midnight UTC, the way dates are stored
	group  string    // requests made now belong together
	svc    *Service
}

// In runs f for one agency. An error undoes everything f did.
// If two of them deadlock, PostgreSQL undoes one and we run it again, so f must
// not change anything outside the database.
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
		if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", agencyID); err != nil {
			return err
		}
		t := &Tx{Tx: tx, ctx: ctx, svc: s}
		a := &t.Agency
		err := tx.QueryRow(ctx, `SELECT agency_id, name, phone, address, timezone, statement_every_days,
			statements_before_final, collections_after_days, plan_min_cents, plan_max_months
			FROM agencies WHERE agency_id = $1`, agencyID).Scan(&a.ID, &a.Name, &a.Phone, &a.Address, &a.Timezone,
			&a.EveryDays, &a.BeforeFinal, &a.CollectionsAfter, &a.PlanMinCents, &a.PlanMaxMonths)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("agency")
		}
		if err != nil {
			return err
		}
		loc, err := time.LoadLocation(a.Timezone)
		if err != nil {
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

func (t *Tx) audit(trip, who, action string, detail any) error {
	j, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	return t.exec(`INSERT INTO audit_log (at, agency_id, trip_id, who, action, detail) VALUES ($1,$2,$3,$4,$5,$6)`,
		t.Now, t.Agency.ID, trip, who, action, j)
}

// emit queues an event for the rest of the system and returns its ID.
func (t *Tx) emit(a *Account, typ string, extra map[string]any) (string, error) {
	id := NewID("evt")
	body := map[string]any{"event_id": id, "type": typ, "agency_id": t.Agency.ID, "trip_id": a.TripID,
		"claim_id": a.ClaimID, "date": t.Today.Format(time.DateOnly)}
	for k, v := range extra {
		body[k] = v
	}
	j, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	return id, t.exec(`INSERT INTO outbox (event_id, agency_id, trip_id, type, body, created_at) VALUES ($1,$2,$3,$4,$5,$6)`,
		id, t.Agency.ID, a.TripID, typ, j, t.Now)
}

// Letters and digits that are hard to mix up on paper.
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

// Address is where a letter goes.
type Address struct {
	Line1 string `json:"line1"`
	Line2 string `json:"line2,omitempty"`
	City  string `json:"city"`
	State string `json:"state"`
	Zip   string `json:"zip"`
}

func (a Address) String() string {
	s := a.Line1
	if a.Line2 != "" {
		s += "\n" + a.Line2
	}
	return s + "\n" + a.City + ", " + a.State + " " + a.Zip
}

// Pause is one open reason that a trip may not be billed.
type Pause struct {
	Reason   string    `json:"reason"`
	OpenedOn time.Time `json:"-"`
	OpenedBy string    `json:"-"`
	Detail   string    `json:"-"`
}

// Installment is one payment in a plan.
type Installment struct {
	Number                 int
	DueOn                  time.Time
	AmountCents, PaidCents int64
	NoticeSent, LateSent   bool
}

func (i Installment) Left() int64 { return i.AmountCents - i.PaidCents }

// Plan is an active payment plan.
type Plan struct {
	ID         string
	TotalCents int64
	Months     int
	Items      []Installment
}

// Next is the first installment that is not fully paid.
func (p *Plan) Next() *Installment {
	for i := range p.Items {
		if p.Items[i].Left() > 0 {
			return &p.Items[i]
		}
	}
	return nil
}

// Account is one trip's patient balance.
type Account struct {
	TripID, ClaimID, PersonKey                                       string
	First, Last                                                      string
	BirthDate                                                        time.Time
	Language, Email, Phone                                           string
	EmailOK, TextOK                                                  bool
	Address                                                          Address
	Guardian, EstateRep                                              string
	BillTo                                                           string
	ServiceDate                                                      time.Time
	Source                                                           Balance
	Billable                                                         int64
	Status                                                           string
	Cycle, Sent                                                      int
	FirstStatement, LastStatement, DueOn, NextStatement, FirstBilled *time.Time
	LastNotice                                                       bool // the last statement of this cycle went out
	AsOf                                                             time.Time

	Balance int64 // what is owed now; below zero is a credit
	Paid    int64 // payments, less refunds
	Pauses  []Pause
	Plan    *Plan
	Code    string // printed on the statement
}

// AskInsurance is true while we know of no insurance at all. The bill then asks
// about it before it asks for money.
func (a *Account) AskInsurance() bool {
	return a.Source.Coverage.Type == rules.CovNone && a.BillTo != "estate" && a.Status != "collections"
}

func (a *Account) Paused() bool { return len(a.Pauses) > 0 }
func (a *Account) pause(reason string) *Pause {
	i := slices.IndexFunc(a.Pauses, func(p Pause) bool { return p.Reason == reason })
	if i < 0 {
		return nil
	}
	return &a.Pauses[i]
}
func (a *Account) PausedFor(reason string) bool { return a.pause(reason) != nil }
func (a *Account) PatientName() string          { return a.First + " " + a.Last }

// refundable is money the patient paid beyond what is owed.
func (a *Account) refundable() int64 { return max(0, min(-a.Balance, a.Paid)) }

// Account loads a trip and locks it until the transaction ends. Everything
// that changes a trip locks it first, so a pause and a statement cannot cross.
func (t *Tx) Account(trip string) (*Account, error) {
	a := &Account{TripID: trip}
	var src, addr []byte
	err := t.QueryRow(t.ctx, `SELECT claim_id, person_key, first_name, last_name, date_of_birth, language, email, phone,
		email_ok, text_ok, address, guardian_name, estate_rep, bill_to, date_of_service, balance_json, billable_cents, status,
		cycle, statements_sent, first_statement_on, last_statement_on, due_on, next_statement_on, first_billed_on, as_of,
		coalesce(last_notice, statements_sent >= $3)
		FROM accounts WHERE agency_id = $1 AND trip_id = $2 FOR UPDATE`, t.Agency.ID, trip, t.Agency.BeforeFinal).Scan(
		&a.ClaimID, &a.PersonKey, &a.First, &a.Last, &a.BirthDate, &a.Language, &a.Email, &a.Phone,
		&a.EmailOK, &a.TextOK, &addr, &a.Guardian, &a.EstateRep, &a.BillTo, &a.ServiceDate, &src, &a.Billable, &a.Status,
		&a.Cycle, &a.Sent, &a.FirstStatement, &a.LastStatement, &a.DueOn, &a.NextStatement, &a.FirstBilled, &a.AsOf, &a.LastNotice)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("trip")
	}
	if err != nil {
		return nil, err
	}
	if err := errors.Join(json.Unmarshal(src, &a.Source), json.Unmarshal(addr, &a.Address)); err != nil {
		return nil, err
	}
	return a, t.refresh(a)
}

// refresh reads the parts of an account kept in other tables.
func (t *Tx) refresh(a *Account) error {
	err := t.QueryRow(t.ctx, `SELECT coalesce(sum(amount_cents),0)::bigint,
		coalesce(-sum(amount_cents) FILTER (WHERE kind IN ('payment','refund')),0)::bigint
		FROM ledger WHERE agency_id = $1 AND trip_id = $2`, t.Agency.ID, a.TripID).Scan(&a.Balance, &a.Paid)
	if err != nil {
		return err
	}
	rows, _ := t.Query(t.ctx, `SELECT reason, opened_on, opened_by, detail FROM pauses
		WHERE agency_id = $1 AND trip_id = $2 AND closed_on IS NULL ORDER BY opened_on, reason`, t.Agency.ID, a.TripID)
	if a.Pauses, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Pause]); err != nil {
		return err
	}
	if err = t.QueryRow(t.ctx, `SELECT code FROM bill_codes WHERE agency_id = $1 AND trip_id = $2`,
		t.Agency.ID, a.TripID).Scan(&a.Code); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	p := &Plan{}
	a.Plan = nil
	err = t.QueryRow(t.ctx, `SELECT plan_id, total_cents, months FROM plans
		WHERE agency_id = $1 AND trip_id = $2 AND status = 'active'`, t.Agency.ID, a.TripID).Scan(&p.ID, &p.TotalCents, &p.Months)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	rows, _ = t.Query(t.ctx, `SELECT number, due_on, amount_cents, paid_cents, notice_sent, late_notice_sent
		FROM installments WHERE plan_id = $1 ORDER BY number`, p.ID)
	p.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Installment])
	a.Plan = p
	return err
}

func (t *Tx) save(a *Account) error {
	addr, err := json.Marshal(a.Address)
	if err != nil {
		return err
	}
	return t.exec(`UPDATE accounts SET guardian_name=$3, estate_rep=$4, bill_to=$5, billable_cents=$6, status=$7, cycle=$8,
		statements_sent=$9, first_statement_on=$10, last_statement_on=$11, due_on=$12, next_statement_on=$13, first_billed_on=$14,
		email_ok=$15, text_ok=$16, address=$17, last_notice=$18 WHERE agency_id=$1 AND trip_id=$2`,
		t.Agency.ID, a.TripID, a.Guardian, a.EstateRep, a.BillTo, a.Billable, a.Status, a.Cycle,
		a.Sent, a.FirstStatement, a.LastStatement, a.DueOn, a.NextStatement, a.FirstBilled, a.EmailOK, a.TextOK, addr, a.LastNotice)
}

// newCycle starts the statement count over, so nobody is rushed toward
// collections on an amount they have not had time to look at.
func (a *Account) newCycle(first time.Time) {
	a.Cycle++
	a.Sent, a.LastNotice, a.FirstStatement, a.DueOn, a.NextStatement = 0, false, nil, nil, &first
}

// settle puts an account in order after anything changed: its status, its
// plan, its next statement, and any refund the patient is due.
func (t *Tx) settle(a *Account) error {
	if err := t.refresh(a); err != nil {
		return err
	}
	if a.Plan != nil {
		var left int64
		for _, i := range a.Plan.Items {
			left += i.Left()
		}
		if left != a.Balance {
			end := "replaced"
			if a.Balance <= 0 {
				end = "done"
			}
			if err := t.exec("UPDATE plans SET status = $2 WHERE plan_id = $1", a.Plan.ID, end); err != nil {
				return err
			}
			a.Plan = nil
		} else if left == 0 {
			if err := t.exec("UPDATE plans SET status = 'done' WHERE plan_id = $1", a.Plan.ID); err != nil {
				return err
			}
			a.Plan = nil
		}
	}
	switch {
	case a.Balance > 0 && a.Status != "collections":
		a.Status = "open"
	case a.Balance > 0:
	case a.Billable == 0:
		a.Status = "not_billable"
	case a.Paid > 0:
		a.Status = "paid"
	default:
		a.Status = "closed"
	}
	if a.Balance <= 0 {
		if err := t.cancelBills(a, "nothing is owed"); err != nil {
			return err
		}
	}
	switch {
	case a.Status != "open" || a.Paused() || a.Plan != nil:
		a.NextStatement = nil
		if a.Balance <= 0 {
			a.DueOn = nil
		}
	case a.NextStatement == nil && !a.LastNotice:
		next := t.Today
		if a.LastStatement != nil {
			next = t.Today.AddDate(0, 0, 7)
		}
		a.NextStatement = &next
	}
	if err := t.refundCheck(a); err != nil {
		return err
	}
	return t.save(a)
}

// cancelBills pulls back every bill that has not gone out, and any waiting
// request to send the trip to collections.
func (t *Tx) cancelBills(a *Account, why string) error {
	if err := t.exec(`UPDATE messages SET status = 'cancelled' WHERE agency_id = $1 AND trip_id = $2
		AND status = 'queued' AND kind NOT IN ('answer','receipt')`, t.Agency.ID, a.TripID); err != nil {
		return err
	}
	return t.exec(`UPDATE approvals SET status = 'cancelled', decided_note = $3 WHERE agency_id = $1 AND trip_id = $2
		AND status = 'waiting' AND kind = 'collections'`, t.Agency.ID, a.TripID, why)
}

// refundCheck asks a person to approve a refund whenever the patient has paid
// more than is owed.
func (t *Tx) refundCheck(a *Account) error {
	want := a.refundable()
	var id string
	var have int64
	err := t.QueryRow(t.ctx, `SELECT approval_id, amount_cents FROM approvals WHERE agency_id = $1 AND trip_id = $2
		AND kind = 'refund' AND status = 'waiting'`, t.Agency.ID, a.TripID).Scan(&id, &have)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if have == want {
		return nil
	}
	if have > 0 {
		if err := t.exec("UPDATE approvals SET status = 'cancelled', decided_note = 'amount changed' WHERE approval_id = $1", id); err != nil {
			return err
		}
	}
	if want == 0 {
		return nil
	}
	_, err = t.ask(a, "refund", want, "The patient paid more than is now owed.", "system", "", "")
	return err
}

// ask files a write-off, refund or collections request for a person to decide.
func (t *Tx) ask(a *Account, kind string, cents int64, reason, by, requestID, closesPause string) (string, error) {
	var n int
	if err := t.QueryRow(t.ctx, `SELECT count(*) FROM approvals WHERE agency_id = $1 AND trip_id = $2 AND kind = $3
		AND status = 'waiting'`, t.Agency.ID, a.TripID, kind).Scan(&n); err != nil {
		return "", err
	}
	if n > 0 {
		return "", conflict("already_waiting", "A %s for this trip is already waiting for approval.", strings.ReplaceAll(kind, "_", "-"))
	}
	id := NewID("apr")
	if err := t.exec(`INSERT INTO approvals (approval_id, agency_id, trip_id, kind, amount_cents, reason, asked_by, asked_at, request_id, closes_pause, group_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,nullif($9,''),nullif($10,''),coalesce((SELECT group_id FROM requests WHERE request_id=$9),''))`,
		id, t.Agency.ID, a.TripID, kind, cents, reason, by, t.Now, requestID, closesPause); err != nil {
		return "", err
	}
	return id, t.audit(a.TripID, by, kind+".asked", map[string]any{"approval_id": id, "amount_cents": cents, "reason": reason})
}
