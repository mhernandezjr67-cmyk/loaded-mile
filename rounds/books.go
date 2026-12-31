package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/app/parts"
	"loadedmile/claims/engine"
	"loadedmile/demo/payments"
)

// Ride is one trip as the joined program's books have it. Nothing here is ever
// written back.
type Ride struct {
	Agency, Trip, Claim, Stage, Outcome, Day string
	Order                                    []string // payers, first one first
	Lines                                    []payments.ClaimLine
	Emergency                                bool
	Coverage                                 *parts.Coverage
	Chart                                    *engine.Trip // nil until the crew has finished it
	Booked                                   bool
	Filings                                  []Filing
	Postings                                 []payments.Posting
}

type Filing struct {
	ID, Payer, Status, Accepted string
	Cents                       int64
}

// Open says that no claim for the trip has left yet and one still may.
func (r *Ride) Open() bool {
	return r.Stage != "closed" && len(r.Filings) == 0
}

// Paid is what one payer has paid so far, without what it took back.
func (r *Ride) Paid(payer string) (n int64) {
	for _, p := range r.Postings {
		if p.PayerID == payer {
			n += p.PaidCents
		}
	}
	return
}

// books reads one agency's trips since a day, all from one moment.
func books(ctx context.Context, db *pgx.Conn, a *parts.Agency, since string) ([]*Ride, error) {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // it only read
	if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true), set_config('statement_timeout', '120s', true)", a.AgencyID); err != nil {
		return nil, err
	}
	out, at := []*Ride{}, map[string]*Ride{}
	rows, err := tx.Query(ctx, `SELECT trip_id, claim_id, stage, outcome, coalesce(service_date::text, record#>>'{booking,service_date}', ''), record ? 'booking', record#>'{chart,doc}',
		jsonb_build_object('order', record->'order', 'lines', record->'lines', 'emergency', record->'emergency', 'coverage', record->'coverage')
		FROM app.trips WHERE agency_id=$1 AND coalesce(service_date::text, record#>>'{booking,service_date}', '9999') >= $2 ORDER BY trip_id`, a.AgencyID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		r := &Ride{Agency: a.AgencyID}
		var chart, rec []byte
		if err := rows.Scan(&r.Trip, &r.Claim, &r.Stage, &r.Outcome, &r.Day, &r.Booked, &chart, &rec); err != nil {
			return nil, err
		}
		var x struct {
			Order    []string             `json:"order"`
			Lines    []payments.ClaimLine `json:"lines"`
			Emerg    bool                 `json:"emergency"`
			Coverage *parts.Coverage      `json:"coverage"`
		}
		if err := json.Unmarshal(rec, &x); err != nil {
			return nil, fmt.Errorf("trip %s: %w", r.Trip, err)
		}
		r.Order, r.Lines, r.Emergency, r.Coverage = x.Order, x.Lines, x.Emerg, x.Coverage
		if len(chart) > 0 && string(chart) != "null" {
			c, err := parts.TranslateChart(a, r.Trip, chart)
			if err != nil {
				return nil, err
			}
			r.Chart = &c.Trip
		}
		out, at[r.Trip] = append(out, r), r
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, "SELECT trip_id, filing_id, payer_id, status, coalesce(accepted_on::text,''), charge_cents FROM app.filings WHERE agency_id=$1 ORDER BY trip_id, cover, attempt", a.AgencyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var trip string
		var f Filing
		if err := rows.Scan(&trip, &f.ID, &f.Payer, &f.Status, &f.Accepted, &f.Cents); err != nil {
			return nil, err
		}
		if r := at[trip]; r != nil {
			r.Filings = append(r.Filings, f)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, "SELECT trip_id, body FROM app.postings WHERE agency_id=$1 ORDER BY seq", a.AgencyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var trip string
		var raw []byte
		if err := rows.Scan(&trip, &raw); err != nil {
			return nil, err
		}
		if r := at[trip]; r != nil {
			var p payments.Posting
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, fmt.Errorf("trip %s: %w", trip, err)
			}
			r.Postings = append(r.Postings, p)
		}
	}
	return out, rows.Err()
}

// today is the day it is for an agency.
func today(a *parts.Agency, now time.Time) string {
	if z, err := time.LoadLocation(a.Timezone); err == nil && a.Timezone != "" {
		now = now.In(z)
	}
	return now.Format(time.DateOnly)
}

func payerOf(a *parts.Agency, id string) *parts.Payer {
	for i := range a.Payers {
		if a.Payers[i].PayerID == id {
			return &a.Payers[i]
		}
	}
	return nil
}
