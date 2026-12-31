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
