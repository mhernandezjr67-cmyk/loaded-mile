package desk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// journal is a file with one change on each line. Lines are only ever added.
type journal struct{ f *os.File }

func openJournal(path string) (*journal, []Change, error) {
	if path == "" {
		return &journal{}, nil, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	out, good := []Change{}, 0
	for good < len(b) {
		end := bytes.IndexByte(b[good:], '\n')
		if end < 0 {
			break // the power went out in the middle of the last line: it was never confirmed
		}
		var c Change
		if err := json.Unmarshal(b[good:good+end], &c); err != nil {
			f.Close()
			return nil, nil, fmt.Errorf("%s, line %d cannot be read: %w", path, len(out)+1, err)
		}
		out = append(out, c)
		good += end + 1
	}
	if err := f.Truncate(int64(good)); err != nil {
		f.Close()
		return nil, nil, err
	}
	if _, err := f.Seek(int64(good), 0); err != nil {
		f.Close()
		return nil, nil, err
	}
	return &journal{f}, out, nil
}

// add writes a change and waits until the disk has it.
func (j *journal) add(c Change) error {
	if j.f == nil {
		return nil
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	at, err := j.f.Seek(0, 1)
	if err != nil {
		return err
	}
	if _, err = j.f.Write(append(b, '\n')); err == nil {
		err = j.f.Sync()
	}
	if err != nil { // leave no half line behind
		j.f.Truncate(at)
		j.f.Seek(at, 0)
	}
	return err
}

func (j *journal) close() error {
	if j.f == nil {
		return nil
	}
	return j.f.Close()
}
