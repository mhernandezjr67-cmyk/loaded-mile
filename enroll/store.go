package enroll

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// ErrVersion means somebody else saved the record first.
var ErrVersion = errors.New("the record has changed since you read it; read it again and make your change there")

// ErrRecord means the record itself has mistakes in it.
var ErrRecord = errors.New("the record was not saved")

// Store keeps every version of every record, each on its own line of one file.
type Store struct {
	mu   sync.Mutex
	file *os.File
	size int64
	now  func() time.Time
	last map[string]*Record
}

type entry struct {
	SavedAt string  `json:"saved_at"`
	Record  *Record `json:"record"`
}

// Open reads the file in dir. A last line cut short by a crash was never
// confirmed to anyone, so it is dropped; any other damage stops the start.
func Open(dir string, now func() time.Time) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "records.jsonl"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	s := &Store{file: f, now: now, last: map[string]*Record{}}
	if err := s.load(); err != nil {
		f.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	b, err := io.ReadAll(s.file)
	if err != nil {
		return err
	}
	for n := 1; ; n++ {
		line, rest, whole := bytes.Cut(b, []byte("\n"))
		if !whole {
			break
		}
		var e entry
		if err := strict(line, &e); err != nil || e.Record == nil {
			return fmt.Errorf("records.jsonl line %d is damaged; restore it from a backup", n)
		}
		if err := e.Record.Validate(); err != nil {
			return fmt.Errorf("records.jsonl line %d: %w", n, err)
		}
		old := s.last[e.Record.AgencyID]
		if want := 1; old != nil && e.Record.Version != old.Version+1 || old == nil && e.Record.Version != want {
			return fmt.Errorf("records.jsonl line %d is out of order; restore it from a backup", n)
		}
		s.last[e.Record.AgencyID] = e.Record
		s.size += int64(len(line)) + 1
		b = rest
	}
	return s.file.Truncate(s.size)
}

func strict(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("there is something after the JSON")
	}
	return nil
}

// Get gives the newest record of an agency, or nil. It must not be changed.
func (s *Store) Get(agency string) *Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last[agency]
}

// Save keeps a new version. r.Version must be the version it was made from,
// or 0 for a new agency.
func (s *Store) Save(r Record) (*Record, error) {
	if err := r.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	have := 0
	if old := s.last[r.AgencyID]; old != nil {
		have = old.Version
	}
	if r.Version != have {
		return nil, ErrVersion
	}
	r.Version++
	b, err := json.Marshal(entry{s.now().UTC().Format(time.RFC3339), &r})
	if err != nil {
		return nil, err
	}
	b = append(b, '\n')
	_, err = s.file.WriteAt(b, s.size)
	if err = errors.Join(err, s.file.Sync()); err != nil {
		return nil, errors.Join(err, s.file.Truncate(s.size))
	}
	s.size += int64(len(b))
	s.last[r.AgencyID] = &r
	return &r, nil
}

// Agencies lists the agencies on file.
func (s *Store) Agencies() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.last))
}

// Close lets go of the file.
func (s *Store) Close() error { return s.file.Close() }
