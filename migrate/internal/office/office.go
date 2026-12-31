// Package office runs a move from start to finish: read, map, practice, go live,
// undo, and compare the two systems while both run.
package office

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"

	"loadedmile/migrate/internal/books"
	"loadedmile/migrate/internal/columns"
	"loadedmile/migrate/internal/load"
	"loadedmile/migrate/internal/table"
	"loadedmile/migrate/internal/value"
)

// ErrInput is something the person can put right.
var ErrInput = errors.New("cannot do this")

func no(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// Settings of one move.
type Settings struct {
	Agencies    []columns.Agency `json:"agencies"`
	CutoverOn   string           `json:"cutover_on"`           // trips from this day on are billed by the new software
	CleanNeeded int              `json:"clean_days_to_finish"` // comparisons without a difference before side by side may end
	// ShareBy names the person who confirmed that the patient balances of the old
	// system are the payers' own copays, coinsurance and deductibles, and not the
	// difference between the price and what the payer allowed.
	ShareBy string            `json:"patient_share_confirmed_by"`
	NPI     map[string]string `json:"npi,omitempty"` // agency_id: NPI, for the list of claims already billed
}

// Accept is a named person taking responsibility for one kind of problem. It
// counts only while the number of problems and the amount are as they were shown.
type Accept struct {
	Kind   string `json:"kind"`
	Count  int    `json:"count"`
	Amount int64  `json:"amount_cents"`
	Person string `json:"person"`
	Date   string `json:"date"`
	Note   string `json:"note"`
}

// Same is an answer about two patient records.
type Same struct {
	PairID string `json:"pair_id"`
	Answer string `json:"answer"` // same or different
	// Right is the record_id of the record whose name and birth date stand on the insurance
	// card, when the two are written differently.
	Right  string `json:"right,omitempty"`
	Person string `json:"person"`
	Date   string `json:"date"`
}

// Decisions are all answers so far. They are used again at every later run.
type Decisions struct {
	Accepted []Accept `json:"accepted"`
	Pairs    []Same   `json:"pairs"`
}

// Office is one move. In holds the exports, Work everything we write.
type Office struct {
	In, Work string
	Today    string
	Now      func() string // a time stamp for the log

	mu     sync.Mutex
	unlock func()
}

// Open takes the work folder for this program alone and finishes what a crash
// may have left half done.
func Open(in, work, today string, now func() string) (*Office, error) {
	if err := os.MkdirAll(work, 0o700); err != nil {
		return nil, err
	}
	o := &Office{In: in, Work: work, Today: today, Now: now}
	l := filepath.Join(work, "in-use")
	for try := 0; ; try++ {
		f, err := os.OpenFile(l, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprint(f, os.Getpid())
			f.Close()
			break
		}
		b, _ := os.ReadFile(l)
		var pid int
		fmt.Sscan(string(b), &pid)
		if try > 0 || alive(pid) {
			return nil, no("another run is using %s (program %d)", work, pid)
		}
		os.Remove(l)
	}
	o.unlock = func() { os.Remove(l) }
	if err := o.shelf().Repair(); err != nil {
		o.Close()
		return nil, err
	}
	return o, nil
}

func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return runtime.GOOS == "windows" || p.Signal(syscall.Signal(0)) == nil
}

// Close lets go of the work folder.
func (o *Office) Close() { o.unlock() }

func (o *Office) file(n string) string { return filepath.Join(o.Work, n) }
func (o *Office) shelf() books.Shelf   { return books.Shelf{Dir: o.file("books")} }

// Settings reads the settings.
func (o *Office) Settings() (Settings, error) {
	s := Settings{Agencies: []columns.Agency{}, CleanNeeded: 5}
	err := books.ReadJSON(o.file("settings.json"), &s)
	return s, err
}

var idOK = func(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func isDate(s string) bool {
	d, _, err := value.Date(s, value.MonthFirst, "2099-12-31")
	return err == nil && d == s
}

// SaveSettings checks and keeps them.
func (o *Office) SaveSettings(s Settings) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(s.Agencies) == 0 {
		return no("name at least one agency")
	}
	seen := map[string]bool{}
	for _, a := range s.Agencies {
		if !idOK(a.AgencyID) || seen[a.AgencyID] {
			return no("agency_id %q must be 1 to 64 letters, digits, - or _, and used once", a.AgencyID)
		}
		seen[a.AgencyID] = true
	}
	if s.CutoverOn != "" && !isDate(s.CutoverOn) {
		return no("cutover_on must be a date written YYYY-MM-DD")
	}
	if s.CleanNeeded < 1 {
		return no("clean_days_to_finish must be 1 or more")
	}
	return books.WriteJSON(o.file("settings.json"), s)
}

// Decisions reads the answers so far.
func (o *Office) Decisions() (Decisions, error) {
	d := Decisions{Accepted: []Accept{}, Pairs: []Same{}}
	err := books.ReadJSON(o.file("decisions.json"), &d)
	return d, err
}

func (o *Office) book() (*columns.Book, error) {
	b, err := columns.Load(o.file("columns.json"))
	if err != nil {
		return nil, err
	}
	s, err := o.Settings()
	b.Agencies = s.Agencies
	return b, err
}

// Files is everything read from the exports.
type Files struct {
	Tables  []*table.Table
	Unread  map[string]string
	Sources []books.Source
	Totals  *books.Totals
}

const totalsName = "old-totals.json"

// read opens every file in a folder.
func read(dir string) (*Files, error) {
	names, err := table.Files(dir)
	if err != nil {
		return nil, err
	}
	f := &Files{Unread: map[string]string{}, Sources: []books.Source{}}
	type out struct {
		ts  []*table.Table
		src books.Source
		err error
	}
	outs := make([]out, len(names))
	var wg sync.WaitGroup
	slots := make(chan bool, max(1, runtime.NumCPU()))
	for i, n := range names {
		if n == totalsName {
			f.Totals = &books.Totals{}
			b, err := os.ReadFile(filepath.Join(dir, n))
			if err != nil {
				return nil, err
			}
			d := json.NewDecoder(strings.NewReader(string(b)))
			d.DisallowUnknownFields()
			if err := d.Decode(f.Totals); err != nil {
				return nil, no("%s: %v", totalsName, err)
			}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- true
			defer func() { <-slots }()
			p := filepath.Join(dir, filepath.FromSlash(n))
			o := &outs[i]
			if o.src, o.err = source(p, n); o.err == nil {
				o.ts, o.err = table.ReadFile(p, n)
			}
		}()
	}
	wg.Wait()
	for i, n := range names {
		if n == totalsName {
			continue
		}
		o := outs[i]
		if o.err != nil && !errors.Is(o.err, table.ErrFile) {
			return nil, fmt.Errorf("%s: %w", n, o.err)
		}
		if o.err != nil {
			f.Unread[n] = strings.TrimPrefix(o.err.Error(), table.ErrFile.Error()+": ")
		}
		f.Tables = append(f.Tables, o.ts...)
		f.Sources = append(f.Sources, o.src)
	}
	return f, nil
}

func source(p, n string) (books.Source, error) {
	f, err := os.Open(p)
	if err != nil {
		return books.Source{}, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	return books.Source{File: n, SHA256: hex.EncodeToString(h.Sum(nil)), Bytes: size}, err
}

// Plan is the answer to "what is in these files".
type Plan struct {
	Mappings []*columns.Mapping `json:"mappings"`
	Unread   map[string]string  `json:"unreadable"`
	Waiting  int                `json:"waiting"`
}

// Plan reads the files and works out the columns.
func (o *Office) Plan() (*Plan, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	f, err := read(o.In)
	if err != nil {
		return nil, err
	}
	return o.plan(f)
}

func (o *Office) plan(f *Files) (*Plan, error) {
	b, err := o.book()
	if err != nil {
		return nil, err
	}
	if len(b.Agencies) == 0 {
		return nil, no("name the agencies first")
	}
	p := &Plan{Mappings: b.Plan(f.Tables), Unread: f.Unread}
	for _, m := range p.Mappings {
		if m.Status == columns.Waiting {
			p.Waiting++
		}
	}
	return p, books.WriteJSON(o.file("columns.json"), b)
}

// Again works out one layout's columns for another kind of table.
func (o *Office) Again(layout, holds string) (*columns.Mapping, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	b, err := o.book()
	if err != nil {
		return nil, err
	}
	f, err := read(o.In)
	if err != nil {
		return nil, err
	}
	m, err := b.Again(layout, holds, f.Tables)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInput, err)
	}
	return m, books.WriteJSON(o.file("columns.json"), b)
}

// Columns returns the mappings from the last plan.
func (o *Office) Columns() (*columns.Book, error) { return o.book() }

// Approve settles one layout.
func (o *Office) Approve(a columns.Answer) (*columns.Mapping, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	b, err := o.book()
	if err != nil {
		return nil, err
	}
	m, err := b.Approve(a)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInput, err)
	}
	if m.Asking() {
		// A column became a date column just now. Its dates may be readable both ways, and
		// that is asked at once, not after the person has gone.
		// Without the files at hand the layout waits for the next plan, which asks.
		if f, err := read(o.In); o.In != "" && err == nil {
			b.Plan(f.Tables)
			m = b.Of(a.Layout)
		} else {
			b.Wait(a.Layout)
			m = b.Of(a.Layout)
		}
	}
	return m, books.WriteJSON(o.file("columns.json"), b)
}

// Report is the result of a practice run.
type Report struct {
	MadeOn   string         `json:"made_on"`
	Counts   map[string]int `json:"counts"`
	Dates    [2]string      `json:"trip_dates"`
	Proof    *books.Proof   `json:"proof"`
	Problems []load.Group   `json:"problems"`
	Totals   bool           `json:"has_old_totals"`
	Answers  string         `json:"answers"`
	Pairs    int            `json:"open_pairs"`
}

func (o *Office) answers() (string, error) {
	h := sha256.New()
	for _, n := range []string{"columns.json", "settings.json"} {
		b, err := os.ReadFile(o.file(n))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		h.Write(b)
	}
	d, err := o.Decisions()
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(d.Pairs) // accepting a problem changes no record
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (o *Office) build(f *Files, known map[string]string) (*load.Result, func(*table.Table) *columns.Mapping, error) {
	p, err := o.plan(f)
	if err != nil {
		return nil, nil, err
	}
	by := map[string]*columns.Mapping{}
	var open []string
	for _, m := range p.Mappings {
		by[m.Layout] = m
		if m.Status == columns.Waiting {
			open = append(open, strings.Join(m.Tables, ", "))
		}
	}
	if len(open) > 0 {
		return nil, nil, no("the columns of these are not approved yet: %s", strings.Join(open, "; "))
	}
	s, err := o.Settings()
	if err != nil {
		return nil, nil, err
	}
	d, err := o.Decisions()
	if err != nil {
		return nil, nil, err
	}
	said, right := map[string]string{}, map[string]string{}
	for _, x := range d.Pairs {
		said[x.PairID], right[x.PairID] = x.Answer, x.Right
	}
	mapping := func(t *table.Table) *columns.Mapping {
		if len(t.Columns) == 0 {
			return nil
		}
		return by[columns.LayoutOf(t)]
	}
	in := load.Input{Today: o.Today, Tables: f.Tables, Unread: f.Unread, Known: known, Mapping: mapping,
		Same:  func(a, b *load.Patient) string { return said[load.PairID(a, b)] },
		Right: func(a, b *load.Patient) string { return right[load.PairID(a, b)] }}
	if len(s.Agencies) == 1 {
		in.AgencyID = s.Agencies[0].AgencyID
	}
	return load.Build(in), mapping, nil
}

// Practice does everything going live does, into a folder of its own.
func (o *Office) Practice() (*Report, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	f, err := read(o.In)
	if err != nil {
		return nil, err
	}
	if len(f.Sources) == 0 {
		return nil, no("there are no files in %s", o.In)
	}
	// Ids given out before stay the same, also after an undo.
	known := map[string]string{}
	if err := books.ReadJSON(o.file("ids.json"), &known); err != nil {
		return nil, err
	}
	live, err := o.shelf().Live()
	if err != nil {
		return nil, err
	}
	res, mapping, err := o.build(f, known)
	if err != nil {
		return nil, err
	}
	if live > 0 {
		was, err := o.shelf().Read(live)
		if err != nil {
			return nil, err
		}
		gone(was, res)
	}
	ans, err := o.answers()
	if err != nil {
		return nil, err
	}
	dir := o.file("practice")
	if _, err := books.Write(dir, res, books.Manifest{MadeOn: o.Now(), Sources: f.Sources, Answers: ans}); err != nil {
		return nil, err
	}
	back, err := books.Read(dir)
	if err != nil {
		return nil, err
	}
	r := &Report{MadeOn: back.Manifest.MadeOn, Counts: back.Manifest.Counts, Dates: res.Dates, Proof: books.Prove(f.Tables, mapping, res, back, f.Totals), Problems: load.Groups(back.Problems), Totals: f.Totals != nil, Answers: ans}
	for _, p := range back.Pairs {
		if p.Answer == "" {
			r.Pairs++
		}
	}
	return r, books.WriteJSON(o.file("report.json"), r)
}

// gone lists what the live version has and this export does not.
func gone(was *books.Data, res *load.Result) {
	have := map[string]bool{}
	for _, x := range res.Patients {
		have["patient "+x.PatientID] = true
		for _, j := range x.Joined {
			have["patient "+j.PatientID] = true
		}
	}
	for _, x := range res.Trips {
		have["trip "+x.TripID] = true
	}
	for _, x := range res.Claims {
		have["claim "+x.ClaimID] = true
	}
	for _, x := range res.Payments {
		have["payment "+x.PaymentID] = true
	}
	add := func(what, id, no, text string, n int64) {
		if !have[what+" "+id] {
			res.Problems = append(res.Problems, load.Problem{ID: "gone_from_old_system-" + load.Hash(what+id), Kind: "gone_from_old_system", Record: no, Text: text, Amount: n})
		}
	}
	for _, x := range was.Patients {
		add("patient", x.PatientID, strings.Join(x.OldNumbers, ", "), "patient "+x.PatientID, 0)
	}
	for _, x := range was.Trips {
		add("trip", x.TripID, x.OldNumber, "trip "+x.TripID+" on "+x.Date, 0)
	}
	for _, x := range was.Claims {
		n := x.Charge
		if x.CopyOf != "" {
			n = 0
		}
		add("claim", x.ClaimID, x.OldNumber, "claim "+x.ClaimID+" for "+value.Money(x.Charge), n)
	}
	for _, x := range was.Payments {
		if x.Column != "opening" {
			add("payment", x.PaymentID, x.OldNumber, strings.ReplaceAll(x.Kind, "_", " ")+" "+x.PaymentID+" of "+value.Money(x.Amount), x.Amount)
		}
	}
}

// Report reads the last practice run's report, or nil.
func (o *Office) Report() (*Report, error) {
	r := &Report{}
	if err := books.ReadJSON(o.file("report.json"), r); err != nil || r.Proof == nil {
		return nil, err
	}
	return r, nil
}

// Blocker is one thing that keeps a move from going live.
type Blocker struct {
	What   string `json:"what"` // columns, practice, proof, no_old_totals, or a problem kind
	Text   string `json:"text"`
	Count  int    `json:"count"`
	Amount int64  `json:"amount_cents"`
	Accept bool   `json:"can_be_accepted"`
}

// NoTotals is the name for going live without the old system's own totals.
const NoTotals = "no_old_totals"

// Blockers lists what is still open.
func (o *Office) Blockers() ([]Blocker, error) {
	out := []Blocker{}
	b, err := o.book()
	if err != nil {
		return nil, err
	}
	n := 0
	for _, m := range b.Mappings {
		if m.Status == columns.Waiting {
			n++
		}
	}
	if n > 0 {
		out = append(out, Blocker{What: "columns", Text: "Layouts whose columns nobody has approved", Count: n})
	}
	r, err := o.Report()
	if err != nil {
		return nil, err
	}
	if r == nil {
		return append(out, Blocker{What: "practice", Text: "There has been no practice run", Count: 1}), nil
	}
	ans, err := o.answers()
	if err != nil {
		return nil, err
	}
	if ans != r.Answers {
		out = append(out, Blocker{What: "practice", Text: "Columns, settings or patient answers changed since the practice run. Run it again", Count: 1})
	}
	if !r.Proof.OK {
		out = append(out, Blocker{What: "proof", Text: "The proof does not hold. This can not be accepted, it has to be explained and fixed", Count: 1})
	}
	d, err := o.Decisions()
	if err != nil {
		return nil, err
	}
	ok := func(kind string, count int, amount int64) bool {
		for _, a := range d.Accepted {
			if a.Kind == kind && a.Count == count && a.Amount == amount {
				return true
			}
		}
		return false
	}
	if !r.Totals && !ok(NoTotals, 1, 0) {
		out = append(out, Blocker{What: NoTotals, Text: "There is no " + totalsName + " with the old system's own totals, so the files are only checked against themselves", Count: 1, Accept: true})
	}
	for _, g := range r.Problems {
		if g.Stops && !ok(g.Name, g.Count, g.Amount) {
			out = append(out, Blocker{What: g.Name, Text: g.Title, Count: g.Count, Amount: g.Amount, Accept: true})
		}
	}
	return out, nil
}

// Accept records that a person takes one kind of problem as it is.
func (o *Office) Accept(a Accept) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	a.Person = strings.TrimSpace(a.Person)
	if a.Person == "" || !isDate(a.Date) {
		return no("give the person's name and the date")
	}
	bs, err := o.Blockers()
	if err != nil {
		return err
	}
	for _, b := range bs {
		if b.What != a.Kind {
			continue
		}
		if !b.Accept {
			return no("%s can not be accepted", a.Kind)
		}
		if b.Count != a.Count || b.Amount != a.Amount {
			return no("%s now stands at %d and %s. Look again and repeat those numbers", a.Kind, b.Count, value.Money(b.Amount))
		}
		d, err := o.Decisions()
		if err != nil {
			return err
		}
		d.Accepted = append(d.Accepted, a)
		return books.WriteJSON(o.file("decisions.json"), d)
	}
	return no("%q is not open", a.Kind)
}

// SamePerson records an answer about two patient records. The next practice run uses it.
func (o *Office) SamePerson(s Same) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if strings.TrimSpace(s.Person) == "" || !isDate(s.Date) {
		return no("give the person's name and the date")
	}
	if s.Answer != "same" && s.Answer != "different" {
		return no("answer must be same or different")
	}
	ps, err := o.Pairs()
	if err != nil {
		return err
	}
	found := false
	for _, p := range ps {
		if p.ID == s.PairID {
			found = true
			if s.Right != "" && (s.Answer != "same" || s.Right != p.A.RecordID && s.Right != p.B.RecordID) {
				return no("right has to be the record_id of one of the two, and only with the answer same")
			}
		}
	}
	if !found {
		return no("there is no pair %q", s.PairID)
	}
	d, err := o.Decisions()
	if err != nil {
		return err
	}
	k := d.Pairs[:0]
	for _, x := range d.Pairs {
		if x.PairID != s.PairID {
			k = append(k, x)
		}
	}
	d.Pairs = append(k, s)
	return books.WriteJSON(o.file("decisions.json"), d)
}

func lines[T any](path string) ([]T, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return []T{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := []T{}
	d := json.NewDecoder(f)
	for d.More() {
		var v T
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Pairs lists the possible duplicate patients of the last practice run, with the
// answers given since.
func (o *Office) Pairs() ([]load.Pair, error) {
	ps, err := lines[load.Pair](filepath.Join(o.file("practice"), "pairs.jsonl"))
	if err != nil {
		return nil, err
	}
	d, err := o.Decisions()
	if err != nil {
		return nil, err
	}
	for i := range ps {
		for _, x := range d.Pairs {
			if x.PairID == ps[i].ID {
				ps[i].Answer, ps[i].Right = x.Answer, x.Right
			}
		}
	}
	return ps, nil
}

// Problems lists the problems of the last practice run, all or of one kind.
func (o *Office) Problems(kind string) ([]load.Problem, error) {
	ps, err := lines[load.Problem](filepath.Join(o.file("practice"), "problems.jsonl"))
	if err != nil || kind == "" {
		return ps, err
	}
	k := []load.Problem{}
	for _, p := range ps {
		if p.Kind == kind {
			k = append(k, p)
		}
	}
	return k, nil
}

// GoLive makes the practiced version the live one. The files must still be the
// very ones that were practiced.
func (o *Office) GoLive(person, note string) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if strings.TrimSpace(person) == "" {
		return 0, no("give the name of the person who decides this")
	}
	bs, err := o.Blockers()
	if err != nil {
		return 0, err
	}
	if len(bs) > 0 {
		var t []string
		for _, b := range bs {
			t = append(t, fmt.Sprintf("%s (%d)", b.Text, b.Count))
		}
		return 0, no("still open: %s", strings.Join(t, "; "))
	}
	var m books.Manifest
	if err := books.ReadJSON(filepath.Join(o.file("practice"), "manifest.json"), &m); err != nil {
		return 0, err
	}
	names, err := table.Files(o.In)
	if err != nil {
		return 0, err
	}
	now := map[string]string{}
	for _, n := range names {
		if n == totalsName {
			continue
		}
		s, err := source(filepath.Join(o.In, filepath.FromSlash(n)), n)
		if err != nil {
			return 0, err
		}
		now[n] = s.SHA256
	}
	same := len(now) == len(m.Sources)
	for _, s := range m.Sources {
		same = same && now[s.File] == s.SHA256
	}
	if !same {
		return 0, no("the files changed since the practice run. Practice again")
	}
	ids := map[string]string{}
	b, err := lines[map[string]string](filepath.Join(o.file("practice"), "ids.jsonl"))
	if err != nil || len(b) != 1 {
		return 0, errors.Join(err, errors.New("the practice run has no list of ids"))
	}
	ids = b[0]
	if err := books.WriteJSON(o.file("ids.json"), ids); err != nil {
		return 0, err
	}
	n, err := o.shelf().GoLive(o.file("practice"), person, o.Now(), note)
	if err != nil {
		return 0, err
	}
	rep, err := os.ReadFile(o.file("report.json"))
	if err != nil {
		return n, err
	}
	return n, os.WriteFile(filepath.Join(o.file("books"), fmt.Sprintf("v%05d-report.json", n)), rep, 0o600)
}

// Undone says what left the books with an undo, so the other parts can drop it.
type Undone struct {
	From     int      `json:"from_version"`
	To       int      `json:"to_version"`
	Patients []string `json:"patient_ids"`
	Trips    []string `json:"trip_ids"`
	Claims   []string `json:"claim_ids"`
}

// Undo takes the last go-live back completely.
func (o *Office) Undo(person, note string) (*Undone, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if strings.TrimSpace(person) == "" {
		return nil, no("give the name of the person who decides this")
	}
	live, err := o.shelf().Live()
	if err != nil {
		return nil, err
	}
	if live == 0 {
		return nil, no("nothing is live, so there is nothing to undo")
	}
	was, err := o.shelf().Read(live)
	if err != nil {
		return nil, err
	}
	from, to, err := o.shelf().Undo(person, o.Now(), note)
	if err != nil {
		return nil, err
	}
	left := &books.Data{}
	if to > 0 {
		if left, err = o.shelf().Read(to); err != nil {
			return nil, err
		}
	}
	u := &Undone{From: from, To: to, Patients: []string{}, Trips: []string{}, Claims: []string{}}
	have := map[string]bool{}
	for _, x := range left.Patients {
		have["p"+x.PatientID] = true
	}
	for _, x := range left.Trips {
		have["t"+x.TripID] = true
	}
	for _, x := range left.Claims {
		have["c"+x.ClaimID] = true
	}
	for _, x := range was.Patients {
		if !have["p"+x.PatientID] {
			u.Patients = append(u.Patients, x.PatientID)
		}
	}
	for _, x := range was.Trips {
		if !have["t"+x.TripID] {
			u.Trips = append(u.Trips, x.TripID)
		}
	}
	for _, x := range was.Claims {
		if !have["c"+x.ClaimID] {
			u.Claims = append(u.Claims, x.ClaimID)
		}
	}
	sort.Strings(u.Trips)
	return u, books.WriteJSON(o.file(fmt.Sprintf("undone-v%05d.json", from)), u)
}

// Live reads the live version, or nil.
func (o *Office) Live() (*books.Data, int, error) {
	n, err := o.shelf().Live()
	if err != nil || n == 0 {
		return nil, 0, err
	}
	d, err := o.shelf().Read(n)
	return d, n, err
}

// LiveVersion is the live version's number, or 0.
func (o *Office) LiveVersion() (int, error) { return o.shelf().Live() }

// PracticeIsLive says whether the last practice run is what is live already.
func (o *Office) PracticeIsLive() (bool, error) {
	n, err := o.shelf().Live()
	if err != nil || n == 0 {
		return false, err
	}
	var a, b books.Manifest
	err = errors.Join(books.ReadJSON(filepath.Join(o.file("practice"), "manifest.json"), &a), books.ReadJSON(filepath.Join(o.file("books"), fmt.Sprintf("v%05d", n), "manifest.json"), &b))
	return err == nil && a.MadeOn == b.MadeOn && len(a.Files) > 0 && a.Files["claims.jsonl"] == b.Files["claims.jsonl"], err
}

// Log is what has been done and by whom.
func (o *Office) Log() ([]books.Event, error) { return o.shelf().Log() }
