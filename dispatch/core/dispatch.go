package core

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// until is how far ahead the planner looks.
func (o *op) until() time.Time { return o.now.Add(time.Duration(o.PlanAhead) * time.Hour) }

func (s *Service) Suggest(ctx context.Context, agencyID, tripID string) (out []Suggestion, err error) {
	err = s.run(ctx, agencyID, false, func(o *op) error {
		t, err := o.trip(tripID)
		if err != nil {
			return err
		}
		if !t.open() {
			return conflict("trip_closed", "That trip is already %s.", t.Status)
		}
		out, err = o.suggest(t)
		return err
	})
	return
}

func (o *op) suggest(t *Trip) ([]Suggestion, error) {
	st, err := o.load(maxTime(o.until(), t.PickupAt.Add(time.Hour)))
	if err != nil {
		return nil, err
	}
	return st.suggest(t, o.now), nil
}

func (st *state) suggest(t *Trip, now time.Time) []Suggestion {
	var near []*Unit
	at := t.PickupAt
	if t.job().NeedsPerson() {
		at = now
	}
	for _, u := range st.units {
		if u.Status == "ready" && at.Before(u.End) && u.Start.Before(maxTime(at, now).Add(time.Hour)) {
			near = append(near, u)
		}
	}
	return Suggest(near, t.job(), now)
}

// Assign puts a trip on a unit because a dispatcher said so. For an emergency this is the confirmation.
func (s *Service) Assign(ctx context.Context, agencyID, dispatcher, tripID, shiftID string) error {
	return s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		t, err := o.trip(tripID)
		if err != nil {
			return err
		}
		if t.Status != "booked" && t.Status != "assigned" {
			return conflict("too_late_to_assign", "That trip is already %s.", t.Status)
		}
		st, err := o.load(maxTime(o.until(), t.PickupAt.Add(time.Hour)))
		if err != nil {
			return err
		}
		u := st.byID[shiftID]
		if u == nil {
			return missing("Shift")
		}
		j := t.job()
		if why := u.cannot(j); why != "" {
			return conflict("unit_cannot", "%s cannot take this trip: %s.", u.VehicleName, why)
		}
		at := t.PickupAt
		if j.NeedsPerson() {
			at = maxTime(at, o.now)
		}
		if !at.Before(u.End) || !o.now.Before(u.End) || at.Before(u.from().Add(-time.Hour)) {
			return conflict("off_shift", "%s is not on shift at that time.", u.VehicleName)
		}
		if j.NeedsPerson() {
			// Free the unit: anything it is driving to without a patient goes back to be planned again.
			for _, k := range u.Jobs {
				if k.Status == "enroute" && !k.NeedsPerson() {
					if err := o.release(k.TripID, dispatcher, "crew sent to "+t.TripID); err != nil {
						return err
					}
				}
			}
		}
		if err := o.exec(`UPDATE trips SET shift_id=$2, status='assigned', assigned_by=$3, confirmed_by=$3, confirmed_at=$4 WHERE trip_id=$1`,
			tripID, shiftID, dispatcher, o.now); err != nil {
			return err
		}
		return o.log(dispatcher, "assigned", tripID, "%s (%s)", shiftID, u.VehicleName)
	})
}

// release takes a trip off its unit before the patient is aboard.
func (o *op) release(tripID, actor, why string) error {
	if err := o.exec(`UPDATE trips SET shift_id=NULL, status='booked', assigned_by=NULL, confirmed_by=NULL, confirmed_at=NULL, enroute_at=NULL WHERE trip_id=$1`, tripID); err != nil {
		return err
	}
	return o.log(actor, "released", tripID, "%s", why)
}

func (s *Service) Unassign(ctx context.Context, agencyID, dispatcher, tripID string) error {
	return s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		t, err := o.trip(tripID)
		if err != nil {
			return err
		}
		if t.Status != "assigned" && t.Status != "enroute" {
			return conflict("cannot_release", "Only a trip without the patient aboard can come off its unit.")
		}
		return o.release(tripID, dispatcher, "taken off by dispatcher")
	})
}

type Progress struct {
	Status   string `json:"status"`
	Odometer *int64 `json:"odometer_tenths"`
}

var steps = []string{"assigned", "enroute", "on_scene", "transporting", "arrived", "completed"}

// Advance records the next step of a trip. actor is a dispatcher or someone on the crew.
func (s *Service) Advance(ctx context.Context, agencyID, actor, tripID string, p Progress) error {
	return s.run(ctx, agencyID, true, func(o *op) error {
		t, err := o.trip(tripID)
		if err != nil {
			return err
		}
		i := slices.Index(steps, t.Status)
		if i < 0 || i+1 >= len(steps) || steps[i+1] != p.Status {
			return conflict("wrong_step", "A trip that is %s cannot become %q.", t.Status, p.Status)
		}
		var onCrew, busy bool
		if err := o.QueryRow(o.ctx, `SELECT EXISTS (SELECT 1 FROM shift_crew WHERE shift_id=$1 AND staff_id=$2 AND active),
			EXISTS (SELECT 1 FROM trips WHERE shift_id=$1 AND trip_id<>$3 AND status IN ('enroute','on_scene','transporting','arrived'))`,
			*t.ShiftID, actor, tripID).Scan(&onCrew, &busy); err != nil {
			return err
		}
		if !onCrew {
			if err := o.dispatcher(actor); err != nil {
				return &Problem{403, "not_on_this_trip", "Only the crew or a dispatcher can update this trip."}
			}
		}
		if p.Status == "enroute" {
			if busy {
				return conflict("unit_busy", "This unit has not cleared its last trip.")
			}
			if t.WillCall {
				return conflict("not_ready", "The patient has not called ready yet.")
			}
			st, err := o.load(o.now.Add(time.Hour))
			if err != nil {
				return err
			}
			if u := st.byID[*t.ShiftID]; u.cannot(t.job()) != "" {
				return conflict("unit_cannot", "%s cannot take this trip: %s.", u.VehicleName, u.cannot(t.job()))
			}
		}
		if err := reading(p.Odometer); err != nil {
			return err
		}
		set := "status=$2, " + p.Status + "_at=$3"
		args := []any{tripID, p.Status, o.now}
		if p.Odometer != nil {
			switch p.Status {
			case "transporting":
				set += ", odometer_start_tenths=$4"
			case "arrived":
				set += ", odometer_end_tenths=$4"
			default:
				return bad("bad_odometer", "The odometer is read when the patient is loaded and when they arrive.")
			}
			args = append(args, *p.Odometer)
		}
		if err := o.exec(`UPDATE trips SET `+set+` WHERE trip_id=$1`, args...); err != nil {
			return err
		}
		return o.log(actor, p.Status, tripID, "")
	})
}

// Ready turns a will-call into a live pickup.
func (s *Service) Ready(ctx context.Context, agencyID, dispatcher, tripID string) error {
	return s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		t, err := o.trip(tripID)
		if err != nil {
			return err
		}
		if !t.WillCall || !t.open() {
			return conflict("not_will_call", "That trip is not waiting on a ready call.")
		}
		if err := o.exec(`UPDATE trips SET will_call=false, pickup_at=$2 WHERE trip_id=$1`, tripID, o.now); err != nil {
			return err
		}
		return o.log(dispatcher, "ready", tripID, "patient ready")
	})
}

// Cancel closes a trip that will not happen, and the return leg that depended on it.
// handedTo names the outside service that took the patient; only then can a trip waiting for relief be closed.
func (s *Service) Cancel(ctx context.Context, agencyID, dispatcher, tripID, reason, handedTo string) error {
	return s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		if reason = strings.TrimSpace(reason); reason == "" {
			return bad("reason_missing", "Say why the trip is cancelled.")
		}
		t, err := o.trip(tripID)
		if err != nil {
			return err
		}
		if !t.open() {
			return conflict("trip_closed", "That trip is already %s.", t.Status)
		}
		if t.Status == "transporting" || t.Status == "arrived" || (t.NeedsRelief && handedTo == "") {
			return conflict("patient_aboard", "The patient is already with a crew. Finish the trip, or say which service took over.")
		}
		if handedTo != "" {
			reason = "Handed to " + strings.TrimSpace(handedTo) + ": " + reason
		}
		if err := o.cancel(t, dispatcher, reason); err != nil {
			return err
		}
		if t.Leg == "out" && t.RoundID != nil {
			return o.cancelWhere(dispatcher, "first leg cancelled: "+reason, `AND t.round_id = $2 AND t.leg = 'return' AND t.status IN ('booked','assigned')`, *t.RoundID)
		}
		return nil
	})
}

// Edit changes a trip. Fields left out stay as they are.
type Edit struct {
	Priority      *string    `json:"priority"`
	Level         *string    `json:"level"`
	PickupAt      *time.Time `json:"pickup_at"`
	AppointmentAt *time.Time `json:"appointment_at"`
	DestinationID *string    `json:"destination_id"`
	PatientID     *string    `json:"patient_id"`
	Reason        *string    `json:"reason"`
	WhyAmbulance  *string    `json:"why_ambulance"`
	PayerID       *string    `json:"payer_id"`
	MemberID      *string    `json:"member_id"`
}

func (s *Service) EditTrip(ctx context.Context, agencyID, dispatcher, tripID string, e Edit) error {
	return s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		t, err := o.trip(tripID)
		if err != nil {
			return err
		}
		if t.Status == "cancelled" || t.ClaimID != nil {
			return conflict("trip_closed", "That trip is cancelled or already billed.")
		}
		aboard := t.Status == "on_scene" || t.Status == "transporting" || t.Status == "arrived" || t.NeedsRelief
		if t.Status == "completed" && (e.Priority != nil || e.Level != nil || e.PickupAt != nil || e.DestinationID != nil || e.AppointmentAt != nil) {
			return conflict("trip_closed", "Only paperwork can change after a trip is done.")
		}
		if e.PickupAt != nil {
			if aboard || t.Status == "enroute" {
				return conflict("already_moving", "A crew is already on this trip.")
			}
			if e.PickupAt.Before(o.now.Add(-2*time.Hour)) || e.PickupAt.After(o.now.AddDate(1, 0, 0)) {
				return bad("bad_pickup", "Pickup time is in the past or more than a year away.")
			}
			// A standing trip keeps its own date; another day is a skip plus a new booking.
			if t.RepeatID != nil && o.date(*e.PickupAt) != t.ServiceDate {
				return bad("repeat_date", "A repeat trip cannot move to another day. Skip the day and book a new trip.")
			}
		}
		if e.DestinationID != nil && t.Status == "arrived" {
			return conflict("already_there", "The patient has already arrived.")
		}
		if e.Level != nil && levelRank[*e.Level] == 0 {
			return bad("bad_level", "Level is WC, BLS, ALS or CCT.")
		}
		if e.Priority != nil && !slices.Contains([]string{"emergency", "urgent", "scheduled"}, *e.Priority) {
			return bad("bad_priority", "Priority is emergency, urgent or scheduled.")
		}
		up := e.Priority != nil && *e.Priority == "emergency" && t.Priority != "emergency"
		if up && !aboard && t.ShiftID != nil { // becomes an emergency: needs a fresh, confirmed choice
			if err := o.release(tripID, dispatcher, "raised to emergency"); err != nil {
				return err
			}
		}
		if up && aboard && t.ShiftID != nil { // same crew carries on; the dispatcher raising it is the confirmation
			if err := o.exec(`UPDATE trips SET assigned_by=$2, confirmed_by=$2, confirmed_at=$3 WHERE trip_id=$1`, tripID, dispatcher, o.now); err != nil {
				return err
			}
		}
		if err := o.exec(`UPDATE trips SET priority=COALESCE($2,priority), level=COALESCE($3,level), pickup_at=COALESCE($4,pickup_at),
			service_date=COALESCE($5::date,service_date), destination_id=COALESCE($6,destination_id), patient_id=COALESCE($7,patient_id), reason=COALESCE($8,reason),
			why_ambulance=COALESCE($9,why_ambulance), payer_id=COALESCE($10,payer_id), member_id=COALESCE($11,member_id),
			appointment_at=CASE WHEN $6::text IS NOT NULL AND $12::timestamptz IS NULL THEN NULL ELSE COALESCE($12,appointment_at) END WHERE trip_id=$1`,
			tripID, e.Priority, e.Level, e.PickupAt, func() *string {
				if e.PickupAt == nil {
					return nil
				}
				return null(o.date(*e.PickupAt))
			}(), e.DestinationID, e.PatientID, e.Reason, e.WhyAmbulance, e.PayerID, e.MemberID, e.AppointmentAt); err != nil {
			return err
		}
		if e.Level != nil || e.DestinationID != nil {
			n, err := o.trip(tripID)
			if err != nil {
				return err
			}
			miles, cents, err := o.estimate(n.OriginID, n.DestinationID, n.Level)
			if err != nil {
				return err
			}
			if err := o.exec(`UPDATE trips SET miles_estimated_tenths=$2, quote_cents=$3 WHERE trip_id=$1`, tripID, miles, cents); err != nil {
				return err
			}
		}
		if err := o.log(dispatcher, "edited", tripID, "%s", e.fields()); err != nil {
			return err
		}
		if e.DestinationID != nil && *e.DestinationID != t.DestinationID && t.Leg == "out" && t.RoundID != nil {
			// The patient will not be where the ride home was going to start.
			if err := o.cancelWhere(dispatcher, "first leg went to a different place; book the ride home from there",
				`AND t.round_id = $2 AND t.leg = 'return' AND t.status IN ('booked','assigned')`, *t.RoundID); err != nil {
				return err
			}
		}
		return o.linkPaperwork()
	})
}

func (e Edit) fields() string {
	var f []string
	for name, set := range map[string]bool{"priority": e.Priority != nil, "level": e.Level != nil, "pickup": e.PickupAt != nil, "appointment": e.AppointmentAt != nil,
		"destination": e.DestinationID != nil, "patient": e.PatientID != nil, "reason": e.Reason != nil, "why_ambulance": e.WhyAmbulance != nil,
		"payer": e.PayerID != nil, "member": e.MemberID != nil} {
		if set {
			f = append(f, name)
		}
	}
	slices.Sort(f)
	return strings.Join(f, ", ")
}

type VehicleStatus struct {
	Status   string     `json:"status"`
	Note     string     `json:"note"`
	BackAt   *time.Time `json:"back_at"`
	Odometer *int64     `json:"odometer_tenths"` // reading where it stopped, if a patient was aboard
	Lat      *float64   `json:"lat"`
	Lon      *float64   `json:"lon"`
}

// SetVehicle takes a vehicle out of service or puts it back, then rebuilds the plan at once.
func (s *Service) SetVehicle(ctx context.Context, agencyID, dispatcher, vehicleID string, v VehicleStatus) (*TickReport, error) {
	err := s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		if v.Status == "in_service" {
			v.BackAt, v.Note = nil, ""
		} else if v.Status != "out_of_service" {
			return bad("bad_status", "Status is in_service or out_of_service.")
		} else if strings.TrimSpace(v.Note) == "" {
			return bad("reason_missing", "Say what is wrong with the vehicle.")
		} else if err := reading(v.Odometer); err != nil {
			return err
		}
		tag, err := o.Exec(o.ctx, `UPDATE vehicles SET status=$3, status_note=$4, back_at=$5 WHERE agency_id=$1 AND vehicle_id=$2`, o.AgencyID, vehicleID, v.Status, v.Note, v.BackAt)
		if err != nil {
			return err
		} else if tag.RowsAffected() == 0 {
			return missing("Vehicle")
		}
		if err := o.log(dispatcher, "vehicle_"+v.Status, vehicleID, "%s", v.Note); err != nil {
			return err
		}
		if v.Status == "in_service" {
			return nil
		}
		return o.strand(dispatcher, "vehicle out of service", v, `AND h.vehicle_id = $2`, vehicleID)
	})
	if err != nil {
		return nil, err
	}
	return s.Tick(ctx, agencyID)
}

// strand handles trips under way on a unit that has just failed. A crew with no patient aboard is released.
// A patient already with the crew stays on the same trip and waits for a relief crew that a dispatcher confirms.
func (o *op) strand(actor, why string, v VehicleStatus, where string, arg any) error {
	list, err := o.trips(where+` AND t.status IN ('enroute','on_scene','transporting')`, arg)
	if err != nil {
		return err
	}
	for _, t := range list {
		if t.Status == "enroute" {
			if err := o.release(t.TripID, actor, why); err != nil {
				return err
			}
			continue
		}
		at := Point{t.OriginLat, t.OriginLon}
		if t.Status == "transporting" { // best guess when nobody gives a position: halfway
			at = Point{(t.OriginLat + t.DestLat) / 2, (t.OriginLon + t.DestLon) / 2}
		}
		if v.Lat != nil && v.Lon != nil {
			at = Point{*v.Lat, *v.Lon}
		}
		if err := o.exec(`UPDATE trips SET status='booked', shift_id=NULL, assigned_by=NULL, confirmed_by=NULL, confirmed_at=NULL, needs_relief=true, meet_lat=$2, meet_lon=$3,
			relief_miles_tenths = relief_miles_tenths + CASE WHEN status='transporting' AND $4::bigint >= odometer_start_tenths THEN ($4::bigint - odometer_start_tenths)::int ELSE 0 END,
			miles_unknown = miles_unknown OR (status='transporting' AND ($4::bigint >= odometer_start_tenths) IS NOT TRUE),
			odometer_start_tenths=NULL, enroute_at=NULL, on_scene_at=NULL, transporting_at=NULL WHERE trip_id=$1`, t.TripID, at.Lat, at.Lon, v.Odometer); err != nil {
			return err
		}
		if err := o.log(actor, "needs_relief", t.TripID, "%s while %s", why, t.Status); err != nil {
			return err
		}
	}
	return nil
}

type NewShift struct {
	VehicleID   string    `json:"vehicle_id"`
	Crew        []string  `json:"crew"`
	StartAt     time.Time `json:"start_at"`
	EndAt       time.Time `json:"end_at"`
	HeldFor     string    `json:"held_for"` // the event it stands by at. Only an emergency can take it away, and only a person decides that
	patternID   string
	serviceDate string
}

func (o *op) insertShift(n NewShift, actor string) (string, error) {
	if n.EndAt.Sub(n.StartAt) > 25*time.Hour {
		return "", bad("shift_too_long", "A shift is at most 24 hours.")
	}
	if n.serviceDate == "" {
		n.serviceDate = o.date(n.StartAt)
	}
	id := o.s.NewID("SHF")
	if err := o.exec(`INSERT INTO shifts (shift_id, agency_id, vehicle_id, pattern_id, service_date, start_at, end_at, held_for) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		id, o.AgencyID, n.VehicleID, null(n.patternID), n.serviceDate, n.StartAt, n.EndAt, strings.TrimSpace(n.HeldFor)); err != nil {
		return "", err
	}
	for _, c := range n.Crew {
		if err := o.exec(`INSERT INTO shift_crew (shift_id, agency_id, staff_id, start_at, end_at) VALUES ($1,$2,$3,$4,$5)`, id, o.AgencyID, c, n.StartAt, n.EndAt); err != nil {
			return "", err
		}
	}
	return id, o.log(actor, "shift_created", id, "%s", n.VehicleID)
}

func (s *Service) AddShift(ctx context.Context, agencyID, dispatcher string, n NewShift) (id string, err error) {
	err = s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		if len(n.Crew) == 0 {
			return bad("crew_missing", "A shift needs at least one person.")
		}
		id, err = o.insertShift(n, dispatcher)
		return err
	})
	return
}

type Pattern struct {
	PatternID  string   `json:"pattern_id" db:"pattern_id"`
	VehicleID  string   `json:"vehicle_id" db:"vehicle_id"`
	Crew       []string `json:"crew" db:"crew"`
	Weekdays   []int    `json:"weekdays" db:"weekdays"`
	StartLocal string   `json:"start_local" db:"start_local"`
	Hours      int      `json:"hours" db:"hours"`
	StartDate  string   `json:"start_date" db:"start_date"`
	EndDate    *string  `json:"end_date" db:"end_date"`
}

func (s *Service) AddPattern(ctx context.Context, agencyID, dispatcher string, p Pattern) (id string, err error) {
	err = s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		var known int
		if err := o.QueryRow(o.ctx, `SELECT count(*) FROM staff WHERE agency_id=$1 AND staff_id=ANY($2) AND role='crew'`, o.AgencyID, p.Crew).Scan(&known); err != nil {
			return err
		} else if known != len(p.Crew) || known == 0 {
			return bad("unknown_crew", "Someone on that crew is not a crew member of this agency.")
		}
		id = o.s.NewID("PTN")
		return o.exec(`INSERT INTO shift_patterns VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, id, o.AgencyID, p.VehicleID, p.Crew, p.Weekdays, p.StartLocal, p.Hours, p.StartDate, p.EndDate)
	})
	return
}

// EndPattern lets a weekly pattern make no shifts after a day. Shifts that are there already stay.
func (s *Service) EndPattern(ctx context.Context, agencyID, dispatcher, patternID, last string) error {
	return s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		if _, err := time.Parse(time.DateOnly, last); err != nil {
			return bad("bad_range", "Give the last day, YYYY-MM-DD.")
		}
		tag, err := o.Exec(o.ctx, `UPDATE shift_patterns SET end_date=$3::text::date WHERE agency_id=$1 AND pattern_id=$2`, o.AgencyID, patternID, last)
		if err != nil {
			return err
		} else if tag.RowsAffected() == 0 {
			return missing("Weekly pattern")
		}
		return o.log(dispatcher, "pattern_ended", patternID, "last day %s", last)
	})
}

// makeShifts creates dated shifts from the weekly patterns. A clash leaves that shift out and is reported.
func (o *op) makeShifts() (made int, clashes map[string]string, err error) {
	clashes = map[string]string{}
	type due struct {
		Pattern
		Date string `db:"day"`
	}
	list, err := collect[due](o, `SELECT p.pattern_id, p.vehicle_id, p.crew, p.weekdays, to_char(p.start_local,'HH24:MI') AS start_local, p.hours,
		p.start_date::text AS start_date, p.end_date::text AS end_date, d.day::date::text AS day
		FROM shift_patterns p CROSS JOIN generate_series($2::date - 1, $2::date + $3::int, interval '1 day') AS d(day)
		WHERE p.agency_id = $1 AND extract(dow FROM d.day)::int = ANY(p.weekdays) AND d.day >= p.start_date AND (p.end_date IS NULL OR d.day <= p.end_date)
		AND NOT EXISTS (SELECT 1 FROM shifts h WHERE h.pattern_id = p.pattern_id AND h.service_date = d.day)
		ORDER BY d.day, p.pattern_id`, o.AgencyID, o.date(o.now), o.BookAhead)
	if err != nil {
		return
	}
	for _, p := range list {
		start, err := o.wall(p.Date, p.StartLocal, 0)
		if err != nil {
			return made, clashes, err
		}
		end, err := o.wall(p.Date, p.StartLocal, p.Hours)
		if err != nil {
			return made, clashes, err
		}
		if !end.After(o.now) {
			continue
		}
		outer := o.Tx
		inner, err := outer.Begin(o.ctx)
		if err != nil {
			return made, clashes, err
		}
		o.Tx = inner
		_, err = o.insertShift(NewShift{p.VehicleID, p.Crew, start, end, "", p.PatternID, p.Date}, Autopilot)
		o.Tx = outer
		var clash *Problem
		if errors.As(friendly(err), &clash) {
			if err := inner.Rollback(o.ctx); err != nil {
				return made, clashes, err
			}
			clashes[p.PatternID] = "Shift on " + p.Date + " was not created. " + clash.Message
			continue
		} else if err != nil {
			return made, clashes, err
		}
		if err := inner.Commit(o.ctx); err != nil {
			return made, clashes, err
		}
		made++
	}
	return
}

// DropShift takes a whole crew out, for example when both call in sick, and rebuilds the plan at once.
func (s *Service) DropShift(ctx context.Context, agencyID, dispatcher, shiftID, reason string) (*TickReport, error) {
	err := s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		if strings.TrimSpace(reason) == "" {
			return bad("reason_missing", "Say why the shift is dropping out.")
		}
		tag, err := o.Exec(o.ctx, `UPDATE shifts SET status='dropped', drop_reason=$3 WHERE agency_id=$1 AND shift_id=$2 AND status='ready'`, o.AgencyID, shiftID, reason)
		if err != nil {
			return err
		} else if tag.RowsAffected() == 0 {
			return missing("Working shift")
		}
		if err := o.exec(`UPDATE shift_crew SET active=false WHERE shift_id=$1`, shiftID); err != nil {
			return err
		}
		if err := o.log(dispatcher, "shift_dropped", shiftID, "%s", reason); err != nil {
			return err
		}
		return o.strand(dispatcher, "crew dropped out", VehicleStatus{}, `AND t.shift_id = $2`, shiftID)
	})
	if err != nil {
		return nil, err
	}
	return s.Tick(ctx, agencyID)
}

// ChangeCrew takes one person off a shift and can put someone else on. The plan is rebuilt for what the crew can still do.
func (s *Service) ChangeCrew(ctx context.Context, agencyID, dispatcher, shiftID, out, in, reason string) (*TickReport, error) {
	err := s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		if out == "" && in == "" {
			return bad("nothing_to_do", "Name someone to take off or put on.")
		}
		var start, end time.Time
		err := o.QueryRow(o.ctx, `SELECT start_at, end_at FROM shifts WHERE agency_id=$1 AND shift_id=$2 AND status='ready'`, o.AgencyID, shiftID).Scan(&start, &end)
		if errors.Is(err, pgx.ErrNoRows) {
			return missing("Working shift")
		} else if err != nil {
			return err
		}
		if out != "" {
			var aboard bool
			if err := o.QueryRow(o.ctx, `SELECT EXISTS (SELECT 1 FROM trips WHERE shift_id=$1 AND status IN ('on_scene','transporting','arrived'))`, shiftID).Scan(&aboard); err != nil {
				return err
			} else if aboard {
				return conflict("patient_aboard", "This crew has a patient. Finish the trip first, or drop the shift to send a relief crew.")
			}
			tag, err := o.Exec(o.ctx, `UPDATE shift_crew SET active=false WHERE shift_id=$1 AND staff_id=$2 AND active`, shiftID, out)
			if err != nil {
				return err
			} else if tag.RowsAffected() == 0 {
				return missing("That person on this shift")
			}
		}
		if in != "" {
			if err := o.exec(`INSERT INTO shift_crew (shift_id, agency_id, staff_id, start_at, end_at) VALUES ($1,$2,$3,$4,$5)
				ON CONFLICT (shift_id, staff_id) DO UPDATE SET active=true`, shiftID, o.AgencyID, in, maxTime(start, o.now), end); err != nil {
				return err
			}
		}
		if err := o.log(dispatcher, "crew_changed", shiftID, "off %q, on %q: %s", out, in, reason); err != nil {
			return err
		}
		// If the crew left behind can no longer do the trip it is driving to, that trip is planned again.
		st, err := o.load(o.now.Add(time.Hour))
		if err != nil {
			return err
		}
		if u := st.byID[shiftID]; u != nil {
			for _, j := range u.Jobs {
				if j.Status == "enroute" && u.cannot(j) != "" {
					if err := o.release(j.TripID, dispatcher, "crew changed"); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Tick(ctx, agencyID)
}

// SwapVehicle moves a crew to another vehicle and keeps its trips where the new vehicle can do them.
func (s *Service) SwapVehicle(ctx context.Context, agencyID, dispatcher, shiftID, vehicleID string) (*TickReport, error) {
	err := s.run(ctx, agencyID, true, func(o *op) error {
		if err := o.dispatcher(dispatcher); err != nil {
			return err
		}
		var moving, out bool
		if err := o.QueryRow(o.ctx, `SELECT EXISTS (SELECT 1 FROM trips WHERE shift_id=$1 AND status IN ('enroute','on_scene','transporting','arrived')),
			EXISTS (SELECT 1 FROM vehicles WHERE vehicle_id=$2 AND status='out_of_service')`, shiftID, vehicleID).Scan(&moving, &out); err != nil {
			return err
		}
		if moving {
			return conflict("unit_busy", "This crew is on a trip.")
		} else if out {
			return conflict("vehicle_out", "That vehicle is out of service.")
		}
		tag, err := o.Exec(o.ctx, `UPDATE shifts SET vehicle_id=$3 WHERE agency_id=$1 AND shift_id=$2 AND status='ready'`, o.AgencyID, shiftID, vehicleID)
		if err != nil {
			return err
		} else if tag.RowsAffected() == 0 {
			return missing("Working shift")
		}
		return o.log(dispatcher, "vehicle_swapped", shiftID, "now in %s", vehicleID)
	})
	if err != nil {
		return nil, err
	}
	return s.Tick(ctx, agencyID)
}

// reading checks an odometer, in tenths of a mile. No ambulance has driven a million miles.
func reading(tenths *int64) error {
	if tenths != nil && (*tenths < 0 || *tenths > 9_999_999) {
		return bad("bad_odometer", "The odometer reading is in tenths of a mile, from 0 to 9999999.")
	}
	return nil
}
