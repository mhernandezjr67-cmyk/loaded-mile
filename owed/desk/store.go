// Package desk keeps the letters to private plans: who approved one, when it
// went, what came back, and which day is the last. Package owed says what is
// owed; people decide and send.
package desk

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"loadedmile/owed"
)

// Entry is one line of the file. Nothing in it is ever changed.
type Entry struct {
	At       string         `json:"at"`
	By       string         `json:"by"`
	ItemID   string         `json:"item_id"`
	Case     *owed.Case     `json:"case,omitempty"`     // a claim as another part last told it
	Takeback *owed.Takeback `json:"takeback,omitempty"` // money a plan wants back, with what people found out
	Step     *Step          `json:"step,omitempty"`     // what a person did
}

// Step is what a person did with a letter.
type Step struct {
	Kind   string `json:"kind"` // approved, sent, answered, closed or reopened
	Date   string `json:"date"`
	Cents  int64  `json:"cents,omitempty"`  // approved: what the letter asks for; answered: what came
	Letter string `json:"letter,omitempty"` // approved: the letter as it goes out
	Note   string `json:"note,omitempty"`   // how it went, what the plan said, why it was closed
}

// Item is one claim or one takeback with everything that happened.
type Item struct {
	ItemID   string
	Case     *owed.Case
	Takeback *owed.Takeback
	History  []Entry
}

func (x *Item) Agency() string {
	if x.Takeback != nil {
		return x.Takeback.AgencyID
	}
	return x.Case.AgencyID
}

// last gives the newest step of a kind since the item was last opened again.
func (x *Item) last(kind string) *Step {
	for i := len(x.History) - 1; i >= 0; i-- {
		if s := x.History[i].Step; s != nil {
			if s.Kind == "reopened" {
				return nil
			}
			if s.Kind == kind {
				return s
			}
		}
	}
	return nil
}

// ErrStep marks an entry that does not fit. ErrBusy says somebody was faster.
var ErrStep, ErrBusy = errors.New("refused"), errors.New("somebody else changed this meanwhile; look at it as it is now")

// Store keeps the entries in one file and the items in memory.
type Store struct {
	mu    sync.Mutex
	dir   string
	now   func() time.Time
	table *owed.Table
	items map[string]*Item
}

// Open reads the file. A last line that a crash cut short is dropped.
func Open(dir string, table *owed.Table, now func() time.Time) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, now: now, table: table, items: map[string]*Item{}}
	raw, err := os.ReadFile(s.file())
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if n := bytes.LastIndexByte(raw, '\n') + 1; n < len(raw) {
		if err := os.Truncate(s.file(), int64(n)); err != nil {
			return nil, err
		}
		raw = raw[:n]
	}
	for i, l := range bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n")) {
		if len(l) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(l, &e); err != nil || e.ItemID == "" || s.items[e.ItemID] == nil && e.Case == nil && e.Takeback == nil {
			return nil, fmt.Errorf("entries.jsonl line %d is damaged: %v", i+1, err)
		}
		s.apply(e)
	}
	return s, nil
}

func (s *Store) file() string { return filepath.Join(s.dir, "entries.jsonl") }

func (s *Store) apply(e Entry) {
	x := s.items[e.ItemID]
	if x == nil {
		x = &Item{ItemID: e.ItemID}
		s.items[e.ItemID] = x
	}
	if e.Case != nil {
		x.Case = e.Case
	}
	if e.Takeback != nil {
		x.Takeback = e.Takeback
	}
	x.History = append(x.History, e)
}

// save writes entries to the disk, and only then do they count.
func (s *Store) save(list []Entry) error {
	if len(list) == 0 {
		return nil
	}
	var b bytes.Buffer
	for i := range list {
		list[i].At = s.now().UTC().Format(time.RFC3339)
		l, err := json.Marshal(list[i])
		if err != nil {
			return err
		}
		b.Write(append(l, '\n'))
	}
	f, err := os.OpenFile(s.file(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	at, err := f.Seek(0, 2)
	if err != nil {
		f.Close()
		return err
	}
	if _, err = f.Write(b.Bytes()); err == nil {
		err = f.Sync()
	}
	if err != nil {
		err = errors.Join(err, f.Truncate(at)) // half a line would hide the next one
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	for _, e := range list {
		s.apply(e)
	}
	return nil
}

func id(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return hex.EncodeToString(h[:8])
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// TakeCases keeps the claims a plan owes money on, and what became of those that
// are here already. The same list can come every day: only news is written down.
func (s *Store) TakeCases(by string, cases []owed.Case, results []owed.Result) error {
	owes := map[[3]string]bool{}
	for _, r := range results {
		owes[[3]string{r.AgencyID, r.ClaimID, r.TripID}] = r.Result == "owed"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []Entry
	for _, c := range cases {
		now, judged := owes[[3]string{c.AgencyID, c.ClaimID, c.TripID}]
		k := "d-" + id(c.AgencyID, c.ClaimID, c.TripID, c.PayerID)
		if x := s.items[k]; !judged || x == nil && !now || x != nil && same(x.Case, c) {
			continue
		}
		list = append(list, Entry{By: by, ItemID: k, Case: &c})
	}
	return s.save(list)
}

// TakeTakebacks keeps money that plans took or want back. What people found out,
// such as the day of the letter, is never lost to a newer list from the books.
func (s *Store) TakeTakebacks(by string, takebacks []owed.Takeback) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []Entry
	for _, t := range takebacks {
		k := takebackID(&t)
		if x := s.items[k]; x != nil {
			n := *x.Takeback
			n.PayerName, n.Cents, n.Taken = t.PayerName, t.Cents, cmp.Or(t.Taken, n.Taken)
			if t.PlanKind != "unknown" {
				n.PlanKind = t.PlanKind
			}
			if t.Notice != "" && n.Notice == "" {
				n.Notice, n.NoNotice = t.Notice, false
			}
			if same(x.Takeback, n) {
				continue
			}
			if x.last("closed") != nil && x.Takeback.Taken == "" && n.Taken != "" {
				list = append(list, Entry{By: by, ItemID: k, Step: &Step{Kind: "reopened", Date: s.today(), Note: "The plan kept the money back."}})
			}
			t = n
		}
		if _, err := t.Judge(s.today()); err != nil {
			continue // the caller was told
		}
		list = append(list, Entry{By: by, ItemID: k, Takeback: &t})
	}
	return s.save(list)
}

func takebackID(t *owed.Takeback) string {
	return "t-" + id(t.AgencyID, t.ClaimID, t.PayerID, t.MoneyCame)
}

var texas = func() *time.Location {
	z, err := time.LoadLocation("America/Chicago")
	if err != nil {
		panic(err) // the time zones are built in
	}
	return z
}()

func (s *Store) today() string { return s.now().In(texas).Format(time.DateOnly) }

// change writes what a person did. seen is how long the history was on the page
// they acted on.
func (s *Store) change(by, itemID string, seen int, make func(*Item, *View) (*Entry, error)) error {
	if by == "" {
		return fmt.Errorf("%w: give your name", ErrStep)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	x := s.items[itemID]
	if x == nil {
		return fmt.Errorf("%w: there is no such letter", ErrStep)
	}
	if len(x.History) != seen {
		return ErrBusy
	}
	e, err := make(x, s.view(x))
	if err != nil {
		return err
	}
	e.By, e.ItemID = by, itemID
	return s.save([]Entry{*e})
}

// DoStep records a step, if it can come next.
func (s *Store) DoStep(by, itemID string, seen int, st Step) error {
	return s.change(by, itemID, seen, func(x *Item, v *View) (*Entry, error) {
		no := func(say string) (*Entry, error) { return nil, fmt.Errorf("%w: %s", ErrStep, say) }
		today := s.today()
		if d, err := time.Parse(time.DateOnly, st.Date); err != nil || d.Year() < 2000 {
			return no("the date must be written like 2026-12-30")
		}
		if st.Date > today {
			return no("the date is in the future")
		}
		approved, sent := x.last("approved"), x.last("sent")
		if v.Status == "closed" && st.Kind != "reopened" {
			return no("it is closed; open it again first")
		}
		switch st.Kind {
		case "approved":
			if v.Status != "decide" || v.Letter == "" {
				return no("there is no letter to approve now")
			}
			st.Cents, st.Date = v.Cents, today
			_, body, ok := strings.Cut(v.Letter, "\n\n") // the first line says that it is a draft
			if !ok || !strings.HasPrefix(v.Letter, "DRAFT") {
				return no("the draft cannot be read")
			}
			day, _ := time.Parse(time.DateOnly, today)
			st.Letter = day.Format("January 2, 2006") + "\n\n" + strings.TrimSpace(body) + "\n\n" + by + "\nfor " + v.AgencyID + "\n"
		case "sent":
			if v.Status != "send" {
				return no("only an approved letter can be sent")
			}
			if st.Date < approved.Date {
				return no("it cannot go out before it was approved")
			}
			if st.Note == "" {
				return no("say how it went: the fax number, the plan's page or the tracking number")
			}
		case "answered":
			if sent == nil {
				return no("no letter was sent")
			}
			if st.Date < sent.Date {
				return no("the answer cannot come before the letter went")
			}
			if st.Note == "" || st.Cents < 0 {
				return no("say what the plan answered")
			}
		case "closed":
			if st.Note == "" {
				return no("say why it is closed")
			}
		case "reopened":
			if v.Status != "closed" {
				return no("it is not closed")
			}
			if st.Note == "" {
				return no("say why it is opened again")
			}
		default:
			return no("there is no such step")
		}
		return &Entry{Step: &st}, nil
	})
}

// Learn records what a person found out about a takeback.
func (s *Store) Learn(by, itemID string, seen int, fill func(*owed.Takeback) error) error {
	return s.change(by, itemID, seen, func(x *Item, _ *View) (*Entry, error) {
		if x.Takeback == nil {
			return nil, fmt.Errorf("%w: this is no takeback", ErrStep)
		}
		t := *x.Takeback
		if err := fill(&t); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStep, err)
		}
		if takebackID(&t) != itemID {
			return nil, fmt.Errorf("%w: the claim, the plan and the day the money came say which takeback it is, and cannot be changed", ErrStep)
		}
		if _, err := t.Judge(s.today()); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStep, err)
		}
		return &Entry{Takeback: &t}, nil
	})
}

// Add puts a new takeback on the desk, such as a letter that came in the mail.
func (s *Store) Add(by string, t owed.Takeback) (string, error) {
	if by == "" {
		return "", fmt.Errorf("%w: give your name", ErrStep)
	}
	if _, err := t.Judge(s.today()); err != nil {
		return "", fmt.Errorf("%w: %v", ErrStep, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := takebackID(&t)
	if s.items[k] != nil {
		return k, fmt.Errorf("%w: this takeback is here already", ErrStep)
	}
	return k, s.save([]Entry{{By: by, ItemID: k, Takeback: &t}})
}

// Get gives one item as it stands today.
func (s *Store) Get(itemID string) *View {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x := s.items[itemID]; x != nil {
		return s.view(x)
	}
	return nil
}

// All gives every item a reader may see: what is due first at the top.
func (s *Store) All(may func(agency string) bool) (list []*View) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.items {
		if may(x.Agency()) {
			list = append(list, s.view(x))
		}
	}
	slices.SortFunc(list, func(a, b *View) int {
		return cmp.Or(cmp.Compare(cmp.Or(a.DueDate, "9999"), cmp.Or(b.DueDate, "9999")), cmp.Compare(b.Cents, a.Cents), cmp.Compare(a.ItemID, b.ItemID))
	})
	return list
}
