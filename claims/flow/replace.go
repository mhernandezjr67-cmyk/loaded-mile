package flow

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"loadedmile/claims/engine"
	"loadedmile/claims/x12"
)

// Correction asks for a claim the payer has already decided to be sent again,
// put right. It is the corrected claim the payments part prepares. Fields of
// that record this part does not use are left out here.
type Correction struct {
	ID         string        `json:"corrected_claim_id"`
	AgencyID   string        `json:"agency_id"`
	ClaimID    string        `json:"claim_id"`
	Submission string        `json:"submission"` // new_claim or replacement
	Changes    []Correctness `json:"changes"`
	SendBy     engine.Date   `json:"send_by"`
	Claim      struct {
		OriginalNumber string  `json:"original_payer_claim_number"`
		Coverages      []Cover `json:"coverages"`
	} `json:"claim"`
}

// Correctness is one fact the payments part found to be wrong on the claim.
type Correctness struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// Cover is one policy on the corrected claim, first payer first.
type Cover struct {
	PayerID  string `json:"payer_id"`
	MemberID string `json:"member_id"`
}

// ReadCorrections takes one corrected claim, a list of them, or the whole
// output of the payments part.
func ReadCorrections(r io.Reader) ([]Correction, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	fail := func(err error) error { return fmt.Errorf("could not read the corrected claims: %w", err) }
	list := []Correction{}
	if strings.HasPrefix(strings.TrimSpace(string(raw)), "[") {
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fail(err)
		}
		return list, nil
	}
	all := struct {
		List []Correction `json:"corrected_claims"`
		Correction
	}{}
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, fail(err)
	}
	if all.List != nil {
		return all.List, nil
	}
	if all.ID == "" {
		return nil, fail(fmt.Errorf("it has no corrected_claim_id"))
	}
	return []Correction{all.Correction}, nil
}

// CorrectResult is what Correct reports.
type CorrectResult struct {
	SendResult
	Sent    []SentAs  `json:"sent"`
	NotSent []NotSent `json:"not_sent"`
}

// SentAs names the claim a correction went out on. It is another claim when the
// payer changed, and whoever books payments has to know its number.
type SentAs struct {
	CorrectedClaimID string `json:"corrected_claim_id"`
	ClaimID          string `json:"claim_id"`
	SentAs           string `json:"sent_as"`
}

// NotSent is a correction that did not go, and why.
type NotSent struct {
	CorrectedClaimID string `json:"corrected_claim_id"`
	ClaimID          string `json:"claim_id"`
	Reason           string `json:"reason"`
}

// Correct sends corrected claims. A named person approves them. Today's trip
// record must already show each corrected fact, so every rule checks the claim
// that really goes, and nothing else on the claim may have changed.
func (r *Runner) Correct(b *engine.Batch, list []Correction, approvedBy string) (*CorrectResult, error) {
	if strings.TrimSpace(approvedBy) == "" {
		return nil, fmt.Errorf("a corrected claim needs the name of the person who approved it")
	}
	res := &CorrectResult{SendResult{&engine.Report{AsOf: b.AsOf, Results: []engine.Result{}}, []*x12.Output{}}, []SentAs{}, []NotSent{}}
	out, taken := []outgoing{}, map[string]bool{}
	for _, c := range list {
		o, now, why := r.corrected(b, &c)
		if now != nil {
			res.Report.Results = append(res.Report.Results, *now)
		}
		if why == "" && taken[c.ClaimID] {
			why = "Another correction of the same claim is in this list. Send one, then look at the payer's answer."
		}
		if why != "" {
			res.NotSent = append(res.NotSent, NotSent{c.ID, c.ClaimID, why})
			continue
		}
		taken[c.ClaimID] = true
		o.approvedBy = strings.TrimSpace(approvedBy)
		r.Store.note(r.now(), c.ClaimID, "correction "+c.ID+" approved by "+o.approvedBy)
		out = append(out, *o)
	}
	err := r.dispatch(out, &res.SendResult)
	r.report(out, res)
	return res, err
}

// report says which corrections left, and on which claim.
func (r *Runner) report(out []outgoing, res *CorrectResult) {
	for _, o := range out {
		rec := r.Store.Claims[o.claim.ClaimID]
		if rec == nil || rec.last().Correction != o.correction || rec.last().SentAt == "never" {
			continue // the upload failed, or it could not be written. The claim says so itself
		}
		first := o.was
		if first == "" {
			first = o.claim.ClaimID
		}
		res.Sent = append(res.Sent, SentAs{o.correction, first, o.claim.ClaimID})
	}
}

// otherPayer sends the trip to the payer that should have been billed first. That
// is a new claim with a number of its own. The old one stays as the old payer
// decided it.
func (r *Runner) otherPayer(b *engine.Batch, c *Correction, rec *Record) (*outgoing, *engine.Result, string) {
	if c.Submission != "new_claim" {
		return nil, nil, "A claim to another payer is a new claim, not a replacement."
	}
	now := r.fresh(b, rec)
	switch {
	case now == nil:
		return nil, nil, "The trip is not in today's records."
	case now.Claim == nil:
		return nil, now, "Today's records hold the trip: " + now.Holds[0].Reason
	case now.Claim.ClaimID == rec.ClaimID:
		return nil, now, "The correction names another first payer, but today's trip record still gives " + now.Claim.Payer.Name + ". Put the record right first."
	case len(c.Claim.Coverages) == 0 || !strings.EqualFold(engine.MemberKey(c.Claim.Coverages[0].MemberID), engine.MemberKey(now.Claim.Payer.MemberID)):
		return nil, now, "The correction and today's trip record give different member numbers for the new first payer. Put the record right first."
	}
	why := "sent to " + now.Claim.Payer.Name + ", which should have been billed before " + rec.last().Claim.Payer.Name
	return &outgoing{claim: now.Claim, changes: []Change{{"payer.name", rec.last().Claim.Payer.Name, now.Claim.Payer.Name}}, why: why, correction: c.ID, was: rec.ClaimID}, now, ""
}

// What each corrected fact may change on the claim.
var correctable = map[string][]string{
	"member_id":     {"payer.member_id"},
	"authorization": {"authorization"},
	"pickup_zip":    {"ambulance.origin.address.zip"},
	"modifiers":     {"lines"},
	"miles_tenths":  {"lines", "total_cents", "ambulance.miles"},
	"level_code":    {"lines", "total_cents"},
}

func (r *Runner) corrected(b *engine.Batch, c *Correction) (*outgoing, *engine.Result, string) {
	rec := r.Store.Claims[c.ClaimID]
	switch {
	case c.ID == "":
		return nil, nil, "It has no corrected_claim_id."
	case rec == nil || len(rec.Attempts) == 0:
		return nil, nil, "This claim is not in the state file."
	case c.AgencyID != rec.AgencyID:
		return nil, nil, "The claim belongs to a different agency."
	case !slices.Contains([]string{Sent, Received, ClearingTook, PayerTook}, rec.Status):
		return nil, nil, "The claim is marked " + rec.Status + ". Settle that first."
	case c.SendBy != "" && b.AsOf.After(c.SendBy):
		return nil, nil, "The last day to send it was " + string(c.SendBy) + "."
	}
	for _, a := range rec.Attempts {
		if a.Correction == c.ID {
			return nil, nil, "This correction was already sent in " + a.FileName + "."
		}
	}
	last := rec.last()
	if len(last.Claim.Trips) > 0 {
		for _, ch := range c.Changes {
			if ch.Field != "member_id" {
				return nil, nil, "This claim holds several trips, and the correction does not say in a way we can check which one it changes. Correct it by hand."
			}
		}
	}
	batch := *b
	if c.SendBy != "" {
		batch.Refile = map[string]engine.Date{rec.TripID: c.SendBy}
	}
	for _, ch := range c.Changes {
		if ch.Field == "first_payer" {
			return r.otherPayer(&batch, c, rec)
		}
	}
	frequency, number := "", ""
	switch c.Submission {
	case "new_claim":
	case "replacement":
		frequency, number = "7", strings.TrimSpace(c.Claim.OriginalNumber)
		if number == "" {
			return nil, nil, "A replacement needs the payer's own number for the claim it replaces."
		}
		if last.Claim.Payer.Kind == engine.Medicare {
			return nil, nil, "Medicare refuses replacement claims. Ask it to reopen the claim, or send a new one if it was never processed."
		}
		if onlyOnce(last.Claim) {
			return nil, nil, paperOnly
		}
	default:
		return nil, nil, "The submission \"" + c.Submission + "\" is not new_claim or replacement."
	}
	if len(c.Changes) == 0 {
		return nil, nil, "It names no change."
	}

	now := r.fresh(&batch, rec)
	switch {
	case now == nil:
		return nil, nil, "The trip is not in today's records."
	case now.Claim == nil:
		return nil, now, "Today's records hold the trip: " + now.Holds[0].Reason
	case now.Claim.ClaimID != rec.ClaimID:
		return nil, now, "Today's records bill a different payer, so this is a new claim. Use send."
	}
	claim := *now.Claim
	claim.Frequency, claim.OriginalNumber = frequency, number
	allowed, names := []string{}, []string{}
	for _, ch := range c.Changes {
		if correctable[ch.Field] == nil {
			return nil, now, "A change of " + strings.ReplaceAll(ch.Field, "_", " ") + " cannot be sent from here."
		}
		if got := onClaim(&claim, ch.Field); !strings.EqualFold(got, plain(ch.Field, ch.To)) {
			return nil, now, fmt.Sprintf("The correction says %s is %s, but today's trip record gives %q. Put the record right first.", strings.ReplaceAll(ch.Field, "_", " "), ch.To, got)
		}
		allowed = append(allowed, correctable[ch.Field]...)
		names = append(names, fmt.Sprintf("%s from %s to %s", ch.Field, ch.From, ch.To))
	}
	changes := Compare(last.Claim, &claim)
	if len(changes) == 0 {
		return nil, now, "The corrected claim is the same as the one the payer decided."
	}
	for _, ch := range changes {
		if !within(ch.Field, append(allowed, "frequency_code", "original_payer_claim_number")) {
			return nil, now, "The records also changed " + strings.ReplaceAll(ch.Field, "_", " ") + ", which the correction does not name."
		}
	}
	sort.Strings(names)
	return &outgoing{claim: &claim, changes: changes, why: "corrected after the payer's decision: " + strings.Join(names, "; "), correction: c.ID}, now, ""
}

func onClaim(c *engine.Claim, field string) string {
	switch field {
	case "member_id":
		return c.Payer.MemberID
	case "authorization":
		return c.Authorization
	case "pickup_zip":
		return plain(field, c.Ambulance.Origin.Address.Zip)
	case "modifiers":
		return strings.Join(c.Lines[0].Modifiers, " ")
	case "miles_tenths":
		return fmt.Sprint(int64(c.Ambulance.Miles) / 100)
	}
	return c.Lines[0].HCPCS
}

func plain(field, v string) string {
	switch field {
	case "member_id":
		return engine.MemberKey(v)
	case "pickup_zip":
		return strings.ReplaceAll(v, "-", "")[:min(5, len(strings.ReplaceAll(v, "-", "")))]
	}
	return strings.TrimSpace(v)
}
