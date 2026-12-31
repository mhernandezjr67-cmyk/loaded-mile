package flow

import (
	"fmt"
	"slices"
)

// Payers change their minds: they pay a denied claim, pay less than before, or take
// everything back. Nothing changes by itself then, because the books were closed on
// the first answer. A person looks, and either keeps the first answer or goes on
// from the new one.

func (a *ClaimAnswer) amounts() [7]any {
	return [7]any{a.Result, a.Paid, a.Adjustment, a.Deductible, a.Coinsurance, a.Copay, a.DenialReason}
}

func (c *Claim) sameAs(a *ClaimAnswer) bool {
	return a.amounts() == [7]any{c.Status, c.Paid, c.Adjustment, c.Deductible, c.Coinsurance, c.Copay, c.DenialReason}
}

// changed puts the two answers next to each other.
func (c *Claim) changed(a *ClaimAnswer) string {
	say := func(result string, paid, share int64, why string) string {
		if result == "denied" {
			if why != "" {
				why = " (" + why + ")"
			}
			return "denied" + why
		}
		return fmt.Sprintf("paid %s and left %s to the patient or the next payer", Dollars(paid), Dollars(share))
	}
	before := "no answer yet"
	if oneOf(c.Status, "paid", "denied") {
		before = say(c.Status, c.Paid, c.Deductible+c.Coinsurance+c.Copay, c.DenialText)
	}
	s := fmt.Sprintf("%s answered claim %s again. Before: %s. Now: %s.", c.Payer.Name, c.ID, before, say(a.Result, a.Paid, a.Deductible+a.Coinsurance+a.Copay, a.DenialText))
	if c.Status == "paid" && a.Paid < c.Paid {
		s += " It takes back " + Dollars(c.Paid-a.Paid) + "."
	}
	return s + " Nothing was changed. Check it with the payer."
}

// useSecond goes on from the new answer as if it had been the first one.
func (t *Tx) useSecond(tr *Trip) (Next, error) {
	st, a := &tr.State, tr.State.Second
	if a == nil {
		return Next{}, conflict("nothing_waiting", "The new answer is no longer here. Look again.")
	}
	all, err := t.claims(tr.ID)
	if err != nil {
		return Next{}, err
	}
	at := slices.IndexFunc(all, func(c Claim) bool { return c.ID == a.ClaimID })
	if at < 0 {
		return Next{}, notFound("claim")
	}
	c := all[at]
	if c.Status == "replaced" {
		return Next{}, conflict("replaced", "Claim %s was replaced by a corrected one, so its answers no longer count. Keep the first answer.", c.ID)
	}
	for _, o := range all[at+1:] {
		// The next payer was billed for what the first answer left open. Changing that
		// under its feet would leave two answers that do not fit together.
		if o.PayerKey != c.PayerKey && oneOf(o.Status, "ready", "sent", "paid", "appealed") && o.SentOn != nil && c.AnsweredOn != nil && !o.SentOn.Before(*c.AnsweredOn) {
			return Next{}, conflict("next_payer_billed", "%s was billed on the first answer. It needs the new one too, and that is not built here: call both payers, then keep the first answer or close the trip.", o.Payer.Name)
		}
	}
	if sum := a.Paid + a.Adjustment + a.Deductible + a.Coinsurance + a.Copay; a.Result == "paid" && sum != c.Charge {
		return Next{}, bad("bad_amount", "The new amounts add up to %s, but the claim is %s. Ask the payer.", Dollars(sum), Dollars(c.Charge))
	}
	if i := slices.IndexFunc(tr.Chart.Payers, func(p Payer) bool { return p.key() == c.PayerKey }); i >= 0 {
		st.Payer = i
	}
	st.Second, st.ClaimID, st.Lines = nil, c.ID, c.Lines
	st.Appeals, st.AppealReady, st.AppealWords, st.WaitUntil, st.CheckChart = 0, false, "", "", false
	st.BalanceSent, st.Balance = false, nil // patient billing gets the new amounts
	return t.applyAnswer(tr, a)
}
