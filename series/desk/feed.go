package desk

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"loadedmile/series"
)

// Feed is the part of dispatch's billing list that is read here. Other fields are
// left alone, so new ones there break nothing.
type Feed struct {
	AgencyID string     `json:"agency_id"`
	Trips    []FeedTrip `json:"trips"`
}

type FeedTrip struct {
	TripID        string `json:"trip_id"`
	ServiceDate   string `json:"service_date"`
	Priority      string `json:"priority"`
	Level         string `json:"level"`
	PatientID     string `json:"patient_id"`
	PatientName   string `json:"patient_name"`
	OriginID      string `json:"origin_id"`
	OriginName    string `json:"origin_name"`
	DestinationID string `json:"destination_id"`
	DestName      string `json:"destination_name"`
	PickupAt      string `json:"pickup_at"`
	PayerKind     string `json:"payer_kind"`
	MemberID      string `json:"member_id"`
	Status        string `json:"status"`
}

// Taken says what came of a feed.
type Taken struct {
	Trips     int `json:"trips"`
	NewRides  int `json:"new_rides"`
	Changed   int `json:"changed_rides"`
	Same      int `json:"unchanged_rides"`
	NotOurs   int `json:"not_medicare_or_not_planned"`
	NewPeople int `json:"new_patients"`
}

var levels = map[string]string{"BLS": "A0428", "ALS": "A0426"}

// Take reads dispatch's billing list. The same list can come again and again:
// only what is new or changed is written down.
func (s *Store) Take(f Feed, by string) (*Taken, error) {
	if f.AgencyID == "" {
		return nil, fmt.Errorf("%w: agency_id is empty", ErrEntry)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := &Taken{Trips: len(f.Trips)}
	var list []Entry
	add := func(kind, patient string, v any) {
		b, _ := json.Marshal(v)
		list = append(list, Entry{By: by, Kind: kind, AgencyID: f.AgencyID, PatientID: patient, Data: b})
	}
	find := func(patient, trip string) *series.Ride {
		if c := s.cases[key{f.AgencyID, patient}]; c != nil {
			for i := range c.Rides {
				if c.Rides[i].TripID == trip {
					return &c.Rides[i]
				}
			}
		}
		return nil
	}
	seen, made := map[string]bool{}, map[string]bool{}
	for _, t := range f.Trips {
		if t.TripID == "" || seen[t.TripID] {
			return nil, fmt.Errorf("%w: trip_id %q is empty or twice in the list", ErrEntry, t.TripID)
		}
		seen[t.TripID] = true
		ours := t.PayerKind == "medicare" && t.Priority == "scheduled" && levels[t.Level] != "" && t.PatientID != ""
		// It was ours before, and is not any more: another patient, payer or level.
		if had := s.where[[2]string{f.AgencyID, t.TripID}]; had != "" && (!ours || had != t.PatientID) {
			if r := find(had, t.TripID); r != nil && r.Status != "cancelled" {
				gone := *r
				gone.Status = "cancelled"
				add("ride", had, gone)
				out.Changed++
			}
		}
		if !ours {
			out.NotOurs++
			continue
		}
		x := series.Ride{TripID: t.TripID, ServiceDate: t.ServiceDate, From: cmp.Or(t.OriginName, t.OriginID), To: cmp.Or(t.DestName, t.DestinationID), HCPCS: levels[t.Level], Scheduled: true, Status: "planned"}
		switch t.Status {
		case "completed":
			x.Status = "done"
		case "cancelled":
			x.Status = "cancelled"
		}
		if at, err := time.Parse(time.RFC3339, t.PickupAt); err == nil {
			x.PickupTime = at.In(texas).Format("15:04")
		}
		if s.cases[key{f.AgencyID, t.PatientID}] == nil && !made[t.PatientID] {
			if x.Status == "cancelled" {
				out.Same++
				continue // nothing worth starting a file for
			}
			made[t.PatientID] = true
			p := series.Patient{PatientID: t.PatientID, MedicareNumber: t.MemberID}
			words := strings.Fields(t.PatientName)
			if n := len(words); n > 0 {
				p.FirstName, p.LastName = strings.Join(words[:n-1], " "), words[n-1]
			}
			add("patient", t.PatientID, p)
			out.NewPeople++
		}
		switch r := find(t.PatientID, t.TripID); {
		case r == nil:
			out.NewRides++
		case reflect.DeepEqual(*r, x):
			out.Same++
			continue
		default:
			out.Changed++
		}
		add("ride", t.PatientID, x)
	}
	// Rides taken off a patient come first, so that the trip is free for the next.
	slices.SortStableFunc(list, func(a, b Entry) int { return rank(a) - rank(b) })
	if err := s.save(list); err != nil {
		return nil, err
	}
	return out, nil
}

func rank(e Entry) int {
	if e.Kind == "ride" && strings.Contains(string(e.Data), `"status":"cancelled"`) {
		return 0
	}
	return 1
}

var errNoRide = errors.New("no such ride")

// Ride answers for one trip: may it be billed, and with which number?
func (s *Store) Ride(agency, trip string) (*series.RideOut, error) {
	c, _ := s.Case(agency, s.Patient(agency, trip))
	if c == nil {
		return nil, errNoRide
	}
	r, err := series.Look(*c, s.today())
	if err != nil {
		return nil, err
	}
	for _, x := range r.Rides {
		if x.TripID == trip {
			return &x, nil
		}
	}
	for _, x := range c.Rides {
		if x.TripID == trip && x.Status != "cancelled" && !c.Patient.MedicareAdvantage {
			return &series.RideOut{TripID: trip, ServiceDate: x.ServiceDate, Billing: "not_repeating", Say: r.Why}, nil
		}
	}
	return nil, errNoRide
}
