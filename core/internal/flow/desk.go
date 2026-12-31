package flow

import (
	"context"
	"slices"
	"strings"
	"time"
)

// What people need all day besides answering a question: a note, the next one,
// a day to look again, and starting many again at once.

// Filter picks part of the waiting work. Empty means all of it.
type Filter struct {
	Stage, Reason string
	Mine          string // one person's own, put aside or not
	Aside         bool   // only what was put aside until a later day
}

const asideNow = "coalesce(k.aside_until > $2::date, false)"

// Waiting lists waiting work: first what runs out of time within 30 days, then
// the oldest. What was put aside is left out until its day.
func (s *Service) Waiting(ctx context.Context, agencyID string, f Filter, limit int) (out []Task, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		return collect(t, &out, "SELECT "+taskColumns+` AND ($4='' OR k.stage=$4) AND ($5='' OR k.reason=$5) AND ($6='' OR k.taken_by=$6)
			AND ($6<>'' OR `+asideNow+` = $7) ORDER BY `+taskOrder+" LIMIT $8",
			agencyID, t.Today, t.Today.AddDate(0, 0, soonDays), f.Stage, f.Reason, f.Mine, f.Aside, limit)
	})
	return
}

// Kind is one reason with how many trips wait for it.
type Kind struct {
	Reason string
	Count  int
}

// Kinds counts the waiting work by reason, most first.
func (s *Service) Kinds(ctx context.Context, agencyID, stage string) (out []Kind, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		return collect(t, &out, `SELECT k.reason, count(*)::int FROM tasks k WHERE k.agency_id=$1 AND k.closed_at IS NULL AND NOT `+asideNow+`
			AND ($3='' OR k.stage=$3) GROUP BY 1 ORDER BY 2 DESC, 1`, agencyID, t.Today, stage)
	})
	return
}

// Next gives a person the next thing to do: from the same stage if there is one,
// and nothing that somebody else took. It is nil when all is done.
func (s *Service) Next(ctx context.Context, agencyID string, who User, stage string) (*Task, error) {
	for _, at := range slices.Compact([]string{stage, ""}) {
		list, err := s.Waiting(ctx, agencyID, Filter{Stage: at}, 200)
		if err != nil {
			return nil, err
		}
		for _, k := range list {
			if who.CanWork(k.Stage) && (k.TakenBy == "" || k.TakenBy == who.ID) {
				return &k, nil
			}
		}
	}
	return nil, nil
}

// Note writes a note on a trip, such as what a payer said on the phone. It goes
// in the audit log, so it cannot be changed later.
func (s *Service) Note(ctx context.Context, agencyID, trip string, who User, words string) error {
	words = strings.TrimSpace(words)
	if words == "" || len(words) > 4000 {
		return bad("need_words", "Write the note first. It can be up to about 600 words.")
	}
	if !oneOf(who.Role, "reviewer", "biller", "manager") {
		return forbidden("wrong_role", "Your role cannot do this.")
	}
	return s.In(ctx, agencyID, func(t *Tx) error {
		if _, err := t.Trip(trip); err != nil {
			return err
		}
		return t.audit(trip, who.ID, "note.added", map[string]any{"words": words})
	})
}

// longestAside keeps work from being put out of sight for good.
const longestAside = 90

// PutAside takes a task off the list until a day, and puts it in the person's
// name. An empty day brings it back now.
func (s *Service) PutAside(ctx context.Context, agencyID, trip string, who User, until, words string) error {
	return s.In(ctx, agencyID, func(t *Tx) error {
		if _, err := t.Trip(trip); err != nil {
			return err
		}
		k, err := t.openTask(trip)
		if err != nil {
			return err
		}
		if k == nil {
			return conflict("nothing_waiting", "Someone already took care of this.")
		}
		if !who.CanWork(k.Stage) {
			return forbidden("wrong_role", "Your role cannot do this.")
		}
		if k.TakenBy != "" && k.TakenBy != who.ID && who.Role != "manager" {
			return conflict("taken", "%s is working on this.", k.TakenName)
		}
		if until == "" {
			if err := t.exec("UPDATE tasks SET aside_until=NULL WHERE task_id=$1", k.ID); err != nil {
				return err
			}
			return t.audit(trip, who.ID, "task.brought_back", map[string]any{"task_id": k.ID})
		}
		on, ok := day(until)
		last := t.Today.AddDate(0, 0, longestAside)
		if !ok || !on.After(t.Today) || on.After(last) {
			return bad("bad_date", "Choose a day after today and no later than %s.", last.Format(time.DateOnly))
		}
		if k.ActBy != nil && !k.ActBy.Before(t.Today) && on.After(*k.ActBy) {
			return bad("too_late", "The last day it still helps is %s. Choose that day or an earlier one.", k.ActBy.Format(time.DateOnly))
		}
		if err := t.exec("UPDATE tasks SET aside_until=$2, taken_by=$3 WHERE task_id=$1", k.ID, on, who.ID); err != nil {
			return err
		}
		detail := map[string]any{"task_id": k.ID, "until": until}
		if words = strings.TrimSpace(words); len(words) > 4000 {
			return bad("need_words", "That is too long. It can be up to about 600 words.")
		} else if words != "" {
			detail["words"] = words
		}
		return t.audit(trip, who.ID, "task.put_aside", detail)
	})
}

// Again says how a whole group of trips can be started again at once: "retry"
// or "resend", or empty when each needs its own answer.
func Again(reason string) string {
	for _, action := range Reasons[reason].Actions {
		if oneOf(action, "retry", "resend") {
			return action
		}
	}
	return ""
}

// StartAgain does that for every trip waiting for one reason, up to 1,000, for
// example after the cause of many refusals was fixed. Those that somebody took or
// put aside are left alone. Each trip is saved by itself.
func (s *Service) StartAgain(ctx context.Context, agencyID string, who User, reason, stage string) (done, left int, err error) {
	action := Again(reason)
	if action == "" {
		return 0, 0, bad("one_by_one", "These need an answer each.")
	}
	list, err := s.Waiting(ctx, agencyID, Filter{Stage: stage, Reason: reason}, 1000)
	if err != nil {
		return 0, 0, err
	}
	for _, k := range list {
		if !who.CanWork(k.Stage) || k.TakenBy != "" && k.TakenBy != who.ID {
			left++
			continue
		}
		if err := s.Act(ctx, agencyID, k.TripID, who, action, Form{"task": k.ID}); err != nil {
			if ctx.Err() != nil {
				return done, left, ctx.Err()
			}
			left++
			continue
		}
		done++
	}
	return done, left, nil
}
