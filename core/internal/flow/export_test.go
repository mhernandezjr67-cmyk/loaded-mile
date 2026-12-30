package flow

// KeepPanics makes Step behave like a killed process in tests.
func KeepPanics() func() { keepPanics = true; return func() { keepPanics = false } }
