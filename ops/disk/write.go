package disk

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Write puts a file in place whole or not at all, also when the power goes in
// the middle: the text is on the disk before the name points to it.
func Write(path string, b []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path+".new", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = Rename(path+".new", path)
	}
	if err != nil {
		_ = os.Remove(path + ".new")
		return err
	}
	SyncDir(filepath.Dir(path))
	return nil
}

// Rename moves a file or folder. On Windows a virus scanner often still holds
// what was written a moment ago, and then the move is tried again for a while.
func Rename(from, to string) error {
	err := os.Rename(from, to)
	for end := time.Now().Add(30 * time.Second); err != nil && runtime.GOOS == "windows" && !errors.Is(err, fs.ErrNotExist) && time.Now().Before(end); {
		time.Sleep(100 * time.Millisecond)
		err = os.Rename(from, to)
	}
	return err
}

// SyncDir makes the names in a folder last. Windows has no such call and does it by itself.
func SyncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
