package bill

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/patients/internal/i18n"
	"loadedmile/patients/internal/qr"
)

// Someone on dialysis rides three times a week. Each ride keeps a bill of its own,
// with its own pauses and its own last notice, but they reach the person together:
// one envelope a month with one total, one email instead of thirteen, and one place
// on the website to see and pay them all.

// household are the person's bills that go to the same person at the same address:
// same name and birth date, same mailing address, same parent or estate. A shared
// name and birth date alone are not enough.
const household = ` FROM accounts o WHERE o.agency_id=$1 AND o.person_key=$2 AND o.trip_id<>$3 AND o.address->>'line1' <> ''
	AND (o.address, o.bill_to, o.guardian_name, o.estate_rep) = (SELECT address, bill_to, guardian_name, estate_rep FROM accounts WHERE agency_id=$1 AND trip_id=$3)`

func (t *Tx) together(a *Account) (ids []string, err error) {
	err = collectIDs(t, &ids, "SELECT o.trip_id"+household+" ORDER BY o.trip_id", t.Agency.ID, a.PersonKey, a.TripID)
	return
}

// waitsFor finds the day of the person's next envelope, when a first statement
// should go with it. A bill waits once at most, no longer than from one statement to
// the next, and never when the trip is old, because the law gives a last day for a
// first bill.
func (t *Tx) waitsFor(a *Account) (day *time.Time, err error) {
	if a.Cycle != 1 || a.Sent > 0 || a.FirstBilled != nil || t.Today.After(a.ServiceDate.AddDate(0, 0, 240)) {
		return nil, nil
	}
	err = t.QueryRow(t.ctx, `SELECT min(o.next_statement_on)`+household+`
		AND o.status='open' AND o.last_statement_on IS NOT NULL AND o.next_statement_on > $4::date
		AND o.next_statement_on <= (SELECT (created_at AT TIME ZONE $5)::date + $6::int FROM accounts WHERE agency_id=$1 AND trip_id=$3)
		AND NOT EXISTS (SELECT 1 FROM pauses p WHERE p.agency_id=o.agency_id AND p.trip_id=o.trip_id AND p.closed_on IS NULL)
		HAVING NOT bool_or(coalesce((SELECT true FROM messages m WHERE m.agency_id=o.agency_id AND m.trip_id=o.trip_id AND m.status='queued' AND m.channel='mail' AND m.kind='statement' LIMIT 1), false))`,
		t.Agency.ID, a.PersonKey, a.TripID, t.Today, t.Agency.Timezone, t.Agency.EveryDays).Scan(&day)
	if errors.Is(err, pgx.ErrNoRows) { // another one is on its way out today: go with it
		err = nil
	}
	return
}

// OneOf is a bill in an envelope, or on the website next to the others.
type OneOf struct {
	TripID      string
	ServiceDate time.Time
	Cents       int64
	DueOn       *time.Time
	Status      string
	Paused      bool
	Insured     bool // on hold for insurance and nothing else
}

const oneOfColumns = `SELECT o.trip_id, o.date_of_service, (SELECT coalesce(sum(amount_cents),0)::bigint FROM ledger l WHERE l.agency_id=o.agency_id AND l.trip_id=o.trip_id), o.due_on, o.status,
	EXISTS (SELECT 1 FROM pauses p WHERE p.agency_id=o.agency_id AND p.trip_id=o.trip_id AND p.closed_on IS NULL),
	coalesce((SELECT bool_and(p.reason='insurance_added') FROM pauses p WHERE p.agency_id=o.agency_id AND p.trip_id=o.trip_id AND p.closed_on IS NULL), false)`

// deliver hands queued notices to the senders. Every sender is a test sender:
// it marks the notice as sent and nothing leaves the machine.
func (t *Tx) deliver(a *Account, c *Counts) error {
	var ways []struct{ Kind, Channel string }
	if err := collect(t, &ways, `SELECT DISTINCT kind, channel FROM messages WHERE agency_id=$1 AND trip_id=$2 AND status='queued' AND (channel <> 'text' OR $3) ORDER BY 1, 2`,
		t.Agency.ID, a.TripID, t.textHours()); err != nil || len(ways) == 0 {
		return err
	}
	// Lock the person's other bills that have something to send, so none of them can be
	// paused halfway.
	var ids []string
	// The person's bills come first, and each is looked up by itself (LIMIT 1 sees to
	// that). Left to choose, PostgreSQL went through every waiting letter each time.
	if err := collectIDs(t, &ids, "WITH mine AS MATERIALIZED (SELECT o.agency_id, o.trip_id"+household+`)
		SELECT trip_id FROM mine o WHERE (SELECT true FROM messages m WHERE m.agency_id=o.agency_id AND m.trip_id=o.trip_id AND m.status='queued' LIMIT 1) ORDER BY trip_id`,
		t.Agency.ID, a.PersonKey, a.TripID); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := t.Account(id); err != nil {
			return err
		}
	}
	ids = append(ids, a.TripID)
	for _, w := range ways {
		// Which of the bills have the same thing to say, to the same address. This asks
		// one trip at a time: with a list, PostgreSQL goes through all that waits.
		var to []string
		if err := collectIDs(t, &to, "SELECT DISTINCT send_to FROM messages WHERE agency_id=$1 AND trip_id=$2 AND status='queued' AND channel=$3 AND kind=$4",
			t.Agency.ID, a.TripID, w.Channel, w.Kind); err != nil {
			return err
		}
		alike := []string{a.TripID}
		if w.Kind == "statement" || w.Kind == "reminder" || w.Kind == "answer" {
			for _, id := range ids {
				var same bool
				if err := t.QueryRow(t.ctx, "SELECT count(*) > 0 FROM messages WHERE agency_id=$1 AND trip_id=$2 AND status='queued' AND channel=$3 AND kind=$4 AND send_to = ANY($5)",
					t.Agency.ID, id, w.Channel, w.Kind, to).Scan(&same); err != nil {
					return err
				}
				if same && id != a.TripID {
					alike = append(alike, id)
				}
			}
		}
		var env *string
		if w.Channel == "mail" && len(alike) > 1 {
			id, err := t.envelope(a, alike)
			if err != nil {
				return err
			}
			env = &id
		}
		for _, id := range alike {
			// All letters go out. One email or text says it for all the bills; the others
			// are marked, so that nobody thinks they went out.
			status := "test_sent"
			if w.Channel != "mail" && id != a.TripID {
				status = "merged"
			}
			tag, err := t.Exec(t.ctx, `UPDATE messages SET status=$6, sent_at=$7, envelope_id=$8
				WHERE agency_id=$1 AND trip_id=$2 AND status='queued' AND channel=$3 AND kind=$4 AND send_to = ANY($5)`,
				t.Agency.ID, id, w.Channel, w.Kind, to, status, t.Now, env)
			if err != nil {
				return err
			}
			if status == "test_sent" {
				c.Sent += int(tag.RowsAffected())
			}
		}
	}
	return nil
}

// envelope makes the first page for the statements of several bills.
func (t *Tx) envelope(a *Account, trips []string) (id string, err error) {
	var bills []OneOf
	if err := collect(t, &bills, oneOfColumns+" FROM accounts o WHERE o.agency_id=$1 AND o.trip_id = ANY($2) ORDER BY o.date_of_service, o.trip_id", t.Agency.ID, trips); err != nil {
		return "", err
	}
	cover, err := t.cover(a, bills)
	if err != nil {
		return "", err
	}
	id = NewID("env")
	return id, t.exec("INSERT INTO envelopes (envelope_id, agency_id, cover, bills, made_at) VALUES ($1,$2,$3,$4,$5)", id, t.Agency.ID, cover, len(bills), t.Now)
}

func (t *Tx) cover(a *Account, bills []OneOf) (string, error) {
	total := int64(0)
	for _, b := range bills {
		total += b.Cents
	}
	d := map[string]any{"L": a.Language, "A": a, "Agency": t.Agency, "To": a.addressee(a.Language), "Today": t.Today, "Site": t.svc.SiteURL,
		"Page": "cover", "Bills": bills, "Total": total}
	scan, err := qr.SVG(t.svc.SiteURL+"/?code="+a.Code+"&lang="+a.Language, i18n.T(a.Language, "letter.scan"))
	if err == nil {
		d["Scan"] = scan
	}
	var b strings.Builder
	err = letters.ExecuteTemplate(&b, "letter", d)
	return b.String(), err
}

// ---- on the website ----

// others lists the person's other bills that still matter, for the website.
func (t *Tx) others(a *Account) (out []OneOf, err error) {
	if a.EstateRep != "" || a.PausedFor(PauseDeath) {
		return nil, nil
	}
	err = collect(t, &out, oneOfColumns+household+" AND o.status <> 'not_billable' ORDER BY o.date_of_service DESC, o.trip_id LIMIT 200", t.Agency.ID, a.PersonKey, a.TripID)
	return
}

// OpenOther moves a signed-in patient to another of their own bills.
func (s *Service) OpenOther(ctx context.Context, agencyID, from, to, session string) (token string, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		a, err := t.Account(from)
		if err != nil {
			return err
		}
		mine, err := t.others(a)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(mine, func(o OneOf) bool { return o.TripID == to }) {
			return notFound("bill")
		}
		token = newToken()
		if err := t.exec("DELETE FROM patient_sessions WHERE token_hash=$1", hash(session)); err != nil {
			return err
		}
		if err := t.exec("INSERT INTO patient_sessions (token_hash, agency_id, trip_id, expires_at) VALUES ($1,$2,$3,$4)", hash(token), agencyID, to, s.Now().Add(patientSession)); err != nil {
			return err
		}
		return t.audit(to, patientWho, "sign_in", map[string]any{"from": from})
	})
	return
}

// PayAll pays every bill of the person that is open and not on hold, in full.
// cents is the total they saw. If it is different by now, nothing is taken.
func (s *Service) PayAll(ctx context.Context, agencyID, trip string, cents int64, token, onceKey string) error {
	if err := goodPayment(token, onceKey); err != nil {
		return err
	}
	return s.In(ctx, agencyID, func(t *Tx) error {
		a, err := t.Account(trip)
		if err != nil {
			return err
		}
		if done, err := t.paidWith(trip, onceKey); err != nil || done {
			return err // a double tap or a reload
		}
		mine, err := t.others(a)
		if err != nil {
			return err
		}
		pay, total := []*Account{a}, int64(0)
		for _, o := range mine {
			b, err := t.Account(o.TripID)
			if err != nil {
				return err
			}
			pay = append(pay, b)
		}
		pay = slices.DeleteFunc(pay, func(b *Account) bool { return payable(b) != nil })
		for _, b := range pay {
			total += b.Balance
		}
		if total == 0 {
			return payable(a)
		}
		if total != cents {
			return conflict("total_changed", "The total has changed since you opened this page. Look at it again.")
		}
		if token == TestCardDeclined {
			return errDeclined
		}
		for _, b := range pay {
			if err := t.post(b, b.Balance, onceKey); err != nil {
				return err
			}
			if err := t.settle(b); err != nil {
				return err
			}
		}
		if !slices.Contains(pay, a) { // this one is on hold: leave a mark, so a second tap finds it
			return t.audit(trip, t.by(), "payment.others", map[string]any{"once": onceKey, "amount_cents": total})
		}
		return nil
	})
}
