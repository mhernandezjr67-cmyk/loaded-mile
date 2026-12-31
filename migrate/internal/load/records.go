// Package load turns mapped rows into linked records and accounts for every row.
package load

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

// Address is a street address. ZIP is 5 or 9 digits.
type Address struct {
	Street string `json:"street"`
	City   string `json:"city"`
	State  string `json:"state"`
	Zip    string `json:"zip"`
}

// Insurance is one coverage of a patient.
type Insurance struct {
	Order     int    `json:"order"` // 1 first, 0 not known
	PayerName string `json:"payer_name"`
	PayerNo   string `json:"payer_no"`
	PayerKind string `json:"payer_kind"`
	MemberID  string `json:"member_id"`
	GroupNo   string `json:"group_no"`
}

// Patient is a person. When certain duplicates were joined, OldNumbers holds all.
type Patient struct {
	PatientID  string            `json:"patient_id"`
	AgencyIDs  []string          `json:"agency_ids"` // every agency that carried them
	OldNumbers []string          `json:"old_numbers"`
	LastName   string            `json:"last_name"`
	FirstName  string            `json:"first_name"`
	MiddleName string            `json:"middle_name"`
	Suffix     string            `json:"suffix"`
	BirthDate  string            `json:"birth_date"`
	DeathDate  string            `json:"death_date"`
	Sex        string            `json:"sex"`
	Phone      string            `json:"phone"`
	Email      string            `json:"email"`
	Address    Address           `json:"address"`
	Insurance  []Insurance       `json:"insurance"`
	Aging      []Aging           `json:"aging"` // balances the old system kept for the person, not for one claim
	Joined     []Joined          `json:"joined"`
	From       []string          `json:"from"`
	Extra      map[string]string `json:"extra,omitempty"`

	key    string // how the old system knows this person
	agency string
	ssn    string // for matching only; it is never written anywhere
}

// Joined is a patient record that was merged into this one, kept whole so the
// merge can be taken apart again.
type Joined struct {
	PatientID string  `json:"patient_id"`
	Why       string  `json:"why"`
	Record    Patient `json:"record"`
}

// Place is where a trip started or ended.
type Place struct {
	Name    string  `json:"name"`
	Address Address `json:"address"`
}

// Trip is one run.
type Trip struct {
	TripID     string            `json:"trip_id"`
	AgencyID   string            `json:"agency_id"`
	OldNumber  string            `json:"old_number"`
	PatientID  string            `json:"patient_id"`
	OldPatient string            `json:"old_patient_number"`
	Date       string            `json:"date_of_service"`
	PickupTime string            `json:"pickup_time"`
	DropTime   string            `json:"dropoff_time"`
	Status     string            `json:"status"`
	Level      string            `json:"level"`
	Miles      int64             `json:"miles_tenths"`
	Reason     string            `json:"reason"`
	Incident   string            `json:"incident_no"`
	Origin     Place             `json:"origin"`
	Dest       Place             `json:"destination"`
	Insurance  []Insurance       `json:"insurance"`
	From       []string          `json:"from"`
	Extra      map[string]string `json:"extra,omitempty"`

	patient string // patient key
}

// Line is one charge on a claim.
type Line struct {
	LineNo    string   `json:"line_no"`
	Code      string   `json:"code"`
	Modifiers []string `json:"modifiers"`
	Units     int64    `json:"units_tenths"`
	Charge    int64    `json:"charge_cents"`
	From      string   `json:"from"`
	Ledger    bool     `json:"from_ledger"` // a charge entry in the payment list, not a line of its own
}

// Reply is what a payer said about a claim, from an 835 file.
type Reply struct {
	Date    string `json:"date"`
	Payer   string `json:"payer_name"`
	Status  string `json:"payer_status"`
	Paid    int64  `json:"paid_cents"`
	Share   int64  `json:"patient_share_cents"`
	Reasons string `json:"reasons"`
	From    string `json:"from"`
}

// Claim is one bill to one payer, with where its money stands.
type Claim struct {
	ClaimID       string      `json:"claim_id"`
	AgencyID      string      `json:"agency_id"`
	TripID        string      `json:"trip_id"`
	PatientID     string      `json:"patient_id"`
	OldNumber     string      `json:"old_number"`
	Order         int         `json:"order"`
	Status        string      `json:"status"`
	Open          bool        `json:"open"`
	Insurance     []Insurance `json:"insurance"`
	BilledOn      string      `json:"billed_on"`
	PayerClaimNo  string      `json:"payer_claim_no"`
	Authorization string      `json:"authorization_no"`
	Diagnoses     []string    `json:"diagnoses"`
	Lines         []Line      `json:"lines"`
	Replies       []Reply     `json:"replies"`

	Charge      int64 `json:"charge_cents"`
	PayerPaid   int64 `json:"payer_paid_cents"`
	PatientPaid int64 `json:"patient_paid_cents"`
	OtherPaid   int64 `json:"other_paid_cents"`
	Adjusted    int64 `json:"adjusted_cents"`
	WrittenOff  int64 `json:"written_off_cents"`
	Balance     int64 `json:"balance_cents"` // charge less everything above

	// CopyOf is filled in when this is the same bill sent to the next payer. Its
	// charge is then not counted again, and its money shows on the first claim.
	CopyOf string `json:"copy_of"`

	Owed   *int64            `json:"old_balance_cents"` // what the old system says is still owed, or null
	Old    OldTotals         `json:"old_system"`        // everything the old system said about it
	Aging  []Aging           `json:"aging"`
	AddsUp string            `json:"adds_up"` // yes, no, not_known
	From   []string          `json:"from"`
	Extra  map[string]string `json:"extra,omitempty"`

	tripNo  string
	patient string // patient key
	trip    *Trip
	first   *Claim
}

// OldTotals are the old system's own numbers for a claim. Empty means it did not say.
type OldTotals struct {
	Charge         *int64 `json:"charge_cents,omitempty"`
	Paid           *int64 `json:"paid_cents,omitempty"`
	PayerPaid      *int64 `json:"payer_paid_cents,omitempty"`
	PatientPaid    *int64 `json:"patient_paid_cents,omitempty"`
	Adjusted       *int64 `json:"adjusted_cents,omitempty"`
	WrittenOff     *int64 `json:"written_off_cents,omitempty"`
	Balance        *int64 `json:"balance_cents,omitempty"`
	PayerBalance   *int64 `json:"payer_balance_cents,omitempty"`
	PatientBalance *int64 `json:"patient_balance_cents,omitempty"`
}

// Aging is one row of the old system's list of what is owed.
type Aging struct {
	AsOf    string `json:"as_of"`
	Total   *int64 `json:"total_cents,omitempty"`
	Payer   *int64 `json:"payer_cents,omitempty"`
	Patient *int64 `json:"patient_cents,omitempty"`
	From    string `json:"from"`
}

// Payment is one entry in the money ledger. Payments, adjustments and write-offs
// are above zero when they lower what is owed; refunds and takebacks are below.
type Payment struct {
	PaymentID string            `json:"payment_id"`
	AgencyID  string            `json:"agency_id"`
	ClaimID   string            `json:"claim_id"`
	TripID    string            `json:"trip_id"`
	PatientID string            `json:"patient_id"`
	OldNumber string            `json:"old_number"`
	Kind      string            `json:"kind"`
	PaidBy    string            `json:"paid_by"`
	PayerName string            `json:"payer_name"`
	Date      string            `json:"date"`
	Amount    int64             `json:"amount_cents"`
	CheckNo   string            `json:"check_no"`
	Reason    string            `json:"reason"`
	From      []string          `json:"from"`
	Extra     map[string]string `json:"extra,omitempty"`

	// Written is the amount with the sign the file had, and Column where it came
	// from. "opening" is a total carried over because no single entries were given.
	Written int64  `json:"as_written_cents"`
	Column  string `json:"from_column"`

	confirmed bool   // an 835 says the same
	key       string // what makes this entry itself, to give it the same id next month

	claim   *Claim
	trip    *Trip
	patient string
}

// Note is a billing note.
type Note struct {
	NoteID    string            `json:"note_id"`
	AgencyID  string            `json:"agency_id"`
	PatientID string            `json:"patient_id"`
	TripID    string            `json:"trip_id"`
	ClaimID   string            `json:"claim_id"`
	Date      string            `json:"date"`
	Author    string            `json:"author"`
	Text      string            `json:"text"`
	From      []string          `json:"from"`
	Extra     map[string]string `json:"extra,omitempty"`

	key     string
	claim   *Claim
	trip    *Trip
	patient string
}

// Records is everything brought in for one agency.
type Records struct {
	Patients []*Patient
	Trips    []*Trip
	Claims   []*Claim
	Payments []*Payment
	Notes    []*Note
}

var goodID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Hash is a short, steady name for some text.
func Hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return strings.ToUpper(hex.EncodeToString(h[:5]))
}

// IDs hands out our own ids. An old number is kept as it is whenever the shared
// rules allow it. The same old record always gets the same id, also next month.
type IDs struct {
	Known map[string]string `json:"known"` // "trip:1234" to id
	used  map[string]bool
}

// NewIDs starts from the ids given out before.
func NewIDs(known map[string]string) *IDs {
	x := &IDs{Known: map[string]string{}, used: map[string]bool{}}
	for k, v := range known {
		x.Known[k] = v
		kind, _, _ := strings.Cut(k, ":")
		x.used[kind+":"+v] = true
	}
	return x
}

// Give returns the id for an old key. want is the number a person would expect.
func (x *IDs) Give(kind, key, want string) string {
	k := kind + ":" + key
	if id, ok := x.Known[k]; ok {
		return id
	}
	id := want
	if !goodID.MatchString(id) || x.used[kind+":"+id] {
		clean := strings.Trim(strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-' || r == '_' {
				return r
			}
			return '-'
		}, want), "-")
		if len(clean) > 48 {
			clean = clean[:48]
		}
		id = strings.Trim(clean+"-"+Hash(k), "-")
	}
	x.Known[k] = id
	x.used[kind+":"+id] = true
	return id
}
