// Package setup reads the agencies file: who the agencies are, their units and
// their people.
package setup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"loadedmile/charting/chart"
)

type File struct {
	Sample       bool      `json:"sample"`
	Agencies     []Agency  `json:"agencies"`
	BillingUsers []Billing `json:"billing_users"`
	Areas        []Area    `json:"areas"`
}

type Agency struct {
	AgencyID     string `json:"agency_id"`
	Name         string `json:"name"`
	State        string `json:"state"`
	StateID      string `json:"nemsis_state_id"`
	NEMSISNumber string `json:"nemsis_agency_number"`
	Units        []Unit `json:"units"`
	Crew         []Crew `json:"crew"`
}

type Unit struct {
	UnitID        string `json:"unit_id"`
	CallSign      string `json:"call_sign"`
	VehicleNumber string `json:"vehicle_number"`
	Capability    string `json:"capability"`
}

type Crew struct {
	UserID    string `json:"user_id"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Level     string `json:"level"`
	StateID   string `json:"state_id"`
	PIN       string `json:"pin,omitempty"`
}

type Billing struct {
	UserID    string   `json:"user_id"`
	FirstName string   `json:"first_name"`
	LastName  string   `json:"last_name"`
	AgencyIDs []string `json:"agency_ids"`
	PIN       string   `json:"pin,omitempty"`
}

// Area fills in the city, state and county when a crew types a ZIP code.
type Area struct {
	ZIP    string `json:"zip"`
	City   string `json:"city"`
	State  string `json:"state"`
	County string `json:"county"`
}

var pinRE = regexp.MustCompile(`^\d{6,12}$`)

// Read parses and checks an agencies file.
func Read(raw []byte) (*File, error) {
	f := &File{}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(f); err != nil {
		return nil, fmt.Errorf("agencies file: %w", err)
	}
	agencies, users, units := map[string]bool{}, map[string]bool{}, map[string]bool{}
	person := func(id, pin string) error {
		if !chart.GoodID(id) || id != strings.ToUpper(id) || len(id) < 2 || len(id) > 50 || users[id] {
			return fmt.Errorf("agencies file: user_id %q must be capital letters and digits, and used once", id)
		}
		if !pinRE.MatchString(pin) {
			return fmt.Errorf("agencies file: the PIN for %s must be 6 to 12 digits", id)
		}
		users[id] = true
		return nil
	}
	for _, a := range f.Agencies {
		if !chart.GoodID(a.AgencyID) || agencies[a.AgencyID] {
			return nil, fmt.Errorf("agencies file: agency_id %q is not valid or is used twice", a.AgencyID)
		}
		agencies[a.AgencyID] = true
		if a.Name == "" || a.StateID == "" || a.NEMSISNumber == "" || len(a.StateID) > 50 || len(a.NEMSISNumber) > 15 || a.State == "" {
			return nil, fmt.Errorf("agencies file: %s needs a name, a state, a nemsis_state_id and a nemsis_agency_number of up to 15 characters", a.AgencyID)
		}
		for _, u := range a.Units {
			if !chart.GoodID(u.UnitID) || units[u.UnitID] || u.CallSign == "" || u.VehicleNumber == "" || chart.Label("eResponse.07", u.Capability) == u.Capability {
				return nil, fmt.Errorf("agencies file: unit %q in %s is not complete", u.UnitID, a.AgencyID)
			}
			units[u.UnitID] = true
		}
		for _, c := range a.Crew {
			if err := person(c.UserID, c.PIN); err != nil {
				return nil, err
			}
			if chart.Label("eCrew.02", c.Level) == c.Level {
				return nil, fmt.Errorf("agencies file: %s has a level that is not on the NEMSIS list", c.UserID)
			}
		}
	}
	for _, b := range f.BillingUsers {
		if err := person(b.UserID, b.PIN); err != nil {
			return nil, err
		}
		for _, id := range b.AgencyIDs {
			if !agencies[id] {
				return nil, fmt.Errorf("agencies file: %s names agency %q, which is not in the file", b.UserID, id)
			}
		}
	}
	return f, nil
}

// Agency finds an agency by ID, or returns nil.
func (f *File) Agency(id string) *Agency {
	for i := range f.Agencies {
		if f.Agencies[i].AgencyID == id {
			return &f.Agencies[i]
		}
	}
	return nil
}
