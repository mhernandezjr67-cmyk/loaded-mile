package book

import (
	"bytes"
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

	"loadedmile/events/deal"
)

var client = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// call speaks to dispatch. An answer that says no comes back in dispatch's own words.
func (b *Book) call(ctx context.Context, a *Agency, method, path, user string, in, out any) error {
	if b.Set.Dispatch == "" {
		return no(503, "not_connected", "Dispatch is not connected.")
	}
	var body io.Reader
	if in != nil {
		body = bytes.NewReader(js(in))
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(b.Set.Dispatch, "/")+"/api/agencies/"+url.PathEscape(a.DispatchID)+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if user != "" {
		req.Header.Set("X-User-Id", user)
	}
	if b.Set.DispatchKey != "" {
		req.SetBasicAuth("events", b.Set.DispatchKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return no(503, "try_later", "Dispatch does not answer. Nothing was changed here.")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return no(503, "try_later", "Dispatch does not answer. Nothing was changed here.")
	}
	if resp.StatusCode != 200 {
		var e struct {
			Error struct{ Code, Message string }
		}
		json.Unmarshal(raw, &e)
		return no(409, or(e.Error.Code, "dispatch"), "Dispatch says no: %s", or(e.Error.Message, fmt.Sprint(resp.StatusCode)))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("dispatch's answer cannot be read: %w", err)
		}
	}
	return nil
}

type board struct {
	Units []struct {
		ShiftID string    `json:"shift_id"`
		Vehicle string    `json:"vehicle_id"`
		Name    string    `json:"vehicle_name"`
		HeldFor string    `json:"held_for"`
		Status  string    `json:"status"`
		Start   time.Time `json:"start_at"`
		End     time.Time `json:"end_at"`
		Crew    []struct {
			ID   string `json:"staff_id"`
			Name string `json:"name"`
		} `json:"crew"`
	} `json:"units"`
}

// hold asks dispatch for a shift that nobody else gets. When the program died after dispatch said yes, the shift is there
// already, and is taken over instead of asked for twice.
func (b *Book) hold(ctx context.Context, a *Agency, s *deal.State, o *Order) (*deal.Hold, func(), error) {
	h := o.Hold
	p := s.Facts.Post(o.Unit)
	if h.Start.IsZero() {
		h.Start, h.End = p.Start, p.End
	}
	if h.Start.After(p.Start) || h.End.Before(p.End) {
		return nil, nil, no(400, "bad_time", "The shift has to cover %s from start to end.", o.Unit)
	}
	mark := "(" + o.EventID + " " + o.Unit + ")"
	find := func() (*deal.Hold, error) {
		var bo board
		if err := b.call(ctx, a, "GET", "/board?date="+h.Start.In(a.zone).Format(time.DateOnly), "", nil, &bo); err != nil {
			return nil, err
		}
		for _, u := range bo.Units {
			if u.Status == "ready" && strings.HasSuffix(u.HeldFor, mark) {
				var crew []string
				for _, c := range u.Crew {
					crew = append(crew, c.Name)
				}
				return &deal.Hold{ShiftID: u.ShiftID, Vehicle: u.Name, Crew: strings.Join(crew, ", "), Start: u.Start.UTC(), End: u.End.UTC()}, nil
			}
		}
		return nil, nil
	}
	was, err := find()
	if err != nil || was != nil {
		return was, nil, err
	}
	var made struct {
		ShiftID string `json:"shift_id"`
	}
	if err := b.call(ctx, a, "POST", "/shifts", h.Dispatcher, map[string]any{"vehicle_id": h.Vehicle, "crew": h.Crew, "start_at": h.Start, "end_at": h.End, "held_for": s.Facts.Name + " " + mark}, &made); err != nil {
		return nil, nil, err
	}
	undo := func() {
		late, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		if err := b.letGo(late, a, made.ShiftID, h, "The event could not be saved"); err != nil {
			slog.Error("giving an ambulance back", "shift", made.ShiftID, "error", err)
		}
	}
	now, err := find()
	if err == nil && now == nil {
		err = no(409, "dispatch", "Dispatch took the shift and does not show it.")
	}
	return now, undo, err
}

// letGo gives an ambulance back. One that is gone already counts as given back.
func (b *Book) letGo(ctx context.Context, a *Agency, shift string, h *Holding, why string) error {
	who := ""
	if h != nil {
		who = h.Dispatcher
	}
	err := b.call(ctx, a, "POST", "/shifts/"+url.PathEscape(shift)+"/drop", who, map[string]string{"reason": why}, nil)
	var n *No
	if errors.As(err, &n) && n.Code == "not_found" {
		return nil
	}
	return err
}

// gone remembers which held shifts dispatch dropped, such as for a sick crew.
type gone struct {
	mu   sync.Mutex
	list map[string]bool
}

func (g *gone) has(shift string) bool { g.mu.Lock(); defer g.mu.Unlock(); return g.list[shift] }

// Look asks dispatch whether every ambulance that is held for the next two weeks is still there.
func (b *Book) Look(ctx context.Context) error {
	if b.Set.Dispatch == "" {
		return nil
	}
	missing := map[string]bool{}
	for i := range b.Set.Agencies {
		a := &b.Set.Agencies[i]
		list, err := b.list(ctx, a.AgencyID, "", false)
		if err != nil {
			return err
		}
		held := map[string][]string{} // by day
		for _, e := range list {
			for _, h := range e.State.Holds {
				if d := h.Start.Sub(b.Now()); h.End.After(b.Now()) && d < 14*24*time.Hour {
					day := h.Start.In(a.zone).Format(time.DateOnly)
					held[day] = append(held[day], h.ShiftID)
				}
			}
		}
		for day, shifts := range held {
			var bo board
			if err := b.call(ctx, a, "GET", "/board?date="+day, "", nil, &bo); err != nil {
				return err
			}
			for _, u := range bo.Units {
				if u.Status == "ready" {
					shifts = slices.DeleteFunc(shifts, func(s string) bool { return s == u.ShiftID })
				}
			}
			for _, s := range shifts {
				missing[s] = true
			}
		}
	}
	b.gone.mu.Lock()
	b.gone.list = missing
	b.gone.mu.Unlock()
	return nil
}

// Watch looks again and again.
func (b *Book) Watch(ctx context.Context, every time.Duration) {
	for {
		if err := b.Look(ctx); err != nil && ctx.Err() == nil {
			slog.Error("looking at dispatch", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// Choice is what a person can pick from in dispatch.
type Choice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type Choices struct {
	Staff    []Choice `json:"staff"`
	Vehicles []Choice `json:"vehicles"`
}

func (b *Book) Choices(ctx context.Context, agency string) (*Choices, error) {
	a := b.Set.agency(agency)
	if a == nil {
		return nil, no(404, "not_found", "There is no such agency.")
	}
	out := &Choices{Staff: []Choice{}, Vehicles: []Choice{}}
	return out, b.call(ctx, a, "GET", "/setup?patients=no", "", nil, out)
}
