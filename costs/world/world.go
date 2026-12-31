// Package world makes up ambulance agencies with everything they drove and spent, and holds the
// real program against them.
package world

import (
	"fmt"
	"math/rand/v2"
	"time"

	"loadedmile/costs/calc"
	"loadedmile/costs/desk"
)

// Plan says how large the made-up world is.
type Plan struct {
	Seed     uint64
	Agencies int
	Months   int
	Size     int // of a hundred; 100 is about 600 calls a month
	First    string
}

// Agency is one made-up agency and the truth about it.
type Agency struct {
	A      desk.Agency
	Months []*Month
}

// Month is what really happened in one.
type Month struct {
	Month  string
	Trips  []desk.Trip
	Duties []desk.Duty
	Books  []desk.Line // these come from another part
	Typed  []desk.Line // these a person types
	Forgot bool        // the person forgets one of them first, and is asked
	Slip   bool        // the person types one ten times as large first
	Late   int         // trips whose time is corrected after the month was approved
}

type contract struct {
	name       string
	base, mile int64
	verdict    string // how the made-up numbers were chosen
}

var contracts = []contract{{"Quick Dialysis", 600, 0, calc.Loses}, {"Cedar Grove Nursing Home", 9000, 200, calc.Helps}, {"Riverbend Hospital", 95000, 1500, calc.Earns}}

var names = []string{"Bluebonnet EMS", "Caprock Ambulance", "Pecan Valley EMS", "Llano Ridge Ambulance", "Prairie Star EMS", "Big Thicket Ambulance", "Seven Creeks EMS", "Mustang Draw EMS"}
var owners = []string{"government", "for_profit", "nonprofit"}

// New makes a world up. The same plan makes the same world.
func New(p Plan) []*Agency {
	var out []*Agency
	for i := range p.Agencies {
		r := rand.New(rand.NewPCG(p.Seed, uint64(i)))
		id := fmt.Sprintf("AG%02d", i+1)
		a := &Agency{A: desk.Agency{ID: id, Name: fmt.Sprintf("%s (made up)", names[i%len(names)]), Timezone: "America/Chicago", Owner: owners[i%3]}}
		size := p.Size + r.IntN(1+p.Size/2)
		for n := range p.Months {
			a.Months = append(a.Months, month(r, id, desk.Months(p.First, n), size, n))
		}
		out = append(out, a)
	}
	return out
}

func month(r *rand.Rand, id, name string, size, n int) *Month {
	m := &Month{Month: name, Forgot: r.IntN(4) == 0, Slip: r.IntN(5) == 0}
	if r.IntN(4) == 0 {
		m.Late = 1 + r.IntN(4)
	}
	first, _ := time.Parse("2006-01", name)
	var duty, tenths, charge int64
	rides := 0
	for d := first; d.Month() == first.Month(); d = d.AddDate(0, 0, 1) {
		day := d.Format(time.DateOnly)
		weekday := d.Weekday() != time.Saturday && d.Weekday() != time.Sunday
		on := func(pool string, k int, minutes int64) {
			m.Duties = append(m.Duties, desk.Duty{ID: fmt.Sprintf("%s-%s-%s%d", id, day, pool[:1], k), Version: 1, Day: day, Pool: pool, Minutes: minutes})
			duty += minutes
		}
		for k := range max(1, 4*size/100) {
			on("emergency", k, 720+r.Int64N(31))
		}
		calls := func(pool string, count int, make func(*desk.Trip)) {
			for k := range count {
				t := desk.Trip{ID: fmt.Sprintf("%s-%s-%s%03d", id, day, pool[:1], k), Version: 1, Day: day, Pool: pool, Miles: 20 + r.Int64N(180), Empty: r.Int64N(160)}
				t.Minutes = 35 + (t.Miles+t.Empty)/6 + r.Int64N(25)
				make(&t)
				if t.Level == "" {
					t.Miles, t.Minutes = 0, t.Minutes*2/3
				} else {
					rides++
				}
				tenths += t.Miles + t.Empty
				charge += t.Charge
				m.Trips = append(m.Trips, t)
			}
		}
		calls("emergency", max(1, (8+r.IntN(5))*size/100), func(t *desk.Trip) {
			if r.IntN(5) == 0 {
				return // nobody was carried
			}
			t.Level = []string{"A0429", "A0429", "A0427", "A0427", "A0427", "A0433"}[r.IntN(6)]
			t.Charge = map[string]int64{"A0429": 115000, "A0427": 165000, "A0433": 210000}[t.Level] + t.Miles*220
			switch t.Payer = []string{"Medicare", "Medicare", "Texas Medicaid", "Health plan", "Patient"}[r.IntN(5)]; t.Payer {
			case "Medicare":
				t.Paid = t.Charge * 38 / 100
			case "Texas Medicaid":
				t.Paid = t.Charge * 24 / 100
			case "Health plan":
				t.Paid = t.Charge * 80 / 100
			default:
				t.Paid = t.Charge * r.Int64N(12) / 100
			}
		})
		if !weekday {
			continue
		}
		for k := range (5*size + 99) / 100 {
			on("planned", k, 600+r.Int64N(31))
		}
		calls("planned", max(3, (12+r.IntN(5))*size/100), func(t *desk.Trip) {
			if r.IntN(12) == 0 { // the patient was not ready
				if r.IntN(2) == 0 {
					t.Contract = contracts[r.IntN(3)].name
				}
				return
			}
			t.Level = []string{"A0428", "A0428", "A0428", "A0426"}[r.IntN(4)]
			t.Charge = map[string]int64{"A0428": 87500, "A0426": 125000}[t.Level] + t.Miles*220
			if c := r.IntN(5); c < 3 {
				x := contracts[c]
				t.Contract, t.Payer, t.Paid = x.name, "The facility", x.base+x.mile*t.Miles/10
				t.Charge = t.Paid
			} else {
				t.Payer, t.Paid = "Medicare", t.Charge*42/100
			}
		})
	}
	pay := duty * 6800 / 60 * (97 + r.Int64N(7)) / 100
	line := func(kind string, cents int64, months int, note string) desk.Line {
		return desk.Line{Kind: kind, Cents: cents, First: name, Months: months, Note: note}
	}
	books := func(kind string, cents int64) {
		l := line(kind, cents, 1, "")
		l.ID, l.Version = fmt.Sprintf("%s-%s-%s", id, name, kind), 1
		m.Books = append(m.Books, l)
	}
	books("crew_pay", pay)
	books("crew_benefits", pay*18/100)
	books("dispatch_pay", int64(size)*12000)
	books("office_pay", int64(size)*21000)
	books("fuel", tenths*(52+r.Int64N(12))/10)
	books("repairs", tenths*(18+r.Int64N(20))/10)
	books("billing", charge*4/100)
	m.Typed = append(m.Typed, line("medical_supplies", int64(rides)*(900+r.Int64N(300)), 1, "Two suppliers"), line("station_running", 310000+r.Int64N(50000), 1, ""), line("in_city", int64(size)*150000, 1, ""))
	if n == 0 { // bought once, for years
		half := 4000
		m.Typed = append(m.Typed, line("ambulance", int64(max(1, size*7/100))*24000000, 84, "Bought for $260,000 each, and worth $20,000 in the end"), line("ambulance_insurance", int64(size)*36001, 12, "The year's premium"),
			line("equipment", int64(size)*250007, 96, "Monitors and stretchers"), line("liability", 4811113, 12, ""))
		l := line("station", 120000000, 360, "Shared with the fire department")
		l.ShareBps = &half
		m.Typed = append(m.Typed, l)
	}
	if n > 0 && n%12 == 0 {
		m.Typed = append(m.Typed, line("ambulance_insurance", int64(size)*37003, 12, "The year's premium"), line("liability", 4911113, 12, ""))
	}
	if r.IntN(6) == 0 { // money given back
		m.Typed = append(m.Typed, line("repairs", -int64(1+r.IntN(40000)), 1, "The garage gave some back"))
	}
	r.Shuffle(len(m.Trips), func(i, j int) { m.Trips[i], m.Trips[j] = m.Trips[j], m.Trips[i] })
	return m
}
