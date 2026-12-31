package main

import (
	"fmt"
	"slices"

	"loadedmile/rulebook"
	"loadedmile/world"
)

type tally struct {
	Asked    int               `json:"asked"`
	Right    int               `json:"right"`
	Wrong    int               `json:"wrong"`
	NoAnswer int               `json:"left_to_a_person"`
	WhyNot   map[string]int    `json:"why_left_to_a_person"`
	Examples map[string]string `json:"examples"`
}

func (t *tally) note(kind, trip string) {
	if t.Examples == nil {
		t.Examples = map[string]string{}
	}
	if t.Examples[kind] == "" {
		t.Examples[kind] = trip
	}
}

type ruleScore struct {
	Level    tally `json:"level_of_service"`
	Price    tally `json:"price"`
	Deadline tally `json:"filing_deadline"`
	CentOff  int   `json:"prices_one_cent_apart"` // the 23% dialysis cut, rounded once or twice
}

// rules asks the rulebook about every Medicare and Texas Medicaid trip. The
// world's fees come from the same official tables, so this checks the rulebook's
// reasoning and arithmetic, not the government's numbers.
func rules(w *world.World) (*ruleScore, error) {
	b, err := rulebook.BuiltIn()
	if err != nil {
		return nil, err
	}
	s := &ruleScore{}
	for _, t := range w.Trips {
		if len(t.Covers) == 0 || t.Kind == world.Refusal || t.Kind == world.Cancelled {
			continue
		}
		kind := t.Covers[0].Payer.Kind
		if kind != "medicare" && kind != "texas_medicaid" {
			continue
		}
		var q rulebook.Request
		if err := strict(world.M{"question": "level", "payer": kind, "agency_id": t.Agency.AgencyID, "trip_id": t.TripID, "trip_date": t.Date, "trip": t.RuleFacts()}, &q); err != nil {
			return nil, fmt.Errorf("trip %s: %w", t.TripID, err)
		}
		ask := func(question string, x *tally, right func(map[string]any) bool) {
			q.Question = question
			a := b.Ask(q)
			x.Asked++
			switch {
			case a.Status != rulebook.Answered:
				x.NoAnswer++
				if x.WhyNot == nil {
					x.WhyNot = map[string]int{}
				}
				why := a.Status
				if l := append(slices.Clone(a.Why), a.Missing...); len(l) > 0 {
					why += ": " + plainReason(l[len(l)-1]) // the last reason is the one that stopped it
				}
				x.WhyNot[why]++
				x.note(why, t.TripID)
			case right(a.Result):
				x.Right++
			default:
				x.Wrong++
				x.note("wrong", fmt.Sprintf("%s: %v", t.TripID, a.Result))
			}
		}
		ask("level", &s.Level, func(r map[string]any) bool { return r["hcpcs"] == t.Code })
		if t.NearerMiles == 0 {
			ask("price", &s.Price, func(r map[string]any) bool {
				n, ok := r["allowed_cents"].(int64)
				gap := n - w.Allowed(t)
				if ok && (gap == 1 || gap == -1) {
					s.CentOff++
					s.Price.note("one cent apart", t.TripID)
				}
				return ok && gap >= -1 && gap <= 1
			})
		}
		if t.Added != "" { // counted from another day, which the question has no room for
			continue
		}
		ask("filing_deadline", &s.Deadline, func(r map[string]any) bool {
			due, by := fmt.Sprint(r["due"]), t.FileBy(t.Covers[0].Payer)
			return due >= by && world.DaysBetween(by, due) <= 4 // a weekend or holiday moves it
		})
	}
	return s, nil
}
