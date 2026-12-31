package desk

import (
	"context"
	"math"
	"slices"
	"sort"
	"time"

	"loadedmile/staffing/stand"
)

// Place is one entry of a list. The first so many entries are where so many free ambulances wait.
type Place struct {
	stand.Spot
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	Reached int     `json:"reached_hundredths_percent"` // of the emergencies of this part of the day, when so many are free
	Often   int     `json:"free_hundredths_percent"`    // how much of the time at least so many are free
}

type DayPart struct {
	From   int     `json:"from"` // hours of the day
	To     int     `json:"to"`
	Calls  int     `json:"emergencies"`
	Places []Place `json:"places"`
}

// Stood is a trial on the last weeks.
type Stood struct {
	Emergencies int     `json:"emergencies"`
	Reached     int     `json:"reached"`
	ReachedPart int     `json:"reached_hundredths_percent"`
	NoneFree    int     `json:"none_free"`
	Middle      float64 `json:"half_within_minutes"`
	Ninety      float64 `json:"nine_in_ten_within_minutes"` // -1: more than one in ten never got one
	Miles       float64 `json:"miles_to_wait_a_day"`        // straight lines
	Moves       float64 `json:"moves_a_day"`
}

// Cell is a small square of the map, about two thirds of a mile, with at least three calls. Fewer are left out, because they
// could show somebody's home.
type Cell struct {
	Lat   float64 `json:"lat"`
	Lon   float64 `json:"lon"`
	Calls int     `json:"emergencies"`
	In    bool    `json:"in_reach"` // from one of the places on any list
}

type Posts struct {
	AgencyID string       `json:"agency_id"`
	FleetID  string       `json:"fleet_id"`
	Rules    *Wait        `json:"rules"`
	From     string       `json:"from"`
	To       string       `json:"to"`
	Weeks    int          `json:"weeks"`
	TryFrom  string       `json:"tried_from"`
	TryWeeks int          `json:"tried_weeks"`
	Unknown  int          `json:"emergencies_without_a_place"` // they cannot be counted
	Speed    stand.Speed  `json:"speed"`
	Parts    []DayPart    `json:"parts"`
	Real     *Stood       `json:"real"` // what dispatch wrote down in the same weeks
	Now      *Stood       `json:"now"`  // worked out: every ambulance waits at its base
	Fill     *Stood       `json:"stay"` // to the first empty place on the list, and it stays there
	Move     *Stood       `json:"move_up"`
	Spots    []stand.Spot `json:"places_looked_at"`
	Cells    []Cell       `json:"map"`
	ReadAt   string       `json:"read_at"`
	MadeUp   bool         `json:"made_up"`
}

// most places on a list. Nobody remembers more, and so many are seldom free.
const longest = 8

// Stand makes the lists.
func (d *Desk) Stand(ctx context.Context, agency, fleet string, rules *Wait, again bool) (*Posts, error) {
	a, f, err := d.Set.fleet(agency, fleet)
	if err != nil {
		return nil, err
	}
	w := f.Wait
	if rules != nil {
		w = rules
	}
	if w == nil {
		return nil, no(409, "no_rules", "The setup does not say how fast an ambulance of this fleet should be there.")
	}
	if err := w.check(); err != nil {
		return nil, no(400, "bad_rules", "%s.", err)
	}
	p, err := d.history(ctx, a, f.Weeks, again)
	if err != nil {
		return nil, err
	}
	end := p.from.AddDate(0, 0, 7*p.weeks)
	from := end.AddDate(0, 0, -7*f.Weeks)
	try := f.Try
	if try == 0 {
		try = f.Weeks / 4
	}
	cut := end.AddDate(0, 0, -7*try)
	out := &Posts{AgencyID: agency, FleetID: fleet, Rules: w, From: from.Format(time.DateOnly), To: end.AddDate(0, 0, -1).Format(time.DateOnly), Weeks: f.Weeks, TryFrom: cut.Format(time.DateOnly), TryWeeks: try,
		Parts: []DayPart{}, Spots: p.spots, Cells: []Cell{}, ReadAt: p.read.UTC().Format(time.RFC3339), MadeUp: d.Set.Dispatch == "", Speed: stand.Learn(p.ways)}
	if len(p.spots) < 2 {
		return nil, no(409, "no_places", "There are fewer than two places to choose from. Add some under posts in the setup.")
	}
	r := stand.Rules{Spots: p.spots, Speed: out.Speed, Lights: float64(w.Lights) / 100, Turnout: float64(w.Turnout) / 60, Most: w.Reach, Zone: a.zone}

	var before, after []stand.Job
	var came []float64
	emergencies := 0
	for _, x := range p.work {
		if !slices.Contains(f.Levels, x.level) || !x.gap && (x.From.Before(from) || !x.From.Before(end)) {
			continue
		}
		if !x.known {
			if x.Emergency {
				out.Unknown++
			}
			continue
		}
		j := stand.Job{At: x.From, Rest: x.rest, From: x.from, To: x.to, Emergency: x.Emergency}
		if x.Emergency {
			emergencies++
		}
		if x.From.Before(cut) {
			before = append(before, j)
			continue
		}
		after = append(after, j)
		if x.came > 0 {
			came = append(came, x.came.Minutes())
		}
	}
	if emergencies < 100 {
		return nil, no(409, "too_little", "There are fewer than 100 emergencies with a known place in these weeks. That is too little to plan with.")
	}
	var early, late []stand.Duty
	for _, x := range p.duty {
		if x.base == nil || !slices.Contains(f.Levels, x.level) {
			continue
		}
		y := stand.Duty{From: x.From, To: x.To, Base: *x.base}
		if y.From.Before(cut) && !y.From.Before(from) {
			early = append(early, y)
		} else if !y.From.Before(cut) && y.From.Before(end) {
			late = append(late, y)
		}
	}
	if len(early) == 0 || len(late) == 0 {
		return nil, no(409, "no_shifts", "Dispatch has no shifts of these vehicles in these weeks.")
	}
	calls := func(jobs []stand.Job, part int) (out []stand.Point) {
		for _, j := range jobs {
			if j.Emergency && inPart(w.Starts, j.At.In(a.zone).Hour()) == part {
				out = append(out, j.From)
			}
		}
		return
	}
	// lists learns from some jobs and duties.
	lists := func(jobs []stand.Job, duties []stand.Duty) (parts []stand.Part, tails [][]float64, maps []*stand.Map) {
		x := r
		for _, h := range w.Starts {
			x.Parts = append(x.Parts, stand.Part{From: h})
		}
		often := stand.Try(jobs, duties, stand.Home, x).Tail
		for i, h := range w.Starts {
			tail := often[i]
			for len(tail) > 1 && (len(tail) > longest || tail[len(tail)-1] < .01) {
				tail = tail[:len(tail)-1]
			}
			if len(tail) == 0 {
				tail = []float64{1}
			}
			m := stand.Reach(p.spots, calls(jobs, i), stand.Speed{Fixed: r.Speed.Fixed * r.Lights, PerMile: r.Speed.PerMile * r.Lights}, r.Most-r.Turnout)
			parts, tails, maps = append(parts, stand.Part{From: h, List: m.Order(tail)}), append(tails, tail), append(maps, m)
		}
		return
	}
	x := r
	x.Parts, _, _ = lists(before, early)
	days := float64(7 * try)
	result := func(how stand.How) *Stood {
		t := stand.Try(after, late, how, x)
		s := &Stood{Emergencies: t.Emergencies, Reached: t.Reached, ReachedPart: part(t.Reached, t.Emergencies), NoneFree: t.NoneFree, Middle: tenth(t.Middle), Ninety: tenth(t.Ninety), Miles: tenth(t.Miles / days), Moves: tenth(float64(t.Moves) / days)}
		return s
	}
	out.Now, out.Fill, out.Move = result(stand.Home), result(stand.Fill), result(stand.Move)
	if n := len(came); n > 0 {
		slices.Sort(came)
		in, _ := slices.BinarySearch(came, w.Reach+1e-9)
		out.Real = &Stood{Emergencies: n, Reached: in, ReachedPart: part(in, n), Middle: tenth(came[(n+1)/2-1]), Ninety: tenth(came[int(math.Ceil(.9*float64(n)))-1])}
	}
	parts, tails, maps := lists(append(slices.Clone(before), after...), append(slices.Clone(early), late...))
	used := map[int]bool{}
	for i, q := range parts {
		y := DayPart{From: q.From, To: w.Starts[(i+1)%len(w.Starts)], Calls: maps[i].Calls, Places: []Place{}}
		for k, s := range q.List {
			used[s] = true
			spot := p.spots[s]
			y.Places = append(y.Places, Place{Spot: spot, Lat: spot.Lat, Lon: spot.Lon, Reached: int(maps[i].Share(q.List[:k+1])*10000 + .5), Often: int(tails[i][k]*10000 + .5)})
		}
		out.Parts = append(out.Parts, y)
	}
	out.Cells = cells(append(before, after...), used, r)
	return out, nil
}

func tenth(x float64) float64 { return math.Round(x*10) / 10 }

// inPart finds the part of the day of an hour. The hours before the first start belong to the last part.
func inPart(starts []int, hour int) int {
	at := len(starts) - 1
	for i, s := range starts {
		if hour >= s {
			at = i
		}
	}
	return at
}

const side = .01 // degrees

func cells(jobs []stand.Job, used map[int]bool, r stand.Rules) []Cell {
	type key struct{ a, b int }
	n := map[key]int{}
	for _, j := range jobs {
		if j.Emergency {
			n[key{int(math.Floor(j.From.Lat / side)), int(math.Floor(j.From.Lon / side))}]++
		}
	}
	list := []Cell{}
	for k, c := range n {
		if c < 3 {
			continue
		}
		mid := stand.Point{Lat: (float64(k.a) + .5) * side, Lon: (float64(k.b) + .5) * side}
		x := Cell{Lat: math.Round(mid.Lat*1000) / 1000, Lon: math.Round(mid.Lon*1000) / 1000, Calls: c}
		for s := range used {
			x.In = x.In || r.Turnout+r.Lights*r.Speed.Minutes(r.Spots[s].Point, mid) <= r.Most
		}
		list = append(list, x)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Lat != list[j].Lat {
			return list[i].Lat < list[j].Lat
		}
		return list[i].Lon < list[j].Lon
	})
	return list
}
