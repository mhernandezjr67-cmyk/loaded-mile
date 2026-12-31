// Package engine turns one ambulance trip into one checked claim, or into a
// plain list of reasons why it cannot go yet. It never sends anything.
package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// Date is a calendar day written YYYY-MM-DD.
type Date string

const dayFormat = "2006-01-02"

func (d Date) Time() time.Time { t, _ := time.Parse(dayFormat, string(d)); return t }
func (d Date) Valid() bool {
	t, err := time.Parse(dayFormat, string(d))
	return err == nil && t.Year() >= 1880
}
func (d Date) Add(days int) Date {
	return Date(d.Time().AddDate(0, 0, days).Format(dayFormat))
}
func (d Date) After(o Date) bool  { return d.Time().After(o.Time()) }
func (d Date) Before(o Date) bool { return d.Time().Before(o.Time()) }

// Compact is the CCYYMMDD form X12 uses.
func (d Date) Compact() string { return strings.ReplaceAll(string(d), "-", "") }

func (d *Date) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("a date must be text like 2026-12-30")
	}
	if s != "" && !Date(s).Valid() {
		return fmt.Errorf("%q is not a real date written YYYY-MM-DD", s)
	}
	*d = Date(s)
	return nil
}

// Days counts from a to b. It is negative when b comes first.
func Days(a, b Date) int { return int(b.Time().Sub(a.Time()).Hours() / 24) }

// Quantity holds miles or units in thousandths, so no floating point touches a claim.
type Quantity int64

func ParseQuantity(s string) (Quantity, error) {
	whole, frac, _ := strings.Cut(s, ".")
	if len(frac) > 3 {
		return 0, fmt.Errorf("%q has more than three decimals", s)
	}
	frac += strings.Repeat("0", 3-len(frac))
	if whole == "" || len(whole) > 7 {
		return 0, fmt.Errorf("%q is not a usable number", s)
	}
	n := int64(0)
	for _, c := range whole + frac {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("%q is not a plain positive number", s)
		}
		n = n*10 + int64(c-'0')
	}
	return Quantity(n), nil
}

func (q Quantity) String() string {
	s := fmt.Sprintf("%d.%03d", q/1000, q%1000)
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}
func (q Quantity) MarshalJSON() ([]byte, error) { return []byte(q.String()), nil }
func (q *Quantity) UnmarshalJSON(b []byte) error {
	v, err := ParseQuantity(string(b))
	if err != nil {
		return err
	}
	*q = v
	return nil
}

// Dollars writes whole cents the way an 837 carries them, with no spare zeros.
func Dollars(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100), "0"), ".")
}

// money is Dollars for a person: always two decimals.
func money(cents int64) string { return fmt.Sprintf("$%d.%02d", cents/100, cents%100) }

// ReadBatch reads a batch and refuses field names it does not know, so a typing
// mistake can never be mistaken for a missing record.
func ReadBatch(r io.Reader) (*Batch, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	b := &Batch{}
	if err := d.Decode(b); err != nil {
		return nil, fmt.Errorf("could not read the batch: %w", err)
	}
	if d.More() {
		return nil, fmt.Errorf("could not read the batch: there is extra text after it")
	}
	return b, b.validate()
}

var questions = []string{SeparateTrips, SignerIsNotCrew, CopyOf, DenialIsFinal, BillForDenial, NoMedicareClaim, LiabilityWithdrawn}

func (b *Batch) validate() error {
	if b.AsOf == "" {
		return fmt.Errorf("as_of is missing: deadlines need today's date")
	}
	agencies, trips := map[string]bool{}, map[string]bool{}
	for _, a := range b.Agencies {
		if strings.TrimSpace(a.AgencyID) == "" || agencies[a.AgencyID] {
			return fmt.Errorf("agency_id %q is empty or used twice", a.AgencyID)
		}
		agencies[a.AgencyID] = true
	}
	for _, t := range b.Trips {
		k := t.AgencyID + "\x00" + t.TripID
		if strings.TrimSpace(t.TripID) == "" || trips[k] {
			return fmt.Errorf("trip_id %q is empty or used twice for agency %q", t.TripID, t.AgencyID)
		}
		trips[k] = true
		if !agencies[t.AgencyID] {
			return fmt.Errorf("trip %q names agency_id %q, which is not in the batch", t.TripID, t.AgencyID)
		}
		for _, p := range t.Payers {
			if p.Contract != nil && !validLetters(p.Contract.LettersNoTransport) {
				return fmt.Errorf("trip %q has letters_without_transport %q. It is %s or %s", t.TripID, p.Contract.LettersNoTransport, NoLetters, PickupTwice)
			}
			if p.Contract != nil && !has([]string{"", SharedGM, SharedNone}, p.Contract.SharedRide) {
				return fmt.Errorf("trip %q has shared_ride %q. It is %s or %s", t.TripID, p.Contract.SharedRide, SharedGM, SharedNone)
			}
			if p.Contract != nil && !has([]string{"", Professional, Institutional}, p.Contract.ClaimForm) {
				return fmt.Errorf("trip %q has claim_form %q. It is %s or %s", t.TripID, p.Contract.ClaimForm, Professional, Institutional)
			}
		}
		for _, a := range t.Answers {
			if !has(questions, a.Question) {
				return fmt.Errorf("trip %q answers a question called %q. The questions are %s", t.TripID, a.Question, strings.Join(questions, ", "))
			}
		}
	}
	return nil
}
