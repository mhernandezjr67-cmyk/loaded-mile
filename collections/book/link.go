package book

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// OpenPatients connects to the database of the patients part, only to read. Nothing can be changed through it.
func OpenPatients(ctx context.Context, url string) (*pgxpool.Pool, error) {
	c, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("PATIENTS_DATABASE_URL cannot be read")
	}
	c.ConnConfig.RuntimeParams["search_path"] = "patients"
	c.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	c.MaxConns = 2
	return pgxpool.NewWithConfig(ctx, c)
}

const fromPatients = "patients:" // the numbers of messages that this link makes begin so

// link follows the patients part: what an approver sent to collections comes here, and what happens to it there after.
func (b *Book) link(ctx context.Context, agency string) error {
	if b.Patients == nil {
		return nil
	}
	return pgx.BeginTxFunc(ctx, b.Patients, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(p pgx.Tx) error { // one moment for all we read
		// The patients part shows each agency only its own rows. Without this line there would be none, and no error either.
		if _, err := p.Exec(ctx, `SELECT set_config('app.agency_id', $1, true)`, agency); err != nil {
			return fmt.Errorf("patients: %w", err)
		}
		if err := b.follow(ctx, p, agency); err != nil {
			return err
		}
		return b.fetch(ctx, p, agency)
	})
}

// follow brings news about debts that came over this link and are still open here.
func (b *Book) follow(ctx context.Context, p pgx.Tx, agency string) error {
	rows, err := b.DB.Query(ctx, `SELECT trip_id, request->>'message_id', coalesce(request->>'mark','0') FROM accounts WHERE agency_id=$1 AND status IN ('held','ready','placed') AND request->>'message_id' LIKE $2 ORDER BY received_at, trip_id`, agency, fromPatients+"%")
	if err != nil {
		return err
	}
	type open struct{ Trip, Message, Mark string }
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[open])
	if err != nil || len(list) == 0 {
		return err
	}
	trips, by := make([]string, len(list)), map[string]open{}
	for i, o := range list {
		trips[i], by[o.Trip] = o.Trip, o
	}
	day := b.Now().In(b.Set.agency(agency).zone).Format(time.DateOnly)
	rows, err = p.Query(ctx, `SELECT trip_id, entry_id, kind, amount_cents, note FROM ledger WHERE agency_id=$1 AND trip_id=ANY($2) ORDER BY entry_id`, agency, trips)
	if err != nil {
		return err
	}
	type entry struct {
		Trip  string
		ID    int64
		Kind  string
		Cents int64
		Note  string
	}
	entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[entry])
	if err != nil {
		return err
	}
	ids := make([]string, len(entries))
	for i, e := range entries {
		ids[i] = fmt.Sprintf("%sentry:%d", fromPatients, e.ID)
	}
	seen, err := b.had(ctx, agency, ids)
	if err != nil {
		return err
	}
	grew := map[string]bool{}
	for i, e := range entries {
		if mark, _ := strconv.ParseInt(by[e.Trip].Mark, 10, 64); e.ID <= mark || seen[ids[i]] {
			continue
		}
		n := News{MessageID: ids[i], AgencyID: agency, TripID: e.Trip, Date: day, By: "patients"}
		switch {
		case e.Kind == "payment":
			n.Type, n.Cents = "paid", -e.Cents
		case e.Cents < 0:
			n.Type, n.Cents, n.Reason = "adjusted", e.Cents, cmp.Or(clip(e.Note), strings.ReplaceAll(e.Kind, "_", " "))
		default: // more is owed than before: the patient must see that first
			grew[e.Trip] = true
			continue
		}
		if _, err := b.Tell(ctx, n); err != nil {
			return err
		}
	}
	rows, err = p.Query(ctx, `SELECT trip_id, status, coalesce((SELECT string_agg(reason, ', ' ORDER BY opened_on, reason) FROM pauses x WHERE x.agency_id=a.agency_id AND x.trip_id=a.trip_id AND closed_on IS NULL),'') FROM accounts a WHERE agency_id=$1 AND trip_id=ANY($2) ORDER BY trip_id`, agency, trips)
	if err != nil {
		return err
	}
	type state struct{ Trip, Status, Why string }
	states, err := pgx.CollectRows(rows, pgx.RowToStructByPos[state])
	if err != nil {
		return err
	}
	for _, s := range states {
		if s.Status == "collections" && !grew[s.Trip] {
			continue
		}
		why := s.Why
		switch {
		case why != "":
		case grew[s.Trip]:
			why = "the amount grew"
		case s.Status == "paid":
			why = "paid"
		default:
			why = "billing took it back"
		}
		if _, err := b.Tell(ctx, News{MessageID: "back:" + by[s.Trip].Message, AgencyID: agency, TripID: s.Trip, Type: "recall", Date: day, Reason: why, By: "patients"}); err != nil {
			return err
		}
	}
	return nil
}

// had says which messages we took before.
func (b *Book) had(ctx context.Context, agency string, ids []string) (map[string]bool, error) {
	rows, err := b.DB.Query(ctx, `SELECT message_id FROM messages WHERE agency_id=$1 AND message_id=ANY($2)`, agency, ids)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := map[string]bool{}
	for _, id := range list {
		out[id] = true
	}
	return out, err
}

func clip(s string) string {
	if r := []rune(s); len(r) > 150 {
		return string(r[:150])
	}
	return s
}

// fetch brings what an approver sent to collections. Each approval counts once.
func (b *Book) fetch(ctx context.Context, p pgx.Tx, agency string) error {
	rows, err := p.Query(ctx, `SELECT a.trip_id, a.claim_id, a.first_name, a.last_name, a.date_of_birth::text, a.language, a.phone, a.address, a.guardian_name, a.estate_rep, a.bill_to, a.date_of_service::text, a.balance_json->'amounts', a.billable_cents, coalesce(a.decision->>'action',''),
			ap.approval_id, CASE WHEN ap.asked_by='system' THEN 'the program' ELSE coalesce(ask.name, ap.asked_by) END, ap.asked_by=ap.decided_by, coalesce(dec.name, ap.decided_by, ''), (ap.decided_at AT TIME ZONE g.timezone)::date::text,
			coalesce(st.days,'{}'), coalesce(st.last,0), coalesce(l.paid,0), coalesce(l.off,0), coalesce(l.owed,0), coalesce(l.paid_since,0), coalesce(l.off_since,0), coalesce(l.mark,0)::text,
			coalesce((SELECT json_agg(json_build_object('reason',reason,'since',opened_on::text) ORDER BY opened_on) FROM pauses x WHERE x.agency_id=a.agency_id AND x.trip_id=a.trip_id AND closed_on IS NULL),'[]'),
			coalesce((SELECT max(opened_on)::text FROM pauses x WHERE x.agency_id=a.agency_id AND x.trip_id=a.trip_id AND reason='bankruptcy'),''),
			coalesce(nullif(a.balance_json->'patient'->>'deceased_on',''),(SELECT max(opened_on)::text FROM pauses x WHERE x.agency_id=a.agency_id AND x.trip_id=a.trip_id AND reason='death'),'')
		FROM accounts a JOIN agencies g USING (agency_id)
		JOIN LATERAL (SELECT * FROM approvals x WHERE x.agency_id=a.agency_id AND x.trip_id=a.trip_id AND kind='collections' AND status='approved' ORDER BY decided_at DESC LIMIT 1) ap ON true
		LEFT JOIN staff ask ON ask.staff_id=ap.asked_by LEFT JOIN staff dec ON dec.staff_id=ap.decided_by
		LEFT JOIN LATERAL (SELECT array_agg((at AT TIME ZONE g.timezone)::date::text ORDER BY audit_id) days, (array_agg((detail->>'balance_cents')::bigint ORDER BY audit_id DESC))[1] last, max(at) at
			FROM audit_log x WHERE x.agency_id=a.agency_id AND x.trip_id=a.trip_id AND action='statement.made' AND (detail->>'cycle')::int=a.cycle) st ON true
		LEFT JOIN LATERAL (SELECT -sum(amount_cents) FILTER (WHERE kind IN ('payment','refund'))::bigint paid, -sum(amount_cents) FILTER (WHERE kind='write_off')::bigint off, sum(amount_cents)::bigint owed,
				-sum(amount_cents) FILTER (WHERE kind IN ('payment','refund') AND created_at>st.at)::bigint paid_since, -sum(amount_cents) FILTER (WHERE kind NOT IN ('payment','refund') AND created_at>st.at)::bigint off_since, max(entry_id) mark
			FROM ledger x WHERE x.agency_id=a.agency_id AND x.trip_id=a.trip_id) l ON true
		WHERE a.agency_id=$1 AND a.status='collections' ORDER BY ap.decided_at, a.trip_id`, agency)
	if err != nil {
		return err
	}
	var list []Request
	for rows.Next() {
		q := Request{AgencyID: agency, Paused: []Pause{}}
		var first, last, language, phone, guardian, estate, approval, asked string
		var address struct {
			Line1, Line2, City, State, Zip string
		}
		var given struct {
			Charge    int64 `json:"charge_cents"`
			Insurance int64 `json:"insurance_paid_cents"`
		}
		var same bool
		var billable, off int64
		var addressRaw, givenRaw, pausedRaw []byte
		if err := rows.Scan(&q.TripID, &q.ClaimID, &first, &last, &q.Debtor.DateOfBirth, &language, &phone, &addressRaw, &guardian, &estate, &q.BillTo, &q.DateOfService, &givenRaw, &billable, &q.Action,
			&approval, &asked, &same, &q.ApprovedBy, &q.ApprovedOn, &q.Statements, &q.LastStatement, &q.Amounts.Paid, &off, &q.Amounts.Owed, &q.PaidSince, &q.CreditsSince, &q.Mark, &pausedRaw, &q.BankruptcyOn, &q.DiedOn); err != nil {
			return err
		}
		if err := errors.Join(json.Unmarshal(addressRaw, &address), json.Unmarshal(givenRaw, &given), json.Unmarshal(pausedRaw, &q.Paused)); err != nil {
			return fmt.Errorf("patients: trip %s: %w", q.TripID, err)
		}
		q.MessageID, q.AskedBy = fromPatients+approval, asked
		if !same && q.AskedBy == q.ApprovedBy { // two people with one name
			q.AskedBy += " (another person)"
		}
		q.Amounts.Charge, q.Amounts.Insurance = given.Charge, given.Insurance
		q.Amounts.Adjusted = given.Charge - given.Insurance - billable + off
		d := &q.Debtor
		d.Address1, d.Address2, d.City, d.State, d.Zip, d.Phone, d.Language = address.Line1, address.Line2, address.City, address.State, address.Zip, phone, language
		switch q.BillTo {
		case "guardian":
			d.LastName, d.DateOfBirth = guardian, ""
		case "estate":
			d.LastName, d.DateOfBirth = estate, ""
			if estate != "" {
				d.LastName += ", for the estate of " + first + " " + last
			}
		default:
			d.FirstName, d.LastName = first, last
		}
		if len(q.Statements) > 0 {
			q.ItemizedOn = q.Statements[0] // every statement of the patients part lists each service and its price
		}
		if q.BankruptcyOn != "" && len(q.Paused) == 0 {
			q.BankruptcyEnd = "dismissed" // it bills again only when the court closed the case without a discharge
		}
		list = append(list, q)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}
	ids := make([]string, len(list))
	for i, q := range list {
		ids[i] = q.MessageID
	}
	seen, err := b.had(ctx, agency, ids)
	if err != nil {
		return err
	}
	for _, q := range list {
		if seen[q.MessageID] {
			continue
		}
		_, err := b.Place(ctx, q)
		var n *No
		if errors.As(err, &n) && n.Code == "still_stopping" {
			continue // it goes when they have said that they stopped
		}
		if n != nil { // one odd bill must not keep the others back, and nobody may forget it
			slog.Warn("a bill from the patients part was not taken", "trip", q.TripID, "why", n.Code)
			if err := b.do(ctx, agency, func(t *Tx) error {
				return t.ask("not_taken", q.TripID, "", "Trip "+q.TripID+" was sent to collections in patient billing and cannot be taken here: "+n.Text)
			}); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}
