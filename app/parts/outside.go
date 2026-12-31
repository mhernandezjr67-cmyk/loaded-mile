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
	// Rule tells coverage what a person found out about one of its problems.
	Rule(ctx context.Context, r Ruling) error
}

// ClaimStatuses asks a payer what became of a claim. A part that answers for
// coverage may do this too; without it a person phones.
type ClaimStatuses interface {
	Status(ctx context.Context, q StatusQuestion) (*ClaimStatus, error)
}

// StatusQuestion is the coverage part's question about one claim (276).
type StatusQuestion struct {
	AgencyID         string `json:"agency_id"`
	TripID           string `json:"trip_id"`
	ClaimID          string `json:"claim_id"` // the number exactly as the payer got it
	PayerID          string `json:"payer_id"`
	PayerClaimNumber string `json:"payer_claim_number"`
	LastName         string `json:"last_name"`
	FirstName        string `json:"first_name"`
	BirthDate        string `json:"birth_date"`
	Sex              string `json:"sex"`
	MemberID         string `json:"member_id"`
	ServiceDate      string `json:"service_date"`
	ServiceEnd       string `json:"service_end"`
	ChargeCents      int64  `json:"charge_cents"`
	SentOn           string `json:"sent_on"`
	AcceptedOn       string `json:"accepted_on"`
	FileBy           string `json:"file_by"`
}

// ClaimStatus is the payer's word (277), and what follows from it.
type ClaimStatus struct {
	Status      string `json:"status"`
	Why         string `json:"why"`
	Next        string `json:"next"` // wait, find_payment, get_remittance or person
	LookAgain   string `json:"look_again_on"`
	ActBy       string `json:"act_by,omitempty"`
	Slow        bool   `json:"slow"`
	PaidCents   *int64 `json:"paid_cents"`
	PaidOn      string `json:"paid_on"`
	CheckNumber string `json:"check_number"`
}

// Ruling is a person's word on one problem of a check, such as "he never had Medicare".
type Ruling struct {
	AgencyID  string `json:"agency_id"`
	ProblemID string `json:"problem_id"`
	Person    string `json:"person"`
	Date      string `json:"date"`
	Reason    string `json:"reason"`
}

// CoverProblem is one thing that kept a check from finishing.
type CoverProblem struct {
	ProblemID string `json:"problem_id"`
	Code      string `json:"code"`
	PayerID   string `json:"payer_id"`
	Why       string `json:"why"`
}

// CoverProblems reads what coverage says stood in the way.
func CoverProblems(r *Refused) []CoverProblem {
	var x struct {
		Result struct {
			Problems []CoverProblem `json:"problems"`
		} `json:"result"`
	}
	if json.Unmarshal(r.Body, &x) != nil {
		return nil
	}
	return x.Result.Problems
}

// Card is one insurance card as somebody read it.
type Card struct {
	PayerName string `json:"payer_name"`
	MemberID  string `json:"member_id"`
	LastName  string `json:"last_name,omitempty"` // on this card, when payers have the patient under two names
	FirstName string `json:"first_name,omitempty"`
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
	OtherCards  []Card `json:"other_cards,omitempty"` // Medicare never names a supplement, so a second card is the only way to find one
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
	AddedOn       string            `json:"eligibility_added_date,omitempty"` // the day Medicaid was given, when that was after the trip
	// Insured is the policy holder when that is someone else, such as a parent.
	// The names above stay the patient's.
	Insured *Insured `json:"insured,omitempty"`
	// CoversInjury is what a car or work policy says about this injury. Nil: it did not say.
	CoversInjury  *bool     `json:"covers_this_injury,omitempty"`
	Authorization *Approval `json:"authorization,omitempty"` // what the payer has on file for the trip
}

// Insured is whose policy it is, in the names the coverage part uses.
type Insured struct {
	engine.Subscriber
	MemberID string `json:"member_id,omitempty"`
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

// ---- payment notices on paper ----

// Notices gives the payment files that a person made from notices on paper, and
// the slips of checks that went to the bank together.
type Notices interface {
	Files(ctx context.Context, agency string) ([]NoticeFile, error)
	File(ctx context.Context, name string) ([]byte, error)
	Slips(ctx context.Context, agency string) ([]Slip, error)
}

type NoticeFile struct {
	FileName string `json:"file_name"`
	MadeOn   string `json:"made_on"`
}

// Slip is one deposit of several checks, by their numbers.
type Slip struct {
	DepositID   string   `json:"deposit_id"`
	Date        string   `json:"date"`
	AmountCents int64    `json:"amount_cents"`
	Traces      []string `json:"traces"`
}

// PaperPay is the paperpay part.
type PaperPay struct{ Remote }

func (p *PaperPay) Files(ctx context.Context, agency string) ([]NoticeFile, error) {
	var out struct {
		Files []NoticeFile `json:"files"`
	}
	err := p.do(ctx, "GET", "/v1/files?agency_id="+url.QueryEscape(agency), nil, nil, &out)
	return out.Files, err
}

func (p *PaperPay) File(ctx context.Context, name string) ([]byte, error) {
	var raw json.RawMessage
	err := p.do(ctx, "GET", "/v1/files/"+url.PathEscape(name), nil, nil, &raw)
	return raw, err
}

func (p *PaperPay) Slips(ctx context.Context, agency string) ([]Slip, error) {
	var out struct {
		Deposits []Slip `json:"deposits"`
	}
	err := p.do(ctx, "GET", "/v1/deposits?agency_id="+url.QueryEscape(agency), nil, nil, &out)
	return out.Deposits, err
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
type Outside struct {
	Remote
	Coverage Remote // the coverage part's own address, for rulings; empty when it is the same one
}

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

func (o *Outside) Rule(ctx context.Context, r Ruling) error {
	if err := o.on(); err != nil {
		return err
	}
	to := &o.Coverage
	if to.URL == "" && to.Handler == nil {
		to = &o.Remote
	}
	return to.do(ctx, "POST", "/v1/rulings", nil, r, nil)
}

func (o *Outside) Status(ctx context.Context, q StatusQuestion) (*ClaimStatus, error) {
	if err := o.on(); err != nil {
		return nil, err
	}
	to := &o.Coverage
	if to.URL == "" && to.Handler == nil {
		to = &o.Remote
	}
	c := &ClaimStatus{}
	return c, to.do(ctx, "POST", "/v1/claim-status", nil, q, c)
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
