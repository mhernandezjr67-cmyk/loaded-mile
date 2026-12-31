package server

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// Day is everything one crew member's phone shows. The phone keeps the last
// one, so it still has the trips and addresses with no signal.
type Day struct {
	Me          *Person      `json:"me"`
	Agency      Agency       `json:"agency"`
	DispatchOK  bool         `json:"dispatch_ok"`
	Shift       *DayShift    `json:"shift"`
	Trips       []DayTrip    `json:"trips"`
	Next        []OtherShift `json:"next_shifts"`
	Open        []OtherShift `json:"open_shifts"`
	Messages    []Message    `json:"messages"`
	Emergency   *Emergency   `json:"emergency"`
	Partner     *Emergency   `json:"partner_emergency"` // someone else on the same shift called for help
	Notices     []Notice     `json:"notices"`
	CheckItems  any          `json:"check_items"`
	ChartURL    string       `json:"chart_url"`
	Book        string       `json:"book"`      // the tag of the newest book of protocols; empty while nobody knows
	ReportTo    []string     `json:"report_to"` // safety, incidents: which parts take reports
	Care        Care         `json:"care"`
	AnswerAfter int          `json:"answer_within_seconds"`
}

type DayShift struct {
	ShiftID   string     `json:"shift_id"`
	VehicleID string     `json:"vehicle_id"`
	Vehicle   string     `json:"vehicle_name"`
	Out       bool       `json:"vehicle_out"`
	Dropped   bool       `json:"dropped"`
	StartAt   time.Time  `json:"start_at"`
	EndAt     time.Time  `json:"end_at"`
	Partners  []Member   `json:"partners"`
	Odometer  *int64     `json:"odometer_tenths"`
	InAt      *time.Time `json:"in_at"`
	OutAt     *time.Time `json:"out_at"`
	CheckedBy string     `json:"checked_by"`
}

type DayTrip struct {
	TripID      string     `json:"trip_id"`
	Emergency   bool       `json:"emergency"`
	MustAnswer  bool       `json:"must_answer"`
	Level       string     `json:"level"`
	PickupAt    time.Time  `json:"pickup_at"`
	Appointment *time.Time `json:"appointment_at"`
	WillCall    bool       `json:"will_call"`
	Patient     string     `json:"patient_name"`
	Weight      *int       `json:"weight_lb"`
	Reason      string     `json:"reason"`
	Needs       string     `json:"needs"`
	Pickup      Stop       `json:"pickup"`
	Dropoff     Stop       `json:"dropoff"`
	Miles       int        `json:"miles_estimated_tenths"`
	Status      string     `json:"status"`
	Late        int        `json:"late_minutes"`
	ArriveAt    *time.Time `json:"arrive_at"`
	Steps       []Step     `json:"steps"`
	Hidden      bool       `json:"hidden"` // details come closer to the shift, and go away after the trip
}

type Stop struct {
	Name string   `json:"name"`
	Lat  *float64 `json:"lat"`
	Lon  *float64 `json:"lon"`
}

type OtherShift struct {
	ShiftID string    `json:"shift_id"`
	Vehicle string    `json:"vehicle_name"`
	Level   string    `json:"level"`
	Date    string    `json:"service_date"`
	StartAt time.Time `json:"start_at"`
	EndAt   time.Time `json:"end_at"`
	With    []Member  `json:"with"`
	Asked   string    `json:"asked"` // "", waiting, approved, declined
}

type Message struct {
	MessageID int64      `json:"message_id"`
	StaffID   string     `json:"staff_id"`
	From      string     `json:"from_name"` // empty when the crew member wrote it
	At        time.Time  `json:"at"`
	Text      string     `json:"text"`
	ReadAt    *time.Time `json:"read_at"`
}

type Emergency struct {
	EmergencyID string     `json:"emergency_id"`
	StaffID     string     `json:"staff_id"`
	Name        string     `json:"name"`
	ShiftID     string     `json:"shift_id"`
	Vehicle     string     `json:"vehicle_name"`
	At          time.Time  `json:"at"`
	ReceivedAt  time.Time  `json:"received_at"`
	Lat         *float64   `json:"lat"`
	Lon         *float64   `json:"lon"`
	AckedBy     string     `json:"acked_by"`
	AckedAt     *time.Time `json:"acked_at"`
	EndedAt     *time.Time `json:"ended_at"`
	Unanswered  bool       `json:"unanswered"`
}

type Notice struct {
	Key     string    `json:"key"`
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}

type Item struct {
	ItemID    int64           `json:"item_id"`
	AgencyID  string          `json:"agency_id"`
	Kind      string          `json:"kind"`
	Key       string          `json:"-"`
	Urgent    bool            `json:"urgent"`
	StaffID   string          `json:"staff_id"`
	ShiftID   string          `json:"shift_id"`
	VehicleID string          `json:"vehicle_id"`
	TripID    string          `json:"trip_id"`
	Message   string          `json:"message"`
	Detail    any             `json:"detail"`
	OpenedAt  time.Time       `json:"opened_at"`
	ClosedAt  *time.Time      `json:"closed_at"`
	ClosedBy  *string         `json:"closed_by"`
	Decision  *string         `json:"decision"`
	Note      *string         `json:"note"`
	Raw       json.RawMessage `json:"-"`
}

func (s *Server) emergencies(ctx context.Context, where string, args ...any) ([]Emergency, error) {
	rows, err := s.DB.Query(ctx, `SELECT emergency_id::text, agency_id, staff_id, shift_id, at, received_at, lat, lon, COALESCE(acked_by,''), acked_at, ended_at FROM crew.emergencies WHERE `+where+` ORDER BY received_at DESC LIMIT 50`, args...)
	if err != nil {
		return nil, err
	}
	now := s.Now()
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (e Emergency, err error) {
		var agency string
		err = r.Scan(&e.EmergencyID, &agency, &e.StaffID, &e.ShiftID, &e.At, &e.ReceivedAt, &e.Lat, &e.Lon, &e.AckedBy, &e.AckedAt, &e.EndedAt)
		v := s.look(agency)
		e.Name, e.Vehicle = s.name(agency, e.StaffID), v.vehicle(e.ShiftID)
		if e.AckedBy != "" {
			e.AckedBy = s.name(agency, e.AckedBy)
		}
		e.Unanswered = e.AckedAt == nil && e.EndedAt == nil && now.Sub(e.ReceivedAt) >= AnswerWithin
		return
	})
	if out == nil {
		out = []Emergency{}
	}
	return out, err
}

func (s *Server) messages(ctx context.Context, agency, staff string) ([]Message, error) {
	rows, err := s.DB.Query(ctx, `SELECT message_id, staff_id, from_desk, at, text, read_at FROM (SELECT * FROM crew.messages WHERE agency_id=$1 AND staff_id=$2 AND at>$3 ORDER BY message_id DESC LIMIT 60) q ORDER BY message_id`, agency, staff, s.Now().Add(-14*24*time.Hour))
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (m Message, err error) {
		err = r.Scan(&m.MessageID, &m.StaffID, &m.From, &m.At, &m.Text, &m.ReadAt)
		if m.From != "" {
			m.From = s.name(agency, m.From)
		}
		return
	})
	if out == nil {
		out = []Message{}
	}
	return out, err
}

// Day puts one crew member's picture together.
func (s *Server) Day(ctx context.Context, p *Person) (*Day, error) {
	v, now := s.look(p.AgencyID), s.Now()
	d := &Day{Me: p, Agency: v.Agency, DispatchOK: v.OK, Trips: []DayTrip{}, Next: []OtherShift{}, Open: []OtherShift{}, Notices: []Notice{}, CheckItems: CheckItems, ChartURL: s.ChartURL, Book: s.bookTag(p.AgencyID), ReportTo: s.reportsTo(), Care: v.Care, AnswerAfter: int(AnswerWithin.Seconds())}
	type clock struct{ in, out *time.Time }
	clocks := map[string]clock{}
	rows, err := s.DB.Query(ctx, `SELECT shift_id, in_at, out_at FROM crew.clock WHERE staff_id=$1 AND in_at>$2`, p.StaffID, now.Add(-3*24*time.Hour))
	if err != nil {
		return nil, err
	}
	var id string
	var in time.Time
	var out *time.Time
	if _, err := pgx.ForEachRow(rows, []any{&id, &in, &out}, func() error { i := in; clocks[id] = clock{&i, out}; return nil }); err != nil {
		return nil, err
	}
	asked := map[string]string{}
	rows, err = s.DB.Query(ctx, `SELECT shift_id, COALESCE(decision,'waiting') FROM crew.items WHERE agency_id=$1 AND kind='shift_request' AND staff_id=$2`, p.AgencyID, p.StaffID)
	if err != nil {
		return nil, err
	}
	var word string
	if _, err := pgx.ForEachRow(rows, []any{&id, &word}, func() error { asked[id] = word; return nil }); err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	var mine []*Unit
	for _, day := range v.dates() {
		b := v.Days[day]
		for i := range b.Units {
			u := &b.Units[i]
			if seen[u.ShiftID] || !u.EndAt.After(now) && clocks[u.ShiftID].in == nil {
				continue
			}
			seen[u.ShiftID] = true
			on := u.has(p.StaffID) || clocks[u.ShiftID].in != nil && clocks[u.ShiftID].out == nil
			if on {
				mine = append(mine, u)
			}
			o := OtherShift{u.ShiftID, u.VehicleName, u.Level, u.ServiceDate, u.StartAt, u.EndAt, u.Crew, asked[u.ShiftID]}
			if on && u.StartAt.After(now) {
				d.Next = append(d.Next, o)
			} else if !on && u.open() && u.EndAt.After(now) && !slices.ContainsFunc(mine, func(m *Unit) bool { return m.StartAt.Before(u.EndAt) && u.StartAt.Before(m.EndAt) }) {
				d.Open = append(d.Open, o)
			}
		}
	}
	d.Open = slices.DeleteFunc(d.Open, func(o OtherShift) bool {
		return slices.ContainsFunc(mine, func(m *Unit) bool { return m.StartAt.Before(o.EndAt) && o.StartAt.Before(m.EndAt) })
	})
	early := func(a, b OtherShift) int { return a.StartAt.Compare(b.StartAt) }
	slices.SortFunc(d.Next, early)
	slices.SortFunc(d.Open, early)
	slices.SortFunc(mine, func(a, b *Unit) int { return a.StartAt.Compare(b.StartAt) })

	// The shift that matters now: the one they are clocked in to, else the one going on, else the next.
	var u *Unit
	for _, m := range mine {
		if c := clocks[m.ShiftID]; c.in != nil && c.out == nil {
			u = m
		}
	}
	for _, m := range mine {
		if u == nil && clocks[m.ShiftID].out == nil && m.EndAt.After(now) {
			u = m
		}
	}
	if u != nil {
		c := clocks[u.ShiftID]
		x := &DayShift{ShiftID: u.ShiftID, VehicleID: u.VehicleID, Vehicle: u.VehicleName, Out: u.VehicleOut, Dropped: u.Status != "ready", StartAt: u.StartAt, EndAt: u.EndAt, Partners: []Member{}, InAt: c.in, OutAt: c.out}
		for _, m := range u.Crew {
			if m.StaffID != p.StaffID {
				x.Partners = append(x.Partners, m)
			}
		}
		var by *string
		if err := s.DB.QueryRow(ctx, `SELECT (SELECT odometer_tenths FROM crew.vehicles WHERE agency_id=$1 AND vehicle_id=$2), (SELECT staff_id FROM crew.checks WHERE shift_id=$3 AND vehicle_id=$2 ORDER BY at LIMIT 1)`, p.AgencyID, u.VehicleID, u.ShiftID).Scan(&x.Odometer, &by); err != nil {
			return nil, err
		}
		if by != nil {
			x.CheckedBy = s.name(p.AgencyID, *by)
		}
		d.Shift = x
		if d.Trips, err = s.dayTrips(ctx, &v, u, c.in != nil && c.out == nil || !now.Before(u.StartAt.Add(-time.Hour))); err != nil {
			return nil, err
		}
	}
	if err := s.saw(ctx, p, d.Trips); err != nil {
		return nil, err
	}
	if d.Messages, err = s.messages(ctx, p.AgencyID, p.StaffID); err != nil {
		return nil, err
	}
	if list, err := s.emergencies(ctx, `staff_id=$1 AND ended_at IS NULL AND received_at>$2`, p.StaffID, now.Add(-12*time.Hour)); err != nil {
		return nil, err
	} else if len(list) > 0 {
		d.Emergency = &list[0]
	}
	if d.Shift != nil {
		if list, err := s.emergencies(ctx, `shift_id=$1 AND staff_id<>$2 AND ended_at IS NULL AND received_at>$3`, d.Shift.ShiftID, p.StaffID, now.Add(-12*time.Hour)); err != nil {
			return nil, err
		} else if len(list) > 0 {
			d.Partner = &list[0]
		}
	}
	bad, err := s.steps(ctx, `agency_id=$1 AND staff_id=$2 AND (state='refused' OR state='held') AND taken_at>$3`, p.AgencyID, p.StaffID, now.Add(-12*time.Hour))
	if err != nil {
		return nil, err
	}
	for _, b := range bad {
		if b.State == "refused" {
			d.Notices = append(d.Notices, Notice{b.TripID + b.Step, b.At, fmt.Sprintf("Dispatch did not take %q: %s. Your time is kept, and the dispatcher can see it.", StepNames[b.Step], b.Detail)})
		} else {
			d.Notices = append(d.Notices, Notice{b.TripID + b.Step, b.At, fmt.Sprintf("%q is waiting: %s.", StepNames[b.Step], b.Detail)})
		}
	}
	return d, nil
}

func (s *Server) dayTrips(ctx context.Context, v *view, u *Unit, details bool) ([]DayTrip, error) {
	out := []DayTrip{}
	taken, err := s.steps(ctx, `agency_id=$1 AND shift_id=$2`, v.Agency.AgencyID, u.ShiftID)
	if err != nil {
		return nil, err
	}
	live, err := s.live(ctx, v.Agency.AgencyID)
	if err != nil {
		return nil, err
	}
	answered := map[string]bool{}
	rows, err := s.DB.Query(ctx, `SELECT trip_id FROM crew.calls WHERE shift_id=$1 AND acked_at IS NOT NULL`, u.ShiftID)
	if err != nil {
		return nil, err
	}
	var id string
	if _, err := pgx.ForEachRow(rows, []any{&id}, func() error { answered[id] = true; return nil }); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, day := range v.dates() {
		for _, t := range v.Days[day].Trips {
			if t.ShiftID == nil || *t.ShiftID != u.ShiftID || seen[t.TripID] || t.Status == "cancelled" {
				continue
			}
			seen[t.TripID] = true
			x := DayTrip{TripID: t.TripID, Emergency: t.Priority == "emergency", Level: t.Level, PickupAt: t.PickupAt, Appointment: t.Appointment, WillCall: t.WillCall, Status: t.Status, Late: t.LateMinutes, Miles: t.Miles, Steps: []Step{}}
			for _, k := range taken {
				if k.TripID == t.TripID {
					x.Steps = append(x.Steps, k)
				}
			}
			over := t.Status == "completed" || slices.ContainsFunc(x.Steps, func(k Step) bool { return k.Step == "completed" && k.State != "refused" })
			x.MustAnswer = x.Emergency && t.Status == "assigned" && !answered[t.TripID] && len(x.Steps) == 0
			if x.Hidden = !details || over; !x.Hidden {
				if t.PatientName != nil {
					x.Patient = *t.PatientName
				}
				x.Weight, x.Reason, x.Needs = t.Weight, t.Reason, t.WhyAmbulance
				stop := func(id, name string) Stop {
					if lat, lon, ok := v.place(id); ok {
						return Stop{name, &lat, &lon}
					}
					return Stop{name, nil, nil}
				}
				x.Pickup, x.Dropoff = stop(t.OriginID, t.OriginName), stop(t.DestID, t.DestName)
			}
			if l := live[u.ShiftID]; l != nil && l.TripID == t.TripID {
				if x.ArriveAt = l.ArriveAt; l.ArriveAt != nil {
					x.Late = l.Late
				}
			}
			out = append(out, x)
		}
	}
	rank := func(t DayTrip) int {
		if i := slices.Index(u.TripIDs, t.TripID); i >= 0 {
			return i
		}
		return 1000
	}
	slices.SortStableFunc(out, func(a, b DayTrip) int {
		if x := rank(a) - rank(b); x != 0 {
			return x
		}
		return a.PickupAt.Compare(b.PickupAt)
	})
	return out, nil
}
