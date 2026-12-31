package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// VehicleNote is a daily check or a breakdown, for the program that looks after vehicles.
type VehicleNote struct {
	Seq       int64       `json:"seq"`
	NoteID    string      `json:"note_id"`
	Kind      string      `json:"kind"` // check or breakdown
	AgencyID  string      `json:"agency_id"`
	VehicleID string      `json:"vehicle_id"`
	StaffID   string      `json:"staff_id"`
	At        time.Time   `json:"at"`
	Odometer  *int64      `json:"odometer_tenths"`
	Items     []CheckItem `json:"items"` // every point of a check
	What      string      `json:"what"`  // of a breakdown
	CanDrive  bool        `json:"can_drive"`
	Photos    []string    `json:"photo_ids"`
}

// CheckItem is one point of a check.
type CheckItem struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Must  bool   `json:"must"` // unsafe to drive without it
	State string `json:"state"`
	Note  string `json:"note"`
}

// VehicleReading is the newest odometer reading of a vehicle.
type VehicleReading struct {
	AgencyID  string    `json:"agency_id"`
	VehicleID string    `json:"vehicle_id"`
	Odometer  int64     `json:"odometer_tenths"`
	At        time.Time `json:"at"`
}

// VehicleLog gives checks and breakdowns after a point, oldest first. The last few
// seconds are held back, because two that arrive together may be numbered out of order.
func (s *Server) VehicleLog(ctx context.Context, after int64) (notes []VehicleNote, readings []VehicleReading, err error) {
	rows, err := s.DB.Query(ctx, `SELECT a.seq, a.action_id::text, a.kind, a.agency_id, coalesce(c.vehicle_id, i.vehicle_id, ''), a.staff_id, a.at, a.body
		FROM crew.actions a LEFT JOIN crew.checks c ON c.check_id=a.action_id LEFT JOIN crew.items i ON i.kind='breakdown' AND i.key=a.action_id::text
		WHERE a.seq>$1 AND a.kind IN ('check','breakdown') AND a.received_at<$2 AND (c.check_id IS NOT NULL OR i.key IS NOT NULL) ORDER BY a.seq LIMIT 500`, after, s.Now().Add(-5*time.Second))
	if err != nil {
		return nil, nil, err
	}
	notes, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (VehicleNote, error) {
		n := VehicleNote{Items: []CheckItem{}, Photos: []string{}}
		var b []byte
		if err := r.Scan(&n.Seq, &n.NoteID, &n.Kind, &n.AgencyID, &n.VehicleID, &n.StaffID, &n.At, &b); err != nil {
			return n, err
		}
		var in struct {
			Odometer *int64 `json:"odometer_tenths"`
			Items    []struct {
				Key   string `json:"key"`
				State string `json:"state"`
				Note  string `json:"note"`
			} `json:"items"`
			What     string   `json:"what"`
			CanDrive bool     `json:"can_drive"`
			Photos   []string `json:"photo_ids"`
		}
		if err := json.Unmarshal(b, &in); err != nil {
			return n, err
		}
		n.Odometer, n.What, n.CanDrive = in.Odometer, in.What, in.CanDrive
		if in.Photos != nil {
			n.Photos = in.Photos
		}
		for _, c := range CheckItems {
			for _, i := range in.Items {
				if i.Key == c.Key {
					n.Items = append(n.Items, CheckItem{c.Key, c.Label, c.Must, i.State, i.Note})
				}
			}
		}
		return n, nil
	})
	if err != nil {
		return nil, nil, err
	}
	rows, err = s.DB.Query(ctx, `SELECT agency_id, vehicle_id, odometer_tenths, at FROM crew.vehicles ORDER BY vehicle_id`)
	if err != nil {
		return nil, nil, err
	}
	readings, err = pgx.CollectRows(rows, pgx.RowToStructByPos[VehicleReading])
	return notes, readings, err
}

// program refuses anyone without the key in ProgramKey. With made-up people only and no
// key set, there is nothing to protect.
func (s *Server) program(r *http.Request) error {
	if s.ProgramKey == "" && s.Sample {
		return nil
	}
	_, key, _ := r.BasicAuth()
	if s.ProgramKey == "" || subtle.ConstantTimeCompare([]byte(key), []byte(s.ProgramKey)) != 1 {
		return problem{401, "program_key", "This address is for a program with the key in LM_CREW_KEY."}
	}
	return nil
}

// getVehicleLog is for a program, not a person. It needs the key in ProgramKey.
func (s *Server) getVehicleLog(_ http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.program(r); err != nil {
		return nil, err
	}
	after, err := strconv.ParseInt("0"+r.URL.Query().Get("after"), 10, 64)
	if err != nil {
		return nil, problem{400, "bad_after", "after has to be a number."}
	}
	notes, readings, err := s.VehicleLog(r.Context(), after)
	return map[string]any{"notes": notes, "odometers": readings}, err
}
