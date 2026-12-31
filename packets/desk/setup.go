// Package desk keeps papers, holds a letter until every paper it promises is there, and binds them.
package desk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"time"

	"loadedmile/packets/edi"
	"loadedmile/packets/record"
)

type Setup struct {
	MadeUp   bool     `json:"made_up_data"`
	Charting string   `json:"charting_url"`
	Dispatch string   `json:"dispatch_url"`
	Gateway  string   `json:"gateway_url"` // where letters with records go
	Agencies []Agency `json:"agencies"`

	User, PIN string `json:"-"` // charting's billing sign-in, from the environment
	// The keys this program shows to dispatch and to the gateway, when those are behind the sign-in.
	DispatchKey, GatewayKey string `json:"-"`
}

type Agency struct {
	record.Agency
	ChartingID string `json:"charting_id,omitempty"` // when charting or dispatch knows the agency by another name
	DispatchID string `json:"dispatch_id,omitempty"`
	TimeZone   string `json:"time_zone"`
	// For electronic attachments: where the agency stands, and how each payer takes files from it.
	Street string      `json:"street,omitempty"`
	City   string      `json:"city,omitempty"`
	State  string      `json:"state,omitempty"`
	ZIP    string      `json:"zip,omitempty"`
	Payers []edi.Payer `json:"attachment_payers,omitempty"`

	zone *time.Location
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
	for what, u := range map[string]string{"charting_url": s.Charting, "dispatch_url": s.Dispatch, "gateway_url": s.Gateway} {
		if u == "" {
			continue
		}
		p, err := url.Parse(u)
		if err != nil || p.Host == "" {
			return nil, fmt.Errorf("setup: %s: %q is not an address", what, u)
		}
		if ip := net.ParseIP(p.Hostname()); p.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return nil, fmt.Errorf("setup: %s: %s is not on this computer", what, p.Hostname())
		}
	}
	seen := map[string]bool{}
	for i := range s.Agencies {
		a := &s.Agencies[i]
		if a.AgencyID == "" || seen[a.AgencyID] || a.Name == "" {
			return nil, fmt.Errorf("setup: agency %q is empty, has no name or is there twice", a.AgencyID)
		}
		seen[a.AgencyID] = true
		if a.ChartingID == "" {
			a.ChartingID = a.AgencyID
		}
		if a.DispatchID == "" {
			a.DispatchID = a.AgencyID
		}
		if a.TimeZone == "" {
			a.TimeZone = "America/Chicago"
		}
		var err error
		if a.zone, err = time.LoadLocation(a.TimeZone); err != nil {
			return nil, fmt.Errorf("setup: agency %s: unknown time zone %q", a.AgencyID, a.TimeZone)
		}
		there := map[string]bool{}
		for j := range a.Payers {
			p := &a.Payers[j]
			if err := p.Check(); err != nil {
				return nil, fmt.Errorf("setup: agency %s, attachments for payer %q: %w", a.AgencyID, p.PayerID, err)
			}
			if there[p.PayerID] {
				return nil, fmt.Errorf("setup: agency %s, attachments: payer %s is there twice", a.AgencyID, p.PayerID)
			}
			there[p.PayerID] = true
		}
		if len(a.Payers) > 0 && (a.NPI == "" || a.Street == "" || a.City == "" || len(a.State) != 2 || a.ZIP == "") {
			return nil, fmt.Errorf("setup: agency %s: electronic attachments need its npi, street, city, state and zip", a.AgencyID)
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

func (a *Agency) payer(id string) *edi.Payer {
	for i := range a.Payers {
		if a.Payers[i].PayerID == id {
			return &a.Payers[i]
		}
	}
	return nil
}

func (a *Agency) provider() edi.Provider {
	return edi.Provider{Name: a.Name, NPI: a.NPI, Street: a.Street, City: a.City, State: a.State, ZIP: a.ZIP, Phone: a.Phone}
}
