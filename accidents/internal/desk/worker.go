package desk

import (
	"context"
	"log/slog"
	"time"
)

// Worker does what the calendar asks for: it decides every open accident again each day,
// because waiting times end, letters come due and deadlines come near.
type Worker struct {
	S     *Service
	Every time.Duration
}

// Tick does one round and returns how many patients or agencies failed.
func (w *Worker) Tick(ctx context.Context) (failed int) {
	l, err := w.S.Agencies(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("reading the agencies", "error", err)
		}
		return 1
	}
	for _, a := range l {
		n, bad, err := w.S.Today(ctx, a.ID)
		if n > 0 {
			slog.Info("looked at open accidents", "agency", a.ID, "patients", n)
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("daily work", "agency", a.ID, "error", err)
			failed++
		}
		failed += bad
	}
	return failed
}

// Run ticks until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	for {
		w.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(w.Every):
		}
	}
}

// Today decides every open accident of an agency that was not looked at today, each
// patient in a transaction of its own, so one that fails does not stop the others.
func (s *Service) Today(ctx context.Context, agency string) (done, failed int, err error) {
	var patients []struct{ ID, Trip string }
	err = s.In(ctx, agency, func(t *Tx) (err error) {
		patients, err = rowsOf[struct{ ID, Trip string }](t, "SELECT patient_id, min(trip_id) FROM trips WHERE agency_id=$1 AND state NOT IN ('none','done') AND decided_on < $2 GROUP BY 1 ORDER BY 1", agency, t.Today)
		return
	})
	if err != nil {
		return 0, 0, err
	}
	for _, p := range patients {
		err := s.In(ctx, agency, func(t *Tx) error {
			if err := t.lock(p.ID); err != nil {
				return err
			}
			return t.settle(p.ID)
		})
		switch {
		case ctx.Err() != nil:
			return done, failed, ctx.Err()
		case err != nil:
			slog.Error("an accident could not be decided", "agency", agency, "trip", p.Trip, "error", err)
			failed++
		default:
			done++
		}
	}
	return done, failed, nil
}
