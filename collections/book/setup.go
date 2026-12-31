// Package book keeps what is with a collection agency, and decides what may go there.
package book

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// Setup is what a person enters once.
type Setup struct {
	MadeUp   bool     `json:"made_up_data"`
	Bank     string   `json:"bank_url"` // the gateway part, which knows what reached the bank. May stay empty
	Agencies []Agency `json:"agencies"`
}

// Agency is one ambulance agency.
type Agency struct {
	AgencyID      string      `json:"agency_id"`
	Name          string      `json:"name"`
	Address       string      `json:"address"`
	Phone         string      `json:"phone"`
	TimeZone      string      `json:"time_zone"`
	DaysFirst     int         `json:"days_since_first_statement"` // at least so long after the first statement
	DaysLast      int         `json:"days_since_last_statement"`  // and so long after the last
	Statements    int         `json:"statements"`                 // and at least so many
	SmallestCents int64       `json:"smallest_cents"`             // less is not worth it: a person may still say yes
	YearsToSue    int         `json:"years_to_sue"`               // older debts wait for a person
	Collectors    []Collector `json:"collectors"`

	zone *time.Location
}

// Collector is a collection agency. The first one that may work gets the account.
type Collector struct {
	CollectorID string `json:"collector_id"`
	Name        string `json:"name"`
	RateBP      int64  `json:"rate_basis_points"` // its part of what it collects: 2500 is 25%
	Remits      string `json:"remits"`            // net: it keeps its part. gross: it sends all and bills its part
	BondUntil   string `json:"bond_until"`        // Texas wants a surety bond on file
	PrivacyOn   string `json:"privacy_agreement_on"`
	ContractEnd string `json:"contract_until"` // empty: no end
	Stopped     string `json:"stopped_because"`
	FromCents   int64  `json:"from_cents"` // it takes no smaller debts
}

var idText = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,39}$`)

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
	if s.Bank != "" {
		if err := local(s.Bank); err != nil {
			return nil, fmt.Errorf("setup: bank_url: %w", err)
		}
	}
	seen := map[string]bool{}
	for i := range s.Agencies {
		a := &s.Agencies[i]
		if !idText.MatchString(a.AgencyID) || seen[a.AgencyID] {
			return nil, fmt.Errorf("setup: agency_id %q is empty, has odd letters or is there twice", a.AgencyID)
		}
		seen[a.AgencyID] = true
		if a.Name == "" || a.Address == "" || a.Phone == "" {
			return nil, fmt.Errorf("setup: agency %s needs a name, an address and a phone number. They go to the collection agency for its letter", a.AgencyID)
		}
		var err error
		if a.TimeZone == "" {
			a.TimeZone = "America/Chicago"
		}
		if a.zone, err = time.LoadLocation(a.TimeZone); err != nil {
			return nil, fmt.Errorf("setup: agency %s: %w", a.AgencyID, err)
		}
		for _, x := range []struct {
			v   *int
			def int
		}{{&a.DaysFirst, 120}, {&a.DaysLast, 30}, {&a.Statements, 3}, {&a.YearsToSue, 4}} {
			if *x.v < 0 {
				return nil, fmt.Errorf("setup: agency %s has a number below zero", a.AgencyID)
			}
			if *x.v == 0 {
				*x.v = x.def
			}
		}
		if a.SmallestCents < 0 {
			return nil, fmt.Errorf("setup: agency %s has a number below zero", a.AgencyID)
		}
		mine := map[string]bool{}
		for j := range a.Collectors {
			c := &a.Collectors[j]
			if !idText.MatchString(c.CollectorID) || mine[c.CollectorID] || c.Name == "" {
				return nil, fmt.Errorf("setup: agency %s: collector %q has no name, has odd letters or is there twice", a.AgencyID, c.CollectorID)
			}
			mine[c.CollectorID] = true
			if c.RateBP < 0 || c.RateBP > 6000 {
				return nil, fmt.Errorf("setup: agency %s: collector %s: rate_basis_points is 0 to 6000", a.AgencyID, c.CollectorID)
			}
			if c.Remits == "" {
				c.Remits = "net"
			}
			if c.Remits != "net" && c.Remits != "gross" {
				return nil, fmt.Errorf("setup: agency %s: collector %s: remits is net or gross", a.AgencyID, c.CollectorID)
			}
			for _, day := range []string{c.BondUntil, c.PrivacyOn, c.ContractEnd} {
				if day != "" && !isDay(day) {
					return nil, fmt.Errorf("setup: agency %s: collector %s: %q is not a date", a.AgencyID, c.CollectorID, day)
				}
			}
		}
	}
	return s, nil
}

func isDay(s string) bool { _, err := time.Parse(time.DateOnly, s); return err == nil }

func local(u string) error {
	p, err := url.Parse(u)
	if err != nil || p.Host == "" {
		return fmt.Errorf("that is not an address")
	}
	h := strings.Trim(p.Hostname(), "[]")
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

func (a *Agency) collector(id string) *Collector {
	for i := range a.Collectors {
		if a.Collectors[i].CollectorID == id {
			return &a.Collectors[i]
		}
	}
	return nil
}

// barred says why a collection agency may get nothing new, or empty.
func (c *Collector) barred(today string) string {
	switch {
	case c.Stopped != "":
		return c.Name + " is stopped: " + c.Stopped + "."
	case c.PrivacyOn == "" || c.PrivacyOn > today:
		return c.Name + " has no signed privacy agreement (business associate agreement)."
	case c.BondUntil == "" || c.BondUntil < today:
		return c.Name + " has no surety bond in force on file."
	case c.ContractEnd != "" && c.ContractEnd < today:
		return "The contract with " + c.Name + " has ended."
	}
	return ""
}
