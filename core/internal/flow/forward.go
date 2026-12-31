package flow

import "time"

// Medicare passes most claims on to a Medicare supplement or Medicaid by itself.
// Billing that payer again makes a duplicate. So when a payer says it passed the
// claim on, we only write down that the next payer has it, and wait.

// daysUntilForwarded is how long the next payer gets. Medicare asks for at least
// 15 work days after its own payment (MLN Matters SE0504 and SE0909).
const daysUntilForwarded = 30

// askFor gives the number and the payer kind to ask with. The next payer only
// knows the number we gave the first claim.
func (c *Claim) askFor() (id, by string) {
	if c.ForwardedFrom != "" {
		return c.ForwardedFrom, c.Payer.Kind
	}
	return c.ID, ""
}

// findForwarded turns the first claim's number into the forwarded claim's, when
// the answer is from the payer it was passed on to.
func (t *Tx) findForwarded(a *ClaimAnswer) error {
	if a.AnsweredBy == "" {
		return nil
	}
	err := t.QueryRow(t.ctx, "SELECT claim_id FROM claims WHERE agency_id=$1 AND forwarded_from=$2 AND payer->>'kind'=$3", t.Agency.ID, a.ClaimID, a.AnsweredBy).Scan(&a.ClaimID)
	if isNoRows(err) {
		return conflict("not_forwarded", "Claim %s was not passed on to a payer of the kind %s.", a.ClaimID, a.AnsweredBy)
	}
	return err
}

// fileForwarded records the claim that the first payer sent for us.
func (t *Tx) fileForwarded(tr *Trip, p *Payer) (Next, error) {
	st := &tr.State
	first, err := t.claim(tr, st.Forwarded)
	if err != nil {
		return Next{}, err
	}
	id, on := "LM"+randomLetters(12), t.Today
	if first.AnsweredOn != nil {
		on = *first.AnsweredOn
	}
	if err := t.exec(`INSERT INTO claims (agency_id, claim_id, trip_id, payer_key, payer, frequency, lines, charge_cents, status, created_on, sent_on, forwarded_from)
		SELECT agency_id, $3, trip_id, $4, $5, '1', lines, charge_cents, 'sent', $6, $7, claim_id FROM claims WHERE agency_id=$1 AND claim_id=$2`,
		t.Agency.ID, first.ID, id, p.key(), p, t.Today, on); err != nil {
		return Next{}, err
	}
	if err := t.emit(tr.ID, "claim.forwarded", map[string]any{"claim_id": id, "forwarded_from": first.ID, "payer": p.Name, "payer_kind": p.Kind, "date": on.Format(time.DateOnly)}); err != nil {
		return Next{}, err
	}
	st.ClaimID, st.Appeals, st.AppealReady, st.AppealWords, st.WaitUntil, st.LostSeen, st.Forwarded, st.ForwardedTo = id, 0, false, "", "", 0, "", ""
	return Next{Stage: AwaitingPayment, At: t.Now.AddDate(0, 0, 7), Note: first.Payer.Name + " passed claim " + first.ID + " on to " + p.Name + ", so we do not send it again"}, nil
}
