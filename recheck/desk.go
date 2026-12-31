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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Trip is what we read of dispatch's billing list.
type Trip struct {
	TripID      string  `json:"trip_id"`
	ServiceDate string  `json:"service_date"`
	Priority    string  `json:"priority"`
	PatientID   *string `json:"patient_id"`
	PatientName *string `json:"patient_name"`
	PayerID     *string `json:"payer_id"`
	PayerName   *string `json:"payer_name"`
	PayerKind   *string `json:"payer_kind"`
	MemberID    string  `json:"member_id"`
	AuthNumber  *string `json:"auth_number"`
	Status      string  `json:"status"`
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

// Check is one question about a patient's insurance on one day, and its answer.
type Check struct {
	CheckID     string  `json:"check_id"` // the same patient, booking and month give the same one
	AgencyID    string  `json:"agency_id"`
	PatientID   string  `json:"patient_id"`
	PatientName string  `json:"patient_name"`
	Booked      Booked  `json:"booked"`
	ServiceDate string  `json:"service_date"` // the day asked about: the first ride of that month
	AskedAt     string  `json:"asked_at"`
	Verdict     Verdict `json:"verdict"`
	Tries       int     `json:"tries"` // questions in a row without a usable answer

	DoneBy string `json:"done_by,omitempty"` // a person dealt with it
	DoneAt string `json:"done_at,omitempty"`
	Note   string `json:"note,omitempty"`
}

// Finding is a check that needs a person, with the rides it is about.
type Finding struct {
	Check
	Rides     []string `json:"trip_ids"`
	From      string   `json:"from_date"`
	To        string   `json:"to_date"`
	Approvals []string `json:"approvals_from_the_old_insurance"`
}

// group is the rides of one patient in one month, booked with one insurance.
type group struct {
	id, agency, patient, name string
	booked                    Booked
	rides, approvals          []string
	from, to                  string
}

type Desk struct {
	conf  *Config
	parts *parts
	now   func() time.Time
	dir   string

	looking sync.Mutex // one look at a time
	mu      sync.Mutex
	checks  map[string]*Check
	ahead   map[string][]*group // by agency, from the last good look
	births  map[[2]string]string
	readAt  map[string]string
	trouble map[string]string
}

func openDesk(conf *Config, p *parts, dir string, now func() time.Time) (*Desk, error) {
	d := &Desk{conf: conf, parts: p, now: now, dir: dir, checks: map[string]*Check{}, ahead: map[string][]*group{}, births: map[[2]string]string{}, readAt: map[string]string{}, trouble: map[string]string{}}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(d.file())
	if errors.Is(err, fs.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	lines := strings.SplitAfter(string(raw), "\n")
	size := 0
	for i, l := range lines {
		if !strings.HasSuffix(l, "\n") { // a crash cut the last line short
			if l != "" {
				if err := os.Truncate(d.file(), int64(size)); err != nil {
					return nil, err
				}
			}
			break
		}
		size += len(l)
		var c Check
		if err := json.Unmarshal([]byte(l), &c); err != nil || c.CheckID == "" {
			return nil, fmt.Errorf("checks.jsonl line %d is damaged: %v", i+1, err)
		}
		d.checks[c.CheckID] = &c
	}
	return d, nil
}

func (d *Desk) file() string { return filepath.Join(d.dir, "checks.jsonl") }

// save writes a check down, and only then does it count. Every version stays in the file.
func (d *Desk) save(c Check) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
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
	if _, err = f.Write(append(b, '\n')); err == nil {
		err = f.Sync()
	}
	if err != nil {
		err = errors.Join(err, f.Truncate(at)) // half a line would hide the next one
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	d.checks[c.CheckID] = &c
	return nil
}

func (d *Desk) zone(a *Agency) *time.Location {
	if z, err := time.LoadLocation(a.Timezone); err == nil {
		return z
	}
	return time.UTC
}

func (d *Desk) today(a *Agency) string { return d.now().In(d.zone(a)).Format(time.DateOnly) }

// groups sorts the rides ahead by patient, booking and month. Emergencies are
// not booked ahead, and nobody waits for insurance before one.
func groups(agency string, trips []Trip, today string) (list []*group) {
	at := map[string]*group{}
	for _, t := range trips {
		patient := text(t.PatientID)
		if t.Priority != "scheduled" || patient == "" || t.ServiceDate < today || t.Status == "cancelled" || t.Status == "completed" || len(t.ServiceDate) != 10 {
			continue
		}
		b := Booked{text(t.PayerName), text(t.PayerKind), strings.TrimSpace(t.MemberID)}
		h := sha256.Sum256([]byte(strings.Join([]string{agency, patient, b.PayerName, b.PayerKind, key(b.MemberID), t.ServiceDate[:7]}, "\x1f")))
		id := "chk-" + hex.EncodeToString(h[:8])
		g := at[id]
		if g == nil {
			g = &group{id: id, agency: agency, patient: patient, name: text(t.PatientName), booked: b, from: t.ServiceDate, to: t.ServiceDate}
			at[id], list = g, append(list, g)
		}
		g.rides = append(g.rides, t.TripID)
		g.from, g.to = min(g.from, t.ServiceDate), max(g.to, t.ServiceDate)
		if n := text(t.AuthNumber); n != "" && !slices.Contains(g.approvals, n) {
			g.approvals = append(g.approvals, n)
		}
	}
	slices.SortFunc(list, func(a, b *group) int { return cmp.Or(cmp.Compare(a.from, b.from), cmp.Compare(a.id, b.id)) })
	return list
}

// due says whether a group has to be asked about now.
func (d *Desk) due(g *group, c *Check, today string, zone *time.Location) bool {
	if c == nil {
		return true
	}
	at, err := time.Parse(time.RFC3339, c.AskedAt)
	if err != nil {
		return true
	}
	if c.Verdict.Kind == "no_answer" {
		wait := 15 * time.Minute << min(c.Tries, 5)
		return d.now().Sub(at) >= wait
	}
	// Plans change when a month begins, and payers know it only then.
	month := g.from[:7] + "-01"
	return today >= month && at.In(zone).Format(time.DateOnly) < month
}

// look reads the rides ahead and asks about every group that is due.
func (d *Desk) look(ctx context.Context) error {
	d.looking.Lock()
	defer d.looking.Unlock()
	var bad []error
	for i := range d.conf.Agencies {
		a := &d.conf.Agencies[i]
		today := d.today(a)
		until, _ := time.Parse(time.DateOnly, today)
		trips, err := d.parts.planned(ctx, a.AgencyID, today, until.AddDate(0, 0, d.conf.Days).Format(time.DateOnly))
		d.mu.Lock()
		if err != nil {
			d.trouble[a.AgencyID] = err.Error()
			d.mu.Unlock()
			bad = append(bad, err)
			continue
		}
		list := groups(a.AgencyID, trips, today)
		d.ahead[a.AgencyID], d.readAt[a.AgencyID] = list, d.now().UTC().Format(time.RFC3339)
		delete(d.trouble, a.AgencyID)
		var ask []*group
		for _, g := range list {
			if d.due(g, d.checks[g.id], today, d.zone(a)) {
				ask = append(ask, g)
			}
		}
		d.mu.Unlock()
		for _, g := range ask {
			if err := d.ask(ctx, g); err != nil {
				bad = append(bad, err)
				d.mu.Lock()
				d.trouble[a.AgencyID] = err.Error()
				d.mu.Unlock()
				var no *refusal
				if ctx.Err() != nil || !errors.As(err, &no) {
					break // coverage cannot be reached, or nothing can be saved
				}
			}
		}
	}
	return errors.Join(bad...)
}

// ask puts one question to coverage and writes down what came of it.
func (d *Desk) ask(ctx context.Context, g *group) error {
	c := Check{CheckID: g.id, AgencyID: g.agency, PatientID: g.patient, PatientName: g.name, Booked: g.booked, ServiceDate: g.from}
	birth, err := d.birth(ctx, g)
	if err != nil {
		return err
	}
	if birth == "" || len(names(g.name)) == 0 {
		c.Verdict = Verdict{Kind: "person", Say: "Dispatch has no birth date or no full name for the patient, so no payer can be asked.", Do: "Put them in dispatch."}
	} else {
		for i, n := range names(g.name) {
			a, err := d.parts.insurance(ctx, g, n, birth)
			if err != nil {
				return err
			}
			// A name of three words can be split in two places.
			if unknown := slices.ContainsFunc(a.Problems, func(p problem) bool { return p.Code == "card_not_found" || p.Code == "details_wrong" }); i > 0 && unknown {
				continue
			}
			c.Verdict = judge(g.booked, a, d.parts.name)
			if k := c.Verdict.Kind; k != "person" && k != "ended" {
				break
			}
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if old := d.checks[g.id]; old != nil {
		if c.Verdict.Kind == "no_answer" {
			c.Tries = old.Tries + 1
		}
		if c.Verdict == old.Verdict { // a person has dealt with exactly this
			c.DoneBy, c.DoneAt, c.Note = old.DoneBy, old.DoneAt, old.Note
		}
	}
	c.AskedAt = d.now().UTC().Format(time.RFC3339)
	return d.save(c)
}

func (d *Desk) birth(ctx context.Context, g *group) (string, error) {
	k := [2]string{g.agency, g.patient}
	d.mu.Lock()
	b := d.births[k]
	d.mu.Unlock()
	if b != "" {
		return b, nil
	}
	b, err := d.parts.birth(ctx, g.agency, g.patient, g.name)
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	d.births[k] = b
	d.mu.Unlock()
	return b, nil
}

// names are the ways to split "Maria De La Cruz" into last and first name, the
// likeliest first.
func names(full string) (list [][2]string) {
	w := strings.Fields(strings.ReplaceAll(full, ",", " "))
	for len(w) > 0 && slices.Contains([]string{"JR", "SR", "II", "III", "IV"}, key(w[len(w)-1])) {
		w = w[:len(w)-1]
	}
	if last, first, ok := strings.Cut(full, ","); ok && len(w) > 1 { // it is written "Cruz, Maria"
		return [][2]string{{strings.TrimSpace(last), strings.TrimSpace(first)}}
	}
	for i := len(w) - 1; i > 0; i-- {
		list = append(list, [2]string{strings.Join(w[i:], " "), w[0]})
	}
	return list
}

// Work is everything a person has to look at.
type Work struct {
	Findings []Finding         `json:"findings"`
	NoAnswer int               `json:"still_without_an_answer"`
	Checked  int               `json:"patients_checked"`
	ReadAt   map[string]string `json:"dispatch_read_at"`
	Trouble  map[string]string `json:"trouble"`
}

func (d *Desk) work(may func(agency string) bool) Work {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := Work{Findings: []Finding{}, ReadAt: map[string]string{}, Trouble: map[string]string{}}
	for _, a := range d.conf.Agencies {
		if !may(a.AgencyID) {
			continue
		}
		if s := d.readAt[a.AgencyID]; s != "" {
			w.ReadAt[a.AgencyID] = s
		}
		if s := d.trouble[a.AgencyID]; s != "" {
			w.Trouble[a.AgencyID] = s
		}
		for _, g := range d.ahead[a.AgencyID] {
			c := d.checks[g.id]
			switch {
			case c == nil:
				w.NoAnswer++
				continue
			case c.Verdict.Kind == "fine":
				w.Checked++
				continue
			}
			f := Finding{Check: *c, Rides: g.rides, From: g.from, To: g.to, Approvals: []string{}}
			if c.Verdict.Kind == "no_answer" {
				w.NoAnswer++
				if c.Tries < 3 {
					continue
				}
				f.Verdict.Say, f.Verdict.Do = "The payers have not answered. "+c.Verdict.Say, "Look at the payer's own page, or call. It is asked again by itself."
			} else {
				w.Checked++
			}
			if c.DoneBy != "" {
				continue
			}
			if c.Verdict.Kind == "changed" || c.Verdict.Kind == "ended" {
				f.Approvals = append(f.Approvals, g.approvals...)
			}
			w.Findings = append(w.Findings, f)
		}
	}
	slices.SortStableFunc(w.Findings, func(a, b Finding) int { return cmp.Compare(a.From, b.From) })
	return w
}

var errGone = errors.New("this is not waiting any more")

// done closes a finding in a person's name. It opens again when the payers say
// something else.
func (d *Desk) done(id, by, note, seen string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.checks[id]
	if c == nil || c.DoneBy != "" || c.AskedAt != seen {
		return errGone
	}
	x := *c
	x.DoneBy, x.DoneAt, x.Note = by, d.now().UTC().Format(time.RFC3339), note
	return d.save(x)
}
