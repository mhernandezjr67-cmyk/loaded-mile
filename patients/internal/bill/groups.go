package bill

import (
	"context"
	"slices"
	"time"
)

// What somebody says once for several of their bills. Every bill still gets its own
// request, its own pause and its own approval by a second person, so nothing here
// weakens a rule. The group only saves saying and answering the same thing 13 times.

// alsoFor does f for a trip, and for the person's other bills that are open, owed and
// fit take. All of it counts or none of it. n is how many bills it was.
func (s *Service) alsoFor(ctx context.Context, agencyID, trip string, take func(*Account) bool, f func(*Tx, *Account) error) (n int, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		n, t.group = 1, NewID("grp")
		a, err := t.Account(trip)
		if err != nil {
			return err
		}
		ids, err := t.together(a)
		if err != nil {
			return err
		}
		if a.EstateRep != "" || a.PausedFor(PauseDeath) {
			ids = nil
		}
		if err := f(t, a); err != nil {
			return err
		}
		if err := t.settle(a); err != nil {
			return err
		}
		for _, id := range ids {
			o, err := t.Account(id)
			if err != nil {
				return err
			}
			if o.Status != "open" || o.Balance <= 0 || !take(o) {
				continue
			}
			if err := f(t, o); err != nil {
				return err
			}
			if err := t.settle(o); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return
}

// AddInsuranceToAll is AddInsurance for all the person's bills, except for trips from
// before the insurance started.
func (s *Service) AddInsuranceToAll(ctx context.Context, agencyID, trip string, in Insurance) (n int, err error) {
	if err := in.check(); err != nil {
		return 0, err
	}
	fits := func(a *Account) bool {
		if in.StartedOn != "" && a.ServiceDate.Format(time.DateOnly) < in.StartedOn {
			return false
		}
		// One that waits for insurance only is corrected with the others.
		return !a.Paused() || a.PausedFor(PauseInsurance) && len(a.Pauses) == 1
	}
	return s.alsoFor(ctx, agencyID, trip, fits, func(t *Tx, a *Account) error {
		_, err := t.addInsurance(a, in)
		return err
	})
}

// AskForHelpWithAll is AskForHelp for all the person's bills.
func (s *Service) AskForHelpWithAll(ctx context.Context, agencyID, trip string, h Help) (n int, err error) {
	if err := h.check(); err != nil {
		return 0, err
	}
	return s.alsoFor(ctx, agencyID, trip, func(a *Account) bool { return !a.Paused() }, func(t *Tx, a *Account) error { return t.askForHelp(a, h) })
}

// inGroup does f for every bill whose request of one kind was made together with the
// one on this trip, and still waits for staff.
func (s *Service) inGroup(ctx context.Context, agencyID, trip, kind string, f func(*Tx, *Account) error) error {
	return s.In(ctx, agencyID, func(t *Tx) error {
		a, err := t.Account(trip)
		if err != nil {
			return err
		}
		id, err := t.openRequest(a, kind)
		if err != nil {
			return err
		}
		ids := []string{trip}
		if err := collectIDs(t, &ids, `SELECT trip_id FROM requests WHERE agency_id=$1 AND kind=$2 AND status='open' AND trip_id<>$3 AND group_id <> ''
			AND group_id = (SELECT group_id FROM requests WHERE request_id=$4) ORDER BY trip_id`, agencyID, kind, trip, id); err != nil {
			return err
		}
		for _, id := range ids {
			if id != trip {
				if a, err = t.Account(id); err != nil {
					return err
				}
				if _, err := t.openRequest(a, kind); err != nil { // decided while we waited for the lock
					return err
				}
			}
			if err := f(t, a); err != nil {
				return err
			}
			if err := t.settle(a); err != nil {
				return err
			}
		}
		return nil
	})
}

// AnswerAll gives the same answer to everything the person asked for together.
func (s *Service) AnswerAll(ctx context.Context, agencyID, trip string, who Staff, kind, words string) error {
	words, err := needWords(words)
	if err != nil {
		return err
	}
	return s.inGroup(ctx, agencyID, trip, kind, func(t *Tx, a *Account) error { return t.answerRequest(a, who, kind, words) })
}

// ForgiveAll asks to forgive the same share of every bill the person asked about
// together. Each bill becomes a request of its own for an approver.
func (s *Service) ForgiveAll(ctx context.Context, agencyID, trip string, who Staff, percent int, words string) error {
	words, err := needWords(words)
	if err != nil {
		return err
	}
	if percent < 1 || percent > 100 {
		return bad("bad_amount", "Enter a share from 1 to 100 percent.")
	}
	return s.inGroup(ctx, agencyID, trip, "help", func(t *Tx, a *Account) error {
		// In the patient's favor, down to the cent.
		return t.askWriteOff(a, who, "help", (a.Balance*int64(percent)+99)/100, words)
	})
}

// DecideAll decides everything that was asked together. One that cannot be decided
// stops them all, so that an approver always knows what they approved.
func (s *Service) DecideAll(ctx context.Context, agencyID, approvalID string, who Staff, approve bool, words string) error {
	if err := mayDecide(who, words); err != nil {
		return err
	}
	return s.In(ctx, agencyID, func(t *Tx) error {
		ids := []string{approvalID}
		if err := collectIDs(t, &ids, `SELECT o.approval_id FROM approvals o JOIN approvals p ON p.agency_id=$1 AND p.approval_id=$2 AND o.group_id=p.group_id AND o.kind=p.kind AND o.asked_by=p.asked_by
			WHERE o.agency_id=$1 AND o.group_id<>'' AND o.status='waiting' AND o.approval_id<>$2 ORDER BY o.trip_id`, agencyID, approvalID); err != nil {
			return err
		}
		for _, id := range slices.Compact(ids) {
			if err := t.decide(id, who, approve, words); err != nil {
				return err
			}
		}
		return nil
	})
}

// CanInsure counts the other bills that insurance can be added to, or corrected on.
func (v PatientView) CanInsure() (n int) {
	for _, o := range v.Others {
		if o.Insured {
			n++
		}
	}
	return n + v.CanJoin()
}

// CanJoin counts the other bills that a request can cover too.
func (v PatientView) CanJoin() (n int) {
	for _, o := range v.Others {
		if o.Status == "open" && o.Cents > 0 && !o.Paused {
			n++
		}
	}
	return
}
