package record

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"loadedmile/packets/paper"
)

// Call is a trip as the dispatch part gives it.
type Call struct {
	Trip struct {
		TripID       string     `json:"trip_id"`
		AgencyID     string     `json:"agency_id"`
		ServiceDate  string     `json:"service_date"`
		Priority     string     `json:"priority"`
		Level        string     `json:"level"`
		Patient      string     `json:"patient_name"`
		CallerName   string     `json:"caller_name"`
		CallerPhone  string     `json:"caller_phone"`
		Origin       string     `json:"origin_name"`
		Destination  string     `json:"destination_name"`
		Reason       string     `json:"reason"`
		WhyAmbulance string     `json:"why_ambulance"`
		PickupAt     *time.Time `json:"pickup_at"`
		Appointment  *time.Time `json:"appointment_at"`
		WillCall     bool       `json:"will_call"`
		Status       string     `json:"status"`
		Vehicle      string     `json:"vehicle_name"`
		AssignedBy   string     `json:"assigned_by"`
		ConfirmedBy  string     `json:"confirmed_by"`
		ConfirmedAt  *time.Time `json:"confirmed_at"`
		Enroute      *time.Time `json:"enroute_at"`
		OnScene      *time.Time `json:"on_scene_at"`
		Transporting *time.Time `json:"transporting_at"`
		Arrived      *time.Time `json:"arrived_at"`
		Completed    *time.Time `json:"completed_at"`
		Cancelled    *time.Time `json:"cancelled_at"`
		CancelReason string     `json:"cancel_reason"`
		Miles        *int64     `json:"miles_loaded_tenths"`
		CreatedAt    *time.Time `json:"created_at"`
	} `json:"trip"`
	Events []struct {
		At     time.Time `json:"at"`
		Actor  string    `json:"actor"`
		Kind   string    `json:"kind"`
		Detail string    `json:"detail"`
	} `json:"events"`
}

func ReadCall(raw []byte) (*Call, error) {
	c := &Call{}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, fmt.Errorf("the dispatch record cannot be read: %w", err)
	}
	if c.Trip.TripID == "" || c.Trip.ServiceDate == "" {
		return nil, fmt.Errorf("the dispatch record does not say which trip or day it is about")
	}
	return c, nil
}

// Hold says why this record may not go out yet.
func (c *Call) Hold() string {
	if c.Trip.Status != "completed" && c.Trip.Status != "cancelled" {
		return "the trip is still open in dispatch"
	}
	return ""
}

// DispatchRecord prints when the call came, what was said, and who went. zone is the agency's own time.
func DispatchRecord(a *Agency, c *Call, zone *time.Location) (*Printed, error) {
	const title = "Dispatch record"
	t := &c.Trip
	at := func(x *time.Time) string {
		if x == nil {
			return ""
		}
		return clock(x.In(zone).Format(time.RFC3339), t.ServiceDate)
	}
	made := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, e := range c.Events {
		if e.At.After(made) {
			made = e.At.UTC()
		}
	}
	p := &printer{Paper: paper.New(title, [2]string{or(t.Patient, "Name not recorded"), "Trip " + t.TripID + ", " + t.ServiceDate}, a.Name, made), a: a, c: &Chart{ServiceDate: t.ServiceDate}}
	facts := func(list ...paper.Fact) {
		var out []paper.Fact
		for _, f := range list {
			if f.Value != "" {
				out = append(out, f)
			}
		}
		p.Facts(out)
	}
	facts(paper.Fact{Name: "Agency", Value: a.Name}, paper.Fact{Name: "Trip number", Value: t.TripID}, paper.Fact{Name: "Date of the trip", Value: t.ServiceDate}, paper.Fact{Name: "Status", Value: t.Status})
	p.Heading("The call")
	yes := ""
	if t.WillCall {
		yes = "yes, the patient calls when ready"
	}
	facts(paper.Fact{Name: "Taken at", Value: at(t.CreatedAt)}, paper.Fact{Name: "Priority", Value: t.Priority}, paper.Fact{Name: "Level asked for", Value: t.Level}, paper.Fact{Name: "Caller", Value: t.CallerName}, paper.Fact{Name: "Caller's phone", Value: t.CallerPhone},
		paper.Fact{Name: "Reason", Value: t.Reason}, paper.Fact{Name: "Why an ambulance", Value: t.WhyAmbulance}, paper.Fact{Name: "From", Value: t.Origin}, paper.Fact{Name: "To", Value: t.Destination},
		paper.Fact{Name: "Pickup wanted at", Value: at(t.PickupAt)}, paper.Fact{Name: "Appointment at", Value: at(t.Appointment)}, paper.Fact{Name: "Will call", Value: yes})
	p.Heading("The response")
	miles := ""
	if t.Miles != nil {
		miles = fmt.Sprintf("%d.%d", *t.Miles/10, *t.Miles%10)
	}
	facts(paper.Fact{Name: "Vehicle", Value: t.Vehicle}, paper.Fact{Name: "Assigned by", Value: t.AssignedBy}, paper.Fact{Name: "Confirmed by", Value: t.ConfirmedBy}, paper.Fact{Name: "Confirmed at", Value: at(t.ConfirmedAt)},
		paper.Fact{Name: "En route", Value: at(t.Enroute)}, paper.Fact{Name: "On scene", Value: at(t.OnScene)}, paper.Fact{Name: "Left with the patient", Value: at(t.Transporting)}, paper.Fact{Name: "Arrived", Value: at(t.Arrived)}, paper.Fact{Name: "Finished", Value: at(t.Completed)},
		paper.Fact{Name: "Miles with the patient", Value: miles}, paper.Fact{Name: "Cancelled at", Value: at(t.Cancelled)}, paper.Fact{Name: "Why cancelled", Value: t.CancelReason})
	var rows [][]string
	for _, e := range c.Events {
		if e.Kind == "billing" { // what the ride may cost is not part of the call
			continue
		}
		rows = append(rows, []string{clock(e.At.In(zone).Format(time.RFC3339), t.ServiceDate), e.Actor, strings.ReplaceAll(e.Kind, "_", " "), e.Detail})
	}
	if len(rows) > 0 {
		p.Heading("Log")
		p.Table([]string{"Time", "Who", "What", "Details"}, rows)
	}
	p.Heading("About this printout")
	p.Text("Printed from the dispatch system. Times are local. The price quote and the notes for billing are not part of it.")
	out, err := p.done("dispatch_record", title)
	if err == nil {
		out.Who = t.Patient
	}
	return out, err
}
