package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Book is the open data folder. Everything it knows is rebuilt from the log each
// time it opens, so the log is the only record and nothing can disagree with it.
type Book struct {
	dir     string
	log     *os.File
	lock    *os.File
	clock   func() time.Time
	last    Entry
	pending []byte
	s       *state
}

type claimKey struct{ agency, claim string }

type state struct {
	people       map[string]*Person
	settings     Settings
	staff        map[claimKey]*Staff // agency and staff ID
	staffLoaded  map[string]bool     // by agency
	staffByName  map[string]map[string]*Staff
	claims       map[claimKey]*ClaimState
	order        []*ClaimState
	near         map[string][]*ClaimState   // by trip, patient, crew and signature
	byTrip       map[claimKey][]*ClaimState // agency and trip ID
	approvals    map[string]*Approval
	overpayments map[string]*Overpayment
	lists        map[string]*ListInfo
	screens      map[claimKey]*Screen // agency and staff ID
	answers      map[string]*ScreenAnswer
	bills        map[claimKey]*billState // agency and bill ID
	samples      map[string]*Sample
	pooled       map[claimKey]bool // claims that were in some sample's pool
	cases        map[string]*Case
	disclosures  map[string]*Disclosure
	flags        map[string]*Flag
	count        map[string]int
}

func newState() *state {
	return &state{
		people: map[string]*Person{}, settings: defaultSettings(), staff: map[claimKey]*Staff{}, staffLoaded: map[string]bool{}, staffByName: map[string]map[string]*Staff{},
		claims: map[claimKey]*ClaimState{}, near: map[string][]*ClaimState{}, byTrip: map[claimKey][]*ClaimState{},
		approvals: map[string]*Approval{}, overpayments: map[string]*Overpayment{}, lists: map[string]*ListInfo{}, screens: map[claimKey]*Screen{},
		answers: map[string]*ScreenAnswer{}, bills: map[claimKey]*billState{}, samples: map[string]*Sample{}, pooled: map[claimKey]bool{}, cases: map[string]*Case{}, disclosures: map[string]*Disclosure{},
		flags: map[string]*Flag{}, count: map[string]int{},
	}
}

// Open waits for any other program using the folder, then reads the log. It
// refuses to work on a log that was changed.
func Open(dir string) (*Book, error) {
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0o700); err != nil {
		return nil, fmt.Errorf("the data folder could not be made: %w", err)
	}
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("the data folder could not be locked: %w", err)
	}
	b := &Book{dir: dir, lock: lock, clock: systemClock}
	if err = lockFile(lock); err == nil {
		b.log, err = os.OpenFile(filepath.Join(dir, logName), os.O_CREATE|os.O_RDWR, 0o600)
	}
	if err == nil {
		err = b.load()
	}
	if err != nil {
		_ = b.Close()
		return nil, err
	}
	return b, nil
}

func (b *Book) load() error {
	raw, err := os.ReadFile(filepath.Join(b.dir, logName))
	if err != nil {
		return fmt.Errorf("the log could not be read: %w", err)
	}
	b.s, b.pending = newState(), nil
	last, tail, err := readLog(raw, b.apply)
	if err != nil {
		return err
	}
	b.last = last
	end := int64(len(raw) - len(tail))
	if len(tail) > 0 {
		// Nobody was ever told this line was saved. Keep it, then carry on.
		file, err := putFile(b.dir, tail)
		if err != nil {
			return err
		}
		if err := b.log.Truncate(end); err != nil {
			return err
		}
		if _, err := b.log.Seek(end, 0); err != nil {
			return err
		}
		b.write(software, "unfinished_line_set_aside", ids{}, struct {
			File string `json:"file"`
		}{file})
		return b.commit()
	}
	_, err = b.log.Seek(end, 0)
	return err
}

func (b *Book) Close() error {
	var err error
	if b.log != nil {
		err = b.log.Close()
	}
	return errors.Join(err, b.lock.Close())
}

const software = "software:compliance"

type ids struct{ agency, trip, claim, ref string }

// write adds one entry in memory. commit puts them all on disk together.
func (b *Book) write(who, action string, id ids, data any) {
	e := Entry{Seq: b.last.Seq + 1, At: b.now(), Who: who, Action: action, AgencyID: id.agency, TripID: id.trip, ClaimID: id.claim, Ref: id.ref, Data: toJSON(data), Prev: b.last.Hash}
	b.pending = append(b.pending, e.seal()...)
	b.last = e
	if err := b.apply(e); err != nil {
		panic("a new log entry could not be read back: " + err.Error()) // the entry and its reader are both ours
	}
}

func (b *Book) commit() error {
	if len(b.pending) == 0 {
		return nil
	}
	if _, err := b.log.Write(b.pending); err != nil {
		return fmt.Errorf("the log could not be written: %w", err)
	}
	b.pending = nil
	if err := b.log.Sync(); err != nil {
		return fmt.Errorf("the log could not be saved: %w", err)
	}
	return nil
}

// do runs one action. It is saved whole, or it leaves no trace.
func do[T any](b *Book, f func() (T, error)) (T, error) {
	out, err := f()
	if err != nil {
		var none T
		if len(b.pending) > 0 {
			err = errors.Join(err, b.load())
		}
		return none, err
	}
	return out, b.commit()
}

func (b *Book) store(v any) (string, error) { return putFile(b.dir, toJSON(v)) }

func (b *Book) fetch(hash string, into any) error {
	raw, err := getFile(b.dir, hash)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

func (b *Book) next(kind string) string {
	return fmt.Sprintf("%s-%d", kind, b.s.count[kind]+1)
}

// apply is the only place state changes, both when an action runs and when the
// log is read back.
func (b *Book) apply(e Entry) error {
	put, ok := readers[e.Action]
	if !ok {
		return nil // a note for people, such as a refused sign-in
	}
	return put(b, e)
}

func reads[T any](f func(b *Book, e Entry, v *T)) func(*Book, Entry) error {
	return func(b *Book, e Entry) error {
		v := new(T)
		if err := json.Unmarshal(e.Data, v); err != nil {
			return fmt.Errorf("its %s record could not be read: %w", e.Action, err)
		}
		f(b, e, v)
		return nil
	}
}

type LogIn struct {
	AgencyID string `json:"agency_id,omitempty"`
	TripID   string `json:"trip_id,omitempty"`
	ClaimID  string `json:"claim_id,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Who      string `json:"who,omitempty"`
	Action   string `json:"action,omitempty"`
}

type LogOut struct {
	Entries []Entry `json:"entries"`
}

// Log returns the entries that match every field given.
func (b *Book) Log(in LogIn) (LogOut, error) {
	raw, err := os.ReadFile(filepath.Join(b.dir, logName))
	if err != nil {
		return LogOut{}, err
	}
	out := LogOut{[]Entry{}}
	same := func(want, got string) bool { return want == "" || want == got }
	_, _, err = readLog(raw, func(e Entry) error {
		if same(in.AgencyID, e.AgencyID) && same(in.TripID, e.TripID) && same(in.ClaimID, e.ClaimID) && same(in.Ref, e.Ref) && same(in.Who, e.Who) && same(in.Action, e.Action) {
			out.Entries = append(out.Entries, e)
		}
		return nil
	})
	return out, err
}

// Checkpoint returns the newest hash, to be kept away from this computer.
func (b *Book) Checkpoint(struct{}) (Checkpoint, error) {
	return Checkpoint{b.last.Seq, b.last.Hash, b.last.At}, nil
}
