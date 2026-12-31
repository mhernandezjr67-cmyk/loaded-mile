package flow

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/x12"
)

// A mistake in the setup, such as a wrong payer number or an enrollment that is not
// done, comes back on every claim. With FirstClaims set, each payer gets that many
// claims of an agency first. The rest wait until it has accepted one.

// HeldBack is a group of ready claims that wait for the first ones to be answered.
type HeldBack struct {
	AgencyID  string `json:"agency_id"`
	PayerID   string `json:"office_ally_payer_id"`
	PayerName string `json:"payer_name"`
	Claims    int    `json:"claims"`
	Why       string `json:"why"`
}

// silentPayer is how long after Office Ally took a claim a payer that says nothing
// counts as having no objection. Some payers never answer.
const silentPayer = 5 * 24 * time.Hour

type lane struct{ agency, kind, payer, form string }

func laneOf(c *engine.Claim) lane {
	form := engine.Professional
	if c.Institutional != nil {
		form = engine.Institutional
	}
	return lane{c.AgencyID, c.Payer.Kind, engine.PayerID(c.Payer.OfficeAllyID), form}
}

// standing is how the claims sent so far have done with one payer.
type standing struct {
	out, refused int
	proven       bool
	broken       bool      // it took claims before, and now it refuses every one
	last         time.Time // when the newest claim went
	heard        []heard
}

type heard struct {
	at time.Time
	ok bool
}

// inARow is how many refusals in a row, with nothing accepted in between, mean that
// something is wrong with more than one claim. A payer that takes claims refuses one
// in twenty or so, and hardly ever five in a row.
const inARow = 5

func (r *Runner) standings() map[lane]*standing {
	all := map[lane]*standing{}
	for _, rec := range r.Store.Claims {
		for _, a := range rec.Attempts {
			// A test says little about real claims: payers do not see it.
			if a.FileName == "" || a.Claim == nil || strings.Contains(a.FileName, "OATEST") != r.Test {
				continue
			}
			k := laneOf(a.Claim)
			s := all[k]
			if s == nil {
				s = &standing{}
				all[k] = s
			}
			payer, house, refused := false, false, false
			for _, n := range a.Answers {
				payer = payer || n.From == x12.FromPayer && n.Status == x12.Accepted
				house = house || n.From == x12.FromClearinghouse && n.Status == x12.Accepted
				refused = refused || n.Status == x12.Rejected
			}
			at, err := time.Parse(time.RFC3339, a.SentAt)
			switch {
			case refused:
				s.refused++
				s.heard = append(s.heard, heard{at, false})
			case payer, house && err == nil && r.now().Sub(at) > silentPayer:
				s.proven = true
				s.heard = append(s.heard, heard{at, true})
			}
			if at.After(s.last) {
				s.last = at
			}
			if a == rec.last() { // a claim that goes again is still one claim
				s.out++
			}
		}
	}
	for _, s := range all {
		sort.SliceStable(s.heard, func(i, j int) bool { return s.heard[i].at.After(s.heard[j].at) })
		newest := s.heard[:min(len(s.heard), inARow)]
		s.broken = s.proven && len(newest) == inARow && !slices.ContainsFunc(newest, func(h heard) bool { return h.ok })
	}
	return all
}

// firstOnes takes the claims that may go now. A claim that must be filed within 14 days
// does not wait.
func (r *Runner) firstOnes(ready []outgoing) (now []outgoing, back []HeldBack) {
	if r.FirstClaims <= 0 {
		return ready, nil
	}
	all := r.standings()
	sort.SliceStable(ready, func(i, j int) bool { // those with the least time go first
		return ready[i].claim.FilingDeadline.Before(ready[j].claim.FilingDeadline)
	})
	today := engine.Date(r.now().Format("2006-01-02"))
	waiting, order := map[lane]*HeldBack{}, []lane{}
	for _, o := range ready {
		c, k := o.claim, laneOf(o.claim)
		s := all[k]
		if s == nil {
			s = &standing{}
			all[k] = s
		}
		late := c.FilingDeadline != "" && engine.Days(today, c.FilingDeadline) <= lastDays
		room := s.proven || s.out < r.FirstClaims
		if s.broken { // one a day finds out whether it is over
			if room = r.now().Sub(s.last) >= 24*time.Hour; room {
				s.last = r.now()
			}
		}
		if r.Store.Claims[c.ClaimID] != nil || late || room {
			if r.Store.Claims[c.ClaimID] == nil {
				s.out++
			}
			now = append(now, o)
			continue
		}
		if waiting[k] == nil {
			why := fmt.Sprintf("The first %d claims to %s have no answer yet. The rest go once it has accepted one.", s.out, c.Payer.Name)
			if s.broken {
				why = fmt.Sprintf("%s took claims before, and has refused the last %d. Find out what they have in common. One claim a day goes until it accepts one.", c.Payer.Name, inARow)
			} else if s.refused > 0 {
				why = fmt.Sprintf("Claims to %s came back refused (%d so far), and none was accepted. Find out what they have in common before the rest goes.", c.Payer.Name, s.refused)
			}
			waiting[k] = &HeldBack{k.agency, k.payer, c.Payer.Name, 0, why}
			order = append(order, k)
		}
		waiting[k].Claims++
	}
	for _, k := range order {
		back = append(back, *waiting[k])
	}
	return now, back
}
