// Package facts holds what the reports are made of: dated facts about trips, claims and money.
// Every fact has a day, so a report can be made for any day in the past.
package facts

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Day counts days since 1970-01-01. None means it has not happened.
type Day int32

const None Day = 0

func Date(s string) (Day, error) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return None, fmt.Errorf("%q is not a date like 2026-12-31", s)
	}
	return Of(t), nil
}

// Of takes the calendar day of a moment, in the zone the moment carries.
func Of(t time.Time) Day {
	y, m, d := t.Date()
	return Day(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func (d Day) Time() time.Time { return time.Unix(int64(d)*86400, 0).UTC() }

func (d Day) String() string {
	if d == None {
		return ""
	}
	return d.Time().Format(time.DateOnly)
}

func (d Day) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

func (d *Day) UnmarshalText(b []byte) (err error) {
	if len(b) == 0 {
		*d = None
		return nil
	}
	*d, err = Date(string(b))
	return err
}

// Month is a day's month, such as 2026-03.
func (d Day) Month() string { return d.Time().Format("2006-01") }

// Kinds of money. Cents always say what happened to the amount owed: a charge is above zero, a payment below.
const (
	Charge      = "charge"
	Payer       = "payer"       // paid by a payer, or given back to one
	Patient     = "patient"     // paid by the patient, or given back
	Contractual = "contractual" // taken off because of a contract or a legal price
	WrittenOff  = "written_off"
	Collections = "collections"
)

type Money struct {
	Day   Day    `json:"day"`
	Kind  string `json:"kind"`
	Payer string `json:"payer_id,omitempty"`
	Cents int64  `json:"cents"`
}

// Claim is one try to bill one payer.
type Claim struct {
	ClaimID   string `json:"claim_id"`
	Payer     string `json:"payer_id"`
	Cover     int    `json:"cover"` // 0 is the first payer
	Attempt   int    `json:"attempt"`
	Correct   bool   `json:"corrects,omitempty"` // it replaces an earlier claim
	Sent      Day    `json:"sent"`
	Refused   Day    `json:"refused"` // the clearinghouse or the payer's front door sent it back
	Accepted  Day    `json:"accepted"`
	Crossed   bool   `json:"crossed_over,omitempty"` // Medicare passed it on itself
	Withdrawn Day    `json:"withdrawn"`              // replaced or given up
}

// Answer is what a payer decided about a trip on one day.
type Answer struct {
	Day     Day      `json:"day"`
	Payer   string   `json:"payer_id"`
	Paid    int64    `json:"paid_cents"`
	Denied  bool     `json:"denied"`
	Undone  bool     `json:"undone,omitempty"` // it takes back an earlier answer
	Reasons []string `json:"reasons,omitempty"`
	Banked  Day      `json:"banked"` // when the money of this answer was at the bank
}

// Appeal is a letter that asked a payer to look again.
type Appeal struct {
	Day   Day    `json:"day"`
	Payer string `json:"payer_id"`
}

// Question is something a person had to look at.
type Question struct {
	Code   string `json:"code"`
	Opened Day    `json:"opened"`
	Closed Day    `json:"closed"`
	Cents  int64  `json:"cents,omitempty"`
}

type Trip struct {
	TripID    string     `json:"trip_id"`
	Service   Day        `json:"service_date"`
	Level     string     `json:"level"` // A0429 and so on; empty while nothing was charged
	Emergency bool       `json:"emergency,omitempty"`
	Payers    []string   `json:"payers"` // in billing order
	Crew      []string   `json:"crew,omitempty"`
	Started   Day        `json:"started"`
	Chart     Day        `json:"chart_finished"`
	Charged   Day        `json:"charged"`
	Billed    Day        `json:"patient_billed"`
	Closed    Day        `json:"closed"`
	Outcome   string     `json:"outcome,omitempty"`
	NoRide    bool       `json:"no_ride,omitempty"` // cancelled, or nobody was carried
	Papers    []Asked    `json:"papers_asked,omitempty"`
	Claims    []Claim    `json:"claims,omitempty"`
	Answers   []Answer   `json:"answers,omitempty"`
	Appeals   []Appeal   `json:"appeals,omitempty"`
	Money     []Money    `json:"money,omitempty"`
	Questions []Question `json:"questions,omitempty"`
	Reopened  []Span     `json:"was_closed,omitempty"` // closed before, and opened again
}

type Span struct {
	From Day `json:"from"`
	To   Day `json:"to"`
}

// Asked is a paper that was missing when the claim should have gone out.
type Asked struct {
	Day  Day    `json:"day"`
	What string `json:"what"`
}

type PayerInfo struct {
	PayerID string `json:"payer_id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
}

// Agency is everything about one agency, as of the moment it was read.
type Agency struct {
	AgencyID string            `json:"agency_id"`
	Name     string            `json:"name"`
	Payers   []PayerInfo       `json:"payers"`
	Crew     map[string]string `json:"crew"` // number to name
	Read     Day               `json:"read_on"`
	Trips    []Trip            `json:"trips"`
}

func (a *Agency) Payer(id string) string {
	for _, p := range a.Payers {
		if p.PayerID == id {
			return p.Name
		}
	}
	if id == "" {
		return "No insurance"
	}
	return id
}

// Check refuses facts that cannot be: money without a day, a trip twice, or a kind nobody knows.
func (a *Agency) Check() error {
	seen := map[string]bool{}
	for i := range a.Trips {
		t := &a.Trips[i]
		if t.TripID == "" || seen[t.TripID] {
			return fmt.Errorf("trip %q is there twice or has no number", t.TripID)
		}
		seen[t.TripID] = true
		for _, m := range t.Money {
			if m.Day == None || !slices.Contains([]string{Charge, Payer, Patient, Contractual, WrittenOff, Collections}, m.Kind) {
				return fmt.Errorf("trip %s: money of kind %q on day %q", t.TripID, m.Kind, m.Day)
			}
		}
	}
	return nil
}

// Clean makes facts comparable: the same order whatever the order they were read in.
func (a *Agency) Clean() {
	slices.SortFunc(a.Trips, func(x, y Trip) int { return strings.Compare(x.TripID, y.TripID) })
	for i := range a.Trips {
		t := &a.Trips[i]
		slices.SortStableFunc(t.Money, func(x, y Money) int { return int(x.Day - y.Day) })
		slices.SortStableFunc(t.Answers, func(x, y Answer) int { return int(x.Day - y.Day) })
		slices.SortStableFunc(t.Claims, func(x, y Claim) int {
			if x.Cover != y.Cover {
				return x.Cover - y.Cover
			}
			return x.Attempt - y.Attempt
		})
	}
}
