package desk

import (
	"context"
	"encoding/json"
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
}

type work struct {
	load.Job
	level string
	gap   bool // its times are missing, so it cannot be counted
}

type duty struct {
	load.Duty
	level string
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
	} else {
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

func (d *Desk) ask(ctx context.Context, a *Agency, p *past, from, to time.Time) error {
	var feed struct {
		AgencyID string `json:"agency_id"`
		Trips    []trip `json:"trips"`
	}
	var list struct {
		AgencyID string `json:"agency_id"`
		Shifts   []struct {
			Level  string    `json:"vehicle_level"`
			Start  time.Time `json:"start_at"`
			End    time.Time `json:"end_at"`
			Status string    `json:"status"`
			Held   string    `json:"held_for"`
		} `json:"shifts"`
	}
	for path, into := range map[string]any{"billing": &feed, "shifts": &list} {
		q := url.Values{"from": {from.Format(time.DateOnly)}, "to": {to.Format(time.DateOnly)}}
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
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
		resp.Body.Close()
		if err != nil {
			return err
		}
		if resp.StatusCode != 200 {
			return fmt.Errorf("%s answered %d", path, resp.StatusCode)
		}
		if err := json.Unmarshal(raw, into); err != nil {
			return fmt.Errorf("%s cannot be read: %w", path, err)
		}
	}
	if feed.AgencyID != a.DispatchID || list.AgencyID != a.DispatchID {
		return fmt.Errorf("dispatch answered for another agency")
	}
	for _, t := range feed.Trips {
		if j, ok := t.job(); ok {
			p.work = append(p.work, j)
		}
	}
	for _, s := range list.Shifts {
		if s.Status == "ready" && s.Held == "" && s.End.After(s.Start) {
			p.duty = append(p.duty, duty{load.Duty{From: s.Start, To: s.End}, s.Level})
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
	city := pretend.New(seed, 420, a.zone)
	for i, j := range city.Work(p.from, p.weeks) {
		level := []string{"BLS", "ALS", "BLS", "BLS", "ALS"}[i%5]
		p.work = append(p.work, work{Job: j, level: level})
	}
	for _, s := range []struct {
		start, long, n int
		level          string
	}{{7, 12, 2, "ALS"}, {19, 12, 2, "ALS"}, {5, 12, 2, "BLS"}, {8, 12, 3, "BLS"}, {19, 12, 1, "BLS"}} {
		var list []cover.Shift
		var n []int
		for day := range 7 {
			list, n = append(list, cover.Shift{Start: day*24 + s.start, Long: s.long}), append(n, s.n)
		}
		for _, x := range load.Duties(list, n, p.from, p.from.AddDate(0, 0, 7*p.weeks), a.zone) {
			p.duty = append(p.duty, duty{x, s.level})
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
