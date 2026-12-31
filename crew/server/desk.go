package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

type Desk struct {
	Me          *Person     `json:"me"`
	Agency      Agency      `json:"agency"`
	Now         time.Time   `json:"now"`
	DispatchOK  bool        `json:"dispatch_ok"`
	DispatchAt  time.Time   `json:"dispatch_at"`
	Emergencies []Emergency `json:"emergencies"`
	Items       []Item      `json:"items"`
	Units       []DeskUnit  `json:"units"`
	Threads     []Thread    `json:"threads"`
	TestTexts   []TestText  `json:"test_texts"`
}

type DeskUnit struct {
	ShiftID string    `json:"shift_id"`
	Vehicle string    `json:"vehicle_name"`
	StartAt time.Time `json:"start_at"`
	EndAt   time.Time `json:"end_at"`
	Checked bool      `json:"checked"`
	Crew    []OnShift `json:"crew"`
	Live    *Live     `json:"live"`
	Doing   string    `json:"doing"`
}

type OnShift struct {
	Member
	InAt  *time.Time `json:"in_at"`
	OutAt *time.Time `json:"out_at"`
}

type Thread struct {
	StaffID  string    `json:"staff_id"`
	Name     string    `json:"name"`
	Unread   int       `json:"unread"`
	Messages []Message `json:"messages"`
}

type TestText struct {
	To   string    `json:"to_name"`
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

func (s *Server) items(ctx context.Context, q pgxQuery, where string, args ...any) ([]Item, error) {
	rows, err := q.Query(ctx, `SELECT item_id, agency_id, kind, key, urgent, staff_id, shift_id, vehicle_id, trip_id, message, detail, opened_at, closed_at, closed_by, decision, note FROM crew.items WHERE `+where+` ORDER BY closed_at IS NOT NULL, urgent DESC, opened_at LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (i Item, err error) {
		err = r.Scan(&i.ItemID, &i.AgencyID, &i.Kind, &i.Key, &i.Urgent, &i.StaffID, &i.ShiftID, &i.VehicleID, &i.TripID, &i.Message, &i.Raw, &i.OpenedAt, &i.ClosedAt, &i.ClosedBy, &i.Decision, &i.Note)
		i.Detail = i.Raw
		return
	})
	if out == nil {
		out = []Item{}
	}
	return out, err
}

type pgxQuery interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (s *Server) Desk(ctx context.Context, p *Person) (*Desk, error) {
	v, now := s.look(p.AgencyID), s.Now()
	d := &Desk{Me: p, Agency: v.Agency, Now: now, DispatchOK: v.OK, DispatchAt: v.At, Units: []DeskUnit{}, Threads: []Thread{}, TestTexts: []TestText{}}
	var err error
	if d.Emergencies, err = s.emergencies(ctx, `agency_id=$1 AND (ended_at IS NULL AND received_at>$2 OR acked_at IS NULL)`, p.AgencyID, now.Add(-12*time.Hour)); err != nil {
		return nil, err
	}
	if d.Items, err = s.items(ctx, s.DB, `agency_id=$1 AND (closed_at IS NULL OR closed_at>$2)`, p.AgencyID, now.Add(-2*time.Hour)); err != nil {
		return nil, err
	}
	live, err := s.live(ctx, p.AgencyID)
	if err != nil {
		return nil, err
	}
	type clock struct{ in, out *time.Time }
	clocks := map[string]clock{}
	checked := map[string]bool{}
	rows, err := s.DB.Query(ctx, `SELECT c.shift_id, c.staff_id, c.in_at, c.out_at, EXISTS (SELECT 1 FROM crew.checks k WHERE k.shift_id=c.shift_id) FROM crew.clock c WHERE agency_id=$1 AND in_at>$2`, p.AgencyID, now.Add(-48*time.Hour))
	if err != nil {
		return nil, err
	}
	var shift, staff string
	var in time.Time
	var out *time.Time
	var ck bool
	if _, err := pgx.ForEachRow(rows, []any{&shift, &staff, &in, &out, &ck}, func() error {
		i := in
		clocks[shift+"|"+staff], checked[shift] = clock{&i, out}, ck
		return nil
	}); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, day := range v.dates()[:min(1, len(v.Days))] {
		for _, u := range v.Days[day].Units {
			if seen[u.ShiftID] || u.Status != "ready" || now.Before(u.StartAt.Add(-time.Hour)) || now.After(u.EndAt.Add(2*time.Hour)) {
				continue
			}
			seen[u.ShiftID] = true
			x := DeskUnit{ShiftID: u.ShiftID, Vehicle: u.VehicleName, StartAt: u.StartAt, EndAt: u.EndAt, Checked: checked[u.ShiftID], Crew: []OnShift{}, Live: live[u.ShiftID], Doing: "Free"}
			for _, m := range u.Crew {
				c := clocks[u.ShiftID+"|"+m.StaffID]
				x.Crew = append(x.Crew, OnShift{m, c.in, c.out})
			}
			for _, id := range u.TripIDs {
				if t := v.trip(id); t != nil && StepNames[t.Status] != "" && t.Status != "completed" {
					to := t.OriginName
					if t.Status == "transporting" || t.Status == "arrived" {
						to = t.DestName
					}
					x.Doing = StepNames[t.Status] + ", " + to
				}
			}
			if u.VehicleOut {
				x.Doing = "Vehicle out of service"
			}
			d.Units = append(d.Units, x)
		}
	}
	rows, err = s.DB.Query(ctx, `SELECT staff_id, count(*) FILTER (WHERE from_desk='' AND read_at IS NULL) FROM crew.messages WHERE agency_id=$1 AND at>$2 GROUP BY staff_id ORDER BY max(message_id) DESC LIMIT 30`, p.AgencyID, now.Add(-48*time.Hour))
	if err != nil {
		return nil, err
	}
	var unread int
	if _, err := pgx.ForEachRow(rows, []any{&staff, &unread}, func() error {
		d.Threads = append(d.Threads, Thread{StaffID: staff, Name: s.name(p.AgencyID, staff), Unread: unread})
		return nil
	}); err != nil {
		return nil, err
	}
	for i := range d.Threads {
		if d.Threads[i].Messages, err = s.messages(ctx, p.AgencyID, d.Threads[i].StaffID); err != nil {
			return nil, err
		}
	}
	rows, err = s.DB.Query(ctx, `SELECT to_staff, at, text FROM crew.outbox WHERE agency_id=$1 ORDER BY outbox_id DESC LIMIT 20`, p.AgencyID)
	if err != nil {
		return nil, err
	}
	var words string
	_, err = pgx.ForEachRow(rows, []any{&staff, &in, &words}, func() error {
		d.TestTexts = append(d.TestTexts, TestText{s.name(p.AgencyID, staff), in, words})
		return nil
	})
	return d, err
}

// Answer stops an alarm: this dispatcher has it.
func (s *Server) Answer(ctx context.Context, p *Person, id string) error {
	t, err := s.DB.Exec(ctx, `UPDATE crew.emergencies SET acked_by=$3, acked_at=$4 WHERE emergency_id::text=$1 AND agency_id=$2 AND acked_at IS NULL`, id, p.AgencyID, p.StaffID, s.Now())
	if err == nil && t.RowsAffected() == 0 {
		return problem{409, "already_answered", "Someone already answered that, or it does not exist."}
	}
	return err
}

func (s *Server) Say(ctx context.Context, p *Person, staff, words string) error {
	if words = clip(words, 1000); words == "" {
		return problem{400, "missing", "Write a message first."}
	}
	to := s.person(p.AgencyID, staff)
	if to == nil || to.Role != "crew" {
		return problem{404, "not_found", "There is no such crew member."}
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO crew.messages (agency_id, staff_id, from_desk, at, text) VALUES ($1,$2,$3,$4,$5)`, p.AgencyID, staff, p.StaffID, s.Now(), words); err != nil {
			return err
		}
		return s.text(ctx, tx, p.AgencyID, staff, "New message from dispatch. Open the crew app.")
	})
}

func (s *Server) DeskRead(ctx context.Context, p *Person, staff string) error {
	_, err := s.DB.Exec(ctx, `UPDATE crew.messages SET read_at=$3 WHERE agency_id=$1 AND staff_id=$2 AND from_desk='' AND read_at IS NULL`, p.AgencyID, staff, s.Now())
	return err
}

// Decide closes an item. Yes on a breakdown, a sick call or a shift request
// makes the change in dispatch, under this dispatcher's own name. If dispatch
// says no, the item stays open and the dispatcher sees why.
func (s *Server) Decide(ctx context.Context, p *Person, id int64, yes bool, note string) error {
	list, err := s.items(ctx, s.DB, `item_id=$1 AND agency_id=$2`, id, p.AgencyID)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return problem{404, "not_found", "There is no such item."}
	}
	i := list[0]
	if i.ClosedAt != nil {
		return problem{409, "already_decided", "Someone already decided that."}
	}
	v := s.look(p.AgencyID)
	word, tell := "seen", ""
	var do func() error
	switch i.Kind {
	case "breakdown", "check":
		word = "left in service"
		if yes {
			word = "taken out of service"
			var b breakdownBody
			if i.Kind == "breakdown" {
				if err := json.Unmarshal(i.Raw, &b); err != nil {
					return err
				}
			} else {
				b.What = "Vehicle check: see the crew desk"
			}
			do = func() error {
				return s.Dispatch.call(ctx, "POST", at(p.AgencyID, "/vehicles/"+i.VehicleID+"/status"), p.StaffID, map[string]any{"status": "out_of_service", "note": b.What, "odometer_tenths": b.Odometer, "lat": b.Lat, "lon": b.Lon}, nil)
			}
			tell = v.vehicle(i.ShiftID) + " is out of service. Dispatch is arranging what comes next."
		}
	case "sick":
		word = "still on the shift"
		tell = "Dispatch has not taken you off the shift. Please call them."
		if u := v.unit(i.ShiftID); yes && (u == nil || !u.EndAt.After(s.Now())) {
			return problem{409, "shift_over", "That shift is already over, so there is nobody to take off it."}
		}
		if yes {
			word, tell = "taken off the shift", "You are off the shift. Get well soon."
			do = func() error {
				return s.Dispatch.call(ctx, "POST", at(p.AgencyID, "/shifts/"+i.ShiftID+"/crew"), p.StaffID, map[string]any{"off_staff_id": i.StaffID, "on_staff_id": "", "reason": "Called in, cannot work"}, nil)
			}
		}
	case "shift_request":
		word, tell = "declined", "Your request for an open shift was declined."
		if yes {
			word, tell = "approved", "You have the open shift you asked for."
			do = func() error {
				u := v.unit(i.ShiftID)
				if u == nil || !u.open() || !u.EndAt.After(s.Now()) {
					return problem{409, "not_open", "That shift is no longer open."}
				}
				return s.Dispatch.call(ctx, "POST", at(p.AgencyID, "/shifts/"+i.ShiftID+"/crew"), p.StaffID, map[string]any{"off_staff_id": "", "on_staff_id": i.StaffID, "reason": "Asked for the open shift"}, nil)
			}
		}
	}
	if do != nil {
		err := do()
		if r := refused(err); r != nil {
			// Doing it twice is harmless: the person is already off, or already on.
			if !(i.Kind == "sick" && r.Code == "not_found") && !(i.Kind == "shift_request" && slices.Contains([]string{"crew_busy", "already_exists"}, r.Code) && v.unit(i.ShiftID).has(i.StaffID)) {
				return problem{409, r.Code, "Dispatch said no: " + r.Message}
			}
		} else if err != nil {
			var q problem
			if errors.As(err, &q) {
				return q
			}
			return problem{502, "dispatch_away", "Dispatch cannot be reached. Nothing was changed. Try again."}
		}
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		t, err := tx.Exec(ctx, `UPDATE crew.items SET closed_at=$2, closed_by=$3, decision=$4, note=$5 WHERE item_id=$1 AND closed_at IS NULL`, id, s.Now(), p.StaffID, word, clip(note, 500))
		if err != nil || t.RowsAffected() == 0 {
			return err
		}
		if tell != "" && i.StaffID != "" {
			if _, err := tx.Exec(ctx, `INSERT INTO crew.messages (agency_id, staff_id, from_desk, at, text) VALUES ($1,$2,$3,$4,$5)`, p.AgencyID, i.StaffID, p.StaffID, s.Now(), tell); err != nil {
				return err
			}
			return s.text(ctx, tx, p.AgencyID, i.StaffID, "New message from dispatch. Open the crew app.")
		}
		return nil
	})
	s.mu.Lock()
	if x := s.view[p.AgencyID]; x != nil {
		clear(x.asked) // ask dispatch again at once
	}
	s.mu.Unlock()
	s.kick()
	return err
}

// Hours lists time worked, from the crews' own clocks.
func (s *Server) Hours(ctx context.Context, agency, from, to string) (any, error) {
	v := s.look(agency)
	a, err1 := time.ParseInLocation(time.DateOnly, from, v.loc)
	b, err2 := time.ParseInLocation(time.DateOnly, to, v.loc)
	if err1 != nil || err2 != nil || b.Before(a) {
		return nil, problem{400, "bad_date", "from and to are dates such as 2026-12-31."}
	}
	rows, err := s.DB.Query(ctx, `SELECT staff_id, shift_id, in_at, out_at FROM crew.clock WHERE agency_id=$1 AND in_at>=$2 AND in_at<$3 ORDER BY in_at, staff_id`, agency, a, b.AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	var staff, shift string
	var in time.Time
	var off *time.Time
	_, err = pgx.ForEachRow(rows, []any{&staff, &shift, &in, &off}, func() error {
		x := map[string]any{"staff_id": staff, "name": s.name(agency, staff), "shift_id": shift, "in_at": in.In(v.loc), "out_at": nil, "minutes": nil}
		if off != nil {
			x["out_at"], x["minutes"] = off.In(v.loc), int(off.Sub(in).Minutes())
		}
		out = append(out, x)
		return nil
	})
	return map[string]any{"agency_id": agency, "from": from, "to": to, "hours": out}, err
}

// Times gives the crew's own times and readings for a trip, for anyone who
// needs the real times and not when dispatch heard of them.
func (s *Server) Times(ctx context.Context, agency, trip string) (any, error) {
	list, err := s.steps(ctx, `agency_id=$1 AND trip_id=$2`, agency, trip)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, problem{404, "not_found", "No crew has reported a step on that trip."}
	}
	v := s.look(agency)
	for i := range list {
		list[i].At = list[i].At.In(v.loc)
	}
	return map[string]any{"agency_id": agency, "trip_id": trip, "steps": list}, nil
}
