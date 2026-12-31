//go:build !linux

package proc

// Is reports whether a process number belongs to a living program of that name. Here it is not known, so the answer is yes.
func Is(int, string) bool { return true }
