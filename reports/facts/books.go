package facts

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // Windows has no list of time zones

	"github.com/jackc/pgx/v5"
)

// Setup is what this program needs of the joined program's setup.json.
type Setup struct {
	Agencies []struct {
		AgencyID string `json:"agency_id"`
		Timezone string `json:"timezone"`
		Billing  struct {
			Name string `json:"name"`
		} `json:"billing"`
		Payers []PayerInfo `json:"payers"`
	} `json:"agencies"`
}

func ReadSetup(path string) (*Setup, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s := &Setup{}
	return s, json.Unmarshal(raw, s)
}

// Books reads one agency from the joined program's tables. It only reads, in one snapshot, so that money and trips belong
// together. A kind of money it does not know stops it: a report that leaves something out is worse than none.
func Books(ctx context.Context, db *pgx.Conn, set *Setup, agency string) (*Agency, error) {
	a := &Agency{AgencyID: agency, Crew: map[string]string{}, Trips: []Trip{}}
	zone := time.UTC
	for _, x := range set.Agencies {
		if x.AgencyID == agency {
			a.Name, a.Payers = x.Billing.Name, x.Payers
			if x.Timezone != "" {
				z, err := time.LoadLocation(x.Timezone)
				if err != nil {
					return nil, fmt.Errorf("agency %s: %w", agency, err)
				}
				zone = z
			}
		}
	}
	if a.Payers == nil {
		return nil, fmt.Errorf("the setup does not know agency %s", agency)
	}
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // it only read
	if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", agency); err != nil {
		return nil, err
	}
	at := map[string]int{}
	trip := func(id string) *Trip {
		if i, ok := at[id]; ok {
			return &a.Trips[i]
		}
		return nil
	}
	day := func(t time.Time) Day { return Of(t.In(zone)) }

	type tripRow struct {
		id, outcome string
		service     *time.Time
		record      []byte
		closed      *time.Time
	}
	rows, err := collect(ctx, tx, func(r pgx.CollectableRow) (t tripRow, err error) {
		return t, r.Scan(&t.id, &t.outcome, &t.service, &t.record, &t.closed)
	}, `SELECT trip_id, outcome, service_date::timestamp, jsonb_build_object('order', record->'order', 'lines', record->'lines', 'emergency', record->'emergency', 'crew', record#>'{chart,doc,crew}', 'booking_day', record#>'{booking,service_date}'), closed_at
		FROM app.trips WHERE agency_id=$1 ORDER BY trip_id`, agency)
	if err != nil {
		return nil, err
	}
	for _, x := range rows {
		var rec struct {
			Order []string `json:"order"`
			Lines []struct {
				Code string `json:"code"`
			} `json:"lines"`
			Emergency  bool   `json:"emergency"`
			BookingDay string `json:"booking_day"`
			Crew       []struct {
				UserID *string `json:"user_id"`
			} `json:"crew"`
		}
		if err := json.Unmarshal(x.record, &rec); err != nil {
			return nil, fmt.Errorf("trip %s: %w", x.id, err)
		}
		t := Trip{TripID: x.id, Payers: rec.Order, Emergency: rec.Emergency, Outcome: x.outcome}
		if t.Payers == nil {
			t.Payers = []string{}
		}
		if x.service != nil {
			t.Service = Of(*x.service)
		} else if rec.BookingDay != "" {
			if t.Service, err = Date(rec.BookingDay); err != nil {
				return nil, fmt.Errorf("trip %s: %w", x.id, err)
			}
		}
		for _, l := range rec.Lines {
			if l.Code != "A0425" && t.Level == "" {
				t.Level = l.Code
			}
		}
		for _, c := range rec.Crew {
			if c.UserID != nil && *c.UserID != "" && !slices.Contains(t.Crew, *c.UserID) {
				t.Crew = append(t.Crew, *c.UserID)
			}
		}
		if x.closed != nil {
			t.Closed = day(*x.closed)
		}
		t.NoRide = x.outcome == "nobody_transported" || x.outcome == "cancelled"
		at[x.id] = len(a.Trips)
		a.Trips = append(a.Trips, t)
	}

	type step struct {
		trip, what string
		at         time.Time
		detail     []byte
	}
	steps, err := collect(ctx, tx, func(r pgx.CollectableRow) (s step, err error) { return s, r.Scan(&s.trip, &s.what, &s.at, &s.detail) },
		`SELECT trip_id, what, at, detail FROM app.steps WHERE agency_id=$1 AND what = ANY($2) ORDER BY trip_id, seq`, agency,
		[]string{"trip.started", "chart.finished", "charged", "patient.billed", "document.needed", "claim.refused", "claim.sent", "appeal.mailed", "closed", "reopened"})
	if err != nil {
		return nil, err
	}
	refused, sent := map[string]Day{}, map[string]Day{} // by claim number: the first time
	byName := map[string]string{}
	for _, p := range a.Payers {
		byName[p.Name] = p.PayerID
	}
	closed := map[string]Day{}
	for _, s := range steps {
		t, d := trip(s.trip), day(s.at)
		var det struct {
			Document string `json:"document"`
			ClaimID  string `json:"claim_id"`
			Payer    string `json:"payer"`
		}
		if err := json.Unmarshal(s.detail, &det); err != nil {
			return nil, fmt.Errorf("trip %s: %w", s.trip, err)
		}
		first := func(x *Day) {
			if *x == None {
				*x = d
			}
		}
		switch s.what {
		case "trip.started":
			first(&t.Started)
		case "chart.finished":
			first(&t.Chart)
		case "charged":
			first(&t.Charged)
		case "patient.billed":
			first(&t.Billed)
		case "document.needed":
			t.Papers = append(t.Papers, Asked{d, det.Document})
		case "claim.refused":
			if refused[det.ClaimID] == None {
				refused[det.ClaimID] = d
			}
		case "claim.sent": // sent again under the same number, the books keep only the last day
			if sent[det.ClaimID] == None {
				sent[det.ClaimID] = d
			}
		case "appeal.mailed":
			t.Appeals = append(t.Appeals, Appeal{d, byName[det.Payer]})
		case "closed":
			closed[s.trip] = d
		case "reopened":
			if c := closed[s.trip]; c != None {
				t.Reopened = append(t.Reopened, Span{c, d})
			}
		}
	}

	type filing struct {
		id, trip, payer, freq, status string
		cover, attempt                int
		sent, accepted                *time.Time
	}
	filings, err := collect(ctx, tx, func(r pgx.CollectableRow) (f filing, err error) {
		return f, r.Scan(&f.id, &f.trip, &f.payer, &f.freq, &f.status, &f.cover, &f.attempt, &f.sent, &f.accepted)
	}, `SELECT filing_id, trip_id, payer_id, frequency, status, cover, attempt, sent_on::timestamp, accepted_on::timestamp FROM app.filings WHERE agency_id=$1 ORDER BY trip_id, cover, attempt`, agency)
	if err != nil {
		return nil, err
	}
	for i, f := range filings {
		c := Claim{ClaimID: f.id, Payer: f.payer, Cover: f.cover, Attempt: f.attempt, Correct: f.freq == "7", Refused: refused[f.id], Crossed: f.status == "crossed_over"}
		if c.Sent = sent[f.id]; c.Sent == None && f.sent != nil {
			c.Sent = Of(*f.sent)
		}
		if f.accepted != nil {
			c.Accepted = Of(*f.accepted)
		}
		if f.status == "replaced" || f.status == "given_up" { // the books keep no day for this; the next try's day, or the refusal's
			c.Withdrawn = c.Refused
			if i+1 < len(filings) && filings[i+1].trip == f.trip && filings[i+1].cover == f.cover && filings[i+1].sent != nil {
				c.Withdrawn = Of(*filings[i+1].sent)
			}
		}
		t := trip(f.trip)
		t.Claims = append(t.Claims, c)
	}

	type posting struct {
		trip, payer, answer, status, day, trace string
		paid                                    int64
		adj                                     []byte
	}
	postings, err := collect(ctx, tx, func(r pgx.CollectableRow) (p posting, err error) {
		return p, r.Scan(&p.trip, &p.payer, &p.answer, &p.status, &p.day, &p.trace, &p.paid, &p.adj)
	}, `SELECT trip_id, payer_id, body->>'answer_id', coalesce(body->>'claim_status',''), coalesce(body->>'date',''), trace, paid_cents, coalesce(body->'adjustments','[]') FROM app.postings WHERE agency_id=$1 ORDER BY seq`, agency)
	if err != nil {
		return nil, err
	}
	type deposit struct {
		trace string
		day   time.Time
	}
	deposits, err := collect(ctx, tx, func(r pgx.CollectableRow) (d deposit, err error) { return d, r.Scan(&d.trace, &d.day) },
		`SELECT trace, min(date)::timestamp FROM app.deposits WHERE agency_id=$1 AND trace<>'' AND amount_cents>0 GROUP BY trace`, agency)
	if err != nil {
		return nil, err
	}
	banked := map[string]Day{}
	for _, x := range deposits {
		banked[x.trace] = Of(x.day)
	}
	which := map[string]int{}
	for _, p := range postings {
		t := trip(p.trip)
		if t == nil {
			return nil, fmt.Errorf("a payer's answer names trip %s, which is not in the books", p.trip)
		}
		d, err := Date(p.day)
		if err != nil {
			return nil, fmt.Errorf("an answer to trip %s: %w", p.trip, err)
		}
		key := p.trip + "|" + p.payer + "|" + p.answer
		i, ok := which[key]
		if !ok {
			i = len(t.Answers)
			which[key] = i
			t.Answers = append(t.Answers, Answer{Day: d, Payer: p.payer, Denied: p.status == "4", Undone: p.status == "22", Banked: banked[p.trace]})
		}
		x := &t.Answers[i]
		x.Paid += p.paid
		var adj []struct {
			Group  string `json:"group"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(p.adj, &adj); err != nil {
			return nil, err
		}
		if x.Denied {
			for _, r := range adj {
				if !slices.Contains(x.Reasons, r.Reason) && r.Reason != "45" {
					x.Reasons = append(x.Reasons, r.Reason)
				}
			}
			slices.Sort(x.Reasons)
		}
	}

	type entry struct {
		kind, memo, trip, account string
		day                       time.Time
		cents                     int64
	}
	entries, err := collect(ctx, tx, func(r pgx.CollectableRow) (e entry, err error) {
		return e, r.Scan(&e.kind, &e.memo, &e.trip, &e.account, &e.day, &e.cents)
	}, `SELECT x.kind, x.memo, e.trip_id, e.account, x.date::timestamp, e.cents FROM app.txns x JOIN app.entries e USING (agency_id, txn_id) WHERE x.agency_id=$1 AND e.account <> 'owed' ORDER BY x.txn_id, e.account`, agency)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		m := Money{Day: Of(e.day), Cents: -e.cents}
		who, _, _ := strings.Cut(e.memo, " ")
		switch {
		case e.kind == "deposit", e.kind == "deposit_corrected", e.kind == "payer_adjustment", e.kind == "charge" && e.account != "charges":
			continue // the bank's side of money that is already counted, and interest, which pays no trip
		case e.account == "charges":
			m.Kind, m.Cents = Charge, -e.cents
		case e.kind == "payer_payment" && e.account == "payer_cash_due", e.kind == "refund_to_payer" && e.account == "bank", e.kind == "refund_after_review" && e.account == "bank":
			m.Kind, m.Payer = Payer, who
		case e.account == "card_payments":
			m.Kind = Patient
		case e.account == "contractual":
			m.Kind = Contractual
		case e.account == "written_off":
			m.Kind = WrittenOff
		case e.account == "collections":
			m.Kind = Collections
		default:
			return nil, fmt.Errorf("agency %s: the books hold %q on %q, which this program does not know. It has to be taught first", agency, e.kind, e.account)
		}
		t := trip(e.trip)
		if t == nil {
			return nil, fmt.Errorf("money of kind %q names trip %q, which is not in the books", e.kind, e.trip)
		}
		t.Money = append(t.Money, m)
	}

	type ask struct {
		trip, code string
		cents      int64
		opened     time.Time
		closed     *time.Time
	}
	asks, err := collect(ctx, tx, func(r pgx.CollectableRow) (q ask, err error) {
		return q, r.Scan(&q.trip, &q.code, &q.cents, &q.opened, &q.closed)
	}, `SELECT trip_id, code, amount_cents, opened_at, closed_at FROM app.asks WHERE agency_id=$1 ORDER BY opened_at, ask_id`, agency)
	if err != nil {
		return nil, err
	}
	for _, q := range asks {
		t := trip(q.trip)
		if t == nil {
			continue // a question about a bank line or a file, not about a trip
		}
		x := Question{Code: q.code, Opened: day(q.opened), Cents: q.cents}
		if q.closed != nil {
			x.Closed = day(*q.closed)
		}
		t.Questions = append(t.Questions, x)
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT coalesce(max(at), now()) FROM app.steps WHERE agency_id=$1`, agency).Scan(&now); err != nil {
		return nil, err
	}
	a.Read = day(now)
	a.Clean()
	return a, a.Check()
}

func collect[T any](ctx context.Context, tx pgx.Tx, scan pgx.RowToFunc[T], sql string, args ...any) ([]T, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scan)
}
