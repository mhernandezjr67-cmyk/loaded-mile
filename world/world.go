package world

import (
	"fmt"
	"sort"
)

// World is one made-up year.
type World struct {
	Seed     uint64
	Year     int
	First    string // the days its trips fall on
	Last     string
	Agencies []*Agency
	Payers   []*Payer
	Trips    []*Trip // by agency, then by date
	payer    map[string]*Payer
	trip     map[string]*Trip
}

// Make builds the year 2026 with exactly n trips.
func Make(seed uint64, n int) *World { return MakeFrom(seed, n, "2026-01-01") }

// MakeFrom builds a year of trips from any day on. One that begins in the middle
// of 2026 crosses New Year, when Medicare's prices and deductible change.
func MakeFrom(seed uint64, n int, first string) *World {
	w := &World{Seed: seed, Year: number(first[:4]), First: first, Last: AddDays(fmt.Sprint(number(first[:4])+1)+first[4:], -1), Payers: makePayers(), payer: map[string]*Payer{}, trip: map[string]*Trip{}}
	for _, p := range w.Payers {
		w.payer[p.PayerID] = p
	}
	left := n
	for i, s := range agencySpecs {
		a := w.makeAgency(s)
		w.Agencies = append(w.Agencies, a)
		k := n * s.share / 1000
		if i == len(agencySpecs)-1 {
			k = left
		}
		left -= k
		w.Trips = append(w.Trips, w.tripsFor(a, k, s)...)
	}
	for _, t := range w.Trips {
		w.trip[t.TripID] = t
	}
	for _, a := range w.Agencies {
		w.roster(a)
	}
	return w
}

// roster moves a trip to a free crew and a free vehicle when the ones it drew
// are still out on another.
func (w *World) roster(a *Agency) {
	list := append([]*Trip{}, w.Of(a.AgencyID)...)
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Date != list[j].Date {
			return list[i].Date < list[j].Date
		}
		return list[i].Minute < list[j].Minute
	})
	crewBack, unitBack := make([]int, len(a.Crew)/2), make([]int, len(a.Units))
	free := func(back []int, at, now int) int {
		best := at
		for i := range back {
			k := (at + i) % len(back)
			if back[k] <= now {
				return k
			}
			if back[k] < back[best] {
				best = k
			}
		}
		return best
	}
	for _, t := range list {
		if t.CopyOf != nil {
			continue
		}
		start := DaysBetween(w.First, t.Date)*1440 + t.Minute
		_, _, arrive := t.times()
		done := start - t.Minute + arrive + 20
		c, u := 0, 0
		for i := range crewBack {
			if a.Crew[i*2] == t.Crew[0] {
				c = i
			}
		}
		for i := range unitBack {
			if a.Units[i] == t.Unit {
				u = i
			}
		}
		c, u = free(crewBack, c, start), free(unitBack, u, start)
		t.Crew, t.Unit = [2]*Crew{a.Crew[c*2], a.Crew[c*2+1]}, a.Units[u]
		crewBack[c], unitBack[u] = max(crewBack[c], done), max(unitBack[u], done)
	}
	for _, t := range list {
		if t.CopyOf != nil {
			t.Crew, t.Unit = t.CopyOf.Crew, t.CopyOf.Unit
		}
	}
}

// Trip finds a trip by its number.
func (w *World) Trip(id string) *Trip { return w.trip[id] }

// Payer finds a payer by its payer_id.
func (w *World) Payer(id string) *Payer { return w.payer[id] }

// Agency finds an agency.
func (w *World) Agency(id string) *Agency {
	for _, a := range w.Agencies {
		if a.AgencyID == id {
			return a
		}
	}
	return nil
}

// Of lists one agency's trips.
func (w *World) Of(agency string) []*Trip {
	i := sort.Search(len(w.Trips), func(i int) bool { return w.index(w.Trips[i].Agency.AgencyID) >= w.index(agency) })
	j := i
	for j < len(w.Trips) && w.Trips[j].Agency.AgencyID == agency {
		j++
	}
	return w.Trips[i:j]
}

func (w *World) index(agency string) int {
	for i, a := range w.Agencies {
		if a.AgencyID == agency {
			return i
		}
	}
	return -1
}
