package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/hospital/match"
	"loadedmile/hospital/visit"
)

// Asker asks one hospital about one trip.
type Asker interface {
	Ask(ctx context.Context, h *visit.Hospital, t *match.Trip) ([]*visit.Event, error)
}

const (
	again   = 12 * time.Hour // between two questions about one trip
	askDays = 10             // for how many days after the ride. Insurance is often put right in the first week
)

// Question asks every hospital that takes questions about the trips that are due. It gives
// how many were asked, and until when to leave a busy server alone.
func (s *Store) Question(ctx context.Context, a Asker, rest map[string]time.Time) (int, error) {
	all, err := hospitals(ctx, s.DB)
	if err != nil {
		return 0, err
	}
	n := 0
	for i := range all {
		h := &all[i]
		if h.FHIR == nil || rest[h.HospitalID].After(s.Now()) {
			continue
		}
		rows, err := s.DB.Query(ctx, `SELECT `+rowFields+` FROM hospital.trip WHERE hospital_id = $1 AND state <> 'cancelled' AND birth IS NOT NULL AND last_name IS NOT NULL
			AND on_day BETWEEN $2::date - $3::int AND $2::date AND (asked_at IS NULL OR asked_at < $4) ORDER BY asked_at NULLS FIRST, on_day LIMIT 200`,
			h.HospitalID, s.Today(), askDays, s.Now().Add(-again))
		if err != nil {
			return n, err
		}
		due, err := pgx.CollectRows(rows, scanRow)
		if err != nil {
			return n, err
		}
		for _, r := range due {
			es, err := a.Ask(ctx, h, &r.Trip)
			if ctx.Err() != nil {
				return n, ctx.Err()
			}
			if err != nil {
				if err := s.count(ctx, s.DB, h.HospitalID, "ask_failed", err.Error(), 1); err != nil {
					return n, err
				}
				// One bad answer may be about one patient. A server that does not answer at all
				// is left alone for a while.
				wait := 5 * time.Minute
				var busy interface{ Rest() time.Duration }
				if errors.As(err, &busy) {
					wait = busy.Rest()
				}
				rest[h.HospitalID] = s.Now().Add(wait)
				if _, err := s.DB.Exec(ctx, "UPDATE hospital.trip SET asked_at = $3 WHERE agency_id = $1 AND trip_id = $2", r.AgencyID, r.TripID, s.Now().Add(wait-again)); err != nil {
					return n, err
				}
				break
			}
			n++
			if len(es) > 0 {
				if _, err := s.Take(ctx, h.HospitalID, es, "the hospital's server"); err != nil {
					return n, err
				}
			}
			if _, err := s.DB.Exec(ctx, "UPDATE hospital.trip SET asked_at = $3 WHERE agency_id = $1 AND trip_id = $2", r.AgencyID, r.TripID, s.Now()); err != nil {
				return n, err
			}
			if err := s.count(ctx, s.DB, h.HospitalID, "asked", "", 1); err != nil {
				return n, err
			}
		}
	}
	return n, nil
}
