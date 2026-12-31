package main

import (
	"bytes"
	"cmp"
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
)

// Entry is one line of the file. Nothing in it is ever changed.
type Entry struct {
	At       string  `json:"at"`
	By       string  `json:"by"`
	AgencyID string  `json:"agency_id"`
	TripID   string  `json:"trip_id,omitempty"`
	Ride     *Ride   `json:"ride,omitempty"`   // as the books last told it
	Facts    *Facts  `json:"facts,omitempty"`  // all a person found out so far
	Step     *Step   `json:"step,omitempty"`   // what a person did
	Closed   string  `json:"closed,omitempty"` // why nobody has to look at it any more
	Reopened string  `json:"reopened,omitempty"`
	County   *County `json:"county,omitempty"` // what the agency knows of a county
}

type item struct {
	ride    *Ride
	facts   Facts
	steps   []Step
	closed  string
	history []Entry
}

// View is one ride as it stands today.
type View struct {
	Ride
	Facts   Facts    `json:"facts"`
	Options []Option `json:"options"`
	Steps   []Step   `json:"steps"`
	Next    string   `json:"next"`               // do, ask, wait or nothing
	LastDay string   `json:"last_day,omitempty"` // the nearest one
	Hold    bool     `json:"hold"`               // somebody else may still pay, so the patient's bill should wait
	Closed  string   `json:"closed,omitempty"`
	History []Entry  `json:"-"`
	Others  []*View  `json:"-"` // more rides of the same patient
}

// errStep marks something that does not fit; errBusy says somebody was faster.
var errStep, errBusy = errors.New("refused"), errors.New("somebody else changed this meanwhile; look at it as it is now")

func refuse(say string, a ...any) error { return fmt.Errorf("%w: %s", errStep, fmt.Sprintf(say, a...)) }

// Desk keeps the entries in one file and the rides in memory.
type Desk struct {
	mu       sync.Mutex
	dir      string
	now      func() time.Time
	items    map[[2]string]*item
	counties map[string][]County // by agency
	trouble  map[string]string
}

func openDesk(dir string, now func() time.Time) (*Desk, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	d := &Desk{dir: dir, now: now, items: map[[2]string]*item{}, counties: map[string][]County{}, trouble: map[string]string{}}
	raw, err := os.ReadFile(d.file())
	if errors.Is(err, fs.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	if n := bytes.LastIndexByte(raw, '\n') + 1; n < len(raw) { // a crash cut the last line short
		if err := os.Truncate(d.file(), int64(n)); err != nil {
			return nil, err
		}
		raw = raw[:n]
	}
	for i, l := range bytes.Split(raw, []byte("\n")) {
		if len(l) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(l, &e); err != nil || e.AgencyID == "" || e.County == nil && e.Ride == nil && d.items[[2]string{e.AgencyID, e.TripID}] == nil {
			return nil, fmt.Errorf("entries.jsonl line %d is damaged: %v", i+1, err)
		}
		d.apply(e)
	}
	return d, nil
}

func (d *Desk) file() string { return filepath.Join(d.dir, "entries.jsonl") }

func (d *Desk) apply(e Entry) {
	if e.County != nil {
		l := d.counties[e.AgencyID]
		l = slices.DeleteFunc(slices.Clone(l), func(c County) bool { return strings.EqualFold(c.Name, e.County.Name) })
		l = append(l, *e.County)
		slices.SortFunc(l, func(a, b County) int { return cmp.Compare(a.Name, b.Name) })
		d.counties[e.AgencyID] = l
		return
	}
	k := [2]string{e.AgencyID, e.TripID}
	x := d.items[k]
	if x == nil {
		x = &item{}
		d.items[k] = x
	}
	if e.Ride != nil {
		x.ride = e.Ride
	}
	if e.Facts != nil {
		x.facts = *e.Facts
	}
	if e.Step != nil {
		x.steps = append(x.steps, *e.Step)
	}
	if e.Closed != "" {
		x.closed = e.Closed
	}
	if e.Reopened != "" {
		x.closed = ""
	}
	x.history = append(x.history, e)
}

// save writes entries to the disk, and only then do they count.
func (d *Desk) save(list ...Entry) error {
	if len(list) == 0 {
		return nil
	}
	var b bytes.Buffer
	for i := range list {
		list[i].At = d.now().UTC().Format(time.RFC3339)
		l, err := json.Marshal(list[i])
		if err != nil {
			return err
		}
		b.Write(append(l, '\n'))
	}
	f, err := os.OpenFile(d.file(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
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
		d.apply(e)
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

func (d *Desk) today() string { return d.now().In(texas).Format(time.DateOnly) }

func (r *Ride) check() error {
	_, ok := day(r.ServiceDate)
	_, born := day2(r.BirthDate)
	switch {
	case r.AgencyID == "" || r.TripID == "":
		return refuse("agency_id and trip_id are needed")
	case !ok:
		return refuse("trip %s: service_date must be written like 2026-12-30", r.TripID)
	case r.BirthDate != "" && !born:
		return refuse("trip %s: birth_date must be written like 1980-12-30", r.TripID)
	case r.ChargeCents < 0:
		return refuse("trip %s: charge_cents is below zero", r.TripID)
	}
	return nil
}

// take keeps rides as the books or another part tell them. The same list can come
// every day: only news is written down.
func (d *Desk) take(by string, rides []Ride) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var list []Entry
	seen := map[[2]string]bool{}
	for _, r := range rides {
		if err := r.check(); err != nil {
			return 0, err
		}
		k := [2]string{r.AgencyID, r.TripID}
		if seen[k] {
			return 0, refuse("trip %s is there twice", r.TripID)
		}
		seen[k] = true
		if x := d.items[k]; x == nil && r.Settled || x != nil && *x.ride == r {
			continue
		}
		list = append(list, Entry{By: by, AgencyID: r.AgencyID, TripID: r.TripID, Ride: &r})
	}
	return len(list), d.save(list...)
}

// missing marks the rides of an agency that the books no longer list as unpaid.
func (d *Desk) missing(by, agency string, listed map[string]bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var list []Entry
	for k, x := range d.items {
		if k[0] == agency && !listed[k[1]] && !x.ride.Settled && len(x.history) > 0 && x.history[0].By == by {
			r := *x.ride
			r.Settled = true
			list = append(list, Entry{By: by, AgencyID: k[0], TripID: k[1], Ride: &r})
		}
	}
	return d.save(list...)
}

func (d *Desk) view(x *item) *View {
	today := d.today()
	v := &View{Ride: *x.ride, Facts: x.facts, Steps: slices.Clone(x.steps), Closed: x.closed, History: x.history, Next: "nothing"}
	if v.Steps == nil {
		v.Steps = []Step{}
	}
	v.Options = x.ride.Judge(&x.facts, x.steps, d.counties[x.ride.AgencyID], today)
	if x.closed != "" || x.ride.Settled {
		return v
	}
	rank := map[string]int{"do": 3, "ask": 2, "wait": 1}
	for _, o := range v.Options {
		if rank[o.State] > rank[v.Next] {
			v.Next = o.State
		}
		if o.LastDay != "" && (v.LastDay == "" || o.LastDay < v.LastDay) {
			v.LastDay = o.LastDay
		}
		v.Hold = v.Hold || o.State == "do" || o.State == "wait" || o.State == "granted"
	}
	return v
}

func (d *Desk) get(agency, trip string) *View {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.items[[2]string{agency, trip}]
	if x == nil {
		return nil
	}
	v := d.view(x)
	for k, y := range d.items {
		if x.ride.PatientID != "" && k[0] == agency && k[1] != trip && y.ride.PatientID == x.ride.PatientID {
			v.Others = append(v.Others, d.view(y))
		}
	}
	order(v.Others)
	return v
}

func (d *Desk) all(may func(agency string) bool) []*View {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := []*View{}
	for k, x := range d.items {
		if may(k[0]) {
			list = append(list, d.view(x))
		}
	}
	order(list)
	return list
}

func order(l []*View) {
	slices.SortFunc(l, func(a, b *View) int {
		return cmp.Or(cmp.Compare(cmp.Or(a.LastDay, "9999"), cmp.Or(b.LastDay, "9999")), cmp.Compare(b.ChargeCents, a.ChargeCents), cmp.Compare(a.AgencyID, b.AgencyID), cmp.Compare(a.TripID, b.TripID))
	})
}

// change writes what a person did. seen is how long the history was on the page
// they acted on.
func (d *Desk) change(by, agency, trip string, seen int, make func(*View) (Entry, error)) error {
	if by == "" {
		return refuse("give your name")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.items[[2]string{agency, trip}]
	if x == nil {
		return refuse("there is no such ride")
	}
	if len(x.history) != seen {
		return errBusy
	}
	e, err := make(d.view(x))
	if err != nil {
		return err
	}
	e.By, e.AgencyID, e.TripID = by, agency, trip
	return d.save(e)
}

func (d *Desk) learn(by, agency, trip string, seen int, f Facts) error {
	return d.change(by, agency, trip, seen, func(v *View) (Entry, error) {
		f.County = strings.TrimSpace(f.County)
		if n := len(f.County) - len(" county"); n > 0 && strings.EqualFold(f.County[n:], " county") {
			f.County = f.County[:n]
		}
		on, ok := day(f.CountyOn)
		switch {
		case !one(f.Custody, "", "none", "county_jail", "city_police", "state_prison", "federal"):
			return Entry{}, refuse("there is no such custody")
		case !one(f.Crime, "", "none", "assault", "drunk_driver", "hit_and_run", "other"):
			return Entry{}, refuse("there is no such crime")
		case f.County != "" && !ok:
			return Entry{}, refuse("say on which day you learned the county, such as %s. The 72 hours run from it", d.today())
		case f.County == "" && f.CountyOn != "":
			return Entry{}, refuse("name the county")
		case ok && (f.CountyOn > d.today() || on.Format(time.DateOnly) < v.ServiceDate):
			return Entry{}, refuse("the day you learned the county is from the ride until today")
		}
		return Entry{Facts: &f}, nil
	})
}

func (d *Desk) step(by, agency, trip string, seen int, s Step) error {
	return d.change(by, agency, trip, seen, func(v *View) (Entry, error) {
		if v.Closed != "" {
			return Entry{}, refuse("it is closed; open it again first")
		}
		if !slices.Contains(kinds[s.Source], s.Kind) {
			return Entry{}, refuse("there is no such step")
		}
		if _, ok := day(s.Date); !ok {
			return Entry{}, refuse("the date must be written like 2026-12-30")
		}
		if s.Date > d.today() || s.Date < v.ServiceDate {
			return Entry{}, refuse("the date is from the day of the ride until today")
		}
		if s.Source == "county" && one(s.Kind, "phoned", "written") && (v.Facts.County == "" || v.Facts.CannotPay == nil) {
			return Entry{}, refuse("say first which county the patient lives in, and whether the patient can pay")
		}
		if s.Kind == "billed" && s.Source == "crime_victims" && last(v.Steps, s.Source, "applied") == nil {
			return Entry{}, refuse("the victim has to apply first")
		}
		if s.Cents < 0 || s.Cents > 0 && s.Kind != "granted" {
			return Entry{}, refuse("money belongs to a yes")
		}
		if s.Note == "" {
			return Entry{}, refuse("add a note: whom you spoke to, the number of the letter, or why it said no")
		}
		return Entry{Step: &s}, nil
	})
}

func (d *Desk) shut(by, agency, trip string, seen int, why string, again bool) error {
	return d.change(by, agency, trip, seen, func(v *View) (Entry, error) {
		switch {
		case why == "":
			return Entry{}, refuse("say why")
		case again && v.Closed == "":
			return Entry{}, refuse("it is not closed")
		case again:
			return Entry{Reopened: why}, nil
		case v.Closed != "":
			return Entry{}, refuse("it is closed already")
		}
		return Entry{Closed: why}, nil
	})
}

func (d *Desk) setCounty(by, agency string, c County) error {
	c.Name = strings.TrimSpace(c.Name)
	if n := len(c.Name) - len(" county"); n > 0 && strings.EqualFold(c.Name[n:], " county") {
		c.Name = c.Name[:n]
	}
	switch {
	case by == "":
		return refuse("give your name")
	case c.Name == "":
		return refuse("name the county")
	case !one(c.PaysEMS, "", "yes", "no"):
		return refuse("pays_ambulances is yes, no or empty")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.save(Entry{By: by, AgencyID: agency, County: &c})
}

func (d *Desk) known(agency string) []County {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.counties[agency])
}

func (d *Desk) say(agency, trouble string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if trouble == "" {
		delete(d.trouble, agency)
	} else {
		d.trouble[agency] = trouble
	}
}
