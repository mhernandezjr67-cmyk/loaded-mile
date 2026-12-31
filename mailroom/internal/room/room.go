package room

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"loadedmile/mailroom/internal/match"
	"loadedmile/mailroom/internal/read"
	"loadedmile/mailroom/internal/scan"
)

type Room struct {
	Store *Store
	today string // fixed for a test; empty means the real day
	list  atomic.Pointer[tripList]
	slots chan struct{} // pages being read at once

	follow sync.Mutex // the trip list's file, when it is followed
	path   string
	mod    time.Time
	size   int64
	looked time.Time
}

type tripList struct {
	book  *match.Book
	known read.Known
}

// New makes a room. today fixes the date; leave it empty for the real one.
func New(book *match.Book, store *Store, today string) *Room {
	r := &Room{Store: store, today: today, slots: make(chan struct{}, max(1, runtime.NumCPU()))}
	r.list.Store(&tripList{book, book.Known()})
	return r
}

// Today is printed on drafts and used to tell what is late.
func (r *Room) Today() string {
	if r.today != "" {
		return r.today
	}
	return time.Now().Format(read.Day)
}

// Book is the trip list as it is now.
func (r *Room) Book() *match.Book {
	r.refresh()
	return r.list.Load().book
}

func (r *Room) known() read.Known { return r.list.Load().known }

// Follow keeps the trip list the same as its file, which other programs write anew
// while the mailroom runs.
func (r *Room) Follow(path string) {
	r.follow.Lock()
	defer r.follow.Unlock()
	r.path = path // read once more at the first look, in case it changed meanwhile
}

func (r *Room) refresh() {
	r.follow.Lock()
	defer r.follow.Unlock()
	if r.path == "" || time.Since(r.looked) < time.Second {
		return
	}
	r.looked = time.Now()
	i, err := os.Stat(r.path)
	if err != nil || i.ModTime().Equal(r.mod) && i.Size() == r.size {
		return // gone for a moment while it is replaced, or unchanged
	}
	r.mod, r.size = i.ModTime(), i.Size()
	book, err := LoadBook(r.path)
	if err != nil { // the list we have stays in use until the file is whole again
		fmt.Fprintln(os.Stderr, "mailroom: the new trip list can not be used, so the last good one stays:", err)
		return
	}
	r.list.Store(&tripList{book, book.Known()})
}

func LoadBook(path string) (*match.Book, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	k := &match.Book{}
	if err := json.Unmarshal(b, k); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	seen := map[string]bool{}
	for _, t := range k.Trips {
		if t.AgencyID == "" || t.TripID == "" || t.Patient.Name == "" {
			return nil, fmt.Errorf("%s: a trip has no agency_id, trip_id or patient name", path)
		}
		if seen[t.TripID] {
			return nil, fmt.Errorf("%s: trip_id %s is listed twice", path, t.TripID)
		}
		seen[t.TripID] = true
	}
	return k, nil
}

// opened is a file after reading and before anything is written down.
type opened struct {
	name  string
	sum   string
	meta  Meta
	part  []openedPart
	pages int
}

type openedPart struct {
	name   string
	err    string
	pages  []*read.Page
	errs   []string
	sheets []*read.Sheet
	blank  []int
	covers []int
}

func fingerprint(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// open does the slow work. It writes nothing, so many files can be read at once.
func (r *Room) open(ctx context.Context, name string, b []byte, m Meta) *opened {
	r.refresh()
	o := &opened{name: name, sum: fingerprint(b), meta: m}
	for _, p := range scan.Open(ctx, name, b) {
		op := openedPart{name: p.Name, err: p.Err, pages: make([]*read.Page, len(p.Pages)), errs: make([]string, len(p.Pages))}
		var wg sync.WaitGroup
		for i := range p.Pages {
			wg.Add(1)
			r.slots <- struct{}{}
			go func() {
				defer func() { <-r.slots; wg.Done() }()
				if op.errs[i] = p.Pages[i].Err; op.errs[i] != "" {
					return
				}
				x, err := scan.Read(ctx, p.Pages[i])
				if err != nil {
					op.errs[i] = "the page could not be read: " + err.Error()
					return
				}
				op.pages[i] = read.NewPage(x, i+1)
			}()
		}
		wg.Wait()
		var good []*read.Page
		for _, q := range op.pages {
			if q != nil {
				good = append(good, q)
			}
		}
		groups, blank, covers := read.Sort(good)
		op.blank, op.covers = blank, covers
		for _, g := range groups {
			s := read.Extract(g, r.known())
			s.SetDeadline(m.ReceivedOn)
			r.slots <- struct{}{}
			s.Again(ctx, r.known())
			<-r.slots
			op.sheets = append(op.sheets, s)
		}
		o.pages += len(p.Pages)
		o.part = append(o.part, op)
	}
	return o
}

// Take reads one file and files the result.
func (r *Room) Take(ctx context.Context, name string, b []byte, m Meta) ([]*Document, error) {
	r.defaults(&m, name)
	if docs, ok, err := r.before(name, fingerprint(b), m); ok || err != nil {
		return docs, err
	}
	return r.finish(r.open(ctx, name, b, m))
}

func (r *Room) defaults(m *Meta, name string) {
	if _, err := time.Parse(read.Day, m.ReceivedOn); err != nil {
		m.ReceivedOn = r.Today()
	}
	if m.Channel == "" {
		m.Channel = map[string]string{".tif": "fax", ".tiff": "fax", ".eml": "email", ".pdf": "pdf"}[strings.ToLower(filepath.Ext(name))]
		if m.Channel == "" {
			m.Channel = "mail"
		}
	}
}

// before answers for a file that has come in already, byte for byte.
func (r *Room) before(name, sum string, m Meta) ([]*Document, bool, error) {
	r.Store.mu.Lock()
	defer r.Store.mu.Unlock()
	ids, ok := r.Store.idx.Files[sum]
	if !ok {
		return nil, false, nil
	}
	var docs []*Document
	for _, id := range ids {
		if d, err := r.Store.Get(id); err == nil {
			docs = append(docs, d)
		}
	}
	return docs, true, r.Store.log(Intake{File: name, SHA256: sum, ReceivedOn: m.ReceivedOn, Documents: ids, SeenBefore: true})
}

// Folder reads every file in a folder, oldest first.
func (r *Room) Folder(ctx context.Context, dir string, take func(os.DirEntry) bool, each func(name string, docs []*Document)) error {
	es, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	type job struct {
		name string
		meta Meta
		done chan *opened
	}
	var jobs []*job
	for _, e := range es {
		n := e.Name()
		if !e.Type().IsRegular() || strings.HasSuffix(n, ".meta.json") || strings.HasPrefix(n, ".") || take != nil && !take(e) {
			continue
		}
		j := &job{name: n, done: make(chan *opened, 1)}
		if b, err := os.ReadFile(filepath.Join(dir, n+".meta.json")); err == nil {
			if err := json.Unmarshal(b, &j.meta); err != nil {
				return fmt.Errorf("%s.meta.json: %w", n, err)
			}
		} else if i, err := e.Info(); err == nil {
			j.meta.ReceivedOn = i.ModTime().Format(read.Day)
		}
		r.defaults(&j.meta, n)
		jobs = append(jobs, j)
	}
	sort.SliceStable(jobs, func(a, b int) bool { return jobs[a].meta.ReceivedOn < jobs[b].meta.ReceivedOn })
	window := make(chan struct{}, runtime.NumCPU()+1)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		for _, j := range jobs {
			select {
			case window <- struct{}{}:
			case <-ctx.Done():
				return
			}
			go func() {
				b, err := os.ReadFile(filepath.Join(dir, j.name))
				if err != nil {
					j.done <- &opened{name: j.name, meta: j.meta, part: []openedPart{{name: j.name, err: "the file could not be opened"}}}
					return
				}
				r.Store.mu.Lock()
				_, dup := r.Store.idx.Files[fingerprint(b)]
				r.Store.mu.Unlock()
				if dup {
					j.done <- &opened{name: j.name, sum: fingerprint(b), meta: j.meta}
					return
				}
				j.done <- r.open(ctx, j.name, b, j.meta)
			}()
		}
	}()
	for _, j := range jobs {
		var o *opened
		select {
		case o = <-j.done:
		case <-ctx.Done():
			return ctx.Err()
		}
		docs, seen, err := r.before(o.name, o.sum, o.meta)
		if err == nil && !seen {
			docs, err = r.finish(o)
		}
		<-window
		if err != nil {
			return err
		}
		if each != nil {
			each(j.name, docs)
		}
	}
	return nil
}

// Watch reads new files as they are dropped into a folder. A file is taken
// once it has kept the same size for one round, so half-copied files wait.
func (r *Room) Watch(ctx context.Context, dir string, every time.Duration, each func(name string, docs []*Document)) error {
	type state struct {
		size int64
		mod  time.Time
	}
	last, done := map[string]state{}, map[string]state{}
	for {
		err := r.Folder(ctx, dir, func(e os.DirEntry) bool {
			i, err := e.Info()
			if err != nil {
				return false
			}
			now := state{i.Size(), i.ModTime()}
			ready := last[e.Name()] == now && done[e.Name()] != now
			last[e.Name()] = now
			if ready {
				done[e.Name()] = now
			}
			return ready
		}, each)
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

func round(f float64) float64 { return math.Round(f*10000) / 10000 }

func place(p *read.Page, no int, r image.Rectangle) *Box {
	if r.Empty() {
		return nil
	}
	W, H := float64(p.Img.Rect.Dx()), float64(p.Img.Rect.Dy())
	b := &Box{Page: no, X: round(float64(r.Min.X) / W), Y: round(float64(r.Min.Y) / H), W: round(float64(r.Dx()) / W), H: round(float64(r.Dy()) / H)}
	ow, oh := p.Size()
	for i, q := range []image.Point{r.Min, {X: r.Max.X, Y: r.Min.Y}, r.Max, {X: r.Min.X, Y: r.Max.Y}} {
		x, y := p.Back.At(float64(q.X), float64(q.Y))
		b.Original[i] = [2]float64{round(x / ow), round(y / oh)}
	}
	return b
}

// finish ties each document to a trip, decides where it goes and writes it down.
func (r *Room) finish(o *opened) ([]*Document, error) {
	r.Store.mu.Lock()
	defer r.Store.mu.Unlock()
	var docs []*Document
	in := Intake{File: o.name, SHA256: o.sum, ReceivedOn: o.meta.ReceivedOn, Pages: o.pages, Documents: []string{}}
	n := 0
	fresh := func(part openedPart, pages []int) *Document {
		n++
		d := &Document{Schema: Schema, DocID: fmt.Sprintf("d-%.12s-%d", o.sum+"000000000000", n), Kind: read.Other,
			Source: Source{File: o.name, SHA256: o.sum, Channel: o.meta.Channel, ReceivedOn: o.meta.ReceivedOn, Pages: pages, PagesInFile: len(part.pages)},
			Match:  Match{Status: "none", TripIDs: []string{}, Agreed: []string{}, Differs: []string{}},
			Facts:  []Fact{}, NotFound: []string{}, PaymentLines: []Line{}, OtherDeadlines: []Deadline{}, Requested: []Requested{}, Related: []string{}, Reasons: []Reason{}, Pages: []PageOut{}}
		d.mailbox = o.meta.AgencyID
		if part.name != o.name {
			d.Source.Attachment = part.name
		}
		if d.Source.Pages == nil {
			d.Source.Pages = []int{}
		}
		return d
	}
	for _, part := range o.part {
		in.BlankPages += len(part.blank)
		in.FaxCovers += len(part.covers)
		if part.err != "" {
			in.Problem = part.err
			d := fresh(part, nil)
			d.why("file_unreadable", "This file could not be opened: %s.", part.err)
			docs = append(docs, d)
			continue
		}
		var bad []int
		why := ""
		for i, e := range part.errs {
			if e != "" {
				bad = append(bad, i+1)
				why = e
			}
		}
		if len(bad) > 0 {
			d := fresh(part, bad)
			d.why("file_unreadable", "Page %s could not be opened: %s.", list(bad), why)
			docs = append(docs, d)
		}
		for _, s := range part.sheets {
			var pages []int
			for _, p := range s.Pages {
				pages = append(pages, p.No)
			}
			d := fresh(part, pages)
			for i, p := range s.Pages {
				img := fmt.Sprintf("%s-%d.jpg", d.DocID, i+1)
				if err := r.Store.page(img, p.Img); err != nil {
					return nil, err
				}
				d.Pages = append(d.Pages, PageOut{i + 1, p.No, "pages/" + img, p.Turn * 90, math.Round(p.Skew*10) / 10})
			}
			if len(bad) > 0 {
				d.why("missing_page", "Another page in this file could not be opened, and it may belong here.")
			}
			if err := r.settle(d, s); err != nil {
				return nil, err
			}
			docs = append(docs, d)
		}
		if len(part.sheets) == 0 && len(bad) == 0 {
			// Only blank sheets or a cover: someone should know that nothing came.
			d := fresh(part, append(append([]int{}, part.blank...), part.covers...))
			d.why("nothing_to_read", "Every page is blank or only a fax cover, so the document itself may not have come through.")
			docs = append(docs, d)
		}
	}
	for _, d := range docs {
		d.Status = "clear"
		if len(d.Reasons) > 0 {
			d.Status = "review"
		}
		if err := r.Store.Put(d); err != nil {
			return nil, err
		}
		in.Documents = append(in.Documents, d.DocID)
	}
	r.Store.idx.Files[o.sum] = in.Documents
	if err := r.Store.log(in); err != nil {
		return nil, err
	}
	return docs, r.Store.saveIndex()
}

func list(n []int) string {
	var s []string
	for _, i := range n {
		s = append(s, fmt.Sprint(i))
	}
	return strings.Join(s, ", ")
}

func (d *Document) why(code, msg string, a ...any) {
	m := fmt.Sprintf(msg, a...)
	for _, r := range d.Reasons {
		if r.Code == code && r.Message == m {
			return
		}
	}
	d.Reasons = append(d.Reasons, Reason{code, m})
}

func (r *Room) agencyName(id string) string {
	for _, a := range r.Book().Agencies {
		if a.AgencyID == id {
			return a.Name
		}
	}
	return id
}
