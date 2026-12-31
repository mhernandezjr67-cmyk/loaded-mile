// Package books keeps what was brought in, one numbered version for each time.
// A version never changes once it is written. Going live points at a new one and
// undoing points back, so an undo is exact and takes a moment.
package books

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"loadedmile/migrate/internal/load"
)

// Source is a file the data came from.
type Source struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// Manifest describes one version.
type Manifest struct {
	Version int               `json:"version"`
	MadeOn  string            `json:"made_on"`
	Sources []Source          `json:"sources"` // what was read
	Answers string            `json:"answers"` // fingerprint of the approved columns and decisions
	Files   map[string]string `json:"files"`   // our files and their SHA-256
	Counts  map[string]int    `json:"counts"`
}

// Write puts a version into dir, which must not exist yet.
func Write(dir string, res *load.Result, m Manifest) (*Manifest, error) {
	tmp := dir + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return nil, err
	}
	m.Files, m.Counts = map[string]string{}, map[string]int{}
	one := func(name string, n int, each func(int) any) error {
		f, err := os.OpenFile(filepath.Join(tmp, name+".jsonl"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		h := sha256.New()
		w := bufio.NewWriterSize(io.MultiWriter(f, h), 1<<20)
		e := json.NewEncoder(w)
		e.SetEscapeHTML(false)
		for i := 0; i < n; i++ {
			if err := e.Encode(each(i)); err != nil {
				f.Close()
				return err
			}
		}
		if err := errors.Join(w.Flush(), f.Sync(), f.Close()); err != nil {
			return err
		}
		m.Files[name+".jsonl"], m.Counts[name] = hex.EncodeToString(h.Sum(nil)), n
		return nil
	}
	err := errors.Join(
		one("patients", len(res.Patients), func(i int) any { return res.Patients[i] }),
		one("trips", len(res.Trips), func(i int) any { return res.Trips[i] }),
		one("claims", len(res.Claims), func(i int) any { return res.Claims[i] }),
		one("payments", len(res.Payments), func(i int) any { return res.Payments[i] }),
		one("notes", len(res.Notes), func(i int) any { return res.Notes[i] }),
		one("problems", len(res.Problems), func(i int) any { return res.Problems[i] }),
		one("pairs", len(res.Pairs), func(i int) any { return res.Pairs[i] }),
		one("ids", 1, func(int) any { return res.IDs }))
	if err != nil {
		return nil, err
	}
	if err := WriteJSON(filepath.Join(tmp, "manifest.json"), m); err != nil {
		return nil, err
	}
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	return &m, os.Rename(tmp, dir)
}

// WriteJSON replaces a file in one step, so a crash leaves the old or the new one.
func WriteJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	_, e1 := f.Write(append(b, '\n'))
	if err := errors.Join(e1, f.Sync(), f.Close()); err != nil {
		os.Remove(f.Name())
		return err
	}
	return os.Rename(f.Name(), path)
}

// ReadJSON reads one. A missing file leaves v as it is and is no error.
func ReadJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return nil
}

// Data is one version read back from the disk.
type Data struct {
	Manifest Manifest
	load.Records
	Problems []load.Problem
	Pairs    []load.Pair
	IDs      map[string]string
}

// Read reads a version and refuses it when any file is not as it was written.
func Read(dir string) (*Data, error) {
	d := &Data{IDs: map[string]string{}}
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &d.Manifest); err != nil {
		return nil, fmt.Errorf("manifest.json: %w", err)
	}
	rows := func(name string, each func(*json.Decoder) error) error {
		b, err := os.ReadFile(filepath.Join(dir, name+".jsonl"))
		if err != nil {
			return err
		}
		h := sha256.Sum256(b)
		if hex.EncodeToString(h[:]) != d.Manifest.Files[name+".jsonl"] {
			return fmt.Errorf("%s.jsonl was changed after it was written", name)
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		for dec.More() {
			if err := each(dec); err != nil {
				return fmt.Errorf("%s.jsonl: %w", name, err)
			}
		}
		return nil
	}
	err = errors.Join(
		rows("patients", func(x *json.Decoder) error { return into(x, &d.Patients) }),
		rows("trips", func(x *json.Decoder) error { return into(x, &d.Trips) }),
		rows("claims", func(x *json.Decoder) error { return into(x, &d.Claims) }),
		rows("payments", func(x *json.Decoder) error { return into(x, &d.Payments) }),
		rows("notes", func(x *json.Decoder) error { return into(x, &d.Notes) }),
		rows("problems", func(x *json.Decoder) error { return into(x, &d.Problems) }),
		rows("pairs", func(x *json.Decoder) error { return into(x, &d.Pairs) }),
		rows("ids", func(x *json.Decoder) error { return x.Decode(&d.IDs) }))
	if err != nil {
		return nil, err
	}
	return d, nil
}

func into[T any](d *json.Decoder, to *[]T) error {
	var v T
	if err := d.Decode(&v); err != nil {
		return err
	}
	*to = append(*to, v)
	return nil
}

// Check reads every byte of a version and compares it with the manifest.
func Check(dir string) error {
	var m Manifest
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	for n, want := range m.Files {
		f, err := os.Open(filepath.Join(dir, n))
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return err
		}
		if hex.EncodeToString(h.Sum(nil)) != want {
			return fmt.Errorf("%s was changed after it was written", n)
		}
	}
	return nil
}

// Shelf is the folder with every version, the pointer to the live one, and the log.
type Shelf struct{ Dir string }

func (s Shelf) at(n int) string { return filepath.Join(s.Dir, fmt.Sprintf("v%05d", n)) }

// Live is the live version's number, or 0 when nothing is live.
func (s Shelf) Live() (int, error) {
	b, err := os.ReadFile(filepath.Join(s.Dir, "live"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, fmt.Errorf("the live marker is damaged: %q", b)
	}
	return n, nil
}

// Read opens a version.
func (s Shelf) Read(n int) (*Data, error) { return Read(s.at(n)) }

// Check verifies a version.
func (s Shelf) Check(n int) error { return Check(s.at(n)) }

// Event is one line of the log. Each carries the fingerprint of the one before,
// so a line can not be changed or taken out without it showing.
type Event struct {
	No     int    `json:"no"`
	At     string `json:"at"`
	What   string `json:"what"` // went_live, undone, finished_side_by_side
	Person string `json:"person"`
	From   int    `json:"from_version"`
	To     int    `json:"to_version"`
	Note   string `json:"note"`
	Before string `json:"before"`
	Hash   string `json:"hash"`
}

func (e Event) sum() string {
	e.Hash = ""
	b, _ := json.Marshal(e)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Log reads the log and checks its chain.
func (s Shelf) Log() ([]Event, error) {
	b, err := os.ReadFile(filepath.Join(s.Dir, "log.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return []Event{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Event{}
	before := ""
	for i, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		var e Event
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			return nil, fmt.Errorf("line %d of the log is damaged", i+1)
		}
		if e.Before != before || e.Hash != e.sum() || e.No != i+1 {
			return nil, fmt.Errorf("line %d of the log was changed", i+1)
		}
		before = e.Hash
		out = append(out, e)
	}
	return out, nil
}

// point writes the log line first, then moves the live marker. If the program
// stops in between, Repair finishes the job from the log.
func (s Shelf) point(e Event) error {
	log, err := s.Log()
	if err != nil {
		return err
	}
	e.No = len(log) + 1
	if len(log) > 0 {
		e.Before = log[len(log)-1].Hash
	}
	e.Hash = e.sum()
	b, _ := json.Marshal(e)
	f, err := os.OpenFile(filepath.Join(s.Dir, "log.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, e1 := f.Write(append(b, '\n'))
	if err := errors.Join(e1, f.Sync(), f.Close()); err != nil {
		return err
	}
	return s.mark(e.To)
}

func (s Shelf) mark(n int) error {
	f, err := os.CreateTemp(s.Dir, ".live-*")
	if err != nil {
		return err
	}
	_, e1 := fmt.Fprintln(f, n)
	if err := errors.Join(e1, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(s.Dir, "live"))
}

// Repair makes the live marker agree with the log after a crash, and drops a
// last log line that was only half written.
func (s Shelf) Repair() error {
	p := filepath.Join(s.Dir, "log.jsonl")
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(b) > 0 && b[len(b)-1] != '\n' {
		if err := os.Truncate(p, int64(bytes.LastIndexByte(b, '\n')+1)); err != nil {
			return err
		}
	}
	log, err := s.Log()
	if err != nil || len(log) == 0 {
		return err
	}
	n, err := s.Live()
	if want := log[len(log)-1].To; err != nil || n != want {
		return s.mark(want)
	}
	return nil
}

// Next is the number the next version gets. Numbers are never used twice.
func (s Shelf) Next() (int, error) {
	ds, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, d := range ds {
		if v, err := strconv.Atoi(strings.TrimPrefix(d.Name(), "v")); err == nil && strings.HasPrefix(d.Name(), "v") {
			n = max(n, v)
		}
	}
	return n + 1, nil
}

// GoLive moves a practiced version onto the shelf and points at it.
func (s Shelf) GoLive(practice, person, at, note string) (int, error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return 0, err
	}
	if err := Check(practice); err != nil {
		return 0, err
	}
	n, err := s.Next()
	if err != nil {
		return 0, err
	}
	from, err := s.Live()
	if err != nil {
		return 0, err
	}
	var m Manifest
	if err := ReadJSON(filepath.Join(practice, "manifest.json"), &m); err != nil {
		return 0, err
	}
	m.Version = n
	tmp := s.at(n) + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return 0, err
	}
	if err := os.CopyFS(tmp, os.DirFS(practice)); err != nil {
		return 0, err
	}
	if err := WriteJSON(filepath.Join(tmp, "manifest.json"), m); err != nil {
		return 0, err
	}
	if err := Check(tmp); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, s.at(n)); err != nil {
		return 0, err
	}
	return n, s.point(Event{At: at, What: "went_live", Person: person, From: from, To: n, Note: note})
}

// Undo points back at the version before the live one, after checking that every
// byte of it is as it was.
func (s Shelf) Undo(person, at, note string) (from, to int, err error) {
	log, err := s.Log()
	if err != nil {
		return 0, 0, err
	}
	from, err = s.Live()
	if err != nil {
		return 0, 0, err
	}
	if from == 0 {
		return 0, 0, errors.New("nothing is live, so there is nothing to undo")
	}
	for i := len(log) - 1; i >= 0; i-- {
		if log[i].What == "went_live" && log[i].To == from {
			to = log[i].From
			break
		}
	}
	if to > 0 {
		if err := s.Check(to); err != nil {
			return from, to, fmt.Errorf("the version before can not be used: %w", err)
		}
	}
	return from, to, s.point(Event{At: at, What: "undone", Person: person, From: from, To: to, Note: note})
}

// Note adds a line to the log that moves nothing.
func (s Shelf) Note(what, person, at, note string) error {
	n, err := s.Live()
	if err != nil {
		return err
	}
	return s.point(Event{At: at, What: what, Person: person, From: n, To: n, Note: note})
}
