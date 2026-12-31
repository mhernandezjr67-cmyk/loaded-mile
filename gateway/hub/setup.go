// Package hub keeps everything the gateway knows and does the work.
package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"loadedmile/gateway/bank"
	"loadedmile/gateway/cover"
)

// Setup is what a person enters once.
type Setup struct {
	MadeUp      bool             `json:"made_up_data"`
	SenderID    string           `json:"sender_id"` // our number at the payers
	Routes      map[string]Route `json:"routes"`    // ways to reach a payer's coverage system
	Carrier     string           `json:"carrier_url"`
	RecheckDays []int            `json:"recheck_days"`
	Programs    cover.Programs   `json:"texas_medicaid_programs"`
	Agencies    []Agency         `json:"agencies"`
}

type Route struct {
	URL      string `json:"url"`
	Style    string `json:"style"`       // medicare, texas_medicaid or standard
	Receiver string `json:"receiver_id"` // their number in the envelope
	Usage    string `json:"usage"`       // T, or P where a payer's test system wants it
}

type Agency struct {
	AgencyID string    `json:"agency_id"`
	Name     string    `json:"name"`
	NPI      string    `json:"npi"`
	Address  []string  `json:"address"`
	Phone    string    `json:"phone"`
	Payers   []Payer   `json:"payers"`
	Accounts []Account `json:"accounts"`
	Papers   Reach     `json:"paper_requests_to"` // who gets requests for signatures and certifications
}

type Payer struct {
	OfficeAllyID string   `json:"office_ally_payer_id"`
	Name         string   `json:"name"`
	OtherNames   []string `json:"other_names"`
	Kind         string   `json:"kind"` // medicare, texas_medicaid, railroad_medicare or anything else
	Route        string   `json:"route"`
	SourceName   string   `json:"source_name"`
	SourceID     string   `json:"source_id"`
	NeedsNumber  bool     `json:"needs_member_number"` // cannot be searched by name and birth date
	PlanNumbers  []string `json:"plan_numbers"`        // Medicare contracts or Medicaid plan codes that mean this payer
	Reach
}

// Reach is where letters go.
type Reach struct {
	Fax  string   `json:"fax,omitempty"`
	Mail []string `json:"mail,omitempty"`
}

type Account struct {
	Number    string     `json:"number"` // as the bank writes it
	Format    string     `json:"format"` // bai2, ofx or csv. One account, one format: two formats of one line look like two lines
	Rules     bank.Rules `json:"rules"`
	NotPayers []string   `json:"not_from_payers"` // words that mark money that is not from a payer, such as the card processor
}

// Parse reads and checks a setup. Every address must be on this computer.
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
	for name, r := range s.Routes {
		if err := local(r.URL); err != nil {
			return nil, fmt.Errorf("setup: route %s: %w", name, err)
		}
		if r.Style != cover.Medicare && r.Style != cover.TexasMedicaid && r.Style != cover.Standard {
			return nil, fmt.Errorf("setup: route %s has an unknown style %q", name, r.Style)
		}
		if r.Usage != "T" && r.Usage != "P" {
			return nil, fmt.Errorf("setup: route %s: usage is T or P", name)
		}
	}
	if s.Carrier != "" {
		if err := local(s.Carrier); err != nil {
			return nil, fmt.Errorf("setup: carrier: %w", err)
		}
	}
	last := 0
	for _, n := range s.RecheckDays {
		if n <= last || n > 365 {
			return nil, fmt.Errorf("setup: recheck_days must go up, from 1 to 365")
		}
		last = n
	}
	agencies, accounts := map[string]bool{}, map[string]string{}
	for _, a := range s.Agencies {
		if a.AgencyID == "" || agencies[a.AgencyID] {
			return nil, fmt.Errorf("setup: agency %q is empty or there twice", a.AgencyID)
		}
		agencies[a.AgencyID] = true
		ids, plans := map[string]bool{}, map[string]string{}
		for _, p := range a.Payers {
			if p.OfficeAllyID == "" || ids[p.OfficeAllyID] {
				return nil, fmt.Errorf("setup: agency %s: payer %q is empty or there twice", a.AgencyID, p.OfficeAllyID)
			}
			ids[p.OfficeAllyID] = true
			if _, ok := s.Routes[p.Route]; p.Route != "" && !ok {
				return nil, fmt.Errorf("setup: payer %s uses route %q, which is not there", p.Name, p.Route)
			}
			for _, n := range p.PlanNumbers {
				if o := plans[n]; o != "" {
					return nil, fmt.Errorf("setup: plan number %s belongs to both %s and %s", n, o, p.Name)
				}
				plans[n] = p.Name
			}
		}
		for _, x := range a.Accounts {
			if x.Number == "" || accounts[x.Number] != "" {
				return nil, fmt.Errorf("setup: a bank account is empty or belongs to two agencies")
			}
			if x.Format != "bai2" && x.Format != "ofx" && x.Format != "csv" {
				return nil, fmt.Errorf("setup: agency %s: account format is bai2, ofx or csv", a.AgencyID)
			}
			accounts[x.Number] = a.AgencyID
		}
	}
	return s, nil
}

func local(u string) error {
	p, err := url.Parse(u)
	if err != nil || p.Host == "" {
		return fmt.Errorf("%q is not an address", u)
	}
	h := p.Hostname()
	if ip := net.ParseIP(h); h == "localhost" || ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("%s is not on this computer. Only test systems on this computer can be used", h)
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

func (a *Agency) payer(id string) *Payer {
	for i := range a.Payers {
		if a.Payers[i].OfficeAllyID == id {
			return &a.Payers[i]
		}
	}
	return nil
}

func (a *Agency) kind(k string) *Payer {
	for i := range a.Payers {
		if a.Payers[i].Kind == k {
			return &a.Payers[i]
		}
	}
	return nil
}

func plainName(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') }), " ")
}

// named finds the payer someone wrote down. Only a whole name counts, never a likeness.
func (a *Agency) named(s string) *Payer {
	want := plainName(s)
	if want == "" {
		return nil
	}
	for i := range a.Payers {
		p := &a.Payers[i]
		for _, n := range append([]string{p.Name}, p.OtherNames...) {
			if plainName(n) == want {
				return p
			}
		}
	}
	return nil
}

func (a *Agency) plan(number string) *Payer {
	for i := range a.Payers {
		for _, n := range a.Payers[i].PlanNumbers {
			if number != "" && n == number {
				return &a.Payers[i]
			}
		}
	}
	return nil
}
