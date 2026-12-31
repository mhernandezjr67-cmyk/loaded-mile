package core

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base32"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

const Autopilot = "autopilot"

// Service is the only way anything changes dispatch data.
type Service struct {
	DB    *pgxpool.Pool
	Now   func() time.Time
	NewID func(prefix string) string
}

func New(db *pgxpool.Pool) *Service {
	return &Service{DB: db, Now: time.Now, NewID: func(prefix string) string {
		b := make([]byte, 10)
		rand.Read(b)
		return prefix + "-" + base32.StdEncoding.EncodeToString(b)[:12]
	}}
}

func (s *Service) Migrate(ctx context.Context) error {
	_, err := s.DB.Exec(ctx, schema)
	return err
}

// Problem is an error the caller can fix. Code is stable; Message is for people.
type Problem struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (p *Problem) Error() string { return p.Message }

func bad(code, format string, a ...any) error {
	return &Problem{400, code, fmt.Sprintf(format, a...)}
}
func conflict(code, format string, a ...any) error {
	return &Problem{409, code, fmt.Sprintf(format, a...)}
}
func missing(what string) error { return &Problem{404, "not_found", what + " not found"} }

type Agency struct {
	AgencyID  string `json:"agency_id"`
	Name      string `json:"name"`
	Timezone  string `json:"timezone"`
	Autopilot bool   `json:"autopilot"`
	BookAhead int    `json:"book_ahead_days"`
	PlanAhead int    `json:"plan_ahead_hours"`
	LateWarn  int    `json:"late_warn_minutes"`
}

// op is one transaction on one agency. The agency row is locked, so changes to an agency happen one at a time.
type op struct {
	pgx.Tx
	ctx context.Context
	s   *Service
	Agency
	loc *time.Location
	now time.Time
}

func (s *Service) run(ctx context.Context, agencyID string, write bool, f func(*op) error) error {
	opts := pgx.TxOptions{}
	lock := " FOR NO KEY UPDATE"
	if !write {
		opts = pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}
		lock = ""
	}
	err := pgx.BeginTxFunc(ctx, s.DB, opts, func(tx pgx.Tx) error {
		o := &op{Tx: tx, ctx: ctx, s: s}
		err := tx.QueryRow(ctx, `SELECT agency_id, name, timezone, autopilot, book_ahead_days, plan_ahead_hours, late_warn_minutes
			FROM agencies WHERE agency_id = $1`+lock, agencyID).
			Scan(&o.AgencyID, &o.Name, &o.Timezone, &o.Autopilot, &o.BookAhead, &o.PlanAhead, &o.LateWarn)
		if errors.Is(err, pgx.ErrNoRows) {
			return missing("Agency")
		} else if err != nil {
			return err
		}
		if o.loc, err = time.LoadLocation(o.Timezone); err != nil {
			return err
		}
		o.now = s.Now().In(o.loc).Truncate(time.Second)
		return f(o)
	})
	return friendly(err)
}

// friendly turns database rule violations into answers a caller can act on.
func friendly(err error) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return err
	}
	switch pg.ConstraintName {
	case "vehicle_one_shift_at_a_time":
		return conflict("vehicle_busy", "That vehicle is already on another shift at that time.")
	case "person_one_shift_at_a_time":
		return conflict("crew_busy", "Someone on that crew is already on another shift at that time.")
	case "person_confirms_emergency":
		return conflict("needs_dispatcher", "A dispatcher has to confirm this assignment.")
	case "different_places":
		return bad("same_place", "Pickup and drop-off are the same place.")
	}
	switch pg.Code {
	case "23503":
		return bad("unknown_id", "One of the ids does not exist in this agency (%s).", pg.ConstraintName)
	case "22007", "22008":
		return bad("bad_date", "Dates are YYYY-MM-DD and clock times are HH:MM.")
	case "23514", "22P02", "23502":
		return bad("invalid_value", "A value is not allowed (%s).", pg.ConstraintName+pg.ColumnName)
	case "23505":
		return conflict("already_exists", "That already exists (%s).", pg.ConstraintName)
	}
	return err
}

func (o *op) exec(sql string, args ...any) error {
	_, err := o.Exec(o.ctx, sql, args...)
	return err
}

func (o *op) log(actor, kind, subject, format string, a ...any) error {
	return o.exec(`INSERT INTO events (agency_id, at, actor, kind, subject_id, detail) VALUES ($1,$2,$3,$4,$5,$6)`,
		o.AgencyID, o.now, actor, kind, subject, fmt.Sprintf(format, a...))
}

// dispatcher checks that the person acting is an active dispatcher of this agency.
func (o *op) dispatcher(staffID string) error {
	var ok bool
	err := o.QueryRow(o.ctx, `SELECT EXISTS (SELECT 1 FROM staff WHERE agency_id=$1 AND staff_id=$2 AND role='dispatcher' AND active)`,
		o.AgencyID, staffID).Scan(&ok)
	if err == nil && !ok {
		return &Problem{403, "not_a_dispatcher", "Only an active dispatcher of this agency can do that."}
	}
	return err
}

func collect[T any](o *op, sql string, args ...any) ([]T, error) {
	rows, err := o.Query(o.ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByName[T])
	if out == nil {
		out = []T{}
	}
	return out, err
}

func (o *op) date(t time.Time) string { return t.In(o.loc).Format(time.DateOnly) }

// wall is a local clock time on a date. Built from the calendar, so 07:00 stays 07:00 across clock changes.
func (o *op) wall(date, clock string, addHours int) (time.Time, error) {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return d, bad("bad_date", "Dates are YYYY-MM-DD.")
	}
	c, err := time.Parse("15:04", clock)
	if err != nil {
		return d, bad("bad_time", "Clock times are HH:MM.")
	}
	return time.Date(d.Year(), d.Month(), d.Day(), c.Hour()+addHours, c.Minute(), 0, 0, o.loc), nil
}

// Trip is a trip with the names a screen needs. Miles are tenths, money is whole cents.
type Trip struct {
	TripID         string     `json:"trip_id" db:"trip_id"`
	AgencyID       string     `json:"agency_id" db:"agency_id"`
	ClaimID        *string    `json:"claim_id" db:"claim_id"`
	RepeatID       *string    `json:"repeat_id" db:"repeat_id"`
	RoundID        *string    `json:"round_id" db:"round_id"`
	Leg            string     `json:"leg" db:"leg"`
	ServiceDate    string     `json:"service_date" db:"service_date"`
	Priority       string     `json:"priority" db:"priority"`
	Level          string     `json:"level" db:"level"`
	PatientID      *string    `json:"patient_id" db:"patient_id"`
	PatientName    *string    `json:"patient_name" db:"patient_name"`
	Weight         *int       `json:"weight_lb" db:"weight_lb"`
	CallerName     string     `json:"caller_name" db:"caller_name"`
	CallerPhone    string     `json:"caller_phone" db:"caller_phone"`
	OriginID       string     `json:"origin_id" db:"origin_id"`
	OriginName     string     `json:"origin_name" db:"origin_name"`
	SceneLat       float64    `json:"origin_lat" db:"scene_lat"` // where the call came from, also when a relief crew met them elsewhere
	SceneLon       float64    `json:"origin_lon" db:"scene_lon"`
	DestinationID  string     `json:"destination_id" db:"destination_id"`
	DestName       string     `json:"destination_name" db:"destination_name"`
	PickupAt       time.Time  `json:"pickup_at" db:"pickup_at"`
	AppointmentAt  *time.Time `json:"appointment_at" db:"appointment_at"`
	WillCall       bool       `json:"will_call" db:"will_call"`
	Reason         string     `json:"reason" db:"reason"`
	WhyAmbulance   string     `json:"why_ambulance" db:"why_ambulance"`
	PayerID        *string    `json:"payer_id" db:"payer_id"`
	PayerName      *string    `json:"payer_name" db:"payer_name"`
	PayerKind      *string    `json:"payer_kind" db:"payer_kind"`
	AuthRule       *string    `json:"-" db:"auth_rule"`
	MemberID       string     `json:"member_id" db:"member_id"`
	PcsID          *string    `json:"pcs_id" db:"pcs_id"`
	AuthID         *string    `json:"auth_id" db:"auth_id"`
	AuthNumber     *string    `json:"auth_number" db:"auth_number"` // the plan's own number, for the claim
	AuthFrom       *string    `json:"auth_from" db:"auth_from"`
	AuthTo         *string    `json:"auth_to" db:"auth_to"`
	MilesEstimated int        `json:"miles_estimated_tenths" db:"miles_estimated_tenths"`
	MilesLoaded    *int64     `json:"miles_loaded_tenths" db:"miles_loaded_tenths"`
	QuoteCents     int64      `json:"quote_cents" db:"quote_cents"`
	Status         string     `json:"status" db:"status"`
	ShiftID        *string    `json:"shift_id" db:"shift_id"`
	VehicleName    *string    `json:"vehicle_name" db:"vehicle_name"`
	AssignedBy     *string    `json:"assigned_by" db:"assigned_by"`
	NeedsRelief    bool       `json:"needs_relief" db:"needs_relief"`
	ConfirmedBy    *string    `json:"confirmed_by" db:"confirmed_by"`
	ConfirmedAt    *time.Time `json:"confirmed_at" db:"confirmed_at"`
	EnrouteAt      *time.Time `json:"enroute_at" db:"enroute_at"`
	OnSceneAt      *time.Time `json:"on_scene_at" db:"on_scene_at"`
	TransportingAt *time.Time `json:"transporting_at" db:"transporting_at"`
	ArrivedAt      *time.Time `json:"arrived_at" db:"arrived_at"`
	CompletedAt    *time.Time `json:"completed_at" db:"completed_at"`
	CancelledAt    *time.Time `json:"cancelled_at" db:"cancelled_at"`
	CancelReason   string     `json:"cancel_reason" db:"cancel_reason"`
	CreatedAt      time.Time  `json:"created_at" db:"created_at"`
	OriginLat      float64    `json:"-" db:"origin_lat"`
	OriginLon      float64    `json:"-" db:"origin_lon"`
	DestLat        float64    `json:"destination_lat" db:"dest_lat"`
	DestLon        float64    `json:"destination_lon" db:"dest_lon"`

	// Worked out when the trip is read.
	BillingGaps []Gap      `json:"billing_gaps" db:"-"`
	ProjectedAt *time.Time `json:"projected_pickup_at" db:"-"`
	DoneBy      *time.Time `json:"projected_done_at" db:"-"`
	LateMinutes int        `json:"late_minutes" db:"-"`
}

const tripSelect = `SELECT t.trip_id, t.agency_id, t.claim_id, t.repeat_id, t.round_id, t.leg, t.service_date::text AS service_date, t.priority, t.level,
	t.patient_id, p.name AS patient_name, p.weight_lb, t.caller_name, t.caller_phone,
	t.origin_id, a.name AS origin_name, a.lat AS scene_lat, a.lon AS scene_lon, t.destination_id, b.name AS destination_name,
	t.pickup_at, t.appointment_at, t.will_call, t.reason, t.why_ambulance, t.payer_id, y.name AS payer_name, y.kind AS payer_kind, y.auth_rule,
	t.member_id, t.pcs_id, t.auth_id, u.auth_number, u.start_date::text AS auth_from, u.end_date::text AS auth_to, t.miles_estimated_tenths,
	CASE WHEN t.miles_unknown THEN NULL ELSE t.relief_miles_tenths + t.odometer_end_tenths - t.odometer_start_tenths END AS miles_loaded_tenths,
	t.quote_cents, t.status, t.shift_id, v.name AS vehicle_name, t.assigned_by, t.needs_relief, t.confirmed_by, t.confirmed_at,
	t.enroute_at, t.on_scene_at, t.transporting_at, t.arrived_at, t.completed_at, t.cancelled_at, t.cancel_reason, t.created_at,
	COALESCE(t.meet_lat, a.lat) AS origin_lat, COALESCE(t.meet_lon, a.lon) AS origin_lon, b.lat AS dest_lat, b.lon AS dest_lon
	FROM trips t
	JOIN places a ON a.agency_id = t.agency_id AND a.place_id = t.origin_id
	JOIN places b ON b.agency_id = t.agency_id AND b.place_id = t.destination_id
	LEFT JOIN patients p ON p.patient_id = t.patient_id
	LEFT JOIN payers y ON y.payer_id = t.payer_id
	LEFT JOIN authorizations u ON u.auth_id = t.auth_id
	LEFT JOIN shifts h ON h.shift_id = t.shift_id
	LEFT JOIN vehicles v ON v.vehicle_id = h.vehicle_id
	WHERE t.agency_id = $1 `

func (o *op) trips(where string, args ...any) ([]*Trip, error) {
	list, err := collect[Trip](o, tripSelect+where, append([]any{o.AgencyID}, args...)...)
	if err != nil {
		return nil, err
	}
	out := make([]*Trip, len(list))
	for i := range list {
		t := &list[i]
		for _, at := range []*time.Time{&t.PickupAt, &t.CreatedAt, t.AppointmentAt, t.ConfirmedAt, t.EnrouteAt, t.OnSceneAt,
			t.TransportingAt, t.ArrivedAt, t.CompletedAt, t.CancelledAt} {
			if at != nil {
				*at = at.In(o.loc)
			}
		}
		t.BillingGaps = gaps(t)
		out[i] = t
	}
	return out, nil
}

func (o *op) trip(id string) (*Trip, error) {
	list, err := o.trips(`AND t.trip_id = $2`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, missing("Trip")
	}
	return list[0], nil
}

func (t *Trip) job() *Job {
	j := &Job{TripID: t.TripID, Priority: t.Priority, Level: t.Level, Pickup: t.PickupAt, WillCall: t.WillCall, Appt: t.AppointmentAt,
		From: Point{t.OriginLat, t.OriginLon}, To: Point{t.DestLat, t.DestLon}, Status: t.Status, Relief: t.NeedsRelief,
		EnrouteAt: t.EnrouteAt, OnSceneAt: t.OnSceneAt, TransportingAt: t.TransportingAt, ArrivedAt: t.ArrivedAt}
	if t.Weight != nil {
		j.Weight = *t.Weight
	}
	if t.ShiftID != nil {
		j.ShiftID = *t.ShiftID
	}
	j.Pinned = t.AssignedBy != nil && *t.AssignedBy != Autopilot
	return j
}

func (t *Trip) open() bool { return t.Status != "completed" && t.Status != "cancelled" }

// state is the board at one moment: units with their trips, and trips with no unit.
type state struct {
	units  []*Unit
	byID   map[string]*Unit
	trips  []*Trip
	byTrip map[string]*Trip
}

// load reads open trips up to a time, and every shift that matters to them.
func (o *op) load(until time.Time) (*state, error) {
	st := &state{byID: map[string]*Unit{}, byTrip: map[string]*Trip{}}
	var err error
	st.trips, err = o.trips(`AND t.status NOT IN ('completed','cancelled') AND t.pickup_at < $2 ORDER BY t.pickup_at, t.trip_id`, until)
	if err != nil {
		return nil, err
	}
	rows, err := o.Query(o.ctx, `SELECT h.shift_id, h.vehicle_id, v.name, v.level, v.max_weight_lb, b.lat, b.lon, h.start_at, h.end_at,
		h.service_date::text, h.status, v.status = 'out_of_service', v.back_at, CASE WHEN h.status = 'dropped' THEN h.drop_reason ELSE v.status_note END,
		d.lat, d.lon, h.held_for
		FROM shifts h JOIN vehicles v USING (vehicle_id) JOIN places b ON b.agency_id = v.agency_id AND b.place_id = v.base_id
		LEFT JOIN LATERAL (SELECT q.lat, q.lon FROM trips t JOIN places q ON q.agency_id = t.agency_id AND q.place_id = t.destination_id
			WHERE t.shift_id = h.shift_id AND t.status = 'completed' ORDER BY t.completed_at DESC LIMIT 1) d ON true
		WHERE h.agency_id = $1 AND ((h.end_at > $2 AND h.start_at < $3)
			OR EXISTS (SELECT 1 FROM trips t WHERE t.shift_id = h.shift_id AND t.status NOT IN ('completed','cancelled')))
		ORDER BY h.start_at, v.name`, o.AgencyID, o.now, until)
	if err != nil {
		return nil, err
	}
	var lat, lon *float64
	u := Unit{}
	_, err = pgx.ForEachRow(rows, []any{&u.ShiftID, &u.VehicleID, &u.VehicleName, &u.Vehicle, &u.MaxWeight, &u.Base.Lat, &u.Base.Lon, &u.Start, &u.End,
		&u.Date, &u.Status, &u.VehicleOut, &u.BackAt, &u.Note, &lat, &lon, &u.HeldFor}, func() error {
		c := u
		c.Start, c.End, c.Crew = c.Start.In(o.loc), c.End.In(o.loc), []Crew{}
		c.Pos = c.Base
		if lat != nil {
			c.Pos = Point{*lat, *lon}
		}
		if c.BackAt != nil {
			b := c.BackAt.In(o.loc)
			c.BackAt = &b
		}
		st.units = append(st.units, &c)
		st.byID[c.ShiftID] = &c
		return nil
	})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(st.units))
	for _, u := range st.units {
		ids = append(ids, u.ShiftID)
	}
	rows, err = o.Query(o.ctx, `SELECT c.shift_id, s.staff_id, s.name, s.cert, s.cert_expires::text
		FROM shift_crew c JOIN staff s USING (staff_id) WHERE c.shift_id = ANY($1) AND c.active AND s.active ORDER BY s.name`, ids)
	if err != nil {
		return nil, err
	}
	var id string
	var c Crew
	if _, err = pgx.ForEachRow(rows, []any{&id, &c.StaffID, &c.Name, &c.Cert, &c.CertExpires}, func() error {
		st.byID[id].Crew = append(st.byID[id].Crew, c)
		return nil
	}); err != nil {
		return nil, err
	}
	for _, u := range st.units {
		u.setLevel()
	}
	for _, t := range st.trips {
		st.byTrip[t.TripID] = t
		if t.ShiftID != nil {
			st.byID[*t.ShiftID].add(t.job())
		}
	}
	st.project(o.now)
	return st, nil
}

// project writes the expected pickup and lateness onto each trip that has a unit.
func (st *state) project(now time.Time) {
	for _, u := range st.units {
		stops, _ := u.timeline(now, u.Jobs)
		for i := range stops {
			t := st.byTrip[stops[i].TripID]
			at := stops[i].Arrive.In(t.PickupAt.Location()).Truncate(time.Second)
			end := stops[i].Finish.In(t.PickupAt.Location()).Truncate(time.Second)
			t.ProjectedAt, t.DoneBy = &at, &end
			t.LateMinutes = int(max(stops[i].Late, stops[i].ApptLate) + 0.5)
		}
	}
}
