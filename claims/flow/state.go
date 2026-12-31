// Package flow runs a claim from "ready" to "the payer has it": it sends files,
// reads what comes back, corrects the refusals it can prove, and hands the rest
// to a person with a plain reason.
package flow

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/hold"
	"loadedmile/claims/x12"
)

// Where a claim stands.
const (
	Sending      = "sending"      // written down just before the upload starts
	Sent         = "sent"         // delivered, no answer yet
	Received     = "received"     // its format passed
	ClearingTook = "at_payer"     // the clearinghouse passed it on
	PayerTook    = "accepted"     // the payer accepted it for processing
	WasRejected  = "rejected"     // refused, and a correction is about to be tried
	NeedsPerson  = "needs_person" // stopped, with a reason
	Mailed       = "mailed"       // on paper, so no reply file will come
)

// State is everything remembered between runs, kept in one JSON file.
type State struct {
	NextControl int                `json:"next_control"`
	Claims      map[string]*Record `json:"claims"`
	Files       map[string]*Sheet  `json:"files"`                   // by our own file name
	Replies     map[string]string  `json:"replies"`                 // reply file name to what we did with it
	Sizes       map[string]int64   `json:"reply_sizes,omitempty"`   // of replies that may have been cut short, so that the rest is read too
	Early       map[string]string  `json:"early_replies,omitempty"` // replies that wait for the one that names their file, and since when
	Log         []Event            `json:"log"`

	lastNote map[string]string // what the log last said about each claim
}

// Record is one claim and every time it was sent.
type Record struct {
	ClaimID  string          `json:"claim_id"`
	AgencyID string          `json:"agency_id"`
	TripID   string          `json:"trip_id"`
	TripIDs  []string        `json:"trip_ids,omitempty"` // when the claim holds several
	Status   string          `json:"status"`
	Reason   string          `json:"reason,omitempty"`
	Sources  []engine.Source `json:"sources,omitempty"`
	Attempts []*Attempt      `json:"attempts"`
	Reopened []string        `json:"reopened,omitempty"` // corrections for which Medicare was asked to reopen the claim
}

func (r *Record) last() *Attempt { return r.Attempts[len(r.Attempts)-1] }

// round is every sending since the payer last decided the claim. Answers from
// before that belong to a claim that is over.
func (r *Record) round() []*Attempt {
	for i := len(r.Attempts) - 1; i > 0; i-- {
		if r.Attempts[i].Correction != "" {
			return r.Attempts[i:]
		}
	}
	return r.Attempts
}

// Attempt is one sending of a claim.
type Attempt struct {
	FileName   string        `json:"file_name"`
	SetControl string        `json:"set_control"`
	BatchRef   string        `json:"batch_ref"`
	SentAt     string        `json:"sent_at"`
	Changes    []Change      `json:"changes,omitempty"`            // what was corrected before this sending
	Correction string        `json:"corrected_claim_id,omitempty"` // set when the payer had already decided the claim and this one corrects it
	ApprovedBy string        `json:"approved_by,omitempty"`
	Why        string        `json:"why,omitempty"`
	Answers    []Answer      `json:"answers"`
	Claim      *engine.Claim `json:"claim"`
}

// Answer is one reply about one attempt.
type Answer struct {
	Reply   string           `json:"reply_file"`
	Kind    string           `json:"kind"`
	From    string           `json:"from"`
	Status  string           `json:"status"`
	Codes   []x12.StatusCode `json:"codes,omitempty"`
	Errors  []x12.FieldError `json:"errors,omitempty"`
	Message string           `json:"message"`

	// What a payer wants to see when it says that a claim came too late.
	On          engine.Date `json:"on,omitempty"`
	By          string      `json:"by,omitempty"`
	PayerNumber string      `json:"payer_claim_number,omitempty"`
	AsReceived  string      `json:"as_received,omitempty"`
}

// Change is one field that differs from the last sending.
type Change struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// Sheet is one file we made.
type Sheet struct {
	Control  string   `json:"control_number"`
	FileID   string   `json:"office_ally_file_id,omitempty"`
	ClaimIDs []string `json:"claim_ids"`
}

// Event is one line of the history.
type Event struct {
	At      string `json:"at"`
	ClaimID string `json:"claim_id,omitempty"`
	What    string `json:"what"`
}

func newState() *State {
	return &State{NextControl: 1, Claims: map[string]*Record{}, Files: map[string]*Sheet{}, Replies: map[string]string{}, Log: []Event{}}
}

// Store keeps the state on disk and lets one run at a time touch it.
type Store struct {
	Path string
	lock *hold.Lock
	*State
}

// OpenStore reads the state file, or starts a new one.
func OpenStore(path string) (*Store, error) {
	s := &Store{Path: path, State: newState()}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	var err error
	if s.lock, err = hold.Take(path + ".lock"); errors.Is(err, hold.ErrHeld) {
		return nil, fmt.Errorf("another run is using %s", path)
	} else if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(raw, s.State)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		s.lock.Release()
		return nil, fmt.Errorf("could not read %s: %w", path, err)
	}
	// A run that stopped halfway through an upload leaves this mark. Nobody
	// knows whether the file arrived, so it must not simply go again.
	for _, r := range s.Claims {
		if r.Status == Sending {
			r.stop("The last run stopped during the upload, so this claim may or may not have arrived. Ask Office Ally whether it has file "+r.last().FileName+".", "office-ally")
		}
	}
	return s, nil
}

// Save replaces the file in one step, so a crash leaves the old one whole.
func (s *Store) Save() error {
	raw, err := json.Marshal(s.State)
	if err != nil {
		return err
	}
	tmp := s.Path + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, s.Path); err != nil {
		return err
	}
	// The new name has to be on the disk too. Otherwise a power cut just after an
	// upload could bring the old state back, and the claims would go a second time.
	// Windows and some network drives cannot do this, and go without.
	if d, err := os.Open(filepath.Dir(s.Path)); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// Close lets the next run in.
func (s *Store) Close() { s.lock.Release() }

func (s *State) note(at time.Time, claimID, what string) {
	if s.lastNote == nil {
		s.lastNote = make(map[string]string, len(s.Claims))
		for _, e := range s.Log {
			s.lastNote[e.ClaimID] = e.What
		}
	}
	if last, ok := s.lastNote[claimID]; ok && last == what {
		return // nothing new since last time
	}
	s.lastNote[claimID] = what
	s.Log = append(s.Log, Event{at.UTC().Format(time.RFC3339), claimID, what})
}

func (r *Record) stop(why string, src ...string) {
	r.Status, r.Reason, r.Sources = NeedsPerson, why, engine.Src(src...)
}

// History turns the state into the list the duplicate and repeating trip rules read.
func (s *State) History() []engine.PriorClaim {
	list := make([]*Record, 0, len(s.Claims))
	for _, r := range s.Claims {
		list = append(list, r)
	}
	return history(list)
}

func history(list []*Record) []engine.PriorClaim {
	out := make([]engine.PriorClaim, 0, len(list))
	for _, r := range list {
		if len(r.Attempts) == 0 {
			continue
		}
		c := r.last().Claim
		p := engine.PriorClaim{ClaimID: r.ClaimID, AgencyID: r.AgencyID, TripID: r.TripID, MemberID: c.Payer.MemberID, NPI: c.Agency.NPI, DateOfService: c.DateOfService,
			HCPCS: c.Lines[0].HCPCS, RouteModifier: c.Lines[0].Route(), TotalCents: c.TotalCents, Status: r.Status}
		if r.Status == WasRejected {
			p.Status = "being_corrected" // Poll owns it, so Send must leave it alone
		}
		for i, id := range c.TripIDs() { // every trip on a claim has been billed
			p.TripID = id
			if i > 0 {
				p.HCPCS, p.RouteModifier = lineOf(c, id)
			}
			out = append(out, p)
		}
	}
	return out
}

func lineOf(c *engine.Claim, tripID string) (code, route string) {
	for _, l := range c.Lines {
		if l.TripID == tripID {
			return l.HCPCS, l.Route()
		}
	}
	return "", ""
}
