package bill

import "time"

// The pause rules. While any one of these is open for a trip, no statement,
// reminder or plan notice goes out, no payment is taken, and nothing can go to
// collections.
const (
	PausePayer      = "payer_pending"   // a payer has not answered
	PauseInsurance  = "insurance_added" // the patient added insurance; claim must be filed again
	PauseDispute    = "dispute"
	PauseHelp       = "help_request"
	PauseBankruptcy = "bankruptcy"
	PauseDeath      = "death"
	PauseReview     = "needs_review" // the law or the facts need a person
	PauseAddress    = "bad_address"  // a letter came back
	PauseCard       = "card_photo"   // the patient sent a photo of a card that nobody has read yet
)

// PauseReasons lists them all.
var PauseReasons = []string{PausePayer, PauseInsurance, PauseDispute, PauseHelp, PauseBankruptcy, PauseDeath, PauseReview, PauseAddress, PauseCard}

func (t *Tx) openPause(a *Account, reason, by, detail string) error {
	if p := a.pause(reason); p != nil {
		if detail == "" || detail == p.Detail {
			return nil
		}
		p.Detail = detail
		return t.exec(`UPDATE pauses SET detail = $4 WHERE agency_id = $1 AND trip_id = $2 AND reason = $3 AND closed_on IS NULL`,
			t.Agency.ID, a.TripID, reason, detail)
	}
	// Pull bills back first: the database refuses to touch them once paused.
	if err := t.cancelBills(a, "paused: "+reason); err != nil {
		return err
	}
	if err := t.exec(`INSERT INTO pauses (pause_id, agency_id, trip_id, reason, opened_on, opened_by, detail) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		NewID("pse"), t.Agency.ID, a.TripID, reason, t.Today, by, detail); err != nil {
		return err
	}
	a.Pauses = append(a.Pauses, Pause{reason, t.Today, by, detail})
	a.NextStatement = nil
	if a.Status == "collections" {
		a.Status = "open"
		if _, err := t.emit(a, "collections.recall", map[string]any{"reason": reason}); err != nil {
			return err
		}
	}
	if _, err := t.emit(a, "billing.paused", map[string]any{"reason": reason}); err != nil {
		return err
	}
	return t.audit(a.TripID, by, "pause.opened", map[string]any{"reason": reason, "detail": detail})
}

func (t *Tx) closePause(a *Account, reason, by, outcome string) error {
	if a.pause(reason) == nil {
		return nil
	}
	if err := t.exec(`UPDATE pauses SET closed_on = $4, closed_by = $5, outcome = $6
		WHERE agency_id = $1 AND trip_id = $2 AND reason = $3 AND closed_on IS NULL`,
		t.Agency.ID, a.TripID, reason, t.Today, by, outcome); err != nil {
		return err
	}
	kept := a.Pauses[:0:0]
	for _, p := range a.Pauses {
		if p.Reason != reason {
			kept = append(kept, p)
		}
	}
	a.Pauses = kept
	if err := t.audit(a.TripID, by, "pause.closed", map[string]any{"reason": reason, "outcome": outcome}); err != nil {
		return err
	}
	if a.Paused() {
		return nil
	}
	if _, err := t.emit(a, "billing.resumed", nil); err != nil {
		return err
	}
	// Time spent paused never counts against the patient: start the statements over.
	if a.Sent > 0 {
		a.newCycle(t.Today.AddDate(0, 0, 7))
	}
	// Give plan payments that came due during the pause a fresh two weeks.
	if a.Plan != nil {
		if next := a.Plan.Next(); next != nil {
			if late := int(t.Today.AddDate(0, 0, 14).Sub(next.DueOn) / (24 * time.Hour)); late > 0 {
				return t.exec(`UPDATE installments SET due_on = due_on + $2::int, notice_sent = false, late_notice_sent = false
					WHERE plan_id = $1 AND paid_cents < amount_cents`, a.Plan.ID, late)
			}
		}
	}
	return nil
}

// samePerson lists the person's other trips at this agency.
func (t *Tx) samePerson(a *Account) ([]string, error) {
	rows, err := t.Query(t.ctx, `SELECT trip_id FROM accounts WHERE agency_id = $1 AND person_key = $2 AND trip_id <> $3 ORDER BY trip_id`,
		t.Agency.ID, a.PersonKey, a.TripID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// notice records a bankruptcy or a death. Both are about the person, so every
// trip they have at this agency is paused.
func (t *Tx) notice(a *Account, reason, by, detail string) error {
	others, err := t.samePerson(a)
	if err != nil {
		return err
	}
	if err := t.openPause(a, reason, by, detail); err != nil {
		return err
	}
	if err := t.settle(a); err != nil {
		return err
	}
	for _, id := range others {
		o, err := t.Account(id)
		if err != nil {
			return err
		}
		if reason == PauseDeath && o.EstateRep != "" {
			continue
		}
		if err := t.openPause(o, reason, by, detail); err != nil {
			return err
		}
		if err := t.settle(o); err != nil {
			return err
		}
	}
	return nil
}
