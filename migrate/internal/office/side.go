package office

import (
	"bytes"
	"encoding/json"

	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"loadedmile/migrate/internal/books"
	"loadedmile/migrate/internal/load"
	"loadedmile/migrate/internal/value"
)

// Stand is where one claim stands in one of the two systems.
type Stand struct {
	ClaimID string `json:"claim_id"`
	TripID  string `json:"trip_id"`
	Charge  int64  `json:"charge_cents"`
	Paid    int64  `json:"paid_cents"`
	Reduced int64  `json:"adjusted_and_written_off_cents"`
	Balance int64  `json:"balance_cents"`
	Sent    bool   `json:"sent"` // this system has sent the claim to a payer

	date string
}

// Difference is one claim or trip on which the two systems do not agree.
type Difference struct {
	What    string `json:"what"` // see WhatDiffers
	TripID  string `json:"trip_id"`
	ClaimID string `json:"claim_id"`
	Text    string `json:"text"`
	Old     *Stand `json:"old,omitempty"`
	New     *Stand `json:"new,omitempty"`
}

// WhatDiffers explains each kind, worst first.
var WhatDiffers = []struct {
	Name  string `json:"what"`
	Title string `json:"title"`
}{
	{"billed_by_both", "Both systems billed the same trip. Stop one of the claims today"},
	{"billed_by_wrong_system", "The old system billed a trip that belongs to the new one, or the other way round"},
	{"missing_in_new", "The old system has it and the new one does not. Bring in a fresh export"},
	{"missing_in_old", "The new system has it from the old one, and the old one no longer does"},
	{"charge_differs", "Different charge"},
	{"paid_differs", "Different payments"},
	{"adjusted_differs", "Different adjustments or write-offs"},
	{"balance_differs", "Different balance"},
}

// Totals2 are one system's sums over the claims that were compared.
type Totals2 struct {
	Claims  int   `json:"claims"`
	Charge  int64 `json:"charge_cents"`
	Paid    int64 `json:"paid_cents"`
	Reduced int64 `json:"adjusted_and_written_off_cents"`
	Balance int64 `json:"balance_cents"`
}

// Comparison is one day's side by side.
type Comparison struct {
	On          string         `json:"compared_on"`
	Version     int            `json:"live_version"`
	Clean       bool           `json:"clean"`
	Agree       int            `json:"claims_that_agree"`
	OnlyNew     int            `json:"new_trips_since_cutover"`
	Old         Totals2        `json:"old_system"`
	New         Totals2        `json:"new_system"`
	By          map[string]int `json:"differences_by_kind"`
	Differences []Difference   `json:"differences"`
}

// Activity is what the new software did since the last import. It takes our own
// short form, or the output of the payments part as it is.
type Activity struct {
	Claims []json.RawMessage `json:"claims"`
}

type paymentsClaim struct {
	ClaimID       string `json:"claim_id"`
	Charge        int64  `json:"charge_cents"`
	PayerPaid     int64  `json:"payer_paid_cents"`
	Contractual   *int64 `json:"contractual_cents"`
	PatientPaid   int64  `json:"patient_paid_cents"`
	WrittenOff    int64  `json:"written_off_cents"`
	OpenPayer     int64  `json:"open_payer_cents"`
	OpenDenied    int64  `json:"open_denied_cents"`
	OpenPatient   int64  `json:"open_patient_cents"`
	PayerCredit   int64  `json:"payer_credit_cents"`
	PatientCredit int64  `json:"patient_credit_cents"`
}

func readActivity(path string) ([]Stand, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var a Activity
	if err := json.Unmarshal(b, &a); err != nil {
		return nil, no("%s: %v", filepath.Base(path), err)
	}
	var out []Stand
	for i, r := range a.Claims {
		var p paymentsClaim
		if err := json.Unmarshal(r, &p); err != nil {
			return nil, no("claim %d of %s: %v", i+1, filepath.Base(path), err)
		}
		var s Stand
		if p.Contractual != nil {
			s = Stand{ClaimID: p.ClaimID, Charge: p.Charge, Paid: p.PayerPaid + p.PatientPaid, Reduced: *p.Contractual + p.WrittenOff, Balance: p.OpenPayer + p.OpenDenied + p.OpenPatient - p.PayerCredit - p.PatientCredit, Sent: true}
		} else {
			d := json.NewDecoder(bytes.NewReader(r))
			d.DisallowUnknownFields()
			if err := d.Decode(&s); err != nil {
				return nil, no("claim %d of %s: %v", i+1, filepath.Base(path), err)
			}
		}
		if s.ClaimID == "" {
			return nil, no("claim %d of %s has no claim_id", i+1, filepath.Base(path))
		}
		out = append(out, s)
	}
	return out, nil
}

func stands(cs []*load.Claim, trips []*load.Trip) map[string]*Stand {
	date := map[string]string{}
	for _, t := range trips {
		date[t.TripID] = t.Date
	}
	out := map[string]*Stand{}
	for _, c := range cs {
		if c.CopyOf != "" {
			continue
		}
		out[c.ClaimID] = &Stand{ClaimID: c.ClaimID, TripID: c.TripID, Charge: c.Charge, Paid: c.PayerPaid + c.PatientPaid + c.OtherPaid, Reduced: c.Adjusted + c.WrittenOff, Balance: c.Balance, Sent: c.Status != "not_billed" && c.Status != "void", date: date[c.TripID]}
	}
	return out
}

// Compare holds a fresh export of the old system against the live books and what
// the new software did since. It writes a report and changes nothing else.
func (o *Office) Compare(dir, activity string) (*Comparison, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	live, version, err := o.Live()
	if err != nil {
		return nil, err
	}
	if live == nil {
		return nil, no("nothing is live yet")
	}
	s, err := o.Settings()
	if err != nil {
		return nil, err
	}
	f, err := read(dir)
	if err != nil {
		return nil, err
	}
	if len(f.Unread) > 0 || len(f.Sources) == 0 {
		return nil, no("every file of the fresh export must be readable: %v", f.Unread)
	}
	ids := map[string]string{}
	if err := books.ReadJSON(o.file("ids.json"), &ids); err != nil {
		return nil, err
	}
	res, _, err := o.build(f, ids)
	if err != nil {
		return nil, err
	}
	was, now := stands(res.Claims, res.Trips), stands(live.Claims, live.Trips)
	mine := map[string]bool{} // claims the new software itself has worked on
	if activity != "" {
		as, err := readActivity(activity)
		if err != nil {
			return nil, err
		}
		trip := map[string]*load.Trip{}
		for _, t := range live.Trips {
			trip[t.TripID] = t
		}
		for _, a := range as {
			a := a
			if h := now[a.ClaimID]; h != nil {
				a.TripID, a.date = h.TripID, h.date
			} else {
				mine[a.ClaimID] = true
				if t := trip[a.TripID]; t != nil {
					a.date = t.Date
				}
			}
			now[a.ClaimID] = &a
		}
	}
	c := &Comparison{On: o.Today, Version: version, By: map[string]int{}, Differences: []Difference{}}
	say := func(what string, a, b *Stand, f string, x ...any) {
		d := Difference{What: what, Old: a, New: b, Text: fmt.Sprintf(f, x...)}
		for _, s := range []*Stand{a, b} {
			if s != nil {
				d.TripID, d.ClaimID = s.TripID, s.ClaimID
			}
		}
		c.Differences = append(c.Differences, d)
		c.By[what]++
	}
	sum := func(t *Totals2, s *Stand) {
		t.Claims++
		t.Charge += s.Charge
		t.Paid += s.Paid
		t.Reduced += s.Reduced
		t.Balance += s.Balance
	}
	oldTrip := map[string]*Stand{}
	for _, id := range order(was) {
		if x := was[id]; x.TripID != "" && x.Sent {
			oldTrip[x.TripID] = x
		}
	}
	for _, id := range order(was) {
		a := was[id]
		b := now[id]
		sum(&c.Old, a)
		if s.CutoverOn != "" && a.date >= s.CutoverOn && a.Sent {
			say("billed_by_wrong_system", a, b, "claim %s: the trip is on %s, after the cutover on %s, and the old system billed it", id, a.date, s.CutoverOn)
			if b == nil {
				continue
			}
		}
		if b == nil {
			say("missing_in_new", a, nil, "claim %s for %s", id, value.Money(a.Charge))
			continue
		}
		sum(&c.New, b)
		n := len(c.Differences)
		if a.Charge != b.Charge {
			say("charge_differs", a, b, "claim %s: old %s, new %s", id, value.Money(a.Charge), value.Money(b.Charge))
		}
		if a.Paid != b.Paid {
			say("paid_differs", a, b, "claim %s: old %s, new %s", id, value.Money(a.Paid), value.Money(b.Paid))
		}
		if a.Reduced != b.Reduced {
			say("adjusted_differs", a, b, "claim %s: old %s, new %s", id, value.Money(a.Reduced), value.Money(b.Reduced))
		}
		if len(c.Differences) == n && a.Balance != b.Balance {
			say("balance_differs", a, b, "claim %s: old %s, new %s", id, value.Money(a.Balance), value.Money(b.Balance))
		}
		if len(c.Differences) == n {
			c.Agree++
		}
	}
	for _, id := range order(now) {
		b := now[id]
		if was[id] != nil {
			continue
		}
		if !mine[id] {
			sum(&c.New, b)
			say("missing_in_old", nil, b, "claim %s for %s", id, value.Money(b.Charge))
			continue
		}
		if a := oldTrip[b.TripID]; a != nil && b.Sent {
			say("billed_by_both", a, b, "trip %s: the old system has claim %s and the new one sent claim %s", b.TripID, a.ClaimID, id)
			continue
		}
		if s.CutoverOn != "" && b.date != "" && b.date < s.CutoverOn {
			say("billed_by_wrong_system", nil, b, "claim %s: the trip is on %s, before the cutover on %s, and the new software billed it", id, b.date, s.CutoverOn)
			continue
		}
		c.OnlyNew++
	}
	rank := map[string]int{}
	for i, w := range WhatDiffers {
		rank[w.Name] = i
	}
	sort.SliceStable(c.Differences, func(i, j int) bool { return rank[c.Differences[i].What] < rank[c.Differences[j].What] })
	c.Clean = len(c.Differences) == 0
	if err := os.MkdirAll(o.file("side-by-side"), 0o700); err != nil {
		return nil, err
	}
	return c, books.WriteJSON(filepath.Join(o.file("side-by-side"), o.Today+".json"), c)
}

func order(m map[string]*Stand) []string {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

// SideBySide is where the double running stands.
type SideBySide struct {
	Days     []Comparison `json:"days"` // newest first, without the single differences
	InARow   int          `json:"clean_days_in_a_row"`
	Needed   int          `json:"clean_days_needed"`
	Finished bool         `json:"finished"`
}

// Side reads the comparisons made so far.
func (o *Office) Side() (*SideBySide, error) {
	s, err := o.Settings()
	if err != nil {
		return nil, err
	}
	out := &SideBySide{Days: []Comparison{}, Needed: s.CleanNeeded}
	ns, err := filepath.Glob(filepath.Join(o.file("side-by-side"), "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ns)))
	live, err := o.shelf().Live()
	if err != nil {
		return nil, err
	}
	row := true
	for _, n := range ns {
		var c Comparison
		if err := books.ReadJSON(n, &c); err != nil {
			return nil, err
		}
		c.Differences = nil
		if row = row && c.Clean; row && live > 0 {
			out.InARow++
		}
		out.Days = append(out.Days, c)
	}
	log, err := o.Log()
	if err != nil {
		return nil, err
	}
	for _, e := range log {
		switch e.What {
		case "finished_side_by_side":
			out.Finished = true
		case "went_live", "undone":
			out.Finished = false
		}
	}
	return out, nil
}

// Finish ends the time in which both systems run.
func (o *Office) Finish(person, note string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if strings.TrimSpace(person) == "" {
		return no("give the name of the person who decides this")
	}
	s, err := o.Side()
	if err != nil {
		return err
	}
	if s.Finished {
		return no("the side by side time has already ended")
	}
	if s.InARow < s.Needed {
		return no("%d clean days in a row are needed and there are %d", s.Needed, s.InARow)
	}
	return o.shelf().Note("finished_side_by_side", person, o.Now(), note)
}
