// Package book keeps the calls, what people corrected, what the city forgave and the reports that were made.
package book

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"

	"loadedmile/response/rule"
)

// Setup is what a person enters once.
type Setup struct {
	MadeUp   bool     `json:"made_up_data"`
	Dispatch string   `json:"dispatch_url"` // our own dispatch. Empty: calls come as files from the city
	Agencies []Agency `json:"agencies"`

	DispatchKey string `json:"-"`
}

type Agency struct {
	AgencyID   string           `json:"agency_id"`
	DispatchID string           `json:"dispatch_id,omitempty"` // empty: the same
	Name       string           `json:"name"`
	Contracts  []*rule.Contract `json:"contracts"`
}

var idText = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$`)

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
		if !idText.MatchString(a.AgencyID) || seen[a.AgencyID] || a.Name == "" {
			return nil, fmt.Errorf("setup: agency_id %q is empty, has odd letters, is there twice or has no name", a.AgencyID)
		}
		seen[a.AgencyID] = true
		if a.DispatchID == "" {
			a.DispatchID = a.AgencyID
		}
		there := map[string]bool{}
		for _, c := range a.Contracts {
			if c == nil {
				return nil, fmt.Errorf("setup: agency %s has an empty contract", a.AgencyID)
			}
			if err := c.Check(); err != nil {
				return nil, fmt.Errorf("setup: agency %s, %w", a.AgencyID, err)
			}
			if there[c.ContractID] {
				return nil, fmt.Errorf("setup: agency %s has contract %s twice", a.AgencyID, c.ContractID)
			}
			there[c.ContractID] = true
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

func (s *Setup) contract(agency, id string) (*Agency, *rule.Contract, error) {
	a := s.agency(agency)
	if a != nil {
		for _, c := range a.Contracts {
			if c.ContractID == id {
				return a, c, nil
			}
		}
	}
	return nil, nil, no(404, "not_found", "There is no such agency or contract.")
}
