// Package parts connects the joined program to every other part of the
// repository. Each connection is a small interface, so a stand-in can be swapped
// for the real thing. Everything two parts write differently is translated here.
package parts

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"

	"loadedmile/claims/engine"
	"loadedmile/claims/paper"
)

// Clock is the only way any of this code learns the time.
type Clock interface{ Now() time.Time }

// Setup is everything a person enters once: the agencies, their price lists,
// their payers and the people who may decide things.
type Setup struct {
	MadeUp   bool     `json:"made_up_data"`
	Sender   Sender   `json:"sender"`
	Agencies []Agency `json:"agencies"`
}

// Sender is the billing company, as the clearinghouse knows it.
type Sender struct {
	ID           string `json:"submitter_id"`
	Name         string `json:"submitter_name"`
	ContactName  string `json:"contact_name"`
	ContactPhone string `json:"contact_phone"`
}

// Agency is one ambulance service.
type Agency struct {
	AgencyID string        `json:"agency_id"`
	Phone    string        `json:"phone"`
	Timezone string        `json:"timezone"`
	Billing  engine.Agency `json:"billing"` // exactly what the claims part wants
	Payers   []Payer       `json:"payers"`
	Crew     []Crew        `json:"crew"`
	Places   []Place       `json:"places"` // the places dispatch knows by number
	People   []Person      `json:"people"`
	// ALSCalls are the dispatch reasons whose protocol sends a paramedic to assess the patient.
	ALSCalls []string `json:"als_calls"`
	// BillingFormText says what the signature form on the tablet covers.
	FormAssigns  bool `json:"form_assigns_benefits"`
	FormReleases bool `json:"form_releases_information"`
	// BillsNoTransport is false when the agency does not charge for calls that end without a transport.
	BillsNoTransport bool `json:"bills_no_transport"`
	// HomeReason goes on the claim of every ride to a home: nearest_facility,
	// preferred_physician, near_family, specialized_care or rehabilitation. The
	// claim form has no word for "home", so a coder picks one. Empty: a person is
	// asked for each ride.
	HomeReason string `json:"reason_for_rides_home,omitempty"`
	// PaperSigner is the agency's side of the paper claim form: its phone number,
	// whether the billing office may sign for it, and a short name when its own is
	// too long for the box.
	PaperSigner paper.Signer `json:"paper_claims"`
}

// Payer is one insurer this agency bills. Kind uses the claims part's words.
type Payer struct {
	PayerID            string   `json:"payer_id"`
	Name               string   `json:"name"`
	Kind               string   `json:"kind"`
	OfficeAllyID       string   `json:"office_ally_payer_id"`
	RemitIDs           []string `json:"remit_ids"`
	FilingCode         string   `json:"claim_filing_code,omitempty"`
	PayDays            int      `json:"pay_days"`
	AppealDays         int      `json:"appeal_days"`
	FilingDays         int      `json:"filing_days"`
	CorrectionDays     int      `json:"correction_days"`
	DisputeDays        int      `json:"takeback_dispute_days"`
	AcceptsReplacement bool     `json:"accepts_replacement"`
	InNetwork          *bool    `json:"in_network,omitempty"`
	TexasPlan          *bool    `json:"texas_medicaid_plan,omitempty"` // other_medicaid: a health plan that runs Texas Medicaid or CHIP. The state sets its terms
	AuthNonEmergency   *bool    `json:"authorization_for_non_emergency,omitempty"`
	PCSNonEmergency    *bool    `json:"pcs_for_non_emergency,omitempty"`
	SharedRide         string   `json:"shared_ride,omitempty"` // gm or none: whether it wants the mark GM on a ride with several patients
	ContractID         string   `json:"contract_id,omitempty"`
	PercentBps         int64    `json:"percent_bps,omitempty"` // contract price as a part of the charge
	// RatesCents is a contract with a price for each code, and for each mile under A0425.
	RatesCents map[string]int64 `json:"rates_cents,omitempty"`
	// MedicareBps is a contract that pays a share of Medicare's own price for each
	// trip, as many plans do. 10000 is the same price, 12500 a quarter more.
	MedicareBps int64 `json:"medicare_share_bps,omitempty"`
	// PaperAddress is where this payer takes claims on paper.
	PaperAddress *paper.Address `json:"paper_address,omitempty"`
}

type Crew struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	Level  string `json:"level"`

	// The compliance part checks these before every claim.
	BirthDate  string `json:"birth_date,omitempty"`
	CertNumber string `json:"certificate_number,omitempty"`
	CertFrom   string `json:"certificate_from,omitempty"`
	CertTo     string `json:"certificate_to,omitempty"`
}

type Place struct {
	PlaceID string         `json:"place_id"`
	Kind    string         `json:"kind"`
	Name    string         `json:"name"`
	Address engine.Address `json:"address"`
}

// Person may answer questions the program cannot. Key is kept hashed.
type Person struct {
	Name    string   `json:"name"`
	Email   string   `json:"email"`
	May     []string `json:"may"` // answer, appeal, refund, write_off
	KeyHash string   `json:"key_sha256"`
}

func (a *Agency) Payer(id string) *Payer {
	for i := range a.Payers {
		if a.Payers[i].PayerID == id {
			return &a.Payers[i]
		}
	}
	return nil
}

func (a *Agency) PayerByOA(id string) *Payer {
	for i := range a.Payers {
		if a.Payers[i].OfficeAllyID == id {
			return &a.Payers[i]
		}
	}
	return nil
}

// PayerByRemit finds the payer that sent a payment file, by the numbers in it. Nil
// when they fit nobody, or more than one.
func (a *Agency) PayerByRemit(ids []string) (p *Payer) {
	for i := range a.Payers {
		if slices.ContainsFunc(a.Payers[i].RemitIDs, func(id string) bool { return slices.Contains(ids, id) }) {
			if p != nil {
				return nil
			}
			p = &a.Payers[i]
		}
	}
	return p
}

func (a *Agency) Person(name string) *Person {
	for i := range a.People {
		if a.People[i].Name == name {
			return &a.People[i]
		}
	}
	return nil
}

func (p *Person) Can(what string) bool {
	for _, m := range p.May {
		if m == what {
			return true
		}
	}
	return false
}

// Location is the agency's own time zone. A date means the date there.
func (a *Agency) Location() *time.Location {
	if l, err := time.LoadLocation(a.Timezone); err == nil {
		return l
	}
	return time.UTC
}

// ReadSetup reads a setup file strictly.
// Doubts are things in the setup that can cost money and that only the agency can
// settle.
func (s *Setup) Doubts() (out []string) {
	for _, a := range s.Agencies {
		for _, p := range a.Payers {
			if p.Kind == engine.OtherMedicaid && p.TexasPlan == nil && a.Billing.Address.State == "TX" {
				out = append(out, fmt.Sprintf("%s, payer %s (%s): say in texas_medicaid_plan whether this plan runs Texas Medicaid or CHIP. If it does, its emergencies need the mark ET, and without it they are denied as planned rides nobody approved.", a.AgencyID, p.PayerID, p.Name))
			}
		}
	}
	return
}

func ReadSetup(path string) (*Setup, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	s := &Setup{}
	if err := d.Decode(s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, a := range s.Agencies {
		for _, p := range a.Payers {
			if !slices.Contains([]string{"", engine.SharedGM, engine.SharedNone}, p.SharedRide) {
				return nil, fmt.Errorf("%s: shared_ride of %s at %s is %q. It is %s or %s", path, p.PayerID, a.AgencyID, p.SharedRide, engine.SharedGM, engine.SharedNone)
			}
			ways := 0
			for _, has := range []bool{p.PercentBps > 0, len(p.RatesCents) > 0, p.MedicareBps > 0} {
				if has {
					ways++
				}
			}
			if ways > 1 {
				return nil, fmt.Errorf("%s: %s at %s has more than one of percent_bps, rates_cents and medicare_share_bps. A contract pays one way", path, p.PayerID, a.AgencyID)
			}
		}
	}
	if !s.MadeUp {
		return nil, fmt.Errorf("%s is not marked made_up_data. This build works with made-up data only", path)
	}
	return s, nil
}
