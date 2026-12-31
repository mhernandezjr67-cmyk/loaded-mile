package flow

import (
	"sync/atomic"
	"time"
)

// KeepPanics makes Step behave like a killed process in tests.
func KeepPanics() func() { keepPanics = true; return func() { keepPanics = false } }

// FreezeAfterLease runs f once, right after a worker saves its lease.
func FreezeAfterLease(f func()) {
	afterLease = func() { afterLease = func() {}; f() }
}

// ForgetOutages lets the worker try every service again at once.
func (s *Service) ForgetOutages() {
	s.down.mu.Lock()
	s.down.until = map[string]time.Time{}
	s.down.mu.Unlock()
}

// FreezeAfterWrite makes it look as if a sending worker froze right after n
// pieces of a request had left. When a real one wakes, its next write and its time
// limit race each other; here the write comes first. The result must be put back.
func FreezeAfterWrite(n int64, d time.Duration) (undo func()) {
	var left atomic.Int64
	left.Store(n)
	f := func() {
		if left.Add(-1) == 0 {
			oversleep.Store(int64(d))
		}
	}
	afterWrite.Store(&f)
	return func() { afterWrite.Store(nil); oversleep.Store(0) }
}
