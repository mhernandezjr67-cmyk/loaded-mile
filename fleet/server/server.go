// Package server is the fleet program: it looks after ambulances and what is on them.
//
// Vehicles come from dispatch, faults and odometer readings from the crews' daily checks
// (the crew part), and supplies used from finished charts (the charting part). It works
// alone too: everything can be typed in.
package server

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/fleet/plan"
	parts "loadedmile/state/server"
	"loadedmile/state/site"
)

//go:embed schema.sql
var schema string

// Server is the program.
type Server struct {
	DB       *pgxpool.Pool
	Dispatch *Part           // nil when there is no dispatch part
	Crews    *Part           // nil when there is no crew part
	Charts   *parts.Charting // nil when there is no charting part
	Gated    bool            // the shared sign-in is in front
	Trial    bool            // tell other parts nothing
	Now      func() time.Time
	Zone     *time.Location
	Log      func(string, ...any)

	files *site.Files
	tick  sync.Mutex
	wake  chan struct{}
}

// New prepares the database.
func New(ctx context.Context, db *pgxpool.Pool) (*Server, error) {
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7301159)`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schema)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("preparing the database: %w", err)
	}
	return &Server{DB: db, Now: time.Now, Zone: time.Local, Log: log.Printf, wake: make(chan struct{}, 1)}, nil
}

// Refusal is an answer a person can act on.
type Refusal struct {
	Status      int
	Code, Words string
	More        map[string]any
}

func (r *Refusal) Error() string { return r.Words }

func no(status int, code, form string, a ...any) error {
	return &Refusal{Status: status, Code: code, Words: fmt.Sprintf(form, a...)}
}

func newID(kind string) string {
	b := make([]byte, 6)
	rand.Read(b) //nolint:errcheck // it never fails
	return kind + "-" + strings.ToUpper(hex.EncodeToString(b))
}

func clip(s string, most int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > most {
		return string(r[:most])
	}
	return string(r)
}

func (s *Server) today() time.Time {
	n := s.Now().In(s.Zone)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

const isoDay = time.DateOnly

func date(text string) (time.Time, error) {
	d, err := time.Parse(isoDay, text)
	if err != nil || d.Year() < 1990 || d.Year() > 2100 {
		return d, no(400, "bad_date", "A date has to look like 2026-12-31.")
	}
	return d, nil
}

// Settings are one agency's.
type Settings struct {
	LeadDays   int64  `json:"lead_days"`   // from an order to its arrival
	ExpireWarn int64  `json:"expire_warn"` // days before a supply expires
	PaperWarn  int64  `json:"paper_warn"`  // days before a paper ends, unless it says its own
	AgainDays  int64  `json:"again_days"`  // the same fault this soon after a repair is pointed out
	TellAs     string `json:"tell_as"`     // the dispatcher's staff_id under which dispatch is told, when the person has none
}

// Usual are the settings a new agency starts with.
var Usual = Settings{LeadDays: 7, ExpireWarn: 60, PaperWarn: 30, AgainDays: 30}

type db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *Server) settings(ctx context.Context, q db, agency string) (set Settings, version int, err error) {
	var b []byte
	err = q.QueryRow(ctx, `SELECT settings, settings_version FROM fleet.agencies WHERE agency_id=$1`, agency).Scan(&b, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return set, 0, no(404, "no_agency", "There is no agency %s here.", clip(agency, 60))
	}
	if err != nil {
		return set, 0, err
	}
	return set, version, json.Unmarshal(b, &set)
}

// SaveSettings keeps new settings.
func (s *Server) SaveSettings(ctx context.Context, agency, who string, base int, set Settings) error {
	for _, v := range []int64{set.LeadDays, set.ExpireWarn, set.PaperWarn, set.AgainDays} {
		if v < 0 || v > 730 {
			return no(400, "bad_days", "Days have to be from 0 to 730.")
		}
	}
	set.TellAs = clip(set.TellAs, 60)
	b, err := json.Marshal(set)
	if err != nil {
		return err
	}
	return s.do(ctx, agency, who, "settings", "", string(b), func(tx pgx.Tx) error {
		got, err := tx.Exec(ctx, `UPDATE fleet.agencies SET settings=$2, settings_version=settings_version+1 WHERE agency_id=$1 AND settings_version=$3`, agency, b, base)
		if err == nil && got.RowsAffected() == 0 {
			return no(409, "changed", "Somebody else saved the setup while you were working on it. Load it again.")
		}
		return err
	})
}

// AddAgency makes sure an agency is known here.
func (s *Server) AddAgency(ctx context.Context, id, name string) error {
	if id == "" || len(id) > 60 {
		return no(400, "bad_agency", "An agency needs an ID of up to 60 characters.")
	}
	b, err := json.Marshal(Usual)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO fleet.agencies (agency_id, name, settings) VALUES ($1,$2,$3) ON CONFLICT (agency_id) DO UPDATE SET name=EXCLUDED.name WHERE EXCLUDED.name<>''`, id, name, b)
	return err
}

// do runs one change under the agency's lock and writes down who did it. One change at
// a time for each agency keeps every sum right, and none takes more than a moment.
func (s *Server) do(ctx context.Context, agency, who, what, vehicle, detail string, f func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var ok bool
		err := tx.QueryRow(ctx, `SELECT true FROM fleet.agencies WHERE agency_id=$1 FOR UPDATE`, agency).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(404, "no_agency", "There is no agency %s here.", clip(agency, 60))
		}
		if err != nil {
			return err
		}
		if err := f(tx); err != nil {
			return err
		}
		if what == "" {
			return nil
		}
		return s.event(ctx, tx, agency, who, what, vehicle, detail)
	})
}

func (s *Server) event(ctx context.Context, q db, agency, who, what, vehicle, detail string) error {
	_, err := q.Exec(ctx, `INSERT INTO fleet.events (agency_id, at, who, what, vehicle_id, detail) VALUES ($1,$2,$3,$4,$5,$6)`, agency, s.Now(), who, what, vehicle, clip(detail, 2000))
	return err
}

func unique(err error) bool {
	var e *pgconn.PgError
	return errors.As(err, &e) && e.Code == "23505"
}

// Vehicle is an ambulance or a van.
type Vehicle struct {
	VehicleID  string     `json:"vehicle_id" db:"vehicle_id"`
	Name       string     `json:"name" db:"name"`
	Level      string     `json:"level" db:"level"`
	InDispatch bool       `json:"in_dispatch" db:"in_dispatch"`
	Active     bool       `json:"active" db:"active"`
	CallSign   string     `json:"call_sign" db:"call_sign"`
	VIN        string     `json:"vin" db:"vin"`
	Plate      string     `json:"plate" db:"plate"`
	Make       string     `json:"make" db:"make"`
	Model      string     `json:"model" db:"model"`
	Year       *int       `json:"year" db:"year"`
	Note       string     `json:"note" db:"note"`
	Status     string     `json:"status" db:"status"`
	StatusNote string     `json:"status_note" db:"status_note"`
	StatusAt   time.Time  `json:"status_at" db:"status_at"`
	StatusBy   string     `json:"status_by" db:"status_by"`
	ToSay      bool       `json:"dispatch_not_told" db:"to_say"`
	Odometer   *int64     `json:"odometer_tenths" db:"odometer_tenths"`
	OdometerAt *time.Time `json:"odometer_at" db:"odometer_at"`
	Start      *int64     `json:"-" db:"start_tenths"`
	StartAt    *time.Time `json:"-" db:"start_at"`
}

const vehicleCols = `vehicle_id, name, level, in_dispatch, active, call_sign, vin, plate, make, model, year, note, status, status_note, status_at, status_by, to_say, odometer_tenths, odometer_at, start_tenths, start_at`

func (s *Server) vehicles(ctx context.Context, q db, where string, a ...any) ([]Vehicle, error) {
	rows, err := q.Query(ctx, `SELECT `+vehicleCols+` FROM fleet.vehicles WHERE `+where+` ORDER BY active DESC, name, vehicle_id`, a...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[Vehicle])
}

func (s *Server) vehicle(ctx context.Context, q db, agency, id string) (*Vehicle, error) {
	v, err := s.vehicles(ctx, q, `agency_id=$1 AND vehicle_id=$2`, agency, id)
	if err != nil {
		return nil, err
	}
	if len(v) == 0 {
		return nil, no(404, "no_vehicle", "There is no such vehicle.")
	}
	return &v[0], nil
}

// SaveVehicle changes what is known about a vehicle, or adds one that dispatch does not
// have. Name and level of one from dispatch stay as dispatch has them.
func (s *Server) SaveVehicle(ctx context.Context, agency, who string, v Vehicle) (string, error) {
	v.Name, v.Level, v.CallSign, v.VIN, v.Plate, v.Make, v.Model, v.Note = clip(v.Name, 60), clip(v.Level, 10), clip(v.CallSign, 60), strings.ToUpper(clip(v.VIN, 30)), strings.ToUpper(clip(v.Plate, 20)), clip(v.Make, 40), clip(v.Model, 40), clip(v.Note, 1000)
	if v.VIN != "" && !goodVIN(v.VIN) {
		return "", no(400, "bad_vin", "The VIN is not right. It has 17 letters and digits, without I, O and Q, and one of them checks the others.")
	}
	if v.Year != nil && (*v.Year < 1980 || *v.Year > s.Now().Year()+2) {
		return "", no(400, "bad_year", "The year is not right.")
	}
	id := v.VehicleID
	return id, s.do(ctx, agency, who, "vehicle_saved", id, v.Name, func(tx pgx.Tx) error {
		if id == "" {
			if v.Name == "" {
				return no(400, "no_name", "The vehicle needs a name.")
			}
			id = newID("VEH")
			if _, err := tx.Exec(ctx, `INSERT INTO fleet.vehicles (vehicle_id, agency_id, name, level, status_at) VALUES ($1,$2,$3,$4,$5)`, id, agency, v.Name, v.Level, s.Now()); err != nil {
				return err
			}
			if err := s.place(ctx, tx, agency, id, v.Name); err != nil {
				return err
			}
			v.Active = true
		}
		got, err := tx.Exec(ctx, `UPDATE fleet.vehicles SET name=CASE WHEN in_dispatch OR $3='' THEN name ELSE $3 END, level=CASE WHEN in_dispatch THEN level ELSE $4 END, call_sign=$5, vin=$6, plate=$7, make=$8, model=$9, year=$10, note=$11, active=in_dispatch OR $12 WHERE agency_id=$1 AND vehicle_id=$2`,
			agency, id, v.Name, v.Level, v.CallSign, v.VIN, v.Plate, v.Make, v.Model, v.Year, v.Note, v.Active)
		if err == nil && got.RowsAffected() == 0 {
			return no(404, "no_vehicle", "There is no such vehicle.")
		}
		return err
	})
}

// Adopt adds a vehicle under an ID it has already. Nothing changes when it is known.
func (s *Server) Adopt(ctx context.Context, agency, id, name, level string) error {
	return s.do(ctx, agency, "", "", "", "", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO fleet.vehicles (vehicle_id, agency_id, name, level, status_at) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, id, agency, name, level, s.Now()); err != nil {
			return err
		}
		return s.place(ctx, tx, agency, id, name)
	})
}

// place makes sure a vehicle has a place for supplies.
func (s *Server) place(ctx context.Context, tx pgx.Tx, agency, vehicle, name string) error {
	_, err := tx.Exec(ctx, `INSERT INTO fleet.places (place_id, agency_id, name, vehicle_id) VALUES ($1,$2,$3,$4) ON CONFLICT (vehicle_id) DO UPDATE SET name=EXCLUDED.name`, "PLC-"+strings.TrimPrefix(vehicle, "VEH-"), agency, name, vehicle)
	return err
}

// goodVIN checks a VIN's letters and its check digit (49 CFR 565.15).
func goodVIN(v string) bool {
	if len(v) != 17 {
		return false
	}
	value := func(c byte) int {
		switch {
		case c >= '0' && c <= '9':
			return int(c - '0')
		case c == 'I' || c == 'O' || c == 'Q' || c < 'A' || c > 'Z':
			return -1
		}
		return map[byte]int{'A': 1, 'B': 2, 'C': 3, 'D': 4, 'E': 5, 'F': 6, 'G': 7, 'H': 8, 'J': 1, 'K': 2, 'L': 3, 'M': 4, 'N': 5, 'P': 7, 'R': 9, 'S': 2, 'T': 3, 'U': 4, 'V': 5, 'W': 6, 'X': 7, 'Y': 8, 'Z': 9}[c]
	}
	weights := []int{8, 7, 6, 5, 4, 3, 2, 10, 0, 9, 8, 7, 6, 5, 4, 3, 2}
	sum := 0
	for i := range 17 {
		n := value(v[i])
		if n < 0 {
			return false
		}
		sum += n * weights[i]
	}
	return v[8] == "0123456789X"[sum%11]
}

// Read keeps an odometer reading. One that cannot be right is kept with its doubt and
// does not count. The first one starts the clock of every service.
func (s *Server) Read(ctx context.Context, tx pgx.Tx, vehicle string, at time.Time, tenths int64, source string) (doubt string, err error) {
	var last plan.Reading
	var lt *int64
	var la *time.Time
	if err := tx.QueryRow(ctx, `SELECT odometer_tenths, odometer_at FROM fleet.vehicles WHERE vehicle_id=$1 FOR UPDATE`, vehicle).Scan(&lt, &la); err != nil {
		return "", err
	}
	var before *plan.Reading
	if lt != nil && la != nil {
		last = plan.Reading{At: *la, Tenths: *lt}
		before = &last
	}
	doubt = plan.Doubt(before, plan.Reading{At: at, Tenths: tenths})
	got, err := tx.Exec(ctx, `INSERT INTO fleet.readings (vehicle_id, at, odometer_tenths, source, doubt) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, vehicle, at, tenths, source, doubt)
	if err != nil || got.RowsAffected() == 0 || doubt != "" {
		return doubt, err
	}
	_, err = tx.Exec(ctx, `UPDATE fleet.vehicles SET odometer_tenths=$2, odometer_at=$3, start_tenths=coalesce(start_tenths,$2), start_at=coalesce(start_at,$3) WHERE vehicle_id=$1`, vehicle, tenths, at)
	return "", err
}

// Reading is a person typing in the odometer. sure keeps it although it looks wrong,
// for a new odometer or a wrong earlier reading.
func (s *Server) Reading(ctx context.Context, agency, who, vehicle string, tenths int64, sure bool) error {
	return s.do(ctx, agency, who, "reading", vehicle, fmt.Sprint(tenths), func(tx pgx.Tx) error {
		if _, err := s.vehicle(ctx, tx, agency, vehicle); err != nil {
			return err
		}
		now := s.Now()
		if sure {
			if tenths < 0 || tenths > 99_999_999 {
				return no(400, "bad_reading", "This is not a number an odometer shows.")
			}
			if _, err := tx.Exec(ctx, `UPDATE fleet.vehicles SET odometer_tenths=NULL, odometer_at=NULL WHERE vehicle_id=$1`, vehicle); err != nil {
				return err
			}
		}
		doubt, err := s.Read(ctx, tx, vehicle, now, tenths, "typed by "+who)
		if err != nil {
			return err
		}
		if doubt != "" {
			return &Refusal{409, "doubt", "This reading does not look right: " + doubt + ".", map[string]any{"may_insist": true}}
		}
		return nil
	})
}

// SetStatus takes a vehicle off the road or puts it back. It cannot go back while
// something that makes it unsafe is open.
func (s *Server) SetStatus(ctx context.Context, agency, who, vehicle, status, note string) error {
	note = clip(note, 300)
	if status == "out_of_service" && note == "" {
		return no(400, "no_note", "Say in a few words why it is off the road.")
	}
	if status != "out_of_service" && status != "in_service" {
		return no(400, "bad_status", "The status is in_service or out_of_service.")
	}
	return s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		return s.setStatus(ctx, tx, agency, who, vehicle, status, note)
	})
}

func (s *Server) setStatus(ctx context.Context, tx pgx.Tx, agency, who, vehicle, status, note string) error {
	if status == "in_service" {
		note = ""
		var open string
		if err := tx.QueryRow(ctx, `SELECT coalesce(string_agg(label, ', ' ORDER BY label),'') FROM fleet.faults WHERE vehicle_id=$1 AND status='open' AND must`, vehicle).Scan(&open); err != nil {
			return err
		}
		if open != "" {
			return no(409, "unsafe", "It cannot go back on the road yet. Still open: %s.", open)
		}
	}
	var was, wasNote string
	err := tx.QueryRow(ctx, `SELECT status, status_note FROM fleet.vehicles WHERE agency_id=$1 AND vehicle_id=$2`, agency, vehicle).Scan(&was, &wasNote)
	if errors.Is(err, pgx.ErrNoRows) {
		return no(404, "no_vehicle", "There is no such vehicle.")
	}
	if err != nil || was == status && wasNote == note {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE fleet.vehicles SET status=$2, status_note=$3, status_at=CASE WHEN status=$2 THEN status_at ELSE $4 END, status_by=$5, to_say=in_dispatch WHERE vehicle_id=$1`, vehicle, status, note, s.Now(), who); err != nil {
		return err
	}
	return s.event(ctx, tx, agency, who, status, vehicle, note)
}
