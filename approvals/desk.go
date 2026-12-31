package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Trip is a planned ride as dispatch gives it.
type Trip struct {
	TripID    string `json:"trip_id"`
	Day       string `json:"service_date"`
	Priority  string `json:"priority"`
	Level     string `json:"level"`
	PatientID string `json:"patient_id"`
	Patient   string `json:"patient_name"`
	FromID    string `json:"origin_id"`
	From      string `json:"origin_name"`
	ToID      string `json:"destination_id"`
	To        string `json:"destination_name"`
	Pickup    string `json:"pickup_at"`
	Reason    string `json:"reason"`
	Why       string `json:"why_ambulance"`
	PayerID   string `json:"payer_id"` // dispatch's own number for it
	Payer     string `json:"payer_name"`
	Member    string `json:"member_id"`
	Miles     int64  `json:"miles_estimated_tenths"`
	Status    string `json:"status"`
	AuthID    string `json:"auth_id"` // the approval dispatch has tied to it
	Gaps      []struct {
		Code string `json:"code"`
	} `json:"billing_gaps"`
}

// needs says that a plan has to approve the ride and nobody has: dispatch says so,
// or the plan's contract does.
func (t *Trip) needs(contract bool) bool {
	if t.Priority == "emergency" || t.Status == "cancelled" || t.Status == "completed" || t.PatientID == "" || t.Level == "WC" || t.AuthID != "" {
		return false
	}
	for _, g := range t.Gaps {
		contract = contract || g.Code == "auth_missing"
	}
	return contract
}

// Series is every planned ride of one patient between the same two places that no
// plan was asked about yet. They go in one question.
type Series struct {
	Key       string   `json:"series_id"`
	AgencyID  string   `json:"agency_id"`
	PatientID string   `json:"patient_id"`
	Patient   string   `json:"patient_name"`
	PayerID   string   `json:"payer_id"` // the plan's number in coverage, empty when the setup does not know it
	Payer     string   `json:"payer_name"`
	Level     string   `json:"level"`
	Trips     []string `json:"trip_ids"`
	From      string   `json:"from_date"`
	To        string   `json:"to_date"`
	RoundTrip bool     `json:"round_trip"`
	Miles     int64    `json:"loaded_miles_tenths"`
	Ends      [2]End   `json:"places"`
	Reason    string   `json:"reason"`
	Missing   []string `json:"missing"`
	Closed    string   `json:"cannot_ask,omitempty"` // why no question can go to this plan from here

	member  string
	payerID string // dispatch's
}

type End struct {
	PlaceID string `json:"place_id"`
	Name    string `json:"name"`
}

// Person is what a clerk typed in about a patient. It is kept for the next time.
type Person struct {
	LastName  string   `json:"last_name"`
	FirstName string   `json:"first_name"`
	BirthDate string   `json:"birth_date"`
	Sex       string   `json:"sex"` // M, F or U
	MemberID  string   `json:"member_id"`
	Diagnoses []string `json:"diagnoses"`
	Reason    string   `json:"reason"` // the doctor's or the chart's own words
	Stretcher bool     `json:"moved_by_stretcher"`
	Bed       bool     `json:"bed_confined"`
	Restraint bool     `json:"physically_restrained"`
	Cert      Cert     `json:"certification"`
}

type Cert struct {
	DocumentID string `json:"document_id"`
	Signer     string `json:"signer_name"`
	SignedOn   string `json:"signed_on"`
	Certifies  bool   `json:"certifies_necessity"`
}

// Place is one end of a ride, kept for everybody who rides there.
type Place struct {
	Letter string `json:"letter"`
	Name   string `json:"name"`
	Street string `json:"street"`
	City   string `json:"city"`
	State  string `json:"state"`
	Zip    string `json:"zip"`
}

// Ask is one question to a plan. It is on disk before it goes.
type Ask struct {
	ID        string   `json:"request_id"`
	AgencyID  string   `json:"agency_id"`
	Series    Series   `json:"series"`
	Request   request  `json:"request"`
	Status    string   `json:"status"` // asking, not_sent, or coverage's own word
	Why       string   `json:"why"`
	Number    string   `json:"number"`
	PlanFile  string   `json:"payer_file"`
	ValidFrom string   `json:"valid_from"`
	ValidTo   string   `json:"valid_to"`
	By        string   `json:"asked_by"`
	On        string   `json:"asked_on"`
	Decided   *Decided `json:"decided,omitempty"`
	InBook    bool     `json:"in_dispatch"`             // dispatch has the number
	Told      bool     `json:"dispatch_told,omitempty"` // it was sent there
	Trouble   string   `json:"trouble,omitempty"`
	LookedOn  string   `json:"looked_on,omitempty"` // the last day the plan was asked where it stands
	Looked    string   `json:"looked,omitempty"`    // what came of that
	PayerID   string   `json:"dispatch_payer_id"`
}

// Decided is what a person read in the plan's letter or heard on the phone.
type Decided struct {
	By     string `json:"by"`
	On     string `json:"on"`
	Reason string `json:"reason"`
}

// open says that the plan still has the question, or that it said yes. Its rides
// may not be asked about again.
func (a *Ask) open() bool {
	return !slices.Contains([]string{"not_sent", "denied", "never_arrived"}, a.Status)
}

// request is what coverage takes at POST /v1/authorizations.
type request struct {
	RequestID   string   `json:"request_id"`
	AgencyID    string   `json:"agency_id"`
	TripID      string   `json:"trip_id"`
	PayerID     string   `json:"payer_id"`
	LastName    string   `json:"last_name"`
	FirstName   string   `json:"first_name"`
	BirthDate   string   `json:"birth_date"`
	Sex         string   `json:"sex"`
	MemberID    string   `json:"member_id"`
	Code        string   `json:"code"`
	From        string   `json:"from"`
	To          string   `json:"to"`
	Rides       int      `json:"rides"`
	RoundTrip   bool     `json:"round_trip"`
	Repetitive  bool     `json:"repetitive"`
	Miles       int64    `json:"loaded_miles_tenths"`
	Diagnoses   []string `json:"diagnoses"`
	Reason      string   `json:"reason"`
	Stretcher   bool     `json:"moved_by_stretcher,omitempty"`
	Bed         bool     `json:"bed_confined,omitempty"`
	Restraint   bool     `json:"physically_restrained,omitempty"`
	Origin      Place    `json:"origin"`
	Destination Place    `json:"destination"`
	Cert        Cert     `json:"certification"`
}

// Book is everything this part keeps.
type Book struct {
	mu     sync.Mutex
	dir    string
	People map[string]*Person `json:"people"` // by agency and patient
	Places map[string]*Place  `json:"places"` // by agency and place
	Asks   []*Ask             `json:"asks"`

	series []Series          // what the last look at dispatch found
	looked map[string]string // by agency: when dispatch last answered
	away   map[string]string // by agency: why it did not
}

func openBook(dir string) (*Book, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	b := &Book{dir: dir, People: map[string]*Person{}, Places: map[string]*Place{}, looked: map[string]string{}, away: map[string]string{}}
	raw, err := os.ReadFile(filepath.Join(dir, "approvals.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, b); err != nil {
		return nil, fmt.Errorf("%s is damaged, and the questions to the plans are in it: %w", filepath.Join(dir, "approvals.json"), err)
	}
	return b, nil
}

// save writes all of it or nothing. The caller holds the lock.
func (b *Book) save() error {
	raw, err := json.MarshalIndent(b, "", " ")
	if err != nil {
		return err
	}
	to := filepath.Join(b.dir, "approvals.json")
	f, err := os.OpenFile(to+".new", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(to+".new", to)
}

// group puts trips that belong in one question together.
func group(agency string, trips []Trip, payer func(name string) plan) []Series {
	by, order := map[string]*Series{}, []string{}
	out := map[string][2]int{} // rides there and back
	trips = slices.Clone(trips)
	slices.SortFunc(trips, func(a, b Trip) int { return cmp.Or(cmp.Compare(a.Pickup, b.Pickup), cmp.Compare(a.TripID, b.TripID)) })
	for _, t := range trips {
		who := payer(t.Payer)
		if !t.needs(who.wants) {
			continue
		}
		ends := []string{t.FromID, t.ToID}
		slices.Sort(ends)
		h := sha256.Sum256([]byte(strings.Join([]string{agency, t.PatientID, t.PayerID, t.Level, ends[0], ends[1]}, "\x00")))
		k := "ser-" + hex.EncodeToString(h[:8])
		s := by[k]
		if s == nil {
			s = &Series{Key: k, AgencyID: agency, PatientID: t.PatientID, Patient: t.Patient, PayerID: who.id, Payer: t.Payer, Closed: who.closed, Level: t.Level, From: t.Day, To: t.Day, Miles: t.Miles, Ends: [2]End{{t.FromID, t.From}, {t.ToID, t.To}},
				Reason: strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(t.Why), ".")), member: t.Member, payerID: t.PayerID}
			if s.Reason == "" {
				s.Reason = t.Reason
			}
			by[k], order = s, append(order, k)
		}
		s.Trips = append(s.Trips, t.TripID)
		s.From, s.To, s.Miles = min(s.From, t.Day), max(s.To, t.Day), max(s.Miles, t.Miles)
		n := out[k]
		if t.FromID == s.Ends[0].PlaceID {
			n[0]++
		} else {
			n[1]++
		}
		out[k] = n
	}
	list := []Series{}
	for _, k := range order {
		by[k].RoundTrip = out[k][0] == out[k][1]
		list = append(list, *by[k])
	}
	return list
}

var (
	day     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	icd     = regexp.MustCompile(`^[A-Z][0-9][0-9A-Z](\.[0-9A-Z]{1,4})?$`)
	zip     = regexp.MustCompile(`^\d{5}(-?\d{4})?$`)
	letters = "DEGHIJNPRSX"
	codes   = map[string]string{"BLS": "A0428", "ALS": "A0426", "SCT": "A0434"}
)

func isDay(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return day.MatchString(s) && err == nil
}

// missing says in plain words what a person still has to add before the plan can
// be asked. today is the agency's own day.
func missing(s *Series, p *Person, ends [2]*Place, today string) []string {
	out := []string{}
	need := func(ok bool, words string) {
		if !ok {
			out = append(out, words)
		}
	}
	if p == nil {
		p = &Person{}
	}
	need(p.LastName != "" && p.FirstName != "", "the patient's first and last name")
	need(isDay(p.BirthDate) && p.BirthDate <= today, "the birth date")
	need(slices.Contains([]string{"M", "F", "U"}, p.Sex), "the sex on the plan's card")
	need(p.MemberID != "", "the member number")
	need(len(p.Diagnoses) > 0 && len(p.Diagnoses) <= 12 && !slices.ContainsFunc(p.Diagnoses, func(c string) bool { return !icd.MatchString(c) }), "the diagnosis codes from the doctor's papers")
	need(p.Reason != "", "why the patient needs an ambulance")
	need(codes[s.Level] != "", "a level of service that can be planned")
	for i, e := range ends {
		if e == nil {
			e = &Place{}
		}
		ok := len(e.Letter) == 1 && strings.Contains(letters, e.Letter) && e.Name != "" && e.Street != "" && e.City != "" && len(e.State) == 2 && zip.MatchString(e.Zip)
		need(ok, "the kind and full address of "+cmp.Or(s.Ends[i].Name, "one end of the ride"))
	}
	c := p.Cert
	need(c.DocumentID != "" && c.Signer != "" && isDay(c.SignedOn) && c.SignedOn <= today, "the signed physician certification: its number, who signed and when")
	need(c.Certifies, "that the certification says an ambulance is needed")
	if len(s.Trips) > 2 && isDay(c.SignedOn) {
		t, _ := time.Parse(time.DateOnly, s.From)
		need(c.SignedOn >= t.AddDate(0, 0, -60).Format(time.DateOnly), "a newer certification: for repeating rides it may be 60 days old at the first one")
	}
	return out
}

// Desk does the work.
type Desk struct {
	conf  *Config
	book  *Book
	parts *parts
	now   func() time.Time
	quiet bool // a trial on a copy: ask nobody

	looking sync.Mutex // one look at a time, so that an old one never covers a new one
	writing sync.Mutex // one number at a time goes into dispatch
}

func (d *Desk) today(agency string) string {
	return d.now().In(d.conf.zone(agency)).Format(time.DateOnly)
}

// look reads the planned rides of every agency from dispatch, and carries on with
// whatever was not finished.
func (d *Desk) look(ctx context.Context) error {
	d.looking.Lock()
	defer d.looking.Unlock()
	var all error
	list := []Series{}
	for _, a := range d.conf.Agencies {
		from := d.now().In(d.conf.zone(a.AgencyID))
		trips, err := d.parts.planned(ctx, a.AgencyID, from.Format(time.DateOnly), from.AddDate(0, 0, d.conf.Days).Format(time.DateOnly))
		if err == nil {
			err = errors.Join(d.follow(ctx, a.AgencyID), d.finish(ctx, a.AgencyID))
		}
		d.book.mu.Lock()
		if err != nil {
			all = errors.Join(all, fmt.Errorf("%s: %w", a.AgencyID, err))
			d.book.away[a.AgencyID] = err.Error()
			for _, s := range d.book.series { // the old list is better than none
				if s.AgencyID == a.AgencyID {
					list = append(list, s)
				}
			}
		} else {
			delete(d.book.away, a.AgencyID)
			d.book.looked[a.AgencyID] = d.now().UTC().Format(time.RFC3339)
			list = append(list, group(a.AgencyID, d.unasked(a.AgencyID, trips), func(n string) plan { return d.conf.payer(a.AgencyID, n) })...)
		}
		d.book.mu.Unlock()
	}
	d.book.mu.Lock()
	d.book.series = list
	d.book.mu.Unlock()
	return all
}

// unasked leaves out rides that are in an open question. The caller holds the lock.
func (d *Desk) unasked(agency string, trips []Trip) []Trip {
	busy := map[string]bool{}
	for _, a := range d.book.Asks {
		if a.AgencyID == agency && a.open() {
			for _, t := range a.Series.Trips {
				busy[t] = true
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(trips), func(t Trip) bool { return busy[t.TripID] })
}

// finish sends questions that never got an answer again, under the same number,
// and writes approvals into dispatch.
func (d *Desk) finish(ctx context.Context, agency string) error {
	d.book.mu.Lock()
	todo := []string{}
	for _, a := range d.book.Asks {
		if a.AgencyID == agency && (a.Status == "asking" || a.Status == "approved" && !a.InBook) {
			todo = append(todo, a.ID)
		}
	}
	d.book.mu.Unlock()
	if d.quiet {
		return nil
	}
	var all error
	for _, id := range todo {
		a := d.ask(id)
		if a.Status == "asking" {
			all = errors.Join(all, d.send(ctx, id))
			a = d.ask(id)
		}
		if a.Status == "approved" && !a.InBook {
			all = errors.Join(all, d.note(ctx, id))
		}
	}
	return all
}

// ask gives a copy.
func (d *Desk) ask(id string) *Ask {
	d.book.mu.Lock()
	defer d.book.mu.Unlock()
	for _, a := range d.book.Asks {
		if a.ID == id {
			c := *a
			return &c
		}
	}
	return nil
}

// change alters one question and saves it, or neither.
func (d *Desk) change(id string, f func(*Ask)) error {
	d.book.mu.Lock()
	defer d.book.mu.Unlock()
	for i, a := range d.book.Asks {
		if a.ID == id {
			c := *a
			f(&c)
			d.book.Asks[i] = &c
			if err := d.book.save(); err != nil {
				d.book.Asks[i] = a
				return err
			}
			return nil
		}
	}
	return errNoSuch
}

// note writes an approval into dispatch, which then ties it to the rides. Dispatch
// takes the same number twice, so it is read first, and one writes at a time. A plan
// that dispatch has no rule for is told once: nothing there shows whether it has it.
func (d *Desk) note(ctx context.Context, id string) error {
	d.writing.Lock()
	defer d.writing.Unlock()
	a := d.ask(id)
	if a.InBook {
		return nil
	}
	trips, err := d.parts.planned(ctx, a.AgencyID, a.Series.From, a.Series.To)
	if err != nil {
		return err
	}
	tied, wants := false, false
	for _, t := range trips {
		if slices.Contains(a.Series.Trips, t.TripID) {
			tied = tied || t.AuthID != ""
			for _, g := range t.Gaps {
				wants = wants || g.Code == "auth_missing"
			}
		}
	}
	if !tied && (wants || !a.Told) {
		if err := d.change(id, func(x *Ask) { x.Told = true }); err != nil {
			return err
		}
		if err := d.parts.record(ctx, a); err != nil {
			d.change(id, func(x *Ask) { x.Told, x.Trouble = false, "Dispatch did not take the number: "+err.Error() }) //nolint:errcheck // it is tried again
			return err
		}
	}
	return d.change(id, func(x *Ask) { x.InBook, x.Trouble = true, "" })
}

// send puts the question to coverage. Coverage gives the same answer for the same
// number, so sending it again can never open a second one with the plan.
func (d *Desk) send(ctx context.Context, id string) error {
	a := d.ask(id)
	res, err := d.parts.authorize(ctx, a.Request)
	var no *refusal
	switch {
	case errors.As(err, &no) && (no.Status == 422 || no.Status == 409 || no.Status == 400):
		return d.change(id, func(x *Ask) { x.Status, x.Why = "not_sent", no.Words })
	case err != nil:
		if e := d.change(id, func(x *Ask) { x.Trouble = "Coverage did not answer. It is asked again by itself." }); e != nil {
			slog.Error("saving", "error", e)
		}
		return fmt.Errorf("coverage: %w", err)
	}
	return d.change(id, func(x *Ask) { x.take(res) })
}

func (a *Ask) take(r *result) {
	a.Status, a.Why, a.Number, a.PlanFile, a.ValidFrom, a.ValidTo, a.Trouble = r.Status, r.Why, r.Number, r.PayerRef, r.ValidFrom, r.ValidTo, ""
	if r.Looked != "" {
		a.Looked = r.Looked
	}
}

// waits says that the plan has not decided, as far as anybody here knows.
func (a *Ask) waits() bool {
	return slices.Contains([]string{"pending", "needs_person", "unsure"}, a.Status)
}

// follow asks once a day where an open question stands. That opens nothing with
// the plan. A plan that does not answer this by computer has to be called.
func (d *Desk) follow(ctx context.Context, agency string) error {
	today := d.today(agency)
	d.book.mu.Lock()
	todo := []string{}
	for _, a := range d.book.Asks {
		if a.AgencyID == agency && a.waits() && a.On[:10] < today && a.LookedOn < today {
			todo = append(todo, a.ID)
		}
	}
	d.book.mu.Unlock()
	if d.quiet {
		return nil
	}
	var all error
	for _, id := range todo {
		a := d.ask(id)
		// Somebody may have entered the plan's word in coverage itself.
		res, err := d.parts.authorize(ctx, a.Request)
		words := ""
		if err == nil && (&Ask{Status: res.Status}).waits() {
			var no *refusal
			if res, err = d.parts.stands(ctx, id); errors.As(err, &no) && (no.Status == 422 || no.Status == 400) {
				res, err, words = nil, nil, no.Words
			}
		}
		if err != nil {
			all = errors.Join(all, fmt.Errorf("where %s stands: %w", id, err))
			continue
		}
		all = errors.Join(all, d.change(id, func(x *Ask) {
			if x.waits() { // a person may have been faster
				if x.LookedOn = today; res != nil {
					x.take(res)
				} else {
					x.Looked = words
				}
			}
		}))
	}
	return all
}

var (
	errNoSuch = errors.New("there is no such question")
	errGone   = errors.New("these rides are not waiting any more. Somebody asked already, or dispatch changed them")
)

// notReady names what is still missing.
type notReady struct{ list []string }

func (n *notReady) Error() string { return "Still missing: " + strings.Join(n.list, "; ") + "." }

// find gives one series with everything we know about it.
func (d *Desk) find(key string) (*Series, *Person, [2]*Place) {
	d.book.mu.Lock()
	defer d.book.mu.Unlock()
	for i := range d.book.series {
		if s := d.book.series[i]; s.Key == key {
			p, ends := d.known(&s)
			s.Missing = missing(&s, p, ends, d.today(s.AgencyID))
			return &s, p, ends
		}
	}
	return nil, nil, [2]*Place{}
}

// known is what is on file, filled up with what dispatch says. The caller holds the lock.
func (d *Desk) known(s *Series) (*Person, [2]*Place) {
	p := &Person{}
	if x := d.book.People[s.AgencyID+"/"+s.PatientID]; x != nil {
		*p = *x
	}
	if p.LastName == "" {
		if w := strings.Fields(s.Patient); len(w) > 1 {
			p.FirstName, p.LastName = strings.Join(w[:len(w)-1], " "), w[len(w)-1]
		}
	}
	p.MemberID, p.Reason = cmp.Or(p.MemberID, s.member), cmp.Or(p.Reason, s.Reason)
	ends := [2]*Place{}
	for i, e := range s.Ends {
		ends[i] = &Place{Name: e.Name}
		if x := d.book.Places[s.AgencyID+"/"+e.PlaceID]; x != nil {
			*ends[i] = *x
		}
	}
	return p, ends
}

// keep writes down what a person typed in, finished or not.
func (d *Desk) keep(s *Series, p Person, ends [2]Place) error {
	d.book.mu.Lock()
	defer d.book.mu.Unlock()
	people, places := cloneMap(d.book.People), cloneMap(d.book.Places)
	d.book.People[s.AgencyID+"/"+s.PatientID] = &p
	for i := range ends {
		if id := s.Ends[i].PlaceID; id != "" {
			d.book.Places[s.AgencyID+"/"+id] = &ends[i]
		}
	}
	if err := d.book.save(); err != nil {
		d.book.People, d.book.Places = people, places
		return err
	}
	return nil
}

func cloneMap[V any](m map[string]V) map[string]V {
	out := make(map[string]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// open puts a question to the plan because a person said so.
func (d *Desk) open(ctx context.Context, key, by string) (*Ask, error) {
	s, p, ends := d.find(key)
	switch {
	case s == nil:
		return nil, errGone
	case s.Closed != "":
		return nil, &notReady{[]string{s.Closed}}
	case len(s.Missing) > 0:
		return nil, &notReady{s.Missing}
	case d.quiet:
		return nil, errors.New("this is a trial on a copy, and it asks nobody")
	}
	a := &Ask{AgencyID: s.AgencyID, Series: *s, Status: "asking", By: by, On: d.now().UTC().Format(time.RFC3339), PayerID: s.payerID,
		Request: request{AgencyID: s.AgencyID, TripID: s.Trips[0], PayerID: s.PayerID, LastName: p.LastName, FirstName: p.FirstName, BirthDate: p.BirthDate, Sex: p.Sex, MemberID: p.MemberID, Code: codes[s.Level], From: s.From, To: s.To, Rides: len(s.Trips),
			RoundTrip: s.RoundTrip, Repetitive: len(s.Trips) > 2, Miles: s.Miles, Diagnoses: p.Diagnoses, Reason: p.Reason, Stretcher: p.Stretcher, Bed: p.Bed, Restraint: p.Restraint, Origin: *ends[0], Destination: *ends[1], Cert: p.Cert}}
	err := func() error {
		d.book.mu.Lock()
		defer d.book.mu.Unlock()
		n := 1
		for _, x := range d.book.Asks { // two people may have pressed at once
			if x.AgencyID != s.AgencyID || !slices.ContainsFunc(x.Series.Trips, func(t string) bool { return slices.Contains(s.Trips, t) }) {
				continue
			}
			if x.open() {
				return errGone
			}
			n++
		}
		h := sha256.Sum256([]byte(s.AgencyID + "\x00" + strings.Join(s.Trips, "\x00")))
		a.ID = fmt.Sprintf("apr-%s-%d", hex.EncodeToString(h[:8]), n)
		a.Request.RequestID = a.ID
		d.book.Asks = append(d.book.Asks, a)
		if err := d.book.save(); err != nil {
			d.book.Asks = d.book.Asks[:len(d.book.Asks)-1]
			return err
		}
		d.book.series = slices.DeleteFunc(slices.Clone(d.book.series), func(x Series) bool { return x.Key == key })
		return nil
	}()
	if err != nil {
		return nil, err
	}
	if err := d.send(ctx, a.ID); err != nil { // it is kept, and asked again by itself
		slog.Warn("a question waits for coverage", "request", a.ID, "why", err)
	}
	out := d.ask(a.ID)
	if out.Status == "approved" {
		if err := d.note(ctx, out.ID); err != nil {
			slog.Warn("dispatch waits for a number", "request", a.ID, "why", err)
		}
		out = d.ask(a.ID)
	}
	return out, nil
}

// Word is what a person learned from the plan.
type Word struct {
	Decision  string `json:"decision"` // approved, denied or never_arrived
	Number    string `json:"number"`
	ValidFrom string `json:"valid_from"`
	ValidTo   string `json:"valid_to"`
	By        string `json:"by"`
	Reason    string `json:"reason"`
}

func (d *Desk) decide(ctx context.Context, id string, w Word) (*Ask, error) {
	a := d.ask(id)
	if a == nil {
		return nil, errNoSuch
	}
	if !a.waits() {
		return nil, errors.New("this question does not wait for the plan's word")
	}
	bad := []string{}
	if !slices.Contains([]string{"approved", "denied", "never_arrived"}, w.Decision) {
		bad = append(bad, "what the plan said")
	}
	if w.Decision == "approved" && (w.Number == "" || !isDay(w.ValidFrom) || !isDay(w.ValidTo) || w.ValidTo < w.ValidFrom) {
		bad = append(bad, "the approval's number, first day and last day")
	}
	if strings.TrimSpace(w.Reason) == "" {
		bad = append(bad, "how you know, such as \"letter of June 3\"")
	}
	if len(bad) > 0 {
		return nil, &notReady{bad}
	}
	if d.quiet {
		return nil, errors.New("this is a trial on a copy, and it changes nothing")
	}
	if err := d.parts.decide(ctx, id, w, d.today(a.AgencyID)); err != nil {
		// Coverage may have it already, from a try whose answer was lost.
		now, e := d.parts.authorize(ctx, a.Request)
		if e != nil || now.Status != w.Decision {
			return nil, err
		}
	}
	if err := d.change(id, func(x *Ask) {
		x.Status, x.Why, x.Decided = w.Decision, w.Reason, &Decided{w.By, d.now().UTC().Format(time.RFC3339), w.Reason}
		if w.Decision == "approved" {
			x.Number, x.ValidFrom, x.ValidTo = w.Number, w.ValidFrom, w.ValidTo
		}
	}); err != nil {
		return nil, err
	}
	if a = d.ask(id); a.Status == "approved" {
		if err := d.note(ctx, id); err != nil {
			slog.Warn("dispatch waits for a number", "request", id, "why", err)
		}
		a = d.ask(id)
	}
	return a, nil
}
