package room

import (
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// Store is the output folder.
type Store struct {
	Dir string
	mu  sync.Mutex
	idx index
}

type index struct {
	Files map[string][]string `json:"files"` // file fingerprint to its documents
	Keys  map[string]string   `json:"keys"`  // what a paper says to its document
}

func OpenStore(dir string) (*Store, error) {
	s := &Store{Dir: dir, idx: index{Files: map[string][]string{}, Keys: map[string]string{}}}
	for _, d := range []string{"clear", "review", "handled", "replies", "pages"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &s.idx)
	}
	return s, err
}

// write replaces a file in one step, so a reader never sees half of it.
func write(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return write(path, append(b, '\n'))
}

var docID = regexp.MustCompile(`^d-[0-9a-f]{12}-\d{1,3}$`)

func (s *Store) Put(d *Document) error {
	if err := writeJSON(filepath.Join(s.Dir, d.Status, d.DocID+".json"), d); err != nil {
		return err
	}
	for _, o := range []string{"clear", "review", "handled"} {
		if o != d.Status {
			if err := os.Remove(filepath.Join(s.Dir, o, d.DocID+".json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func (s *Store) Get(id string) (*Document, error) {
	if !docID.MatchString(id) {
		return nil, fs.ErrNotExist
	}
	for _, st := range []string{"review", "clear", "handled"} {
		b, err := os.ReadFile(filepath.Join(s.Dir, st, id+".json"))
		if err == nil {
			d := &Document{}
			return d, json.Unmarshal(b, d)
		}
	}
	return nil, fs.ErrNotExist
}

func (s *Store) List(status string) ([]*Document, error) {
	out := []*Document{}
	for _, st := range []string{"review", "clear", "handled"} {
		if status != "" && status != st {
			continue
		}
		es, err := os.ReadDir(filepath.Join(s.Dir, st))
		if err != nil {
			return nil, err
		}
		for _, e := range es {
			id, ok := strings.CutSuffix(e.Name(), ".json")
			if !ok || !docID.MatchString(id) {
				continue
			}
			if d, err := s.Get(id); err == nil {
				out = append(out, d)
			}
		}
	}
	return out, nil
}

func (s *Store) page(name string, g *image.Gray) error {
	f, err := os.OpenFile(filepath.Join(s.Dir, "pages", name), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = jpeg.Encode(f, g, &jpeg.Options{Quality: 72})
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

func (s *Store) saveIndex() error { return writeJSON(filepath.Join(s.Dir, "index.json"), s.idx) }

func (s *Store) log(in Intake) error {
	f, err := os.OpenFile(filepath.Join(s.Dir, "intake.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(in)
	_, err = f.Write(append(b, '\n'))
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}
