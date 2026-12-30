package parts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"loadedmile/claims/engine"
)

// Nothing in the repository covers the connections in this file yet. Each one
// is an interface and a simple stand-in that talks to the pretend outside world
// in test mode. Swap in a real vendor by writing the same few methods.

// ErrNotConnected means the connection has not been set up. Work that needs it
// waits, and the status page says so.
var ErrNotConnected = errors.New("not connected")

// ---- who covers the patient ----

// Eligibility asks who covered a person on one day.
type Eligibility interface {
	Check(ctx context.Context, q CoverageQuestion) (*Coverage, error)
}

type CoverageQuestion struct {
	AgencyID    string `json:"agency_id"`
	TripID      string `json:"trip_id"`
	LastName    string `json:"last_name"`
	FirstName   string `json:"first_name"`
	BirthDate   string `json:"birth_date"`
	Sex         string `json:"sex"`
	ServiceDate string `json:"service_date"`
	PayerName   string `json:"payer_name"` // what the patient or the crew wrote down
	MemberID    string `json:"member_id"`
}

// Coverage is the answer. An empty list means a full search found nothing.
type Coverage struct {
	CheckedOn string  `json:"checked_on"`
	Covers    []Cover `json:"covers"`
}

// Cover is one policy in force that day, with the payer's own spelling.
type Cover struct {
	OfficeAllyID  string            `json:"office_ally_payer_id"`
	MemberID      string            `json:"member_id"`
	LastName      string            `json:"last_name"`
	FirstName     string            `json:"first_name"`
	BirthDate     string            `json:"birth_date"`
	Sex           string            `json:"sex"`
	MedicareBasis string            `json:"medicare_basis,omitempty"`
	SNFPartA      *bool             `json:"snf_part_a_stay,omitempty"`
	QMB           bool              `json:"qmb,omitempty"`
	QMBOnly       *bool             `json:"qmb_only,omitempty"`
	GroupPlan     *engine.GroupPlan `json:"group_plan,omitempty"`
	TexasPlan     *bool             `json:"texas_regulated_plan,omitempty"`
	Authorization *Approval         `json:"authorization,omitempty"` // what the payer has on file for the trip
}

// Approval is a prior authorization as the payer reports it.
type Approval struct {
	Number      string `json:"number"`
	Decision    string `json:"decision"`
	From        string `json:"valid_from"`
	To          string `json:"valid_to"`
	RequestedBy string `json:"requested_by"`
}

// ---- the bank ----

// Bank lists deposits in the order the bank published them.
type Bank interface {
	After(ctx context.Context, agency string, cursor int64) ([]Deposit, error)
}

// Deposit is one line of the bank's own list. A line with a deposit_id seen
// before corrects the earlier one.
type Deposit struct {
	Seq         int64  `json:"seq"`
	DepositID   string `json:"deposit_id"`
	AgencyID    string `json:"agency_id"`
	Date        string `json:"date"`
	AmountCents int64  `json:"amount_cents"`
	Trace       string `json:"trace"`
}

// ---- letters and faxes to payers ----

// Post delivers appeals, records, questions and refunds. The same letter_id is
// one letter, however often it is handed over.
type Post interface {
	Send(ctx context.Context, l Letter) error
}

type Letter struct {
	LetterID    string `json:"letter_id"`
	Kind        string `json:"kind"` // appeal, records, question, refund
	AgencyID    string `json:"agency_id"`
	NPI         string `json:"npi"`
	ClaimNumber string `json:"claim_number"` // the number this payer knows
	PayerID     string `json:"office_ally_payer_id"`
	PayerClaim  string `json:"payer_claim_number,omitempty"`
	AmountCents int64  `json:"amount_cents"`
	Text        string `json:"text"`
}

// Outside is the stand-in for all three. It speaks to the pretend outside world.
type Outside struct{ Remote }

func (o *Outside) on() error {
	if o == nil || o.URL == "" && o.Handler == nil {
		return ErrNotConnected
	}
	return nil
}

func (o *Outside) Check(ctx context.Context, q CoverageQuestion) (*Coverage, error) {
	if err := o.on(); err != nil {
		return nil, err
	}
	c := &Coverage{}
	return c, o.do(ctx, "POST", "/eligibility", nil, q, c)
}

func (o *Outside) After(ctx context.Context, agency string, cursor int64) ([]Deposit, error) {
	if err := o.on(); err != nil {
		return nil, err
	}
	var out struct {
		Deposits []Deposit `json:"deposits"`
	}
	b, _ := json.Marshal(cursor)
	err := o.do(ctx, "GET", "/bank/deposits?agency_id="+url.QueryEscape(agency)+"&after="+string(b), nil, nil, &out)
	return out.Deposits, err
}

func (o *Outside) Send(ctx context.Context, l Letter) error {
	if err := o.on(); err != nil {
		return err
	}
	return o.do(ctx, "POST", "/letters", nil, l, nil)
}

// ---- the mailroom's folder ----

// MailFolder reads what the mailroom part wrote: <out>/clear/*.json. Papers the
// mailroom is unsure about stay in its own review screen until a person clears them.
type MailFolder struct {
	Dir string

	mu   sync.Mutex
	took map[string]bool
}

func (m *MailFolder) New(_ context.Context, agency string) ([]Paper, error) {
	list, err := os.ReadDir(filepath.Join(m.Dir, "clear"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Paper{}
	for _, e := range list {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		m.mu.Lock()
		done := m.took[agency+"/"+id]
		m.mu.Unlock()
		if !ok || done {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(m.Dir, "clear", e.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue // moved on since we listed the folder
		}
		if err != nil {
			return nil, err
		}
		var p Paper
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		if p.Match.AgencyID != agency {
			m.Took(agency, id) // another agency's paper
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// Took only saves time. The database remembers which papers were filed.
func (m *MailFolder) Took(agency, docID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.took == nil {
		m.took = map[string]bool{}
	}
	m.took[agency+"/"+docID] = true
}

// ---- compliance ----

// Guard looks at every claim just before it is filed. The compliance part is
// still being built, so BasicGuard stands in for it.
type Guard interface {
	// Review returns reasons to stop. An empty list lets the claim go.
	Review(c *engine.Claim, others []Neighbour) []string
}

// Neighbour is another trip by the same person or crew near the same time.
type Neighbour struct {
	TripID, Date, From, To string
	SamePatient, SameCrew  bool
}

// BasicGuard catches the few things that are wrong whatever the rules say.
type BasicGuard struct{}

func (BasicGuard) Review(c *engine.Claim, others []Neighbour) []string {
	why := []string{}
	var sum int64
	for _, l := range c.Lines {
		if l.ChargeCents <= 0 {
			why = append(why, "Line "+l.HCPCS+" has no charge.")
		}
		sum += l.ChargeCents
	}
	if sum != c.TotalCents {
		why = append(why, "The lines do not add up to the claim.")
	}
	for _, o := range others {
		if o.SamePatient {
			why = append(why, "Trip "+o.TripID+" has the same patient on another ambulance at the same time.")
		} else if o.SameCrew {
			why = append(why, "Trip "+o.TripID+" has the same crew at the same time.")
		}
	}
	return why
}
