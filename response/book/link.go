package book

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

	"loadedmile/response/rule"
)

// link follows our own dispatch, for agencies that take emergency calls themselves.
type link struct {
	mu   sync.Mutex
	last map[string]Link
}

// Link is how reading one agency's dispatch went.
type Link struct {
	ReadAt  *time.Time `json:"read_at"`
	Outside int        `json:"outside"` // emergencies that began in no zone of any contract
	Trouble string     `json:"trouble"`
}

var client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type trip struct {
	TripID    string     `json:"trip_id"`
	AgencyID  string     `json:"agency_id"`
	Priority  string     `json:"priority"`
	Lat       *float64   `json:"origin_lat"`
	Lon       *float64   `json:"origin_lon"`
	Vehicle   *string    `json:"vehicle_name"`
	Created   *time.Time `json:"created_at"`
	Confirmed *time.Time `json:"confirmed_at"`
	Enroute   *time.Time `json:"enroute_at"`
	OnScene   *time.Time `json:"on_scene_at"`
	Cancelled *time.Time `json:"cancelled_at"`
}

// Follow reads dispatch for ever, and never stops because one round failed.
func (b *Book) Follow(ctx context.Context, every time.Duration) {
	if b.Set.Dispatch == "" {
		return
	}
	for {
		if err := b.Read(ctx, 40); err != nil && ctx.Err() == nil {
			slog.Error("reading dispatch", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// Read takes the last days of dispatch in. Corrections there come along, however late they are made within these days.
func (b *Book) Read(ctx context.Context, days int) error {
	var last error
	for i := range b.Set.Agencies {
		a := &b.Set.Agencies[i]
		if len(a.Contracts) == 0 || !slices.ContainsFunc(a.Contracts, follows) {
			continue
		}
		out, err := b.readAgency(ctx, a, days)
		l := Link{Outside: out}
		if err != nil {
			last, l.Trouble = err, "Our dispatch cannot be read right now. The calls here may be old."
		} else {
			now := b.Now()
			l.ReadAt = &now
		}
		b.link.mu.Lock()
		if b.link.last == nil {
			b.link.last = map[string]Link{}
		}
		if l.ReadAt == nil {
			l.ReadAt = b.link.last[a.AgencyID].ReadAt
		}
		b.link.last[a.AgencyID] = l
		b.link.mu.Unlock()
	}
	return last
}

func follows(c *rule.Contract) bool {
	return slices.ContainsFunc(c.Categories, func(k rule.Category) bool { return len(k.Dispatch) > 0 })
}

func (b *Book) Link(agency string) *Link {
	b.link.mu.Lock()
	defer b.link.mu.Unlock()
	if l, ok := b.link.last[agency]; ok {
		return &l
	}
	return nil
}

func (b *Book) readAgency(ctx context.Context, a *Agency, days int) (outside int, err error) {
	now := b.Now().UTC()
	q := url.Values{"from": {now.AddDate(0, 0, -days).Format(time.DateOnly)}, "to": {now.AddDate(0, 0, 1).Format(time.DateOnly)}}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(b.Set.Dispatch, "/")+"/api/agencies/"+url.PathEscape(a.DispatchID)+"/billing?"+q.Encode(), nil)
	if err != nil {
		return 0, err
	}
	if b.Set.DispatchKey != "" {
		req.SetBasicAuth("response", b.Set.DispatchKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return 0, fmt.Errorf("dispatch answered %d", resp.StatusCode)
	}
	var feed struct {
		AgencyID string `json:"agency_id"`
		Trips    []trip `json:"trips"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return 0, err
	}
	if err := json.Unmarshal(raw, &feed); err != nil || feed.AgencyID != a.DispatchID {
		return 0, fmt.Errorf("dispatch's answer cannot be read (%v)", err)
	}
	lists := make([][]Facts, len(a.Contracts))
	for _, t := range feed.Trips {
		if t.Created == nil || t.AgencyID != a.DispatchID {
			continue
		}
		wanted, placed := false, false
		for i, c := range a.Contracts {
			k := slices.IndexFunc(c.Categories, func(k rule.Category) bool { return slices.Contains(k.Dispatch, t.Priority) })
			if k < 0 {
				continue
			}
			wanted = true
			zone := ""
			if t.Lat != nil && t.Lon != nil {
				zone = c.ZoneOf(*t.Lat, *t.Lon)
			}
			if zone == "" && !(len(c.Zones) == 1 && len(c.Zones[0].Shape) == 0) {
				continue
			}
			if zone == "" {
				zone = c.Zones[0].ZoneID
			}
			placed = true
			f := Facts{CallID: t.TripID, Category: c.Categories[k].Code, Zone: zone, Received: utc(t.Created), Complete: utc(t.Created), Arrived: utc(t.OnScene), Cancelled: utc(t.Cancelled)}
			if f.Dispatched = utc(t.Confirmed); f.Dispatched == nil {
				f.Dispatched = utc(t.Enroute)
			}
			if t.Vehicle != nil {
				f.Unit = *t.Vehicle
			}
			lists[i] = append(lists[i], f)
			break
		}
		if wanted && !placed {
			outside++
		}
	}
	for i, list := range lists {
		if len(list) == 0 {
			continue
		}
		if _, err := b.Put(ctx, a.AgencyID, a.Contracts[i].ContractID, list, "dispatch", "dispatch"); err != nil {
			return outside, err
		}
	}
	return outside, nil
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	x := t.UTC().Truncate(time.Second)
	return &x
}
