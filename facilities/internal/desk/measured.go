package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"
)

// Measured is what a trip costs the agency by its own books. The costs part works it out from
// approved months and sends it here. Someone's guess on the price list may be higher, never lower.
type Measured struct {
	AgencyID  string           `json:"agency_id"`
	CostCents map[string]int64 `json:"cost_cents"`
	MileCents int64            `json:"cost_mile_cents"`
	Rides     map[string]int   `json:"rides"` // how many trips each cost rests on
	Months    []string         `json:"months"`
	At        time.Time        `json:"-"`
}

// enough is how many trips it takes for a cost to say something.
const enough = 10

// PutMeasured keeps the newest costs. The same again changes nothing.
func (s *Service) PutMeasured(ctx context.Context, m Measured) error {
	for k, v := range m.CostCents {
		if Levels[k] == "" || v < 0 || v > 1e8 {
			return bad("bad_cost", "cost_cents must name levels of service such as A0428, each with 0 to 100,000,000 cents.")
		}
	}
	if m.MileCents < 0 || m.MileCents > 1e8 || len(m.CostCents) == 0 || len(m.Months) == 0 || len(m.Months) > 60 {
		return bad("bad_cost", "Send cost_cents for at least one level, cost_mile_cents, and the months they come from.")
	}
	for _, x := range m.Months {
		if !goodDay(x + "-01") {
			return bad("bad_cost", "months must be written YYYY-MM.")
		}
	}
	use := map[string]int64{}
	for k, v := range m.CostCents {
		if m.Rides[k] >= enough {
			use[k] = v
		}
	}
	return s.In(ctx, m.AgencyID, func(t *Tx) error {
		cost, months := string(mustJSON(use)), string(mustJSON(m.Months))
		tag, err := t.Exec(t.ctx, `INSERT INTO measured (agency_id, cost_cents, mile_cents, months, at) VALUES ($1,$2,$3,$4,$5) ON CONFLICT (agency_id) DO UPDATE SET cost_cents=excluded.cost_cents, mile_cents=excluded.mile_cents, months=excluded.months, at=excluded.at
			WHERE (measured.cost_cents, measured.mile_cents, measured.months) IS DISTINCT FROM (excluded.cost_cents, excluded.mile_cents, excluded.months)`, m.AgencyID, cost, m.MileCents, months, t.Now)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return t.log("costs", "cost.measured", m.AgencyID, map[string]any{"cost_cents": use, "cost_mile_cents": m.MileCents, "months": len(m.Months)})
	})
}

// measured is nil when the costs part never sent anything.
func (t *Tx) measured() (*Measured, error) {
	m := &Measured{AgencyID: t.Agency.ID}
	var cost, months []byte
	ok, err := t.one("SELECT cost_cents, mile_cents, months, at FROM measured WHERE agency_id=$1", []any{t.Agency.ID}, &cost, &m.MileCents, &months, &m.At)
	if err != nil || !ok {
		return nil, err
	}
	if err := json.Unmarshal(cost, &m.CostCents); err != nil {
		return nil, err
	}
	m.At = m.At.In(t.Now.Location())
	return m, json.Unmarshal(months, &m.Months)
}

// Measured says it to a person.
func (s *Service) Measured(ctx context.Context, w *Who, agency string) (m *Measured, err error) {
	if err := w.can(agency, Look); err != nil {
		return nil, err
	}
	err = s.In(ctx, agency, func(t *Tx) (err error) { m, err = t.measured(); return })
	return m, err
}

// Against is the price list with the higher of both costs: the one written on it, and the measured one.
func (m *Measured) Against(list Terms) Terms {
	if m == nil {
		return list
	}
	list.CostCents = maps.Clone(list.CostCents)
	if list.CostCents == nil {
		list.CostCents = map[string]int64{}
	}
	for k, v := range m.CostCents {
		list.CostCents[k] = max(list.CostCents[k], v)
	}
	list.CostMileCents = max(list.CostMileCents, m.MileCents)
	return list
}

// Higher lists where the books say more than the price list.
func (m *Measured) Higher(list *Terms) (out []string) {
	if m == nil || list == nil {
		return nil
	}
	for _, k := range LevelList {
		if v := m.CostCents[k]; v > list.CostCents[k] && slices.Contains(list.Order(), k) {
			was := "nothing"
			if c := list.CostCents[k]; c > 0 {
				was = Dollars(c)
			}
			out = append(out, fmt.Sprintf("%s: the books say %s, the price list says %s.", Levels[k], Dollars(v), was))
		}
	}
	if m.MileCents > list.CostMileCents {
		out = append(out, fmt.Sprintf("Each mile: the books say %s, the price list says %s.", Dollars(m.MileCents), Dollars(list.CostMileCents)))
	}
	return out
}

// Ride is a trip that a facility pays for, and how its money stands.
type Ride struct {
	TripID   string `json:"trip_id"`
	Facility string `json:"facility"`
	Cents    int64  `json:"cents"` // what it was billed, less what was credited
	Paid     int64  `json:"paid_cents"`
	Open     int64  `json:"open_cents"`
}

// Rides lists the trips of some days that a facility was billed for. The costs part asks for them.
func (s *Service) Rides(ctx context.Context, agency, from, to string) (out []Ride, err error) {
	if !goodDay(from) || !goodDay(to) || from > to {
		return nil, bad("bad_range", "Give a from day and a to day, YYYY-MM-DD.")
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		out, err = rowsOf[Ride](t, `SELECT c.trip_id, f.name AS facility, c.cents - k.credited AS cents, p.paid, c.cents - k.credited - p.paid AS open
			FROM charges c JOIN facilities f USING (agency_id, facility_id),
			LATERAL (SELECT coalesce(sum(cents),0)::bigint AS credited FROM credits WHERE agency_id=c.agency_id AND charge_id=c.charge_id AND number IS NOT NULL) k,
			LATERAL (SELECT coalesce(sum(cents),0)::bigint AS paid FROM applied WHERE agency_id=c.agency_id AND charge_id=c.charge_id) p
			WHERE c.agency_id=$1 AND c.kind='trip' AND c.void_at IS NULL AND NOT c.released AND c.service_date BETWEEN $2::date AND $3::date ORDER BY c.trip_id`, agency, from, to)
		return err
	})
	return out, err
}
