package server

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/state/nemsis"
)

// Due is a chart a state does not have yet, with the days left.
type Due struct {
	TripID      string `json:"trip_id" db:"trip_id"`
	RunNumber   string `json:"run_number" db:"run_number"`
	ServiceDate string `json:"service_date" db:"service_date"`
	PlaceID     string `json:"place_id" db:"place_id"`
	DaysLeft    int    `json:"days_left" db:"days_left"` // below zero: late
	Status      string `json:"status" db:"status"`       // of its newest send, or not_ready
	Why         string `json:"why" db:"why"`
	SendID      *int64 `json:"send_id" db:"send_id"`
}

type placeView struct {
	Place
	Counts      map[string]int `json:"counts"`
	AgencyKnown bool           `json:"agency_known"`
	Months      []string       `json:"months_without_runs"`
	Days        []day          `json:"days"`
}

// day counts one day's charts by where they are.
type day struct {
	Date  string `json:"date" db:"date"`
	There int    `json:"there" db:"there"` // with the state
	Going int    `json:"going" db:"going"` // on the way
	Stuck int    `json:"stuck" db:"stuck"` // waiting for a person
}

// overview is the first screen: is everything getting there, and what needs a person.
func (s *Server) overview(q ask) (any, error) {
	ctx, id := q.Context(), q.agency
	a, err := getAgency(ctx, s.DB, id, "")
	if err != nil {
		return nil, err
	}
	places, err := s.places(ctx, `agency_id=$1`, id)
	if err != nil {
		return nil, err
	}
	today := s.Now().Format(time.DateOnly)
	views := []placeView{}
	for _, p := range places {
		v := placeView{Place: p, Counts: map[string]int{}, Months: []string{}}
		rows, err := s.DB.Query(ctx, `SELECT status, count(*) FROM (SELECT DISTINCT ON (kind, subject) kind, status FROM state.sends WHERE place_id=$1 ORDER BY kind, subject, version DESC) x WHERE kind='chart' GROUP BY 1`, p.PlaceID)
		if err != nil {
			return nil, err
		}
		var st string
		var n int
		if _, err := pgx.ForEachRow(rows, []any{&st, &n}, func() error { v.Counts[st] = n; return nil }); err != nil {
			return nil, err
		}
		if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM state.sends WHERE place_id=$1 AND kind='agency' AND status IN ('accepted','already','partly'))`, p.PlaceID).Scan(&v.AgencyKnown); err != nil {
			return nil, err
		}
		if v.EmptyMonths && v.Active {
			if v.Months, err = s.emptyMonths(ctx, p); err != nil {
				return nil, err
			}
		}
		rows, err = s.DB.Query(ctx, `SELECT c.service_date::text AS date, count(*) FILTER (WHERE x.there) AS there, count(*) FILTER (WHERE NOT x.there AND c.ready AND NOT x.stuck) AS going, count(*) FILTER (WHERE NOT x.there AND (NOT c.ready OR x.stuck)) AS stuck
			FROM state.charts c LEFT JOIN LATERAL (SELECT COALESCE(bool_or(status IN ('accepted','already','partly')), false) AS there, COALESCE((array_agg(status ORDER BY version DESC))[1] IN ('refused','held','too_big','lost'), false) AS stuck
				FROM state.sends WHERE place_id=$2 AND kind='chart' AND subject=c.trip_id) x ON true
			WHERE c.agency_id=$1 AND c.service_date >= $3 AND c.service_date > $4::date - $5::int GROUP BY 1 ORDER BY 1`, id, p.PlaceID, p.From, today, max(p.Days, 30)+14)
		if err != nil {
			return nil, err
		}
		if v.Days, err = pgx.CollectRows(rows, pgx.RowToStructByName[day]); err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	// Only the newest version of each file matters to a person.
	attention, err := s.sends(ctx, `agency_id=$1 AND (status IN ('refused','held','too_big','lost','partly') OR status='pending' AND sent_at < $2)
		AND NOT EXISTS (SELECT 1 FROM state.sends n WHERE n.place_id=sends.place_id AND n.kind=sends.kind AND n.subject=sends.subject AND n.version>sends.version)
		ORDER BY kind, service_date, send_id LIMIT 200`, id, s.Now().Add(-48*time.Hour))
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT c.trip_id, c.run_number, c.service_date::text AS service_date, p.place_id, p.days - ($2::date - c.service_date) AS days_left,
			CASE WHEN NOT c.ready THEN 'not_ready' ELSE COALESCE(n.status, 'waiting') END AS status, CASE WHEN NOT c.ready THEN c.why ELSE COALESCE(n.said, '') END AS why, n.send_id
		FROM state.charts c JOIN state.places p USING (agency_id)
		LEFT JOIN LATERAL (SELECT send_id, status, said FROM state.sends x WHERE x.place_id=p.place_id AND x.kind='chart' AND x.subject=c.trip_id ORDER BY version DESC LIMIT 1) n ON true
		WHERE c.agency_id=$1 AND p.active AND p.send_charts AND c.service_date >= p.from_date
			AND NOT EXISTS (SELECT 1 FROM state.sends x WHERE x.place_id=p.place_id AND x.kind='chart' AND x.subject=c.trip_id AND x.status IN ('accepted','already'))
			AND (NOT c.ready OR p.days - ($2::date - c.service_date) <= 14)
		ORDER BY c.service_date, c.trip_id LIMIT 200`, id, today)
	if err != nil {
		return nil, err
	}
	due, err := pgx.CollectRows(rows, pgx.RowToStructByName[Due])
	if err != nil {
		return nil, err
	}
	problems, err := s.Problems(ctx, a.Record)
	if err != nil {
		return nil, err
	}
	errs := 0
	for _, p := range problems {
		if p.Level == "error" {
			errs++
		}
	}
	var readAt *time.Time
	var readError string
	if err := s.DB.QueryRow(ctx, `SELECT read_at, read_error FROM state.agencies WHERE agency_id=$1`, id).Scan(&readAt, &readError); err != nil {
		return nil, err
	}
	return map[string]any{
		"agency_id": id, "name": a.Name, "today": today, "home_only": s.HomeOnly,
		"agency_data": map[string]any{"version": a.Version, "changed_at": a.ChangedAt, "errors": errs, "warnings": len(problems) - errs},
		"places":      views, "attention": attention, "due": due,
		"charting": map[string]any{"connected": s.Charts != nil, "read_at": readAt, "error": readError},
	}, nil
}

// emptyMonths lists finished months with no runs that nobody has reported yet.
func (s *Server) emptyMonths(ctx context.Context, p Place) ([]string, error) {
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT to_char(service_date,'YYYY-MM') FROM state.charts WHERE agency_id=$1 UNION SELECT month FROM state.empty_months WHERE place_id=$2`, p.AgencyID, p.PlaceID)
	if err != nil {
		return nil, err
	}
	have, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := []string{}
	from, err := time.Parse(time.DateOnly, p.From)
	if err != nil {
		return nil, err
	}
	if from.Day() > 1 { // that month began before this program did
		from = from.AddDate(0, 1, 0)
	}
	now := s.Now().Format("2006-01")
	for m := time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, time.UTC); m.Format("2006-01") < now && len(out) < 36; m = m.AddDate(0, 1, 0) {
		if x := m.Format("2006-01"); !slices.Contains(have, x) {
			out = append(out, x)
		}
	}
	return out, nil
}

// missing lists runs in dispatch that have no finished chart here. A state wants every
// run, also one with no patient.
func (s *Server) missing(q ask) (any, error) {
	if s.Dispatch == nil {
		return map[string]any{"connected": false, "runs": []Run{}}, nil
	}
	now := s.Now()
	runs, err := s.Dispatch.Runs(q.Context(), q.agency, now.AddDate(0, 0, -89).Format(time.DateOnly), now.Format(time.DateOnly))
	if err != nil {
		return map[string]any{"connected": false, "error": sentence(err.Error()), "runs": []Run{}}, nil
	}
	rows, err := s.DB.Query(q.Context(), `SELECT trip_id FROM state.charts WHERE agency_id=$1`, q.agency)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	var id string
	if _, err := pgx.ForEachRow(rows, []any{&id}, func() error { have[id] = true; return nil }); err != nil {
		return nil, err
	}
	out := slices.DeleteFunc(runs, func(r Run) bool { return have[r.TripID] })
	slices.SortFunc(out, func(a, b Run) int { return strings.Compare(a.ServiceDate+a.TripID, b.ServiceDate+b.TripID) })
	more := max(0, len(out)-200)
	return map[string]any{"connected": true, "runs": out[:len(out)-more], "more": more}, nil
}

var certs = map[string]string{ // dispatch's levels as NEMSIS practice levels
	"EMR": "9925003", "EMT": "9925005", "AEMT": "9925001", "PARAMEDIC": "9925007", "CCP": "9925033", "RN": "9925043",
}

var facilities = map[string]string{ // dispatch's kinds of place as NEMSIS facility types
	"hospital": "1701005", "nursing_home": "1701007", "clinic": "1701003", "dialysis": "1701017", "assisted_living": "1701001",
}

// fill offers the people, vehicles, stations and facilities that dispatch and charting
// know and the agency's data does not. Nothing is saved until a person says so.
func (s *Server) fill(q ask) (any, error) {
	if s.Dispatch == nil && s.Charts == nil {
		return nil, no(409, "not_connected", "Neither dispatch nor charting is connected.")
	}
	a, err := getAgency(q.Context(), s.DB, q.agency, "")
	if err != nil {
		return nil, err
	}
	away := []string{}
	var c ChartAgency
	if s.Charts != nil {
		all, err := s.Charts.Agencies(q.Context())
		if err != nil {
			away = append(away, sentence(err.Error()))
		}
		for _, x := range all {
			if x.AgencyID == q.agency {
				c = x
			}
		}
	}
	var staff, trucks, spots []Choice
	if s.Dispatch != nil {
		d, err := s.Dispatch.Setup(q.Context(), q.agency)
		if err != nil {
			away = append(away, sentence(err.Error()))
		}
		staff, trucks, spots = d.Staff, d.Vehicles, d.Places
	}
	have := map[string]bool{}
	n, _ := nemsis.Build(a.Record, s.Now())
	n.Walk(func(x *nemsis.Node) {
		switch x.Name {
		case "dPersonnel.21", "dVehicle.01", "dVehicle.03", "dLocation.02", "dLocation.03", "dFacility.02", "dFacility.03", "dConfiguration.16":
			have[x.Name+" "+strings.ToLower(x.Text)] = true
		}
	})
	seen := func(v string, fields ...string) bool {
		return slices.ContainsFunc(fields, func(f string) bool { return have[f+" "+strings.ToLower(v)] })
	}
	people, vehicles, stations, places, calls := []any{}, []any{}, []any{}, []any{}, []any{}
	for _, p := range c.Crew {
		if seen(p.UserID, "dPersonnel.21") {
			continue
		}
		have["dPersonnel.21 "+strings.ToLower(p.UserID)] = true
		one := map[string]any{"dPersonnel.NameGroup": map[string]any{"dPersonnel.01": p.Last, "dPersonnel.02": p.First}, "dPersonnel.21": p.UserID}
		if p.StateID != "" {
			license := map[string]any{"dPersonnel.23": p.StateID, "dPersonnel.24": p.Level}
			if own, _ := a.Record["dAgency"].(map[string]any); own["dAgency.04"] != nil {
				license["dPersonnel.22"] = own["dAgency.04"]
			}
			one["dPersonnel.LicensureGroup"] = []any{license}
		}
		people = append(people, one)
	}
	for _, u := range c.Units {
		if !seen(u.CallSign, "dVehicle.03") && !seen(u.Number, "dVehicle.01") {
			vehicles = append(vehicles, map[string]any{"dVehicle.01": u.Number, "dVehicle.03": u.CallSign, "dVehicle.04": "1404001"})
			have["dVehicle.03 "+strings.ToLower(u.CallSign)] = true
		}
		if !seen(u.CallSign, "dConfiguration.16") {
			calls = append(calls, u.CallSign)
			have["dConfiguration.16 "+strings.ToLower(u.CallSign)] = true
		}
	}
	for _, p := range staff {
		if p.Kind == "dispatcher" || seen(p.ID, "dPersonnel.21") {
			continue
		}
		given, family, _ := strings.Cut(p.Name, " ")
		if i := strings.LastIndex(p.Name, " "); i > 0 {
			given, family = p.Name[:i], p.Name[i+1:]
		}
		one := map[string]any{"dPersonnel.NameGroup": map[string]any{"dPersonnel.01": family, "dPersonnel.02": given}, "dPersonnel.21": p.ID}
		if c := certs[strings.ToUpper(p.Kind)]; c != "" {
			one["dPersonnel.CertificationLevelGroup"] = []any{map[string]any{"dPersonnel.38": c}}
		}
		people = append(people, one)
	}
	for _, v := range trucks {
		if !seen(v.Name, "dVehicle.01", "dVehicle.03") {
			vehicles = append(vehicles, map[string]any{"dVehicle.01": v.Name, "dVehicle.03": v.Name, "dVehicle.04": "1404001"})
		}
		if !seen(v.Name, "dConfiguration.16") {
			calls = append(calls, v.Name)
		}
	}
	gps := func(p Choice) any {
		if p.Lat == nil || p.Lon == nil {
			return ""
		}
		return fmt.Sprintf("%.6f,%.6f", *p.Lat, *p.Lon)
	}
	for _, p := range spots {
		switch {
		case p.Kind == "base" && !seen(p.Name, "dLocation.02"):
			stations = append(stations, map[string]any{"dLocation.01": "1301005", "dLocation.02": p.Name, "dLocation.04": gps(p)})
		case facilities[p.Kind] != "" && !seen(p.Name, "dFacility.02"):
			places = append(places, map[string]any{"dFacility.01": facilities[p.Kind], "dFacility.FacilityGroup": []any{map[string]any{"dFacility.02": p.Name, "dFacility.03": p.ID, "dFacility.13": gps(p)}}})
		}
	}
	return map[string]any{"people": people, "vehicles": vehicles, "stations": stations, "facilities": places, "call_signs": calls, "away": away}, nil
}
