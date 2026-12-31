package world

import (
	"fmt"
	"slices"
)

// NewYear is the first January 1 inside the world's days, or empty.
func (w *World) NewYear() string {
	if day := fmt.Sprintf("%d-01-01", w.Year+1); day <= w.Last {
		return day
	}
	return ""
}

// turn is what the open season did to patients: from New Year's Day on some
// have another plan. Each of those gets a second record, the same person with
// other insurance, so that every trip keeps the insurance of its day.
func (w *World) turn(out []*Trip) {
	day, now := w.NewYear(), map[*Patient]*Patient{}
	if day == "" {
		return
	}
	for _, t := range out {
		p := t.Patient
		if t.Date < day || len(p.Covers) == 0 || p.Guardian != "" {
			continue
		}
		q := now[p]
		if q == nil {
			q = w.turned(p, day)
			now[p] = q
		}
		t.Patient = q
	}
}

// turned gives the person's record for the new year, which is the old one when
// nothing changed.
func (w *World) turned(p *Patient, day string) *Patient {
	d := Roll(w.Seed, "new year", p.PatientID)
	first, q := p.Covers[0], *p
	other := func(from []string) *Payer {
		for {
			if x := w.payer[pick(d, from)]; x != first.Payer {
				return x
			}
		}
	}
	advantage := []string{"MESQUITE-MA", "PECANGROVE-MA"}
	switch k := first.Payer.Kind; {
	case k == "commercial" && d.Chance(1800): // the employer took another plan
		first = Cover{Payer: other([]string{"LONEPRAIRIE", "GULFMERIDIAN", "CAPROCK"}), Member: "0" + string(rune('A'+d.N(26))) + d.digits(8), Group: "G" + d.digits(5), Job: first.Job}
	case k == "medicare_advantage" && d.Chance(1200):
		first = Cover{Payer: other(advantage), Member: "0M" + d.digits(9)}
	case k == "medicare_advantage" && d.Chance(400): // back to Medicare itself
		first = Cover{Payer: w.payer["MEDICARE"], Member: w.MedicareNumber(p)}
	case k == "medicare" && d.Chance(500): // from Medicare to a plan
		first = Cover{Payer: w.payer[pick(d, advantage)], Member: "0M" + d.digits(9)}
		q.Covers = slices.DeleteFunc(slices.Clone(q.Covers), func(c Cover) bool { return c.Payer.Kind == "medicare_supplement" })
	default:
		return p
	}
	q.Covers = append([]Cover{first}, q.Covers[1:]...)
	if p.dialysis != nil { // the new plan does not know the old one's approvals
		k := *p.dialysis
		k.auths = nil
		for from := AddDays(day, d.Between(0, 9)); from <= w.Last; from = AddDays(from, 60) {
			k.auths = append(k.auths, [3]string{"PA" + d.digits(9), from, AddDays(from, 59)})
		}
		q.dialysis = &k
	}
	q.number = w.MedicareNumber(p)
	q.since, p.until = day, AddDays(day, -1)
	return &q
}
