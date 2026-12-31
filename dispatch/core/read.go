package core

import (
	"context"
	"strings"
	"time"
)

type BoardUnit struct {
	*Unit
	OnDuty  bool     `json:"on_duty"`
	TripIDs []string `json:"trip_ids"` // in the order the plan expects
}

type Board struct {
	Agency Agency      `json:"agency"`
	Now    time.Time   `json:"now"`
	Date   string      `json:"date"`
	Trips  []*Trip     `json:"trips"`
	Units  []BoardUnit `json:"units"`
	Alerts []Alert     `json:"alerts"`
}

// Board is everything the live screen shows for one date, plus any older trip still open.
func (s *Service) Board(ctx context.Context, agencyID, date string) (*Board, error) {
	b := &Board{Units: []BoardUnit{}}
	err := s.run(ctx, agencyID, false, func(o *op) error {
		if date == "" {
			date = o.date(o.now)
		}
		from, err := o.wall(date, "00:00", 0)
		if err != nil {
			return err
		}
		to := time.Date(from.Year(), from.Month(), from.Day()+1, 0, 0, 0, 0, o.loc)
		b.Agency, b.Now, b.Date = o.Agency, o.now, date
		st, err := o.load(maxTime(to, o.now.Add(time.Minute)))
		if err != nil {
			return err
		}
		if b.Trips, err = o.trips(`AND (t.service_date = $2::date OR ($2::date = $3::date AND t.status NOT IN ('completed','cancelled') AND t.pickup_at < $4)) ORDER BY t.pickup_at, t.trip_id`,
			date, o.date(o.now), o.now); err != nil {
			return err
		}
		for _, t := range b.Trips {
			if p := st.byTrip[t.TripID]; p != nil {
				t.ProjectedAt, t.DoneBy, t.LateMinutes = p.ProjectedAt, p.DoneBy, p.LateMinutes
			}
		}
		for _, u := range st.units {
			if !u.End.After(from) || !u.Start.Before(to) {
				continue
			}
			bu := BoardUnit{Unit: u, OnDuty: u.Status == "ready" && !o.now.Before(u.Start) && o.now.Before(u.End), TripIDs: []string{}}
			for _, j := range order(u.Jobs) {
				bu.TripIDs = append(bu.TripIDs, j.TripID)
			}
			b.Units = append(b.Units, bu)
		}
		b.Alerts, err = collect[Alert](o, `SELECT alert_id, kind, subject_id, severity, message, opened_at FROM alerts WHERE agency_id=$1 AND closed_at IS NULL
			ORDER BY array_position(ARRAY['critical','warning','task'], severity),
			array_position(ARRAY['confirm_emergency','relief_needed','not_moving','no_crew','late','crew_problem','paperwork'], kind), opened_at, alert_id`, o.AgencyID)
		return err
	})
	return b, err
}

type Event struct {
	At     time.Time `json:"at" db:"at"`
	Actor  string    `json:"actor" db:"actor"`
	Kind   string    `json:"kind" db:"kind"`
	Detail string    `json:"detail" db:"detail"`
}

type TripDetail struct {
	Trip   *Trip   `json:"trip"`
	Events []Event `json:"events"`
}

func (s *Service) Trip(ctx context.Context, agencyID, tripID string) (*TripDetail, error) {
	d := &TripDetail{}
	err := s.run(ctx, agencyID, false, func(o *op) (err error) {
		if d.Trip, err = o.trip(tripID); err != nil {
			return err
		}
		if d.Trip.open() {
			st, err := o.load(d.Trip.PickupAt.Add(time.Minute))
			if err != nil {
				return err
			}
			if p := st.byTrip[tripID]; p != nil {
				d.Trip = p
			}
		}
		d.Events, err = collect[Event](o, `SELECT e.at, COALESCE(s.name, e.actor) AS actor, e.kind, e.detail FROM events e LEFT JOIN staff s ON s.staff_id = e.actor
			WHERE e.agency_id=$1 AND e.subject_id=$2 ORDER BY e.event_id`, o.AgencyID, tripID)
		return err
	})
	return d, err
}

type Choice struct {
	ID       string  `json:"id" db:"id"`
	Name     string  `json:"name" db:"name"`
	Kind     string  `json:"kind" db:"kind"`
	PayerID  *string `json:"payer_id,omitempty" db:"payer_id"`
	MemberID *string `json:"member_id,omitempty" db:"member_id"`
	Status   *string `json:"status,omitempty" db:"status"`
	Note     *string `json:"note,omitempty" db:"note"`
}

type Place struct {
	ID   string  `json:"id" db:"id"`
	Name string  `json:"name" db:"name"`
	Kind string  `json:"kind" db:"kind"`
	Lat  float64 `json:"lat" db:"lat"`
	Lon  float64 `json:"lon" db:"lon"`
}

// Setup is the reference data the screen needs for its lists.
type Setup struct {
	Agency   Agency    `json:"agency"`
	Staff    []Choice  `json:"staff"`
	Places   []Place   `json:"places"`
	Vehicles []Choice  `json:"vehicles"`
	Payers   []Choice  `json:"payers"`
	Patients []Choice  `json:"patients"`
	Patterns []Pattern `json:"shift_patterns"`
}

const patientChoice = `SELECT patient_id AS id, name, COALESCE(birth_date::text,'') AS kind, payer_id, member_id, NULL::text AS status, NULL::text AS note FROM patients WHERE agency_id=$1 `

// Patients finds up to 30 patients. Every word of q must be in the name or in the birth date.
func (s *Service) Patients(ctx context.Context, agencyID, q string) (list []Choice, err error) {
	words := strings.Fields(strings.ToLower(q))
	if len(words) > 6 {
		words = words[:6]
	}
	if words == nil {
		words = []string{}
	}
	err = s.run(ctx, agencyID, false, func(o *op) (err error) {
		list, err = collect[Choice](o, patientChoice+`AND NOT EXISTS (SELECT 1 FROM unnest($2::text[]) w WHERE position(w IN lower(name)) = 0 AND position(w IN COALESCE(birth_date::text,'')) = 0)
			ORDER BY starts_with(lower(name), COALESCE($2[1],'')) DESC, name, patient_id LIMIT 30`, o.AgencyID, words)
		return err
	})
	return list, err
}

// Setup gives the lists. Without all, the patients stay out: after some years they are far more than the rest together.
func (s *Service) Setup(ctx context.Context, agencyID string, all bool) (*Setup, error) {
	out := &Setup{}
	err := s.run(ctx, agencyID, false, func(o *op) (err error) {
		out.Agency = o.Agency
		none := `NULL::text AS payer_id, NULL::text AS member_id, NULL::text AS status, NULL::text AS note`
		for _, q := range []struct {
			to  *[]Choice
			sql string
		}{
			{&out.Staff, `SELECT staff_id AS id, name, CASE role WHEN 'dispatcher' THEN 'dispatcher' ELSE cert END AS kind, ` + none + ` FROM staff WHERE agency_id=$1 AND active ORDER BY name`},
			{&out.Vehicles, `SELECT vehicle_id AS id, name, level AS kind, NULL::text AS payer_id, NULL::text AS member_id, status, status_note AS note FROM vehicles WHERE agency_id=$1 ORDER BY name`},
			{&out.Payers, `SELECT payer_id AS id, name, kind, ` + none + ` FROM payers WHERE agency_id=$1 ORDER BY name`},
			{&out.Patients, patientChoice + `AND $2 ORDER BY name`},
		} {
			args := []any{o.AgencyID}
			if q.to == &out.Patients {
				args = append(args, all)
			}
			if *q.to, err = collect[Choice](o, q.sql, args...); err != nil {
				return err
			}
		}
		if out.Places, err = collect[Place](o, `SELECT place_id AS id, name, kind, lat, lon FROM places WHERE agency_id=$1 AND kind <> 'scene' ORDER BY name`, o.AgencyID); err != nil {
			return err
		}
		out.Patterns, err = collect[Pattern](o, `SELECT pattern_id, vehicle_id, crew, weekdays, to_char(start_local,'HH24:MI') AS start_local, hours, start_date::text AS start_date, end_date::text AS end_date
			FROM shift_patterns WHERE agency_id=$1 ORDER BY pattern_id`, o.AgencyID)
		return err
	})
	return out, err
}

func (s *Service) Agencies(ctx context.Context) ([]Agency, error) {
	rows, err := s.DB.Query(ctx, `SELECT agency_id, name, timezone, autopilot, book_ahead_days, plan_ahead_hours, late_warn_minutes FROM agencies ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Agency{}
	for rows.Next() {
		var a Agency
		if err := rows.Scan(&a.AgencyID, &a.Name, &a.Timezone, &a.Autopilot, &a.BookAhead, &a.PlanAhead, &a.LateWarn); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Service) SetAutopilot(ctx context.Context, agencyID, dispatcher string, on bool) error {
	return s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		if err := o.exec(`UPDATE agencies SET autopilot=$2 WHERE agency_id=$1`, o.AgencyID, on); err != nil {
			return err
		}
		return o.log(dispatcher, "autopilot", o.AgencyID, "%t", on)
	})
}

// Member is one of the staff, for planning.
type Member struct {
	StaffID string  `json:"staff_id" db:"staff_id"`
	Name    string  `json:"name" db:"name"`
	Role    string  `json:"role" db:"role"`
	Cert    string  `json:"cert" db:"cert"`
	Until   *string `json:"cert_expires" db:"cert_expires"`
}

// Staff lists everybody who works here now.
func (s *Service) Staff(ctx context.Context, agencyID string) (list []Member, err error) {
	err = s.run(ctx, agencyID, false, func(o *op) error {
		list, err = collect[Member](o, `SELECT staff_id, name, role, cert, cert_expires::text AS cert_expires FROM staff WHERE agency_id=$1 AND active ORDER BY name, staff_id`, o.AgencyID)
		return err
	})
	return
}

// ShiftSeen is a shift of any time, also a past one.
type ShiftSeen struct {
	ShiftID     string    `json:"shift_id" db:"shift_id"`
	VehicleID   string    `json:"vehicle_id" db:"vehicle_id"`
	VehicleName string    `json:"vehicle_name" db:"vehicle_name"`
	Vehicle     string    `json:"vehicle_level" db:"vehicle_level"`
	BaseID      string    `json:"base_id" db:"base_id"`
	Date        string    `json:"service_date" db:"service_date"`
	Start       time.Time `json:"start_at" db:"start_at"`
	End         time.Time `json:"end_at" db:"end_at"`
	Status      string    `json:"status" db:"status"`
	DropReason  string    `json:"drop_reason" db:"drop_reason"`
	HeldFor     string    `json:"held_for" db:"held_for"`
	Crew        []string  `json:"crew" db:"crew"`             // staff numbers
	PatternID   *string   `json:"pattern_id" db:"pattern_id"` // the weekly pattern that made it
}

// Shifts lists the shifts that began in a range of dates, for planning.
func (s *Service) Shifts(ctx context.Context, agencyID, from, to string) (list []ShiftSeen, err error) {
	err = s.run(ctx, agencyID, false, func(o *op) error {
		if from > to || from == "" {
			return bad("bad_range", "Give a from date and a to date, YYYY-MM-DD.")
		}
		list, err = collect[ShiftSeen](o, `SELECT s.shift_id, s.vehicle_id, v.name AS vehicle_name, v.level AS vehicle_level, v.base_id, s.service_date::text AS service_date,
			s.start_at, s.end_at, s.status, s.drop_reason, s.held_for, s.pattern_id,
			COALESCE((SELECT array_agg(c.staff_id ORDER BY c.staff_id) FROM shift_crew c WHERE c.agency_id=s.agency_id AND c.shift_id=s.shift_id AND c.active), '{}') AS crew FROM shifts s JOIN vehicles v USING (agency_id, vehicle_id)
			WHERE s.agency_id=$1 AND s.service_date BETWEEN $2::date AND $3::date ORDER BY s.start_at, s.shift_id`, o.AgencyID, from, to)
		return err
	})
	return
}

type BillingFeed struct {
	AgencyID string         `json:"agency_id"`
	From     string         `json:"from"`
	To       string         `json:"to"`
	Counts   map[string]int `json:"counts"`
	Trips    []*Trip        `json:"trips"`
}

// Billing hands every trip in a date range to billing: done, cancelled and still open alike, so none can go missing.
func (s *Service) Billing(ctx context.Context, agencyID, from, to string) (*BillingFeed, error) {
	b := &BillingFeed{AgencyID: agencyID, From: from, To: to, Counts: map[string]int{"ready": 0, "completed_with_gaps": 0, "cancelled": 0, "open": 0, "billed": 0}}
	err := s.run(ctx, agencyID, false, func(o *op) (err error) {
		if from > to || from == "" {
			return bad("bad_range", "Give a from date and a to date, YYYY-MM-DD.")
		}
		if b.Trips, err = o.trips(`AND t.service_date BETWEEN $2::date AND $3::date ORDER BY t.service_date, t.pickup_at, t.trip_id`, from, to); err != nil {
			return err
		}
		for _, t := range b.Trips {
			switch {
			case t.ClaimID != nil:
				b.Counts["billed"]++
			case t.Status == "cancelled":
				b.Counts["cancelled"]++
			case t.open():
				b.Counts["open"]++
			case len(t.BillingGaps) > 0:
				b.Counts["completed_with_gaps"]++
			default:
				b.Counts["ready"]++
			}
		}
		return nil
	})
	return b, err
}

// SetClaim lets billing write its claim_id back on a finished trip, once.
func (s *Service) SetClaim(ctx context.Context, agencyID, tripID, claimID string) error {
	return s.run(ctx, agencyID, true, func(o *op) error {
		if claimID == "" {
			return bad("claim_missing", "claim_id is empty.")
		}
		t, err := o.trip(tripID)
		if err != nil {
			return err
		}
		if t.Status != "completed" {
			return conflict("not_completed", "Only a completed trip can be billed.")
		}
		if t.ClaimID != nil && *t.ClaimID != claimID {
			return conflict("already_billed", "This trip already has claim %s.", *t.ClaimID)
		} else if t.ClaimID != nil {
			return nil
		}
		if err := o.exec(`UPDATE trips SET claim_id=$2 WHERE trip_id=$1`, tripID, claimID); err != nil {
			return err
		}
		return o.log("billing", "claim", tripID, "%s", claimID)
	})
}
