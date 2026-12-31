// Package world is made up: a stand-in for dispatch, a demo, and a proof that kills the program while it works.
package world

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Ride is a trip in the stand-in, with the names dispatch gives its fields.
type Ride struct {
	ID        string     `json:"trip_id"`
	Agency    string     `json:"agency_id"`
	Repeat    *string    `json:"repeat_id"`
	Round     *string    `json:"round_id"`
	Leg       string     `json:"leg"`
	Day       string     `json:"service_date"`
	Level     string     `json:"level"`
	Patient   string     `json:"patient_id"`
	Caller    string     `json:"caller_name"`
	From      string     `json:"origin_id"`
	To        string     `json:"destination_id"`
	Pickup    time.Time  `json:"pickup_at"`
	Projected *time.Time `json:"projected_pickup_at"`
	WillCall  bool       `json:"will_call"`
	Reason    string     `json:"reason"`
	Why       string     `json:"why_ambulance"`
	Status    string     `json:"status"`
	Vehicle   *string    `json:"vehicle_name"`
	Done      *time.Time `json:"completed_at"`
	PCS       *string    `json:"pcs_id"`
}

type repeat struct {
	ID          string  `json:"repeat_id"`
	Patient     string  `json:"patient_id"`
	From        string  `json:"origin_id"`
	To          string  `json:"destination_id"`
	Level       string  `json:"level"`
	Weekdays    []int   `json:"weekdays"`
	Pickup      string  `json:"pickup_local"`
	Appointment string  `json:"appointment_local"`
	Return      *string `json:"return_local"`
	Reason      string  `json:"reason"`
	Why         string  `json:"why_ambulance"`
	Start       string  `json:"start_date"`
	End         *string `json:"end_date"`
	Active      bool    `json:"active"`
}

type person struct{ ID, Name, Born string }

type pcs struct {
	ID      string `json:"-"`
	Patient string `json:"patient_id"`
	Signer  string `json:"signer_name"`
	Role    string `json:"signer_role"`
	Signed  string `json:"signed_date"`
	Expires string `json:"expires_date"`
	Repeat  bool   `json:"repeat_use"`
}

type service struct {
	places   []Place
	loc      *time.Location
	rides    []*Ride
	repeats  []*repeat
	patients []*person
	pcs      []*pcs
}

// Place is a place in the stand-in.
type Place struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Dispatch plays the part dispatch for the demo and the proof. It keeps to the same rules and gives the same answers.
type Dispatch struct {
	Clock func() time.Time
	Drive bool // rides go by themselves, for the demo
	// Bad is how often, in percent, an answer gets lost before and after the work is done.
	Bad  int
	Dice *rand.Rand
	Shut func(agency string) bool // does not answer at all
	Lost int
	// LoseNext is how many of the next answers get lost after the work is done.
	LoseNext int
	Calls    int

	mu  sync.Mutex
	n   int
	all map[string]*service
}

// NewDispatch makes an empty one.
func NewDispatch(clock func() time.Time) *Dispatch {
	return &Dispatch{Clock: clock, Dice: rand.New(rand.NewPCG(1, 2)), n: int(clock().Unix()%1e8) * 10, all: map[string]*service{}}
}

// Dispatcher is the staff ID that may book in the stand-in.
const Dispatcher = "STF-ONLINE"

// Places are the places of every made-up agency.
var Places = []Place{{"PLC-BASE", "Station One", "base"}, {"PLC-CEDAR", "Cedar Grove Care Center", "nursing_home"}, {"PLC-MAPLE", "Maple Hill Nursing Home", "nursing_home"}, {"PLC-MERCY", "Mercy Sample Hospital", "hospital"},
	{"PLC-RIVER", "Riverside Dialysis", "dialysis"}, {"PLC-NORTH", "Northside Dialysis", "dialysis"}, {"PLC-WOUND", "Hill Country Wound Clinic", "clinic"}, {"PLC-EYE", "Lakeview Eye Doctors", "clinic"}}

func (d *Dispatch) id(p string) string { d.n++; return fmt.Sprintf("%s-%06d", p, d.n) }

func (d *Dispatch) at(agency string) *service {
	s := d.all[agency]
	if s == nil {
		loc, _ := time.LoadLocation("America/Chicago")
		s = &service{places: Places, loc: loc}
		d.all[agency] = s
	}
	return s
}

// Listen answers on this computer until stop is called.
func (d *Dispatch) Listen() (address string, stop func(), err error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	h := &http.Server{Handler: d.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go h.Serve(l) //nolint:errcheck // it ends when the listener is closed
	return "http://" + l.Addr().String(), func() { h.Close() }, nil
}

type no struct {
	status     int
	code, text string
}

func refuse(status int, code, text string, a ...any) *no {
	return &no{status, code, fmt.Sprintf(text, a...)}
}

// Handler answers the addresses of dispatch that this part uses.
func (d *Dispatch) Handler() http.Handler {
	m := http.NewServeMux()
	on := func(route string, act bool, f func(s *service, agency string, q *http.Request, now time.Time) (any, *no)) {
		method, path, _ := strings.Cut(route, " ")
		m.HandleFunc(method+" /api/agencies/{agency}"+path, func(r http.ResponseWriter, q *http.Request) {
			d.mu.Lock()
			defer d.mu.Unlock()
			d.Calls++
			agency := q.PathValue("agency")
			if d.Shut != nil && d.Shut(agency) {
				panic(http.ErrAbortHandler)
			}
			if d.Dice.IntN(100) < d.Bad {
				if d.Dice.IntN(2) == 0 {
					http.Error(r, "try later", 503)
				} else {
					panic(http.ErrAbortHandler)
				}
				return
			}
			s, now := d.at(agency), d.Clock()
			now = now.In(s.loc)
			d.tick(s, now)
			var out any
			var e *no
			if act && q.Header.Get("X-User-Id") != Dispatcher {
				e = refuse(403, "not_dispatcher", "Only an active dispatcher may do this.")
			} else {
				out, e = f(s, agency, q, now)
			}
			if act && (d.LoseNext > 0 || d.Dice.IntN(100) < d.Bad) { // done, and nobody hears of it
				d.Lost++
				d.LoseNext = max(0, d.LoseNext-1)
				panic(http.ErrAbortHandler)
			}
			r.Header().Set("Content-Type", "application/json")
			if e != nil {
				r.WriteHeader(e.status)
				out = map[string]any{"error": map[string]string{"code": e.code, "message": e.text}}
			}
			json.NewEncoder(r).Encode(out) //nolint:errcheck // the reader has gone away
		})
	}
	on("GET /setup", false, func(s *service, _ string, _ *http.Request, _ time.Time) (any, *no) {
		return map[string]any{"places": s.places, "payers": []Place{{"PAY-MCR", "Medicare", "medicare"}, {"PAY-MCD", "Texas Medicaid", "medicaid"}}}, nil
	})
	on("GET /billing", false, func(s *service, _ string, q *http.Request, _ time.Time) (any, *no) {
		from, to := q.URL.Query().Get("from"), q.URL.Query().Get("to")
		if from == "" || from > to {
			return nil, refuse(400, "bad_range", "Give a from date and a to date, YYYY-MM-DD.")
		}
		out := []*Ride{}
		for _, x := range s.rides {
			if x.Day >= from && x.Day <= to {
				out = append(out, x)
			}
		}
		return map[string]any{"trips": out}, nil
	})
	on("GET /board", false, func(s *service, _ string, _ *http.Request, now time.Time) (any, *no) {
		out := []*Ride{}
		for _, x := range s.rides {
			if x.Day == now.Format(time.DateOnly) {
				out = append(out, x)
			}
		}
		return map[string]any{"trips": out}, nil
	})
	on("GET /repeats", false, func(s *service, _ string, _ *http.Request, _ time.Time) (any, *no) {
		return map[string]any{"repeats": append([]*repeat{}, s.repeats...)}, nil
	})
	on("POST /trips", true, d.book)
	on("POST /repeats", true, d.addRepeat)
	on("POST /repeats/{id}/end", true, func(s *service, _ string, q *http.Request, now time.Time) (any, *no) {
		var in struct{ Date, Reason string }
		if json.NewDecoder(q.Body).Decode(&in) != nil || in.Reason == "" {
			return nil, refuse(400, "reason_missing", "Say why this ride is ending.")
		}
		i := slices.IndexFunc(s.repeats, func(r *repeat) bool { return r.ID == q.PathValue("id") })
		if i < 0 {
			return nil, refuse(404, "not_found", "Repeat ride not found.")
		}
		s.repeats[i].End, s.repeats[i].Active = &in.Date, in.Date >= now.Format(time.DateOnly)
		for _, x := range s.rides {
			if x.Repeat != nil && *x.Repeat == s.repeats[i].ID && x.Day > in.Date && waiting(x) {
				x.Status = "cancelled"
			}
		}
		return map[string]bool{"ok": true}, nil
	})
	on("POST /trips/{id}/cancel", true, func(s *service, _ string, q *http.Request, _ time.Time) (any, *no) {
		i := slices.IndexFunc(s.rides, func(r *Ride) bool { return r.ID == q.PathValue("id") })
		if i < 0 {
			return nil, refuse(404, "not_found", "Trip not found.")
		}
		return s.cancel(s.rides[i])
	})
	on("POST /pcs", true, func(s *service, _ string, q *http.Request, now time.Time) (any, *no) {
		p := &pcs{}
		if json.NewDecoder(q.Body).Decode(p) != nil || strings.TrimSpace(p.Signer) == "" || p.Signed == "" {
			return nil, refuse(400, "not_signed", "A PCS needs the signer's name and the date they signed.")
		}
		signed, err := time.Parse(time.DateOnly, p.Signed)
		switch {
		case p.Signed > now.Format(time.DateOnly):
			return nil, refuse(400, "signed_in_future", "The signed date is in the future.")
		case err != nil || p.Expires < p.Signed || p.Repeat && (p.Role != "MD" && p.Role != "DO" || p.Expires > signed.AddDate(0, 0, 60).Format(time.DateOnly)):
			return nil, refuse(400, "bad_pcs", "A certification for rides that repeat needs a physician and is good for 60 days.")
		case !slices.ContainsFunc(s.patients, func(x *person) bool { return x.ID == p.Patient }):
			return nil, refuse(400, "unknown_patient", "That patient is not in this agency.")
		}
		p.ID = d.id("PCS")
		s.pcs = append(s.pcs, p)
		return map[string]string{"pcs_id": p.ID}, nil
	})
	return m
}

func waiting(x *Ride) bool { return x.Status == "booked" || x.Status == "assigned" }

func (s *service) cancel(x *Ride) (any, *no) {
	switch x.Status {
	case "completed", "cancelled":
		return nil, refuse(409, "trip_closed", "That trip is already %s.", x.Status)
	case "transporting", "arrived":
		return nil, refuse(409, "patient_aboard", "The patient is already with a crew.")
	}
	x.Status = "cancelled"
	if x.Leg == "out" && x.Round != nil {
		for _, y := range s.rides {
			if y.Round != nil && *y.Round == *x.Round && y.Leg == "return" && waiting(y) {
				y.Status = "cancelled"
			}
		}
	}
	return map[string]bool{"ok": true}, nil
}

func (d *Dispatch) book(s *service, agency string, q *http.Request, now time.Time) (any, *no) {
	var in struct {
		Priority    string                             `json:"priority"`
		Level       string                             `json:"level"`
		Patient     string                             `json:"patient_id"`
		New         *struct{ Name, Birth_date string } `json:"new_patient"`
		Caller      string                             `json:"caller_name"`
		From        string                             `json:"origin_id"`
		To          string                             `json:"destination_id"`
		Pickup      time.Time                          `json:"pickup_at"`
		Appointment *time.Time                         `json:"appointment_at"`
		Reason      string                             `json:"reason"`
		Why         string                             `json:"why_ambulance"`
		Return      *struct {
			Pickup   time.Time `json:"pickup_at"`
			WillCall bool      `json:"will_call"`
		} `json:"return"`
	}
	known := func(id string) bool { return slices.ContainsFunc(s.places, func(p Place) bool { return p.ID == id }) }
	switch err := json.NewDecoder(q.Body).Decode(&in); {
	case err != nil:
		return nil, refuse(400, "bad_json", "This is not JSON.")
	case in.Priority != "scheduled":
		return nil, refuse(400, "bad_priority", "Priority is emergency, urgent or scheduled.")
	case !slices.Contains([]string{"WC", "BLS", "ALS", "CCT"}, in.Level):
		return nil, refuse(400, "bad_level", "Level is WC, BLS, ALS or CCT.")
	case in.Pickup.Before(now.Add(-2 * time.Hour)):
		return nil, refuse(400, "bad_pickup", "Pickup time is in the past or more than a year away.")
	case in.Appointment != nil && !in.Appointment.After(in.Pickup):
		return nil, refuse(400, "bad_appointment", "The appointment has to be after the pickup.")
	case in.Return != nil && !in.Return.Pickup.After(in.Pickup):
		return nil, refuse(400, "bad_return", "The return pickup has to be after the first pickup.")
	case !known(in.From) || !known(in.To):
		return nil, refuse(400, "unknown_place", "That place is not in this agency.")
	case in.Patient == "" && in.New == nil:
		return nil, refuse(400, "patient_missing", "Only an emergency can be booked without a patient.")
	}
	if in.Patient == "" {
		p := &person{d.id("PAT"), in.New.Name, in.New.Birth_date}
		s.patients, in.Patient = append(s.patients, p), p.ID
	} else if !slices.ContainsFunc(s.patients, func(x *person) bool { return x.ID == in.Patient }) {
		return nil, refuse(400, "unknown_patient", "That patient is not in this agency.")
	}
	for _, x := range s.rides {
		if gap := x.Pickup.Sub(in.Pickup).Abs(); x.Patient == in.Patient && x.From == in.From && gap <= time.Hour && x.Status != "completed" && x.Status != "cancelled" {
			return nil, refuse(409, "possible_duplicate", "This patient already has trip %s from there within an hour.", x.ID)
		}
	}
	out := &Ride{ID: d.id("TRP"), Agency: agency, Leg: "out", Day: in.Pickup.In(s.loc).Format(time.DateOnly), Level: in.Level, Patient: in.Patient, Caller: in.Caller, From: in.From, To: in.To, Pickup: in.Pickup, Reason: in.Reason, Why: in.Why, Status: "booked"}
	l := []*Ride{out}
	if in.Return != nil {
		round := d.id("RND")
		back := *out
		back.ID, back.Leg, back.From, back.To, back.Pickup, back.WillCall, back.Day = d.id("TRP"), "return", in.To, in.From, in.Return.Pickup, in.Return.WillCall, in.Return.Pickup.In(s.loc).Format(time.DateOnly)
		out.Round, back.Round = &round, &round
		l = append(l, &back)
	}
	s.rides = append(s.rides, l...)
	return map[string]any{"trips": l, "suggestions": []any{}}, nil
}

func (d *Dispatch) addRepeat(s *service, _ string, q *http.Request, now time.Time) (any, *no) {
	r := &repeat{}
	if json.NewDecoder(q.Body).Decode(r) != nil || r.Appointment <= r.Pickup || r.Return != nil && *r.Return <= r.Appointment || len(r.Weekdays) == 0 || r.Start == "" {
		return nil, refuse(400, "bad_repeat", "The appointment has to be after the pickup, and the return after the appointment, on the same day.")
	}
	if !slices.ContainsFunc(s.patients, func(x *person) bool { return x.ID == r.Patient }) {
		return nil, refuse(400, "unknown_patient", "That patient is not in this agency.")
	}
	r.ID, r.Active = d.id("RPT"), true
	s.repeats = append(s.repeats, r)
	d.tick(s, now)
	return map[string]string{"repeat_id": r.ID}, nil
}

// tick makes the trips of repeating rides two weeks ahead, and in the demo lets rides go.
func (d *Dispatch) tick(s *service, now time.Time) {
	for _, r := range s.repeats {
		if !r.Active {
			continue
		}
		for i := range 15 {
			t := now.AddDate(0, 0, i)
			day := t.Format(time.DateOnly)
			if day < r.Start || r.End != nil && day > *r.End || !slices.Contains(r.Weekdays, int(t.Weekday())) || slices.ContainsFunc(s.rides, func(x *Ride) bool { return x.Repeat != nil && *x.Repeat == r.ID && x.Day == day }) {
				continue
			}
			at := func(clock string) time.Time {
				t, _ := time.ParseInLocation("2006-01-02 15:04", day+" "+clock, s.loc)
				return t
			}
			if at(r.Pickup).Before(now) {
				continue
			}
			round := r.ID + "/" + day
			s.rides = append(s.rides, &Ride{ID: d.id("TRP"), Repeat: &r.ID, Round: &round, Leg: "out", Day: day, Level: r.Level, Patient: r.Patient, From: r.From, To: r.To, Pickup: at(r.Pickup), Reason: r.Reason, Why: r.Why, Status: "booked"})
			if r.Return != nil {
				s.rides = append(s.rides, &Ride{ID: d.id("TRP"), Repeat: &r.ID, Round: &round, Leg: "return", Day: day, Level: r.Level, Patient: r.Patient, From: r.To, To: r.From, Pickup: at(*r.Return), WillCall: true, Reason: r.Reason, Why: r.Why, Status: "booked"})
			}
		}
	}
	if d.Drive {
		for _, x := range s.rides {
			d.drive(x, now)
		}
	}
}

// drive says how far a ride is by the clock alone.
func (d *Dispatch) drive(x *Ride, now time.Time) {
	if x.Status == "completed" || x.Status == "cancelled" {
		return
	}
	since := now.Sub(x.Pickup)
	name := fmt.Sprintf("Medic %d", len(x.ID)+int(x.ID[len(x.ID)-1]-'0'))
	eta := x.Pickup.Add(time.Duration(x.ID[len(x.ID)-1]-'0') * time.Minute)
	switch {
	case since > 50*time.Minute:
		done := x.Pickup.Add(50 * time.Minute)
		x.Status, x.Done, x.Projected, x.Vehicle = "completed", &done, nil, &name
	case since > 15*time.Minute:
		x.Status, x.Projected, x.Vehicle = "transporting", nil, &name
	case since > 5*time.Minute:
		x.Status, x.Projected, x.Vehicle = "on_scene", nil, &name
	case since > -20*time.Minute:
		x.Status, x.Projected, x.Vehicle = "enroute", &eta, &name
	case since > -24*time.Hour:
		x.Status, x.Projected, x.Vehicle = "assigned", &eta, &name
	}
}

// Rough says how many answers of a hundred get lost, and how many of the next ones for sure.
func (d *Dispatch) Rough(bad, next int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Bad, d.LoseNext = bad, next
}

// Count is how many answers were lost after the work was done, and how often dispatch was asked.
func (d *Dispatch) Count() (lost, calls int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.Lost, d.Calls
}

// Rides are copies of every ride of an agency, in the order they were booked.
func (d *Dispatch) Rides(agency string) (out []Ride) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, x := range d.at(agency).rides {
		out = append(out, *x)
	}
	return out
}

// Patients are the people an agency knows.
func (d *Dispatch) Patients(agency string) (out []person) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, x := range d.at(agency).patients {
		out = append(out, *x)
	}
	return out
}

// Certifications are what was filed at an agency.
func (d *Dispatch) Certifications(agency string) (out []pcs) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, x := range d.at(agency).pcs {
		out = append(out, *x)
	}
	return out
}

// Cancel is a dispatcher who cancels a ride by hand. It says whether that was still possible.
func (d *Dispatch) Cancel(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, s := range d.all {
		for _, x := range s.rides {
			if x.ID == id && waiting(x) {
				_, e := s.cancel(x)
				return e == nil
			}
		}
	}
	return false
}
