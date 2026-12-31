package flow

import (
	"context"
	"maps"
	"slices"
	"time"
)

// Somebody on dialysis has a trip every other day. When their member number is
// wrong, 13 trips wait for the same thing. A person fixes it once.

// shared are the actions that mean the same on every trip of a patient. Facts, miles,
// papers and appeals are about one trip.
var shared = []string{"insurance", "retry", "to_patient", "close"}

// Shared says whether an action can be done for several trips at once.
func Shared(action string) bool { return slices.Contains(shared, action) }

// Alike is another trip of the same patient that waits for the same reason.
type Alike struct {
	TripID      string
	ServiceDate time.Time
	Task        string
}

// alike finds them. They wait at the same stage, for the same reason, with the same
// insurance, and nobody else has taken them.
func (t *Tx) alike(tr *Trip, k *Task, who string) (out []Alike, err error) {
	if k == nil || !slices.ContainsFunc(Reasons[k.Reason].Actions, func(a string) bool { return slices.Contains(shared, a) }) {
		return nil, nil
	}
	kind, member := "", ""
	if p := tr.payer(); p != nil {
		kind, member = p.Kind, p.MemberID
	}
	err = collect(t, &out, `WITH mine AS MATERIALIZED (SELECT agency_id, trip_id, date_of_service, coalesce(fixes->'payers', chart->'payers') -> coalesce((state->>'payer')::int, 0) AS p
			FROM trips WHERE agency_id=$1 AND person_key=$2 AND trip_id<>$3 AND status='needs_person')
		SELECT m.trip_id, m.date_of_service, k.task_id FROM mine m JOIN tasks k USING (agency_id, trip_id)
		WHERE k.closed_at IS NULL AND k.reason=$4 AND k.stage=$5 AND coalesce(k.taken_by, $6)=$6 AND coalesce(p->>'kind','')=$7 AND coalesce(p->>'member_id','')=$8
		ORDER BY m.date_of_service, m.trip_id LIMIT 200`, t.Agency.ID, tr.PersonKey, tr.ID, k.Reason, k.Stage, who, kind, member)
	return
}

// AlikeTrips lists the patient's other trips that wait for the same thing.
func (s *Service) AlikeTrips(ctx context.Context, agencyID, trip string, who User) (out []Alike, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		tr, err := t.Trip(trip)
		if err != nil {
			return err
		}
		k, err := t.openTask(trip)
		if err != nil {
			return err
		}
		out, err = t.alike(tr, k, who.ID)
		return err
	})
	return
}

// ActAlike does Act, and then the same for the patient's other trips that wait for
// the same reason. Each is a decision of its own in the log. One that has changed in
// the meantime is left for a person. n counts all that were done, left the others.
func (s *Service) ActAlike(ctx context.Context, agencyID, trip string, who User, action string, f Form) (n, left int, err error) {
	if !slices.Contains(shared, action) {
		return 0, 0, bad("one_by_one", "These need an answer each.")
	}
	var others []Alike
	if others, err = s.AlikeTrips(ctx, agencyID, trip, who); err != nil { // before the first one changes
		return 0, 0, err
	}
	if err := s.Act(ctx, agencyID, trip, who, action, f); err != nil {
		return 0, 0, err
	}
	n = 1
	for _, o := range others {
		same := maps.Clone(f)
		same["task"] = o.Task
		if err := s.Act(ctx, agencyID, o.TripID, who, action, same); err != nil {
			if ctx.Err() != nil {
				return n, left, ctx.Err()
			}
			left++
			continue
		}
		n++
	}
	return n, left, nil
}
