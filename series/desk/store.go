// Package desk remembers the patients who ride again and again, takes their rides
// from dispatch, and shows people what to do for them.
package desk

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"loadedmile/series"
)

// ErrEntry means the entry itself is wrong. Nothing was saved.
var ErrEntry = errors.New("not saved")

// Entry is one thing somebody wrote down. A later entry with the same ID takes
// the place of an earlier one; both stay in the file.
type Entry struct {
	At        string          `json:"at"`
	By        string          `json:"by"`
	Kind      string          `json:"kind"` // agency, patient, ride, certification, record or request
	AgencyID  string          `json:"agency_id"`
	PatientID string          `json:"patient_id,omitempty"`
	Data      json.RawMessage `json:"data"`
}

type key struct{ agency, patient string }

// Store keeps every entry in one file, on disk before anybody is told it is saved.
type Store struct {
	mu       sync.Mutex
	file     *os.File
	size     int64
	now      func() time.Time
	agencies map[string]series.Agency
	cases    map[key]*series.Case
	history  map[key][]Entry      // without the rides
	where    map[[2]string]string // agency and trip to patient
}

// Open reads the file in dir. A last line cut short by a crash was never
// confirmed, so it is dropped. Any other damage stops the start.
func Open(dir string, now func() time.Time) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "entries.jsonl"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	s := &Store{file: f, now: now, agencies: map[string]series.Agency{}, cases: map[key]*series.Case{}, history: map[key][]Entry{}, where: map[[2]string]string{}}
	b, err := io.ReadAll(f)
	for n := 1; err == nil; n++ {
		line, rest, whole := bytes.Cut(b, []byte("\n"))
		if !whole {
			err = f.Truncate(s.size)
			break
		}
		var e Entry
		if bad := strict(line, &e); bad != nil {
			err = fmt.Errorf("entries.jsonl line %d is damaged; restore it from a backup", n)
		} else if x, bad := s.change(e); bad != nil {
			err = fmt.Errorf("entries.jsonl line %d: %w", n, bad)
		} else {
			x()
		}
		s.size += int64(len(line)) + 1
		b = rest
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return s, nil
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

func put[T any](list []T, x T, id func(T) string) []T {
	list = slices.Clone(list)
	for i := range list {
		if id(list[i]) == id(x) {
			list[i] = x
			return list
		}
	}
	return append(list, x)
}

// change checks an entry against what is known and returns the step that makes
// it so. Nothing changes before that step is taken.
func (s *Store) change(e Entry) (func(), error) {
	bad := func(f string, a ...any) (func(), error) {
		return nil, fmt.Errorf("%w: "+f, append([]any{ErrEntry}, a...)...)
	}
	if strings.TrimSpace(e.By) == "" {
		return bad("nobody's name is on it")
	}
	if e.AgencyID == "" {
		return bad("agency_id is empty")
	}
	if e.Kind == "agency" {
		var a series.Agency
		if err := strict(e.Data, &a); err != nil {
			return bad("%v", err)
		}
		if a.AgencyID != e.AgencyID {
			return bad("the agency_id inside is another one")
		}
		return func() { s.agencies[a.AgencyID] = a }, nil
	}
	if e.PatientID == "" {
		return bad("patient_id is empty")
	}
	k := key{e.AgencyID, e.PatientID}
	old := s.cases[k]
	if old == nil {
		old = &series.Case{Patient: series.Patient{PatientID: e.PatientID}}
	}
	c := *old
	trip := ""
	var err error
	switch e.Kind {
	case "patient":
		c.Patient = series.Patient{}
		if err = strict(e.Data, &c.Patient); err == nil && c.Patient.PatientID != e.PatientID {
			err = errors.New("the patient_id inside is another one")
		}
	case "ride":
		var x series.Ride
		err = strict(e.Data, &x)
		if has := s.where[[2]string{e.AgencyID, x.TripID}]; err == nil && has != "" && has != e.PatientID && x.Status != "cancelled" {
			for _, r := range s.cases[key{e.AgencyID, has}].Rides {
				if r.TripID == x.TripID && r.Status != "cancelled" {
					err = fmt.Errorf("trip %s belongs to patient %s", x.TripID, has)
				}
			}
		}
		c.Rides, trip = put(c.Rides, x, func(r series.Ride) string { return r.TripID }), x.TripID
	case "certification":
		var x series.Certification
		err = strict(e.Data, &x)
		c.Certifications = put(c.Certifications, x, func(r series.Certification) string { return r.DocumentID })
	case "record":
		var x series.Record
		err = strict(e.Data, &x)
		c.Records = put(c.Records, x, func(r series.Record) string { return r.DocumentID })
	case "request":
		var x series.Request
		err = strict(e.Data, &x)
		c.Requests = put(c.Requests, x, func(r series.Request) string { return r.RequestID })
	default:
		return bad("kind must be agency, patient, ride, certification, record or request")
	}
	if err != nil {
		return bad("%v", err)
	}
	check := c
	check.Agency.AgencyID = e.AgencyID
	// A ride can be done on the day it is written down and no later.
	if err := check.Validate(cmp.Or(lastDay(c.Rides), "2000-01-01")); err != nil {
		return bad("%v", err)
	}
	return func() {
		s.cases[k] = &c
		if trip != "" {
			s.where[[2]string{e.AgencyID, trip}] = e.PatientID
		} else {
			s.history[k] = append(s.history[k], e)
		}
	}, nil
}

func lastDay(rides []series.Ride) (last string) {
	for _, r := range rides {
		last = max(last, r.ServiceDate)
	}
	return last
}

// Save writes entries down, all of them or none.
func (s *Store) Save(list ...Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save(list)
}

func (s *Store) save(list []Entry) error {
	if len(list) == 0 {
		return nil
	}
	today := s.today()
	at := s.now().UTC().Format(time.RFC3339)
	// Entries of one call may build on each other, so they are tried on a copy.
	try := &Store{agencies: s.agencies, cases: map[key]*series.Case{}, history: map[key][]Entry{}, where: map[[2]string]string{}}
	try.agencies = map[string]series.Agency{}
	for k, v := range s.cases {
		try.cases[k] = v
	}
	for k, v := range s.where {
		try.where[k] = v
	}
	var out bytes.Buffer
	var steps []Entry
	for _, e := range list {
		e.At = at
		if e.Kind == "ride" {
			var r series.Ride
			if json.Unmarshal(e.Data, &r) == nil && r.Status == "done" && r.ServiceDate > today {
				return fmt.Errorf("%w: ride %s is done, and still to come", ErrEntry, r.TripID)
			}
		}
		do, err := try.change(e)
		if err != nil {
			return err
		}
		do()
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		out.Write(b)
		out.WriteByte('\n')
		steps = append(steps, e)
	}
	_, err := s.file.WriteAt(out.Bytes(), s.size)
	if err = errors.Join(err, s.file.Sync()); err != nil {
		return errors.Join(err, s.file.Truncate(s.size))
	}
	s.size += int64(out.Len())
	for _, e := range steps {
		do, err := s.change(e)
		if err != nil {
			return err // cannot happen: it was tried just now
		}
		do()
	}
	return nil
}

var texas = func() *time.Location {
	z, err := time.LoadLocation("America/Chicago")
	if err != nil {
		panic(err) // the time zones are built in
	}
	return z
}()

func (s *Store) today() string { return s.now().In(texas).Format(time.DateOnly) }

// Agency gives what is known about an agency.
func (s *Store) Agency(id string) series.Agency {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agencies[id]
	a.AgencyID = id
	return a
}

// Case gives one patient, with the history of what people wrote down.
func (s *Store) Case(agency, patient string) (*series.Case, []Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key{agency, patient}
	if s.cases[k] == nil {
		return nil, nil
	}
	c := s.whole(k)
	return &c, slices.Clone(s.history[k])
}

func (s *Store) whole(k key) series.Case {
	c := *s.cases[k]
	c.Agency = s.agencies[k.agency]
	c.Agency.AgencyID = k.agency
	return c
}

// Batch gives every patient of one agency, or of all when it is empty.
func (s *Store) Batch(agency string) series.Batch {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := series.Batch{AsOf: s.today(), Cases: []series.Case{}}
	for k := range s.cases {
		if agency == "" || k.agency == agency {
			b.Cases = append(b.Cases, s.whole(k))
		}
	}
	slices.SortFunc(b.Cases, func(a, b series.Case) int {
		return cmp.Or(cmp.Compare(a.Agency.AgencyID, b.Agency.AgencyID), cmp.Compare(a.Patient.PatientID, b.Patient.PatientID))
	})
	return b
}

// Patient finds whose trip it is.
func (s *Store) Patient(agency, trip string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.where[[2]string{agency, trip}]
}

// Agencies lists the agencies that have patients or facts here.
func (s *Store) Agencies() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := map[string]bool{}
	for id := range s.agencies {
		seen[id] = true
	}
	for k := range s.cases {
		seen[k.agency] = true
	}
	out := []string{}
	for id := range seen {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// Close lets go of the file.
func (s *Store) Close() error { return s.file.Close() }
