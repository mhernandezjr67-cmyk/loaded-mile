// Package check finds out who covered a patient on the day of a trip. It asks
// each payer that could, reads the answers, follows them to other payers, and
// says "nobody" only when every question was really answered.
package check

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"loadedmile/coverage/x12"
)

type Config struct {
	Test       bool     `json:"test"` // marks every question as a test
	SenderID   string   `json:"sender_id"`
	SenderName string   `json:"sender_name,omitempty"` // for claim status questions
	Agencies   []Agency `json:"agencies"`
	AskFirst   bool     `json:"ask_patient_first,omitempty"` // no card and nobody found: a person asks before the patient is billed
	Payers     []Payer  `json:"payers"`
	Connector  any      `json:"connector,omitempty"` // read by package link
}

type Agency struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
	NPI      string `json:"npi"`
}

type Payer struct {
	PayerID      string         `json:"payer_id"`
	Name         string         `json:"name"`
	OtherNames   []string       `json:"other_names,omitempty"` // as crews and other payers write it
	Kind         string         `json:"kind"`
	OfficeAllyID string         `json:"office_ally_payer_id"`
	AskAs        string         `json:"eligibility_payer_id"` // NM109 in the question
	ReceiverID   string         `json:"receiver_id"`
	Ask          string         `json:"ask"`      // always, from_65, or when_named
	Searches     [][]string     `json:"searches"` // each a set of facts this payer accepts, best first
	SendsSex     bool           `json:"send_sex,omitempty"`
	PastDays     int            `json:"past_days"`
	FutureDays   int            `json:"future_days"`
	ServiceTypes []string       `json:"service_types,omitempty"`
	Contracts    []string       `json:"contract_numbers,omitempty"` // Medicare Advantage, such as H1234
	Separators   x12.Separators `json:"separators,omitzero"`
	Auth         *AuthSetup     `json:"authorization_requests,omitempty"` // left out: use the payer's form
	Status       *StatusSetup   `json:"claim_status,omitempty"`           // left out: this payer cannot be asked about claims
}

// AuthSetup is how a payer takes requests to approve planned rides.
type AuthSetup struct {
	AskAs      string `json:"auth_payer_id"`
	ReceiverID string `json:"receiver_id"`
	DateCode   string `json:"date_code"`         // AAH, or 472 when the payer wants that
	Inquiry    string `json:"inquiry,omitempty"` // 28 or 51: how it takes the 278 inquiry; left out: it takes none
}

// StatusSetup is how a payer takes questions about claims.
type StatusSetup struct {
	AskAs      string `json:"status_payer_id"`
	ReceiverID string `json:"receiver_id"`
	WaitDays   int    `json:"wait_days"`  // how long after sending before asking
	AgainDays  int    `json:"again_days"` // how long before asking again
	SlowDays   int    `json:"slow_days"`  // when a claim has waited too long; 0 for never
	PastDays   int    `json:"past_days"`
}

// Question has the same fields as the coverage question of the app folder.
type Question struct {
	AgencyID    string `json:"agency_id"`
	TripID      string `json:"trip_id"`
	LastName    string `json:"last_name"`
	FirstName   string `json:"first_name"`
	BirthDate   string `json:"birth_date"`
	Sex         string `json:"sex"`
	ServiceDate string `json:"service_date"`
	PayerName   string `json:"payer_name"`
	MemberID    string `json:"member_id"`
	OtherCards  []Card `json:"other_cards,omitempty"` // such as a Medicare supplement
}

// Card is one more insurance card. The name is what stands on it when that is not
// the patient's name above: one payer may have the name from before a wedding.
type Card struct {
	PayerName string `json:"payer_name"`
	MemberID  string `json:"member_id"`
	LastName  string `json:"last_name,omitempty"`
	FirstName string `json:"first_name,omitempty"`
}

// Cover has the fields the app folder reads, and more after them.
type Cover struct {
	OfficeAllyID  string `json:"office_ally_payer_id"`
	MemberID      string `json:"member_id"`
	LastName      string `json:"last_name"`
	FirstName     string `json:"first_name"`
	BirthDate     string `json:"birth_date"`
	Sex           string `json:"sex"`
	MedicareBasis string `json:"medicare_basis,omitempty"`
	SNFPartA      *bool  `json:"snf_part_a_stay,omitempty"` // true, or left out: bills may not be in yet
	QMB           bool   `json:"qmb,omitempty"`
	QMBOnly       *bool  `json:"qmb_only,omitempty"`

	Authorization *Approval `json:"authorization,omitempty"` // this payer's decision about this trip, when we asked for one

	PayerID   string   `json:"payer_id"`
	Kind      string   `json:"kind"`
	Insured   *Insured `json:"insured,omitempty"` // when the policy is someone else's
	Corrected []string `json:"corrected"`         // facts the payer spells differently from the chart
	Notes     []string `json:"notes"`
}

// Approval is spelled the way the app folder reads it.
type Approval struct {
	Number      string `json:"number"`
	Decision    string `json:"decision"` // approved or denied
	From        string `json:"valid_from"`
	To          string `json:"valid_to"`
	RequestedBy string `json:"requested_by"`
}

type Insured struct {
	LastName     string  `json:"last_name"`
	FirstName    string  `json:"first_name"`
	MemberID     string  `json:"member_id"`
	BirthDate    string  `json:"birth_date"`
	Sex          string  `json:"sex"`
	Relationship string  `json:"patient_relationship_code"` // the claim's code: 01 spouse, 19 child, and so on
	Address      Address `json:"address"`
}

type Address struct {
	Street string `json:"street"`
	City   string `json:"city"`
	State  string `json:"state"`
	Zip    string `json:"zip"`
}

// Problem is something that keeps the search from being finished.
type Problem struct {
	ProblemID string `json:"problem_id"`
	Code      string `json:"code"`
	PayerID   string `json:"payer_id,omitempty"`
	Why       string `json:"why"`
	TryAgain  bool   `json:"try_again"` // true: the computer can retry; false: a person is needed
}

// Asked is one payer's result.
type Asked struct {
	PayerID string   `json:"payer_id"`
	Result  string   `json:"result"` // covered, not_covered, not_found, unsettled
	Why     string   `json:"why"`
	Because string   `json:"because"` // why this payer was asked
	Tries   int      `json:"tries"`
	Traces  []string `json:"traces"`

	wrong bool // it refused the patient's details, and better ones may help
	known int  // how many corrected versions of the patient it was asked with
}

type Result struct {
	CheckedOn string    `json:"checked_on"`
	Complete  bool      `json:"complete"`
	Covers    []Cover   `json:"covers"`
	Asked     []Asked   `json:"asked"`
	Problems  []Problem `json:"problems"`
	DeathDate string    `json:"death_date,omitempty"`
	Hospice   bool      `json:"hospice,omitempty"`

	// True when Medicare could not be asked, because only the card of the
	// patient's Medicare Advantage plan is known.
	HospiceUnknown bool `json:"hospice_unknown,omitempty"`

	// True when nobody was found, no card was named, and the chart does not say
	// that the patient pays alone. Then a payer nobody has thought of may exist.
	NotAsked bool `json:"insurance_not_asked,omitempty"`
}

// Ruling is a person's word on one problem, such as "she has no Medicare".
type Ruling struct {
	AgencyID  string `json:"agency_id"`
	ProblemID string `json:"problem_id"`
	Person    string `json:"person"`
	Date      string `json:"date"`
	Reason    string `json:"reason"`
}

var kinds = []string{"medicare", "medicare_advantage", "medicare_supplement", "texas_medicaid", "other_medicaid", "commercial", "auto_no_fault", "liability", "workers_comp", "va"}
var facts = []string{"member_id", "last_name", "first_name", "birth_date"}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (c *Config) Check() error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	if c.SenderID == "" {
		bad("sender_id is empty")
	}
	seen, oa, names := map[string]bool{}, map[string]bool{}, map[string]string{}
	for _, a := range c.Agencies {
		if a.AgencyID == "" || seen["a"+a.AgencyID] {
			bad("agency_id %q is empty or used twice", a.AgencyID)
		}
		seen["a"+a.AgencyID] = true
		if !validNPI(a.NPI) {
			bad("agency %s: npi %q is not a valid NPI", a.AgencyID, a.NPI)
		}
	}
	for _, p := range c.Payers {
		if p.PayerID == "" || seen["p"+p.PayerID] {
			bad("payer_id %q is empty or used twice", p.PayerID)
		}
		seen["p"+p.PayerID] = true
		if p.OfficeAllyID == "" || oa[p.OfficeAllyID] {
			bad("payer %s: office_ally_payer_id is empty or used twice", p.PayerID)
		}
		oa[p.OfficeAllyID] = true
		if !has(kinds, p.Kind) {
			bad("payer %s: kind %q is not known", p.PayerID, p.Kind)
		}
		if !has([]string{"always", "from_65", "when_named"}, p.Ask) {
			bad("payer %s: ask must be always, from_65 or when_named", p.PayerID)
		}
		if p.AskAs == "" || p.ReceiverID == "" || p.PastDays <= 0 {
			bad("payer %s needs eligibility_payer_id, receiver_id and past_days", p.PayerID)
		}
		if len(p.Searches) == 0 {
			bad("payer %s has no searches", p.PayerID)
		}
		for _, s := range p.Searches {
			for _, f := range s {
				if !has(facts, f) {
					bad("payer %s: search fact %q is not known", p.PayerID, f)
				}
			}
			if !has(s, "last_name") || !has(s, "member_id") && !(has(s, "first_name") && has(s, "birth_date")) {
				bad("payer %s: a search needs a last name, and a member number or first name and birth date", p.PayerID)
			}
		}
		if x := p.Auth; x != nil && (x.AskAs == "" || x.ReceiverID == "" || x.DateCode != "AAH" && x.DateCode != "472" || x.Inquiry != "" && x.Inquiry != "28" && x.Inquiry != "51") {
			bad("payer %s: authorization_requests needs auth_payer_id, receiver_id, date_code AAH or 472, and inquiry 28, 51 or nothing", p.PayerID)
		}
		if x := p.Status; x != nil && (x.AskAs == "" || x.ReceiverID == "" || x.WaitDays < 0 || x.AgainDays < 1 || x.SlowDays < 0 || x.PastDays < 1 || c.SenderName == "") {
			bad("payer %s: claim_status needs status_payer_id, receiver_id, again_days and past_days, and the setup needs sender_name", p.PayerID)
		}
		if err := p.Separators.Check(); err != nil {
			bad("payer %s: %v", p.PayerID, err)
		}
		for _, n := range append([]string{p.Name}, p.OtherNames...) {
			k := key(n)
			if k == "" {
				bad("payer %s has an empty name", p.PayerID)
			} else if o := names[k]; o != "" && o != p.PayerID {
				bad("the name %q belongs to two payers", n)
			}
			names[k] = p.PayerID
		}
	}
	return errors.Join(errs...)
}

// validNPI checks the last digit the way the national list does.
func validNPI(s string) bool {
	if len(s) != 10 {
		return false
	}
	sum := 24 // the fixed prefix 80840
	for i := range 10 {
		n := int(s[i] - '0')
		if s[i] < '0' || s[i] > '9' {
			return false
		}
		if i%2 == 0 {
			if n *= 2; n > 9 {
				n -= 9
			}
		}
		sum += n
	}
	return sum%10 == 0
}

func (q *Question) Check() error {
	switch {
	case q.AgencyID == "":
		return errors.New("agency_id is empty")
	case x12.Clean(q.LastName) == "":
		return errors.New("last_name is empty")
	case !isDay(q.ServiceDate):
		return errors.New("service_date must be written YYYY-MM-DD")
	case q.BirthDate != "" && !isDay(q.BirthDate):
		return errors.New("birth_date must be written YYYY-MM-DD")
	case q.BirthDate > q.ServiceDate:
		return errors.New("birth_date is after the service date")
	case len(q.OtherCards) > 9:
		return errors.New("other_cards holds more than 9 cards")
	}
	return nil
}

func isDay(s string) bool { _, err := time.Parse(time.DateOnly, s); return err == nil }

// key compares names and numbers without case, spaces or marks.
func key(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, x12.Clean(s))
}
