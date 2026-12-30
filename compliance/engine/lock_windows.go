//go:build windows

package engine

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockFile waits for the lock. The system frees it even if the program crashes.
func lockFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, new(windows.Overlapped))
}
