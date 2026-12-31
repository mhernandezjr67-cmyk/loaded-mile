package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"loadedmile/access/gate"
)

// counted is what waits for one person, kept for a moment so that a page loaded ten times asks once.
type counted struct {
	at    time.Time
	ready chan struct{}
	parts map[string]int
}

const (
	countFor = 20 * time.Second
	atOnce   = 24
)

// waiting gives the number of things that wait in each part. A part that does not say is left out.
func (h *Hub) waiting(w http.ResponseWriter, r *http.Request, v *view) {
	h.mu.Lock()
	for id, c := range h.counts {
		if time.Since(c.at) > countFor {
			delete(h.counts, id)
		}
	}
	c := h.counts[v.Who.SessionID]
	mine := c == nil
	if mine {
		c = &counted{at: time.Now(), ready: make(chan struct{}), parts: map[string]int{}}
		if h.counts == nil {
			h.counts = map[string]*counted{}
		}
		h.counts[v.Who.SessionID] = c
	}
	h.mu.Unlock()
	if mine {
		// It is finished even when this browser goes away, because another page may wait for it.
		h.count(context.WithoutCancel(r.Context()), v, c)
	}
	select {
	case <-c.ready:
	case <-r.Context().Done():
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"waiting": c.parts}) //nolint:errcheck // the browser has gone
}

func (h *Hub) count(ctx context.Context, v *view, c *counted) {
	defer close(c.ready)
	ctx, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	agencies := []string{}
	if len(v.AgencyList) <= gate.MostAgencies {
		for _, a := range v.AgencyList {
			agencies = append(agencies, a.AgencyID)
		}
	}
	up, ask := h.running(ctx), make(chan struct{}, atOnce)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, g := range h.Gates {
		if !up[g.Part.ID] || !g.MayOpen(v.Who) {
			continue
		}
		wg.Go(func() {
			if n, ok := g.Waiting(ctx, v.Who, agencies, ask); ok {
				mu.Lock()
				defer mu.Unlock()
				c.parts[g.Part.ID] = n
			}
		})
	}
	wg.Wait()
}
