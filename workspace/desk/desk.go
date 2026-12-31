// Package desk is everything between the records and the screen: the inbox, what
// people answered, undo, search and the ask box. It reads trips from a
// records.Source and keeps only what people did, in one journal file.
package desk

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"loadedmile/workspace/records"
)

// Desk is one biller's office. All methods are safe to call from many goroutines.
type Desk struct {
	mu      sync.RWMutex
	src     records.Source
	about   records.About
	trips   []row // newest first
	byID    map[string]int32
	items   map[string]*item
	order   []*item           // in the order the inbox shows them
	recent  []did             // newest first
	payers  map[string]string // a word that belongs to one payer only, and its name
	names   map[string]bool   // every word of every patient's name
	states  map[string]State
	journal *journal
	log     []Change
	byChg   map[string]int
	byReq   map[string]int
	trip    map[string][]int // trip key to the changes that touch it
	collect int              // how many decisions have been collected
	Now     func() time.Time
}

type row struct {
	records.Summary
	hay string // every searchable word, lower case, each after a space
}

type did struct {
	trip int32
	n    int32
}

type item struct {
	records.Item
	trip int32
	flag bool
}

// State is where one item stands. Only open items show in the inbox.
type State struct {
	State    string `json:"state"` // open, parked, waiting or done
	Until    string `json:"until"` // the day a parked or waiting item comes back
	OwnerID  string `json:"owner_id"`
	Version  int    `json:"version"`
	AnswerID string `json:"answer_id"`
	Says     string `json:"says"`
	Next     string `json:"next"`
	Typed    string `json:"typed"`
	By       string `json:"by"`
	At       string `json:"at"`
	ChangeID string `json:"change_id"`
}

func key(agencyID, tripID string) string { return agencyID + "/" + tripID }

// Open builds the index and replays the journal. An empty path keeps the journal
// in memory only.
func Open(src records.Source, path string) (*Desk, error) {
	d := &Desk{src: src, states: map[string]State{}, byChg: map[string]int{}, byReq: map[string]int{}, trip: map[string][]int{}, Now: time.Now}
	j, old, err := openJournal(path)
	if err != nil {
		return nil, err
	}
	d.journal = j
	for _, c := range old {
		d.apply(c)
	}
	return d, d.load()
}

func (d *Desk) Close() error { return d.journal.close() }

// Reload reads the source again and keeps everything people did.
func (d *Desk) Reload() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.load()
}

func (d *Desk) load() error {
	about := d.src.About()
	if _, err := time.Parse("2006-01-02", about.AsOf); err != nil {
		return fmt.Errorf("the source gives no as_of date: %w", err)
	}
	trips := []row{}
	if err := d.src.Each(func(s records.Summary) error {
		if s.AgencyID == "" || s.TripID == "" {
			return errors.New("a trip has no agency_id or trip_id")
		}
		trips = append(trips, row{s, haystack(s)})
		return nil
	}); err != nil {
		return err
	}
	slices.SortStableFunc(trips, func(a, b row) int {
		return cmp.Or(strings.Compare(b.DateOfService, a.DateOfService), strings.Compare(b.TripID, a.TripID), strings.Compare(a.AgencyID, b.AgencyID))
	})
	byID, items, names := make(map[string]int32, len(trips)), map[string]*item{}, map[string]bool{}
	for i := range trips {
		k := key(trips[i].AgencyID, trips[i].TripID)
		if _, twice := byID[k]; twice {
			return fmt.Errorf("trip %s is in the source twice", k)
		}
		byID[k] = int32(i)
		for _, w := range wordsOf(trips[i].PatientName) {
			names[w] = true
		}
		for _, it := range trips[i].Items {
			if items[it.ItemID] != nil {
				return fmt.Errorf("item %s is in the source twice", it.ItemID)
			}
			items[it.ItemID] = &item{Item: it, trip: int32(i)}
		}
	}
	payers := map[string]string{}
	for i := range trips {
		if name := trips[i].Payer; !strings.Contains(name, ",") {
			for _, w := range wordsOf(name) {
				if old, ok := payers[w]; ok && old != name {
					payers[w] = ""
				} else if len(w) > 6 {
					payers[w] = name
				}
			}
		}
	}
	maps.DeleteFunc(payers, func(_, name string) bool { return name == "" })
	d.payers = payers
	d.about, d.trips, d.byID, d.items, d.names = about, trips, byID, items, names
	for _, c := range d.log {
		if c.Flag != nil {
			d.addFlag(c)
		}
	}
	d.sort()

	type when struct {
		at string
		did
	}
	all := []when{}
	for i := range trips {
		for n, r := range trips[i].Recent {
			all = append(all, when{r.At, did{trip: int32(i), n: int32(n)}})
		}
	}
	slices.SortStableFunc(all, func(a, b when) int { return strings.Compare(b.at, a.at) })
	d.recent = make([]did, len(all))
	for i, a := range all {
		d.recent[i] = a.did
	}
	return nil
}

func (d *Desk) addFlag(c Change) {
	if at, ok := d.byID[key(c.Flag.AgencyID, c.Flag.TripID)]; ok && (d.items[c.Flag.Item.ItemID] == nil || d.items[c.Flag.Item.ItemID].flag) {
		d.items[c.Flag.Item.ItemID] = &item{Item: c.Flag.Item, trip: at, flag: true}
	}
}

// sort puts what is due within 14 days first, then the most money.
func (d *Desk) sort() {
	soon := addDays(d.about.AsOf, 14)
	d.order = make([]*item, 0, len(d.items))
	for _, it := range d.items {
		d.order = append(d.order, it)
	}
	near := func(i *item) string {
		if i.Due != "" && i.Due <= soon {
			return i.Due
		}
		return "9999"
	}
	slices.SortFunc(d.order, func(a, b *item) int {
		return cmp.Or(strings.Compare(near(a), near(b)), cmp.Compare(b.AmountCents, a.AmountCents), strings.Compare(a.ItemID, b.ItemID))
	})
}

func addDays(day string, n int) string {
	t, _ := time.Parse("2006-01-02", day)
	return t.AddDate(0, 0, n).Format("2006-01-02")
}

// state is where an item stands today. One whose day has come is open again.
func (d *Desk) state(it *item) State {
	s, ok := d.states[it.ItemID]
	if !ok {
		s = State{State: "open", OwnerID: it.OwnerID, Version: 1}
		if it.flag {
			s.State = "gone"
		}
	}
	if (s.State == "parked" || s.State == "waiting") && s.Until <= d.about.AsOf {
		s.State = "open"
	}
	return s
}

func (d *Desk) About() records.About {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.about
}

func (d *Desk) user(id string) (records.User, bool) {
	for _, u := range d.about.Users {
		if u.UserID == id {
			return u, true
		}
	}
	return records.User{}, false
}

func (d *Desk) userName(id string) string {
	if id == records.Autopilot {
		return "Autopilot"
	}
	if u, ok := d.user(id); ok {
		return u.Name
	}
	return id
}

func (d *Desk) agencyName(id string) string {
	for _, a := range d.about.Agencies {
		if a.AgencyID == id {
			return a.Name
		}
	}
	return id
}

// May says whether a person may see, or change, an agency. Nil is every agency.
// The gate decides it. The desk only keeps to it.
type May func(agencyID string) bool

func (m May) ok(agencyID string) bool { return m == nil || m(agencyID) }

// Filter chooses items. Empty fields choose everything, except State, where empty
// means open, and Owner, where empty means anyone.
type Filter struct {
	May      May    `json:"-"`
	Queue    string `json:"queue"`
	Kind     string `json:"kind"`
	AgencyID string `json:"agency_id"`
	Payer    string `json:"payer"` // the whole name
	Owner    string `json:"owner"` // a user_id, "none", or "me" for mine and nobody's
	State    string `json:"state"` // open, parked, waiting, done or all
	Q        string `json:"q"`
	Due      string `json:"due"`  // only items due on or before this day
	Sort     string `json:"sort"` // money, oldest or due; empty is due soon first, then money
}

// Row is one line of the inbox.
type Row struct {
	ItemID        string `json:"item_id"`
	AgencyID      string `json:"agency_id"`
	TripID        string `json:"trip_id"`
	ClaimID       string `json:"claim_id"`
	PatientName   string `json:"patient_name"`
	DateOfService string `json:"date_of_service"`
	Payer         string `json:"payer"`
	Queue         string `json:"queue"`
	Kind          string `json:"kind"`
	Title         string `json:"title"`
	AmountCents   int64  `json:"amount_cents"`
	Since         string `json:"since"`
	Due           string `json:"due"`
	Notes         int    `json:"notes"`
	State         State  `json:"state"`
}

// Count is how much is in a group.
type Count struct {
	Items       int   `json:"items"`
	AmountCents int64 `json:"amount_cents"`
}

// Inbox is a page of the inbox with the counts beside it. The counts by queue
// ignore the queue filter, and the counts by agency ignore the agency filter, so
// each says what choosing it would show.
type Inbox struct {
	AsOf        string           `json:"as_of"`
	Seq         int              `json:"seq"`
	Total       Count            `json:"total"`
	ByQueue     map[string]Count `json:"by_queue"`
	ByAgency    map[string]Count `json:"by_agency"`
	ByState     map[string]Count `json:"by_state"`
	AllQueues   Count            `json:"all_queues"`
	AllAgencies Count            `json:"all_agencies"`
	At          int              `json:"at"` // where the item asked about with at is, or -1
	Offset      int              `json:"offset"`
	Rows        []Row            `json:"rows"`
}

func (f Filter) owns(owner, me string) bool {
	switch f.Owner {
	case "":
		return true
	case "none":
		return owner == ""
	case "me":
		return owner == "" || owner == me
	}
	return owner == f.Owner
}

// match says which of the four filters an item passes.
func (d *Desk) match(it *item, s State, f Filter, me string, words []string) (rest, queue, agency, state bool) {
	t := &d.trips[it.trip]
	rest = f.May.ok(t.AgencyID) && (f.Kind == "" || it.Kind == f.Kind) && f.owns(s.OwnerID, me) && s.State != "gone" &&
		(f.Payer == "" || t.Payer == f.Payer) && (f.Due == "" || it.Due != "" && it.Due <= f.Due) && (len(words) == 0 || t.has(words))
	return rest, f.Queue == "" || it.Queue == f.Queue, f.AgencyID == "" || t.AgencyID == f.AgencyID,
		f.State == "all" || s.State == f.State || f.State == "" && s.State == "open"
}

func (d *Desk) row(it *item, s State) Row {
	t := &d.trips[it.trip]
	notes := 0
	for _, n := range d.trip[key(t.AgencyID, t.TripID)] {
		if d.log[n].Kind == "note" && d.log[n].UndoneBy == "" {
			notes++
		}
	}
	return Row{it.ItemID, t.AgencyID, t.TripID, t.ClaimID, t.PatientName, t.DateOfService, t.Payer, it.Queue, it.Kind, it.Title, it.AmountCents, it.Since, it.Due, notes, s}
}

// List is one page of the inbox for one person. An item_id in at asks where that
// item is in the whole list.
func (d *Desk) List(f Filter, me string, offset, limit int, at ...string) Inbox {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := Inbox{AsOf: d.about.AsOf, Seq: len(d.log), ByQueue: map[string]Count{}, ByAgency: map[string]Count{}, ByState: map[string]Count{}, At: -1, Offset: offset, Rows: []Row{}}
	words := searchWords(f.Q)
	add := func(m map[string]Count, k string, cents int64) {
		c := m[k]
		c.Items++
		c.AmountCents += cents
		m[k] = c
	}
	found := []*item{}
	for _, it := range d.order {
		s := d.state(it)
		rest, q, a, st := d.match(it, s, f, me, words)
		if !rest {
			continue
		}
		if a && st {
			add(out.ByQueue, it.Queue, it.AmountCents)
			out.AllQueues.Items++
			out.AllQueues.AmountCents += it.AmountCents
		}
		if q && st {
			add(out.ByAgency, d.trips[it.trip].AgencyID, it.AmountCents)
			out.AllAgencies.Items++
			out.AllAgencies.AmountCents += it.AmountCents
		}
		if q && a {
			add(out.ByState, s.State, it.AmountCents)
		}
		if q && a && st {
			out.Total.Items++
			out.Total.AmountCents += it.AmountCents
			found = append(found, it)
		}
	}
	d.resort(found, f.Sort)
	if len(at) > 0 {
		out.At = slices.IndexFunc(found, func(it *item) bool { return it.ItemID == at[0] })
	}
	for i := offset; i < min(len(found), offset+limit); i++ {
		out.Rows = append(out.Rows, d.row(found[i], d.state(found[i])))
	}
	return out
}

func (d *Desk) resort(l []*item, by string) {
	switch by {
	case "money":
		slices.SortStableFunc(l, func(a, b *item) int { return cmp.Compare(b.AmountCents, a.AmountCents) })
	case "oldest":
		slices.SortStableFunc(l, func(a, b *item) int { return strings.Compare(a.Since, b.Since) })
	case "due":
		slices.SortStableFunc(l, func(a, b *item) int {
			return strings.Compare(cmp.Or(a.Due, "9999"), cmp.Or(b.Due, "9999"))
		})
	}
}

// Detail is one item with everything needed to answer it.
type Detail struct {
	Row
	Item  records.Item `json:"item"`
	Proof []ProofText  `json:"proof"`
	Notes []Note       `json:"trip_notes"`
}

// ProofText is a proof with the words of the record it points at.
type ProofText struct {
	records.Proof
	Area  string `json:"area"`
	Title string `json:"title"`
	On    string `json:"on"`
	Text  string `json:"text"`
}

type Note struct {
	ChangeID string `json:"change_id"`
	At       string `json:"at"`
	UserID   string `json:"user_id"`
	Text     string `json:"text"`
}

var ErrNoItem = errors.New("no such item")

func (d *Desk) Item(id string) (*Detail, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	it := d.items[id]
	if it == nil || d.state(it).State == "gone" {
		return nil, ErrNoItem
	}
	t := &d.trips[it.trip]
	full, err := d.src.Trip(t.AgencyID, t.TripID)
	if err != nil {
		return nil, err
	}
	return &Detail{Row: d.row(it, d.state(it)), Item: it.Item, Proof: withText(full, it.Item.Proof), Notes: d.notes(t.AgencyID, t.TripID)}, nil
}

func withText(t *records.Trip, ps []records.Proof) []ProofText {
	out, all := []ProofText{}, t.All()
	for _, p := range ps {
		for _, r := range all {
			if r.RecordID == p.RecordID {
				out = append(out, ProofText{p, r.Area, r.Title, r.On, r.Text})
			}
		}
	}
	return out
}

func (d *Desk) notes(agencyID, tripID string) []Note {
	out := []Note{}
	for _, n := range d.trip[key(agencyID, tripID)] {
		if c := d.log[n]; c.Kind == "note" && c.UndoneBy == "" {
			out = append(out, Note{c.ChangeID, c.At, c.UserID, c.Text})
		}
	}
	return out
}

// TripPage is everything on one trip, with what people did here added.
type TripPage struct {
	*records.Trip
	AgencyName string   `json:"agency_name"`
	Open       []Detail `json:"open_items"` // every item, open or not
	Notes      []Note   `json:"notes"`
	Done       []Done   `json:"done_here"` // what people did on this screen
	StatusNow  Status   `json:"status_now"`
}

// Done is one change, told for the history.
type Done struct {
	records.Event
	Undone bool `json:"undone"`
}

// Status is the trip's status once the answers given here are counted.
type Status struct {
	Status string `json:"status"`
	Text   string `json:"text"`
}

func (d *Desk) status(t *records.Summary) Status {
	open, late := "", State{}
	for _, it := range d.tripItems(t) {
		switch s := d.state(it); s.State {
		case "open":
			open = it.Title
		case "gone":
		default:
			late = s
		}
	}
	switch {
	case open != "":
		return Status{"needs_person", open}
	case late.State == "parked":
		return Status{"parked", "Parked until " + nice(late.Until)}
	case late.State == "waiting":
		return Status{"waiting", late.Says}
	case late.State == "done":
		return Status{"answered", late.Says}
	}
	return Status{t.Status, t.StatusText}
}

func (d *Desk) tripItems(t *records.Summary) []*item {
	out := []*item{}
	for _, x := range t.Items {
		if it := d.items[x.ItemID]; it != nil {
			out = append(out, it)
		}
	}
	for _, n := range d.trip[key(t.AgencyID, t.TripID)] {
		if f := d.log[n].Flag; f != nil && d.items[f.Item.ItemID] != nil && !slices.Contains(out, d.items[f.Item.ItemID]) {
			out = append(out, d.items[f.Item.ItemID])
		}
	}
	return out
}

func nice(day string) string {
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		return day
	}
	return t.Format("Jan 2, 2006")
}

func (d *Desk) Trip(agencyID, tripID string) (*TripPage, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.page(agencyID, tripID)
}

func (d *Desk) page(agencyID, tripID string) (*TripPage, error) {
	at, ok := d.byID[key(agencyID, tripID)]
	if !ok {
		return nil, records.ErrNotFound
	}
	full, err := d.src.Trip(agencyID, tripID)
	if err != nil {
		return nil, err
	}
	p := &TripPage{Trip: full, AgencyName: d.agencyName(agencyID), Open: []Detail{}, Notes: d.notes(agencyID, tripID), Done: []Done{}, StatusNow: d.status(&d.trips[at].Summary)}
	for _, it := range d.tripItems(&d.trips[at].Summary) {
		if s := d.state(it); s.State != "gone" {
			p.Open = append(p.Open, Detail{Row: d.row(it, s), Item: it.Item, Proof: withText(full, it.Item.Proof), Notes: []Note{}})
		}
	}
	for _, n := range d.trip[key(agencyID, tripID)] {
		c := d.log[n]
		e := records.Event{RecordID: c.ChangeID, At: c.At, UserID: c.UserID, Kind: c.Kind, Did: c.Says, Reason: c.Text, Proof: []records.Proof{}}
		for _, x := range c.Items {
			if x.AgencyID == agencyID && x.TripID == tripID && x.Says != "" {
				e.Did = x.Says
			}
		}
		p.Done = append(p.Done, Done{e, c.UndoneBy != ""})
	}
	return p, nil
}

// Action is one thing the software did, with its reason and proof.
type Action struct {
	AgencyID    string `json:"agency_id"`
	TripID      string `json:"trip_id"`
	PatientName string `json:"patient_name"`
	Payer       string `json:"payer"`
	Flagged     bool   `json:"flagged"`
	records.Event
	ProofText []ProofText `json:"proof_text"`
}

type Activity struct {
	Total  int            `json:"total"`
	Today  int            `json:"today"`
	ByKind map[string]int `json:"by_kind"`
	Offset int            `json:"offset"`
	Rows   []Action       `json:"rows"`
}

// Activity is what the software did in the last 14 days, newest first.
func (d *Desk) Activity(may May, kind, agencyID, q string, offset, limit int) (Activity, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := Activity{ByKind: map[string]int{}, Offset: offset, Rows: []Action{}}
	words := searchWords(q)
	for _, x := range d.recent {
		t := &d.trips[x.trip]
		r := &t.Recent[x.n]
		if !may.ok(t.AgencyID) || agencyID != "" && t.AgencyID != agencyID || len(words) > 0 && !t.has(words) {
			continue
		}
		out.ByKind[r.Kind]++
		if kind != "" && r.Kind != kind {
			continue
		}
		if r.At[:10] == d.about.AsOf {
			out.Today++
		}
		if out.Total++; out.Total <= offset || len(out.Rows) >= limit {
			continue
		}
		full, err := d.src.Trip(t.AgencyID, t.TripID)
		if err != nil {
			return out, err
		}
		for _, e := range full.History {
			if e.RecordID == r.RecordID {
				fl := d.items[flagID(t.AgencyID, t.TripID, e.RecordID)]
				out.Rows = append(out.Rows, Action{t.AgencyID, t.TripID, t.PatientName, t.Payer, fl != nil && d.state(fl).State != "gone", e, withText(full, e.Proof)})
			}
		}
	}
	return out, nil
}
