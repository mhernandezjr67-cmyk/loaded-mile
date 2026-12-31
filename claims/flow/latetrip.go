package flow

import (
	"fmt"
	"slices"
	"strings"

	"loadedmile/claims/engine"
	"loadedmile/claims/x12"
)

const paperOnly = "Texas Medicaid takes a second version of a claim only on paper when a Medicare Advantage plan answered first."

// onlyOnce says whether the payer refuses to read a second version of the claim
// from a file.
func onlyOnce(c *engine.Claim) bool {
	return c.Payer.Kind == engine.TexasMedicaid && slices.ContainsFunc(c.OtherPayers, func(p engine.ClaimPayer) bool {
		return p.Kind == engine.MedicareAdvantage && p.Adjudication != nil
	})
}

// AddTrips sends a Texas Medicaid claim again with the trips of that day that were
// found after it went out. The new version replaces the old one whole. number is
// the payer's own number for the claim, so the payer must have decided it.
func (r *Runner) AddTrips(b *engine.Batch, claimID, number string, sendBy engine.Date, by string) (*CorrectResult, error) {
	by, number = strings.TrimSpace(by), strings.TrimSpace(number)
	rec := r.Store.Claims[claimID]
	switch {
	case by == "":
		return nil, fmt.Errorf("it needs the name of the person who approved it")
	case number == "":
		return nil, fmt.Errorf("it needs the payer's own number for claim %s, from the payment statement", claimID)
	case rec == nil:
		return nil, fmt.Errorf("claim %s is not in the state file", claimID)
	case !slices.Contains([]string{Sent, Received, ClearingTook, PayerTook}, rec.Status):
		return nil, fmt.Errorf("claim %s is marked %s. Settle that first", claimID, rec.Status)
	}
	old := rec.last().Claim
	switch {
	case old.Payer.Kind != engine.TexasMedicaid:
		return nil, fmt.Errorf("claim %s went to %s. Only Texas Medicaid wants every trip of a day on one claim", claimID, old.Payer.Name)
	case onlyOnce(old):
		return nil, fmt.Errorf("%s", strings.ToLower(paperOnly[:1])+strings.TrimSuffix(paperOnly[1:], "."))
	case sendBy != "" && b.AsOf.After(sendBy):
		return nil, fmt.Errorf("the last day to send it was %s", sendBy)
	}
	c := *b
	c.JoinTexasDays, c.Trips = true, nil
	c.Refile = map[string]engine.Date{}
	had := old.TripIDs()
	for _, t := range b.Trips {
		if t.AgencyID != rec.AgencyID || t.DateOfService != old.DateOfService || !slices.ContainsFunc(t.Payers, func(p engine.Payer) bool {
			return p.Kind == engine.TexasMedicaid && engine.MemberKey(p.MemberID) == engine.MemberKey(old.Payer.MemberID)
		}) {
			continue
		}
		c.Trips = append(c.Trips, t)
		if sendBy != "" {
			c.Refile[t.TripID] = sendBy
		}
	}
	c.History = slices.DeleteFunc(slices.Clone(b.History), func(h engine.PriorClaim) bool { return h.ClaimID == claimID })
	rep := r.check(&c, claimID)
	res := &CorrectResult{SendResult{rep, []*x12.Output{}}, []SentAs{}, []NotSent{}}
	var claim *engine.Claim
	for _, x := range rep.Results {
		if x.Status == engine.Held {
			return res, fmt.Errorf("trip %s of that day is held: %s", x.TripID, x.Holds[0].Reason)
		}
		if x.Claim != nil {
			claim = x.Claim
		}
	}
	added := []string{}
	if claim != nil {
		for _, id := range claim.TripIDs() {
			if !slices.Contains(had, id) {
				added = append(added, id)
			}
		}
		for _, id := range had {
			if !slices.Contains(claim.TripIDs(), id) {
				return res, fmt.Errorf("trip %s is on claim %s, and today's records leave it out", id, claimID)
			}
		}
	}
	if len(added) == 0 {
		return res, fmt.Errorf("no other trip of %s is in today's records for this patient", old.DateOfService)
	}
	claim.ClaimID, claim.Frequency, claim.OriginalNumber = claimID, "7", number
	id := "trips added: " + strings.Join(added, ", ")
	r.Store.note(r.now(), claimID, id+", approved by "+by)
	out := []outgoing{{claim: claim, changes: Compare(old, claim), why: id, correction: id, approvedBy: by}}
	err := r.dispatch(out, &res.SendResult)
	if r.report(out, res); len(res.Sent) > 0 {
		rec.TripIDs = claim.TripIDs()
		if e := r.Store.Save(); err == nil {
			err = e
		}
	}
	return res, err
}
