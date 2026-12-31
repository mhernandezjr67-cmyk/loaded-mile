package main

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// tripList reads from app what the mailroom has to know before the mail comes.
// app writes no such list yet and the mailroom reads its list only when it
// starts (FOUND.md), so here somebody makes a fresh one before every reading.
func tripList(ctx context.Context, dsn string, agencies []string) ([]bookTrip, error) {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	defer c.Close(ctx)
	out := []bookTrip{}
	for _, a := range agencies {
		err := pgx.BeginTxFunc(ctx, c, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", a); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, `SELECT trip_id, claim_id, coalesce(service_date::text, b->>'service_date', ''),
				coalesce(p->>'last_name', regexp_replace(b->>'patient_name', '^.* ', '')), coalesce(p->>'first_name', regexp_replace(b->>'patient_name', ' [^ ]*$', '')), coalesce(p->>'middle_name',''), coalesce(p->>'birth_date',''),
				coalesce(m->>'pickup_name', b->>'origin_name', ''), coalesce(m->>'destination_name', b->>'destination_name', '')
				FROM (SELECT trip_id, claim_id, service_date, record->'chart'->'doc'->'patient' p, record->'chart'->'doc'->'transport' m, record->'booking' b FROM app.trips WHERE agency_id=$1) t
				WHERE coalesce(p->>'last_name', b->>'patient_name') <> '' ORDER BY trip_id`, a)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				t := bookTrip{Agency: a}
				var last, first, middle, born string
				if err := rows.Scan(&t.Trip, &t.Claim, &t.Day, &last, &first, &middle, &born, &t.Origin, &t.Destination); err != nil {
					return err
				}
				if middle != "" {
					first += " " + middle
				}
				t.Patient = map[string]string{"name": last + ", " + first, "dob": born}
				out = append(out, t)
			}
			return rows.Err()
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
