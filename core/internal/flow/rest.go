package flow

import (
	"math/rand/v2"
	"sync"
	"time"
)

// rests lets a worker leave an agency alone for a moment when nothing is due
// there. Without it a busy agency waits while the worker visits hundreds of quiet
// ones after every trip. Each fruitless visit doubles the rest, up to longestRest,
// and any work ends it. A new trip can wait that long when another program took it.
type rests struct {
	mu sync.Mutex
	at map[string]rest
}

type rest struct {
	until time.Time
	wait  time.Duration
}

const (
	shortestRest = 100 * time.Millisecond
	longestRest  = 3 * time.Second
)

func (r *rests) resting(agency string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return time.Now().Before(r.at[agency].until)
}

func (r *rests) begin(agency string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.at == nil {
		r.at = map[string]rest{}
	}
	wait := min(max(2*r.at[agency].wait, shortestRest), longestRest)
	r.at[agency] = rest{time.Now().Add(wait*3/4 + rand.N(wait/4)), wait} // not all at once
}

func (r *rests) end(agency string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.at, agency)
}
