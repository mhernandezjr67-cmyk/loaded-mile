package world

import "fmt"

// Rider is a patient whose rides are booked ahead, and the insurance written on
// the booking. Since then something may have changed.
type Rider struct {
	Agency  *Agency
	Patient *Patient
	Name    string // as it is written on the booking
	Booked  *Cover // nil: booked without insurance
	Kind    string // what is true: fine, changed, ended, found, new_number, pays_first, died
	Ask     bool   // no payer can be asked about it without the patient's help
	Over65  bool   // old enough for Medicare, which is not on the booking: worth a question
	Now     []Held // what is in force on the days of the rides
	Days    []string
}

// Riders books rides for some patients on the ten days after today, and opens
// the member files of payers that know what changed since.
func (w *World) Riders(today string, n int) (*Desk, []*Rider) {
	d := &Desk{w: w, byNumber: map[string][]*policy{}, byName: map[string][]*policy{}, of: map[*Patient][]*policy{}, died: map[*Patient]string{}, Log: map[string]int{}}
	add := func(p *Payer, member, from, to string, x *Patient) {
		y := &policy{p: p, member: member, holder: person{x.Last, x.First, x.Birth, x.Sex}, patient: x, from: from, to: to}
		d.of[x] = append(d.of[x], y)
		number, name := p.PayerID+"|"+bare(member), p.PayerID+"|"+bare(x.Last)+"|"+bare(x.First)+"|"+x.Birth
		d.byNumber[number], d.byName[name] = append(d.byNumber[number], y), append(d.byName[name], y)
	}
	seen, list := map[*Patient]bool{}, []*Rider{}
	for i := 0; i < len(w.Trips) && len(list) < n; i += max(1, len(w.Trips)/(n*3)) {
		t := w.Trips[i]
		old := t.Patient
		if seen[old] || old.Guardian != "" || old.Late != nil || t.DiedAfterLoading || t.DiedBeforeLoading {
			continue
		}
		seen[old] = true
		p, r := *old, Roll(w.Seed, "rider", old.PatientID)
		x := &Rider{Agency: t.Agency, Patient: &p, Kind: "fine", Name: p.First + " " + p.Last}
		if r.Chance(1500) {
			x.Name = p.Last + ", " + p.First
		}
		at := r.Between(1, 4)
		for k := range 3 {
			x.Days = append(x.Days, AddDays(today, at+2*k))
		}
		long, turned := fmt.Sprintf("%d-01-01", w.Year-2), AddDays(today, -r.Between(1, 60))
		plan := func(not *Payer) *Payer {
			for {
				if q := w.payer[[]string{"LONEPRAIRIE", "GULFMERIDIAN", "CAPROCK"}[r.N(3)]]; q != not {
					return q
				}
			}
		}
		senior := p.Basis != ""
		first := (*Cover)(nil)
		if len(p.Covers) > 0 {
			first = &p.Covers[0]
		}
		x.Booked, x.Over65 = first, DaysBetween(p.Birth, today) >= 65*365 && (first == nil || first.Payer.Kind != "medicare" && first.Payer.Kind != "medicare_advantage")
		switch k := r.N(100); {
		case first == nil || k < 45: // as it was
		case k < 60: // another plan since the turn
			q := plan(first.Payer)
			x.Kind, x.Booked = "changed", &Cover{Payer: q, Member: fmt.Sprintf("7Q%07d", r.N(10_000_000))}
			add(q, x.Booked.Member, long, turned, &p)
		case k < 69: // the old plan ended and nothing came after it
			if senior || p.Medicaid || first.Payer.Kind != "commercial" {
				break
			}
			x.Kind = "ended"
			add(first.Payer, first.Member, long, turned, &p)
			p.Covers = nil
		case k < 77:
			x.Kind, x.Booked = "found", nil
		case k < 86:
			b := *first
			b.Member = "0" + b.Member[1:]
			if b.Member == first.Member {
				b.Member = "9" + b.Member[1:]
			}
			x.Kind, x.Booked = "new_number", &b
		case k < 91:
			x.Kind = "died"
			d.died[&p] = AddDays(today, -r.Between(1, 20))
		case k < 96 && first.Payer.Kind == "medicare" && len(p.Covers) == 1: // back at work, with a plan from there
			c := Cover{Payer: plan(nil), Member: fmt.Sprintf("8W%07d", r.N(10_000_000)), Job: true}
			x.Kind, p.Covers = "pays_first", append([]Cover{*first}, c)
		}
		if senior {
			add(w.payer["MEDICARE"], w.MedicareNumber(old), long, "", &p)
			if !old.hasKind("medicare") {
				x.Now = append(x.Now, Held{w.payer["MEDICARE"], w.MedicareNumber(old), true})
			}
		}
		for _, c := range p.Covers {
			if x.Now = append(x.Now, Held{c.Payer, c.Member, true}); c.Payer.Kind != "medicare" {
				add(c.Payer, c.Member, long, "", &p)
			}
			if c.Payer.Kind == "medicaid_plan" {
				add(w.payer["TXMEDICAID"], c.Member, long, "", &p)
			}
		}
		// Medicare never searches by name, and a private plan is found only by
		// its card. Then the part has to send a person to ask.
		lead := first != nil && (first.Payer.Kind == "medicare" || first.Payer.Kind == "commercial" || first.Payer.Kind == "medicare_advantage")
		x.Ask = lead && (x.Kind == "found" || x.Kind == "changed" || x.Kind == "new_number" && first.Payer.Kind == "medicare")
		list = append(list, x)
	}
	return d, list
}

func (p *Patient) hasKind(kind string) bool {
	for _, c := range p.Covers {
		if c.Payer.Kind == kind {
			return true
		}
	}
	return false
}
