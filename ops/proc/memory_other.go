//go:build !linux && !windows

package proc

import (
	"os/exec"
	"strconv"
	"strings"
)

// Memory is how much memory a program holds, in bytes. ok is false when it cannot be told.
func Memory(pid int) (n int64, ok bool) {
	b, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, false
	}
	kb, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return kb << 10, err == nil
}

// AllMemory is what this computer has. 0 means unknown.
func AllMemory() int64 {
	b, err := exec.Command("sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
}

// FirstToGo has no meaning here.
func FirstToGo(int) {}
