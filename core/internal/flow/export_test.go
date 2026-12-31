package flow

import "time"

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
func FreezeAfterWrite(n int, d time.Duration) (undo func()) {
	afterWrite = func() {
		if n--; n == 0 {
			sendClock = func() time.Time { return time.Now().Add(d) }
		}
	}
	return func() { afterWrite, sendClock = func() {}, time.Now }
}
