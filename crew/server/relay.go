package server

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Step struct {
	TripID   string     `json:"trip_id"`
	ShiftID  string     `json:"shift_id"`
	Step     string     `json:"step"`
	Idx      int        `json:"-"`
	At       time.Time  `json:"at"`
	StaffID  string     `json:"staff_id"`
	Odometer *int64     `json:"odometer_tenths"`
	State    string     `json:"state"` // taken, held, sent, refused
	Detail   string     `json:"detail"`
	TakenAt  time.Time  `json:"-"`
	SentAt   *time.Time `json:"sent_at"`
}

func (s *Server) steps(ctx context.Context, where string, args ...any) ([]Step, error) {
	rows, err := s.DB.Query(ctx, `SELECT trip_id, shift_id, step, idx, at, staff_id, odometer_tenths, state, detail, taken_at, sent_at FROM crew.steps WHERE `+where+` ORDER BY trip_id, shift_id, idx`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (x Step, err error) {
		err = r.Scan(&x.TripID, &x.ShiftID, &x.Step, &x.Idx, &x.At, &x.StaffID, &x.Odometer, &x.State, &x.Detail, &x.TakenAt, &x.SentAt)
		return
	})
}

var order = []string{"booked", "assigned", "enroute", "on_scene", "transporting", "arrived", "completed"}

// relay passes trip steps on to dispatch, each trip in order, one at a time. It
// asks dispatch where the trip is before each one, so a step whose answer got
// lost is recognized and not sent twice.
func (s *Server) relay(ctx context.Context, agency string) error {
	open, err := s.steps(ctx, `agency_id=$1 AND state IN ('taken','held')`, agency)
	if err != nil || len(open) == 0 {
		return err
	}
	// Oldest trip first: a unit cannot start one trip before dispatch knows it cleared the last.
	first := map[string]time.Time{}
	for _, x := range open {
		if t, ok := first[x.TripID+x.ShiftID]; !ok || x.At.Before(t) {
			first[x.TripID+x.ShiftID] = x.At
		}
	}
	slices.SortStableFunc(open, func(a, b Step) int {
		if a.TripID+a.ShiftID == b.TripID+b.ShiftID {
			return a.Idx - b.Idx
		}
		if c := first[a.TripID+a.ShiftID].Compare(first[b.TripID+b.ShiftID]); c != 0 {
			return c
		}
		return strings.Compare(a.TripID+a.ShiftID, b.TripID+b.ShiftID)
	})
	trips := map[string]*Trip{}
	for i := range open {
		x := &open[i]
		t := trips[x.TripID]
		if t == nil {
			if t, err = s.Dispatch.Trip(ctx, agency, x.TripID); refused(err) != nil {
				if err := s.settle(ctx, agency, x, "refused", "dispatch has no such trip"); err != nil {
					return err
				}
				continue
			} else if err != nil {
				return err // dispatch is away; everything stays in line
			}
			trips[x.TripID] = t
		}
		where := slices.Index(order, t.Status)
		mine := t.ShiftID != nil && *t.ShiftID == x.ShiftID
		want := x.Idx + 2 // place of this step in order
		state, detail := "", ""
		switch {
		case !mine && t.Status == "cancelled":
			state, detail = "refused", "the trip was cancelled"
		case t.Status == "cancelled":
			state, detail = "refused", "the trip was cancelled"
		case !mine:
			state, detail = "refused", "the trip was taken off this unit"
		case where >= want:
			state, detail = "sent", "dispatch already had it"
		case where < want-1:
			state, detail = "held", "waiting for: "+StepNames[steps[max(0, where-1)]]
		default:
			err := s.Dispatch.call(ctx, "POST", at(agency, "/trips/"+x.TripID+"/status"), x.StaffID, map[string]any{"status": x.Step, "odometer_tenths": x.Odometer}, nil)
			r := refused(err)
			switch {
			case err == nil:
				state = "sent"
				t.Status = x.Step
			case r == nil:
				return err
			case r.Code == "unit_busy" || r.Code == "not_ready" || r.Code == "wrong_step":
				state, detail = "held", strings.TrimSuffix(r.Message, ".")
			default:
				state, detail = "refused", strings.TrimSuffix(r.Message, ".")
			}
		}
		if err := s.settle(ctx, agency, x, state, detail); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) settle(ctx context.Context, agency string, x *Step, state, detail string) error {
	if state == x.State && detail == x.Detail && !(state == "held" && s.Now().Sub(x.TakenAt) > 10*time.Minute) {
		return nil
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var sent *time.Time
		if state == "sent" {
			now := s.Now()
			sent = &now
		}
		if _, err := tx.Exec(ctx, `UPDATE crew.steps SET state=$5, detail=$6, sent_at=$7 WHERE agency_id=$1 AND trip_id=$2 AND shift_id=$3 AND step=$4`, agency, x.TripID, x.ShiftID, x.Step, state, detail, sent); err != nil {
			return err
		}
		v := s.look(agency)
		if state == "refused" || state == "held" && s.Now().Sub(x.TakenAt) > 10*time.Minute {
			return s.item(ctx, tx, Item{AgencyID: agency, Kind: "step", Key: x.TripID + "|" + x.ShiftID + "|" + x.Step, Urgent: x.Step != "enroute", StaffID: x.StaffID, ShiftID: x.ShiftID, TripID: x.TripID,
				Message: fmt.Sprintf("%s on %s pressed %q at %s and dispatch does not have it: %s.", s.name(agency, x.StaffID), v.vehicle(x.ShiftID), StepNames[x.Step], x.At.In(v.loc).Format("15:04"), detail)})
		}
		if state == "sent" { // a held step that went through needs nobody any more
			if _, err := tx.Exec(ctx, `UPDATE crew.items SET closed_at=$3, closed_by='', decision='went through' WHERE agency_id=$1 AND kind='step' AND key=$2 AND closed_at IS NULL`, agency, x.TripID+"|"+x.ShiftID+"|"+x.Step, s.Now()); err != nil {
				return err
			}
			return s.learn(ctx, tx, agency, x)
		}
		return nil
	})
}

// ---- arrival times ----

// guess is dispatch's own estimate of a drive: straight line times 1.3 at 32
// miles an hour, plus two minutes.
func guess(aLat, aLon, bLat, bLon float64) (minutes float64) {
	return Miles(aLat, aLon, bLat, bLon)*1.3/32*60 + 2
}

// Miles is the straight-line distance between two points.
func Miles(aLat, aLon, bLat, bLon float64) float64 {
	const r = math.Pi / 180
	x, y := math.Sin((bLat-aLat)*r/2), math.Sin((bLon-aLon)*r/2)
	return 2 * 3958.8 * math.Asin(math.Sqrt(x*x+math.Cos(aLat*r)*math.Cos(bLat*r)*y*y))
}

// learn compares how long a loaded drive took with the guess, from the crew's
// own times. The usual ratio makes the next arrival time better.
func (s *Server) learn(ctx context.Context, tx pgx.Tx, agency string, x *Step) error {
	if x.Step != "arrived" {
		return nil
	}
	v := s.look(agency)
	t := v.trip(x.TripID)
	if t == nil {
		return nil
	}
	a, b, ok1 := v.place(t.OriginID)
	c, d, ok2 := v.place(t.DestID)
	var left time.Time
	if !ok1 || !ok2 || tx.QueryRow(ctx, `SELECT at FROM crew.steps WHERE agency_id=$1 AND trip_id=$2 AND shift_id=$3 AND step='transporting'`, agency, x.TripID, x.ShiftID).Scan(&left) != nil {
		return nil
	}
	plan, took := guess(a, b, c, d), x.At.Sub(left).Minutes()
	if plan < 3 || took < 1 || took > plan*5 {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO crew.legs VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, agency, x.TripID, x.ShiftID, x.Step, x.At, took/plan)
	return err
}

func (s *Server) ratio(ctx context.Context, agency string) float64 {
	var r *float64
	var n int
	err := s.DB.QueryRow(ctx, `SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY ratio), count(*) FROM (SELECT ratio FROM crew.legs WHERE agency_id=$1 ORDER BY at DESC LIMIT 60) q`, agency).Scan(&r, &n)
	if err != nil || r == nil || n < 5 {
		return 1
	}
	return min(3, max(0.4, *r))
}

type Live struct {
	ShiftID  string     `json:"shift_id"`
	Vehicle  string     `json:"vehicle_name"`
	At       time.Time  `json:"at"`
	Lat      float64    `json:"lat"`
	Lon      float64    `json:"lon"`
	Speed    *float64   `json:"speed_mph"`
	TripID   string     `json:"trip_id,omitempty"`
	Heading  string     `json:"heading_to,omitempty"` // pickup, dropoff
	ArriveAt *time.Time `json:"arrive_at"`
	Late     int        `json:"late_minutes"`
}

// live works out where each unit on duty is, and when it will reach its next
// stop from where it really is.
func (s *Server) live(ctx context.Context, agency string) (map[string]*Live, error) {
	v, now := s.look(agency), s.Now()
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT ON (p.shift_id) p.shift_id, p.at, p.lat, p.lon, p.speed_mph FROM crew.positions p JOIN crew.clock c USING (shift_id, staff_id)
		WHERE p.agency_id=$1 AND c.out_at IS NULL AND p.at > $2 ORDER BY p.shift_id, p.at DESC`, agency, now.Add(-15*time.Minute))
	if err != nil {
		return nil, err
	}
	out := map[string]*Live{}
	x := Live{}
	if _, err = pgx.ForEachRow(rows, []any{&x.ShiftID, &x.At, &x.Lat, &x.Lon, &x.Speed}, func() error {
		c := x
		c.Vehicle = v.vehicle(c.ShiftID)
		out[c.ShiftID] = &c
		return nil
	}); err != nil || len(out) == 0 {
		return out, err
	}
	taken, err := s.steps(ctx, `agency_id=$1 AND state<>'refused' AND taken_at>$2`, agency, now.Add(-24*time.Hour))
	if err != nil {
		return nil, err
	}
	far := map[string]int{}
	for _, t := range taken {
		far[t.TripID+"|"+t.ShiftID] = max(far[t.TripID+"|"+t.ShiftID], t.Idx+2)
	}
	ratio := s.ratio(ctx, agency)
	for id, l := range out {
		u := v.unit(id)
		if u == nil {
			continue
		}
		for _, tid := range u.TripIDs {
			t := v.trip(tid)
			if t == nil {
				continue
			}
			where := max(slices.Index(order, t.Status), far[tid+"|"+id])
			target, due := t.OriginID, t.PickupAt
			l.Heading = "pickup"
			if where >= 3 {
				target, l.Heading = t.DestID, "dropoff"
				if t.Appointment != nil {
					due = *t.Appointment
				}
			}
			if where != 2 && where != 4 { // only while driving to a stop
				l.Heading = ""
				if where > 1 && where < 6 {
					l.TripID = tid
					break
				}
				continue
			}
			l.TripID = tid
			if lat, lon, ok := v.place(target); ok {
				eta := l.At.Add(time.Duration(guess(l.Lat, l.Lon, lat, lon) * ratio * float64(time.Minute)))
				if eta.Before(now) {
					eta = now
				}
				eta = eta.Truncate(time.Minute)
				l.ArriveAt = &eta
				if where == 2 || t.Appointment != nil {
					l.Late = max(0, int(eta.Sub(due).Minutes()))
				}
			}
			break
		}
	}
	return out, nil
}

// ---- nobody answers ----

// AnswerWithin is how long an alarm may go unanswered before more people are told.
const AnswerWithin = time.Minute

// watch looks for alarms nobody answered, new emergency trips, and people who
// forgot to clock out. It also throws old positions away.
func (s *Server) watch(ctx context.Context, agency string) error {
	v, now := s.look(agency), s.Now()
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('crew:'||$1, 0))`, agency); err != nil {
			return err
		}
		// A crew member's own emergency: tell every dispatcher at once, and again each minute until someone answers.
		type alarm struct {
			id, staff string
			at        time.Time
			told      int
		}
		rows, err := tx.Query(ctx, `SELECT emergency_id::text, staff_id, received_at, told FROM crew.emergencies WHERE agency_id=$1 AND acked_at IS NULL AND ended_at IS NULL`, agency)
		if err != nil {
			return err
		}
		alarms, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (a alarm, err error) { return a, r.Scan(&a.id, &a.staff, &a.at, &a.told) })
		if err != nil {
			return err
		}
		for _, a := range alarms {
			due := 1 + int(now.Sub(a.at)/AnswerWithin)
			if a.told >= due {
				continue
			}
			for _, p := range v.Setup.Staff {
				if p.Kind == "dispatcher" {
					if err := s.text(ctx, tx, agency, p.ID, "CREW EMERGENCY. Open the crew desk now."); err != nil {
						return err
					}
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE crew.emergencies SET told=$2 WHERE emergency_id::text=$1`, a.id, due); err != nil {
				return err
			}
		}
		// An emergency trip given to a crew must be answered by someone on it.
		if v.OK {
			for _, d := range v.dates()[:min(1, len(v.Days))] {
				for _, t := range v.Days[d].Trips {
					if t.Priority != "emergency" || t.Status != "assigned" || t.ShiftID == nil {
						continue
					}
					n, err := tx.Exec(ctx, `INSERT INTO crew.calls (agency_id, trip_id, shift_id, first_at) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, agency, t.TripID, *t.ShiftID, now)
					if err != nil {
						return err
					}
					u := v.unit(*t.ShiftID)
					if u == nil {
						continue
					}
					if n.RowsAffected() > 0 {
						for _, m := range u.Crew {
							if err := s.text(ctx, tx, agency, m.StaffID, "NEW EMERGENCY TRIP. Open the crew app now."); err != nil {
								return err
							}
						}
					}
					n, err = tx.Exec(ctx, `UPDATE crew.calls SET told_at=$3 WHERE trip_id=$1 AND shift_id=$2 AND acked_at IS NULL AND told_at IS NULL AND first_at <= $4
						AND NOT EXISTS (SELECT 1 FROM crew.steps s WHERE s.trip_id=$1 AND s.shift_id=$2)`, t.TripID, *t.ShiftID, now, now.Add(-AnswerWithin))
					if err != nil {
						return err
					}
					if n.RowsAffected() > 0 {
						if err := s.item(ctx, tx, Item{AgencyID: agency, Kind: "unanswered", Key: t.TripID + "|" + *t.ShiftID, Urgent: true, ShiftID: *t.ShiftID, TripID: t.TripID, VehicleID: u.VehicleID,
							Message: u.VehicleName + " has not answered its emergency trip. Call the crew by radio or phone, or send another unit."}); err != nil {
							return err
						}
					}
				}
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE crew.items i SET closed_at=$2, closed_by='', decision='answered' FROM crew.calls c WHERE i.agency_id=$1 AND i.kind='unanswered' AND i.closed_at IS NULL AND i.key=c.trip_id||'|'||c.shift_id AND c.acked_at IS NOT NULL`, agency, now); err != nil {
			return err
		}
		// Still clocked in long after the shift ended, with no trip going on.
		rows, err = tx.Query(ctx, `SELECT shift_id, staff_id FROM crew.clock WHERE agency_id=$1 AND out_at IS NULL`, agency)
		if err != nil {
			return err
		}
		var shift, staff string
		var late []Item
		if _, err := pgx.ForEachRow(rows, []any{&shift, &staff}, func() error {
			if u := v.unit(shift); u != nil && now.Sub(u.EndAt) > 2*time.Hour && !slices.ContainsFunc(u.TripIDs, func(id string) bool {
				t := v.trip(id)
				return t != nil && slices.Index(order, t.Status) > 1 && t.Status != "completed"
			}) {
				late = append(late, Item{AgencyID: agency, Kind: "clock", Key: shift + "|" + staff, StaffID: staff, ShiftID: shift, Message: fmt.Sprintf("%s is still clocked in. The %s shift ended at %s.", s.name(agency, staff), u.VehicleName, u.EndAt.In(v.loc).Format("15:04"))})
			}
			return nil
		}); err != nil {
			return err
		}
		for _, i := range late {
			if err := s.item(ctx, tx, i); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `DELETE FROM crew.positions WHERE agency_id=$1 AND at<$2`, agency, now.Add(-7*24*time.Hour))
		return err
	})
}
