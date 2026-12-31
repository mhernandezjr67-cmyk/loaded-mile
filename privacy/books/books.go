// Package books reads the joined program's books: whose each trip was, whether its money
// is settled, and when the last of it moved. It only reads there.
package books

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/privacy/book"
	"loadedmile/privacy/law"
)

// Agency is one agency as the joined program's setup.json has it.
type Agency struct {
	book.Agency
	medicare map[string]bool // payers that are Medicare or a Medicare plan
}

// Setup reads the agencies from app's setup.json.
func Setup(file string) ([]Agency, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var in struct {
		Agencies []struct {
			AgencyID string `json:"agency_id"`
			Zone     string `json:"timezone"`
			Billing  struct {
				Name    string `json:"name"`
				Address struct {
					Street string `json:"street"`
					City   string `json:"city"`
					State  string `json:"state"`
					Zip    string `json:"zip"`
				} `json:"address"`
			} `json:"billing"`
			Payers []struct {
				ID   string `json:"payer_id"`
				Kind string `json:"kind"`
			} `json:"payers"`
		} `json:"agencies"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	out := []Agency{}
	for _, a := range in.Agencies {
		x := Agency{medicare: map[string]bool{}}
		p := a.Billing.Address
		x.AgencyID, x.Name, x.Zone, x.State = a.AgencyID, a.Billing.Name, a.Zone, p.State
		if p.Street != "" {
			x.Address = p.Street + ", " + p.City + ", " + p.State + " " + p.Zip
		}
		for _, y := range a.Payers {
			x.medicare[y.ID] = y.Kind == "medicare" || y.Kind == "medicare_advantage"
		}
		out = append(out, x)
	}
	return out, nil
}

// Closed means that core and patient billing are done and no question is open. Money can
// still come later, and then the day of the last money moves with it.
const trips = `SELECT t.trip_id, t.stage = 'closed' AND NOT EXISTS (SELECT 1 FROM app.asks q WHERE q.agency_id = t.agency_id AND q.trip_id = t.trip_id AND q.closed_at IS NULL),
	coalesce(t.service_date::text, t.record#>>'{booking,service_date}', ''),
	coalesce(p#>>'{patient,last_name}', ''), coalesce(p#>>'{patient,first_name}', ''), coalesce(p#>>'{patient,birth_date}', ''),
	coalesce(t.record#>>'{booking,patient_name}', ''), coalesce(t.record->'order', '[]'),
	coalesce((SELECT max(x.date)::text FROM app.entries e JOIN app.txns x USING (agency_id, txn_id) WHERE e.agency_id = t.agency_id AND e.trip_id = t.trip_id), '')
	FROM app.trips t CROSS JOIN LATERAL (SELECT t.record->'chart'->'doc' AS p) d
	WHERE t.agency_id = $1 AND t.trip_id > $2 ORDER BY t.trip_id LIMIT 1000`

// Trips gives an agency's trips to f, a thousand at a time. A trip without a patient's name
// or a day is left out: nothing went out about it yet.
func Trips(ctx context.Context, db *pgx.Conn, a Agency, f func([]book.Trip) error) (n int, err error) {
	after := ""
	for {
		list, got := []book.Trip{}, 0
		err := pgx.BeginTxFunc(ctx, db, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			// The books show each agency only to who names it.
			if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", a.AgencyID); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, trips, a.AgencyID, after)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				t := book.Trip{AgencyID: a.AgencyID}
				var last, first, booked string
				var order []string
				if err := rows.Scan(&t.TripID, &t.Closed, &t.Service, &last, &first, &t.Patient.DOB, &booked, &order, &t.Money); err != nil {
					return err
				}
				got++
				after = t.TripID
				if t.Patient.Name = booked; last != "" {
					t.Patient.Name = last + ", " + first
				}
				for _, p := range order {
					t.Medicare = t.Medicare || a.medicare[p]
				}
				// A birth date that is no day counts as not known, and then the papers are kept.
				if _, err := law.Parse(t.Patient.DOB); err != nil {
					t.Patient.DOB = ""
				}
				if _, err := law.Parse(t.Service); t.Patient.Name != "" && err == nil {
					list = append(list, t)
				}
			}
			return rows.Err()
		})
		if err != nil {
			return n, err
		}
		if len(list) > 0 {
			if err := f(list); err != nil {
				return n, err
			}
		}
		n += len(list)
		if got < 1000 {
			return n, nil
		}
	}
}

// Connect opens the books with a login that may read them.
func Connect(ctx context.Context, dsn string) (*pgx.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return pgx.Connect(ctx, dsn)
}
