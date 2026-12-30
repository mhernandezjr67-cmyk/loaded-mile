//go:build unix

package engine

import (
	"os"
	"syscall"
)

// lockFile waits for the lock. The system frees it even if the program crashes.
func lockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) } //nolint:gosec // a file number fits an int
