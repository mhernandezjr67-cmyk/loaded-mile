package records

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

// Book is a Source kept in one file: the first line is About, and every line
// after it is one Trip. Another part can write the file and rename it into place.
type Book struct {
	path  string
	mu    sync.RWMutex
	about About
	where map[[2]string][2]int64 // agency_id and trip_id to offset and length
	mod   time.Time
}

// OpenBook reads a book file and checks every trip in it.
func OpenBook(path string) (*Book, error) {
	b := &Book{path: path}
	_, err := b.Refresh()
	return b, err
}

// Refresh reads the file again if it changed.
func (b *Book) Refresh() (changed bool, err error) {
	st, err := os.Stat(b.path)
	if err != nil {
		return false, err
	}
	b.mu.RLock()
	same := b.where != nil && st.ModTime().Equal(b.mod)
	b.mu.RUnlock()
	if same {
		return false, nil
	}
	var about About
	where := map[[2]string][2]int64{}
	err = b.lines(func(n int, at int64, line []byte) error {
		if n == 1 {
			return json.Unmarshal(line, &about)
		}
		var t Trip
		if err := json.Unmarshal(line, &t); err != nil {
			return err
		}
		k := [2]string{t.AgencyID, t.TripID}
		if _, twice := where[k]; twice {
			return fmt.Errorf("trip %s is here twice", t.TripID)
		}
		where[k] = [2]int64{at, int64(len(line))}
		return t.Check()
	})
	if err != nil {
		return false, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.about, b.where, b.mod = about, where, st.ModTime()
	return true, nil
}

func (b *Book) lines(f func(n int, at int64, line []byte) error) error {
	h, err := os.Open(b.path)
	if err != nil {
		return err
	}
	defer h.Close()
	r, at := bufio.NewReaderSize(h, 1<<20), int64(0)
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		if len(line) > 1 {
			if err := f(n, at, line); err != nil {
				return fmt.Errorf("%s, line %d: %w", b.path, n, err)
			}
		}
		at += int64(len(line))
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (b *Book) About() About {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.about
}

func (b *Book) Each(f func(Summary) error) error {
	return b.lines(func(n int, _ int64, line []byte) error {
		if n == 1 {
			return nil
		}
		var s Summary
		if err := json.Unmarshal(line, &s); err != nil {
			return err
		}
		return f(s)
	})
}

func (b *Book) Trip(agencyID, tripID string) (*Trip, error) {
	b.mu.RLock()
	at, ok := b.where[[2]string{agencyID, tripID}]
	b.mu.RUnlock()
	if !ok {
		return nil, ErrNotFound
	}
	h, err := os.Open(b.path)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	line := make([]byte, at[1])
	if _, err := h.ReadAt(line, at[0]); err != nil {
		return nil, err
	}
	t := &Trip{}
	if err := json.Unmarshal(line, t); err != nil {
		return nil, err
	}
	if t.AgencyID != agencyID || t.TripID != tripID {
		return nil, fmt.Errorf("%s changed while it was being read", b.path)
	}
	return t, nil
}

// Write saves any source as a book.
func Write(w io.Writer, src Source) error {
	out := bufio.NewWriterSize(w, 1<<20)
	e := json.NewEncoder(out)
	e.SetEscapeHTML(false)
	if err := e.Encode(src.About()); err != nil {
		return err
	}
	if err := src.Each(func(s Summary) error {
		t, err := src.Trip(s.AgencyID, s.TripID)
		if err != nil {
			return err
		}
		return e.Encode(t)
	}); err != nil {
		return err
	}
	return out.Flush()
}
