package parts

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"loadedmile/claims/engine"
	compliance "loadedmile/compliance/engine"
)

// GuardAsk is one claim with everything needed to judge it, just before it goes.
type GuardAsk struct {
	Agency         *Agency
	Trip           *engine.Trip
	Claim          *engine.Claim // under the number the payer will see
	Narrative      string
	SignatureImage string // SHA-256 of the drawing, so a copied one shows
	Replaces       string // the claim this one corrects
	Drops          string // an earlier number for this claim, which never went out
	Stayed         string // why this very claim, cleared before, never left
	Near           []Neighbour
	Late           []Late // changes since the crew finished the chart
	Apart          *Apart // other trips of that day that a person says were different trips
	Today          string
}

// Apart is a person's word that some trips are not copies of this one.
type Apart struct {
	Trips     []string
	By, Words string
}

// Neighbour is another trip by the same person near the same time.
type Neighbour struct {
	TripID, Date, From, To string
	SamePatient, SameCrew  bool
}

// Verdict is what the guard says. Stop holds the claim until it is fixed. Ask
// holds it until a person lets it go.
type Verdict struct {
	Stop, Ask []string
	// Own are the points of Ask that are only about corrections made by OwnBy, a
	// person in the office, who already answered for them with OwnWords.
	Own             []string
	OwnBy, OwnWords string
}

// Guard looks at every claim just before it is filed, and keeps proof that it did.
type Guard interface {
	Review(q *GuardAsk) (*Verdict, error)
	Sent(today string, claim *engine.Claim) error
	Release(agency, claim, person, today, words string) error
	Finished(agency, claim, date, outcome string, paid int64) error
	Duties(agency, today string) ([]Duty, error)
	Settle(a *DutyAnswer) error
	Extra(x *Extra) error
	Report(agency, today string) (any, error)
	Close() error
}

// BasicGuard catches the few things that are wrong whatever the rules say. It
// stands in when the compliance part is switched off.
type BasicGuard struct{}

var _, _ Guard = BasicGuard{}, (*Compliance)(nil)

func (BasicGuard) Sent(string, *engine.Claim) error                     { return nil }
func (BasicGuard) Release(string, string, string, string, string) error { return nil }
func (BasicGuard) Finished(string, string, string, string, int64) error { return nil }
func (BasicGuard) Close() error                                         { return nil }

func (BasicGuard) Review(q *GuardAsk) (*Verdict, error) {
	v, c := &Verdict{}, q.Claim
	var sum int64
	for _, l := range c.Lines {
		if l.ChargeCents <= 0 {
			v.Stop = append(v.Stop, "Line "+l.HCPCS+" has no charge.")
		}
		sum += l.ChargeCents
	}
	if sum != c.TotalCents {
		v.Stop = append(v.Stop, "The lines do not add up to the claim.")
	}
	for _, o := range q.Near {
		if o.SamePatient {
			v.Stop = append(v.Stop, "Trip "+o.TripID+" has the same patient on another ambulance at the same time.")
		}
	}
	return v, nil
}

// Compliance is the compliance part, running inside this program. It keeps a log
// of its own that shows any later change.
type Compliance struct {
	Lists string // folder with exclusion lists, named exclusions-YYYY-MM-DD.csv

	mu   sync.Mutex
	dir  string
	book *compliance.Book
	last string // the list the staff was last held against
	set  *Setup
}

// OpenCompliance opens the part's folder. Reading its log proves nothing in it was changed.
func OpenCompliance(dir, lists string, set *Setup) (*Compliance, error) {
	b, err := compliance.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("compliance: %w", err)
	}
	c := &Compliance{Lists: lists, dir: dir, book: b, set: set}
	raw, err := os.ReadFile(filepath.Join(dir, "screened"))
	if err == nil {
		c.last = string(raw)
	}
	return c, nil
}

func (c *Compliance) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.book.Close()
}

var listName = regexp.MustCompile(`^exclusions-(\d{4}-\d{2}-\d{2})\.csv$`)

// screen holds all staff against the newest exclusion list, once for each list.
func (c *Compliance) screen(today string) error {
	list, err := os.ReadDir(c.Lists)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil // without a list the part itself asks a person about each claim
		}
		return err
	}
	name, date := "", ""
	for _, e := range list {
		if m := listName.FindStringSubmatch(e.Name()); m != nil && m[1] > date && m[1] <= today {
			name, date = e.Name(), m[1]
		}
	}
	if name == "" || name <= c.last {
		return nil
	}
	for _, a := range c.set.Agencies {
		in := compliance.StaffIn{AgencyID: a.AgencyID}
		for _, p := range a.Crew {
			first, last, _ := strings.Cut(p.Name, " ")
			in.Staff = append(in.Staff, compliance.Staff{AgencyID: a.AgencyID, StaffID: p.UserID, FirstName: first, LastName: last, ChartName: p.Name, BirthDate: compliance.Date(p.BirthDate),
				Certificates: []compliance.Certificate{{Level: p.Level, Number: p.CertNumber, State: a.Billing.Address.State, From: compliance.Date(p.CertFrom), To: compliance.Date(p.CertTo)}}})
		}
		if _, err := c.book.StaffLoad(in); err != nil {
			return fmt.Errorf("compliance: %w", err)
		}
	}
	if _, err := c.book.Screen(compliance.ScreenIn{AsOf: compliance.Date(today), Path: filepath.Join(c.Lists, name), ListDate: compliance.Date(date)}); err != nil {
		return fmt.Errorf("compliance: %w", err)
	}
	c.last = name
	return os.WriteFile(filepath.Join(c.dir, "screened"), []byte(name), 0o600)
}

// same carries a value over to the compliance part's own types. Both parts use
// the same field names, so the JSON is the same.
func same(from, to any) error {
	raw, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, to)
}

func (c *Compliance) check(q *GuardAsk) (*compliance.ClaimResult, *compliance.Claim, error) {
	in := compliance.CheckIn{AsOf: compliance.Date(q.Today), Agencies: make([]compliance.Agency, 1), Trips: make([]compliance.Trip, 1), Claims: make([]compliance.Claim, 1),
		ChartNotes: []compliance.ChartNote{{AgencyID: q.Agency.AgencyID, TripID: q.Trip.TripID, Narrative: q.Narrative, SignatureImage: q.SignatureImage, CodedBy: "software:claims"}}}
	for _, l := range q.Late {
		in.ChartNotes[0].Changes = append(in.ChartNotes[0].Changes, compliance.ChartChange{Field: l.Field, Author: l.Author, Date: compliance.Date(l.Date), Labelled: ptr(true), Reason: l.Reason})
	}
	if err := errors.Join(same(q.Agency.Billing, &in.Agencies[0]), same(q.Trip, &in.Trips[0]), same(q.Claim, &in.Claims[0])); err != nil {
		return nil, nil, err
	}
	if q.Replaces != "" {
		in.Replaces = []compliance.Replacement{{AgencyID: q.Agency.AgencyID, ClaimID: q.Claim.ClaimID, Replaces: q.Replaces}}
	}
	if q.Drops != "" {
		in.Dropped = []compliance.ClaimRef{{AgencyID: q.Agency.AgencyID, ClaimID: q.Drops}}
	}
	if q.Stayed != "" {
		in.NeverLeft = []compliance.Stayed{{ClaimRef: compliance.ClaimRef{AgencyID: q.Agency.AgencyID, ClaimID: q.Claim.ClaimID}, Why: q.Stayed}}
	}
	out, err := c.book.Check(in)
	if err != nil {
		return nil, nil, fmt.Errorf("compliance: %w", err)
	}
	return &out.Results[0], &in.Claims[0], nil
}

func (c *Compliance) Review(q *GuardAsk) (*Verdict, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.screen(q.Today); err != nil {
		return nil, err
	}
	r, _, err := c.check(q)
	if err != nil {
		return nil, err
	}
	v := &Verdict{}
	for _, f := range r.Findings {
		switch say := f.Check + ": " + f.Why; f.Result {
		case "stop":
			v.Stop = append(v.Stop, say)
		case "review":
			v.Ask = append(v.Ask, say)
			if x := q.Apart; x != nil && f.Check == "duplicate" && slices.ContainsFunc(x.Trips, func(id string) bool { return strings.HasPrefix(f.Why, "Trip "+id+" had the same patient") }) {
				v.Own, v.OwnBy, v.OwnWords = append(v.Own, say), x.By, x.Words
			}
			for _, l := range q.Late {
				if f.Check == "chart_changes" && q.Agency.Person(l.Author) != nil && strings.HasPrefix(f.Why, l.Author+" changed the chart (") && !slices.Contains(v.Own, say) {
					v.Own, v.OwnBy, v.OwnWords = append(v.Own, say), l.Author, l.Reason
				}
			}
		}
	}
	return v, nil
}

// Release writes into the part's log which person let a claim go, and why. That
// part lets no program do this, and neither do we: person is always someone who
// answered the question with a key of their own.
func (c *Compliance) Release(agency, claim, person, today, words string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, pass, err := c.signer(agency, person)
	if err != nil {
		return err
	}
	if len(strings.Fields(words)) < 3 {
		words = "Looked at it: " + words + " (no longer reason given)"
	}
	if _, err := c.book.Release(compliance.ReleaseIn{Signer: compliance.Signer{By: id, Passphrase: pass}, ClaimRef: compliance.ClaimRef{AgencyID: agency, ClaimID: claim}, AsOf: compliance.Date(today), Reason: words}); err != nil {
		return fmt.Errorf("compliance: %w", err)
	}
	return nil
}

// signer finds a person's sign-in to the compliance part. It is made once and kept
// in a file only this program can read. What they may do there follows what they
// may do here.
func (c *Compliance) signer(agency, person string) (id, pass string, err error) {
	path := filepath.Join(c.dir, "people.json")
	keep := map[string]string{}
	if raw, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(raw, &keep); err != nil {
			return "", "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}
	id = strings.ToLower(agency + "-" + strings.ReplaceAll(person, " ", "-"))
	may := []string{"claims", "manage", "samples"}
	for i := range c.set.Agencies {
		if p := c.set.Agencies[i].Person(person); c.set.Agencies[i].AgencyID == agency && p != nil && p.Can("refund") {
			may = append(may, "refunds", "screens")
		}
	}
	list, err := c.book.People(struct{}{})
	if err != nil {
		return "", "", err
	}
	in := compliance.PeopleSetIn{People: []compliance.PersonIn{{PersonID: id, Name: person, May: may}}}
	for _, p := range list.People {
		if p.PersonID == id && p.Active && keep[id] != "" && slices.Equal(p.May, may) {
			return id, keep[id], nil
		}
		if in.By == "" && keep[p.PersonID] != "" {
			in.Signer = compliance.Signer{By: p.PersonID, Passphrase: keep[p.PersonID]}
		}
	}
	if keep[id] == "" {
		// The file first: a crash in between leaves a passphrase that is used the next time.
		keep[id] = rand.Text()
		raw, err := json.Marshal(keep)
		if err != nil {
			return "", "", err
		}
		if err := errors.Join(os.WriteFile(path+".new", raw, 0o600), os.Rename(path+".new", path)); err != nil {
			return "", "", err
		}
	}
	in.People[0].Passphrase = keep[id]
	if _, err := c.book.PeopleSet(in); err != nil {
		return "", "", fmt.Errorf("compliance: %w", err)
	}
	return id, keep[id], nil
}

// Sent is the part's last gate. It logs the claim as sent, once.
func (c *Compliance) Sent(today string, claim *engine.Claim) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	in := compliance.SendIn{AsOf: compliance.Date(today), Claims: make([]compliance.Claim, 1)}
	if err := same(claim, &in.Claims[0]); err != nil {
		return err
	}
	out, err := c.book.Send(in)
	if err != nil {
		return fmt.Errorf("compliance: %w", err)
	}
	for _, why := range out.Results[0].Why {
		if strings.HasPrefix(why, "This claim was already sent") {
			continue // told twice after a crash
		}
		return &Refused{Status: 409, Code: "compliance", Text: why}
	}
	return nil
}

// Finished records that a payer decided. The monthly samples are drawn from these.
func (c *Compliance) Finished(agency, claim, date, outcome string, paid int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.book.Finish(compliance.FinishIn{Claims: []compliance.FinishClaim{{ClaimRef: compliance.ClaimRef{AgencyID: agency, ClaimID: claim}, FinishedDate: compliance.Date(date), Outcome: outcome, PaidCents: paid}}})
	if err != nil {
		return &Refused{Status: 409, Code: "compliance", Text: err.Error()}
	}
	return nil
}
