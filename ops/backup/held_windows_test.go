package backup

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

// A part that holds a lock file open must not stop the backup of its folder.
func TestCopyWithALockedFile(t *testing.T) {
	from, to := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	put := func(name, text string) *os.File {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(from, name), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
		return f
	}
	put("book.txt", "kept").Close()
	lock := put("lock", "")
	defer lock.Close()
	hold := func(f *os.File) {
		t.Helper()
		var at syscall.Overlapped
		if ok, _, err := syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx").Call(f.Fd(), 3, 0, 0xffffffff, 0xffffffff, uintptr(unsafe.Pointer(&at))); ok == 0 {
			t.Fatal(err)
		}
	}
	hold(lock)
	if err := CopyFolder(context.Background(), from, to); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(to, "book.txt")); err != nil || string(b) != "kept" {
		t.Errorf("%q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(to, "lock")); err != nil {
		t.Error(err)
	}
	// One with something in it is a different matter: leaving that out would lose data without a word.
	full := put("full", "words")
	defer full.Close()
	hold(full)
	if err := CopyFolder(context.Background(), from, filepath.Join(t.TempDir(), "again")); err == nil {
		t.Error("a file that could not be read was left out silently")
	}
}
