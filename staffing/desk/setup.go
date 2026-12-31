// Package desk reads the past work from dispatch, plans the shifts and shows them. It keeps nothing and changes nothing.
package desk

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"loadedmile/staffing/cover"
)

// Setup is what a person enters once.
type Setup struct {
	MadeUp   bool     `json:"made_up_data"`
	Dispatch string   `json:"dispatch_url"` // our own dispatch. Empty: made-up work, to try it out
	Agencies []Agency `json:"agencies"`

	DispatchKey string `json:"-"`
}

type Agency struct {
	AgencyID   string  `json:"agency_id"`
	DispatchID string  `json:"dispatch_id,omitempty"` // empty: the same
	Name       string  `json:"name"`
	TimeZone   string  `json:"time_zone"`
	Fleets     []Fleet `json:"fleets"`
	Posts      []Post  `json:"posts,omitempty"` // places where an ambulance may wait, besides the bases and hospitals in dispatch

	zone *time.Location
}

// Fleet is a group of vehicles that can do each other's work.
type Fleet struct {
	FleetID string   `json:"fleet_id"`
	Name    string   `json:"name"`
	Levels  []string `json:"levels"` // the levels of trips and of vehicles in dispatch that belong to it
	Rules
	Wait *Wait `json:"reach,omitempty"` // left out: no list of waiting places
}

// Post is a place where an ambulance may wait.
type Post struct {
	PlaceID string  `json:"place_id"`
	Name    string  `json:"name"`
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
}

// Wait says what a good list of waiting places is.
type Wait struct {
	Reach   float64 `json:"minutes"`                // an ambulance should be there so soon after the call
	Turnout int     `json:"turnout_seconds"`        // from the call until the crew rolls
	Lights  int     `json:"lights_percent"`         // with lights a way takes so many percent of the usual time
	Starts  []int   `json:"parts_of_the_day_begin"` // each part has a list of its own
}

func (w *Wait) check() error {
	if w == nil {
		return nil
	}
	slices.Sort(w.Starts)
	switch {
	case w.Reach < 3 || w.Reach > 60:
		return fmt.Errorf("minutes must be from 3 to 60")
	case w.Turnout < 0 || float64(w.Turnout) > w.Reach*60-60:
		return fmt.Errorf("turnout_seconds must leave at least a minute to drive")
	case w.Lights < 30 || w.Lights > 100:
		return fmt.Errorf("lights_percent must be from 30 to 100")
	case len(w.Starts) == 0 || len(w.Starts) > 6 || w.Starts[0] < 0 || w.Starts[len(w.Starts)-1] > 23 || len(slices.Compact(slices.Clone(w.Starts))) != len(w.Starts):
		return fmt.Errorf("parts_of_the_day_begin needs one to six hours from 0 to 23, each once")
	}
	return nil
}

// Rules say which shifts are possible and what a good plan is.
type Rules struct {
	Starts  []int `json:"shift_starts"`        // hours of the day
	Long    []int `json:"shift_hours"`         // how long a shift may be
	Kinds   int   `json:"different_shifts"`    // at most so many kinds of shift (a start and a length), because people have to live with them
	Least   int   `json:"at_least"`            // ambulances on duty at every hour, whatever the numbers say
	Wait    int   `json:"wait_percent"`        // of all calls, at most so many may find no free ambulance
	Ready   int   `json:"ready_minutes"`       // paid time of a shift for checking the vehicle and handing it over
	HourPay int64 `json:"crew_hour_cents"`     // what an hour of one crew costs, all together. 0: not shown
	Weeks   int   `json:"weeks"`               // so many past weeks to learn from
	Try     int   `json:"try_weeks,omitempty"` // of these, the last ones to try the plan on
}

func (r Rules) check() error {
	slices.Sort(r.Starts)
	slices.Sort(r.Long)
	switch {
	case len(r.Starts) == 0 || len(r.Starts) > 24 || r.Starts[0] < 0 || r.Starts[len(r.Starts)-1] > 23 || len(slices.Compact(slices.Clone(r.Starts))) != len(r.Starts):
		return fmt.Errorf("shift_starts needs hours from 0 to 23, each once")
	case len(r.Long) == 0 || len(r.Long) > 5 || r.Long[0] < 4 || r.Long[len(r.Long)-1] > 24 || len(slices.Compact(slices.Clone(r.Long))) != len(r.Long):
		return fmt.Errorf("shift_hours needs one to five lengths from 4 to 24 hours, each once")
	case r.Kinds < 1 || r.Kinds > 30:
		return fmt.Errorf("different_shifts must be from 1 to 30")
	case r.Least < 0 || r.Least > 50:
		return fmt.Errorf("at_least must be from 0 to 50")
	case r.Wait < 1 || r.Wait > 50:
		return fmt.Errorf("wait_percent must be from 1 to 50")
	case r.Ready < 0 || r.Ready > 120:
		return fmt.Errorf("ready_minutes must be from 0 to 120")
	case r.HourPay < 0 || r.HourPay > 100_000:
		return fmt.Errorf("crew_hour_cents must be from 0 to 100000")
	case r.Weeks < 8 || r.Weeks > 104:
		return fmt.Errorf("weeks must be from 8 to 104")
	case r.Try < 0 || r.Weeks-r.Try < 4:
		return fmt.Errorf("try_weeks must leave at least 4 weeks to learn from")
	}
	for h := range 24 {
		if !slices.ContainsFunc(r.Starts, func(s int) bool {
			return cover.Shift{Start: s, Long: r.Long[len(r.Long)-1]}.Covers(h) || (h+24-s)%24 < r.Long[len(r.Long)-1]
		}) {
			return fmt.Errorf("No shift with these starts and lengths is on duty at %d:00", h)
		}
	}
	return nil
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
		if _, err := s.With(s.Dispatch); err != nil {
			return nil, err
		}
	}
	seen := map[string]bool{}
	for i := range s.Agencies {
		a := &s.Agencies[i]
		if !idText.MatchString(a.AgencyID) || seen[a.AgencyID] || strings.TrimSpace(a.Name) == "" {
			return nil, fmt.Errorf("setup: agency_id %q is empty, has odd letters, is there twice or has no name", a.AgencyID)
		}
		seen[a.AgencyID] = true
		if a.DispatchID == "" {
			a.DispatchID = a.AgencyID
		}
		var err error
		if a.zone, err = time.LoadLocation(a.TimeZone); err != nil || a.TimeZone == "" || a.TimeZone == "Local" {
			return nil, fmt.Errorf("setup: agency %s: time_zone needs a name such as America/Chicago", a.AgencyID)
		}
		there := map[string]bool{}
		for k := range a.Fleets {
			f := &a.Fleets[k]
			if !idText.MatchString(f.FleetID) || there[f.FleetID] || f.Name == "" || len(f.Levels) == 0 {
				return nil, fmt.Errorf("setup: agency %s: fleet %q needs its own fleet_id, a name and levels", a.AgencyID, f.FleetID)
			}
			there[f.FleetID] = true
			if err := cmp.Or(f.check(), f.Wait.check()); err != nil {
				return nil, fmt.Errorf("setup: agency %s, fleet %s: %w", a.AgencyID, f.FleetID, err)
			}
		}
		for i, x := range a.Posts {
			if !idText.MatchString(x.PlaceID) || strings.TrimSpace(x.Name) == "" || x.Lat < -90 || x.Lat > 90 || x.Lon < -180 || x.Lon > 180 || x.Lat == 0 && x.Lon == 0 || slices.ContainsFunc(a.Posts[:i], func(y Post) bool { return y.PlaceID == x.PlaceID }) {
				return nil, fmt.Errorf("setup: agency %s: post %q needs its own place_id, a name, lat and lon", a.AgencyID, x.PlaceID)
			}
		}
		if len(a.Fleets) == 0 {
			return nil, fmt.Errorf("setup: agency %s has no fleets", a.AgencyID)
		}
	}
	return s, nil
}

// With takes the address of our dispatch.
func (s *Setup) With(dispatch string) (*Setup, error) {
	p, err := url.Parse(dispatch)
	if err != nil || p.Host == "" || p.Scheme != "http" && p.Scheme != "https" {
		return nil, fmt.Errorf("setup: dispatch_url is not an address")
	}
	if ip := net.ParseIP(p.Hostname()); p.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return nil, fmt.Errorf("setup: dispatch_url: %s is not on this computer. Only test systems on this computer can be used", p.Hostname())
	}
	s.Dispatch = dispatch
	return s, nil
}

func Load(path string) (*Setup, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

func (s *Setup) fleet(agency, id string) (*Agency, *Fleet, error) {
	for i := range s.Agencies {
		if a := &s.Agencies[i]; a.AgencyID == agency {
			for k := range a.Fleets {
				if a.Fleets[k].FleetID == id {
					return a, &a.Fleets[k], nil
				}
			}
		}
	}
	return nil, nil, no(404, "not_found", "There is no such agency or fleet.")
}

// Sample is the setup of the first start.
const Sample = `{
  "made_up_data": true,
  "dispatch_url": "",
  "agencies": [
    {"agency_id": "BAY", "name": "Bayou Sample EMS", "time_zone": "America/Chicago", "fleets": [
      {"fleet_id": "AMB", "name": "Ambulances", "levels": ["BLS", "ALS", "CCT"], "shift_starts": [5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19],
       "shift_hours": [8, 10, 12], "different_shifts": 6, "at_least": 2, "wait_percent": 5, "ready_minutes": 30, "crew_hour_cents": 6200, "weeks": 26, "try_weeks": 8,
       "reach": {"minutes": 9, "turnout_seconds": 60, "lights_percent": 80, "parts_of_the_day_begin": [7, 19]}},
      {"fleet_id": "ALS", "name": "Of these, with a paramedic", "levels": ["ALS", "CCT"], "shift_starts": [6, 7, 18, 19],
       "shift_hours": [12], "different_shifts": 4, "at_least": 1, "wait_percent": 5, "ready_minutes": 30, "crew_hour_cents": 7000, "weeks": 26, "try_weeks": 8}
    ]}
  ]
}`
