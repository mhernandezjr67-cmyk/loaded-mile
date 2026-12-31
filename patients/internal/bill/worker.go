package bill

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Counts says what one worker pass did.
type Counts struct {
	Statements, Reminders, PlanNotices, PlansBroken, CollectionsAsked, Sent int
}

// jobs is the daily work, in order. Each query makes the list of trips to open,
// and leaves out those with nothing left to do, because the worker looks every
// minute. The job then decides, with the trip locked. $2 is today. The last also
// needs $3, true while texts may go out.
var jobs = []struct {
	find string
	do   func(*Tx, *Account, *Counts) error
}{
	{`SELECT trip_id FROM accounts WHERE agency_id=$1 AND status='open' AND next_statement_on <= $2::date ORDER BY trip_id`, (*Tx).statementDue},
	{`SELECT a.trip_id FROM accounts a WHERE a.agency_id=$1 AND a.status='open' AND a.statements_sent > 0 AND a.due_on > $2::date AND a.due_on <= $2::date + 7
		AND NOT EXISTS (SELECT 1 FROM pauses p WHERE p.agency_id=a.agency_id AND p.trip_id=a.trip_id AND p.closed_on IS NULL)
		AND NOT EXISTS (SELECT 1 FROM plans p WHERE p.agency_id=a.agency_id AND p.trip_id=a.trip_id AND p.status='active')
		AND EXISTS (SELECT 1 FROM (VALUES ('email', a.email_ok AND a.email <> ''), ('text', a.text_ok AND a.phone <> '')) way(channel, ok)
			WHERE way.ok AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.agency_id=a.agency_id AND m.trip_id=a.trip_id
				AND m.once_key = 'reminder:' || a.trip_id || ':' || a.cycle || ':' || a.statements_sent || ':' || way.channel))
		ORDER BY a.trip_id`, (*Tx).reminderDue},
	{`SELECT DISTINCT p.trip_id FROM plans p JOIN installments i USING (plan_id) WHERE p.agency_id=$1 AND p.status='active' AND i.paid_cents < i.amount_cents
		AND (NOT i.notice_sent AND i.due_on BETWEEN $2::date AND $2::date + 7 OR NOT i.late_notice_sent AND i.due_on + 10 < $2::date)
		AND NOT EXISTS (SELECT 1 FROM pauses q WHERE q.agency_id=p.agency_id AND q.trip_id=p.trip_id AND q.closed_on IS NULL)
		ORDER BY p.trip_id`, (*Tx).planDue},
	{`SELECT a.trip_id FROM accounts a JOIN agencies g USING (agency_id) WHERE a.agency_id=$1 AND a.status='open'
		AND a.next_statement_on IS NULL AND coalesce(a.last_notice, a.statements_sent >= g.statements_before_final) AND a.due_on < $2::date
		AND a.first_statement_on + g.collections_after_days <= $2::date
		AND NOT EXISTS (SELECT 1 FROM pauses p WHERE p.agency_id=a.agency_id AND p.trip_id=a.trip_id AND p.closed_on IS NULL)
		AND NOT EXISTS (SELECT 1 FROM approvals p WHERE p.agency_id=a.agency_id AND p.trip_id=a.trip_id AND p.kind='collections' AND p.status='waiting')
		ORDER BY a.trip_id`, (*Tx).collectionsDue},
	{`SELECT DISTINCT trip_id FROM messages WHERE agency_id=$1 AND status='queued' AND created_on <= $2::date AND (channel <> 'text' OR $3) ORDER BY trip_id`, (*Tx).deliver},
}

// textHours is true from 9 a.m. to 8 p.m., inside the legal 8 a.m. to 9 p.m.
func (t *Tx) textHours() bool { hour := t.Now.Hour(); return hour >= 9 && hour < 20 }

// Work through every agency once. It is safe to run at any time, from several
// machines, and to stop halfway: each trip is its own transaction, and unique
// keys stop a second copy of any notice.
func (s *Service) RunOnce(ctx context.Context) (c Counts, err error) {
	ids, err := s.AgencyIDs(ctx)
	if err != nil {
		return c, err
	}
	var errs []error
	for _, id := range ids {
		if ctx.Err() != nil {
			return c, ctx.Err()
		}
		errs = append(errs, s.RunAgency(ctx, id, &c))
	}
	return c, errors.Join(errs...)
}

// RunAgency does the work of one agency, and adds what it did to c.
func (s *Service) RunAgency(ctx context.Context, id string, c *Counts) error {
	var errs []error
	for _, job := range jobs {
		var trips []string
		err := s.In(ctx, id, func(t *Tx) error {
			args := []any{id, t.Today, t.textHours()}
			return collectIDs(t, &trips, job.find, args[:strings.Count(job.find, "$3")+2]...)
		})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, trip := range trips {
			if ctx.Err() != nil {
				return errors.Join(append(errs, ctx.Err())...)
			}
			// Count only what was committed. One bad trip never stops the rest.
			next := *c
			if err := s.do(ctx, id, trip, func(t *Tx, a *Account) error { next = *c; return job.do(t, a, &next) }); err != nil {
				errs = append(errs, fmt.Errorf("agency %s trip %s: %w", id, trip, err))
				continue
			}
			*c = next
		}
	}
	return errors.Join(errs...)
}

func collectIDs(t *Tx, into *[]string, sql string, args ...any) error {
	rows, err := t.Query(t.ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		*into = append(*into, id)
	}
	return rows.Err()
}

// Run works day and night until ctx ends.
func (s *Service) Run(ctx context.Context, every time.Duration) {
	for {
		c, err := s.RunOnce(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("worker", "error", err)
		}
		if c != (Counts{}) {
			slog.Info("worker", "did", c)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// Each job below runs with the trip locked, and checks everything again,
// because the trip may have changed since the list was made.

func (t *Tx) statementDue(a *Account, c *Counts) error {
	if a.Paused() || a.Plan != nil || a.Status != "open" || a.Balance <= 0 || a.NextStatement == nil || a.NextStatement.After(t.Today) {
		return nil
	}
	a.Sent++
	due := t.Today.AddDate(0, 0, t.Agency.EveryDays)
	today := t.Today
	a.DueOn, a.LastStatement = &due, &today
	if a.FirstStatement == nil {
		a.FirstStatement = &today
	}
	if a.FirstBilled == nil {
		a.FirstBilled = &today
	}
	a.NextStatement = nil
	if a.LastNotice = a.Sent >= t.Agency.BeforeFinal; !a.LastNotice {
		a.NextStatement = &due
	}
	if err := t.send(a, "statement", fmt.Sprintf("statement:%s:%d:%d", a.TripID, a.Cycle, a.Sent), "statement",
		map[string]any{"Final": a.LastNotice}); err != nil {
		return err
	}
	c.Statements++
	return t.audit(a.TripID, "system", "statement.made", map[string]any{"number": a.Sent, "cycle": a.Cycle, "balance_cents": a.Balance})
}

func (t *Tx) reminderDue(a *Account, c *Counts) error {
	if a.Paused() || a.Plan != nil || a.Status != "open" || a.Balance <= 0 || a.DueOn == nil || !a.DueOn.After(t.Today) {
		return nil
	}
	key := fmt.Sprintf("reminder:%s:%d:%d", a.TripID, a.Cycle, a.Sent)
	n, err := t.sendCount(a, "reminder", key, "reminder", nil)
	if n > 0 {
		c.Reminders++
	}
	return err
}

func (t *Tx) planDue(a *Account, c *Counts) error {
	if a.Paused() || a.Plan == nil {
		return nil
	}
	missed := 0
	for _, i := range a.Plan.Items {
		if i.Left() == 0 {
			continue
		}
		if i.DueOn.AddDate(0, 0, 10).Before(t.Today) {
			missed++
		}
	}
	if missed >= 2 {
		if err := t.exec("UPDATE plans SET status='broken' WHERE plan_id=$1", a.Plan.ID); err != nil {
			return err
		}
		if err := t.audit(a.TripID, "system", "plan.broken", map[string]any{"plan_id": a.Plan.ID}); err != nil {
			return err
		}
		a.Plan = nil
		a.newCycle(t.Today) // back to ordinary statements, from the start
		c.PlansBroken++
		return nil
	}
	for _, i := range a.Plan.Items {
		if i.Left() == 0 || i.DueOn.After(t.Today.AddDate(0, 0, 7)) {
			continue
		}
		data := map[string]any{"Due": i.DueOn, "Left": i.Left(), "Number": i.Number, "Of": a.Plan.Months}
		key := fmt.Sprintf("%s:%d:%s", a.Plan.ID, i.Number, i.DueOn.Format(time.DateOnly))
		switch {
		case !i.NoticeSent && !i.DueOn.Before(t.Today):
			if err := t.send(a, "plan_due", "plan_due:"+key, "plan_due", data); err != nil {
				return err
			}
			if err := t.exec("UPDATE installments SET notice_sent=true WHERE plan_id=$1 AND number=$2", a.Plan.ID, i.Number); err != nil {
				return err
			}
			c.PlanNotices++
		case !i.LateSent && i.DueOn.AddDate(0, 0, 10).Before(t.Today):
			if err := t.send(a, "plan_late", "plan_late:"+key, "plan_late", data); err != nil {
				return err
			}
			if err := t.exec("UPDATE installments SET late_notice_sent=true WHERE plan_id=$1 AND number=$2", a.Plan.ID, i.Number); err != nil {
				return err
			}
			c.PlanNotices++
		}
	}
	return nil
}

// collectionsDue only asks. A person decides.
func (t *Tx) collectionsDue(a *Account, c *Counts) error {
	if a.Paused() || a.Plan != nil || a.Status != "open" || a.Balance <= 0 || a.NextStatement != nil ||
		!a.LastNotice || a.FirstStatement == nil || a.DueOn == nil || !a.DueOn.Before(t.Today) ||
		a.FirstStatement.AddDate(0, 0, t.Agency.CollectionsAfter).After(t.Today) {
		return nil
	}
	var n int // already asked in this cycle, whatever the answer was
	if err := t.QueryRow(t.ctx, `SELECT count(*) FROM approvals WHERE agency_id=$1 AND trip_id=$2 AND kind='collections'
		AND status IN ('waiting','declined') AND asked_at >= $3::date`, t.Agency.ID, a.TripID, *a.FirstStatement).Scan(&n); err != nil || n > 0 {
		return err
	}
	_, err := t.ask(a, "collections", a.Balance,
		fmt.Sprintf("%d statements sent since %s and no answer.", a.Sent, a.FirstStatement.Format(time.DateOnly)), "system", "", "")
	c.CollectionsAsked++
	return err
}

// deliver hands queued notices to the senders. Every sender is a test sender:
// it marks the notice as sent and nothing leaves the machine.
func (t *Tx) deliver(a *Account, c *Counts) error {
	tag, err := t.Exec(t.ctx, `UPDATE messages SET status='test_sent', sent_at=$3
		WHERE agency_id=$1 AND trip_id=$2 AND status='queued' AND (channel <> 'text' OR $4)`,
		t.Agency.ID, a.TripID, t.Now, t.textHours())
	c.Sent += int(tag.RowsAffected())
	return err
}
