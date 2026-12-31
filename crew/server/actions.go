package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Action is one thing a person did on their phone. The phone keeps it until
// this server says it has it, and may send it any number of times.
type Action struct {
	ActionID string          `json:"action_id"`
	N        int64           `json:"n"`
	Kind     string          `json:"kind"`
	At       time.Time       `json:"at"`       // when it happened, by the phone's best idea of the real time
	PhoneAt  time.Time       `json:"phone_at"` // what the phone's own clock said
	Body     json.RawMessage `json:"body"`
}

type Result struct {
	ActionID string `json:"action_id"`
	State    string `json:"state"` // taken, already, refused
	Detail   string `json:"detail,omitempty"`
}

type Position struct {
	At    time.Time `json:"at"`
	Lat   float64   `json:"lat"`
	Lon   float64   `json:"lon"`
	Speed *float64  `json:"speed_mph"`
}

var steps = []string{"enroute", "on_scene", "transporting", "arrived", "completed"}

// StepNames are the words crews and dispatchers read.
var StepNames = map[string]string{"enroute": "Driving", "on_scene": "Arrived", "transporting": "Patient loaded", "arrived": "At drop-off", "completed": "Clear"}

type (
	stepBody struct {
		TripID       string `json:"trip_id"`
		ShiftID      string `json:"shift_id"`
		Step         string `json:"step"`
		Odometer     *int64 `json:"odometer_tenths"`
		OdometerNote string `json:"odometer_note"` // unreadable, moving, checked
	}
	shiftBody struct {
		ShiftID string `json:"shift_id"`
		TripID  string `json:"trip_id"`
	}
	checkBody struct {
		ShiftID   string `json:"shift_id"`
		VehicleID string `json:"vehicle_id"`
		Odometer  *int64 `json:"odometer_tenths"`
		Items     []struct {
			Key   string `json:"key"`
			State string `json:"state"` // ok, problem, not_fitted
			Note  string `json:"note"`
		} `json:"items"`
		PhotoIDs []string `json:"photo_ids"`
	}
	breakdownBody struct {
		ShiftID  string   `json:"shift_id"`
		TripID   string   `json:"trip_id"`
		What     string   `json:"what"`
		CanDrive bool     `json:"can_drive"`
		Aboard   bool     `json:"patient_aboard"`
		Odometer *int64   `json:"odometer_tenths"`
		Lat      *float64 `json:"lat"`
		Lon      *float64 `json:"lon"`
		PhotoIDs []string `json:"photo_ids"`
	}
	emergencyBody struct {
		ShiftID string   `json:"shift_id"`
		TripID  string   `json:"trip_id"`
		Lat     *float64 `json:"lat"`
		Lon     *float64 `json:"lon"`
	}
)

// CheckItems is the daily vehicle check. Must marks what makes it unsafe to drive.
var CheckItems = []struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Must  bool   `json:"must"`
}{
	{"tires", "Tires and wheels", true}, {"brakes", "Brakes and parking brake", true}, {"lights", "Headlights, brake lights, signals", true},
	{"warning", "Emergency lights and siren", false}, {"fluids", "Fluid leaks, oil, coolant", false}, {"glass", "Windshield, mirrors, wipers", true},
	{"belts", "Seat belts", true}, {"body", "New damage outside", false}, {"heat", "Heat and air conditioning", false},
	{"stretcher", "Stretcher locks and straps", true}, {"oxygen", "Oxygen level and leaks", false}, {"suction", "Suction", false},
	{"monitor", "Monitor or AED, charged", false}, {"supplies", "Supplies stocked", false}, {"clean", "Patient area clean", false},
}

var uuidish = func(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		if dash := i == 8 || i == 13 || i == 18 || i == 23; dash != (c == '-') || !dash && !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

type no string // why an action cannot be used; it is kept all the same

func (n no) Error() string { return string(n) }

func read[T any](raw json.RawMessage) (T, error) {
	var v T
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		return v, no("this server does not understand the entry: " + err.Error())
	}
	return v, nil
}

// Take saves actions in the order given. Each is stored before anything is
// said to the phone, even one that cannot be used.
func (s *Server) Take(ctx context.Context, p *Person, phone string, list []Action) ([]Result, error) {
	out := []Result{}
	v := s.look(p.AgencyID)
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('crew:'||$1, 0))`, p.AgencyID); err != nil {
			return err
		}
		out = out[:0]
		for i := range list {
			a := &list[i]
			if !uuidish(a.ActionID) || a.Kind == "" || len(a.Kind) > 40 || len(a.Body) == 0 || !json.Valid(a.Body) || a.At.IsZero() {
				out = append(out, Result{a.ActionID, "refused", "the entry is not complete"})
				continue
			}
			var who, state, detail string
			var same bool
			err := tx.QueryRow(ctx, `SELECT staff_id, state, detail, kind=$2 AND (body=$3::jsonb OR kind='report') FROM crew.actions WHERE action_id=$1`, a.ActionID, a.Kind, string(a.Body)).Scan(&who, &state, &detail, &same)
			if err == nil {
				if who != p.StaffID || !same {
					out = append(out, Result{a.ActionID, "refused", "a different entry already has this action_id"})
				} else if state == "refused" {
					out = append(out, Result{a.ActionID, "refused", detail})
				} else {
					out = append(out, Result{a.ActionID, "already", detail})
				}
				continue
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			stored := string(a.Body)
			if a.Kind == "report" { // its words are for another part, and not for the list of entries
				stored = "{}"
			}
			now := s.Now()
			if a.At.After(now.Add(time.Minute)) { // a phone cannot report the future; its clock is wrong
				a.At = now
			}
			a.At = a.At.Truncate(time.Second)
			state, detail = "taken", ""
			// A savepoint, so an entry that breaks a rule leaves nothing half done and is still kept.
			err = pgx.BeginFunc(ctx, tx, func(in pgx.Tx) (err error) {
				detail, err = s.apply(ctx, in, &v, p, a)
				return err
			})
			var why no
			var pg *pgconn.PgError
			switch {
			case errors.As(err, &why):
				state, detail = "refused", string(why)
			case errors.As(err, &pg) && (strings.HasPrefix(pg.Code, "22") || strings.HasPrefix(pg.Code, "23")):
				state, detail = "refused", "a value in the entry cannot be stored"
			case err != nil:
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO crew.actions (agency_id, action_id, staff_id, phone_id, n, kind, at, received_at, body, state, detail) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
				p.AgencyID, a.ActionID, p.StaffID, phone, a.N, a.Kind, a.At, now, stored, state, detail); err != nil {
				return err
			}
			if state == "refused" {
				shown := any(a.Body)
				if a.Kind == "report" { // it may hold somebody's health, or what they did not want to sign
					shown = nil
				}
				if err := s.item(ctx, tx, Item{AgencyID: p.AgencyID, Kind: "not_accepted", Key: a.ActionID, StaffID: p.StaffID, Message: fmt.Sprintf("%s's phone sent something that could not be used: %s.", p.Name, detail), Detail: map[string]any{"kind": a.Kind, "body": shown}}); err != nil {
					return err
				}
			}
			out = append(out, Result{a.ActionID, state, detail})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.kick()
	return out, nil
}

func (s *Server) apply(ctx context.Context, tx pgx.Tx, v *view, p *Person, a *Action) (string, error) {
	if p.Role != "crew" {
		return "", no("only crew members use the phone app")
	}
	switch a.Kind {
	case "step":
		return s.step(ctx, tx, v, p, a)
	case "clock_in", "clock_out":
		return s.clock(ctx, tx, v, p, a)
	case "got_it":
		b, err := read[shiftBody](a.Body)
		if err != nil {
			return "", err
		}
		_, err = tx.Exec(ctx, `UPDATE crew.calls SET acked_by=$3, acked_at=$4 WHERE trip_id=$1 AND shift_id=$2 AND acked_at IS NULL`, b.TripID, b.ShiftID, p.StaffID, a.At)
		return "", err
	case "check":
		b, err := read[checkBody](a.Body)
		if err != nil {
			return "", err
		}
		return s.check(ctx, tx, v, p, a, b)
	case "breakdown":
		b, err := read[breakdownBody](a.Body)
		if err != nil {
			return "", err
		}
		u := v.unit(b.ShiftID)
		if u == nil || !u.has(p.StaffID) {
			return "", no("you are not on that shift")
		}
		if b.What = clip(b.What, 300); b.What == "" {
			return "", no("say what is wrong with the vehicle")
		}
		words := u.VehicleName + " has broken down: " + b.What + "."
		if b.CanDrive {
			words = u.VehicleName + " has a problem and can still be driven: " + b.What + "."
		}
		if b.Aboard {
			words += " A patient is aboard."
		}
		return "", s.item(ctx, tx, Item{AgencyID: p.AgencyID, Kind: "breakdown", Key: a.ActionID, Urgent: !b.CanDrive || b.Aboard, StaffID: p.StaffID, ShiftID: b.ShiftID, VehicleID: u.VehicleID, TripID: b.TripID, Message: words, Detail: b})
	case "sick":
		b, err := read[shiftBody](a.Body)
		if err != nil {
			return "", err
		}
		u := v.unit(b.ShiftID)
		if u == nil || !u.has(p.StaffID) {
			return "", no("you are not on that shift")
		}
		return "", s.item(ctx, tx, Item{AgencyID: p.AgencyID, Kind: "sick", Key: p.StaffID + "|" + b.ShiftID, Urgent: u.StartAt.Sub(s.Now()) < 12*time.Hour, StaffID: p.StaffID, ShiftID: b.ShiftID, VehicleID: u.VehicleID,
			Message: fmt.Sprintf("%s cannot work the %s shift on %s, %s to %s.", p.Name, u.VehicleName, u.ServiceDate, u.StartAt.In(v.loc).Format("15:04"), u.EndAt.In(v.loc).Format("15:04"))})
	case "shift_request":
		b, err := read[shiftBody](a.Body)
		if err != nil {
			return "", err
		}
		u := v.unit(b.ShiftID)
		if u == nil || u.has(p.StaffID) || !u.open() {
			return "", no("that shift is no longer open")
		}
		return "", s.item(ctx, tx, Item{AgencyID: p.AgencyID, Kind: "shift_request", Key: p.StaffID + "|" + b.ShiftID, StaffID: p.StaffID, ShiftID: b.ShiftID, VehicleID: u.VehicleID,
			Message: fmt.Sprintf("%s (%s) asks for the open place on %s, %s, %s to %s.", p.Name, p.Cert, u.VehicleName, u.ServiceDate, u.StartAt.In(v.loc).Format("15:04"), u.EndAt.In(v.loc).Format("15:04"))})
	case "message":
		b, err := read[struct {
			Text string `json:"text"`
		}](a.Body)
		if err != nil {
			return "", err
		}
		if b.Text = clip(b.Text, 1000); b.Text == "" {
			return "", no("the message is empty")
		}
		_, err = tx.Exec(ctx, `INSERT INTO crew.messages (agency_id, staff_id, at, text) VALUES ($1,$2,$3,$4)`, p.AgencyID, p.StaffID, a.At, b.Text)
		return "", err
	case "read":
		b, err := read[struct {
			UpTo int64 `json:"up_to"`
		}](a.Body)
		if err != nil {
			return "", err
		}
		_, err = tx.Exec(ctx, `UPDATE crew.messages SET read_at=$3 WHERE staff_id=$1 AND from_desk<>'' AND message_id<=$2 AND read_at IS NULL`, p.StaffID, b.UpTo, a.At)
		return "", err
	case "read_page":
		b, err := read[struct {
			VersionID string `json:"version_id"`
			Answers   []int  `json:"answers"`
		}](a.Body)
		if err != nil {
			return "", err
		}
		if b.VersionID == "" || len(b.VersionID) > 60 || len(b.Answers) > 20 {
			return "", no("the page is not named")
		}
		if b.Answers == nil {
			b.Answers = []int{}
		}
		_, err = tx.Exec(ctx, `INSERT INTO crew.reads (action_id, agency_id, staff_id, version_id, answers, at) VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (staff_id, version_id) DO UPDATE SET action_id=excluded.action_id, answers=excluded.answers, at=excluded.at, state='taken', detail='' WHERE crew.reads.state='refused'`, a.ActionID, p.AgencyID, p.StaffID, b.VersionID, b.Answers, a.At)
		return "", err
	case "report":
		return "", s.report(ctx, tx, v, p, a)
	case "emergency":
		b, err := read[emergencyBody](a.Body)
		if err != nil {
			return "", err
		}
		_, err = tx.Exec(ctx, `INSERT INTO crew.emergencies (emergency_id, agency_id, staff_id, shift_id, trip_id, at, received_at, lat, lon) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			a.ActionID, p.AgencyID, p.StaffID, b.ShiftID, b.TripID, a.At, s.Now(), b.Lat, b.Lon)
		return "", err
	case "emergency_over":
		b, err := read[struct {
			EmergencyID string `json:"emergency_id"`
		}](a.Body)
		if err != nil {
			return "", err
		}
		_, err = tx.Exec(ctx, `UPDATE crew.emergencies SET ended_at=$3 WHERE emergency_id::text=$1 AND staff_id=$2 AND ended_at IS NULL`, b.EmergencyID, p.StaffID, a.At)
		return "", err
	}
	return "", no("this server does not know the entry " + a.Kind)
}

func clip(t string, n int) string {
	r := []rune(strings.TrimSpace(strings.ToValidUTF8(strings.ReplaceAll(t, "\x00", ""), "")))
	return string(r[:min(n, len(r))])
}

// step records one step of a trip. The first phone to report it counts. A
// second phone saying the same thing changes nothing, unless it brings the
// odometer reading the first one did not have.
func (s *Server) step(ctx context.Context, tx pgx.Tx, v *view, p *Person, a *Action) (string, error) {
	b, err := read[stepBody](a.Body)
	if err != nil {
		return "", err
	}
	idx := slices.Index(steps, b.Step)
	if idx < 0 || b.TripID == "" || b.ShiftID == "" {
		return "", no("the step is not complete")
	}
	if !slices.Contains([]string{"", "unreadable", "moving", "checked"}, b.OdometerNote) {
		return "", no("the odometer note is not known")
	}
	if b.Step != "transporting" && b.Step != "arrived" {
		b.Odometer = nil
	}
	odo := b.Odometer
	name := v.vehicle(b.ShiftID)
	odd := func(why string) error {
		return s.item(ctx, tx, Item{AgencyID: p.AgencyID, Kind: "odometer", Key: a.ActionID, StaffID: p.StaffID, ShiftID: b.ShiftID, TripID: b.TripID, Message: why, Detail: b})
	}
	var was Step
	err = tx.QueryRow(ctx, `SELECT at, staff_id, odometer_tenths, state FROM crew.steps WHERE agency_id=$1 AND trip_id=$2 AND shift_id=$3 AND step=$4`, p.AgencyID, b.TripID, b.ShiftID, b.Step).Scan(&was.At, &was.StaffID, &was.Odometer, &was.State)
	if err == nil {
		if gap := a.At.Sub(was.At); gap > 5*time.Minute || gap < -5*time.Minute {
			if err := s.item(ctx, tx, Item{AgencyID: p.AgencyID, Kind: "two_times", Key: a.ActionID, StaffID: p.StaffID, ShiftID: b.ShiftID, TripID: b.TripID,
				Message: fmt.Sprintf("Two phones give different times for %q on %s: %s says %s, %s says %s. The first one received is used.", StepNames[b.Step], name, s.name(p.AgencyID, was.StaffID), was.At.In(v.loc).Format("15:04"), p.Name, a.At.In(v.loc).Format("15:04"))}); err != nil {
				return "", err
			}
		}
		if odo != nil && was.Odometer != nil && *odo != *was.Odometer {
			return "the other phone gave a different reading", odd(fmt.Sprintf("Two phones give different odometer readings at %q on %s: %s and %s. The first one received is used.", StepNames[b.Step], name, miles(*was.Odometer), miles(*odo)))
		}
		if odo != nil && was.Odometer == nil && was.State != "sent" {
			if _, err := tx.Exec(ctx, `UPDATE crew.steps SET odometer_tenths=$5, odometer_note=$6 WHERE agency_id=$1 AND trip_id=$2 AND shift_id=$3 AND step=$4`, p.AgencyID, b.TripID, b.ShiftID, b.Step, *odo, b.OdometerNote); err != nil {
				return "", err
			}
			return "the reading was added to the other phone's step", nil
		}
		return "the other phone already said so", nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}

	// Readings that cannot be right are put aside for a person. The step itself always counts.
	if odo != nil {
		var last, loaded *int64
		vehicle := ""
		if u := v.unit(b.ShiftID); u != nil {
			vehicle = u.VehicleID
		}
		if err := tx.QueryRow(ctx, `SELECT (SELECT odometer_tenths FROM crew.vehicles WHERE agency_id=$1 AND vehicle_id=$2),
			(SELECT odometer_tenths FROM crew.steps WHERE agency_id=$1 AND trip_id=$3 AND shift_id=$4 AND step='transporting')`, p.AgencyID, vehicle, b.TripID, b.ShiftID).Scan(&last, &loaded); err != nil {
			return "", err
		}
		why := OdometerProblem(*odo, last, loaded, b.Step == "arrived")
		if why != "" && b.OdometerNote != "checked" || b.Step == "arrived" && loaded != nil && *odo < *loaded || *odo < 0 {
			if err := odd(fmt.Sprintf("The odometer reading %s at %q on %s cannot be right: %s. It was not passed on.", miles(*odo), StepNames[b.Step], name, why)); err != nil {
				return "", err
			}
			odo, b.OdometerNote = nil, "set aside"
		} else {
			if why != "" {
				if err := odd(fmt.Sprintf("%s says the odometer on %s really reads %s, though %s.", p.Name, name, miles(*odo), why)); err != nil {
					return "", err
				}
			}
			if vehicle != "" {
				if err := s.reading(ctx, tx, p.AgencyID, vehicle, *odo, a.At); err != nil {
					return "", err
				}
			}
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO crew.steps (agency_id, trip_id, shift_id, step, idx, at, staff_id, action_id, odometer_tenths, odometer_note, state, taken_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'taken',$11)`,
		p.AgencyID, b.TripID, b.ShiftID, b.Step, idx, a.At, p.StaffID, a.ActionID, odo, b.OdometerNote, s.Now())
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE crew.calls SET acked_by=$3, acked_at=$4 WHERE trip_id=$1 AND shift_id=$2 AND acked_at IS NULL`, b.TripID, b.ShiftID, p.StaffID, a.At)
	}
	return "", err
}

// reading keeps the vehicle's newest odometer reading.
func (s *Server) reading(ctx context.Context, tx pgx.Tx, agency, vehicle string, tenths int64, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO crew.vehicles VALUES ($1,$2,$3,$4) ON CONFLICT (agency_id, vehicle_id) DO UPDATE SET odometer_tenths=excluded.odometer_tenths, at=excluded.at WHERE crew.vehicles.at < excluded.at`, agency, vehicle, tenths, at)
	return err
}

// OdometerProblem says why a reading looks wrong, or "". The phone uses the
// same limits before it saves one.
func OdometerProblem(now int64, last, loaded *int64, arriving bool) string {
	switch {
	case now < 0 || now > 9999999:
		return "it is not a possible reading"
	case arriving && loaded != nil && now < *loaded:
		return "it is lower than when the patient was loaded, " + miles(*loaded)
	case arriving && loaded != nil && now-*loaded > 3000:
		return "the trip would be " + miles(now-*loaded) + " miles"
	case last != nil && now < *last:
		return "the vehicle's last reading was " + miles(*last)
	case last != nil && now-*last > 5000:
		return "it is " + miles(now-*last) + " miles more than the last reading, " + miles(*last)
	}
	return ""
}

func miles(tenths int64) string { return fmt.Sprintf("%d.%d", tenths/10, max(tenths, -tenths)%10) }

func (v *view) vehicle(shift string) string {
	if u := v.unit(shift); u != nil {
		return u.VehicleName
	}
	return "a unit"
}

func (s *Server) clock(ctx context.Context, tx pgx.Tx, v *view, p *Person, a *Action) (string, error) {
	b, err := read[shiftBody](a.Body)
	if err != nil {
		return "", err
	}
	if b.ShiftID == "" {
		return "", no("the shift is missing")
	}
	if a.Kind == "clock_out" {
		t, err := tx.Exec(ctx, `UPDATE crew.clock SET out_at=greatest(in_at, $3) WHERE shift_id=$1 AND staff_id=$2 AND out_at IS NULL`, b.ShiftID, p.StaffID, a.At)
		if err == nil && t.RowsAffected() == 0 {
			return "you were already clocked out", nil
		}
		return "", err
	}
	u := v.unit(b.ShiftID)
	if u == nil || !u.has(p.StaffID) {
		// Time worked is never thrown away. A dispatcher sorts out which shift it was.
		if err := s.item(ctx, tx, Item{AgencyID: p.AgencyID, Kind: "clock", Key: a.ActionID, StaffID: p.StaffID, ShiftID: b.ShiftID, Message: p.Name + " clocked in to a shift they are not on."}); err != nil {
			return "", err
		}
	}
	t, err := tx.Exec(ctx, `INSERT INTO crew.clock (agency_id, shift_id, staff_id, in_at) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, p.AgencyID, b.ShiftID, p.StaffID, a.At)
	if err == nil && t.RowsAffected() == 0 {
		return "you were already clocked in", nil
	}
	return "", err
}

func (s *Server) check(ctx context.Context, tx pgx.Tx, v *view, p *Person, a *Action, b checkBody) (string, error) {
	u := v.unit(b.ShiftID)
	if u == nil || !u.has(p.StaffID) {
		return "", no("you are not on that shift")
	}
	state := map[string]string{}
	bad, unsafe := []string{}, false
	for _, i := range b.Items {
		state[i.Key] = i.State
	}
	for _, c := range CheckItems {
		switch state[c.Key] {
		case "ok", "not_fitted":
		case "problem":
			for _, i := range b.Items {
				if i.Key == c.Key {
					w := c.Label
					if n := clip(i.Note, 300); n != "" {
						w += " (" + n + ")"
					}
					bad = append(bad, w)
				}
			}
			unsafe = unsafe || c.Must
		default:
			return "", no("the vehicle check is not finished: " + c.Label)
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO crew.checks VALUES ($1,$2,$3,$4,$5,$6,$7)`, a.ActionID, p.AgencyID, b.ShiftID, u.VehicleID, p.StaffID, a.At, string(a.Body)); err != nil {
		return "", err
	}
	if b.Odometer != nil { // the day's first reading, which later ones are compared with
		var last *int64
		if err := tx.QueryRow(ctx, `SELECT (SELECT odometer_tenths FROM crew.vehicles WHERE agency_id=$1 AND vehicle_id=$2)`, p.AgencyID, u.VehicleID).Scan(&last); err != nil {
			return "", err
		}
		if why := OdometerProblem(*b.Odometer, last, nil, false); why != "" {
			if err := s.item(ctx, tx, Item{AgencyID: p.AgencyID, Kind: "odometer", Key: a.ActionID, StaffID: p.StaffID, ShiftID: b.ShiftID, VehicleID: u.VehicleID, Message: fmt.Sprintf("The odometer reading %s in the vehicle check of %s looks wrong: %s.", miles(*b.Odometer), u.VehicleName, why), Detail: b}); err != nil {
				return "", err
			}
		}
		if *b.Odometer >= 0 && *b.Odometer <= 9999999 {
			if err := s.reading(ctx, tx, p.AgencyID, u.VehicleID, *b.Odometer, a.At); err != nil {
				return "", err
			}
		}
	}
	if len(bad) == 0 {
		return "", nil
	}
	words := u.VehicleName + " vehicle check found: " + strings.Join(bad, "; ") + "."
	if unsafe {
		words += " Something on this list makes it unsafe to drive."
	}
	return "", s.item(ctx, tx, Item{AgencyID: p.AgencyID, Kind: "check", Key: a.ActionID, Urgent: unsafe, StaffID: p.StaffID, ShiftID: b.ShiftID, VehicleID: u.VehicleID, Message: words, Detail: b})
}

// Positions keeps where a vehicle was, only for time its crew was clocked in.
// Anything outside that is thrown away here even if a phone sends it.
func (s *Server) Positions(ctx context.Context, p *Person, shift string, list []Position) error {
	if shift == "" || len(list) == 0 {
		return nil
	}
	var in time.Time
	var out *time.Time
	err := s.DB.QueryRow(ctx, `SELECT in_at, out_at FROM crew.clock WHERE shift_id=$1 AND staff_id=$2`, shift, p.StaffID).Scan(&in, &out)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	b := &pgx.Batch{}
	now := s.Now()
	for _, x := range list {
		if x.At.Before(in) || out != nil && x.At.After(*out) || x.At.After(now.Add(time.Minute)) || x.Lat < -90 || x.Lat > 90 || x.Lon < -180 || x.Lon > 180 {
			continue
		}
		b.Queue(`INSERT INTO crew.positions VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`, p.AgencyID, shift, p.StaffID, x.At, x.Lat, x.Lon, x.Speed)
	}
	return s.DB.SendBatch(ctx, b).Close()
}

// open says whether a shift still has room for one more.
func (u *Unit) open() bool { return u.Status == "ready" && len(u.Crew) < 2 }

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&15|64, b[8]&63|128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
