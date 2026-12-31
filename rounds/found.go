package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Finding is one thing a person should know, for every trip it is about.
type Finding struct {
	ID       string   `json:"finding_id"`
	Errand   string   `json:"errand"`
	AgencyID string   `json:"agency_id"`
	Code     string   `json:"code"`
	Say      string   `json:"say"`
	Do       string   `json:"do"`
	Trips    []string `json:"trip_ids"`
	Cents    int64    `json:"amount_cents,omitempty"`
	Due      string   `json:"due_date,omitempty"`
	Papers   []Paper  `json:"drafts,omitempty"`
	First    string   `json:"first_seen"`
	Last     string   `json:"last_seen"`
	Done     *Done    `json:"done,omitempty"`
}

// Paper is a draft another part wrote about one trip.
type Paper struct {
	TripID string `json:"trip_id"`
	Text   string `json:"text"`
}

// Done is a person's word that it is dealt with. It counts until a new trip joins.
type Done struct {
	By   string `json:"by"`
	On   string `json:"on"`
	Note string `json:"note"`
}

func (f *Finding) id() string {
	h := sha256.Sum256([]byte(f.Errand + "\x00" + f.AgencyID + "\x00" + f.Code))
	return "fnd-" + hex.EncodeToString(h[:8])
}

// Visit is how one errand went the last time.
type Visit struct {
	Errand string `json:"errand"`
	At     string `json:"at"`
	Good   string `json:"last_good,omitempty"`
	Why    string `json:"why,omitempty"` // what went wrong; empty when it went well
	Told   string `json:"told,omitempty"`
	Fails  int    `json:"failures_in_a_row,omitempty"`
}

// Book is everything this program remembers. All of it can be found out again,
// except what people wrote.
type Book struct {
	mu     sync.Mutex
	dir    string
	Found  map[string]*Finding `json:"findings"`
	Visits map[string]*Visit   `json:"errands"`
}

func openBook(dir string) (*Book, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	b := &Book{dir: dir, Found: map[string]*Finding{}, Visits: map[string]*Visit{}}
	raw, err := os.ReadFile(filepath.Join(dir, "book.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, b); err != nil {
		return nil, fmt.Errorf("%s is damaged, and what people wrote is in it: %w", filepath.Join(dir, "book.json"), err)
	}
	return b, nil
}

// save writes the whole book or nothing.
func (b *Book) save() error {
	raw, err := json.MarshalIndent(b, "", " ")
	if err != nil {
		return err
	}
	to := filepath.Join(b.dir, "book.json")
	f, err := os.OpenFile(to+".new", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	_, err = w.Write(raw)
	err = errors.Join(err, w.Flush(), f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(to+".new", to)
}

// took puts what one errand found in the place of what it found before. A finding
// that is gone is gone, with one exception: keep says that this errand hears each
// thing only once, so older ones stay.
func (b *Book) took(errand string, found []Finding, told string, keep bool, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	at := now.UTC().Format(time.RFC3339)
	next := map[string]*Finding{}
	for id, f := range b.Found {
		if f.Errand != errand || keep {
			next[id] = f
		}
	}
	for _, f := range found {
		f.Errand = errand
		f.ID = f.id()
		slices.Sort(f.Trips)
		f.Trips = slices.Compact(f.Trips)
		f.First, f.Last = at, at
		if was := b.Found[f.ID]; was != nil {
			f.First = was.First
			if keep {
				f.Trips = append(f.Trips, was.Trips...)
				slices.Sort(f.Trips)
				f.Trips = slices.Compact(f.Trips)
			}
			if was.Done != nil && !slices.ContainsFunc(f.Trips, func(t string) bool { return !slices.Contains(was.Trips, t) }) {
				f.Done = was.Done
			}
		}
		next[f.ID] = &f
	}
	old, oldVisit := b.Found, b.Visits[errand]
	b.Found = next
	b.Visits[errand] = &Visit{Errand: errand, At: at, Good: at, Told: told}
	if err := b.save(); err != nil {
		b.Found, b.Visits[errand] = old, oldVisit
		return err
	}
	return nil
}

// failed writes down that an errand did not work. What it found before stays.
func (b *Book) failed(errand string, why error, now time.Time) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	v := b.Visits[errand]
	if v == nil {
		v = &Visit{Errand: errand}
		b.Visits[errand] = v
	}
	v.At, v.Why = now.UTC().Format(time.RFC3339), short(why.Error(), 600)
	v.Fails++
	b.save() //nolint:errcheck // the next visit writes it again
	return v.Fails
}

var errNoSuch = errors.New("there is no such finding")

func (b *Book) done(id string, d Done) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	f := b.Found[id]
	if f == nil {
		return errNoSuch
	}
	was := f.Done
	if f.Done = &d; d.By == "" {
		f.Done = nil
	}
	if err := b.save(); err != nil {
		f.Done = was
		return err
	}
	return nil
}

// list gives a copy, the most urgent first: with a date, then with money.
func (b *Book) list(agency string, all bool) ([]Finding, []Visit) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out, went := []Finding{}, []Visit{}
	for _, f := range b.Found {
		if (agency == "" || f.AgencyID == agency || f.AgencyID == "") && (all || f.Done == nil) {
			out = append(out, *f)
		}
	}
	due := func(f *Finding) string {
		if f.Due == "" {
			return "9999"
		}
		return f.Due
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := &out[i], &out[j]
		if due(a) != due(b) {
			return due(a) < due(b)
		}
		if a.Cents != b.Cents {
			return a.Cents > b.Cents
		}
		return a.ID < b.ID
	})
	for _, v := range b.Visits {
		went = append(went, *v)
	}
	sort.Slice(went, func(i, j int) bool { return went[i].Errand < went[j].Errand })
	return out, went
}

func short(s string, n int) string {
	s = strings.ToValidUTF8(strings.TrimSpace(s), "")
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}

// gather puts trips with the same trouble into one finding.
type gather struct {
	by    map[string]*Finding
	order []string
}

func (g *gather) add(agency, code, say, do, trip string) *Finding {
	if g.by == nil {
		g.by = map[string]*Finding{}
	}
	k := agency + "\x00" + code
	f := g.by[k]
	if f == nil {
		f = &Finding{AgencyID: agency, Code: code, Say: say, Do: do, Trips: []string{}}
		g.by[k], g.order = f, append(g.order, k)
	}
	if trip != "" {
		f.Trips = append(f.Trips, trip)
	}
	return f
}

func (f *Finding) by(day string) {
	if day != "" && (f.Due == "" || day < f.Due) {
		f.Due = day
	}
}

func (g *gather) all() []Finding {
	out := []Finding{}
	for _, k := range g.order {
		out = append(out, *g.by[k])
	}
	return out
}
