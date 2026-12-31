package main

import (
	"fmt"
	"sort"
	"strings"

	"loadedmile/world"
)

// Money is the headline: what the year was worth and what came in.
type Money struct {
	Trips          int   `json:"trips"`
	PayableTrips   int   `json:"payable_trips"`
	Due            int64 `json:"payers_should_have_paid_cents"`
	Got            int64 `json:"payers_paid_cents"` // counting nothing above what was due
	Short          int64 `json:"still_missing_cents"`
	Improper       int64 `json:"paid_that_was_not_owed_cents"`
	PatientDue     int64 `json:"patients_would_have_paid_cents"`
	PatientGot     int64 `json:"patients_paid_cents"`
	CollectedBps   int64 `json:"collected_in_hundredths_of_a_percent"`
	MissedTrips    int   `json:"trips_with_money_missing"`
	Days           int64 `json:"average_days_from_trip_to_first_claim"`
	daysSum, daysN int64
}

func (m *Money) add(x Money) {
	m.Trips, m.PayableTrips, m.MissedTrips = m.Trips+x.Trips, m.PayableTrips+x.PayableTrips, m.MissedTrips+x.MissedTrips
	m.Due, m.Got, m.Short, m.Improper = m.Due+x.Due, m.Got+x.Got, m.Short+x.Short, m.Improper+x.Improper
	m.PatientDue, m.PatientGot = m.PatientDue+x.PatientDue, m.PatientGot+x.PatientGot
	m.daysSum, m.daysN = m.daysSum+x.daysSum, m.daysN+x.daysN
}

func (m *Money) finish() {
	if all := m.Due + m.PatientDue; all > 0 {
		m.CollectedBps = (m.Got + m.PatientGot) * 10000 / all
	}
	if m.daysN > 0 {
		m.Days = m.daysSum / m.daysN
	}
}

// Gap is money that never came, for one reason.
type Gap struct {
	Why     string `json:"why"`
	Trips   int    `json:"trips"`
	Cents   int64  `json:"cents"`
	Example string `json:"example_trip_id"`
}

type Mistake struct {
	What  string   `json:"what"`
	Count int      `json:"count"`
	Trips []string `json:"example_trip_ids"`
}

type Count struct {
	What    string `json:"what"`
	Count   int    `json:"count"`
	Example string `json:"example,omitempty"`
}

// People is how often the software needed one.
type People struct {
	Touches      int     `json:"times_a_person_was_needed"`
	Trips        int     `json:"trips_that_needed_a_person"`
	Fair         int     `json:"of_those_trips_no_software_could_avoid"`
	Avoidable    int     `json:"of_those_trips_better_software_could_avoid"`
	AvoidTouches int     `json:"avoidable_times"`
	Per100       float64 `json:"times_per_100_trips"`
	HandTrips    int     `json:"trips_a_person_had_to_file_by_hand"`
	HandCents    int64   `json:"money_that_came_only_because_of_that_cents"`
	ByReason     []Count `json:"by_reason"`
	HandFiled    []Count `json:"claims_the_software_could_not_send"`
}

type Deadlines struct {
	Missed   int      `json:"payable_claims_that_missed_the_filing_deadline"`
	Tight    int      `json:"of_those_ready_less_than_14_days_before_it"` // the crew or the doctor was slow
	Cents    int64    `json:"cents"`
	CrewLate int      `json:"not_counted_because_the_crew_finished_the_chart_too_late"`
	Each     []string `json:"each"`
}

type Books struct {
	Agree   int    `json:"claims_where_the_books_match_the_payers"`
	Differ  int    `json:"claims_where_they_do_not"`
	Cents   int64  `json:"difference_cents"`
	Held    int64  `json:"money_held_unposted_cents"`
	Example string `json:"example,omitempty"`
}

type Row struct {
	Name string `json:"name"`
	Money
	Touches int `json:"times_a_person_was_needed"`
}

// MoneyScore is the score of the claims and payments parts together.
type MoneyScore struct {
	LastDay    string         `json:"last_day"`
	Total      Money          `json:"total"`
	Agencies   []Row          `json:"by_agency"`
	Payers     []Row          `json:"by_payer"`
	Missing    []Gap          `json:"why_money_is_missing"`
	Mistakes   []Mistake      `json:"mistakes"`
	Deadlines  Deadlines      `json:"deadlines"`
	People     People         `json:"people"`
	Books      Books          `json:"books"`
	World      map[string]int `json:"what_the_outside_world_did"`
	Review     []Count        `json:"payments_asked_for_a_person_because"`
	Exceptions []Count        `json:"payments_exceptions"`
	Calls      []Count        `json:"what_payers_said_when_called"`
	Statuses   []Count        `json:"what_payers_answered_about_silent_claims"`
	Reader     []Count        `json:"reply_files_the_claims_part_complained_about"`
}

func counts(m map[string]int, ex map[string]string) []Count {
	out := []Count{}
	for _, k := range sortedKeys(m) {
		out = append(out, Count{strings.ReplaceAll(k, "_", " "), m[k], ex[k]})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	return out
}

func score(w *world.World, offices []*office) *MoneyScore {
	s := &MoneyScore{LastDay: offices[0].day, World: map[string]int{}}
	gaps := map[string]*Gap{}
	wrong := map[string][]string{}
	touches, why, review, exceptions, calls, statuses, reader, example := map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}, map[string]string{}
	payers := map[string]*Row{}
	for _, p := range w.Payers {
		payers[p.PayerID] = &Row{Name: p.Name}
	}
	payers[""] = &Row{Name: "Self pay"}
	for _, o := range offices {
		row := Row{Name: o.a.Name}
		for _, f := range o.trips {
			m := o.count(f, func(reason string, cents int64) {
				g := gaps[reason]
				if g == nil {
					g = &Gap{Why: reason, Example: f.t.TripID}
					gaps[reason] = g
				}
				g.Trips++
				g.Cents += cents
			})
			row.add(m)
			payers[f.t.Key.FirstPayer].add(m)
			o.deadline(f, &s.Deadlines)
			n := 0
			for k, c := range o.touched[f.t.TripID] {
				n += c
				if example[k] == "" || f.t.TripID < example[k] {
					example[k] = f.t.TripID
				}
			}
			payers[f.t.Key.FirstPayer].Touches += n
			if o.touched[f.t.TripID]["claim_filed_by_hand"] > 0 {
				s.People.HandTrips++
				s.People.HandCents += m.Got + m.PatientGot
			}
			if n > 0 {
				s.People.Trips++
				if f.t.Key.PersonNeeded || o.w.PayerErred(f.t) || o.touched[f.t.TripID]["mailed_a_paper_claim"] > 0 {
					s.People.Fair++
				} else {
					s.People.Avoidable++
					s.People.AvoidTouches += n
				}
			}
		}
		for k, n := range o.touches {
			touches[k] += n
			row.Touches += n
		}
		for _, x := range []struct{ to, from map[string]int }{{why, o.why}, {exceptions, o.exceptions}, {calls, o.calls}, {statuses, o.statuses}, {reader, o.problems}, {review, o.review}} {
			for k, n := range x.from {
				x.to[k] += n
			}
		}
		for _, k := range sortedKeys(o.example) {
			if example[k] == "" {
				example[k] = o.example[k]
			}
		}
		for k, l := range o.wrong {
			wrong[k] = append(wrong[k], l...)
		}
		for k, n := range o.h.Log {
			s.World[k] += n
		}
		o.books(&s.Books)
		s.Total.add(row.Money)
		row.finish()
		s.Agencies = append(s.Agencies, row)
		s.People.Touches += row.Touches
	}
	s.Total.finish()
	s.People.Per100 = float64(s.People.Touches*1000/max(1, s.Total.Trips)) / 10
	s.People.ByReason, s.People.HandFiled = counts(touches, example), counts(why, example)
	s.Exceptions, s.Calls, s.Reader = counts(exceptions, example), counts(calls, example), counts(reader, example)
	for k := range statuses {
		if x := example["status "+k]; x != "" {
			example[k] = x
		}
	}
	s.Statuses = counts(statuses, example)
	s.Review = counts(review, nil)
	for _, id := range append([]string{""}, payerIDs(w)...) {
		if r := payers[id]; r.Trips > 0 {
			r.finish()
			s.Payers = append(s.Payers, *r)
		}
	}
	for _, k := range sortedKeys(gaps) {
		s.Missing = append(s.Missing, *gaps[k])
	}
	sort.SliceStable(s.Missing, func(i, j int) bool { return s.Missing[i].Cents > s.Missing[j].Cents })
	for _, k := range sortedKeys(wrong) {
		l := wrong[k]
		sort.Strings(l)
		s.Mistakes = append(s.Mistakes, Mistake{strings.ReplaceAll(k, "_", " "), len(l), l[:min(5, len(l))]})
	}
	return s
}

func payerIDs(w *world.World) (out []string) {
	for _, p := range w.Payers {
		out = append(out, p.PayerID)
	}
	return
}

// count weighs one trip against the answer key.
func (o *office) count(f *file, gap func(string, int64)) Money {
	k := f.t.Key
	m := Money{Trips: 1, PatientDue: k.PatientPays}
	if k.Payable {
		m.PayableTrips = 1
	}
	if f.firstSent != "" {
		m.daysSum, m.daysN = int64(world.DaysBetween(f.t.Date, f.firstSent)), 1
	}
	due := map[string]int64{}
	for _, d := range k.Due {
		due[d.PayerID] = d.Cents
		m.Due += d.Cents
	}
	for _, p := range o.w.Payers {
		got := o.h.Got[f.t.TripID+"|"+p.PayerID]
		m.Got += min(got, due[p.PayerID])
		if got > due[p.PayerID] {
			m.Improper += got - due[p.PayerID]
		}
	}
	paid := o.patientMoney[f.t.TripID]
	m.PatientGot = min(paid, k.PatientPays)
	m.Short = m.Due - m.Got + m.PatientDue - m.PatientGot
	if m.Short > 0 {
		m.MissedTrips = 1
	}
	for i, d := range k.Due {
		if miss := d.Cents - o.h.Got[f.t.TripID+"|"+d.PayerID]; miss > 0 {
			gap(o.reason(f, i, d.PayerID), miss)
		}
	}
	if miss := k.PatientPays - m.PatientGot; miss > 0 {
		switch {
		case o.billed[f.t.TripID] == 0 && len(k.Due) > 0 && o.h.Got[f.t.TripID+"|"+k.Due[0].PayerID] < k.Due[0].Cents:
			gap("The patient was never billed, because the payer's answer was still open or wrong", miss)
		case o.billed[f.t.TripID] == 0:
			gap("The patient was never billed", miss)
		default:
			gap("The patient was billed and had not paid by the last day, or was billed too little", miss)
		}
	}
	return m
}

func (o *office) reason(f *file, i int, payer string) string {
	if i > 0 && o.h.Got[f.t.TripID+"|"+f.t.Key.Due[0].PayerID] < f.t.Key.Due[0].Cents {
		return "A second payer was not paid out, because the first one never settled"
	}
	state, denial := o.h.Standing(f.t, payer)
	switch state {
	case "never":
		switch {
		case i > 0:
			return "The second payer never got a claim"
		case f.state == "waiting":
			return "Never sent: still held when the year closed (" + firstRule(f.why) + ")"
		case f.state == "closed":
			return "Never sent: closed (" + firstRule(f.why) + ")"
		case f.state == "new":
			return "Never sent: the chart was not finished"
		}
		return "Sent, and never reached the payer"
	case "lost":
		return "The payer lost the claim and nobody noticed"
	case "waiting":
		return "The payer had not answered yet on the last day"
	case "denied":
		if strings.HasSuffix(denial, "true") || denial == "27" {
			return "Denied for a fault in the claim (reason " + strings.TrimSuffix(denial, " true") + ")"
		}
		return "Denied by mistake and not won back (reason " + denial + ")"
	case "due":
		return "Decided, but the payment had not gone out by the last day"
	}
	return "Paid too little and not won back"
}

func firstRule(s string) string {
	r, _, _ := strings.Cut(s, ":")
	return strings.ReplaceAll(r, "_", " ")
}

func (o *office) deadline(f *file, d *Deadlines) {
	t := f.t
	if len(t.Covers) == 0 {
		return
	}
	if t.Key.Why == "The crew finished the chart after the filing deadline." {
		d.CrewLate++
	}
	if !t.Key.Payable || t.Key.FileBy > o.day {
		return
	}
	if first := o.h.First[t.TripID+"|"+t.Key.FirstPayer]; first == "" || first > t.Key.FileBy {
		d.Missed++
		d.Cents += t.Key.Due[0].Cents - min(t.Key.Due[0].Cents, o.h.Got[t.TripID+"|"+t.Key.FirstPayer])
		ready := t.ChartDone
		for _, x := range t.Flaws {
			ready = max(ready, world.AddDays(t.ChartDone, max(0, x.Fix)))
		}
		if world.DaysBetween(ready, t.Key.FileBy) < 14 {
			d.Tight++
		}
		if len(d.Each) < 40 {
			d.Each = append(d.Each, fmt.Sprintf("%s: could be billed from %s, last day %s, sent %s, reached the payer %s. Last hold: %s", t.TripID, ready, t.Key.FileBy, f.firstSent, first, f.why))
		}
	}
}

// books compares the payments software's ledger with what payers really paid.
func (o *office) books(b *Books) {
	for _, c := range o.last.Claims {
		f := o.byNo[c.ClaimID]
		var real int64
		for _, p := range o.w.Payers {
			for _, x := range append([]*file{f}, f.day...) {
				real += o.h.Got[x.t.TripID+"|"+p.PayerID] - o.h.InTransit(x.t, p.PayerID, o.day)
			}
		}
		if c.PayerPaidCents == real {
			b.Agree++
			continue
		}
		b.Differ++
		d := c.PayerPaidCents - real
		b.Cents += max(d, -d)
		if b.Example == "" {
			b.Example = fmt.Sprintf("%s: the books say %d cents and the payers paid %d", f.t.TripID, c.PayerPaidCents, real)
		}
	}
	for _, p := range o.last.Payments {
		b.Held += p.HeldCents
	}
}
