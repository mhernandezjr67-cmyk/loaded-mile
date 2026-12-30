package flow

// KeepPanics makes Step behave like a killed process in tests.
func KeepPanics() func() { keepPanics = true; return func() { keepPanics = false } }

// FreezeAfterLease runs f once, right after a worker saves its lease.
func FreezeAfterLease(f func()) {
	afterLease = func() { afterLease = func() {}; f() }
}
