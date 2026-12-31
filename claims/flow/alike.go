package flow

import (
	"fmt"
	"sort"
	"strings"

	"loadedmile/claims/engine"
	"loadedmile/claims/x12"
)

// An enrollment that ran out, or one wrong number in the setup, brings back every claim
// to a payer with the same refusal. They are counted together, and go again together.

// Refusal is a group of claims that wait for a person because of the same refusal.
type Refusal struct {
	AgencyID  string   `json:"agency_id"`
	PayerID   string   `json:"office_ally_payer_id"`
	PayerName string   `json:"payer_name"`
	Codes     []string `json:"codes"`
	Claims    int      `json:"claims"`
	Example   string   `json:"example_claim_id"`
	Reason    string   `json:"reason"`
}

// refusedFor gives the codes with which the last sending was refused. A claim that was
// not refused, or whose refusal has no code, has none.
func refusedFor(rec *Record) []string {
	seen, out := map[string]bool{}, []string{}
	for _, n := range rec.last().Answers {
		if n.Status != x12.Rejected {
			continue
		}
		for _, c := range n.Codes {
			if s := strings.Trim(c.Category+":"+c.Code+":"+c.Entity, ":"); s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		for _, e := range n.Errors { // a 999 names the place and not a code
			if s := strings.Trim(e.Segment+e.Element+":"+e.Code, ":"); !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return out
}

func alikeKey(rec *Record) string {
	codes := refusedFor(rec)
	if rec.Status != NeedsPerson || len(codes) == 0 {
		return ""
	}
	k := laneOf(rec.last().Claim)
	return strings.Join(append([]string{k.agency, k.kind, k.payer, k.form}, codes...), "\x00")
}

// refusals lists the groups of two claims or more, the largest first.
func (r *Runner) refusals(ids []string) []Refusal {
	groups, order := map[string]*Refusal{}, []string{}
	for _, id := range ids {
		rec := r.Store.Claims[id]
		if len(rec.Attempts) == 0 {
			continue
		}
		k := alikeKey(rec)
		if k == "" {
			continue
		}
		if groups[k] == nil {
			p := rec.last().Claim.Payer
			groups[k] = &Refusal{rec.AgencyID, engine.PayerID(p.OfficeAllyID), p.Name, refusedFor(rec), 0, id, rec.Reason}
			order = append(order, k)
		}
		groups[k].Claims++
	}
	out := []Refusal{}
	for _, k := range order {
		if groups[k].Claims > 1 {
			out = append(out, *groups[k])
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Claims > out[j].Claims })
	return out
}

// ReleaseAlike sends a refused claim again, and with it every other one of the agency
// that the same payer refused with the same codes. A person has put right what was
// wrong. Each trip is checked again first, and one that no longer passes stays.
func (r *Runner) ReleaseAlike(b *engine.Batch, claimID string) (*FileResult, error) {
	r.index = nil
	model := r.Store.Claims[claimID]
	if model == nil || len(model.Attempts) == 0 {
		return nil, fmt.Errorf("claim %s is not in the state file", claimID)
	}
	key := alikeKey(model)
	if key == "" {
		return nil, fmt.Errorf("claim %s is not waiting because of a refusal with a code. Release it alone", claimID)
	}
	res := &FileResult{SendResult{&engine.Report{AsOf: b.AsOf, Results: []engine.Result{}}, []*x12.Output{}, nil}, []Waiting{}}
	ids := []string{}
	for id, rec := range r.Store.Claims {
		if len(rec.Attempts) > 0 && alikeKey(rec) == key {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	again := []outgoing{}
	for _, id := range ids {
		rec := r.Store.Claims[id]
		last, now, why := rec.last(), (*engine.Result)(nil), ""
		if _, err := r.goAgain(rec, false); err != nil {
			why = err.Error()
		} else if now = r.fresh(b, rec); now == nil {
			why = "The trip is not in today's records."
		} else if now.Claim == nil {
			why = "The trip is now held: " + now.Holds[0].Reason
		} else if now.Claim.ClaimID != id {
			why = "The records now bill a different payer, so this is a new claim. Use send."
		}
		if now != nil {
			res.Report.Results = append(res.Report.Results, *now)
		}
		if why != "" {
			res.Kept = append(res.Kept, r.waiting(rec, why, rec.Sources))
			continue
		}
		r.Store.note(r.now(), id, "released by a person, with others refused for the same reason")
		again = append(again, outgoing{claim: now.Claim, changes: Compare(last.Claim, now.Claim), why: "released by a person", correction: last.Correction, approvedBy: last.ApprovedBy})
	}
	return res, r.dispatch(again, &res.SendResult)
}
