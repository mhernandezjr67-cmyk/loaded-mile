//go:build !windows

package backup

// Only Windows keeps others from reading a locked file.
func heldByOther(error) bool { return false }
