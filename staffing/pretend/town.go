package pretend

import (
	"math"
	"math/rand/v2"
	"time"

	"loadedmile/staffing/stand"
)

// Town is where a city's calls come from: a center that is busy by day, places to live that are busy by night, and a road out.
type Town struct {
	Hospitals []stand.Spot
	Bases     []stand.Spot
	Others    []stand.Spot // where one could wait: fire stations, a parking lot
	heart     []area
	Speed     stand.Speed // the truth
	r         *rand.Rand
}

type area struct {
	stand.Point
	wide       float64 // degrees
	day, night float64
}

func NewTown(seed uint64) *Town {
	r := rand.New(rand.NewPCG(seed, 78))
	t := &Town{r: r, Speed: stand.Speed{Fixed: 1 + r.Float64()*1.5, PerMile: 1.9 + r.Float64()*.8}}
	mid := stand.Point{Lat: 31.2 + r.Float64(), Lon: -98.4 + r.Float64()}
	near := func(d float64) stand.Point {
		a, x := r.Float64()*2*math.Pi, d*(.7+.6*r.Float64())
		return stand.Point{Lat: mid.Lat + x*math.Sin(a), Lon: mid.Lon + x*math.Cos(a)*1.17}
	}
	t.heart = append(t.heart, area{mid, .012, 5, 2})
	for range 5 {
		t.heart = append(t.heart, area{near(.06), .014, 1 + r.Float64(), 2 + 2*r.Float64()})
	}
	for range 2 {
		t.heart = append(t.heart, area{near(.13), .012, .8, 1})
	}
	name := func(kind, id string, p stand.Point) stand.Spot {
		return stand.Spot{ID: id, Name: kind + " " + id[len(id)-1:], Kind: "", Point: p}
	}
	add := func(list *[]stand.Spot, kind, word, id string, p stand.Point) {
		s := name(word, id, p)
		s.Kind = kind
		*list = append(*list, s)
	}
	add(&t.Hospitals, "hospital", "Sample Hospital", "HOS-1", near(.015))
	add(&t.Hospitals, "hospital", "Sample Hospital", "HOS-2", near(.07))
	add(&t.Bases, "base", "Base", "BASE-1", near(.05))
	add(&t.Bases, "base", "Base", "BASE-2", near(.05))
	for i, a := range t.heart[1:] {
		add(&t.Others, "post", "Parking lot", "LOT-"+string(rune('1'+i)), stand.Point{Lat: a.Lat + .012*(r.Float64()-.5), Lon: a.Lon + .012*(r.Float64()-.5)})
	}
	add(&t.Others, "post", "Fire station", "FIRE-1", near(.02))
	return t
}

// Call is where an emergency comes from at an hour of the day.
func (t *Town) Call(hour int) stand.Point {
	night := hour < 7 || hour >= 19
	sum := 0.0
	weight := func(a area) float64 {
		if night {
			return a.night
		}
		return a.day
	}
	for _, a := range t.heart {
		sum += weight(a)
	}
	x := t.r.Float64() * sum
	for _, a := range t.heart {
		if x -= weight(a); x < 0 {
			return stand.Point{Lat: a.Lat + a.wide*t.r.NormFloat64(), Lon: a.Lon + a.wide*t.r.NormFloat64()*1.17}
		}
	}
	return t.heart[0].Point
}

func (t *Town) Hospital() stand.Point { return t.Hospitals[t.r.IntN(len(t.Hospitals))].Point }

// Drive is how long a way really takes, never twice the same.
func (t *Town) Drive(a, b stand.Point) time.Duration {
	return time.Duration(t.Speed.Minutes(a, b) * math.Exp(.18*t.r.NormFloat64()) * float64(time.Minute))
}

func (t *Town) Spots() []stand.Spot {
	return append(append(append([]stand.Spot{}, t.Bases...), t.Hospitals...), t.Others...)
}
