package proc

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Memory is how much memory a program holds, in bytes. ok is false when it cannot be told.
func Memory(pid int) (n int64, ok bool) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	if err != nil {
		return 0, false
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return 0, false
	}
	pages, err := strconv.ParseInt(f[1], 10, 64)
	return pages * int64(os.Getpagesize()), err == nil
}

// AllMemory is what this computer has, or what its container may use if that is less. 0 means unknown.
func AllMemory() int64 {
	var all int64
	b, _ := os.ReadFile("/proc/meminfo")
	for l := range bytes.Lines(b) {
		if f := strings.Fields(string(l)); len(f) >= 2 && f[0] == "MemTotal:" {
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			all = kb << 10
		}
	}
	for _, file := range []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"} {
		b, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil && n > 0 && (all == 0 || n < all) {
			all = n
		}
	}
	return all
}

// FirstToGo asks Linux to end this program before others when memory runs out,
// so that a greedy part never takes the database with it.
func FirstToGo(pid int) {
	_ = os.WriteFile(fmt.Sprintf("/proc/%d/oom_score_adj", pid), []byte("500"), 0o600)
}
