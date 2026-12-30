// Package proc starts and stops programs the same way on Linux, macOS and Windows.
package proc

import (
	"os"
	"os/exec"
	"time"
)

// Stop asks a program to finish, then ends it and everything it started.
// exited must close when the program has been waited for.
func Stop(cmd *exec.Cmd, exited <-chan struct{}, grace time.Duration) {
	if cmd.Process == nil {
		return
	}
	select {
	case <-exited:
		return
	default:
	}
	_ = polite(cmd)
	select {
	case <-exited:
		return
	case <-time.After(grace):
	}
	Kill(cmd)
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
	}
}

// Exists says whether a file is there and not empty.
func Exists(p string) bool { st, err := os.Stat(p); return err == nil && st.Size() > 0 }
