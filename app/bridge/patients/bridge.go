// Package bridge lets the joined program run the patients part inside itself, on
// the same clock. The patients part keeps its code internal to its own module
// path, so this small module lives under that path. It adds no rules of its own.
package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/patients/internal/bill"
	"loadedmile/patients/internal/web"
)

// Service is patient billing, running in this process.
type Service struct{ s *bill.Service }

// Agency is what patient billing needs to know about one ambulance service.
type Agency struct{ ID, Name, Phone, Address, Timezone string }

// Item is one thing waiting for a person.
type Item struct {
	Kind, ID, TripID, Name string
	Cents                  int64
	Text                   string
	Body                   json.RawMessage
	AskedBy                string
	Since                  time.Time
}

// Letter is one notice, as the mail carrier would see it. Test mode only.
type Letter struct {
	ID, AgencyID, TripID, Channel, Kind, Code, BirthDate string
	SentAt                                               time.Time
	BalanceCents                                         int64
}

// Open builds the tables and connects with the part's own limited role.
func Open(ctx context.Context, dsn, siteURL string, now func() time.Time) (*Service, error) {
	if err := bill.Migrate(ctx, dsn); err != nil {
		return nil, err
	}
	s, err := bill.Open(ctx, dsn, siteURL)
	if err != nil {
		return nil, err
	}
	s.Now = now
	return &Service{s}, nil
}

func (b *Service) Close() { b.s.DB.Close() }

// Handler is the patient website and the JSON interface.
func (b *Service) Handler() http.Handler { return web.New(b.s) }

// AddAgency adds an ambulance service once.
func (b *Service) AddAgency(ctx context.Context, a Agency) error {
	_, err := b.s.DB.Exec(ctx, `INSERT INTO agencies (agency_id, name, phone, address, timezone) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`,
		a.ID, a.Name, a.Phone, a.Address, a.Timezone)
	return err
}

// AddKey makes a machine key for one agency.
func (b *Service) AddKey(ctx context.Context, agency, label string) (string, error) {
	return b.s.AddKey(ctx, agency, label)
}

// Person finds or makes a staff member, so approvals carry a real name.
func (b *Service) Person(ctx context.Context, agency, email, name, password, role string) (string, error) {
	var id string
	err := b.s.DB.QueryRow(ctx, "SELECT staff_id FROM staff WHERE email = lower($1)", email).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		id, _, err = b.s.AddStaff(ctx, email, name, password, map[string]string{agency: role})
	}
	return id, err
}

// RunOnce does everything that is due now: statements, reminders, plans.
func (b *Service) RunOnce(ctx context.Context) (int, error) {
	c, err := b.s.RunOnce(ctx)
	return c.Statements + c.Reminders + c.PlanNotices + c.PlansBroken + c.CollectionsAsked + c.Sent, err
}

// Work lists what waits for a person at one agency.
func (b *Service) Work(ctx context.Context, agency string) ([]Item, error) {
	list, err := b.s.Work(ctx, agency)
	out := make([]Item, len(list))
	for i, w := range list {
		out[i] = Item{w.Kind, w.ID, w.TripID, w.Name, w.Cents, w.Text, w.Body, w.AskedBy, w.Since}
	}
	return out, err
}

// Settled reports an answer that no longer applies, because the matter was
// already decided, withdrawn or finished. Sending an answer twice does no harm.
func Settled(err error) bool {
	var p *bill.Problem
	return errors.As(err, &p) && (p.Status == http.StatusConflict || p.Status == http.StatusNotFound)
}

// Refused gives the status, code and words of an answer the part turned down.
func Refused(err error) (status int, code, text string, ok bool) {
	var p *bill.Problem
	if errors.As(err, &p) && p.Status < 500 {
		return p.Status, p.Code, p.Text, true
	}
	return
}

func (b *Service) Answer(ctx context.Context, agency, trip, staffID, name, kind, words string) error {
	return b.s.Answer(ctx, agency, trip, bill.Staff{ID: staffID, Name: name, Role: "biller"}, kind, words)
}

func (b *Service) AskWriteOff(ctx context.Context, agency, trip, staffID, name, kind string, cents int64, words string) error {
	return b.s.AskWriteOff(ctx, agency, trip, bill.Staff{ID: staffID, Name: name, Role: "biller"}, kind, cents, words)
}

// Balance is what the patient, or the estate, owes on one trip now.
func (b *Service) Balance(ctx context.Context, agency, trip string) (cents int64, err error) {
	err = b.s.In(ctx, agency, func(t *bill.Tx) error {
		a, err := t.Account(trip)
		if err == nil {
			cents = a.Balance
		}
		return err
	})
	return
}

// Address is where a bill goes by mail.
type Address struct{ Line1, Line2, City, State, Zip string }

// BillEstate sends the bill of a patient who died to the person who handles the
// estate. Family is never billed.
func (b *Service) BillEstate(ctx context.Context, agency, trip, staffID, name, rep string, to Address) error {
	return b.s.BillEstate(ctx, agency, trip, bill.Staff{ID: staffID, Name: name, Role: "biller"}, rep, bill.Address(to))
}

// Dismissed says that the court closed a bankruptcy case without a discharge.
func (b *Service) Dismissed(ctx context.Context, agency, trip, staffID, name, words string) error {
	return b.s.Dismissed(ctx, agency, trip, bill.Staff{ID: staffID, Name: name, Role: "biller"}, words)
}

// SetAddress saves where a patient lives now, for all of the person's bills. A
// bill whose letter came back goes on.
func (b *Service) SetAddress(ctx context.Context, agency, trip string, to Address) error {
	return b.s.SetAddress(ctx, agency, trip, bill.Address(to), true)
}

func (b *Service) Decide(ctx context.Context, agency, approvalID, staffID, name string, approve bool, words string) error {
	return b.s.Decide(ctx, agency, approvalID, bill.Staff{ID: staffID, Name: name, Role: "approver"}, approve, words)
}

func (b *Service) Review(ctx context.Context, agency, trip, staffID, name string, cents int64, guardian, words string) error {
	return b.s.Review(ctx, agency, trip, bill.Staff{ID: staffID, Name: name, Role: "biller"}, cents, guardian, words)
}

// Letters is the test mail room: what was "sent" after one moment. The bill code
// printed on the letter and the birth date the patient knows come with it.
func (b *Service) Letters(ctx context.Context, agency string, after time.Time) ([]Letter, error) {
	out := []Letter{}
	err := b.s.In(ctx, agency, func(t *bill.Tx) error {
		rows, err := t.Query(ctx, `SELECT m.message_id::text, m.agency_id, m.trip_id, m.channel, m.kind, c.code, a.date_of_birth::text, m.sent_at,
			(SELECT coalesce(sum(amount_cents),0)::bigint FROM ledger l WHERE l.agency_id = m.agency_id AND l.trip_id = m.trip_id)
			FROM messages m JOIN accounts a USING (agency_id, trip_id) JOIN bill_codes c USING (agency_id, trip_id)
			WHERE m.agency_id = $1 AND m.sent_at > $2 AND m.channel = 'mail' AND m.kind IN ('statement','reminder','plan_due','answer')
			ORDER BY m.sent_at, m.message_id`, agency, after)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Letter])
		return err
	})
	return out, err
}
