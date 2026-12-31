package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"loadedmile/app/parts"
)

var (
	errNoSuch = errors.New("there is no such notice")
	errOld    = errors.New("somebody else changed this meanwhile. Look at it again")
)

// notReady names what is still missing or wrong.
type notReady struct{ list []string }

func (n *notReady) Error() string { return strings.Join(n.list, " ") }

// Slip is one trip to the bank: the checks that went in together. The bank shows
// one sum, and the slip says which checks it was.
type Slip struct {
	ID       string   `json:"slip_id"`
	AgencyID string   `json:"agency_id"`
	Date     string   `json:"date"`
	Cents    int64    `json:"amount_cents"`
	Notices  []string `json:"notice_ids"`
	Checks   []string `json:"check_numbers"`
	By       string   `json:"made_by"`
	On       string   `json:"made_on"`
}

// Desk holds the notices, on disk as one file that is always whole.
type Desk struct {
	dir   string
	set   func() (*parts.Setup, error)
	books Books
	now   func() time.Time

	mu   sync.Mutex
	data struct {
		Count   int       `json:"count"` // numbers given to notices, slips and files so far
		Notices []*Notice `json:"notices"`
		Slips   []*Slip   `json:"slips"`
	}
}

func openDesk(dir string) (*Desk, error) {
	d := &Desk{dir: dir, now: time.Now}
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0o700); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(d.path())
	if errors.Is(err, os.ErrNotExist) {
		return d, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &d.data)
	}
	if err != nil {
		return nil, fmt.Errorf("%s cannot be read, and nothing starts on a guess: %w", d.path(), err)
	}
	return d, nil
}

func (d *Desk) path() string { return filepath.Join(d.dir, "notices.json") }

// replace puts a whole new file in place of an old one, or leaves the old one.
func replace(path string, raw []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) //nolint:errcheck // it is gone when all went well
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// write runs f on the data and saves it. When either fails nothing has changed.
func (d *Desk) write(f func() error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	before, err := json.Marshal(d.data)
	if err != nil {
		return err
	}
	if err = f(); err == nil {
		var raw []byte
		if raw, err = json.MarshalIndent(d.data, "", " "); err == nil {
			err = replace(d.path(), raw)
		}
	}
	if err != nil {
		d.data.Notices, d.data.Slips = nil, nil
		if e := json.Unmarshal(before, &d.data); e != nil {
			panic(e) // what was marshaled a moment ago
		}
	}
	return err
}

func (d *Desk) find(id string) *Notice {
	if i := slices.IndexFunc(d.data.Notices, func(n *Notice) bool { return n.ID == id }); i >= 0 {
		return d.data.Notices[i]
	}
	return nil
}

func clone[T any](v *T) *T {
	raw, _ := json.Marshal(v) //nolint:errcheck // our own plain types
	out := new(T)
	json.Unmarshal(raw, out) //nolint:errcheck // the same bytes
	return out
}

// Get gives a copy of a notice, or nil.
func (d *Desk) Get(id string) *Notice {
	d.mu.Lock()
	defer d.mu.Unlock()
	if n := d.find(id); n != nil {
		return clone(n)
	}
	return nil
}

// List gives copies, the newest first.
func (d *Desk) List(may func(agency string) bool) (notices []*Notice, slips []*Slip) {
	d.mu.Lock()
	defer d.mu.Unlock()
	notices, slips = []*Notice{}, []*Slip{}
	for _, n := range slices.Backward(d.data.Notices) {
		if may(n.AgencyID) {
			notices = append(notices, clone(n))
		}
	}
	for _, s := range slices.Backward(d.data.Slips) {
		if may(s.AgencyID) {
			slips = append(slips, clone(s))
		}
	}
	return
}

func (d *Desk) agency(id string) (*parts.Agency, error) {
	set, err := d.set()
	if err != nil {
		return nil, err
	}
	for i := range set.Agencies {
		if set.Agencies[i].AgencyID == id {
			return &set.Agencies[i], nil
		}
	}
	return nil, &notReady{[]string{"There is no such agency."}}
}

func payerOf(a *parts.Agency, id string) *parts.Payer {
	for i := range a.Payers {
		if a.Payers[i].PayerID == id {
			return &a.Payers[i]
		}
	}
	return nil
}

func (d *Desk) today(a *parts.Agency) string {
	z, err := time.LoadLocation(a.Timezone)
	if err != nil || a.Timezone == "" {
		z = time.UTC
	}
	return d.now().In(z).Format(time.DateOnly)
}

// same finds a notice about the same check.
func (d *Desk) same(n *Notice) *Notice {
	if n.Kind == "no_money" {
		return nil
	}
	for _, x := range d.data.Notices {
		if x.ID != n.ID && x.Status != "cancelled" && x.Kind != "no_money" && x.AgencyID == n.AgencyID && x.PayerID == n.PayerID && x.Number == n.Number {
			return x
		}
	}
	return nil
}

func clean(n *Notice) {
	n.Number = strings.ToUpper(strings.ReplaceAll(n.Number, " ", ""))
	if n.Kind == "no_money" {
		n.Number = ""
	}
	if n.Entries == nil {
		n.Entries = []Entry{}
	}
	if n.Others == nil {
		n.Others = []Other{}
	}
	for i := range n.Entries {
		e := &n.Entries[i]
		e.PayerClaim = strings.TrimSpace(e.PayerClaim)
		for j := range e.Lines {
			if e.Lines[j].Why == nil {
				e.Lines[j].Why = []Why{}
			}
			for k := range e.Lines[j].Why {
				w := &e.Lines[j].Why[k]
				if w.Code = strings.ToUpper(strings.ReplaceAll(w.Code, " ", "")); w.Kind != "code" {
					w.Code = ""
				}
			}
		}
	}
}

// Start opens a notice. Only its head has to be right.
func (d *Desk) Start(n Notice, by string) (*Notice, error) {
	a, err := d.agency(n.AgencyID)
	if err != nil {
		return nil, err
	}
	clean(&n)
	bad := n.head(d.today(a))
	if payerOf(a, n.PayerID) == nil {
		bad = append(bad, "Say which payer sent it.")
	}
	if by == "" {
		bad = append(bad, "Say who you are.")
	}
	if len(bad) > 0 {
		return nil, &notReady{bad}
	}
	n.Status, n.By, n.On, n.Version = "draft", by, d.now().UTC().Format(time.RFC3339), 1
	n.DoneBy, n.DoneOn, n.File, n.Slip, n.Fixes, n.FixedBy = "", "", "", "", "", ""
	err = d.write(func() error {
		if x := d.same(&n); x != nil {
			return &notReady{[]string{fmt.Sprintf("Number %s of this payer is entered already, on notice %s.", n.Number, x.ID)}}
		}
		if n.Doc != "" && slices.ContainsFunc(d.data.Notices, func(x *Notice) bool { return x.Doc == n.Doc && x.Status != "cancelled" }) {
			return &notReady{[]string{"This scan has a notice already."}}
		}
		d.data.Count++
		n.ID = fmt.Sprintf("PN%06d", d.data.Count)
		d.data.Notices = append(d.data.Notices, clone(&n))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &n, nil
}

// Save replaces what a draft says. It may still be wrong; Trouble says how.
func (d *Desk) Save(n Notice) (*Notice, error) {
	clean(&n)
	var out *Notice
	err := d.write(func() error {
		x := d.find(n.ID)
		switch {
		case x == nil:
			return errNoSuch
		case x.Status != "draft":
			return &notReady{[]string{"This notice is finished. Put it right with a new one."}}
		case x.Version != n.Version:
			return errOld
		}
		if x.Fixes == "" { // to put a notice right, the check stays what it is
			x.Kind, x.Number, x.Date, x.Total = n.Kind, n.Number, n.Date, n.Total
			if y := d.same(x); y != nil {
				return &notReady{[]string{fmt.Sprintf("Number %s of this payer is entered already, on notice %s.", x.Number, y.ID)}}
			}
			x.Entries = n.Entries
		} else { // what is taken back is what went out, and stays that
			x.Entries = slices.DeleteFunc(x.Entries, func(e Entry) bool { return !e.Back })
			for _, e := range n.Entries {
				if !e.Back {
					x.Entries = append(x.Entries, e)
				}
			}
		}
		x.Others = n.Others
		x.Version++
		out = clone(x)
		return nil
	})
	return out, err
}

func (d *Desk) claims(ctx context.Context, n *Notice) (map[string]*Claim, error) {
	numbers := []string{}
	for _, e := range n.Entries {
		numbers = append(numbers, e.ClaimID)
	}
	for _, o := range n.Others {
		if o.ClaimID != "" {
			numbers = append(numbers, o.ClaimID)
		}
	}
	out := map[string]*Claim{}
	if len(numbers) == 0 {
		return out, nil
	}
	slices.Sort(numbers)
	numbers = slices.Compact(numbers)
	for part := range slices.Chunk(numbers, 50) {
		list, err := d.books.Claims(ctx, n.AgencyID, n.PayerID, part, "")
		if err != nil {
			return nil, err
		}
		for i := range list {
			out[list[i].ID] = &list[i]
		}
	}
	return out, nil
}

// Trouble says what keeps a draft from being finished, and gives its claims.
func (d *Desk) Trouble(ctx context.Context, n *Notice) ([]string, map[string]*Claim, error) {
	a, err := d.agency(n.AgencyID)
	if err != nil {
		return nil, nil, err
	}
	claims, err := d.claims(ctx, n)
	if err != nil {
		return nil, nil, err
	}
	return n.trouble(claims, d.today(a)), claims, nil
}

// Finish writes the payment file. After that the notice does not change.
func (d *Desk) Finish(ctx context.Context, id string, version int, by string) (*Notice, error) {
	n := d.Get(id)
	if n == nil {
		return nil, errNoSuch
	}
	if by == "" {
		return nil, &notReady{[]string{"Say who you are."}}
	}
	if n.Status == "done" && n.Version == version+1 && n.DoneBy == by { // pressed twice, or the answer was lost
		return n, nil
	}
	bad, claims, err := d.Trouble(ctx, n)
	if err != nil {
		return nil, err
	}
	if len(bad) > 0 {
		return nil, &notReady{bad}
	}
	a, err := d.agency(n.AgencyID)
	if err != nil {
		return nil, err
	}
	p := payerOf(a, n.PayerID)
	if p == nil || len(p.RemitIDs) == 0 || a.Billing.NPI == "" {
		return nil, &notReady{[]string{"The setup has no number for this payer's payment files (remit_ids), or none for the agency (npi)."}}
	}
	var out *Notice
	err = d.write(func() error {
		x := d.find(id)
		if x.Status != "draft" || x.Version != version || n.Version != version {
			return errOld
		}
		d.data.Count++
		now := d.now()
		x.Status, x.DoneBy, x.DoneOn, x.File = "done", by, now.UTC().Format(time.RFC3339), fmt.Sprintf("835_PAPER_%s_%s.835", x.AgencyID, x.ID)
		x.Version++
		if x.Fixes != "" {
			y := d.find(x.Fixes)
			if y.FixedBy != "" {
				return &notReady{[]string{fmt.Sprintf("Notice %s has put it right already.", y.FixedBy)}}
			}
			y.FixedBy = x.ID
		}
		text := file835(x, claims, Party{p.Name, p.RemitIDs[0]}, Party{a.Billing.Name, a.Billing.NPI}, d.data.Count, now)
		// The file first. When saving fails after it, the file lies there under the
		// number of a draft, is not listed, and is written again the next time.
		if err := replace(filepath.Join(d.dir, "files", x.File), []byte(text)); err != nil {
			return err
		}
		out = clone(x)
		return nil
	})
	return out, err
}

// Cancel drops a draft. The check may then be entered again.
func (d *Desk) Cancel(id string, version int) error {
	return d.write(func() error {
		x := d.find(id)
		switch {
		case x == nil:
			return errNoSuch
		case x.Status != "draft":
			return &notReady{[]string{"This notice is finished. Put it right with a new one."}}
		case x.Version != version:
			return errOld
		}
		x.Status = "cancelled"
		x.Version++
		return nil
	})
}

// Fix opens a notice that takes back everything a finished one said, with a copy of
// it beside that to put right. The check stays the same, so the new one adds up to nothing.
func (d *Desk) Fix(id, by string) (*Notice, error) {
	if by == "" {
		return nil, &notReady{[]string{"Say who you are."}}
	}
	var out *Notice
	err := d.write(func() error {
		x := d.find(id)
		if x == nil {
			return errNoSuch
		}
		if x.Status != "done" || x.FixedBy != "" {
			return &notReady{[]string{"Only a finished notice can be put right, and only once. After that, put the new one right."}}
		}
		if i := slices.IndexFunc(d.data.Notices, func(y *Notice) bool { return y.Fixes == id && y.Status == "draft" }); i >= 0 {
			out = clone(d.data.Notices[i])
			return nil
		}
		d.data.Count++
		y := &Notice{ID: fmt.Sprintf("PN%06d", d.data.Count), Version: 1, AgencyID: x.AgencyID, PayerID: x.PayerID, Kind: "no_money", Date: x.Date, Entries: []Entry{}, Others: []Other{}, Status: "draft", Fixes: id, By: by, On: d.now().UTC().Format(time.RFC3339)}
		c := clone(x)
		for _, back := range []bool{true, false} {
			for _, e := range c.Entries {
				if e.Back { // what it took back stays taken back
					continue
				}
				e := *clone(&e)
				e.Back, e.Again = back, false
				y.Entries = append(y.Entries, e)
			}
		}
		d.data.Notices = append(d.data.Notices, y)
		out = clone(y)
		return nil
	})
	return out, err
}

// Bank makes a slip for checks that go to the bank together.
func (d *Desk) Bank(agency, date string, ids []string, by string) (*Slip, error) {
	a, err := d.agency(agency)
	if err != nil {
		return nil, err
	}
	if by == "" || !isDay(date) || date > d.today(a) || len(ids) == 0 {
		return nil, &notReady{[]string{"Pick the checks, and give the day they went to the bank and your name."}}
	}
	s := &Slip{AgencyID: agency, Date: date, Notices: slices.Compact(slices.Sorted(slices.Values(ids))), Checks: []string{}, By: by, On: d.now().UTC().Format(time.RFC3339)}
	err = d.write(func() error {
		d.data.Count++
		s.ID = fmt.Sprintf("DS%06d", d.data.Count)
		for _, id := range s.Notices {
			n := d.find(id)
			if n == nil || n.AgencyID != agency || n.Kind != "check" || n.Status == "cancelled" {
				return &notReady{[]string{fmt.Sprintf("%s is no check of this agency.", id)}}
			}
			if n.Slip != "" {
				return &notReady{[]string{fmt.Sprintf("Check %s went to the bank already, on slip %s.", n.Number, n.Slip)}}
			}
			n.Slip = s.ID
			s.Cents, s.Checks = s.Cents+n.Total, append(s.Checks, n.Number)
		}
		d.data.Slips = append(d.data.Slips, clone(s))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}
