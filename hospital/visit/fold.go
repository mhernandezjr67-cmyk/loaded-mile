package visit

import (
	"cmp"
	"slices"
	"time"

	"loadedmile/hospital/hl7"
)

// Spell is a time during which the hospital counted the patient the same way.
type Spell struct {
	Kind string `json:"kind"` // emergency, observation, inpatient, outpatient or expected
	From string `json:"from"`
	To   string `json:"to"` // empty while it goes on
}

// Visit is what a hospital says about one visit, after everything it sent.
type Visit struct {
	HospitalID string      `json:"hospital_id"`
	Number     string      `json:"visit_number"`
	MRN        string      `json:"patient_number"`
	Person     Person      `json:"patient"`
	Status     string      `json:"status"` // expected, here, left or cancelled
	Admit      string      `json:"arrived_at"`
	Discharge  string      `json:"left_at"`
	LeftTo     string      `json:"left_to"`
	Spells     []Spell     `json:"stays"`
	Cards      []Card      `json:"insurance"`
	CardsAsked bool        `json:"insurance_known"` // the hospital has filled in the page for insurance, if only with "self pay"
	Guarantor  *Guarantor  `json:"guarantor"`
	Accident   *Accident   `json:"accident"`
	Diagnoses  []Diagnosis `json:"diagnoses"`
	First      time.Time   `json:"first_message"`
	Last       time.Time   `json:"last_message"`
	Messages   int         `json:"messages"`
	Nameless   bool        `json:"-"` // the hospital did not know who it was at first
	Keys       []string    `json:"-"` // every number it ever had, before merges too
}

func kind(class string, obs bool) string {
	switch {
	case obs:
		return "observation"
	case class == "I":
		return "inpatient"
	case class == "E":
		return "emergency"
	case class == "P":
		return "expected"
	case class == "O" || class == "R" || class == "C":
		return "outpatient"
	}
	return ""
}

func set(to *string, v string) {
	switch v {
	case "":
	case hl7.Null:
		*to = ""
	default:
		*to = v
	}
}

func (p *Person) take(q Person) {
	// A name that says "we do not know" never replaces a name.
	if q.Last != "" && (!q.Unnamed() || p.Unnamed()) {
		p.Last, p.First, p.Middle, p.Suffix = q.Last, blank(q.First), blank(q.Middle), blank(q.Suffix)
	}
	set(&p.DOB, q.DOB)
	set(&p.Sex, q.Sex)
	set(&p.Phone, q.Phone)
	set(&p.Died, q.Died)
	if q.Address != nil {
		if q.Address.Street == "" {
			p.Address = nil
		} else {
			p.Address = q.Address
		}
	}
	p.Private = p.Private || q.Private
}

// Order sorts messages as the hospital made them. Lines get mixed up on the way, and a
// message is sent again when an answer is lost.
//
// The hospital's own count is better than its clocks, but it starts again at some point, so
// it only speaks for messages less than a minute apart. Such a rule can go in a circle (A
// before B, B before C, C before A). So the times make one fixed list first, and then each
// message moves up past the ones the count puts behind it.
func Order(es []*Event) []*Event {
	es = slices.Clone(es)
	slices.SortStableFunc(es, func(a, b *Event) int {
		return cmp.Or(a.Sent.Compare(b.Sent), cmp.Compare(len(a.Control), len(b.Control)), cmp.Compare(a.Control, b.Control), cmp.Compare(a.Type, b.Type))
	})
	es = slices.CompactFunc(es, func(a, b *Event) bool {
		return a.Control != "" && a.Control == b.Control && a.Sent.Equal(b.Sent) && a.Type == b.Type
	})
	for i := range es {
		for j := i; j > 0; j-- {
			a, b := es[j-1], es[j]
			if a.Seq <= 0 || b.Seq <= 0 || a.Seq <= b.Seq || a.Sent.Sub(b.Sent).Abs() >= time.Minute {
				break
			}
			es[j-1], es[j] = b, a
		}
	}
	return es
}

// All gives every visit the messages speak of. It does not matter in which order they came.
func All(hospital string, zone *time.Location, es []*Event) []*Visit {
	es = Order(es)
	// Merges first: a number that was taken away means the one that took its place, in
	// old messages too.
	mrn, vis := map[string]string{}, map[string]string{}
	for _, e := range es {
		switch e.Type {
		case "A18", "A34", "A36", "A40":
			join(mrn, e.OldMRN, e.MRN)
			if e.Type == "A36" {
				join(vis, e.OldVisit, e.Visit)
			}
		case "A35", "A41", "A42":
			join(vis, e.OldVisit, e.Visit)
		}
	}
	visits := map[string]*Visit{}
	people := map[string]*Person{}
	var order []string
	for _, e := range es {
		m, n := root(mrn, e.MRN), root(vis, e.Visit)
		p := people[m]
		if m == "" {
			p = &Person{}
		} else if p == nil {
			p = &Person{}
			people[m] = p
		}
		p.take(e.Person)
		if e.Type == "A28" || e.Type == "A31" || e.Type == "A40" || e.Type == "A18" || e.Type == "A34" {
			continue // about the person, not about a visit
		}
		raw := e.Visit
		if n == "" {
			// Some hospitals do not number visits. The patient and the day do as well.
			d := e.Admit
			if d == "" {
				d = e.Happened.In(zone).Format(time.RFC3339)
			}
			n = m + "/" + d[:min(10, len(d))]
			raw = e.MRN + "/" + d[:min(10, len(d))]
			for _, k := range order { // a later message without the day belongs to the open visit
				if v := visits[k]; e.Admit == "" && v.MRN == m && v.Status != "cancelled" && (v.Discharge == "" || v.Discharge[:10] >= e.Happened.In(zone).Format(Day)) {
					n = k
				}
			}
		}
		v := visits[n]
		if v == nil {
			v = &Visit{HospitalID: hospital, Number: n, First: e.Sent, Status: "expected", Spells: []Spell{}, Cards: []Card{}, Diagnoses: []Diagnosis{}}
			visits[n] = v
			order = append(order, n)
		}
		if m != "" {
			v.MRN = m
		} else {
			v.Person.take(e.Person)
		}
		for _, k := range []string{raw, n} {
			if !slices.Contains(v.Keys, k) {
				v.Keys = append(v.Keys, k)
			}
		}
		v.take(e, zone)
	}
	out := []*Visit{}
	for _, n := range order {
		v := visits[n]
		if p := people[v.MRN]; p != nil {
			v.Person = *p
		}
		if v.Person.Died == "" && (v.LeftTo == "died") {
			v.Person.Died = cmp.Or(v.Discharge, "yes")
		}
		out = append(out, v)
	}
	return out
}

// One gives the visit with a number, or nil.
func One(hospital string, zone *time.Location, number string, es []*Event) *Visit {
	for _, v := range All(hospital, zone, es) {
		if v.Number == number {
			return v
		}
	}
	return nil
}

func join(m map[string]string, old, new string) {
	if old == "" || new == "" {
		return
	}
	if a, b := root(m, old), root(m, new); a != b {
		m[a] = b
	}
}

func root(m map[string]string, s string) string {
	for range 100 {
		n, ok := m[s]
		if !ok {
			break
		}
		s = n
	}
	return s
}

func (v *Visit) take(e *Event, zone *time.Location) {
	v.Last = e.Sent
	v.Messages++
	v.Nameless = v.Nameless || e.Person.Unnamed()
	at := e.Happened.In(zone).Format(time.RFC3339)
	k := kind(e.Class, e.Obs)
	switch e.Type {
	case "A05", "A14", "A16":
		if e.Type != "A16" {
			k = "expected"
		}
	case "A11", "A23", "A27", "A38":
		// The admission was a mistake. Whatever went on before it goes on.
		if n := len(v.Spells); e.Type == "A11" && n > 1 {
			v.Spells = v.Spells[:n-1]
			v.Spells[n-2].To = ""
			k = ""
		} else {
			v.Status, v.Spells, v.Discharge = "cancelled", []Spell{}, ""
			return
		}
	case "A13":
		v.Discharge, v.LeftTo = "", ""
		if n := len(v.Spells); n > 0 {
			v.Spells[n-1].To = ""
		}
		v.Status = "here"
	}
	if e.Admit != "" {
		set(&v.Admit, e.Admit)
	}
	if k != "" && e.Type != "A13" {
		n := len(v.Spells)
		if n > 0 && v.Status == "left" && k != "expected" {
			v.Spells[n-1].Kind = k // put right after the patient had gone
		} else if n == 0 || v.Spells[n-1].Kind != k {
			from := at
			if n == 0 && v.Admit != "" {
				from = v.Admit
			}
			if n > 0 && v.Spells[n-1].Kind == "expected" {
				v.Spells, n = v.Spells[:0], 0
				from = at
			}
			if n > 0 {
				v.Spells[n-1].To = from
			}
			v.Spells = append(v.Spells, Spell{Kind: k, From: from})
		}
		if k != "expected" && v.Status != "left" {
			v.Status = "here"
		}
	}
	if v.Admit == "" && v.Status == "here" && (e.Type == "A01" || e.Type == "A04") {
		v.Admit = at
	}
	if e.Type == "A03" || e.Discharge != "" && e.Discharge != hl7.Null && e.Type != "A13" && e.Type != "A16" {
		if e.Type == "A03" && e.Discharge == "" && v.Discharge == "" {
			v.Discharge = at
		}
		set(&v.Discharge, e.Discharge)
		v.Status = "left"
		if n := len(v.Spells); n > 0 {
			v.Spells[n-1].To = v.Discharge
		}
	}
	if e.Left != "" && v.Status == "left" {
		v.LeftTo = leftTo(e.Left)
	}
	if e.HasCards && e.Type != "A03" || len(e.Cards) > 0 {
		v.Cards, v.CardsAsked = append([]Card{}, e.Cards...), true
	}
	if e.Guarantor != nil {
		v.Guarantor = e.Guarantor
	}
	if e.Accident != nil {
		v.Accident = e.Accident
	}
	for _, d := range e.Diagnoses {
		if i := slices.IndexFunc(v.Diagnoses, func(x Diagnosis) bool { return x.Code == d.Code }); i >= 0 {
			v.Diagnoses[i] = d
		} else {
			v.Diagnoses = append(v.Diagnoses, d)
		}
	}
}

// leftTo reads the code of how a stay ended. Hospitals use the codes of their Medicare bill.
func leftTo(code string) string {
	switch code {
	case "01", "1", "81", "HOM", "HOME":
		return "home"
	case "02", "2", "82", "05", "5", "85", "43", "88", "65", "93", "66", "94":
		return "another hospital"
	case "03", "3", "83", "61", "89", "64", "92":
		return "nursing home"
	case "04", "4", "84":
		return "care home"
	case "06", "6", "86":
		return "home with home health"
	case "07", "7":
		return "left against advice"
	case "20", "40", "41", "42", "EXP", "EXPIRED":
		return "died"
	case "21", "87":
		return "law enforcement"
	case "50":
		return "hospice at home"
	case "51":
		return "hospice in a facility"
	case "62", "90":
		return "rehabilitation"
	case "63", "91":
		return "long-term care hospital"
	}
	return ""
}
