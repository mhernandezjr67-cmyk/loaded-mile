package world

import "sort"

// World is one made-up year.
type World struct {
	Seed     uint64
	Year     int
	Agencies []*Agency
	Payers   []*Payer
	Trips    []*Trip // by agency, then by date
	payer    map[string]*Payer
	trip     map[string]*Trip
}

// Make builds a year with exactly n trips.
func Make(seed uint64, n int) *World {
	w := &World{Seed: seed, Year: 2026, Payers: makePayers(), payer: map[string]*Payer{}, trip: map[string]*Trip{}}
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
	return w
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
