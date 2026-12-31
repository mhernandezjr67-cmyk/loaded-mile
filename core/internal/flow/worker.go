package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// Speed runs business time faster than real time, for tests. 1 is normal.
var Speed = 1.0

// soon turns a real-time wait into a business time to look again.
func (s *Service) soon(d time.Duration) time.Time {
	return s.Now().Add(time.Duration(float64(d) * Speed))
}

var keepPanics bool // tests only

var afterLease = func() {} // tests only: a chance to freeze right after the lease is saved

const (
	maxAttempts = 8  // failures in a row before a person is asked
	maxDropped  = 10 // worker deaths on one trip before a person is asked
)

// backoff waits 30 seconds, then twice as long each time, up to an hour, with
// a little chance mixed in so trips do not all come back at once.
func backoff(attempt int) time.Duration {
	d := min(30*time.Second<<min(attempt, 10), time.Hour)
	return d*3/4 + rand.N(d/2)
}

// Run works day and night until ctx ends, with n trips in hand at a time. Any
// number of workers, on any number of machines, can run at once.
func (s *Service) Run(ctx context.Context, n int) {
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			for turn := i; ctx.Err() == nil; {
				did, err := s.pass(ctx, &turn)
				if err != nil && ctx.Err() == nil { // most likely the database is away
					slog.Error("worker", "error", err)
					did = 0
				}
				if did == 0 {
					sleep(ctx, 300*time.Millisecond+rand.N(400*time.Millisecond))
				}
			}
		})
	}
	wg.Go(func() {
		for ctx.Err() == nil {
			if ids, err := s.AgencyIDs(ctx); err == nil {
				for _, id := range ids {
					if err := s.PullPatientEvents(ctx, id); err != nil && ctx.Err() == nil {
						slog.Error("patient events", "agency", id, "error", err)
					}
				}
			}
			sleep(ctx, 5*time.Second)
		}
	})
	// On its own, so a slow payer service cannot hold up what patients sent us.
	wg.Go(func() {
		for ctx.Err() == nil {
			ids, _ := s.AgencyIDs(ctx)
			busy := false
			for _, id := range ids { // one trip each, so a big agency cannot starve a small one
				did, err := s.LateAnswer(ctx, id)
				if err != nil && ctx.Err() == nil {
					slog.Error("late answer", "agency", id, "error", err)
				}
				busy = busy || did && err == nil
			}
			if !busy {
				sleep(ctx, 5*time.Second)
			}
		}
	})
	wg.Wait()
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// pass gives every agency a turn, so a big one cannot starve a small one.
func (s *Service) pass(ctx context.Context, turn *int) (did int, err error) {
	ids, err := s.AgencyIDs(ctx)
	if err != nil {
		return 0, err
	}
	for range ids {
		id := ids[*turn%len(ids)]
		*turn++
		if s.rest.resting(id) {
			continue
		}
		worked, err := s.Step(ctx, id)
		if err != nil {
			return did, err
		}
		if worked {
			did++
			s.rest.end(id)
		} else {
			s.rest.begin(id)
		}
	}
	return did, nil
}

// LateAnswer looks once more for an answer from a payer that a person was asked
// to call. If it came, the question closes itself and the trip moves on. It
// reports false when no trip is due for a look.
func (s *Service) LateAnswer(ctx context.Context, agencyID string) (bool, error) {
	service := serviceOf[AwaitingPayment]
	if slices.Contains(s.down.closed(), service) {
		return false, nil
	}
	limit := time.Now().Add(s.Tune.Send)
	var claim, by, on string
	err := s.In(ctx, agencyID, func(t *Tx) error {
		claim, by, on = "", "", t.Today.Format(time.DateOnly)
		// The next look is saved first, so many workers do not ask at once.
		err := t.QueryRow(ctx, `UPDATE trips SET next_at=$3 WHERE agency_id=$1 AND trip_id = (
				SELECT t.trip_id FROM tasks k JOIN trips t USING (agency_id, trip_id)
				WHERE k.agency_id=$1 AND k.closed_at IS NULL AND k.reason IN ('payer_silent','forwarded_silent') AND t.status='needs_person' AND t.next_at <= $2
				ORDER BY t.next_at LIMIT 1 FOR UPDATE OF t SKIP LOCKED)
			RETURNING state->>'claim_id'`, agencyID, t.Now, t.Now.AddDate(0, 0, 3)).Scan(&claim)
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		c := Claim{ID: claim}
		if err := t.QueryRow(ctx, "SELECT forwarded_from, payer->>'kind' FROM claims WHERE agency_id=$1 AND claim_id=$2", agencyID, claim).Scan(&c.ForwardedFrom, &c.Payer.Kind); err != nil {
			return err
		}
		claim, by = c.askFor()
		return nil
	})
	if err != nil || claim == "" {
		return false, err
	}
	do, cancel := context.WithDeadline(ctx, limit)
	defer cancel()
	got, err := s.Out.Answer(do, agencyID, claim, by, on)
	if err != nil || got == nil {
		return true, err
	}
	raw, err := json.Marshal(got)
	if err == nil {
		_, err = s.TakeAnswer(ctx, agencyID, raw)
	}
	return true, err
}

// nextTrip takes the trip that has waited longest. While a service is down,
// thousands of trips can pile up behind it, all of them older than the ones that
// can still move, so nextTripInOutage looks at each working stage on its own
// instead of reading past the pile. Its status is glued to an empty text on
// purpose: that keeps PostgreSQL from using the indexes of moving trips and walking
// the pile all the same.
const (
	nextTrip = "SELECT " + tripColumns + ` FROM trips WHERE agency_id=$1 AND status='moving' AND next_at <= $2
		AND lease_until <= clock_timestamp() ORDER BY next_at LIMIT 1 FOR UPDATE SKIP LOCKED`
	nextTripInOutage = "SELECT " + tripColumns + ` FROM trips WHERE agency_id=$1 AND status||''='moving' AND next_at <= $2
		AND lease_until <= clock_timestamp() AND trip_id = ANY(ARRAY(
			SELECT one.trip_id FROM unnest($3::text[]) AS up(name) CROSS JOIN LATERAL (
				SELECT trip_id FROM trips WHERE agency_id=$1 AND status='moving' AND stage=up.name AND next_at <= $2
				AND lease_until <= clock_timestamp() ORDER BY stage, next_at LIMIT 50) one))
		ORDER BY next_at LIMIT 1 FOR UPDATE SKIP LOCKED`
)

// Step takes one trip that is due and moves it as far as it can go without
// waiting. It reports false when nothing is due.
//
// Crash safety: everything a stage decides is saved in one transaction, so a
// worker that dies leaves the trip exactly where it was. Before calling an
// outside service the worker saves a lease. If it dies, the lease runs out and
// another worker picks the trip up.
func (s *Service) Step(ctx context.Context, agencyID string) (worked bool, err error) {
	var id string
	var call *Call
	var token int64
	defer func() {
		if keepPanics {
			return
		}
		if p := recover(); p != nil {
			slog.Error("panic", "agency", agencyID, "trip", id, "panic", p, "stack", string(debug.Stack()))
			worked, err = true, s.failed(ctx, agencyID, id, token, fmt.Errorf("the program tripped on this trip: %v", p))
		}
	}()
	// The time limit for an outside call starts here, before the lease or the
	// "sending" record is saved. If it started after, a worker that froze in
	// between would wake up, think it had plenty of time, and send a claim that
	// another worker had already sent.
	limit := time.Now().Add(s.Tune.Send)
	due, args := nextTrip, []any{agencyID, nil}
	if closed := s.down.closed(); len(closed) > 0 {
		up := slices.DeleteFunc(slices.Clone(Stages), func(stage string) bool { return slices.Contains(closed, serviceOf[stage]) })
		due, args = nextTripInOutage, append(args, up)
	}
	err = s.In(ctx, agencyID, func(t *Tx) error {
		id, call = "", nil
		args[1] = t.Now
		tr, err := t.scanTrip(t.QueryRow(ctx, due, args...))
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		id = tr.ID
		// A lease that ran out means a worker died holding this trip.
		var held bool
		if err := t.QueryRow(ctx, "SELECT lease_until > '-infinity' FROM trips WHERE agency_id=$1 AND trip_id=$2", agencyID, id).Scan(&held); err != nil {
			return err
		}
		if held {
			tr.Dropped++
			if err := t.audit(id, "worker", "recovered", map[string]any{"stage": tr.Stage, "times": tr.Dropped}); err != nil {
				return err
			}
			if tr.Dropped >= maxDropped {
				tr.Dropped = 0
				return t.move(tr, stuck("kept_failing", "The worker stopped %d times while working on this trip.", maxDropped), "worker")
			}
		}
		for range 2 * len(Stages) {
			n, c, err := t.plan(tr)
			if err != nil {
				return err
			}
			if c != nil {
				call = c
				if err := t.save(tr); err != nil {
					return err
				}
				return t.QueryRow(ctx, `UPDATE trips SET lease_until = clock_timestamp() + $3 * interval '1 second'
					WHERE agency_id=$1 AND trip_id=$2 RETURNING lease_token`, agencyID, id, s.Tune.Lease.Seconds()).Scan(&token)
			}
			if err := t.move(tr, n, "worker"); err != nil {
				return err
			}
			if tr.Status != "moving" || tr.NextAt.After(t.Now) {
				return nil
			}
		}
		return errors.New("the trip went in circles")
	})
	if id == "" {
		return false, err
	}
	if err != nil {
		if ctx.Err() != nil || s.DB.Ping(ctx) != nil {
			return true, err // not this trip's fault
		}
		return true, s.failed(ctx, agencyID, id, 0, err)
	}
	if call == nil {
		return true, nil
	}

	afterLease()
	do, cancel := context.WithDeadline(ctx, limit)
	callErr := call.Do(do)
	cancel()
	if ctx.Err() != nil {
		// Shutting down. Give the last save a moment, so a normal stop leaves
		// nothing to recover.
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
	}
	var refused *Refused
	answered := callErr == nil || errors.As(callErr, &refused)
	down := s.report(ctx, call.Service, answered, callErr)

	err = s.In(ctx, agencyID, func(t *Tx) error {
		tr, err := t.Trip(id)
		if err != nil {
			return err
		}
		if call.Record != nil {
			if err := call.Record(t, callErr); err != nil {
				return err
			}
		}
		if tr.Token != token {
			return nil // someone else has the trip now; their view wins
		}
		tr.Dropped = 0
		if refused != nil && call.Record == nil {
			return t.move(tr, stuck("service_refused", "%s refused the request: %s", call.Service, refused.Text), "worker")
		}
		n := Next{}
		if callErr == nil || call.Record != nil {
			if n, err = call.Then(t, tr, callErr); err == nil {
				tr.Attempts = 0
				return t.move(tr, n, "worker")
			}
			if callErr == nil {
				return err
			}
		}
		// The service failed. That counts against this trip only if the service
		// has worked for some other trip since the last time it failed here.
		// During an outage nothing works, so nothing counts.
		var counts bool
		if err := t.QueryRow(ctx, `UPDATE trips SET failed_at=clock_timestamp() WHERE agency_id=$1 AND trip_id=$2
			RETURNING coalesce((SELECT last_ok FROM services WHERE name=$3) > (SELECT old.failed_at FROM trips old WHERE old.agency_id=$1 AND old.trip_id=$2), true)`,
			agencyID, id, call.Service).Scan(&counts); err != nil {
			return err
		}
		if counts && !down {
			tr.Attempts++
		}
		if tr.Attempts >= maxAttempts {
			return t.move(tr, stuck("kept_failing", "%s failed %d times: %s", call.Service, tr.Attempts, callErr), "worker")
		}
		tr.NextAt = t.Now.Add(backoff(tr.Attempts))
		return t.save(tr)
	})
	if err != nil && ctx.Err() == nil && s.DB.Ping(ctx) == nil {
		return true, s.failed(ctx, agencyID, id, token, err)
	}
	return true, err
}

// failed counts a failure that was undone, and asks a person after too many.
func (s *Service) failed(ctx context.Context, agencyID, id string, token int64, why error) error {
	slog.Error("step", "agency", agencyID, "trip", id, "error", why)
	return s.In(ctx, agencyID, func(t *Tx) error {
		tr, err := t.Trip(id)
		if err != nil {
			return err
		}
		if tr.Status != "moving" || tr.Leased && tr.Token != token {
			return nil
		}
		if tr.Attempts++; tr.Attempts >= maxAttempts {
			return t.move(tr, stuck("kept_failing", "This step failed %d times: %s", tr.Attempts, why), "worker")
		}
		tr.NextAt = t.Now.Add(backoff(tr.Attempts))
		return t.save(tr)
	})
}

// report keeps the breaker and the "is something down?" line up to date.
func (s *Service) report(ctx context.Context, service string, ok bool, why error) (down bool) {
	down, changed := s.down.report(service, ok, s.Tune.Cool)
	if !changed {
		return
	}
	var err error
	if ok {
		var tag pgconn.CommandTag
		tag, err = s.DB.Exec(ctx, `UPDATE services SET down_since=NULL WHERE name=$1 AND down_since IS NOT NULL`, service)
		if tag.RowsAffected() > 0 {
			slog.Info("service is back", "service", service)
		}
		if err == nil {
			_, err = s.DB.Exec(ctx, `INSERT INTO services (name, last_ok) VALUES ($1, clock_timestamp())
				ON CONFLICT (name) DO UPDATE SET last_ok=clock_timestamp()`, service)
		}
	} else {
		slog.Error("service is down", "service", service, "error", why)
		_, err = s.DB.Exec(ctx, `INSERT INTO services (name, down_since, last_error) VALUES ($1, now(), $2)
			ON CONFLICT (name) DO UPDATE SET down_since=coalesce(services.down_since, now()), last_error=$2`, service, fmt.Sprint(why))
	}
	if err != nil {
		slog.Error("services", "error", err)
	}
	return
}

// move carries out what a stage decided, saves the trip and writes it down.
func (t *Tx) move(tr *Trip, n Next, who string) error {
	at := n.At
	if at.IsZero() {
		at = t.Now
	}
	from := tr.Stage
	tr.NextAt, tr.Attempts = at, 0
	switch {
	case n.Stuck != "":
		tr.Status = "needs_person"
		by, err := t.actBy(tr, n.Stuck)
		if err != nil {
			return err
		}
		if err := t.exec(`INSERT INTO tasks (task_id, agency_id, trip_id, stage, reason, detail, opened_at, act_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			NewID("tsk"), t.Agency.ID, tr.ID, tr.Stage, n.Stuck, n.Detail, t.Now, by); err != nil {
			return err
		}
		if err := t.audit(tr.ID, who, "needs_person", map[string]any{"stage": from, "reason": n.Stuck, "detail": n.Detail}); err != nil {
			return err
		}
	case n.Finish != "":
		tr.Stage, tr.Status, tr.Outcome, tr.StageSince = Finished, "finished", n.Finish, t.Now
		if err := t.audit(tr.ID, who, "finished", map[string]any{"from": from, "outcome": n.Finish, "note": n.Note}); err != nil {
			return err
		}
		by := ""
		if err := t.QueryRow(t.ctx, "SELECT name FROM users WHERE user_id=$1", who).Scan(&by); err != nil && !isNoRows(err) {
			return err
		}
		if err := t.emit(tr.ID, "trip.finished", map[string]any{"outcome": n.Finish, "by": by}); err != nil {
			return err
		}
	default:
		tr.Status, tr.Outcome = "moving", ""
		if n.Stage != "" && n.Stage != tr.Stage {
			tr.Stage, tr.StageSince = n.Stage, t.Now
			if err := t.audit(tr.ID, who, "moved", map[string]any{"from": from, "to": n.Stage, "note": n.Note}); err != nil {
				return err
			}
		} else if n.Note != "" {
			if err := t.audit(tr.ID, who, "note", map[string]any{"stage": from, "note": n.Note}); err != nil {
				return err
			}
		}
	}
	return t.save(tr)
}
