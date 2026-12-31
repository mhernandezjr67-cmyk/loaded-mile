// Package book keeps events, prints quotes and invoices, and holds ambulances in dispatch.
package book

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"time"

	"loadedmile/events/deal"
)

// Setup is what a person enters once.
type Setup struct {
	MadeUp   bool     `json:"made_up_data"`
	Dispatch string   `json:"dispatch_url"` // our own dispatch, which keeps the ambulances free. May stay empty
	Agencies []Agency `json:"agencies"`

	DispatchKey string `json:"-"`
}

type Agency struct {
	AgencyID   string       `json:"agency_id"`
	DispatchID string       `json:"dispatch_id,omitempty"`
	Name       string       `json:"name"`
	Address    []string     `json:"address"`
	Contact    string       `json:"contact"` // printed on quotes and invoices
	TimeZone   string       `json:"time_zone"`
	Prices     []deal.Price `json:"prices"`
	Terms      deal.Terms   `json:"terms"`
	Guides     []deal.Guide `json:"guides"`

	zone *time.Location
}

// Parse reads and checks a setup.
func Parse(raw []byte) (*Setup, error) {
	s := &Setup{}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(s); err != nil {
		return nil, fmt.Errorf("setup: %w", err)
	}
	if !s.MadeUp {
		return nil, fmt.Errorf(`setup: "made_up_data" must be true. This program has no live mode`)
	}
	if s.Dispatch != "" {
		p, err := url.Parse(s.Dispatch)
		if err != nil || p.Host == "" {
			return nil, fmt.Errorf("setup: dispatch_url is not an address")
		}
		if ip := net.ParseIP(p.Hostname()); p.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return nil, fmt.Errorf("setup: dispatch_url: %s is not on this computer. Only test systems on this computer can be used", p.Hostname())
		}
	}
	seen := map[string]bool{}
	for i := range s.Agencies {
		a := &s.Agencies[i]
		bad := func(f string, v ...any) error {
			return fmt.Errorf("setup: agency %s: %s", a.AgencyID, fmt.Sprintf(f, v...))
		}
		if a.AgencyID == "" || seen[a.AgencyID] || a.Name == "" || len(a.Address) == 0 {
			return nil, bad("it is there twice, or has no agency_id, name or address")
		}
		seen[a.AgencyID] = true
		if a.DispatchID == "" {
			a.DispatchID = a.AgencyID
		}
		if a.TimeZone == "" {
			a.TimeZone = "America/Chicago"
		}
		var err error
		if a.zone, err = time.LoadLocation(a.TimeZone); err != nil {
			return nil, bad("%s", err)
		}
		if len(a.Prices) == 0 {
			return nil, bad("the price list is empty")
		}
		there := map[string]bool{}
		for _, p := range a.Prices {
			if p.PriceID == "" || p.Name == "" || there[p.PriceID] {
				return nil, bad("price %q is there twice, or has no price_id or name", p.PriceID)
			}
			there[p.PriceID] = true
			if !slices.Contains([]string{"hour", "day", "once"}, p.Per) || p.Cents < 0 || p.Cents > 10_000_000 || p.Least < 0 || p.Least > 1440 || p.Nonprofit != nil && (*p.Nonprofit < 0 || *p.Nonprofit > 10_000_000) {
				return nil, bad("price %s: per is hour, day or once, and no number is below zero or far too large", p.PriceID)
			}
		}
		t := &a.Terms
		if t.Step == 0 {
			t.Step = 15
		}
		if t.PayDays == 0 {
			t.PayDays = 30
		}
		if t.Valid == 0 {
			t.Valid = 30
		}
		if t.Cancel == "" {
			t.Cancel = "least"
		}
		if t.Words == nil {
			t.Words = []string{}
		}
		if !slices.Contains([]string{"none", "least", "all"}, t.Cancel) || t.Step < 1 || t.Step > 60 || t.FreeCancel < 0 || t.PayDays < 0 || t.Deposit < 0 || t.Deposit > 100 || t.Notice < 0 || t.Valid < 0 {
			return nil, bad("terms: late_cancel_charge is none, least or all, and every number has to make sense")
		}
		for _, g := range a.Guides {
			if g.Place == "" || g.Each < 1 || g.From < 0 {
				return nil, bad("a guide needs a place and one_for_each")
			}
		}
		if a.Guides == nil {
			a.Guides = []deal.Guide{}
		}
	}
	return s, nil
}

func Load(path string) (*Setup, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

func (s *Setup) agency(id string) *Agency {
	for i := range s.Agencies {
		if s.Agencies[i].AgencyID == id {
			return &s.Agencies[i]
		}
	}
	return nil
}

func (a *Agency) guide(place string) *deal.Guide {
	for i := range a.Guides {
		if a.Guides[i].Place == place {
			return &a.Guides[i]
		}
	}
	return nil
}

// Sample is a made-up setup. The sums and names are invented.
const Sample = `{
  "made_up_data": true, "dispatch_url": "",
  "agencies": [{
    "agency_id": "BAY", "name": "Bayline EMS", "address": ["100 Made Up Road", "Corpus Christi, TX 78401"], "contact": "Events desk, (361) 555-0100, events@example.com", "time_zone": "America/Chicago",
    "prices": [
      {"price_id": "ALS", "name": "Ambulance with a paramedic and an EMT", "per": "hour", "cents": 18500, "nonprofit_cents": 15000, "least_minutes": 180, "ambulance": true},
      {"price_id": "BLS", "name": "Ambulance with two EMTs", "per": "hour", "cents": 14000, "nonprofit_cents": 11000, "least_minutes": 180, "ambulance": true},
      {"price_id": "EMT", "name": "EMT on foot or on a bicycle", "per": "hour", "cents": 5500, "least_minutes": 120, "ambulance": false},
      {"price_id": "TENT", "name": "First aid tent", "per": "day", "cents": 22500, "ambulance": false}
    ],
    "terms": {"step_minutes": 15, "free_cancel_hours": 24, "late_cancel_charge": "least", "pay_within_days": 30, "deposit_percent": 0, "notice_days": 7, "quote_valid_days": 30,
      "words": ["Time counts from arrival at the event until release.", "An ambulance may leave for a serious emergency elsewhere. That time is not charged.", "Care and transport of patients are billed to the patient or the patient's insurance, not to the host."]},
    "guides": [
      {"place": "Fayette County", "one_for_each": 5000, "from_people": 1, "source": "Mass gathering rules of April 24, 2025"}
    ]
  }]
}`
