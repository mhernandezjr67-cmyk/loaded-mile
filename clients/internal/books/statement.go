package books

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Statement is one closed month of one agency. Once closed it never changes.
type Statement struct {
	AgencyID   string `json:"agency_id"`
	AgencyName string `json:"agency_name"`
	Month      string `json:"month"` // YYYY-MM

	OpeningCents int64            `json:"opening_cents"` // open balance at the start
	Moves        map[string]int64 `json:"moves_cents"`   // by kind, each as a plain positive or negative amount
	ClosingCents int64            `json:"closing_cents"` // opening + charge - everything else

	CollectedCents  int64 `json:"collected_cents"`        // from payers and patients, after takebacks and refunds
	AdjustmentCents int64 `json:"payer_adjustment_cents"` // paid by payers on top; not part of any trip's balance

	ByPayer    []PayerLine    `json:"by_payer"`
	AgingCents [4]int64       `json:"aging_cents"` // open balance by age of the trip: 0-30, 31-60, 61-90, over 90 days
	Runs       map[string]int `json:"runs"`        // dispatched this month, by what became of them
	Missing    []RunState     `json:"missing_runs"`

	LateCount int         `json:"late_count"` // entries dated in a month that was already closed
	Late      []LateEntry `json:"late"`       // the first 200 of them
	ClosedAt  string      `json:"closed_at"`
}

// PayerLine is one kind of payer in one month.
type PayerLine struct {
	PayerKind      string `json:"payer_kind"`
	TripsBilled    int    `json:"trips_billed"` // billed for the first time
	ChargeCents    int64  `json:"charge_cents"`
	CollectedCents int64  `json:"collected_cents"`
}

// LateEntry is money that belongs to an earlier month but arrived after it closed.
type LateEntry struct {
	EntryID string `json:"entry_id"`
	TripID  string `json:"trip_id"`
	Date    string `json:"date"`
	Kind    string `json:"kind"`
	Cents   int64  `json:"amount_cents"`
}

// effect is what an entry does to the open balance.
const effect = "CASE kind WHEN 'charge' THEN cents WHEN 'payer_adjustment' THEN 0 ELSE -cents END"

var errUneven = errors.New("the books do not add up")

// build adds up one month. The caller holds the month lock.
func (t *Tx) build(month string) (*Statement, error) {
	st := &Statement{AgencyID: t.Agency.ID, AgencyName: t.Agency.Name, Month: month, Moves: map[string]int64{}, ByPayer: []PayerLine{}, ClosedAt: t.Now.Format(time.RFC3339)}
	first, last := month+"-01", LastDay(month)
	if _, err := t.one("SELECT closing_cents FROM statements WHERE agency_id=$1 AND period < $2 ORDER BY period DESC LIMIT 1", []any{t.Agency.ID, first}, &st.OpeningCents); err != nil {
		return nil, err
	}
	moves, err := rowsOf[struct {
		Kind  string
		Cents int64
	}](t, "SELECT kind, sum(cents)::bigint FROM entries WHERE agency_id=$1 AND period=$2 GROUP BY 1", t.Agency.ID, first)
	if err != nil {
		return nil, err
	}
	for _, k := range entryKinds {
		st.Moves[k] = 0
	}
	st.ClosingCents = st.OpeningCents
	for _, m := range moves {
		st.Moves[m.Kind] = m.Cents
		switch m.Kind {
		case "charge":
			st.ClosingCents += m.Cents
		case "payer_adjustment":
			st.AdjustmentCents = m.Cents
		default:
			st.ClosingCents -= m.Cents
		}
	}
	st.CollectedCents = st.Moves["payer_payment"] + st.Moves["patient_payment"]
	// The balance is added up a second way, from every entry ever taken. If the two differ, the month stays open.
	var all int64
	if _, err := t.one("SELECT coalesce(sum("+effect+"),0)::bigint FROM entries WHERE agency_id=$1 AND period <= $2", []any{t.Agency.ID, first}, &all); err != nil {
		return nil, err
	}
	if all != st.ClosingCents {
		return nil, fmt.Errorf("agency %s, %s: %w: the statement ends at %d cents and the entries at %d", t.Agency.ID, month, errUneven, st.ClosingCents, all)
	}
	if st.ByPayer, err = rowsOf[PayerLine](t, `WITH firsts AS (
			SELECT DISTINCT ON (trip_id) trip_id, payer_kind, period FROM entries WHERE agency_id=$1 AND kind='charge' AND period <= $2 ORDER BY trip_id, period, saved_at, on_date, entry_id)
		SELECT k, (SELECT count(*) FROM firsts f WHERE f.payer_kind=k AND f.period=$2)::int,
			coalesce(sum(cents) FILTER (WHERE kind='charge'),0)::bigint, coalesce(sum(cents) FILTER (WHERE kind IN ('payer_payment','patient_payment')),0)::bigint
		FROM (SELECT payer_kind AS k, kind, cents FROM entries WHERE agency_id=$1 AND period=$2 AND kind IN ('charge','payer_payment','patient_payment')) x GROUP BY k ORDER BY 4 DESC, 1`, t.Agency.ID, first); err != nil {
		return nil, err
	}
	if _, err := t.one(`SELECT coalesce(sum(b) FILTER (WHERE age <= 30),0)::bigint, coalesce(sum(b) FILTER (WHERE age BETWEEN 31 AND 60),0)::bigint,
			coalesce(sum(b) FILTER (WHERE age BETWEEN 61 AND 90),0)::bigint, coalesce(sum(b) FILTER (WHERE age > 90),0)::bigint
		FROM (SELECT sum(`+effect+`) AS b, $3::date - coalesce(min(t.service_date), min(e.on_date)) AS age
			FROM entries e LEFT JOIN trips t USING (agency_id, trip_id) WHERE e.agency_id=$1 AND e.period <= $2 GROUP BY e.trip_id) x`,
		[]any{t.Agency.ID, first, last}, &st.AgingCents[0], &st.AgingCents[1], &st.AgingCents[2], &st.AgingCents[3]); err != nil {
		return nil, err
	}
	runs, err := t.runs(first, last)
	if err != nil {
		return nil, err
	}
	st.Runs, st.Missing = countRuns(runs), []RunState{}
	for _, r := range runs {
		if r.State == "missing" {
			st.Missing = append(st.Missing, r)
		}
	}
	if _, err := t.one("SELECT count(*) FROM entries WHERE agency_id=$1 AND period=$2 AND on_date < $2", []any{t.Agency.ID, first}, &st.LateCount); err != nil {
		return nil, err
	}
	st.Late, err = rowsOf[LateEntry](t, "SELECT entry_id, trip_id, on_date::text, kind, cents FROM entries WHERE agency_id=$1 AND period=$2 AND on_date < $2 ORDER BY on_date, entry_id LIMIT 200", t.Agency.ID, first)
	return st, err
}

// closesAt is the moment a month closes: 6 in the morning at the agency, on its closing day of the next month.
func (a *Agency) closesAt(month string) time.Time {
	loc, err := time.LoadLocation(a.Timezone)
	if err != nil {
		loc = time.UTC
	}
	d, _ := time.ParseInLocation("2006-01", NextMonth(month), loc)
	return time.Date(d.Year(), d.Month(), a.CloseDay, 6, 0, 0, 0, loc)
}

// CloseDue closes every month whose time has come, and drafts the invoices.
func (s *Service) CloseDue(ctx context.Context, agency string) (closed int, err error) {
	for {
		again := false
		err = s.In(ctx, agency, func(t *Tx) error {
			again = false
			was, err := t.lockMonth(true)
			if err != nil {
				return err
			}
			month := NextMonth(was)
			if t.Now.Before(t.Agency.closesAt(month)) {
				return t.draftInvoices()
			}
			st, err := t.build(month)
			if err != nil {
				return err
			}
			if err := t.exec("INSERT INTO statements (agency_id, period, opening_cents, closing_cents, collected_cents, body, closed_at) VALUES ($1,$2,$3,$4,$5,$6,$7)",
				agency, month+"-01", st.OpeningCents, st.ClosingCents, st.CollectedCents, mustJSON(st), t.Now); err != nil {
				return err
			}
			if err := t.exec("UPDATE agencies SET closed_through=$2 WHERE agency_id=$1", agency, month+"-01"); err != nil {
				return err
			}
			if err := t.tell("statement-"+month, "statement.ready", map[string]any{"month": month, "closing_cents": st.ClosingCents, "collected_cents": st.CollectedCents}); err != nil {
				return err
			}
			if err := t.log("the program", "month.closed", month, nil); err != nil {
				return err
			}
			again = true
			return t.draftInvoices()
		})
		if err != nil || !again {
			return closed, err
		}
		closed++
	}
}

// StatementLine is one closed month in a list.
type StatementLine struct {
	Month     string `json:"month"`
	Opening   int64  `json:"opening_cents"`
	Closing   int64  `json:"closing_cents"`
	Collected int64  `json:"collected_cents"`
}

// Statements lists the closed months, newest first.
func (s *Service) Statements(ctx context.Context, v *Viewer, agency string) (out []StatementLine, err error) {
	if err = v.can(agency, "statement"); err != nil {
		return
	}
	err = s.In(ctx, agency, func(t *Tx) (err error) {
		out, err = rowsOf[StatementLine](t, "SELECT to_char(period,'YYYY-MM'), opening_cents, closing_cents, collected_cents FROM statements WHERE agency_id=$1 ORDER BY period DESC", agency)
		return
	})
	return
}

// Statement reads one closed month.
func (s *Service) Statement(ctx context.Context, v *Viewer, agency, month string) (*Statement, error) {
	if err := v.can(agency, "statement"); err != nil {
		return nil, err
	}
	return s.statement(ctx, agency, month)
}

func (s *Service) statement(ctx context.Context, agency, month string) (*Statement, error) {
	if !goodDay(month + "-01") {
		return nil, ErrNotFound
	}
	st := &Statement{}
	return st, s.In(ctx, agency, func(t *Tx) error {
		var raw []byte
		ok, err := t.one("SELECT body FROM statements WHERE agency_id=$1 AND period=$2", []any{agency, month + "-01"}, &raw)
		if err == nil && !ok {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, st)
	})
}

// KeyStatement is the same for a machine key of that agency.
func (s *Service) KeyStatement(ctx context.Context, agency, month string) (*Statement, error) {
	return s.statement(ctx, agency, month)
}

// SoFar adds up the open month the way it would look if it closed now.
func (s *Service) SoFar(ctx context.Context, v *Viewer, agency string) (st *Statement, err error) {
	if err = v.can(agency, "statement"); err != nil {
		return
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		closed, err := t.lockMonth(false)
		if err == nil {
			st, err = t.build(NextMonth(closed))
		}
		return err
	})
	return
}
