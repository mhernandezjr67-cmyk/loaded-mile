package core

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// TickReport says what one autopilot pass did. A second pass straight after does nothing.
type TickReport struct {
	RepeatTrips int `json:"repeat_trips_created"`
	Shifts      int `json:"shifts_created"`
	Assigned    int `json:"assigned"`
	Moved       int `json:"moved"`
	Released    int `json:"released"`
	Unplaced    int `json:"unplaced"` // autopilot trips in the planning window with no unit
	AlertsOpen  int `json:"alerts_open"`
}

type Alert struct {
	AlertID   int64     `json:"alert_id" db:"alert_id"`
	Kind      string    `json:"kind" db:"kind"`
	SubjectID string    `json:"subject_id" db:"subject_id"`
	Severity  string    `json:"severity" db:"severity"`
	Message   string    `json:"message" db:"message"`
	OpenedAt  time.Time `json:"opened_at" db:"opened_at"`
}

// Tick is the autopilot: it creates ahead, links papers, repairs the plan, places trips and keeps the alerts true.
func (s *Service) Tick(ctx context.Context, agencyID string) (*TickReport, error) {
	var r *TickReport
	err := s.run(ctx, agencyID, true, func(o *op) error {
		r = &TickReport{}
		alerts := map[string]Alert{}
		raise := func(kind, subject, severity, format string, a ...any) {
			alerts[kind+"|"+subject] = Alert{Kind: kind, SubjectID: subject, Severity: severity, Message: fmt.Sprintf(format, a...)}
		}
		var err error
		var clashes map[string]string
		if r.Shifts, clashes, err = o.makeShifts(); err != nil {
			return err
		}
		for id, msg := range clashes {
			raise("crew_problem", id, "warning", "%s", msg)
		}
		if r.RepeatTrips, err = o.makeRepeatTrips(); err != nil {
			return err
		}
		if err := o.linkPaperwork(); err != nil {
			return err
		}
		st, err := o.load(o.until())
		if err != nil {
			return err
		}
		if err := o.repair(st, r); err != nil {
			return err
		}
		if o.Autopilot {
			if err := o.plan(st, r); err != nil {
				return err
			}
		}
		st.project(o.now)
		if err := o.watch(st, r, raise); err != nil {
			return err
		}
		if err := o.watchPaper(raise); err != nil {
			return err
		}
		r.AlertsOpen = len(alerts)
		return o.syncAlerts(alerts)
	})
	return r, err
}

// repair takes trips off units that can no longer do them. That includes trips a person placed and confirmed emergencies:
// those go back to the dispatcher, never to another unit by themselves.
func (o *op) repair(st *state, r *TickReport) error {
	for _, u := range st.units {
		for _, j := range u.Jobs {
			why := u.cannot(j)
			if why == "" && !o.now.Before(u.End) {
				why = "shift ended before the crew set off"
			}
			if j.underway() || why == "" {
				continue
			}
			if err := o.release(j.TripID, Autopilot, u.VehicleName+": "+why); err != nil {
				return err
			}
			r.Released++
			u.remove(j.TripID)
			t := st.byTrip[j.TripID]
			t.ShiftID, t.VehicleName, t.AssignedBy, t.ConfirmedBy, t.ConfirmedAt, t.Status = nil, nil, nil, nil, nil, "booked"
			t.ProjectedAt, t.LateMinutes = nil, 0
		}
	}
	return nil
}

func (o *op) plan(st *state, r *TickReport) error {
	var open []*Job
	for _, t := range st.trips {
		if t.ShiftID == nil {
			open = append(open, t.job())
		}
	}
	changes := Plan(st.units, open, o.now)
	ids := make([]string, 0, len(changes))
	for id := range changes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		t, to := st.byTrip[id], changes[id]
		if t.job().NeedsPerson() { // cannot happen; the database refuses it as well
			return fmt.Errorf("planner tried to place %s, which needs a dispatcher", id)
		}
		if to == "" {
			if err := o.release(id, Autopilot, "no longer fits this unit's day"); err != nil {
				return err
			}
			r.Released++
			t.ShiftID, t.VehicleName, t.AssignedBy, t.Status = nil, nil, nil, "booked"
			t.ProjectedAt, t.LateMinutes = nil, 0
			continue
		}
		if err := o.exec(`UPDATE trips SET shift_id=$2, status='assigned', assigned_by=$3 WHERE trip_id=$1`, id, to, Autopilot); err != nil {
			return err
		}
		if err := o.log(Autopilot, "assigned", id, "%s (%s)", to, st.byID[to].VehicleName); err != nil {
			return err
		}
		if t.ShiftID == nil {
			r.Assigned++
		} else {
			r.Moved++
		}
		by, name := Autopilot, st.byID[to].VehicleName
		t.ShiftID, t.VehicleName, t.AssignedBy, t.Status = &to, &name, &by, "assigned"
	}
	return nil
}

func label(t *Trip) string {
	who := "Unknown patient"
	if t.PatientName != nil {
		who = *t.PatientName
	}
	return fmt.Sprintf("%s, %s to %s", who, t.OriginName, t.DestName)
}

// watch raises alerts about trips and crews.
func (o *op) watch(st *state, r *TickReport, raise func(kind, subject, severity, format string, a ...any)) error {
	for _, t := range st.trips {
		j := t.job()
		if t.ShiftID == nil {
			if j.NeedsPerson() {
				best := advice(st.suggest(t, o.now))
				if t.NeedsRelief {
					raise("relief_needed", t.TripID, "critical", "Patient needs a relief crew, waiting for you to confirm one: %s. %s", label(t), best)
				} else {
					raise("confirm_emergency", t.TripID, "critical", "Emergency waiting for you to confirm a unit: %s. %s", label(t), best)
				}
				continue
			}
			r.Unplaced++
			severity := "warning"
			if t.PickupAt.Sub(o.now) < 2*time.Hour {
				severity = "critical"
			}
			raise("no_crew", t.TripID, severity, "No unit can take this trip on time: %s on %s.", label(t), t.PickupAt.Format("Mon Jan 2 at 15:04"))
			continue
		}
		if j.NeedsPerson() && t.Status == "assigned" && t.ConfirmedAt != nil && o.now.Sub(*t.ConfirmedAt) >= 5*time.Minute {
			raise("not_moving", t.TripID, "critical", "%s was confirmed at %s but is not driving yet: %s. Call the crew or send another.", *t.VehicleName, t.ConfirmedAt.Format("15:04"), label(t))
		}
		// A will-call time is only a guess, so it cannot be late until the patient calls ready.
		if t.LateMinutes >= o.LateWarn && !t.WillCall && (t.Status == "assigned" || t.Status == "enroute") {
			if ahead := t.PickupAt.Sub(o.now); ahead > 2*time.Hour {
				raise("late", t.TripID, "warning", "The best plan so far is about %d minutes late on %s: %s, due %s. A different time or another crew would fix it.", roundUp(t.LateMinutes, 5), t.PickupAt.Format("Mon Jan 2"), label(t), t.PickupAt.Format("15:04"))
				continue
			}
			severity := "warning"
			if t.LateMinutes >= 30 {
				severity = "critical"
			}
			raise("late", t.TripID, severity, "%s is running about %d minutes late: %s, due %s.", *t.VehicleName, roundUp(t.LateMinutes, 5), label(t), t.PickupAt.Format("15:04"))
		}
	}
	for _, u := range st.units {
		if u.End.Before(o.now) || !u.Start.Before(o.until()) {
			continue
		}
		switch {
		case u.Status == "dropped":
			continue
		case !u.usable():
			note := ""
			spare, err := o.spareVehicle(u)
			if err != nil {
				return err
			}
			if spare != "" {
				note = " Spare available: " + spare + "."
			}
			raise("crew_problem", u.ShiftID, "critical", "%s is out of service (%s), so its %s crew has no vehicle.%s", u.VehicleName, u.Note, u.Start.Format("Mon 15:04"), note)
		case u.Level != u.Vehicle && levelRank[u.Level] < levelRank[u.Vehicle]:
			can := "nothing"
			if u.Level != "" {
				can = u.Level + " trips"
			}
			note := ""
			spare, err := o.sparePeople(u)
			if err != nil {
				return err
			}
			if spare != "" {
				note = " Free then: " + spare + "."
			}
			raise("crew_problem", u.ShiftID, "warning", "%s on %s is a %s vehicle but its crew can only do %s.%s", u.VehicleName, u.Start.Format("Mon 15:04"), u.Vehicle, can, note)
		}
	}
	return nil
}

func roundUp(n, to int) int { return int(math.Ceil(float64(n)/float64(to))) * to }

func (o *op) spareVehicle(u *Unit) (string, error) {
	names := ""
	err := o.QueryRow(o.ctx, `SELECT COALESCE(string_agg(name, ', ' ORDER BY name), '') FROM vehicles v WHERE agency_id=$1 AND status='in_service' AND level=$2
		AND NOT EXISTS (SELECT 1 FROM shifts h WHERE h.vehicle_id=v.vehicle_id AND h.status='ready' AND tstzrange(h.start_at,h.end_at) && tstzrange($3,$4))`,
		o.AgencyID, u.Vehicle, u.Start, u.End).Scan(&names)
	return names, err
}

func (o *op) sparePeople(u *Unit) (string, error) {
	certs := map[string][]string{"CCT": {"CCP"}, "ALS": {"PARAMEDIC", "CCP"}, "BLS": {"EMT", "PARAMEDIC", "CCP"}, "WC": {"DRIVER", "EMT"}}[u.Vehicle]
	names := ""
	err := o.QueryRow(o.ctx, `SELECT COALESCE(string_agg(name, ', ' ORDER BY name), '') FROM (SELECT name FROM staff s WHERE agency_id=$1 AND role='crew' AND active
		AND cert = ANY($2) AND (cert_expires IS NULL OR cert_expires >= $5::date)
		AND NOT EXISTS (SELECT 1 FROM shift_crew c WHERE c.staff_id=s.staff_id AND c.active AND tstzrange(c.start_at,c.end_at) && tstzrange($3::timestamptz - interval '8 hours',$4::timestamptz + interval '8 hours'))
		ORDER BY name LIMIT 3) q`, o.AgencyID, certs, u.Start, u.End, u.Date).Scan(&names)
	return names, err
}

// watchPaper raises one paperwork task per standing ride, or per single trip, for the first date that has a gap.
func (o *op) watchPaper(raise func(kind, subject, severity, format string, a ...any)) error {
	list, err := o.trips(`AND t.claim_id IS NULL AND t.status <> 'cancelled' AND t.service_date BETWEEN $2::date - 7 AND $2::date + $3::int ORDER BY t.pickup_at, t.trip_id`,
		o.date(o.now), o.BookAhead)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, t := range list {
		if len(t.BillingGaps) == 0 {
			continue
		}
		subject := t.TripID
		if t.RepeatID != nil {
			subject = *t.RepeatID
		}
		if seen[subject] {
			continue
		}
		seen[subject] = true
		var msgs []string
		for _, g := range t.BillingGaps {
			msgs = append(msgs, g.Message)
		}
		severity := "task"
		if t.RepeatID != nil && t.ServiceDate <= o.date(o.now.AddDate(0, 0, 3)) && (t.PcsID == nil && t.NeedsPCS() || t.AuthID == nil && t.NeedsAuth()) {
			severity = "warning"
		}
		raise("paperwork", subject, severity, "%s on %s: %s.", label(t), t.ServiceDate, strings.Join(msgs, "; "))
	}
	return nil
}

func (o *op) syncAlerts(want map[string]Alert) error {
	have, err := collect[Alert](o, `SELECT alert_id, kind, subject_id, severity, message, opened_at FROM alerts WHERE agency_id=$1 AND closed_at IS NULL`, o.AgencyID)
	if err != nil {
		return err
	}
	for _, h := range have {
		w, ok := want[h.Kind+"|"+h.SubjectID]
		switch {
		case !ok:
			err = o.exec(`UPDATE alerts SET closed_at=$2 WHERE alert_id=$1`, h.AlertID, o.now)
		case w.Message != h.Message || w.Severity != h.Severity:
			err = o.exec(`UPDATE alerts SET message=$2, severity=$3 WHERE alert_id=$1`, h.AlertID, w.Message, w.Severity)
		}
		if err != nil {
			return err
		}
		delete(want, h.Kind+"|"+h.SubjectID)
	}
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		w := want[k]
		if err := o.exec(`INSERT INTO alerts (agency_id, kind, subject_id, severity, message, opened_at) VALUES ($1,$2,$3,$4,$5,$6)`,
			o.AgencyID, w.Kind, w.SubjectID, w.Severity, w.Message, o.now); err != nil {
			return err
		}
	}
	return nil
}
