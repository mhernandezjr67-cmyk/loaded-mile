package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Terms are the prices of a contract, or of the agency's own price list.
type Terms struct {
	LevelCents  map[string]int64 `json:"level_cents"` // by billing code
	MileCents   int64            `json:"mile_cents"`
	DueDays     int              `json:"due_days"`
	InterestBps int              `json:"interest_bps"` // a year, on late money: 10% is 1000

	// Only on the price list: what a trip costs the agency, everything included.
	CostCents     map[string]int64 `json:"cost_cents,omitempty"`
	CostMileCents int64            `json:"cost_mile_cents,omitempty"`

	Review *Review `json:"legal_review,omitempty"`
}

// Review says which lawyer looked at a price below cost.
type Review struct {
	By   string `json:"by"`
	On   string `json:"on"`
	Note string `json:"note"`
}

// Contract is one agreement about prices. FacilityID is empty for the price list.
type Contract struct {
	ID         string `json:"contract_id"`
	FacilityID string `json:"facility_id"`
	StartsOn   string `json:"starts_on"`
	EndsOn     string `json:"ends_on"`
	Terms      Terms  `json:"terms"`
	MadeBy     string `json:"made_by"`
	ApprovedBy string `json:"approved_by"`
	madeByID   string
}

// SwapLaw is where the government explains why a price below cost is a risk.
const SwapLaw = "https://oig.hhs.gov/compliance/advisory-opinions/99-02"

func (c *Terms) check(list bool) error {
	money := func(m map[string]int64) bool {
		for k, v := range m {
			if Levels[k] == "" || v < 1 || v > 1e7 {
				return false
			}
		}
		return true
	}
	switch {
	case len(c.LevelCents) == 0 || !money(c.LevelCents) || !money(c.CostCents):
		return bad("bad_terms", "Give a price for at least one level of service, more than $0 and no more than $100,000.")
	case c.MileCents < 0 || c.MileCents > 1e6 || c.CostMileCents < 0 || c.CostMileCents > 1e6:
		return bad("bad_terms", "The price for a mile must be $0 to $10,000.")
	case c.DueDays < 0 || c.DueDays > 120:
		return bad("bad_terms", "The time to pay is 0 to 120 days.")
	case c.InterestBps < 0 || c.InterestBps > 1000:
		return bad("bad_terms", "Interest can be no more than 10%% a year. Texas law allows more in some business contracts. Ask a lawyer.") // Texas Finance Code 302.001(b)
	case !list && (len(c.CostCents) > 0 || c.CostMileCents > 0):
		return bad("bad_terms", "Costs belong on the price list.")
	}
	return nil
}

// Concerns lists prices in a contract that are below what a trip costs. The government reads
// such a price, from someone who can send you Medicare trips, as possibly paying for those trips.
func Concerns(c, list *Terms) (out []string) {
	for _, k := range LevelList {
		price, ok := c.LevelCents[k]
		if !ok {
			continue
		}
		cost, ok := list.CostCents[k]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("The price list does not say what %s costs you.", strings.ToLower(Levels[k])))
		case price < cost:
			out = append(out, fmt.Sprintf("%s for %s is less than the %s it costs you.", Dollars(price), strings.ToLower(Levels[k]), Dollars(cost)))
		}
	}
	if c.MileCents < list.CostMileCents {
		out = append(out, fmt.Sprintf("%s for a mile is less than the %s it costs you.", Dollars(c.MileCents), Dollars(list.CostMileCents)))
	}
	return
}

func (t *Tx) contracts(where string, a ...any) ([]Contract, error) {
	rows, err := rowsOf[struct {
		ID, FacilityID, StartsOn, EndsOn string
		Terms                            []byte
		MadeBy, ApprovedBy, MadeByID     string
	}](t, "SELECT contract_id, facility_id, starts_on::text, coalesce(ends_on::text,''), terms, made_by_name, approved_by_name, made_by FROM contracts WHERE agency_id=$1 AND dropped_at IS NULL "+where, append([]any{t.Agency.ID}, a...)...)
	if err != nil {
		return nil, err
	}
	out := make([]Contract, len(rows))
	for i, r := range rows {
		out[i] = Contract{ID: r.ID, FacilityID: r.FacilityID, StartsOn: r.StartsOn, EndsOn: r.EndsOn, MadeBy: r.MadeBy, ApprovedBy: r.ApprovedBy, madeByID: r.MadeByID}
		if err := json.Unmarshal(r.Terms, &out[i].Terms); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// contractFor returns the approved contract for a day: the newest that had started and not ended.
func (t *Tx) contractFor(facility, day string) (*Contract, error) {
	l, err := t.contracts("AND approved_at IS NOT NULL AND facility_id=$2 AND starts_on <= $3 ORDER BY starts_on DESC LIMIT 1", facility, day)
	if err != nil || len(l) == 0 || l[0].EndsOn != "" && l[0].EndsOn < day {
		return nil, err
	}
	return &l[0], nil
}

// Contracts lists a facility's contracts, or the price lists, newest first.
func (s *Service) Contracts(ctx context.Context, w *Who, agency, facility string) (out []Contract, err error) {
	if err = w.can(agency, Look); err != nil {
		return
	}
	err = s.In(ctx, agency, func(t *Tx) (err error) {
		out, err = t.contracts("AND facility_id=$2 ORDER BY starts_on DESC, made_at DESC", facility)
		return
	})
	return
}

// Propose writes a contract or a price list down. It has no effect until someone else approves it.
func (s *Service) Propose(ctx context.Context, w *Who, agency string, c Contract) (id string, err error) {
	if err := w.can(agency, Work); err != nil {
		return "", err
	}
	if err := c.Terms.check(c.FacilityID == ""); err != nil {
		return "", err
	}
	if !goodDay(c.StartsOn) || c.EndsOn != "" && (!goodDay(c.EndsOn) || c.EndsOn < c.StartsOn) {
		return "", bad("bad_date", "Give the first day, and a last day that is not before it, or leave the last day empty.")
	}
	if r := c.Terms.Review; r != nil && (strings.TrimSpace(r.By) == "" || !goodDay(r.On) || len(strings.TrimSpace(r.Note)) < 5) {
		return "", bad("bad_review", "Name the lawyer, the day and what they said.")
	}
	id = newID("con")
	return id, s.In(ctx, agency, func(t *Tx) error {
		if c.FacilityID != "" {
			var kind string
			ok, err := t.one("SELECT kind FROM facilities WHERE agency_id=$1 AND facility_id=$2", []any{agency, c.FacilityID}, &kind)
			if err != nil {
				return err
			}
			if !ok {
				return ErrNotFound
			}
			list, err := t.contractFor("", c.StartsOn)
			if err != nil {
				return err
			}
			if list == nil {
				return clash("no_price_list", "Add your own price list first, with what a trip costs you. A contract is checked against it.")
			}
			m, err := t.measured()
			if err != nil {
				return err
			}
			costs := m.Against(list.Terms)
			if l := Concerns(&c.Terms, &costs); kind != "other" && len(l) > 0 && c.Terms.Review == nil {
				return bad("below_cost", "%s A price below cost to someone who can send you Medicare trips may look like paying for those trips. Raise it, or have a health care lawyer look and write down who did.", strings.Join(l, " "))
			}
		}
		var ends any
		if c.EndsOn != "" {
			ends = c.EndsOn
		}
		if err := t.exec("INSERT INTO contracts (agency_id, contract_id, facility_id, starts_on, ends_on, terms, made_by, made_by_name, made_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)",
			agency, id, c.FacilityID, c.StartsOn, ends, mustJSON(c.Terms), w.ID, w.Name, t.Now); err != nil {
			return err
		}
		return t.log(w.Name, "contract.proposed", id, c)
	})
}

// DecideContract approves or drops a contract someone else wrote. Trips that wait for a price, or
// are not on an invoice yet, are priced again.
func (s *Service) DecideContract(ctx context.Context, w *Who, agency, id string, yes bool) error {
	if err := w.can(agency, Approve); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		if err := t.exec("SELECT 1 FROM contracts WHERE agency_id=$1 AND contract_id=$2 FOR UPDATE", agency, id); err != nil {
			return err
		}
		l, err := t.contracts("AND contract_id=$2", id)
		if err != nil {
			return err
		}
		switch {
		case len(l) == 0:
			return ErrNotFound
		case l[0].ApprovedBy != "":
			return clash("already_decided", "This one is already approved.")
		case !yes:
			if err := t.exec("UPDATE contracts SET dropped_at=$3 WHERE agency_id=$1 AND contract_id=$2", agency, id, t.Now); err != nil {
				return err
			}
			return t.log(w.Name, "contract.dropped", id, nil)
		case l[0].madeByID == w.ID:
			return clash("second_person", "Someone else has to approve what you wrote.")
		}
		c := &l[0]
		tag, err := t.Exec(ctx, `UPDATE contracts SET approved_by=$3, approved_by_name=$4, approved_at=$5 WHERE agency_id=$1 AND contract_id=$2
			AND NOT EXISTS (SELECT 1 FROM contracts o WHERE o.agency_id=$1 AND o.facility_id=$6 AND o.starts_on=$7 AND o.approved_at IS NOT NULL)`, agency, id, w.ID, w.Name, t.Now, c.FacilityID, c.StartsOn)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return clash("same_start", "There is already an approved one that starts on %s.", c.StartsOn)
		}
		if err := t.log(w.Name, "contract.approved", id, nil); err != nil {
			return err
		}
		again, err := rowsOf[struct{ ID string }](t, "SELECT trip_id FROM trips WHERE agency_id=$1 AND state IN ('price','ready') AND service_date >= $2 AND ($3 = '' OR facility_id=$3) ORDER BY trip_id", agency, c.StartsOn, c.FacilityID)
		if err != nil {
			return err
		}
		for _, x := range again {
			if _, err := t.settle(x.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// Order lists the levels that have a price, always in the same order.
func (c Terms) Order() []string {
	return slices.DeleteFunc(slices.Clone(LevelList), func(k string) bool { return c.LevelCents[k] == 0 })
}
