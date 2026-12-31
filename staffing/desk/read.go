package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"loadedmile/staffing/cover"
	"loadedmile/staffing/load"
	"loadedmile/staffing/pretend"
	"loadedmile/staffing/stand"
)

// Desk answers questions about shifts.
type Desk struct {
	Set *Setup
	Now func() time.Time

	mu   sync.Mutex
	past map[string]*past
}

// past is the work and the shifts of one agency.
type past struct {
	read  time.Time
	from  time.Time // whole weeks from here
	weeks int
	work  []work
	duty  []duty
	spots []stand.Spot // where an ambulance could wait
	truth stand.Speed  // of a made-up town
	ways  []stand.Way  // rides with a patient, to learn how fast one drives
}

type work struct {
	load.Job
	level string
	gap   bool // its times are missing, so it cannot be counted
	where
}

// where is what the list of waiting places needs to know of a trip.
type where struct {
	known    bool
	from, to stand.Point
	rest     time.Duration // from the arrival at the patient until free
	came     time.Duration // from the call until the arrival. 0: not known
}

type duty struct {
	load.Duty
	level string
	base  *stand.Point
}

var client = &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// how long an answer of dispatch is good: a plan rests on months, so an hour changes nothing.
const fresh = time.Hour

// history gives the last whole weeks, Sunday to Saturday.
func (d *Desk) history(ctx context.Context, a *Agency, weeks int, again bool) (*past, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.Now().In(a.zone)
	end := time.Date(now.Year(), now.Month(), now.Day()-int(now.Weekday()), 0, 0, 0, 0, a.zone)
	from := end.AddDate(0, 0, -7*weeks)
	if p := d.past[a.AgencyID]; p != nil && !again && now.Sub(p.read) < fresh && !p.from.After(from) && p.from.AddDate(0, 0, 7*p.weeks).Equal(end) {
		return p, nil
	}
	p := &past{read: now, from: from, weeks: weeks}
	var err error
	if d.Set.Dispatch == "" {
		p.pretend(a)
	} else if err = d.places(ctx, a, p); err == nil {
		for w := 0; w < weeks && err == nil; w += 4 {
			first := from.AddDate(0, 0, 7*w)
			if w == 0 { // the evening before, for work that went on after midnight
				first = first.AddDate(0, 0, -1)
			}
			err = d.ask(ctx, a, p, first, from.AddDate(0, 0, 7*min(w+4, weeks)-1))
		}
	}
	if err != nil {
		slog.Error("reading dispatch", "agency", a.AgencyID, "error", err)
		return nil, no(502, "no_dispatch", "Our dispatch cannot be read right now, so there is no past work to plan with. Try again in a minute.")
	}
	if d.past == nil {
		d.past = map[string]*past{}
	}
	d.past[a.AgencyID] = p
	return p, nil
}

type trip struct {
	TripID    string     `json:"trip_id"`
	Priority  string     `json:"priority"`
	Level     string     `json:"level"`
	Status    string     `json:"status"`
	Created   time.Time  `json:"created_at"`
	Confirmed *time.Time `json:"confirmed_at"`
	Enroute   *time.Time `json:"enroute_at"`
	Completed *time.Time `json:"completed_at"`
	Cancelled *time.Time `json:"cancelled_at"`

	OnScene *time.Time `json:"on_scene_at"`
	Left    *time.Time `json:"transporting_at"`
	Arrived *time.Time `json:"arrived_at"`
	FromLat float64    `json:"origin_lat"`
	FromLon float64    `json:"origin_lon"`
	ToLat   float64    `json:"destination_lat"`
	ToLon   float64    `json:"destination_lon"`
}

// place says where a trip was. A trip without a known arrival has none.
func (t trip) place(j *work) {
	w := where{from: stand.Point{Lat: t.FromLat, Lon: t.FromLon}, to: stand.Point{Lat: t.ToLat, Lon: t.ToLon}}
	none := stand.Point{}
	if j.gap || w.from == none {
		return
	}
	switch {
	case t.Status == "cancelled": // somebody drove there or part of the way
		w.known, w.to = true, w.from
	case t.OnScene != nil && w.to != none && t.Completed.After(*t.OnScene):
		w.known, w.rest = true, t.Completed.Sub(*t.OnScene)
		if came := t.OnScene.Sub(j.From); j.Emergency && came > 0 {
			w.came = came
		}
	}
	j.where = w
}

func (t trip) way() (w stand.Way, ok bool) {
	a, b := stand.Point{Lat: t.FromLat, Lon: t.FromLon}, stand.Point{Lat: t.ToLat, Lon: t.ToLon}
	if t.Left == nil || t.Arrived == nil || !t.Arrived.After(*t.Left) || a == (stand.Point{}) || b == (stand.Point{}) {
		return w, false
	}
	return stand.Way{Miles: stand.Miles(a, b), Minutes: t.Arrived.Sub(*t.Left).Minutes()}, true
}

// job is what a trip asked of an ambulance. ok is false when none went.
func (t trip) job() (j work, ok bool) {
	j = work{Job: load.Job{ID: t.TripID, Emergency: t.Priority == "emergency"}, level: t.Level}
	sent, free := t.Enroute, t.Completed
	if j.Emergency && t.Confirmed != nil && (sent == nil || t.Confirmed.Before(*sent)) {
		sent = t.Confirmed
	}
	if t.Status == "cancelled" {
		if sent == nil || t.Cancelled == nil || !t.Cancelled.After(*sent) {
			return j, false
		}
		free = t.Cancelled
	} else if t.Status != "completed" {
		return j, false
	}
	if sent == nil || free == nil || !free.After(*sent) || free.Sub(*sent) > 24*time.Hour {
		j.gap = true
		return j, true
	}
	// An emergency needed its ambulance when the call came, also when it had to wait for one.
	if j.From = *sent; j.Emergency && t.Created.Before(*sent) && sent.Sub(t.Created) < 6*time.Hour {
		j.From = t.Created
	}
	j.To = j.From.Add(free.Sub(*sent))
	return j, true
}

func (d *Desk) get(ctx context.Context, a *Agency, path string, q url.Values, into any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(d.Set.Dispatch, "/")+"/api/agencies/"+url.PathEscape(a.DispatchID)+"/"+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	if d.Set.DispatchKey != "" {
		req.SetBasicAuth("staffing", d.Set.DispatchKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s answered %d", path, resp.StatusCode)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("%s cannot be read: %w", path, err)
	}
	return nil
}

// places reads the bases and hospitals, and adds what the setup names. The homes of patients are never among them.
func (d *Desk) places(ctx context.Context, a *Agency, p *past) error {
	var out struct {
		Places []struct {
			ID   string  `json:"id"`
			Name string  `json:"name"`
			Kind string  `json:"kind"`
			Lat  float64 `json:"lat"`
			Lon  float64 `json:"lon"`
		} `json:"places"`
	}
	if err := d.get(ctx, a, "setup", url.Values{"patients": {"no"}}, &out); err != nil {
		return err
	}
	for _, x := range out.Places {
		if x.Kind == "base" || x.Kind == "hospital" {
			p.spots = append(p.spots, stand.Spot{ID: x.ID, Name: x.Name, Kind: x.Kind, Point: stand.Point{Lat: x.Lat, Lon: x.Lon}})
		}
	}
	for _, x := range a.Posts {
		p.spots = append(p.spots, stand.Spot{ID: x.PlaceID, Name: x.Name, Kind: "post", Point: stand.Point{Lat: x.Lat, Lon: x.Lon}})
	}
	return nil
}

func (d *Desk) ask(ctx context.Context, a *Agency, p *past, from, to time.Time) error {
	var feed struct {
		AgencyID string `json:"agency_id"`
		Trips    []trip `json:"trips"`
	}
	var list struct {
		AgencyID string `json:"agency_id"`
		Shifts   []struct {
			Level  string    `json:"vehicle_level"`
			Base   string    `json:"base_id"`
			Start  time.Time `json:"start_at"`
			End    time.Time `json:"end_at"`
			Status string    `json:"status"`
			Held   string    `json:"held_for"`
		} `json:"shifts"`
	}
	q := url.Values{"from": {from.Format(time.DateOnly)}, "to": {to.Format(time.DateOnly)}}
	if err := errors.Join(d.get(ctx, a, "billing", q, &feed), d.get(ctx, a, "shifts", q, &list)); err != nil {
		return err
	}
	if feed.AgencyID != a.DispatchID || list.AgencyID != a.DispatchID {
		return fmt.Errorf("dispatch answered for another agency")
	}
	for _, t := range feed.Trips {
		if w, ok := t.way(); ok {
			p.ways = append(p.ways, w)
		}
		if j, ok := t.job(); ok {
			t.place(&j)
			p.work = append(p.work, j)
		}
	}
	for _, s := range list.Shifts {
		if s.Status == "ready" && s.Held == "" && s.End.After(s.Start) {
			x := duty{Duty: load.Duty{From: s.Start, To: s.End}, level: s.Level}
			if i := slices.IndexFunc(p.spots, func(x stand.Spot) bool { return x.ID == s.Base }); i >= 0 {
				x.base = &p.spots[i].Point
			}
			p.duty = append(p.duty, x)
		}
	}
	return nil
}

// pretend makes work and the shifts that a busy manager would draw up by feel: the same every day, half from seven to seven.
func (p *past) pretend(a *Agency) {
	seed := uint64(0)
	for _, c := range a.AgencyID {
		seed = seed*31 + uint64(c)
	}
	city, town := pretend.New(seed, 420, a.zone), pretend.NewTown(seed)
	for i, j := range city.Work(p.from, p.weeks) {
		level := []string{"BLS", "ALS", "BLS", "BLS", "ALS"}[i%5]
		x := work{Job: j, level: level, where: where{known: true, to: town.Hospital()}}
		hour := j.From.In(a.zone).Hour()
		if x.from = town.Call(hour); !j.Emergency { // booked rides go to a hospital and come from one
			x.from, x.to = town.Hospital(), x.from
		}
		way := town.Drive(town.Bases[i%2].Point, x.from)
		there := time.Minute + way*8/10
		x.rest = max(10*time.Minute, j.To.Sub(j.From)-there)
		if j.Emergency {
			x.came = there
		}
		p.work = append(p.work, x)
		p.ways = append(p.ways, stand.Way{Miles: stand.Miles(x.from, x.to), Minutes: town.Drive(x.from, x.to).Minutes()})
	}
	p.spots, p.truth = town.Spots(), town.Speed
	for _, s := range []struct {
		start, long, n int
		level          string
	}{{7, 12, 2, "ALS"}, {19, 12, 2, "ALS"}, {5, 12, 2, "BLS"}, {8, 12, 3, "BLS"}, {19, 12, 1, "BLS"}} {
		var list []cover.Shift
		var n []int
		for day := range 7 {
			list, n = append(list, cover.Shift{Start: day*24 + s.start, Long: s.long}), append(n, s.n)
		}
		for i, x := range load.Duties(list, n, p.from, p.from.AddDate(0, 0, 7*p.weeks), a.zone) {
			p.duty = append(p.duty, duty{x, s.level, &town.Bases[i%2].Point})
		}
	}
}

// of picks what belongs to a fleet between two moments.
func (p *past) of(f *Fleet, from, to time.Time) (jobs []load.Job, duties []load.Duty, gaps int) {
	for _, w := range p.work {
		if !slices.Contains(f.Levels, w.level) {
			continue
		}
		if w.gap {
			gaps++
		} else if w.To.After(from) && w.From.Before(to) {
			jobs = append(jobs, w.Job)
		}
	}
	for _, d := range p.duty {
		if slices.Contains(f.Levels, d.level) && d.To.After(from) && d.From.Before(to) {
			duties = append(duties, d.Duty)
		}
	}
	return
}
