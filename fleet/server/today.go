package server

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Today is the first screen: what needs a person, the most serious first.
func (s *Server) Today(ctx context.Context, agency string) (map[string]any, error) {
	vs, err := s.vehicles(ctx, s.DB, `agency_id=$1 AND active`, agency)
	if err != nil {
		return nil, err
	}
	open, err := s.faults(ctx, s.DB, `agency_id=$1 AND status='open'`, agency)
	if err != nil {
		return nil, err
	}
	due, err := s.due(ctx, agency, "")
	if err != nil {
		return nil, err
	}
	soon := []DueLine{}
	for _, d := range due {
		if d.State != "ok" {
			soon = append(soon, d)
		}
	}
	papers, err := s.papers(ctx, agency, "")
	if err != nil {
		return nil, err
	}
	ending := []Paper{}
	for _, p := range papers {
		if p.State != "ok" {
			ending = append(ending, p)
		}
	}
	work, err := s.work(ctx, s.DB, `agency_id=$1 AND status='open'`, agency)
	if err != nil {
		return nil, err
	}
	// A vehicle on the road with something open that makes it unsafe is the worst there is.
	unsafe := []string{}
	for _, v := range vs {
		if v.Status != "in_service" {
			continue
		}
		for _, f := range open {
			if f.VehicleID == v.VehicleID && f.Must {
				unsafe = append(unsafe, v.VehicleID)
				break
			}
		}
	}
	var name, trouble string
	var dispatchAt, chartsAt *time.Time
	if err := s.DB.QueryRow(ctx, `SELECT name, trouble, dispatch_at, charts_at FROM fleet.agencies WHERE agency_id=$1`, agency).Scan(&name, &trouble, &dispatchAt, &chartsAt); err != nil {
		return nil, err
	}
	// Vehicles nobody has checked for two days although they are on the road.
	rows, err := s.DB.Query(ctx, `SELECT v.vehicle_id, max(r.at) FROM fleet.vehicles v LEFT JOIN fleet.reports r ON r.vehicle_id=v.vehicle_id AND r.kind='check' WHERE v.agency_id=$1 AND v.active GROUP BY 1`, agency)
	if err != nil {
		return nil, err
	}
	checked := map[string]*time.Time{}
	var id string
	var at *time.Time
	if _, err := pgx.ForEachRow(rows, []any{&id, &at}, func() error { checked[id] = at; return nil }); err != nil {
		return nil, err
	}
	sup, err := s.Supplies(ctx, agency)
	if err != nil {
		return nil, err
	}
	return map[string]any{"agency": name, "vehicles": vs, "unsafe_on_road": unsafe, "faults": open, "services": soon, "papers": ending, "work": work, "checked": checked, "supplies": map[string]any{"need": sup["need"], "soon": sup["soon"], "order": sup["order"], "items": sup["items"], "places": sup["places"]},
		"other_parts": map[string]any{"dispatch": s.Dispatch != nil, "crew": s.Crews != nil, "charting": s.Charts != nil, "dispatch_at": dispatchAt, "charts_at": chartsAt, "trouble": trouble}}, nil
}

// Report is one check or breakdown from a crew.
type Report struct {
	NoteID   string    `json:"note_id"`
	Kind     string    `json:"kind"`
	StaffID  string    `json:"staff_id"`
	At       time.Time `json:"at"`
	Problems int       `json:"problems"`
}

// VehiclePage is everything about one vehicle.
func (s *Server) VehiclePage(ctx context.Context, agency, id string) (map[string]any, error) {
	v, err := s.vehicle(ctx, s.DB, agency, id)
	if err != nil {
		return nil, err
	}
	faults, err := s.faults(ctx, s.DB, `vehicle_id=$1`, id)
	if err != nil {
		return nil, err
	}
	due, err := s.due(ctx, agency, id)
	if err != nil {
		return nil, err
	}
	papers, err := s.papers(ctx, agency, id)
	if err != nil {
		return nil, err
	}
	work, err := s.work(ctx, s.DB, `agency_id=$1 AND vehicle_id=$2`, agency, id)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT note_id, kind, staff_id, at, problems FROM fleet.reports WHERE vehicle_id=$1 ORDER BY at DESC LIMIT 14`, id)
	if err != nil {
		return nil, err
	}
	reports, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Report])
	if err != nil {
		return nil, err
	}
	type reading struct {
		At     time.Time `json:"at"`
		Tenths int64     `json:"odometer_tenths"`
		Source string    `json:"source"`
		Doubt  string    `json:"doubt"`
	}
	rows, err = s.DB.Query(ctx, `SELECT at, odometer_tenths, source, doubt FROM fleet.readings WHERE vehicle_id=$1 ORDER BY at DESC, reading_id DESC LIMIT 20`, id)
	if err != nil {
		return nil, err
	}
	readings, err := pgx.CollectRows(rows, pgx.RowToStructByPos[reading])
	if err != nil {
		return nil, err
	}
	speed, err := s.speeds(ctx, agency)
	if err != nil {
		return nil, err
	}
	places, err := s.places(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	place := ""
	for _, p := range places {
		if p.VehicleID == id {
			place = p.PlaceID
		}
	}
	services, err := s.services(ctx, s.DB, agency)
	return map[string]any{"vehicle": v, "place_id": place, "faults": faults, "services": due, "papers": papers, "work": work, "reports": reports, "readings": readings, "tenths_a_day": int64(speed[id]), "all_services": services}, err
}
