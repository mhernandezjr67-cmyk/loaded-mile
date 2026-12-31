package desk

import (
	"maps"

	"loadedmile/claims/engine"
)

type payerKey struct{ agency, payer string }
type tripKey struct{ agency, trip string }

// Apply gives back the batch with the answers on it. The batch that came in is
// not changed. What a trip's own record already says is never overruled.
func (a *Answers) Apply(b *engine.Batch) *engine.Batch { return apply(b, a.standing()) }

func apply(b *engine.Batch, answers []*Answer) *engine.Batch {
	terms, trips := map[payerKey][]*Answer{}, map[tripKey][]*Answer{}
	for _, x := range answers {
		if x.PayerID != "" {
			k := payerKey{x.AgencyID, x.PayerID}
			terms[k] = append(terms[k], x)
		}
		for _, id := range x.TripIDs {
			k := tripKey{x.AgencyID, id}
			trips[k] = append(trips[k], x)
		}
	}
	out := *b
	out.Trips = append([]engine.Trip(nil), b.Trips...)
	for i := range out.Trips {
		t := &out.Trips[i]
		for _, x := range trips[tripKey{t.AgencyID, t.TripID}] {
			onTrip(t, x)
		}
		copied := false
		for j := range t.Payers {
			for _, x := range terms[payerKey{t.AgencyID, t.Payers[j].OfficeAllyID}] {
				if (x.From != "" && t.DateOfService.Before(x.From)) || (x.To != "" && t.DateOfService.After(x.To)) {
					continue
				}
				if !copied {
					t.Payers, copied = append([]engine.Payer(nil), t.Payers...), true
				}
				onPlan(&t.Payers[j], x)
			}
		}
	}
	return &out
}

func onTrip(t *engine.Trip, x *Answer) {
	say := func(question string, about ...string) {
		t.Answers = append(append([]engine.Answer(nil), t.Answers...), engine.Answer{Question: question, TripIDs: about, Basis: x.Basis, AnsweredBy: x.AnsweredBy, AnsweredOn: x.AnsweredOn})
	}
	switch x.What {
	case engine.SeparateTrips:
		others := []string{}
		for _, id := range x.TripIDs {
			if id != t.TripID {
				others = append(others, id)
			}
		}
		if x.Value.Keep == "" {
			say(engine.SeparateTrips, others...)
		} else if x.Value.Keep != t.TripID {
			say(engine.CopyOf, x.Value.Keep)
		}
	case engine.SignerIsNotCrew, engine.DenialIsFinal:
		say(x.What)
	case engine.AskNotCovered:
		say(x.Value.Text)
	case engine.AskNearer:
		if t.NearestFacility == nil && x.Value.Miles != nil {
			t.NearestFacility = &engine.NearerPlace{Name: x.Value.Text, LoadedMiles: *x.Value.Miles, Basis: x.Basis, AnsweredBy: x.AnsweredBy, AnsweredOn: x.AnsweredOn}
		}
	case engine.AskEmergencyCode:
		t.EmergencyCode = x.Value.Text
	case engine.AskLacked:
		if t.ServiceLacked == "" {
			t.ServiceLacked = x.Value.Text
		}
	}
}

func onPlan(p *engine.Payer, x *Answer) {
	if x.What == engine.AskFilingCode {
		if !engine.FilingCode(p.FilingCode) {
			p.FilingCode = x.Value.Text
		}
		return
	}
	c := engine.Contract{}
	if p.Contract != nil {
		c = *p.Contract
	}
	// A term the record already gives, with its source, stays.
	known := func(set bool) bool { return set && c.Per(x.What) != "" }
	switch days := x.Value.Days; x.What {
	case engine.AskNoTransport:
		if known(c.PaysNoTransport != nil) {
			return
		}
		c.PaysNoTransport = x.Value.Yes
	case engine.AskLetters:
		if known(c.LettersNoTransport != "") {
			return
		}
		c.LettersNoTransport = x.Value.Text
	case engine.AskShared:
		if known(c.SharedRide != "") {
			return
		}
		c.SharedRide = x.Value.Text
	case engine.AskForm:
		if known(c.ClaimForm != "") {
			return
		}
		c.ClaimForm = x.Value.Text
	case engine.AskAuth:
		if known(c.AuthForNonEmergency != nil) {
			return
		}
		c.AuthForNonEmergency = x.Value.Yes
	case engine.AskPCS:
		if known(c.PCSForNonEmergency != nil) {
			return
		}
		c.PCSForNonEmergency = x.Value.Yes
	case engine.AskDeadline:
		if known(c.FilingLimitDays != nil) {
			return
		}
		c.FilingLimitDays = &days
	default:
		return
	}
	c.TermSources = maps.Clone(c.TermSources)
	if c.TermSources == nil {
		c.TermSources = map[string]string{}
	}
	c.TermSources[x.What] = x.Basis + " (" + x.AnsweredBy + ", " + string(x.AnsweredOn) + ")"
	p.Contract = &c
}
