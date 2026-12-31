package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/quality/measure"
	"loadedmile/state/nemsis"
	"loadedmile/state/site"
)

// Part is another part of Loaded Mile, asked with a key both know.
type Part struct {
	Name, URL, Key string
	HTTP           *http.Client
}

func (p *Part) call(ctx context.Context, method, path, user string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	r, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(p.URL, "/")+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("X-User-Id", cmp.Or(user, "fleet"))
	if p.Key != "" {
		r.SetBasicAuth("fleet", p.Key)
	}
	h := p.HTTP
	if h == nil {
		h = http.DefaultClient
	}
	res, err := h.Do(r)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return fmt.Errorf("%s does not answer: %w", p.Name, err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("%s: %w", p.Name, err)
	}
	if res.StatusCode != 200 {
		return fmt.Errorf("%s answered with status %d: %s", p.Name, res.StatusCode, clip(string(b), 200))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(site.Clean(b), out)
}

// Work asks the other parts for news, and tells dispatch what it has not heard. It is
// called again and again.
func (s *Server) Work(ctx context.Context) error {
	s.tick.Lock()
	defer s.tick.Unlock()
	var errs []error
	if s.Dispatch != nil {
		errs = append(errs, s.fromDispatch(ctx))
	}
	if s.Crews != nil {
		errs = append(errs, s.fromCrews(ctx))
	}
	if s.Charts != nil {
		errs = append(errs, s.fromCharts(ctx))
	}
	err := errors.Join(errs...)
	said := ""
	if err != nil {
		said = err.Error()
	}
	_, e := s.DB.Exec(ctx, `UPDATE fleet.agencies SET trouble=$1 WHERE trouble<>$1`, clip(said, 1000))
	return errors.Join(err, e)
}

type dispatchVehicle struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Level  string `json:"kind"`
	Status string `json:"status"`
	Note   string `json:"note"`
}

func (s *Server) fromDispatch(ctx context.Context) error {
	var all struct {
		Agencies []struct {
			AgencyID string `json:"agency_id"`
			Name     string `json:"name"`
		} `json:"agencies"`
	}
	if err := s.Dispatch.call(ctx, "GET", "/api/agencies", "", nil, &all); err != nil {
		return err
	}
	var errs []error
	for _, a := range all.Agencies {
		if err := s.AddAgency(ctx, a.AgencyID, a.Name); err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, s.agencyVehicles(ctx, a.AgencyID))
	}
	return errors.Join(errs...)
}

// Dispatcher is a person dispatch takes a change from.
type Dispatcher struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func (s *Server) agencyVehicles(ctx context.Context, agency string) error {
	var setup struct {
		Vehicles []dispatchVehicle `json:"vehicles"`
		Staff    []Dispatcher      `json:"staff"`
	}
	path := "/api/agencies/" + url.PathEscape(agency)
	if err := s.Dispatch.call(ctx, "GET", path+"/setup?patients=no", "", nil, &setup); err != nil {
		return err
	}
	people := slices.DeleteFunc(setup.Staff, func(p Dispatcher) bool { return p.Kind != "dispatcher" })
	slices.SortFunc(people, func(a, b Dispatcher) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	if people == nil {
		people = []Dispatcher{}
	}
	b, err := json.Marshal(people)
	if err != nil {
		return err
	}
	if _, err := s.DB.Exec(ctx, `UPDATE fleet.agencies SET dispatchers=$2 WHERE agency_id=$1 AND dispatchers<>$2::jsonb`, agency, b); err != nil {
		return err
	}
	// First what dispatch has not heard, so that its old word does not undo it.
	told, sayErr := s.tell(ctx, agency, path, people)
	if told {
		setup.Vehicles = nil
		if err := s.Dispatch.call(ctx, "GET", path+"/setup?patients=no", "", nil, &setup); err != nil {
			return errors.Join(sayErr, err)
		}
	}
	return errors.Join(sayErr, s.adoptVehicles(ctx, agency, setup.Vehicles))
}

// tell gives dispatch the changes made here. Dispatch takes one only from a dispatcher:
// the person who made it, when they are one, or the one chosen in the settings, with the
// person's name in the note.
func (s *Server) tell(ctx context.Context, agency, path string, people []Dispatcher) (told bool, err error) {
	waiting, err := s.vehicles(ctx, s.DB, `agency_id=$1 AND to_say`, agency)
	if err != nil || len(waiting) == 0 || s.Trial {
		return false, err
	}
	set, _, err := s.settings(ctx, s.DB, agency)
	if err != nil {
		return false, err
	}
	is := func(id string) bool {
		return slices.ContainsFunc(people, func(p Dispatcher) bool { return p.ID == id })
	}
	for _, v := range waiting {
		as, note := v.StatusBy, v.StatusNote
		if !is(as) {
			if as = set.TellAs; !is(as) {
				return told, fmt.Errorf("dispatch was not told about %s, because it takes a change only from a dispatcher. Choose one under Setup, Warnings", v.Name)
			}
			note = clip(note, 200) + " (from the vehicle program, by " + v.StatusBy + ")"
		}
		in := map[string]any{"status": v.Status}
		if v.Status == "out_of_service" {
			in = map[string]any{"status": v.Status, "note": note, "back_at": nil, "odometer_tenths": nil, "lat": nil, "lon": nil}
		}
		if err := s.Dispatch.call(ctx, "POST", path+"/vehicles/"+url.PathEscape(v.VehicleID)+"/status", as, in, nil); err != nil {
			return told, err
		}
		told = true
		if _, err := s.DB.Exec(ctx, `UPDATE fleet.vehicles SET to_say=false WHERE vehicle_id=$1 AND status=$2 AND status_note=$3`, v.VehicleID, v.Status, v.StatusNote); err != nil {
			return told, err
		}
	}
	return told, nil
}

func (s *Server) adoptVehicles(ctx context.Context, agency string, vehicles []dispatchVehicle) error {
	return s.do(ctx, agency, "", "", "", "", func(tx pgx.Tx) error {
		ids := []string{}
		for _, d := range vehicles {
			ids = append(ids, d.ID)
			if d.Status != "out_of_service" {
				d.Status = "in_service"
			}
			got, err := tx.Exec(ctx, `INSERT INTO fleet.vehicles (vehicle_id, agency_id, name, level, in_dispatch, status, status_note, status_at, status_by) VALUES ($1,$2,$3,$4,true,$5,$6,$7,'dispatch') ON CONFLICT DO NOTHING`, d.ID, agency, d.Name, d.Level, d.Status, d.Note, s.Now())
			if err != nil {
				return err
			}
			if err := s.place(ctx, tx, agency, d.ID, d.Name); err != nil {
				return err
			}
			if got.RowsAffected() > 0 {
				if d.Status == "out_of_service" {
					if err := s.event(ctx, tx, agency, "dispatch", d.Status, d.ID, d.Note); err != nil {
						return err
					}
				}
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE fleet.vehicles SET name=$2, level=$3, in_dispatch=true, active=true WHERE vehicle_id=$1 AND (name<>$2 OR level<>$3 OR NOT in_dispatch OR NOT active)`, d.ID, d.Name, d.Level); err != nil {
				return err
			}
			// A dispatcher changed it on their own board.
			var changed bool
			err = tx.QueryRow(ctx, `UPDATE fleet.vehicles SET status=$2, status_note=$3, status_at=$4, status_by='dispatch' WHERE vehicle_id=$1 AND NOT to_say AND status<>$2 RETURNING true`, d.ID, d.Status, d.Note, s.Now()).Scan(&changed)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if err := s.event(ctx, tx, agency, "dispatch", d.Status, d.ID, d.Note); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE fleet.vehicles SET active=false, in_dispatch=false WHERE agency_id=$1 AND in_dispatch AND NOT vehicle_id=ANY($2)`, agency, ids); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE fleet.agencies SET dispatch_at=$2 WHERE agency_id=$1`, agency, s.Now())
		return err
	})
}

// Note is a check or a breakdown from the crews' phones.
type Note struct {
	Seq       int64       `json:"seq"`
	NoteID    string      `json:"note_id"`
	Kind      string      `json:"kind"`
	AgencyID  string      `json:"agency_id"`
	VehicleID string      `json:"vehicle_id"`
	StaffID   string      `json:"staff_id"`
	At        time.Time   `json:"at"`
	Odometer  *int64      `json:"odometer_tenths"`
	Items     []CheckItem `json:"items"`
	What      string      `json:"what"`
	CanDrive  bool        `json:"can_drive"`
}

// CheckItem is one line of a daily check.
type CheckItem struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Must  bool   `json:"must"`  // unsafe to drive without it
	State string `json:"state"` // ok, problem or not_fitted
	Note  string `json:"note"`
}

func (s *Server) fromCrews(ctx context.Context) error {
	for {
		var after int64
		if err := s.DB.QueryRow(ctx, `SELECT coalesce((SELECT n FROM fleet.marks WHERE what='crew'),0)`).Scan(&after); err != nil {
			return err
		}
		var out struct {
			Notes     []Note `json:"notes"`
			Odometers []struct {
				AgencyID  string    `json:"agency_id"`
				VehicleID string    `json:"vehicle_id"`
				Odometer  int64     `json:"odometer_tenths"`
				At        time.Time `json:"at"`
			} `json:"odometers"`
		}
		if err := s.Crews.call(ctx, "GET", fmt.Sprintf("/api/v1/vehicle-log?after=%d", after), "", nil, &out); err != nil {
			return err
		}
		for _, n := range out.Notes {
			if err := s.TakeNote(ctx, n); err != nil {
				return err
			}
			if _, err := s.DB.Exec(ctx, `INSERT INTO fleet.marks VALUES ('crew',$1) ON CONFLICT (what) DO UPDATE SET n=EXCLUDED.n`, n.Seq); err != nil {
				return err
			}
		}
		if len(out.Notes) >= 500 {
			continue
		}
		for _, o := range out.Odometers {
			err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
				var there bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM fleet.vehicles WHERE vehicle_id=$1 AND agency_id=$2)`, o.VehicleID, o.AgencyID).Scan(&there); err != nil || !there {
					return err
				}
				_, err := s.Read(ctx, tx, o.VehicleID, o.At, o.Odometer, "crew")
				return err
			})
			if err != nil {
				return err
			}
		}
		return nil
	}
}

// TakeNote turns one check or breakdown into faults. Each is taken once.
func (s *Server) TakeNote(ctx context.Context, n Note) error {
	err := s.do(ctx, n.AgencyID, "crew", "", "", "", func(tx pgx.Tx) error {
		if _, err := s.vehicle(ctx, tx, n.AgencyID, n.VehicleID); err != nil {
			return err
		}
		b, err := json.Marshal(n)
		if err != nil {
			return err
		}
		problems := 0
		for _, i := range n.Items {
			if i.State == "problem" {
				problems++
			}
		}
		if n.Kind == "breakdown" {
			problems = 1
		}
		got, err := tx.Exec(ctx, `INSERT INTO fleet.reports VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`, n.NoteID, n.AgencyID, n.VehicleID, n.Kind, n.StaffID, n.At, problems, b)
		if err != nil || got.RowsAffected() == 0 {
			return err
		}
		if n.Odometer != nil {
			if _, err := s.Read(ctx, tx, n.VehicleID, n.At, *n.Odometer, n.Kind); err != nil {
				return err
			}
		}
		if n.Kind == "breakdown" {
			_, err := s.fault(ctx, tx, n.AgencyID, n.VehicleID, "breakdown:"+strings.ToLower(clip(n.What, 100)), clip("Breakdown: "+n.What, 300), "", !n.CanDrive, n.At, n.StaffID)
			return err
		}
		for _, i := range n.Items {
			switch i.State {
			case "problem":
				if _, err := s.fault(ctx, tx, n.AgencyID, n.VehicleID, i.Key, i.Label, clip(i.Note, 300), i.Must, n.At, n.StaffID); err != nil {
					return err
				}
			case "ok": // it does not close the fault: only a repair or a person does
				if _, err := tx.Exec(ctx, `UPDATE fleet.faults SET ok_since=coalesce(ok_since,$3) WHERE vehicle_id=$1 AND key=$2 AND status='open' AND last_at<$3`, n.VehicleID, i.Key, n.At); err != nil {
					return err
				}
			}
		}
		return nil
	})
	var bad *Refusal
	if errors.As(err, &bad) { // a vehicle or agency this program does not know: nothing to keep it on
		s.Log("a %s of %s was left out: %v", n.Kind, n.VehicleID, err)
		return nil
	}
	return err
}

// fromCharts reads finished charts and books what they used.
func (s *Server) fromCharts(ctx context.Context) error {
	all, err := s.Charts.Agencies(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range all {
		if err := s.AddAgency(ctx, a.AgencyID, a.Name); err != nil {
			errs = append(errs, err)
			continue
		}
		var seq int64
		if err := s.DB.QueryRow(ctx, `SELECT chart_seq FROM fleet.agencies WHERE agency_id=$1`, a.AgencyID).Scan(&seq); err != nil {
			errs = append(errs, err)
			continue
		}
		rows, err := s.Charts.After(ctx, a.AgencyID, seq)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, r := range rows {
			b, err := s.Charts.File(ctx, a.AgencyID, r.TripID)
			if err == nil {
				err = s.TakeChart(ctx, a.AgencyID, r.TripID, b)
			}
			if err == nil {
				_, err = s.DB.Exec(ctx, `UPDATE fleet.agencies SET chart_seq=greatest(chart_seq,$2), charts_at=$3 WHERE agency_id=$1`, a.AgencyID, r.LastSeq, s.Now())
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("chart %s: %w", r.TripID, err))
				break
			}
		}
	}
	return errors.Join(errs...)
}

// TakeChart books the supplies one finished chart used. Only codes, the unit and the day
// are looked at; nothing about the patient is kept.
func (s *Server) TakeChart(ctx context.Context, agency, trip string, file []byte) error {
	top, err := nemsis.Read(bytes.NewReader(file))
	if err != nil {
		s.Log("the chart of %s could not be read: %v", trip, err)
		return nil
	}
	list := measure.Read(top)
	if len(list) != 1 {
		return nil
	}
	f := list[0]
	items, err := s.items(ctx, s.DB, agency)
	if err != nil {
		return err
	}
	by := map[string]string{}
	for _, i := range items {
		if i.Active {
			for _, c := range i.Codes {
				by[c] = i.ItemID
			}
		}
	}
	uses := map[string]int64{}
	last := f.Start
	for _, m := range f.Meds {
		if id := by[m.Code]; id != "" && !m.Before {
			uses[id]++
			if m.At.After(last) {
				last = m.At
			}
		}
	}
	for _, p := range f.Procs {
		if id := by[p.Code]; id != "" && !p.Before {
			n := int64(1)
			if p.Attempts != nil && *p.Attempts >= 1 { // each try opens a new one
				n = min(int64(*p.Attempts), 10)
			}
			uses[id] += n
			if p.At.After(last) {
				last = p.At
			}
		}
	}
	vs, err := s.vehicles(ctx, s.DB, `agency_id=$1`, agency)
	if err != nil {
		return err
	}
	unit := strings.ToLower(strings.TrimSpace(f.Unit))
	i := slices.IndexFunc(vs, func(v Vehicle) bool { return v.CallSign != "" && strings.ToLower(v.CallSign) == unit })
	if i < 0 {
		i = slices.IndexFunc(vs, func(v Vehicle) bool { return strings.ToLower(v.Name) == unit })
	}
	if i < 0 {
		if len(uses) > 0 {
			return s.event(ctx, s.DB, agency, "chart", "unknown_unit", "", fmt.Sprintf("Trip %s says %q, and no vehicle has that call sign.", trip, f.Unit))
		}
		return nil
	}
	places, err := s.places(ctx, s.DB, agency)
	if err != nil {
		return err
	}
	p := slices.IndexFunc(places, func(p Place) bool { return p.VehicleID == vs[i].VehicleID })
	if p < 0 {
		return nil
	}
	if last.IsZero() {
		last = s.Now()
	}
	return s.Use(ctx, agency, trip, places[p].PlaceID, last, uses)
}

// soon asks for a round now, so that dispatch hears of a change within a moment.
func (s *Server) soon() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run works until the program ends.
func (s *Server) Run(ctx context.Context, every time.Duration) {
	said, soon := "", 2*time.Second // the parts start together, so the first tries may come too early
	for {
		err := s.Work(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil && err.Error() != said {
			said = err.Error()
			s.Log("%v", err)
		} else if err == nil {
			said = ""
		}
		wait := every
		if err != nil && soon < every {
			wait, soon = soon, 2*soon
		} else if err == nil {
			soon = 2 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-time.After(wait):
		}
	}
}
