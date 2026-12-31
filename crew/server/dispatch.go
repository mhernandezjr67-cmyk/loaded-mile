package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Dispatch talks to the dispatch part through its JSON interface only.
type Dispatch struct {
	URL  string
	Key  string // LM_DISPATCH_KEY, once dispatch stands behind the shared sign-in
	HTTP *http.Client
}

// Refused is an answer from dispatch that says no. Any other error means
// dispatch could not be reached, and the same thing can be asked again.
type Refused struct {
	Status  int
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (r *Refused) Error() string { return r.Message }

func (d *Dispatch) call(ctx context.Context, method, path, user string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	r, err := http.NewRequestWithContext(ctx, method, d.URL+path, body)
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	if user != "" {
		r.Header.Set("X-User-Id", user)
	}
	if d.Key != "" {
		r.SetBasicAuth("crew", d.Key)
	}
	res, err := d.HTTP.Do(r)
	if err != nil {
		return fmt.Errorf("dispatch cannot be reached: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("dispatch cannot be reached: %w", err)
	}
	if res.StatusCode >= 500 {
		return fmt.Errorf("dispatch has a problem: status %d", res.StatusCode)
	}
	if res.StatusCode == 401 { // a wrong or missing LM_DISPATCH_KEY says nothing about the trip
		return errors.New("dispatch does not let this program in; LM_DISPATCH_KEY must be the same in both")
	}
	if res.StatusCode >= 400 {
		var e struct{ Error Refused }
		if json.Unmarshal(raw, &e) != nil || e.Error.Code == "" {
			return fmt.Errorf("dispatch gave an answer that makes no sense: status %d", res.StatusCode)
		}
		e.Error.Status = res.StatusCode
		return &e.Error
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func refused(err error) *Refused {
	var r *Refused
	if errors.As(err, &r) {
		return r
	}
	return nil
}

// The parts of dispatch's answers this app uses.
type Agency struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
	Timezone string `json:"timezone"`
}

type Trip struct {
	TripID       string     `json:"trip_id"`
	Priority     string     `json:"priority"`
	Level        string     `json:"level"`
	PatientName  *string    `json:"patient_name"`
	Weight       *int       `json:"weight_lb"`
	OriginID     string     `json:"origin_id"`
	OriginName   string     `json:"origin_name"`
	DestID       string     `json:"destination_id"`
	DestName     string     `json:"destination_name"`
	PickupAt     time.Time  `json:"pickup_at"`
	Appointment  *time.Time `json:"appointment_at"`
	WillCall     bool       `json:"will_call"`
	Reason       string     `json:"reason"`
	WhyAmbulance string     `json:"why_ambulance"`
	Miles        int        `json:"miles_estimated_tenths"`
	Status       string     `json:"status"`
	ShiftID      *string    `json:"shift_id"`
	NeedsRelief  bool       `json:"needs_relief"`
	CompletedAt  *time.Time `json:"completed_at"`
	LateMinutes  int        `json:"late_minutes"`
}

type Unit struct {
	ShiftID     string    `json:"shift_id"`
	VehicleID   string    `json:"vehicle_id"`
	VehicleName string    `json:"vehicle_name"`
	Level       string    `json:"level"`
	Crew        []Member  `json:"crew"`
	StartAt     time.Time `json:"start_at"`
	EndAt       time.Time `json:"end_at"`
	ServiceDate string    `json:"service_date"`
	Status      string    `json:"status"`
	VehicleOut  bool      `json:"vehicle_out"`
	TripIDs     []string  `json:"trip_ids"`
}

type Member struct {
	StaffID string `json:"staff_id"`
	Name    string `json:"name"`
	Cert    string `json:"cert"`
}

type Board struct {
	Agency Agency `json:"agency"`
	Date   string `json:"date"`
	Trips  []Trip `json:"trips"`
	Units  []Unit `json:"units"`
}

type Setup struct {
	Staff []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Kind string `json:"kind"` // dispatcher, or a crew certificate
	} `json:"staff"`
	Places []struct {
		ID   string  `json:"id"`
		Name string  `json:"name"`
		Lat  float64 `json:"lat"`
		Lon  float64 `json:"lon"`
	} `json:"places"`
}

func (d *Dispatch) Agencies(ctx context.Context) ([]Agency, error) {
	var out struct{ Agencies []Agency }
	err := d.call(ctx, "GET", "/api/agencies", "", nil, &out)
	return out.Agencies, err
}

func at(agency, path string) string { return "/api/agencies/" + url.PathEscape(agency) + path }

func (d *Dispatch) Trip(ctx context.Context, agency, trip string) (*Trip, error) {
	var out struct{ Trip Trip }
	if err := d.call(ctx, "GET", at(agency, "/trips/"+url.PathEscape(trip)), "", nil, &out); err != nil {
		return nil, err
	}
	return &out.Trip, nil
}
