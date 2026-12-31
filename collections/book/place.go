package book

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"loadedmile/collections/layout"
)

// Place takes an approved request. Sent again with other facts and a new number, it replaces one that has not gone yet.
func (b *Book) Place(ctx context.Context, q Request) (out *Account, err error) {
	if err := q.shape(); err != nil {
		return nil, err
	}
	err = b.do(ctx, q.AgencyID, func(t *Tx) error {
		out, err = t.once(q.MessageID, q, func() (*Account, error) {
			a, err := t.one(`WHERE a.agency_id=$1 AND a.trip_id=$2 AND a.status<>'closed'`, q.AgencyID, q.TripID)
			if err != nil {
				return nil, err
			}
			switch {
			case a == nil:
				a = &Account{Ref: newRef(), AgencyID: q.AgencyID, TripID: q.TripID, ClaimID: q.ClaimID, Status: "held", req: q}
				if err := t.QueryRow(t.ctx, `INSERT INTO accounts (account_ref, agency_id, trip_id, round, claim_id, status, request, received_at)
					SELECT $1,$2,$3,coalesce(max(round),0)+1,$4,'held',$5,$6 FROM accounts WHERE agency_id=$2 AND trip_id=$3 RETURNING round`,
					a.Ref, a.AgencyID, a.TripID, a.ClaimID, q, t.Now).Scan(&a.Round); err != nil {
					return nil, err
				}
			case a.Status == "placed":
				return nil, no(409, "already_there", "This debt is with the collection agency already. Send news about it instead.")
			case a.Status == "stopping":
				return nil, no(409, "still_stopping", "The collection agency has not yet said that it stopped. Wait for that.")
			default: // other facts: what a person allowed before was about the old ones
				a.req, a.ClaimID, a.allowed, a.AllowedBy = q, q.ClaimID, nil, ""
				if err := t.exec(`UPDATE accounts SET claim_id=$2 WHERE account_ref=$1`, a.Ref, a.ClaimID); err != nil {
					return nil, err
				}
			}
			if err := t.step(a, q.ApprovedBy, "asked to place it", usd(q.Amounts.Owed)); err != nil {
				return nil, err
			}
			return a, t.judge(a, true)
		})
		return err
	})
	return out, err
}

// judge checks a debt that has not gone yet against the facts and today's date.
func (t *Tx) judge(a *Account, always bool) error {
	before, was, whose := codes(a.Reasons), a.Status, a.CollectorID
	a.Reasons = slices.DeleteFunc(Check(t.A, &a.req, t.Today), func(r Reason) bool { return r.Ask && slices.Contains(a.allowed, r.Code) })
	c, why := pick(t.A, a.req.CollectorID, a.req.Amounts.Owed, t.Today)
	if why != nil {
		a.Reasons = append(a.Reasons, *why)
		a.CollectorID = ""
	} else {
		a.CollectorID = c.CollectorID
	}
	a.Status = "ready"
	if len(a.Reasons) > 0 {
		a.Status = "held"
	}
	now := codes(a.Reasons)
	if !always && now == before && a.Status == was && a.CollectorID == whose {
		return nil
	}
	if err := t.save(a); err != nil {
		return err
	}
	if a.Status == "ready" {
		return t.settle("held", a.Ref, "the program", "nothing stands in the way any more")
	}
	if now != before || always {
		var text []string
		person := false
		for _, r := range a.Reasons {
			text = append(text, r.Text)
			person = person || !r.Wait && r.Code != "collector"
		}
		if !person { // time will do it, or one question about the collection agency, which daily asks for all of them
			if err := t.settle("held", a.Ref, "the program", "nobody has to look at this one"); err != nil {
				return err
			}
		} else if err := t.ask("held", a.Ref, "", "Trip "+a.TripID+" cannot go to a collection agency. "+strings.Join(text, " ")); err != nil {
			return err
		}
		return t.tell("placement.held", a, map[string]any{"reasons": a.Reasons})
	}
	return nil
}

func codes(list []Reason) string {
	var s []string
	for _, r := range list {
		s = append(s, r.Code)
	}
	return strings.Join(s, " ")
}

// News is what the billing side tells us about a debt.
type News struct {
	MessageID string `json:"message_id"`
	AgencyID  string `json:"agency_id"`
	TripID    string `json:"trip_id"`
	Type      string `json:"type"` // paid, paid_back, adjusted or recall
	Date      string `json:"date"`
	Cents     int64  `json:"amount_cents"`
	Reason    string `json:"reason"`
	By        string `json:"by"`
}

// Tell takes news. News about a debt that is no longer out is taken and changes nothing: the billing side has it back.
func (b *Book) Tell(ctx context.Context, n News) (out *Account, err error) {
	if !isDay(n.Date) || n.MessageID == "" || len(n.MessageID) > 100 {
		return nil, no(400, "missing", "News needs a message_id and a date like 2026-12-31.")
	}
	switch n.Type {
	case "paid", "paid_back":
		if n.Cents <= 0 {
			return nil, no(400, "bad_amount", "amount_cents must be above zero.")
		}
	case "adjusted":
		if n.Cents == 0 {
			return nil, no(400, "bad_amount", "amount_cents is below zero when the debt gets smaller, and not zero.")
		}
	case "recall":
		if strings.TrimSpace(n.Reason) == "" || len(n.Reason) > 200 {
			return nil, no(400, "missing", "Say why, in up to 200 letters.")
		}
	default:
		return nil, no(400, "bad_word", "type is paid, paid_back, adjusted or recall.")
	}
	if n.Cents > 1_000_000_00 || n.Cents < -1_000_000_00 {
		return nil, no(400, "bad_amount", "An amount is over $1,000,000.")
	}
	if n.By == "" {
		n.By = "billing"
	}
	err = b.do(ctx, n.AgencyID, func(t *Tx) error {
		out, err = t.once(n.MessageID, n, func() (*Account, error) {
			a, err := t.one(`WHERE a.agency_id=$1 AND a.trip_id=$2 ORDER BY a.round DESC LIMIT 1`, n.AgencyID, n.TripID)
			if err != nil {
				return nil, err
			}
			if a == nil {
				return nil, no(404, "no_account", "Nobody has asked to place trip %s.", n.TripID)
			}
			if err := t.step(a, n.By, "news: "+n.Type, strings.TrimSpace(news(n)+" "+n.Reason)); err != nil {
				return nil, err
			}
			switch a.Status {
			case "held", "ready":
				return a, t.before(a, n)
			case "placed":
				return a, t.during(a, n)
			}
			return a, nil
		})
		return err
	})
	return out, err
}

func news(n News) string {
	if n.Cents == 0 {
		return ""
	}
	return usd(n.Cents)
}

// before is news about a debt that no file has taken yet. The collection agency never hears of it.
func (t *Tx) before(a *Account, n News) error {
	m := &a.req.Amounts
	switch n.Type {
	case "paid":
		m.Paid += n.Cents
		a.req.PaidSince += n.Cents
		m.Owed -= n.Cents
	case "paid_back":
		m.Paid -= n.Cents
		a.req.PaidSince -= n.Cents
		m.Owed += n.Cents
	case "adjusted":
		m.Adjusted -= n.Cents
		a.req.CreditsSince -= n.Cents
		m.Owed += n.Cents
	case "recall":
		return t.withdraw(a, n.By, n.Reason)
	}
	if m.Owed <= 0 {
		return t.withdraw(a, n.By, "nothing is owed any more")
	}
	if err := t.save(a); err != nil {
		return err
	}
	return t.judge(a, false)
}

func (t *Tx) withdraw(a *Account, by, why string) error {
	a.Status, a.Outcome, a.ClosedOn, a.StopReason, a.Reasons = "closed", "withdrawn", t.Today, why, nil
	if err := t.settle("held", a.Ref, by, why); err != nil {
		return err
	}
	if err := t.step(a, by, "withdrawn before it went", why); err != nil {
		return err
	}
	return t.save(a)
}

func (t *Tx) during(a *Account, n News) error {
	key := "news:" + a.AgencyID + ":" + n.MessageID
	switch n.Type {
	case "recall":
		return t.stop(a, n.By, n.Reason)
	case "paid":
		if err := t.entry(a, key, n.Date, "paid_direct", -n.Cents); err != nil {
			return err
		}
		if err := t.line(a, layout.PaidDirect, layout.Row{"date": n.Date, "amount_cents": cents(n.Cents), "balance_cents": cents(max(a.WithThem, 0))}); err != nil {
			return err
		}
	case "paid_back":
		var direct int64
		if err := t.QueryRow(t.ctx, `SELECT coalesce(-sum(cents),0)::bigint FROM entries WHERE account_ref=$1 AND kind='paid_direct'`, a.Ref).Scan(&direct); err != nil {
			return err
		}
		if n.Cents > direct {
			return no(409, "too_much", "Only %s was paid directly since this debt went out.", usd(direct))
		}
		if err := t.entry(a, key, n.Date, "paid_direct", n.Cents); err != nil {
			return err
		}
		if err := t.line(a, layout.PaidDirect, layout.Row{"date": n.Date, "amount_cents": cents(-n.Cents), "balance_cents": cents(a.WithThem)}); err != nil {
			return err
		}
	case "adjusted":
		if n.Cents > 0 {
			return no(409, "may_not_grow", "A debt that is with a collection agency may not grow. Recall it, and send the patient a statement with the new amount first.")
		}
		if err := t.entry(a, key, n.Date, "adjusted", n.Cents); err != nil {
			return err
		}
		if err := t.line(a, layout.Adjust, layout.Row{"date": n.Date, "amount_cents": cents(n.Cents), "balance_cents": cents(max(a.WithThem, 0)), "reason": n.Reason}); err != nil {
			return err
		}
	}
	if a.WithThem <= 0 {
		return t.stop(a, "the program", "paid")
	}
	return t.save(a)
}

func cents(n int64) string { return strconv.FormatInt(n, 10) }

// stop takes a debt back. From this moment it is the billing side's again, and they are told to stop.
func (t *Tx) stop(a *Account, by, why string) error {
	back := a.WithThem
	if err := t.entry(a, "stop:"+a.Ref, t.Today, "taken_back", -back); err != nil {
		return err
	}
	a.Status, a.StoppedOn, a.StopReason = "stopping", t.Today, why
	if err := t.endDispute(a, by, "taken back: "+why); err != nil {
		return err
	}
	if back < 0 {
		if err := t.overpaid(a, -back); err != nil {
			return err
		}
	}
	if err := t.line(a, layout.Recall, layout.Row{"reason": why, "balance_cents": "0"}); err != nil {
		return err
	}
	if err := t.step(a, by, "asked for it back", why); err != nil {
		return err
	}
	if err := t.tell("account.stopped", a, map[string]any{"reason": why, "amount_cents": back}); err != nil {
		return err
	}
	return t.save(a)
}

// closing ends an account that is with them, with whatever is still open going back to the billing side.
func (t *Tx) closing(a *Account, by, outcome, why, event string) error {
	back := a.WithThem
	if err := t.entry(a, "close:"+a.Ref, t.Today, "taken_back", -back); err != nil {
		return err
	}
	if back < 0 {
		if err := t.overpaid(a, -back); err != nil {
			return err
		}
	}
	a.Status, a.Outcome, a.ClosedOn = "closed", outcome, t.Today
	if why != "" && a.StopReason == "" {
		a.StopReason = why
	}
	if err := t.endDispute(a, by, "the account closed"); err != nil {
		return err
	}
	for _, k := range []string{"no_answer", "not_stopped"} {
		if err := t.settle(k, a.Ref, "the program", "they answered"); err != nil {
			return err
		}
	}
	if err := t.step(a, by, "closed: "+outcome, why); err != nil {
		return err
	}
	if err := t.tell(event, a, map[string]any{"reason": why, "amount_cents": back, "outcome": outcome}); err != nil {
		return err
	}
	return t.save(a)
}

func (t *Tx) overpaid(a *Account, over int64) error {
	return t.ask("overpaid", a.Ref, "", fmt.Sprintf("Trip %s was paid %s more than was owed, through us and %s together. The patient gets it back.", a.TripID, usd(over), a.CollectorID))
}

func (t *Tx) endDispute(a *Account, by, note string) error {
	if a.DisputedOn == "" {
		return nil
	}
	a.DisputedOn = ""
	return t.settle("dispute", a.Ref, by, note)
}

// Decide is what a person does with one account.
func (b *Book) Decide(ctx context.Context, agency, ref, by, action, note, collector string) (*Account, error) {
	by, note = strings.TrimSpace(by), strings.TrimSpace(note)
	if by == "" || note == "" || len(note) > 500 {
		return nil, no(400, "missing", "Say who decides this and why, in up to 500 letters.")
	}
	err := b.do(ctx, agency, func(t *Tx) error {
		a, err := t.byRef(ref)
		if err != nil {
			return err
		}
		if a == nil {
			return no(404, "not_found", "There is no such account.")
		}
		waiting := a.Status == "held" || a.Status == "ready"
		switch action {
		case "allow":
			if a.Status != "held" {
				return no(409, "not_waiting", "This debt does not wait for a yes.")
			}
			for _, r := range a.Reasons {
				if !r.Ask {
					return no(409, "may_not_allow", "Nobody can allow this one: %s", r.Text)
				}
				a.allowed = append(a.allowed, r.Code)
			}
			a.AllowedBy = by
			if err := t.save(a); err != nil {
				return err
			}
			if err := t.step(a, by, "allowed it", codes(a.Reasons)+": "+note); err != nil {
				return err
			}
			return t.judge(a, false)
		case "collector":
			if !waiting {
				return no(409, "already_there", "This debt is with a collection agency already. Take it back first.")
			}
			if t.A.collector(collector) == nil {
				return no(400, "no_collector", "There is no collection agency %q in the setup.", collector)
			}
			a.req.CollectorID = collector
			if err := t.save(a); err != nil {
				return err
			}
			if err := t.step(a, by, "chose "+collector, note); err != nil {
				return err
			}
			return t.judge(a, false)
		case "recall":
			switch {
			case waiting:
				return t.withdraw(a, by, note)
			case a.Status == "placed":
				return t.stop(a, by, note)
			}
			return no(409, "not_there", "This debt is not with a collection agency.")
		case "bill_is_right", "bill_is_wrong":
			if a.DisputedOn == "" {
				return no(409, "no_dispute", "No dispute is open on this debt.")
			}
			if action == "bill_is_wrong" {
				return t.stop(a, by, "dispute: "+note)
			}
			if err := t.endDispute(a, by, note); err != nil {
				return err
			}
			if err := t.line(a, layout.Answer, layout.Row{"reason": "accurate", "words": note, "balance_cents": cents(a.WithThem)}); err != nil {
				return err
			}
			if err := t.step(a, by, "answered the dispute: the bill is right", note); err != nil {
				return err
			}
			if err := t.tell("dispute.answered", a, map[string]any{"detail": note}); err != nil {
				return err
			}
			return t.save(a)
		}
		return no(400, "bad_word", "action is allow, collector, recall, bill_is_right or bill_is_wrong.")
	})
	if err != nil {
		return nil, err
	}
	w, err := b.One(ctx, agency, ref) // as it stands now
	if err != nil {
		return nil, err
	}
	return w.Account, nil
}

const (
	disputeDays = 30 // Texas Finance Code 392.202: the patient gets an answer within 30 days
	answerDays  = 7  // they say within a week that they have an account, or that they stopped
	bankDays    = 7
)

// daily looks at everything that time alone can change.
func (b *Book) daily(ctx context.Context, agency string) error {
	return b.do(ctx, agency, func(t *Tx) error {
		rows, err := t.Query(t.ctx, accountSQL+`WHERE a.agency_id=$1 AND a.status='held' ORDER BY a.received_at, a.trip_id`, agency)
		if err != nil {
			return err
		}
		list, err := collect(rows)
		if err != nil {
			return err
		}
		for _, a := range list {
			if err := t.judge(a, false); err != nil {
				return err
			}
		}
		rows, err = t.Query(t.ctx, accountSQL+`WHERE a.agency_id=$1 AND a.status='placed' AND a.disputed_on + $2::int <= $3::date ORDER BY a.trip_id`, agency, disputeDays, t.Today)
		if err != nil {
			return err
		}
		if list, err = collect(rows); err != nil {
			return err
		}
		for _, a := range list { // nobody answered the patient in time
			if err := t.stop(a, "the program", "dispute not answered in 30 days"); err != nil {
				return err
			}
		}
		if err := t.exec(`INSERT INTO questions (agency_id, kind, subject, text, opened_at)
			SELECT agency_id, 'no_answer', account_ref, collector_id || ' got trip ' || trip_id || ' on ' || placed_on || ' and has not said that it has it.', $3::timestamptz FROM accounts
			WHERE agency_id=$1 AND status='placed' AND accepted_on IS NULL AND placed_on + $4::int < $2::date
			UNION ALL SELECT agency_id, 'not_stopped', account_ref, collector_id || ' was asked on ' || stopped_on || ' to stop collecting trip ' || trip_id || ' and has not said that it did. Call them.', $3::timestamptz FROM accounts
			WHERE agency_id=$1 AND status='stopping' AND stopped_on + $4::int < $2::date
			UNION ALL SELECT agency_id, 'not_banked', collector_id || ' ' || file_no, collector_id || ' says it sent ' || to_char(net_cents/100.0,'FM$999,999,990.00') || ' on ' || date || ' (trace ' || trace || '). The bank has not shown it.', $3::timestamptz FROM files_in
			WHERE agency_id=$1 AND status='read' AND net_cents>0 AND deposit_id IS NULL AND date + $5::int < $2::date AND $6
				AND NOT EXISTS (SELECT 1 FROM questions q WHERE q.agency_id=$1 AND q.kind='bank_amount' AND q.subject=collector_id || ' ' || file_no AND q.closed_at IS NULL)
			ON CONFLICT (agency_id, kind, subject) WHERE closed_at IS NULL DO NOTHING`, agency, t.Today, t.Now, answerDays, bankDays, b.Set.Bank != ""); err != nil {
			return err
		}
		if err := t.exec(`WITH why AS (SELECT r->>'text' text, count(*) n, sum((a.request->'amounts'->>'owed_cents')::bigint)::bigint c FROM accounts a, jsonb_array_elements(a.reasons) r WHERE a.agency_id=$1 AND a.status='held' AND r->>'code'='collector' GROUP BY 1),
				gone AS (UPDATE questions SET closed_at=$2, closed_by='the program', note='no debt waits for this any more' WHERE agency_id=$1 AND kind='no_collector' AND closed_at IS NULL AND subject NOT IN (SELECT text FROM why))
			INSERT INTO questions (agency_id, kind, subject, text, opened_at) SELECT $1, 'no_collector', text, n || CASE WHEN n=1 THEN ' debt' ELSE ' debts' END || ' for ' || to_char(c/100.0,'FM$999,999,990.00') || ' cannot go out. ' || text, $2::timestamptz FROM why
			ON CONFLICT (agency_id, kind, subject) WHERE closed_at IS NULL DO UPDATE SET text=excluded.text WHERE questions.text<>excluded.text`, agency, t.Now); err != nil {
			return err
		}
		for i := range t.A.Collectors { // one that may get nothing new still holds debts
			c := &t.A.Collectors[i]
			why := c.barred(t.Today)
			if why == "" {
				if err := t.settle("barred", c.CollectorID, "the program", "it may work again"); err != nil {
					return err
				}
				continue
			}
			var n int
			var with int64
			if err := t.QueryRow(t.ctx, `SELECT count(DISTINCT a.account_ref), coalesce(sum(e.cents),0)::bigint FROM accounts a JOIN entries e USING (account_ref) WHERE a.agency_id=$1 AND a.collector_id=$2 AND a.status='placed'`, agency, c.CollectorID).Scan(&n, &with); err != nil {
				return err
			}
			if n > 0 {
				if err := t.ask("barred", c.CollectorID, "", fmt.Sprintf("%s It still holds %d debts for %s. Take them back, or put it right.", why, n, usd(with))); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
