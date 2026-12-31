// Package pretend makes up a city: emergencies, the ambulances that went, and the files the city's dispatch center sends
// about them, with everything that goes wrong in such files. It also knows the truth. All of it is invented.
package pretend

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
)

// Contracts are three contracts with the kinds of rules that real ones have, and invented names and sums.
const Contracts = `[
 {"contract_id": "PALM", "name": "City of Palm Bend", "from": "2026-01-01", "period": "month", "percent": 90, "clock_from": "complete", "count_in": "seconds",
  "categories": [{"code": "P1", "name": "Life-threatening", "dispatch_priorities": ["emergency"]}, {"code": "P2", "name": "Not life-threatening"}, {"code": "P3", "name": "No emergency"}],
  "zones": [{"zone_id": "CITY", "name": "The city"}],
  "limits": [{"category": "P1", "within": "8:59", "never_over": "14:59"}, {"category": "P2", "within": "12:59", "never_over": "17:59"}, {"category": "P3", "within": "19:59", "never_over": "24:59"}],
  "exemptions": {"ask_within_days": 10, "causes": ["Severe weather", "Mass casualty incident", "Wrong or missing information", "Overload", "Train across the only road"], "never_a_cause": ["Equipment failure", "Traffic", "Dispatch error"], "overload": {"calls": 4, "minutes": 60}},
  "damages": {"steps": [{"under_percent": 90, "cents": 200000}]}, "breach": [{"missed": 3, "of": 3}, {"missed": 3, "of": 6}], "report_due": {"day": 20},
  "columns": {"call_id": "Incident", "received": "Call Received", "complete": "Call Complete", "dispatched": "Unit Assigned", "arrived": "On Scene", "cancelled": "Cancelled", "category": "Priority", "changes": "Priority Changes", "unit": "Unit", "carries": "Transport Unit"}},
 {"contract_id": "GRAYSON", "name": "Grayson Creek County", "from": "2026-01-01", "period": "month", "percent": 90, "clock_from": "received", "count_in": "seconds", "few_calls": {"under": 100, "use_last": 100},
  "categories": [{"code": "P1", "name": "Life-threatening"}, {"code": "P2", "name": "Not life-threatening"}],
  "zones": [{"zone_id": "Z1", "name": "Zone 1"}, {"zone_id": "Z2", "name": "Zone 2"}, {"zone_id": "Z3", "name": "Zone 3"}],
  "limits": [{"category": "P1", "zones": ["Z1"], "within": "10:00"}, {"category": "P1", "zones": ["Z2", "Z3"], "within": "15:00"}, {"category": "P2", "within": "30:00"}],
  "exemptions": {"ask_within_days": 0, "causes": ["Severe weather", "Beyond our control"]},
  "damages": {"each_point_below_cents": 100000, "part_of_a_point_counts": true, "most_in_a_period_cents": 1000000}, "breach": [{"missed": 2, "of": 2}, {"missed": 3, "of": 5}], "report_due": {"business_day": 7, "holidays": ["2026-01-01", "2026-05-25", "2026-07-03", "2026-09-07", "2026-11-26", "2026-12-25", "2027-01-01"]}},
 {"contract_id": "HARBOR", "name": "Harbor Heights", "from": "2026-01-01", "period": "quarter", "percent": 90, "clock_from": "received", "count_in": "minutes", "cancelled": "judge", "downgraded": "lower",
  "categories": [{"code": "C3", "name": "Code 3"}, {"code": "C2", "name": "Code 2"}],
  "zones": [{"zone_id": "HH", "name": "The city"}],
  "limits": [{"category": "C3", "within": "10:00"}, {"category": "C2", "within": "15:00"}],
  "exemptions": {"ask_within_days": 0, "causes": ["Many calls at once", "Declared disaster", "Wrong address"]},
  "damages": {"steps": [{"under_percent": 90, "cents": 100000}, {"under_percent": 85, "cents": 200000}, {"under_percent": 80, "cents": 300000}], "each_late_call_cents": 2500, "each_minute_late_cents": 500, "calls_only_when_missed": true}, "report_due": {"day": 15}}
]`

// Truth is what really happened on one call.
type Truth struct {
	ID         string
	Zone       string
	Category   string
	Moves      []Move
	Received   time.Time
	Complete   time.Time
	Units      []Unit
	Arrived    time.Time // the first that can carry a patient. Zero: cancelled
	Cancelled  time.Time
	Exempt     bool // the city left it out
	Pause      int
	Lost       string // the file lost this time, and nobody has put it right yet: arrived
	LostZone   bool
	Twisted    bool // its times can be read two ways, and nobody has said which
	NeverKnown bool // nobody ever finds out when they arrived
}

type Move struct {
	At time.Time
	To string
}

type Unit struct {
	Name      string
	Carries   bool
	Sent      time.Time
	There     time.Time
	Cancelled time.Time
}

// City makes calls, day after day.
type City struct {
	Style int // which contract
	Zone  *time.Location
	Calls []*Truth
	r     *rand.Rand
	n     int
}

func New(style int, seed uint64, zone *time.Location) *City {
	return &City{Style: style, Zone: zone, r: rand.New(rand.NewPCG(seed, uint64(style)))}
}

func (c *City) Roll(p float64) bool { return c.r.Float64() < p }
func (c *City) N(n int) int         { return c.r.IntN(n) }

// Day makes the calls of one day.
func (c *City) Day(day time.Time) []*Truth {
	var out []*Truth
	perDay := []float64{14, 7, 9}[c.Style]
	bad := c.Roll(0.12) // a day on which everything is slow
	from := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, c.Zone)
	to := from.AddDate(0, 0, 1)
	for t := from.Add(c.wait(perDay)); t.Before(to); t = t.Add(c.wait(perDay)) {
		c.n++
		x := &Truth{ID: fmt.Sprintf("%s%02d-%05d", []string{"PB", "GC", "HH"}[c.Style], day.Year()%100, c.n), Received: t.Truncate(time.Second)}
		cats := [][]string{{"P1", "P2", "P3"}, {"P1", "P2"}, {"C3", "C2"}}[c.Style]
		x.Category = cats[min(c.N(len(cats)+1), len(cats)-1)]
		x.Zone = [][]string{{"CITY"}, {"Z1", "Z1", "Z2", "Z3"}, {"HH"}}[c.Style][c.N([]int{1, 4, 1}[c.Style])]
		x.Complete = x.Received.Add(time.Duration(5+c.N(60)) * time.Second)
		usual := map[string]float64{"P1": 5.4, "C3": 5.8, "P2": 8.5, "C2": 9, "P3": 12}[x.Category] + []float64{0, 1.5, 0}[c.Style]
		if x.Zone == "Z2" || x.Zone == "Z3" || c.Style == 1 && x.Category == "P2" {
			usual *= 1.8
		}
		if bad {
			usual *= 1.6
		}
		sent := x.Received.Add(time.Duration(20+c.N(90)) * time.Second)
		for i := range 1 + c.N(7)/5 + c.N(20)/19 {
			u := Unit{Name: fmt.Sprintf("M%d", 1+c.N(9)), Carries: i == 0 || c.Roll(0.6), Sent: sent.Add(time.Duration(i*c.N(200)) * time.Second)}
			drive := usual * (0.45 + c.r.ExpFloat64()*0.45)
			if c.Roll(0.02) {
				drive += 20
			}
			u.There = u.Sent.Add(time.Duration(drive*60) * time.Second)
			x.Units = append(x.Units, u)
		}
		first := time.Time{}
		for _, u := range x.Units {
			if u.Carries && (first.IsZero() || u.There.Before(first)) {
				first = u.There
			}
		}
		for c.Roll(0.09) && len(x.Moves) < 3 {
			now := x.Category
			if len(x.Moves) > 0 {
				now = x.Moves[len(x.Moves)-1].To
			}
			from := x.Complete
			if len(x.Moves) > 0 {
				from = x.Moves[len(x.Moves)-1].At
			}
			other := slices.DeleteFunc(slices.Clone(cats), func(s string) bool { return s == now })
			at := from.Add(time.Duration(1+c.N(900)) * time.Second)
			x.Moves = append(x.Moves, Move{at, other[c.N(len(other))]})
		}
		if c.Roll(0.05) { // cancelled on the way
			at := x.Received.Add(time.Duration(60+c.N(900)) * time.Second)
			if at.Before(first) {
				x.Cancelled = at
				for i := range x.Units {
					u := &x.Units[i]
					if u.There.Before(at) && !u.Carries {
						continue // a car that cannot carry anybody was there, and nothing about it matters
					}
					u.There, u.Cancelled = time.Time{}, at.Add(-time.Duration(c.N(20))*time.Second)
				}
				x.Units[0].Cancelled, x.Units[0].There = at, time.Time{} // the first one can always carry, and is sent back last
			}
		}
		if x.Cancelled.IsZero() {
			x.Arrived = first
		}
		out = append(out, x)
	}
	c.Calls = append(c.Calls, out...)
	return out
}

func (c *City) wait(perDay float64) time.Duration {
	return time.Duration(c.r.ExpFloat64() / perDay * 24 * float64(time.Hour))
}

// File writes calls as the city's dispatch center exports them. Each city has its own names, order and way to write a time.
func (c *City) File(calls []*Truth) []byte {
	var b strings.Builder
	when := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		t = t.In(c.Zone)
		return t.Format([]string{"01/02/2006 03:04:05 PM", "2006-01-02 15:04:05", "1/2/2006 15:04:05"}[c.Style])
	}
	line := func(cells ...string) {
		sep := []string{",", ";", ","}[c.Style]
		for i, s := range cells {
			if strings.ContainsAny(s, `,;"`) {
				cells[i] = `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
			}
		}
		b.WriteString(strings.Join(cells, sep) + []string{"\r\n", "\n", "\n"}[c.Style])
	}
	switch c.Style {
	case 0:
		b.WriteString("\ufeff")
		line("Incident", "Address Type", "Priority", "Call Received", "Call Complete", "Unit", "Transport Unit", "Unit Assigned", "On Scene", "Cancelled", "Priority Changes")
	case 1:
		line("zone", "call_id", "category", "received", "complete", "dispatched", "arrived", "cancelled", "unit", "carries", "changes")
	case 2:
		line("call_id", "received", "complete", "category", "arrived", "dispatched", "cancelled", "unit", "carries", "changes", "zone")
	}
	for _, x := range calls {
		var moves []string
		for _, m := range x.Moves {
			moves = append(moves, m.To+"@"+when(m.At))
		}
		if len(moves) > 1 && c.Roll(0.3) {
			moves[0], moves[1] = moves[1], moves[0]
		}
		units := slices.Clone(x.Units)
		c.r.Shuffle(len(units), func(i, j int) { units[i], units[j] = units[j], units[i] })
		for _, u := range units {
			there, zone := when(u.There), x.Zone
			if x.Lost != "" {
				there = ""
			}
			if x.LostZone {
				zone = "?"
			}
			carries := map[bool]string{true: "Yes", false: "No"}[u.Carries]
			ch := strings.Join(moves, "; ")
			switch c.Style {
			case 0:
				line(x.ID, "Street", x.Category, when(x.Received), when(x.Complete), u.Name, carries, when(u.Sent), there, when(u.Cancelled), ch)
			case 1:
				line(zone, x.ID, x.Category, when(x.Received), when(x.Complete), when(u.Sent), there, when(u.Cancelled), u.Name, carries, ch)
			case 2:
				line(x.ID, when(x.Received), when(x.Complete), x.Category, there, when(u.Sent), when(u.Cancelled), u.Name, carries, ch, zone)
			}
		}
	}
	return []byte(b.String())
}
