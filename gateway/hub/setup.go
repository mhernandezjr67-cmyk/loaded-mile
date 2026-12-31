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
)

// Setup is what a person enters once.
type Setup struct {
	MadeUp   bool     `json:"made_up_data"`
	Coverage string   `json:"coverage_url"` // the coverage part. Questions about coverage go on to it
	Carrier  string   `json:"carrier_url"`  // the mail and fax service
	Packets  string   `json:"packets_url"`  // the packets part, which gives the papers that a letter says are enclosed
	Agencies []Agency `json:"agencies"`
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
	OfficeAllyID string `json:"office_ally_payer_id"`
	Name         string `json:"name"`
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
	Bank      BankDesk   `json:"bank"`            // where questions about a deposit go
}

type BankDesk struct {
	Name string `json:"name,omitempty"`
	Reach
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
	for what, u := range map[string]string{"coverage_url": s.Coverage, "carrier_url": s.Carrier, "packets_url": s.Packets} {
		if u == "" {
			continue
		}
		if err := local(u); err != nil {
			return nil, fmt.Errorf("setup: %s: %w", what, err)
		}
	}
	agencies, accounts := map[string]bool{}, map[string]string{}
	for _, a := range s.Agencies {
		if a.AgencyID == "" || agencies[a.AgencyID] {
			return nil, fmt.Errorf("setup: agency %q is empty or there twice", a.AgencyID)
		}
		agencies[a.AgencyID] = true
		ids := map[string]bool{}
		for _, p := range a.Payers {
			if p.OfficeAllyID == "" || ids[p.OfficeAllyID] {
				return nil, fmt.Errorf("setup: agency %s: payer %q is empty or there twice", a.AgencyID, p.OfficeAllyID)
			}
			ids[p.OfficeAllyID] = true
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

// receiver finds who a letter goes to. Empty reach means nobody has told us.
func (a *Agency) receiver(l Letter) (name string, to Reach, why string) {
	switch l.Kind {
	case "paper_request":
		return "Records office", a.Papers, ""
	case "bank_question": // the question names a payment, not an account, so more than one bank is a question of its own
		var desks []BankDesk
		for _, x := range a.Accounts {
			if x.Bank.Fax != "" || len(x.Bank.Mail) > 0 {
				desks = append(desks, x.Bank)
			}
		}
		if len(desks) == 0 {
			return "", Reach{}, "The setup has no fax number and no address of this agency's bank."
		}
		for _, d := range desks[1:] {
			if d.Fax != desks[0].Fax || strings.Join(d.Mail, "\n") != strings.Join(desks[0].Mail, "\n") {
				return "", Reach{}, "This agency uses more than one bank. Say which one the question is for."
			}
		}
		return or(desks[0].Name, "The bank"), desks[0].Reach, ""
	}
	p := a.payer(l.PayerID)
	if p == nil {
		return "", Reach{}, fmt.Sprintf("The payer number %q is not in this agency's setup, so there is no address.", l.PayerID)
	}
	return p.Name, p.Reach, ""
}
