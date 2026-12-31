// Package pretend is a made-up ambulance agency. It knows where every container really is and what really happened to it,
// also when nobody wrote it down. It shares no code with the log, so the proof can compare the two.
package pretend

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"time"
)

// Paper is a record as somebody writes it down, ready to be sent as JSON, and the moment it reaches the program.
type Paper struct {
	Comes time.Time
	Body  map[string]any
}

// Chart is what a crew charted on a trip.
type Chart struct {
	Trip  string
	Date  string
	Seq   int64
	Doses []Dose
	Ready time.Time
}

type Dose struct {
	RxNorm, Amount, Unit, UnitLabel, By string
	Before                              bool
}

// Truth is what a perfect log must find, by container or trip.
type Truth struct {
	Status string // stock, open, used, gone, missing
	Place  string
	Left   int64 // thousandths
	Wrong  []string
}

type thing struct {
	id, item, place string
	holds           int64
	expires         string
	left            int64
	status          string
	wrong           []string
	stolen          bool
	quietly         bool // moved, and nobody wrote it down
}

// Item is one drug the agency carries.
type Item struct {
	ID, RxNorm, Unit string
	Holds            int64 // thousandths
}

// World runs day by day.
type World struct {
	R       *rand.Rand
	Zone    *time.Location
	Items   []Item
	Trucks  []string
	Medics  []string // may give
	Basics  []string // may not
	Things  map[string]*thing
	Papers  []Paper
	Charts  []Chart
	Trips   map[string][]string // the questions each trip must raise
	Calm    bool
	n, seq  int
	message int
}

func New(seed uint64, zone *time.Location, calm bool) *World {
	return &World{R: rand.New(rand.NewPCG(seed, 9)), Zone: zone, Calm: calm, Things: map[string]*thing{}, Trips: map[string][]string{},
		Items:  []Item{{"FENT", "4337", "mcg", 100_000}, {"KETA", "6130", "mg", 500_000}, {"MIDA", "6960", "mg", 10_000}, {"MORP", "7052", "mg", 10_000}},
		Trucks: []string{"M1", "M2", "M3", "M4", "M5"}, Medics: []string{"P1", "P2", "P3", "P4", "P5", "P6"}, Basics: []string{"E1", "E2"}}
}

func (w *World) chance(p float64) bool { return !w.Calm && w.R.Float64() < p }

func (w *World) write(at time.Time, kind, by, place string, more map[string]any) string {
	w.message++
	id := fmt.Sprintf("m%06d", w.message)
	b := map[string]any{"message_id": id, "agency_id": "AG1", "type": kind, "at": at.Format(time.RFC3339), "by": by, "place_id": place}
	for k, v := range more {
		b[k] = v
	}
	comes := at.Add(time.Duration(w.R.IntN(120)) * time.Second)
	if w.chance(0.15) { // no signal for hours
		comes = at.Add(time.Duration(1+w.R.IntN(20)) * time.Hour)
	}
	w.Papers = append(w.Papers, Paper{comes, b})
	return id
}

func (w *World) in(place string) (out []*thing) {
	for _, t := range w.Things {
		if t.place == place && !t.stolen && (t.status == "stock" || t.status == "open") {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b *thing) int {
		if a.id < b.id {
			return -1
		}
		return 1
	})
	return
}

func list(things []*thing) []any {
	out := []any{}
	for _, t := range things {
		out = append(out, map[string]any{"vial_id": t.id})
	}
	return out
}

func (w *World) amount(n int64) string { return fmt.Sprintf("%d.%03d", n/1000, n%1000) }

// Buy brings containers from the supplier into the safe.
func (w *World) Buy(at time.Time, each int) {
	var got []any
	for _, x := range w.Items {
		for range each {
			w.n++
			t := &thing{id: fmt.Sprintf("V%05d", w.n), item: x.ID, place: "SAFE", holds: x.Holds, left: x.Holds, status: "stock", expires: at.AddDate(0, 6+w.R.IntN(12), 0).Format(time.DateOnly)}
			w.Things[t.id] = t
			got = append(got, map[string]any{"vial_id": t.id, "item_id": x.ID, "lot": "L1", "expires_on": t.expires})
		}
	}
	w.write(at, "receive", "BOSS", "SAFE", map[string]any{"vials": got, "outside": map[string]any{"kind": "supplier", "name": "Sample Drug Supply", "address": "1 Sample Way, Dallas, TX 75001", "dea_number": "RS1234563", "person": "", "invoice": "I1"}})
}

func (w *World) item(id string) Item {
	return w.Items[slices.IndexFunc(w.Items, func(x Item) bool { return x.ID == id })]
}

// Day is one day: a count and a restock in the morning, calls, a count in the evening. Between them things go wrong.
func (w *World) Day(day time.Time) {
	clock := func(h, m int) time.Time {
		return time.Date(day.Year(), day.Month(), day.Day(), h, m, w.R.IntN(60), 0, w.Zone)
	}
	if len(w.in("SAFE")) < 40 {
		w.Buy(clock(6, 0), 25)
	}
	w.count("SAFE", clock(6, 30))
	for i, truck := range w.Trucks {
		// Fill it up to three of each. Each truck has its own minutes, so that no two records share a moment.
		have := map[string]int{}
		for _, t := range w.in(truck) {
			if t.status == "stock" {
				have[t.item]++
			}
		}
		var take []*thing
		for _, t := range w.in("SAFE") {
			if have[t.item] < 3 && t.status == "stock" {
				have[t.item]++
				take = append(take, t)
			}
		}
		if len(take) > 0 {
			var told []*thing
			for _, t := range take {
				t.place = truck
				if w.chance(0.01) { // put in the pocket and not on the list
					t.wrong, t.quietly = append(t.wrong, "moved"), true
				} else {
					told = append(told, t)
				}
			}
			if len(told) > 0 {
				w.write(clock(6, 35+4*i), "move", "BOSS", "SAFE", map[string]any{"to_place_id": truck, "vials": list(told), "handed_to": w.Medics[i]})
			}
		}
		w.count(truck, clock(7, 5+i))
		for c := range 1 + w.R.IntN(3) {
			w.call(truck, i, clock(9+4*c, w.R.IntN(40)))
		}
		if w.chance(0.004) { // somebody takes one home
			if things := w.in(truck); len(things) > 0 {
				t := things[w.R.IntN(len(things))]
				t.stolen, t.status = true, "missing"
			}
		}
		if w.chance(0.006) { // dropped, and written down as it should be
			if things := w.in(truck); len(things) > 0 {
				if t := things[w.R.IntN(len(things))]; t.status == "stock" && !t.quietly {
					w.write(clock(20, 30+i), "waste", w.Medics[i], truck, map[string]any{"vials": []any{map[string]any{"vial_id": t.id, "amount": w.amount(t.left)}}, "witness": w.Medics[(i+1)%6], "manner": "broken on the floor", "reason": "dropped"})
					t.left, t.status = 0, "used"
				}
			}
		}
		w.count(truck, clock(21, 5+i))
	}
	w.count("SAFE", clock(22, 0))
	if day.Day() == 28 { // expired ones go to be destroyed
		var old []*thing
		for _, t := range w.in("SAFE") {
			if t.expires < day.AddDate(0, 0, 40).Format(time.DateOnly) && t.status == "stock" && !t.quietly {
				old = append(old, t)
			}
		}
		if len(old) > 0 {
			w.write(clock(22, 30), "send", "BOSS", "SAFE", map[string]any{"vials": list(old), "manner": "sent to be burned", "reason": "expired", "outside": map[string]any{"kind": "destroyer", "name": "Sample Returns", "address": "2 Sample Way, Dallas, TX 75001", "dea_number": "RS1234563", "person": "Pat Sample, driver", "invoice": ""}})
			for _, t := range old {
				t.status = "gone"
			}
		}
	}
}

func (w *World) count(place string, at time.Time) {
	things := w.in(place)
	for _, t := range things {
		t.quietly = false // seen, so the log knows where it is
	}
	w.write(at, "count", w.Medics[w.R.IntN(6)], place, map[string]any{"vials": list(things), "witness": "BOSS"})
}

// call is one patient who needs a drug.
func (w *World) call(truck string, crew int, at time.Time) {
	var can []*thing
	for _, t := range w.in(truck) {
		if t.status == "stock" {
			can = append(can, t)
		}
	}
	if len(can) == 0 {
		return
	}
	t := can[w.R.IntN(len(can))]
	x := w.item(t.item)
	w.seq++
	trip := fmt.Sprintf("T%05d", w.seq)
	by := w.Medics[crew]
	n := x.Holds / 4 * int64(1+w.R.IntN(4))
	c := Chart{Trip: trip, Date: at.Format(time.DateOnly), Seq: int64(w.seq), Ready: at.Add(5 * time.Hour)}
	unit, label := "3706015", "Micrograms (mcg)"
	charted := w.amount(n)
	if x.Unit == "mg" {
		unit, label = "3706021", "Milligrams (mg)"
	} else if w.R.IntN(2) == 0 { // the same dose in other words
		unit, label, charted = "3706021", "Milligrams (mg)", fmt.Sprintf("%.6f", float64(n)/1_000_000)
	}
	raise := func(what string) { w.Trips[trip] = append(w.Trips[trip], what) }
	given := by
	if w.chance(0.01) {
		given = w.Basics[w.R.IntN(2)]
		t.wrong = append(t.wrong, "may_not_give")
	}
	doses := 1
	if n > x.Holds/2 && w.R.IntN(3) == 0 {
		doses = 2
	}
	logged := true
	if at.Format(time.DateOnly) > t.expires { // nobody looked at the label
		t.wrong = append(t.wrong, "expired_given")
	}
	if w.chance(0.01) { // given, and nobody wrote it down. The next count misses it
		logged = false
		raise("chart_only")
		t.wrong = slices.DeleteFunc(append(t.wrong, "missing"), func(s string) bool { return s == "expired_given" || s == "may_not_give" }) // nobody can know
	}
	if logged {
		part := n / int64(doses)
		for d := range doses {
			w.write(at.Add(time.Duration(5*d)*time.Minute), "give", given, truck, map[string]any{"trip_id": trip, "vials": []any{map[string]any{"vial_id": t.id, "amount": w.amount(part)}}})
		}
	}
	t.left -= n
	t.status = "open"
	if rest := t.left; rest > 0 && logged {
		switch {
		case w.chance(0.01): // nobody says what became of it, and the count finds nothing
			t.status = "missing"
			t.stolen = true
		default:
			more := map[string]any{"vials": []any{map[string]any{"vial_id": t.id, "amount": w.amount(rest)}}, "witness": "Sam Sample, RN", "manner": "down the drain"}
			switch {
			case w.chance(0.01):
				delete(more, "witness")
				t.wrong = append(t.wrong, "no_witness")
			case w.chance(0.01):
				more["witness"] = by
				t.wrong = append(t.wrong, "own_witness")
			}
			w.write(at.Add(40*time.Minute), "waste", by, truck, more)
			t.left = 0
		}
	}
	if t.left == 0 {
		t.status = "used"
	}
	if !logged {
		t.status, t.stolen, t.left = "missing", true, x.Holds
	}
	switch {
	case !logged:
	case w.chance(0.01): // charted a different amount
		charted = "1.111"
		raise("differs")
	case w.chance(0.01): // forgot to chart it
		charted = ""
		raise("log_only")
	case w.chance(0.005): // by weight
		unit, label = "3706039", "Milligrams per Kilogram (mg/kg)"
		raise("chart_unclear")
	case w.chance(0.005) && given == by:
		given = w.Medics[(crew+1)%6]
		raise("other_person")
	}
	if charted != "" {
		c.Doses = append(c.Doses, Dose{x.RxNorm, charted, unit, label, given, false})
	}
	c.Doses = append(c.Doses, Dose{"1191", "324", "3706021", "Milligrams (mg)", by, false}) // aspirin is nobody's business here
	if w.R.IntN(20) == 0 {
		c.Doses = append(c.Doses, Dose{"7052", "4", "3706021", "Milligrams (mg)", "", true}) // given by others before the crew came
	}
	w.Charts = append(w.Charts, c)
}

// Truths is where everything really is.
func (w *World) Truths() map[string]Truth {
	out := map[string]Truth{}
	for id, t := range w.Things {
		x := Truth{Status: t.status, Place: t.place, Left: t.left, Wrong: slices.Clone(t.wrong)}
		if t.stolen && !slices.Contains(x.Wrong, "missing") {
			x.Wrong = append(x.Wrong, "missing")
		}
		slices.Sort(x.Wrong)
		out[id] = x
	}
	return out
}
