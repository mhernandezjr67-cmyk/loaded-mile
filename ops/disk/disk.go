// Package disk watches how much room is left and keeps some in reserve.
package disk

import (
	"fmt"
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
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // a file removed mid-walk is not a problem
		}
		if !d.IsDir() {
			// Asked for by name: on Windows a folder listing shows an old size
			// for a file that is still open and growing.
			if st, err := os.Lstat(p); err == nil {
				n += st.Size()
			}
		}
		return nil
	})
	return n
}

// piece is how much of the reserve goes back at once. PostgreSQL needs 16 MB at
// a time for its journal, so a smaller piece would not help it.
const piece = 32 << 20

// Reserve is a few files that do nothing but take up space. When the disk is
// full, deleting one gives the database room to keep working until a person
// helps. They go one at a time, because whatever filled the disk may take the
// first ones too.
type Reserve struct {
	Path string // each file is this with a number after it
	Size int64
}

func (r Reserve) pieces() (paths []string, sizes []int64) {
	for left := r.Size; left > 0; left -= piece {
		paths = append(paths, fmt.Sprintf("%s.%d", r.Path, len(paths)+1))
		sizes = append(sizes, min(left, piece))
	}
	return paths, sizes
}

// Needed says whether the room is so small that a piece should go back.
func (r Reserve) Needed(room Room) bool { return room.Free < piece/2 }

// Left counts the pieces still held.
func (r Reserve) Left() (n int) {
	paths, _ := r.pieces()
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			n++
		}
	}
	return n
}

// Hold makes the pieces that are missing, if there is plenty of room.
func (r Reserve) Hold(room Room) error {
	paths, sizes := r.pieces()
	if r.Left() == len(paths) || room.Free < 3*r.Size {
		return nil
	}
	for i, p := range paths {
		if st, err := os.Stat(p); err == nil && st.Size() == sizes[i] {
			continue
		}
		if err := hold(p, sizes[i]); err != nil {
			return err
		}
	}
	return nil
}

func hold(path string, size int64) error {
	f, err := os.CreateTemp(filepath.Dir(path), "reserve-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) //nolint:errcheck // gone already when all went well
	block := make([]byte, 1<<20)
	for i := range block {
		block[i] = byte(i*7 + i>>8) // real data, so the disk cannot pretend to store it
	}
	for left := size; left > 0; left -= int64(len(block)) {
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
	return os.Rename(f.Name(), path)
}

// Release gives one piece back and says how big it was. 0 means none are left.
func (r Reserve) Release() int64 {
	paths, sizes := r.pieces()
	for i, p := range paths {
		if os.Remove(p) == nil {
			return sizes[i]
		}
	}
	return 0
}
