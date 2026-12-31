package proc

import (
	"bytes"
	"fmt"
	"os"
	"strings"
)

// Is reports whether a process number belongs to a living program whose name
// begins like that. After a power cut the number in an old file can belong to
// something else, or to a program that has ended.
func Is(pid int, name string) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return !os.IsNotExist(err)
	}
	open, shut := bytes.IndexByte(b, '('), bytes.LastIndexByte(b, ')')
	if open < 0 || shut < open || len(b) < shut+3 {
		return true // nobody knows, so nothing is done to it
	}
	return strings.HasPrefix(string(b[open+1:shut]), name) && b[shut+2] != 'Z' && b[shut+2] != 'X'
}
