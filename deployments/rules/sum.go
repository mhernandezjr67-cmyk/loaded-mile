package rules

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Tabs is the order of the packet, near that of the state's own form.
var Tabs = []string{"labor", "backfill", "meals", "lodging", "airfare", "drives", "parking", "toll", "taxi", "equipment", "repair", "service", "materials", "laundry", "group_meal", "rental", "fuel", "contract"}

// TabWords names the tabs.
var TabWords = map[string]string{"labor": "Deployed labor", "backfill": "Backfill labor", "meals": "Meals", "drives": "Private cars", "equipment": "Equipment", "lodging": "Hotels", "airfare": "Flights", "parking": "Parking", "toll": "Tolls", "taxi": "Taxis", "repair": "Repairs of damage", "service": "Service", "materials": "Materials", "laundry": "Laundry", "group_meal": "Meals for the group", "rental": "Rentals", "fuel": "Fuel for rentals", "contract": "Contract work"}

// Today is one person's day as the form shows it.
type Today struct {
	Day     string   `json:"day"`
	Min     int      `json:"minutes"`
	Outside int      `json:"outside,omitempty"` // minutes nobody pays, before the call or after the way home
	Times   []string `json:"times"`             // 07:00 to 19:30, Medic 4
	Acts    []Act    `json:"acts"`
	Checks  []Check  `json:"checks"`
	Night   *Night   `json:"night,omitempty"`
	Given   bool     `json:"meals_given"`
	Signed  *Sign    `json:"signed,omitempty"` // only while the day still says what was signed
	Changed bool     `json:"changed_since,omitempty"`
	Of      string   `json:"of"`
	pieces  []piece
}

func zone(s string) *time.Location {
	z, err := time.LoadLocation(cmp.Or(s, "America/Chicago"))
	if err != nil {
		z, _ = time.LoadLocation("America/Chicago")
	}
	return z
}

// Now is the moment in the agency's own time.
func (b *Book) Now(t time.Time) string { return t.In(zone(b.Settings.Zone)).Format(Moment) }

func later(a, b string) string { return max(a, b) }

func earlier(a, b string) string {
	if a == "" || b != "" && b < a {
		return b
	}
	return a
}

// Days gives each day of a person on the mission, from the call to the way home or now.
func (b *Book) Days(p *Person, now time.Time) []Today {
	z := zone(b.Settings.Zone)
	d := b.Diaries[p.ID]
	if d == nil {
		d = &Diary{}
	}
	by, out := pieces(d.Spans, later(p.From, b.Mission.From), earlier(p.Until, b.Mission.Until), now, z)
	end := now.In(z).Format(time.DateOnly)
	if p.Until != "" {
		end = min(end, day(p.Until))
	}
	all := map[string]bool{}
	for x := day(p.From); x != "" && x <= end && len(all) < 400; x = plus(x, 1) {
		all[x] = true
	}
	for x := range by {
		all[x] = true
	}
	for x := range out {
		all[x] = true
	}
	for _, a := range d.Acts {
		all[day(a.At)] = true
	}
	var l []Today
	for x := range all {
		t := Today{Day: x, Outside: out[x], Times: []string{}, Acts: []Act{}, Checks: []Check{}, pieces: by[x]}
		slices.SortFunc(t.pieces, func(a, b piece) int { return a.a.Compare(b.a) })
		t.Min = joined(t.pieces)
		for _, q := range t.pieces {
			to := q.b.Format("15:04")
			if q.b.Format(time.DateOnly) != x {
				to = "24:00"
			}
			s := q.a.Format("15:04") + " to " + to
			if q.unit != "" {
				s += ", " + q.unit
			}
			t.Times = append(t.Times, s)
		}
		for _, a := range d.Acts {
			if day(a.At) == x {
				t.Acts = append(t.Acts, a)
			}
		}
		slices.SortStableFunc(t.Acts, func(a, b Act) int { return cmp.Compare(a.At, b.At) })
		for _, c := range d.Checks {
			if c.Day == x {
				t.Checks = append(t.Checks, c)
			}
		}
		for _, n := range d.Nights {
			if n.Day == x {
				t.Night = &n
			}
		}
		for _, m := range d.Meals {
			if m.Day == x {
				t.Given = m.Given
			}
		}
		raw, _ := json.Marshal([]any{x, t.Times, t.Acts, t.Checks, t.Night, t.Given})
		h := sha256.Sum256(raw)
		t.Of = hex.EncodeToString(h[:8])
		for _, s := range d.Signed {
			if s.Day == x {
				if s.Of == t.Of {
					t.Signed, t.Changed = &s, false
				} else {
					t.Changed = true
				}
			}
		}
		l = append(l, t)
	}
	slices.SortFunc(l, func(a, b Today) int { return cmp.Compare(a.Day, b.Day) })
	return l
}

func share(minutes int, rate, per int64) int64 {
	n := int64(minutes) * rate
	return (n + per/2) / per
}

// form says what is missing on the day's ICS-214, which every hour, vehicle and night needs.
func form(t *Today) []string {
	switch {
	case t.Signed != nil && len(t.Acts) == 0:
		return []string{"The day's log has no entry"}
	case t.Signed != nil:
		return nil
	case t.Changed:
		return []string{"The day's log was changed after it was signed"}
	}
	return []string{"The day's log is not signed"}
}

type hours struct{ min, over int }

// overtime splits a person's hours of the mission. Hours at home in the same work period count
// first when they came first.
func (b *Book) overtime(p *Person, l []Today) map[string]hours {
	s := &b.Settings
	limit, length, first := s.OverAfter*60, s.PeriodDays, s.PeriodFirst
	home := map[string]int{}
	if p.Pay == "volunteer" {
		limit, length, first = volunteerWeek, 7, day(p.From)
	} else {
		for _, h := range b.Home {
			if h.Person == p.ID {
				home[h.Day] += h.Minutes
			}
		}
	}
	out := map[string]hours{}
	if length < 1 || limit < 1 || !isDay(first) {
		limit, length, first = 40*60, 7, "2026-01-04" // a Sunday
	}
	period := func(d string) int {
		n := days(first, d)
		if n < 0 {
			n -= length - 1
		}
		return n / length
	}
	all := map[string]bool{}
	away := map[string]int{}
	for _, t := range l {
		all[t.Day], away[t.Day] = true, t.Min
	}
	for d := range home {
		all[d] = true
	}
	sum := map[int]int{}
	for _, d := range slices.Sorted(maps.Keys(all)) {
		k := period(d)
		before := d <= day(p.From) // at home before the call; otherwise after the way back
		if before {
			sum[k] += home[d]
		}
		m := away[d]
		over := min(m, max(0, sum[k]+m-limit))
		sum[k] += m
		if !before {
			sum[k] += home[d]
		}
		out[d] = hours{m, over}
	}
	return out
}

func (b *Book) stub(person, d string) string {
	for _, s := range b.Stubs {
		if s.Person == person && s.From <= d && d <= s.Until && s.File != "" {
			return s.File
		}
	}
	return ""
}

// Lines works out everything that can be claimed, and what is missing on what can not.
func (b *Book) Lines(now time.Time) []Line {
	var out []Line
	m := &b.Mission
	names := map[string]string{}
	seen := map[string]map[string]*Today{} // person -> day
	type use struct {
		p     *Person
		t     *Today
		parts []piece
	}
	used := map[string]map[string][]use{} // unit -> day
	eaten := map[string]bool{}            // person/day with a meal for the group
	for _, r := range b.Receipts {
		if r.Kind == "group_meal" {
			for _, p := range r.People {
				eaten[p+"/"+r.Day] = true
			}
		}
	}
	for i := range m.People {
		p := &m.People[i]
		names[p.ID] = p.Name
		l := b.Days(p, now)
		seen[p.ID] = map[string]*Today{}
		split := b.overtime(p, l)
		for k := range l {
			t := &l[k]
			seen[p.ID][t.Day] = t
			if t.Min == 0 {
				continue
			}
			x := Line{Key: "labor/" + p.ID + "/" + t.Day, Tab: "labor", Day: t.Day, Who: p.Name, Person: p.ID, Min: t.Min, Over: split[t.Day].over, Needs: form(t)}
			x.What = cmp.Or(RoleWords[p.Role], p.Role)
			reg := x.Min - x.Over
			switch p.Pay {
			case "volunteer":
				x.Rate = VolunteerRates[p.Role]
				if x.Rate == 0 {
					x.Needs = append(x.Needs, "The state has no rate for a volunteer who is "+cmp.Or(RoleWords[p.Role], "without a role"))
				}
				x.Cents = share(reg, x.Rate, 60) + share(x.Over*3, x.Rate, 120)
			case "clinician":
				x.Rate, x.Over = ClinicianRates[p.Role], 0
				if x.Rate == 0 {
					x.Needs = append(x.Needs, "The flat rates are only for physicians, nurse practitioners and physician assistants")
				}
				x.Cents = share(x.Min, x.Rate, 60)
			case "salary":
				x.Rate = (p.SalaryCents + 1040) / 2080
				a, c := share(reg, p.SalaryCents, yearMinutes), int64(0)
				if b.Settings.ExemptOver {
					c = share(x.Over, p.SalaryCents, yearMinutes)
				} else if x.Over > 0 {
					x.Notes = append(x.Notes, "The agency pays a salary nothing more for the hours beyond "+fmt.Sprint(b.Settings.OverAfter))
				}
				x.Fringe = share(1, a*p.Fringe, 10000) + share(1, c*p.FringeOver, 10000)
				x.Cents = a + c + x.Fringe
			default:
				x.Rate = p.HourlyCents
				a, c := share(reg, x.Rate, 60), share(x.Over*3, x.Rate, 120)
				x.Fringe = share(1, a*p.Fringe, 10000) + share(1, c*p.FringeOver, 10000)
				x.Cents = a + c + x.Fringe
			}
			if p.Pay == "hourly" || p.Pay == "salary" || p.Pay == "" {
				if x.Rate == 0 {
					x.Needs = append(x.Needs, "The rate of pay is missing")
				}
				if f := b.stub(p.ID, t.Day); f != "" {
					x.Files = append(x.Files, f)
				} else {
					x.Needs = append(x.Needs, "No pay stub covers this day")
				}
			}
			if t.Outside > 0 {
				x.Notes = append(x.Notes, clock(t.Outside)+" outside of the mission are not counted")
			}
			out = append(out, x)

			if !t.Given && !eaten[p.ID+"/"+t.Day] {
				y := Line{Key: "meals/" + p.ID + "/" + t.Day, Tab: "meals", Day: t.Day, Who: p.Name, Person: p.ID, What: "Meals, flat rate", Cents: m.MealCents, Needs: form(t)}
				if y.Cents == 0 {
					var ok bool
					if y.Cents, ok = on(mealRates, t.Day, perDiemEnds); !ok {
						y.Needs = append(y.Needs, "This program does not know the state's rate for meals on that day yet. Enter it on the mission")
					}
				}
				out = append(out, y)
			}
			for _, q := range t.pieces {
				if q.unit == "" {
					continue
				}
				if used[q.unit] == nil {
					used[q.unit] = map[string][]use{}
				}
				l := used[q.unit][t.Day]
				if n := len(l); n > 0 && l[n-1].p == p {
					l[n-1].parts = append(l[n-1].parts, q)
				} else {
					l = append(l, use{p, t, []piece{q}})
				}
				used[q.unit][t.Day] = l
			}
		}
	}

	for _, u := range m.Units {
		if u.Kind == "rental" {
			continue
		}
		for d, l := range used[u.ID] {
			x := Line{Key: "equipment/" + u.ID + "/" + d, Tab: "equipment", Day: d, What: strings.TrimSpace(fmt.Sprintf("%s, %s", u.ID, UnitWords[u.Kind]))}
			var parts []piece
			checked, fault := false, ""
			for _, q := range l {
				parts = append(parts, q.parts...)
				x.Who = strings.TrimPrefix(x.Who+", "+q.p.Name, ", ")
				for _, n := range form(q.t) {
					x.Needs = append(x.Needs, q.p.Name+": "+low(n))
				}
			}
			for _, days := range seen { // anybody of the crew may have looked it over
				if t := days[d]; t != nil {
					for _, c := range t.Checks {
						if c.Unit == u.ID {
							checked = true
							if !c.OK {
								fault = cmp.Or(c.Note, "a fault")
							}
						}
					}
				}
			}
			x.Min, x.Rate = joined(parts), UnitRates[u.Kind]
			if u.Kind == "other" {
				x.Rate = u.RateCents
				x.What += " " + u.Code
				if u.Code == "" || u.RateCents == 0 {
					x.Needs = append(x.Needs, "The FEMA code and its rate are missing")
				}
			}
			x.Cents = share(x.Min, x.Rate, 60)
			if u.Make == "" || u.Model == "" {
				x.Needs = append(x.Needs, "Make and model are missing")
			}
			if !checked {
				x.Needs = append(x.Needs, "Nobody wrote down the daily look at the vehicle")
			}
			if fault != "" {
				x.Notes = append(x.Notes, "The daily look found: "+fault)
			}
			if u.Granted {
				x.Cents = 0
				x.Notes = append(x.Notes, "Bought with state or federal money, so its hours are not paid")
			}
			out = append(out, x)
		}
	}
	for i := range b.Receipts {
		out = append(out, b.receipt(&b.Receipts[i], names, seen))
	}
	for _, v := range b.Drives {
		x := Line{Key: "drives/" + v.ID, Tab: "drives", Day: v.Day, Who: names[v.Person], Person: v.Person, What: fmt.Sprintf("%s to %s, %d.%d miles", v.From, v.To, v.Miles/10, v.Miles%10)}
		rate, ok := on(mileRates, v.Day, milesEnds)
		if !ok {
			x.Needs = append(x.Needs, "This program does not know the state's mileage rate for that day yet")
		}
		x.Rate = rate // tenths of a cent a mile
		x.Cents = (v.Miles*rate + 50) / 100
		if v.From == "" || v.To == "" || v.Map == "" {
			x.Needs = append(x.Needs, "The map with both addresses is missing")
		}
		if t := seen[v.Person][v.Day]; t == nil || t.Min == 0 {
			x.Needs = append(x.Needs, "Nobody has hours for that person on that day")
		} else {
			x.Needs = append(x.Needs, form(t)...)
		}
		out = append(out, x)
	}
	for _, f := range b.Backfill {
		x := Line{Key: "backfill/" + f.ID, Tab: "backfill", Day: f.Day, Who: f.Name, Person: f.For, What: "For " + cmp.Or(names[f.For], "nobody on this mission"), Min: f.Minutes, Over: f.Over, Rate: f.HourlyCents}
		a := share(f.Over, f.HourlyCents, 120)
		if b.Settings.Backfill == "whole" {
			a = share(f.Over*3, f.HourlyCents, 120)
		}
		x.Fringe = share(1, a*f.Fringe, 10000)
		x.Cents = a + x.Fringe
		if names[f.For] == "" {
			x.Needs = append(x.Needs, "Say whose shift it was")
		}
		if f.Over == 0 {
			x.Notes = append(x.Notes, "Without overtime the state pays nothing for it")
		}
		if f.HourlyCents == 0 {
			x.Needs = append(x.Needs, "The rate of pay is missing")
		}
		if !f.Sheet {
			x.Needs = append(x.Needs, "The supervisor has not signed the timesheet")
		}
		if f.File == "" {
			x.Needs = append(x.Needs, "The pay stub is missing")
		} else {
			x.Files = append(x.Files, f.File)
		}
		out = append(out, x)
	}
	slices.SortStableFunc(out, func(a, b Line) int {
		return cmp.Or(cmp.Compare(slices.Index(Tabs, a.Tab), slices.Index(Tabs, b.Tab)), cmp.Compare(a.Day, b.Day), cmp.Compare(a.Who, b.Who), cmp.Compare(a.Key, b.Key))
	})
	return out
}

// receipt checks one receipt for what the guide asks of its kind.
func (b *Book) receipt(r *Receipt, names map[string]string, seen map[string]map[string]*Today) Line {
	m := &b.Mission
	x := Line{Key: "receipt/" + r.ID, Tab: r.Kind, Day: r.Day, What: strings.TrimSpace(r.Vendor + ", " + r.Items), Cents: r.Cents - r.LessCents}
	x.What = strings.Trim(x.What, ", ")
	need := func(bad bool, s string) {
		if bad {
			x.Needs = append(x.Needs, s)
		}
	}
	for _, p := range r.People {
		x.Who = strings.TrimPrefix(x.Who+", "+cmp.Or(names[p], p), ", ")
	}
	need(KindWords[r.Kind] == "", "Say what it is for")
	need(r.File == "", "The receipt itself is missing")
	if r.File != "" {
		x.Files = append(x.Files, r.File)
	}
	need(!isDay(r.Day), "The date is missing")
	need(r.Vendor == "" || r.Place == "", "The vendor and the place are missing")
	need(r.Cents <= 0 || r.LessCents < 0 || r.LessCents > r.Cents, "The amount is missing or not right")
	need(!r.Paid, "It does not show that it was paid in full")
	if r.Kind != "parking" && r.Kind != "toll" && r.Kind != "taxi" {
		need(!r.Itemized, "It does not list what each thing cost")
	}
	if from := day(m.From); isDay(r.Day) && from != "" && r.Day < from {
		need(r.Why == "", "It is from before the mission. Say why it belongs to it")
	}
	text := " " + strings.ToLower(r.Items) + " "
	for _, k := range slices.Sorted(maps.Keys(notPaid)) {
		for _, w := range notPaid[k] {
			if strings.Contains(text, w) && r.LessCents == 0 {
				need(true, k+" is never paid. Enter what has to come off")
				break
			}
		}
	}
	start, end := day(m.From), ""
	for _, p := range m.People {
		end = later(end, day(p.Until))
		start = earlier(start, day(p.From))
	}
	long := 0
	if start != "" && end != "" {
		long = days(start, end) + 1
	}
	switch r.Kind {
	case "lodging":
		nights := days(r.Day, r.Until)
		need(nights < 1 || nights > 60, "The day they left is missing or not right")
		need(len(r.People) == 0 || r.Room == "", "Say who slept there and in which room")
		limit := m.LodgingCents
		if limit == 0 {
			limit, _ = on(lodgingRates, r.Day, perDiemEnds)
		}
		switch {
		case r.NightCents <= 0:
			need(true, "The rate for a night without tax is missing")
		case r.NightCents > limit*int64(max(1, group(r))):
			need(r.Why == "", fmt.Sprintf("A night costs more than %s. Say why", Dollars(limit)))
		}
		need(r.Group && !m.RoomBlock, "Rooms for a group have to be allowed in the assignment before")
		for _, p := range r.People {
			for n := 0; n < min(nights, 60); n++ {
				d := plus(r.Day, n)
				t := seen[p][d]
				switch {
				case t == nil || t.Min == 0:
					need(true, fmt.Sprintf("%s has no hours on %s", cmp.Or(names[p], p), Short(d)))
				case len(form(t)) > 0:
					need(true, fmt.Sprintf("%s, %s: %s", cmp.Or(names[p], p), Short(d), low(form(t)[0])))
				case t.Night == nil || t.Night.Room == "":
					need(true, fmt.Sprintf("The log of %s for %s does not name the room", cmp.Or(names[p], p), Short(d)))
				case !strings.EqualFold(strings.TrimSpace(t.Night.Room), strings.TrimSpace(r.Room)) && !r.Group:
					need(true, fmt.Sprintf("The log of %s for %s names room %s", cmp.Or(names[p], p), Short(d), t.Night.Room))
				}
			}
		}
	case "airfare":
		need(!r.Economy && r.Why == "", "Only economy class is paid. Anything more needs a reason in the log")
		need(len(r.People) == 0, "Say who flew")
	case "fuel":
		u := m.unit(r.Unit)
		need(u == nil || u.Kind != "rental", "Fuel is paid only for a rental. The rate for our own vehicles already holds it")
	case "laundry":
		need(!r.Uniform && end != "" && long <= laundryAfter, "Laundry is paid after more than 5 days, and before that only for uniforms")
	case "service":
		need(end != "" && long <= splitAfter, "Service is paid only when it was needed on a deployment of more than 21 days")
	case "rental", "contract":
		need(r.Agreement == "", "The agreement is missing")
		if r.Agreement != "" {
			x.Files = append(x.Files, r.Agreement)
		}
		need(r.Kind == "rental" && !isDay(r.Until), "The last day of the rental is missing")
	case "group_meal":
		need(len(r.People) == 0, "The list of who ate is missing")
	case "repair":
		need(!r.Response, "Only damage that the mission itself caused is paid")
		need(r.Why == "", "Tell what happened")
		need(m.unit(r.Unit) == nil, "Say which vehicle it was")
		switch r.Insurer {
		case "told", "not_told":
			need(r.Deduct <= 0, "The deductible is missing. The state pays no more than that")
			if r.Deduct > 0 && x.Cents > r.Deduct {
				x.Cents = r.Deduct
				x.Notes = append(x.Notes, "The state pays up to the deductible")
			}
			if r.Insurer == "not_told" {
				x.Notes = append(x.Notes, "The guide asks to tell the insurer first. Without that the state may pay, and does not have to")
			}
		case "none":
		default:
			need(true, "Say whether the insurer was told, or that nothing insures it")
		}
	}
	return x
}

// group is for how many people one place to sleep counts: a house may cost as much as rooms for
// all of them.
func group(r *Receipt) int {
	if r.Room == "house" {
		return len(r.People)
	}
	return 1
}

func (m *Mission) unit(id string) *Unit {
	for i := range m.Units {
		if m.Units[i].ID == id && id != "" {
			return &m.Units[i]
		}
	}
	return nil
}

func low(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func clock(min int) string { return fmt.Sprintf("%d h %02d min", min/60, min%60) }

// Dollars writes cents.
func Dollars(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	s := fmt.Sprint(c / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, s, c%100)
}

// Short writes a day for people.
func Short(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return d
	}
	return t.Format("January 2")
}
