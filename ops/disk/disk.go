// Package disk watches how much room is left and keeps some in reserve.
package disk

import (
	"io/fs"
	"os"
	"path/filepath"
)

// Room is how much space the software may still use.
type Room struct {
	Used  int64 `json:"used"`  // bytes in our folder
	Limit int64 `json:"limit"` // most we may use
	Free  int64 `json:"free"`  // what is left: the smaller of the limit and the disk itself
}

// Share is the free part, from 0 to 1.
func (r Room) Share() float64 {
	if r.Limit <= 0 {
		return 0
	}
	return max(0, float64(r.Free)/float64(r.Limit))
}

// Measure looks at one folder. limit 0 means the whole disk.
func Measure(dir string, limit int64) (Room, error) {
	total, free, err := space(dir)
	if err != nil {
		return Room{}, err
	}
	if limit <= 0 || limit > total {
		limit = total
	}
	used := Size(dir)
	return Room{Used: used, Limit: limit, Free: max(0, min(limit-used, free))}, nil
}

// Size adds up the files under dir. Files that vanish while it looks are skipped.
func Size(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // a file removed mid-walk is not a problem
		}
		if !d.IsDir() {
			if st, err := d.Info(); err == nil {
				n += st.Size()
			}
		}
		return nil
	})
	return n
}

// Reserve is a file that does nothing but take up space. When the disk fills,
// deleting it gives the database room to keep working until a person helps.
type Reserve struct {
	Path string
	Size int64
}

// Hold makes the reserve if it is not there and there is plenty of room.
func (r Reserve) Hold(room Room) error {
	if st, err := os.Stat(r.Path); err == nil && st.Size() == r.Size {
		return nil
	}
	if room.Free < 3*r.Size {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(r.Path), "reserve-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) //nolint:errcheck // gone already when all went well
	block := make([]byte, 1<<20)
	for i := range block {
		block[i] = byte(i*7 + i>>8) // real data, so the disk cannot pretend to store it
	}
	for left := r.Size; left > 0; left -= int64(len(block)) {
		if _, err := f.Write(block[:min(left, int64(len(block)))]); err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), r.Path)
}

// Release gives the space back. It reports whether there was any to give.
func (r Reserve) Release() bool { return os.Remove(r.Path) == nil }
