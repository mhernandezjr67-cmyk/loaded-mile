package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/fleet/plan"
)

// Fault is one thing that is wrong with a vehicle.
type Fault struct {
	FaultID    string     `json:"fault_id" db:"fault_id"`
	VehicleID  string     `json:"vehicle_id" db:"vehicle_id"`
	Key        string     `json:"key" db:"key"`
	Label      string     `json:"label" db:"label"`
	Note       string     `json:"note" db:"note"`
	Must       bool       `json:"unsafe" db:"must"`
	FirstAt    time.Time  `json:"first_at" db:"first_at"`
	LastAt     time.Time  `json:"last_at" db:"last_at"`
	Times      int        `json:"times" db:"times"`
	ReportedBy string     `json:"reported_by" db:"reported_by"`
	OKSince    *time.Time `json:"ok_since" db:"ok_since"`
	Status     string     `json:"status" db:"status"`
	WorkID     *string    `json:"work_id" db:"work_id"`
	ClosedAt   *time.Time `json:"closed_at" db:"closed_at"`
	ClosedBy   string     `json:"closed_by" db:"closed_by"`
	ClosedNote string     `json:"closed_note" db:"closed_note"`
	Again      string     `json:"again" db:"again"`
}

const faultCols = `fault_id, vehicle_id, key, label, note, must, first_at, last_at, times, reported_by, ok_since, status, work_id, closed_at, closed_by, closed_note, again`

func (s *Server) faults(ctx context.Context, q db, where string, a ...any) ([]Fault, error) {
	rows, err := q.Query(ctx, `SELECT `+faultCols+` FROM fleet.faults WHERE `+where+` ORDER BY status<>'open', must DESC, first_at DESC, fault_id LIMIT 500`, a...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[Fault])
}

// fault keeps one report of something wrong. The same thing reported again joins the
// open fault, so that ten crews saying it is one line and not ten.
func (s *Server) fault(ctx context.Context, tx pgx.Tx, agency, vehicle, key, label, note string, must bool, at time.Time, by string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `UPDATE fleet.faults SET times=times+1, last_at=greatest(last_at,$3), first_at=least(first_at,$3), must=must OR $4, ok_since=NULL, note=CASE WHEN $5='' OR position($5 in note)>0 THEN note WHEN note='' THEN $5 ELSE left(note||'; '||$5, 1000) END WHERE vehicle_id=$1 AND key=$2 AND status='open' RETURNING fault_id`, vehicle, key, at, must, note).Scan(&id)
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	set, _, err := s.settings(ctx, tx, agency)
	if err != nil {
		return "", err
	}
	id = newID("FLT")
	_, err = tx.Exec(ctx, `INSERT INTO fleet.faults (fault_id, agency_id, vehicle_id, key, label, note, must, first_at, last_at, reported_by, status, again)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8,$9,'open', coalesce((SELECT fault_id FROM fleet.faults WHERE vehicle_id=$3 AND key=$4 AND status='fixed' AND closed_at<=$8 AND closed_at>$10 AND key NOT IN ('hand','breakdown') ORDER BY closed_at DESC LIMIT 1),''))`,
		id, agency, vehicle, key, label, note, must, at, by, at.AddDate(0, 0, -int(set.AgainDays)))
	return id, err
}

// NewFault is a person saying that something is wrong.
func (s *Server) NewFault(ctx context.Context, agency, who, vehicle, what string, must bool) (id string, err error) {
	what = clip(what, 300)
	if what == "" {
		return "", no(400, "no_words", "Say what is wrong.")
	}
	return id, s.do(ctx, agency, who, "fault", vehicle, what, func(tx pgx.Tx) error {
		if _, err := s.vehicle(ctx, tx, agency, vehicle); err != nil {
			return err
		}
		id, err = s.fault(ctx, tx, agency, vehicle, "hand:"+strings.ToLower(what), what, "", must, s.Now(), who)
		return err
	})
}

// Dismiss closes a fault that was none, with a reason.
func (s *Server) Dismiss(ctx context.Context, agency, who, fault, note string) error {
	note = clip(note, 300)
	if note == "" {
		return no(400, "no_note", "Say in a few words how you know that nothing is wrong.")
	}
	var vehicle string
	return s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		var label string
		err := tx.QueryRow(ctx, `UPDATE fleet.faults SET status='no_fault', closed_at=$3, closed_by=$4, closed_note=$5, work_id=NULL WHERE agency_id=$1 AND fault_id=$2 AND status='open' RETURNING vehicle_id, label`, agency, fault, s.Now(), who, note).Scan(&vehicle, &label)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(409, "closed", "This fault is closed already.")
		}
		if err != nil {
			return err
		}
		return s.event(ctx, tx, agency, who, "no_fault", vehicle, label+": "+note)
	})
}

// Service is something done by miles or by date.
type Service struct {
	ServiceID  string   `json:"service_id" db:"service_id"`
	Name       string   `json:"name" db:"name"`
	EveryMiles int64    `json:"every_miles" db:"every_miles"`
	EveryDays  int64    `json:"every_days" db:"every_days"`
	WarnMiles  int64    `json:"warn_miles" db:"warn_miles"`
	WarnDays   int64    `json:"warn_days" db:"warn_days"`
	Vehicles   []string `json:"vehicles" db:"vehicles"`
	Active     bool     `json:"active" db:"active"`
}

func (s *Server) services(ctx context.Context, q db, agency string) ([]Service, error) {
	rows, err := q.Query(ctx, `SELECT service_id, name, every_miles, every_days, warn_miles, warn_days, vehicles, active FROM fleet.services WHERE agency_id=$1 ORDER BY active DESC, name, service_id`, agency)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[Service])
}

// SaveService adds or changes one.
func (s *Server) SaveService(ctx context.Context, agency, who string, v Service) (string, error) {
	v.Name = clip(v.Name, 100)
	if v.Name == "" {
		return "", no(400, "no_name", "The service needs a name.")
	}
	if v.EveryMiles < 0 || v.EveryMiles > 1_000_000 || v.EveryDays < 0 || v.EveryDays > 7300 || v.EveryMiles == 0 && v.EveryDays == 0 {
		return "", no(400, "bad_every", "Say after how many miles, how many days, or both.")
	}
	if v.WarnMiles < 0 || v.WarnDays < 0 || v.EveryMiles > 0 && v.WarnMiles >= v.EveryMiles || v.EveryDays > 0 && v.WarnDays >= v.EveryDays {
		return "", no(400, "bad_warn", "The warning has to come later than the service before it.")
	}
	if v.Vehicles == nil {
		v.Vehicles = []string{}
	}
	id := v.ServiceID
	return id, s.do(ctx, agency, who, "service_saved", "", v.Name, func(tx pgx.Tx) error {
		if id == "" {
			id = newID("SRV")
			_, err := tx.Exec(ctx, `INSERT INTO fleet.services (service_id, agency_id, name, every_miles, every_days, warn_miles, warn_days, vehicles, added_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, id, agency, v.Name, v.EveryMiles, v.EveryDays, v.WarnMiles, v.WarnDays, v.Vehicles, s.Now())
			return err
		}
		got, err := tx.Exec(ctx, `UPDATE fleet.services SET name=$3, every_miles=$4, every_days=$5, warn_miles=$6, warn_days=$7, vehicles=$8, active=$9 WHERE agency_id=$1 AND service_id=$2`, agency, id, v.Name, v.EveryMiles, v.EveryDays, v.WarnMiles, v.WarnDays, v.Vehicles, v.Active)
		if err == nil && got.RowsAffected() == 0 {
			return no(404, "no_service", "There is no such service.")
		}
		return err
	})
}

// DueLine is one service on one vehicle.
type DueLine struct {
	ServiceID string `json:"service_id"`
	VehicleID string `json:"vehicle_id"`
	Name      string `json:"name"`
	State     string `json:"state"` // late, soon, ok
	LastOn    string `json:"last_on"`
	LastAt    *int64 `json:"last_odometer_tenths"`
	Never     bool   `json:"never"` // not done since this program knows the vehicle and the service; counted from then
	DueAt     *int64 `json:"due_odometer_tenths"`
	Left      *int64 `json:"left_tenths"`
	DueOn     string `json:"due_on"`
	Days      *int64 `json:"days_left"`
	Expected  string `json:"expected_on"`
}

// due works out every service of an agency's vehicles. only limits it to one vehicle.
func (s *Server) due(ctx context.Context, agency, only string) ([]DueLine, error) {
	vs, err := s.vehicles(ctx, s.DB, `agency_id=$1 AND active AND ($2='' OR vehicle_id=$2)`, agency, only)
	if err != nil {
		return nil, err
	}
	list, err := s.services(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT ON (d.vehicle_id, d.service_id) d.vehicle_id, d.service_id, d.on_date, d.odometer_tenths FROM fleet.done d JOIN fleet.vehicles v USING (vehicle_id) WHERE v.agency_id=$1 ORDER BY d.vehicle_id, d.service_id, d.on_date DESC, d.odometer_tenths DESC`, agency)
	if err != nil {
		return nil, err
	}
	type key struct{ v, s string }
	type last struct {
		on time.Time
		at int64
	}
	done := map[key]last{}
	var k key
	var l last
	if _, err := pgx.ForEachRow(rows, []any{&k.v, &k.s, &l.on, &l.at}, func() error { done[k] = l; return nil }); err != nil {
		return nil, err
	}
	// One that was never done counts from the day this program knew both the service and
	// the vehicle, so that a new kind of service is not late on its first day.
	rows, err = s.DB.Query(ctx, `SELECT v.vehicle_id, s.service_id, greatest(v.start_at, s.added_at), coalesce((SELECT r.odometer_tenths FROM fleet.readings r WHERE r.vehicle_id=v.vehicle_id AND r.doubt='' AND r.at<=s.added_at ORDER BY r.at DESC, r.reading_id DESC LIMIT 1), v.start_tenths)
		FROM fleet.vehicles v JOIN fleet.services s USING (agency_id) WHERE v.agency_id=$1 AND v.active AND s.active AND v.start_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM fleet.done d WHERE d.vehicle_id=v.vehicle_id AND d.service_id=s.service_id)`, agency)
	if err != nil {
		return nil, err
	}
	since := map[key]last{}
	if _, err := pgx.ForEachRow(rows, []any{&k.v, &k.s, &l.on, &l.at}, func() error { since[k] = last{l.on.In(s.Zone), l.at}; return nil }); err != nil {
		return nil, err
	}
	speed, err := s.speeds(ctx, agency)
	if err != nil {
		return nil, err
	}
	today := s.today()
	out := []DueLine{}
	for _, v := range vs {
		for _, x := range list {
			if !x.Active || len(x.Vehicles) > 0 && !slices.Contains(x.Vehicles, v.VehicleID) {
				continue
			}
			line := DueLine{ServiceID: x.ServiceID, VehicleID: v.VehicleID, Name: x.Name, State: "ok"}
			l, ok := done[key{v.VehicleID, x.ServiceID}]
			if !ok {
				line.Never = true
				if l, ok = since[key{v.VehicleID, x.ServiceID}]; !ok {
					out = append(out, line) // no reading yet, so there is nothing to count from
					continue
				}
			} else {
				line.LastOn, line.LastAt = l.on.Format(isoDay), &l.at
			}
			now := l.at
			if v.Odometer != nil {
				now = max(now, *v.Odometer)
			}
			d := plan.Next(plan.Service{EveryMiles: x.EveryMiles, EveryDays: x.EveryDays, WarnMiles: x.WarnMiles, WarnDays: x.WarnDays}, l.on, l.at, now, speed[v.VehicleID], today)
			line.State, line.DueAt, line.Left, line.Days = d.State, d.AtTenths, d.Left, d.Days
			if d.On != nil {
				line.DueOn = d.On.Format(isoDay)
			}
			if d.Expected != nil {
				line.Expected = d.Expected.Format(isoDay)
			}
			out = append(out, line)
		}
	}
	rank := map[string]int{"late": 0, "soon": 1, "ok": 2}
	slices.SortStableFunc(out, func(a, b DueLine) int {
		return cmp.Or(rank[a.State]-rank[b.State], cmp.Compare(cmp.Or(a.Expected, "9"), cmp.Or(b.Expected, "9")))
	})
	return out, nil
}

// speeds gives each vehicle's tenths of a mile a day.
func (s *Server) speeds(ctx context.Context, agency string) (map[string]float64, error) {
	now := s.Now()
	rows, err := s.DB.Query(ctx, `SELECT r.vehicle_id, r.at, r.odometer_tenths FROM fleet.readings r JOIN fleet.vehicles v USING (vehicle_id) WHERE v.agency_id=$1 AND r.doubt='' AND r.at>$2`, agency, now.AddDate(0, 0, -91))
	if err != nil {
		return nil, err
	}
	by := map[string][]plan.Reading{}
	var id string
	var r plan.Reading
	if _, err := pgx.ForEachRow(rows, []any{&id, &r.At, &r.Tenths}, func() error { by[id] = append(by[id], r); return nil }); err != nil {
		return nil, err
	}
	out := map[string]float64{}
	for id, l := range by {
		out[id] = plan.PerDay(l, now)
	}
	return out, nil
}

// LogDone writes down a service that was done, also one from before this program.
func (s *Server) LogDone(ctx context.Context, agency, who, vehicle, service, onDate string, tenths int64) error {
	d, err := date(onDate)
	if err != nil {
		return err
	}
	return s.do(ctx, agency, who, "service_done", vehicle, service+" on "+onDate, func(tx pgx.Tx) error {
		v, err := s.vehicle(ctx, tx, agency, vehicle)
		if err != nil {
			return err
		}
		return s.logDone(ctx, tx, agency, who, v, service, d, tenths, "")
	})
}

func (s *Server) logDone(ctx context.Context, tx pgx.Tx, agency, who string, v *Vehicle, service string, d time.Time, tenths int64, work string) error {
	if d.After(s.today()) {
		return no(400, "bad_date", "The date is in the future.")
	}
	if tenths < 0 || tenths > 99_999_999 || v.Odometer != nil && tenths > *v.Odometer+20000 {
		return no(400, "bad_reading", "The odometer reading does not fit this vehicle.")
	}
	got, err := tx.Exec(ctx, `INSERT INTO fleet.done (service_id, vehicle_id, on_date, odometer_tenths, work_id, by_whom, at) SELECT service_id, $3, $4, $5, $6, $7, $8 FROM fleet.services WHERE agency_id=$1 AND service_id=$2`, agency, service, v.VehicleID, d, tenths, work, who, s.Now())
	if err == nil && got.RowsAffected() == 0 {
		return no(404, "no_service", "There is no such service.")
	}
	return err
}

// Paper is something with an end date: a registration, a permit, a yearly inspection.
type Paper struct {
	PaperID   string `json:"paper_id" db:"paper_id"`
	VehicleID string `json:"vehicle_id" db:"vehicle_id"` // blank for the whole agency
	What      string `json:"what" db:"what"`
	Number    string `json:"number" db:"number"`
	Ends      string `json:"ends" db:"ends"`
	WarnDays  int64  `json:"warn_days" db:"warn_days"`
	Active    bool   `json:"active" db:"active"`
	State     string `json:"state" db:"-"`
	Days      int64  `json:"days_left" db:"-"`
}

func (s *Server) papers(ctx context.Context, agency, vehicle string) ([]Paper, error) {
	rows, err := s.DB.Query(ctx, `SELECT paper_id, coalesce(vehicle_id,'') AS vehicle_id, what, number, to_char(ends,'YYYY-MM-DD') AS ends, warn_days, active FROM fleet.papers WHERE agency_id=$1 AND active AND ($2='' OR vehicle_id=$2) ORDER BY fleet.papers.ends, what`, agency, vehicle)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByName[Paper])
	for i := range list {
		d, _ := time.Parse(isoDay, list[i].Ends)
		list[i].State, list[i].Days = plan.Ends(d, s.today(), list[i].WarnDays)
	}
	return list, err
}

// SavePaper adds, changes, renews or takes away one.
func (s *Server) SavePaper(ctx context.Context, agency, who string, p Paper) (string, error) {
	p.What, p.Number = clip(p.What, 100), clip(p.Number, 60)
	if p.What == "" {
		return "", no(400, "no_name", "Say what the paper is.")
	}
	d, err := date(p.Ends)
	if err != nil {
		return "", err
	}
	if p.WarnDays < 0 || p.WarnDays > 730 {
		return "", no(400, "bad_days", "Days have to be from 0 to 730.")
	}
	id := p.PaperID
	return id, s.do(ctx, agency, who, "paper_saved", p.VehicleID, p.What+" to "+p.Ends, func(tx pgx.Tx) error {
		var vehicle *string
		if p.VehicleID != "" {
			if _, err := s.vehicle(ctx, tx, agency, p.VehicleID); err != nil {
				return err
			}
			vehicle = &p.VehicleID
		}
		if id == "" {
			id = newID("PPR")
			_, err := tx.Exec(ctx, `INSERT INTO fleet.papers (paper_id, agency_id, vehicle_id, what, number, ends, warn_days) VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, agency, vehicle, p.What, p.Number, d, p.WarnDays)
			return err
		}
		got, err := tx.Exec(ctx, `UPDATE fleet.papers SET what=$3, number=$4, ends=$5, warn_days=$6, active=$7 WHERE agency_id=$1 AND paper_id=$2`, agency, id, p.What, p.Number, d, p.WarnDays, p.Active)
		if err == nil && got.RowsAffected() == 0 {
			return no(404, "no_paper", "There is no such paper.")
		}
		return err
	})
}

// Work is a job for a mechanic.
type Work struct {
	WorkID    string     `json:"work_id" db:"work_id"`
	VehicleID string     `json:"vehicle_id" db:"vehicle_id"`
	What      string     `json:"what" db:"what"`
	Shop      string     `json:"shop" db:"shop"`
	Status    string     `json:"status" db:"status"`
	OpenedAt  time.Time  `json:"opened_at" db:"opened_at"`
	OpenedBy  string     `json:"opened_by" db:"opened_by"`
	DoneOn    *string    `json:"done_on" db:"done_on"`
	SignedBy  string     `json:"signed_by" db:"signed_by"`
	ClosedBy  string     `json:"closed_by" db:"closed_by"`
	ClosedAt  *time.Time `json:"closed_at" db:"closed_at"`
	Odometer  *int64     `json:"odometer_tenths" db:"odometer_tenths"`
	Parts     int64      `json:"parts_cents" db:"parts_cents"`
	Labor     int64      `json:"labor_cents" db:"labor_cents"`
	Note      string     `json:"note" db:"note"`
}

const workCols = `work_id, vehicle_id, what, shop, status, opened_at, opened_by, to_char(done_on,'YYYY-MM-DD') AS done_on, signed_by, closed_by, closed_at, odometer_tenths, parts_cents, labor_cents, note`

func (s *Server) work(ctx context.Context, q db, where string, a ...any) ([]Work, error) {
	rows, err := q.Query(ctx, `SELECT `+workCols+` FROM fleet.work WHERE `+where+` ORDER BY status<>'open', closed_at DESC NULLS FIRST, opened_at, work_id LIMIT 300`, a...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[Work])
}

// OpenWork makes a job, with the faults it is about.
func (s *Server) OpenWork(ctx context.Context, agency, who, vehicle, what, shop string, faults []string, out bool) (id string, err error) {
	what, shop = clip(what, 500), clip(shop, 100)
	id = newID("WRK")
	return id, s.do(ctx, agency, who, "work_opened", vehicle, what, func(tx pgx.Tx) error {
		if _, err := s.vehicle(ctx, tx, agency, vehicle); err != nil {
			return err
		}
		if what == "" && len(faults) == 0 {
			return no(400, "no_words", "Say what has to be done.")
		}
		if what == "" {
			if err := tx.QueryRow(ctx, `SELECT coalesce(string_agg(label, ', ' ORDER BY first_at),'') FROM fleet.faults WHERE agency_id=$1 AND fault_id=ANY($2)`, agency, faults).Scan(&what); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO fleet.work (work_id, agency_id, vehicle_id, what, shop, status, opened_at, opened_by) VALUES ($1,$2,$3,$4,$5,'open',$6,$7)`, id, agency, vehicle, what, shop, s.Now(), who); err != nil {
			return err
		}
		if err := s.join(ctx, tx, vehicle, id, faults); err != nil {
			return err
		}
		if out {
			return s.setStatus(ctx, tx, agency, who, vehicle, "out_of_service", clip("In repair: "+what, 300))
		}
		return nil
	})
}

func (s *Server) join(ctx context.Context, tx pgx.Tx, vehicle, work string, faults []string) error {
	if len(faults) == 0 {
		return nil
	}
	got, err := tx.Exec(ctx, `UPDATE fleet.faults SET work_id=$3 WHERE vehicle_id=$1 AND fault_id=ANY($2) AND status='open'`, vehicle, faults, work)
	if err == nil && int(got.RowsAffected()) != len(faults) {
		return no(409, "closed", "One of these faults is closed already. Load the page again.")
	}
	return err
}

// Finish is what a mechanic did.
type Finish struct {
	DoneOn   string   `json:"done_on"`
	SignedBy string   `json:"signed_by"`
	Odometer *int64   `json:"odometer_tenths"`
	Parts    int64    `json:"parts_cents"`
	Labor    int64    `json:"labor_cents"`
	Note     string   `json:"note"`
	Fixed    []string `json:"fixed"`    // faults that are gone
	Services []string `json:"services"` // services that were done
	BackOn   bool     `json:"back_on_road"`
}

// FinishWork closes a job: the faults named are fixed, the others stay open, the
// services are written down, and the cost is kept.
func (s *Server) FinishWork(ctx context.Context, agency, who, id string, f Finish) error {
	f.SignedBy, f.Note = clip(f.SignedBy, 100), clip(f.Note, 1000)
	if f.SignedBy == "" {
		return no(400, "not_signed", "Give the name of the mechanic who did the work.")
	}
	if f.Parts < 0 || f.Labor < 0 || f.Parts > 100_000_000 || f.Labor > 100_000_000 {
		return no(400, "bad_cost", "The cost is not right.")
	}
	d, err := date(f.DoneOn)
	if err != nil {
		return err
	}
	if d.After(s.today()) {
		return no(400, "bad_date", "The date is in the future.")
	}
	return s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		list, err := s.work(ctx, tx, `agency_id=$1 AND work_id=$2`, agency, id)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return no(404, "no_work", "There is no such job.")
		}
		w := list[0]
		if w.Status != "open" {
			return no(409, "closed", "This job is closed already.")
		}
		v, err := s.vehicle(ctx, tx, agency, w.VehicleID)
		if err != nil {
			return err
		}
		if f.Odometer != nil {
			at := time.Date(d.Year(), d.Month(), d.Day(), 12, 0, 0, 0, s.Zone)
			if at.After(s.Now()) {
				at = s.Now()
			}
			doubt, err := s.Read(ctx, tx, w.VehicleID, at, *f.Odometer, "repair")
			if err != nil {
				return err
			}
			if doubt != "" && doubt != "a newer reading is already known" {
				return no(400, "bad_reading", "The odometer reading does not look right: %s.", doubt)
			}
			if v, err = s.vehicle(ctx, tx, agency, w.VehicleID); err != nil {
				return err
			}
		} else {
			f.Odometer = v.Odometer
		}
		if len(f.Services) > 0 && f.Odometer == nil {
			return no(400, "no_reading", "Give the odometer reading, so that the next service can be worked out.")
		}
		for _, x := range f.Services {
			if err := s.logDone(ctx, tx, agency, who, v, x, d, *f.Odometer, id); err != nil {
				return err
			}
		}
		if len(f.Fixed) > 0 {
			got, err := tx.Exec(ctx, `UPDATE fleet.faults SET status='fixed', closed_at=$3, closed_by=$4, closed_note=$5, work_id=$6 WHERE vehicle_id=$1 AND fault_id=ANY($2) AND status='open'`, w.VehicleID, f.Fixed, s.Now(), f.SignedBy, f.Note, id)
			if err != nil {
				return err
			}
			if int(got.RowsAffected()) != len(f.Fixed) {
				return no(409, "closed", "One of these faults is closed already. Load the page again.")
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE fleet.faults SET work_id=NULL WHERE work_id=$1 AND status='open'`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE fleet.work SET status='done', done_on=$2, signed_by=$3, closed_by=$4, closed_at=$5, odometer_tenths=$6, parts_cents=$7, labor_cents=$8, note=$9 WHERE work_id=$1`, id, d, f.SignedBy, who, s.Now(), f.Odometer, f.Parts, f.Labor, f.Note); err != nil {
			return err
		}
		if c := f.Parts + f.Labor; c > 0 {
			if _, err := tx.Exec(ctx, `INSERT INTO fleet.costs (cost_id, agency_id, vehicle_id, on_date, kind, cents, note, work_id, by_whom, at) VALUES ($1,$2,$3,$4,'repair',$5,$6,$7,$8,$9)`, newID("CST"), agency, w.VehicleID, d, c, w.What, id, who, s.Now()); err != nil {
				return err
			}
		}
		if err := s.event(ctx, tx, agency, who, "work_done", w.VehicleID, fmt.Sprintf("%s. Signed by %s", w.What, f.SignedBy)); err != nil {
			return err
		}
		if f.BackOn && v.Status == "out_of_service" {
			return s.setStatus(ctx, tx, agency, who, w.VehicleID, "in_service", "")
		}
		return nil
	})
}

// CancelWork closes a job that is not needed. Its faults stay open.
func (s *Server) CancelWork(ctx context.Context, agency, who, id, note string) error {
	note = clip(note, 300)
	if note == "" {
		return no(400, "no_note", "Say in a few words why it is not needed.")
	}
	return s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		var vehicle, what string
		err := tx.QueryRow(ctx, `UPDATE fleet.work SET status='cancelled', closed_at=$3, closed_by=$4, note=$5 WHERE agency_id=$1 AND work_id=$2 AND status='open' RETURNING vehicle_id, what`, agency, id, s.Now(), who, note).Scan(&vehicle, &what)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(409, "closed", "This job is closed already.")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE fleet.faults SET work_id=NULL WHERE work_id=$1 AND status='open'`, id); err != nil {
			return err
		}
		return s.event(ctx, tx, agency, who, "work_cancelled", vehicle, what+": "+note)
	})
}

// Cost is money spent on a vehicle.
type Cost struct {
	CostID    string `json:"cost_id" db:"cost_id"`
	VehicleID string `json:"vehicle_id" db:"vehicle_id"`
	OnDate    string `json:"on_date" db:"on_date"`
	Kind      string `json:"kind" db:"kind"`
	Cents     int64  `json:"cents" db:"cents"`
	Gallons   *int64 `json:"gallons_thousandths" db:"gallons_thousandths"`
	Note      string `json:"note" db:"note"`
	WorkID    string `json:"work_id" db:"work_id"`
	Undone    bool   `json:"undone" db:"undone"`
}

// NewCost keeps one.
func (s *Server) NewCost(ctx context.Context, agency, who string, c Cost) (string, error) {
	d, err := date(c.OnDate)
	if err != nil {
		return "", err
	}
	if !slices.Contains([]string{"fuel", "repair", "tires", "insurance", "other"}, c.Kind) {
		return "", no(400, "bad_kind", "The kind is fuel, repair, tires, insurance or other.")
	}
	if c.Cents <= 0 || c.Cents > 100_000_000 || c.Gallons != nil && (*c.Gallons <= 0 || *c.Gallons > 500_000) || d.After(s.today()) {
		return "", no(400, "bad_cost", "The amount, the gallons or the date is not right.")
	}
	id := newID("CST")
	return id, s.do(ctx, agency, who, "cost", c.VehicleID, fmt.Sprintf("%s %d", c.Kind, c.Cents), func(tx pgx.Tx) error {
		if _, err := s.vehicle(ctx, tx, agency, c.VehicleID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO fleet.costs (cost_id, agency_id, vehicle_id, on_date, kind, cents, gallons_thousandths, note, by_whom, at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, id, agency, c.VehicleID, d, c.Kind, c.Cents, c.Gallons, clip(c.Note, 300), who, s.Now())
		return err
	})
}

// UndoCost takes back one that was typed wrong. It stays in the books, marked.
func (s *Server) UndoCost(ctx context.Context, agency, who, id string) error {
	return s.do(ctx, agency, who, "cost_undone", "", id, func(tx pgx.Tx) error {
		got, err := tx.Exec(ctx, `UPDATE fleet.costs SET undone=true WHERE agency_id=$1 AND cost_id=$2 AND NOT undone`, agency, id)
		if err == nil && got.RowsAffected() == 0 {
			return no(404, "no_cost", "There is no such cost.")
		}
		return err
	})
}

// CostLine is one vehicle's costs over a time.
type CostLine struct {
	VehicleID string           `json:"vehicle_id"`
	Name      string           `json:"name"`
	Kinds     map[string]int64 `json:"kinds"` // cents, by kind
	Cents     int64            `json:"cents"`
	Tenths    int64            `json:"miles_tenths"`
	PerMile   *int64           `json:"per_mile_hundredths"` // hundredths of a cent
	MPG       *int64           `json:"mpg_tenths"`
	DownDays  int              `json:"days_off_road"`
	Supplies  int64            `json:"supplies_cents"` // what was used from the vehicle, at the item's price
}

// Costs adds up a time, each vehicle by itself.
func (s *Server) Costs(ctx context.Context, agency, from, to string) (map[string]any, error) {
	a, err := date(from)
	if err != nil {
		return nil, err
	}
	z, err := date(to)
	if err != nil {
		return nil, err
	}
	if z.Before(a) {
		return nil, no(400, "bad_date", "The end is before the start.")
	}
	vs, err := s.vehicles(ctx, s.DB, `agency_id=$1`, agency)
	if err != nil {
		return nil, err
	}
	lines := map[string]*CostLine{}
	out := []*CostLine{}
	for _, v := range vs {
		l := &CostLine{VehicleID: v.VehicleID, Name: v.Name, Kinds: map[string]int64{}}
		lines[v.VehicleID] = l
		out = append(out, l)
	}
	rows, err := s.DB.Query(ctx, `SELECT vehicle_id, kind, sum(cents)::bigint, coalesce(sum(gallons_thousandths),0)::bigint FROM fleet.costs WHERE agency_id=$1 AND NOT undone AND on_date BETWEEN $2 AND $3 GROUP BY 1,2`, agency, a, z)
	if err != nil {
		return nil, err
	}
	var id, kind string
	var cents, gal int64
	gallons := map[string]int64{}
	if _, err := pgx.ForEachRow(rows, []any{&id, &kind, &cents, &gal}, func() error {
		lines[id].Kinds[kind] = cents
		lines[id].Cents += cents
		gallons[id] += gal
		return nil
	}); err != nil {
		return nil, err
	}
	// Miles are the newest good reading up to the end, less the newest one up to the
	// start (or the first one, when the vehicle came later).
	start, end := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, s.Zone), time.Date(z.Year(), z.Month(), z.Day()+1, 0, 0, 0, 0, s.Zone)
	rows, err = s.DB.Query(ctx, `SELECT v.vehicle_id,
		(SELECT odometer_tenths FROM fleet.readings r WHERE r.vehicle_id=v.vehicle_id AND doubt='' AND at<$3 ORDER BY at DESC, reading_id DESC LIMIT 1),
		coalesce((SELECT odometer_tenths FROM fleet.readings r WHERE r.vehicle_id=v.vehicle_id AND doubt='' AND at<$2 ORDER BY at DESC, reading_id DESC LIMIT 1), (SELECT odometer_tenths FROM fleet.readings r WHERE r.vehicle_id=v.vehicle_id AND doubt='' AND at>=$2 ORDER BY at, reading_id LIMIT 1))
		FROM fleet.vehicles v WHERE agency_id=$1`, agency, start, end)
	if err != nil {
		return nil, err
	}
	var last, first *int64
	if _, err := pgx.ForEachRow(rows, []any{&id, &last, &first}, func() error {
		if last != nil && first != nil && *last > *first {
			lines[id].Tenths = *last - *first
		}
		return nil
	}); err != nil {
		return nil, err
	}
	rows, err = s.DB.Query(ctx, `SELECT p.vehicle_id, sum(m.n*i.cents*(CASE WHEN m.to_place IS NOT NULL THEN -1 ELSE 1 END))::bigint FROM fleet.moves m JOIN fleet.items i USING (item_id) JOIN fleet.places p ON p.place_id=coalesce(m.from_place, m.to_place) WHERE m.agency_id=$1 AND m.why IN ('used','not_on_books','before_count','given_back') AND p.vehicle_id IS NOT NULL AND m.at>=$2 AND m.at<$3 GROUP BY 1`, agency, start, end)
	if err != nil {
		return nil, err
	}
	if _, err := pgx.ForEachRow(rows, []any{&id, &cents}, func() error { lines[id].Supplies = cents; return nil }); err != nil {
		return nil, err
	}
	if err := s.down(ctx, agency, start, end, lines); err != nil {
		return nil, err
	}
	total := &CostLine{Name: "All", Kinds: map[string]int64{}}
	finish := func(l *CostLine, gal int64) {
		if v, ok := plan.PerMile(l.Cents, l.Tenths); ok && l.Cents > 0 {
			l.PerMile = &v
		}
		if gal > 0 && l.Tenths > 0 {
			v := (l.Tenths*1000 + gal/2) / gal
			l.MPG = &v
		}
	}
	allGallons := int64(0)
	for _, l := range out {
		finish(l, gallons[l.VehicleID])
		allGallons += gallons[l.VehicleID]
		total.Cents += l.Cents
		total.Tenths += l.Tenths
		total.Supplies += l.Supplies
		total.DownDays += l.DownDays
		for k, c := range l.Kinds {
			total.Kinds[k] += c
		}
	}
	finish(total, allGallons)
	rows, err = s.DB.Query(ctx, `SELECT cost_id, vehicle_id, to_char(on_date,'YYYY-MM-DD') AS on_date, kind, cents, gallons_thousandths, note, work_id, undone FROM fleet.costs WHERE agency_id=$1 AND fleet.costs.on_date BETWEEN $2 AND $3 ORDER BY fleet.costs.on_date DESC, cost_id LIMIT 500`, agency, a, z)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByName[Cost])
	return map[string]any{"from": from, "to": to, "vehicles": out, "total": total, "costs": list}, err
}

// down counts the days each vehicle was off the road, from the record of use.
func (s *Server) down(ctx context.Context, agency string, start, end time.Time, lines map[string]*CostLine) error {
	if now := s.Now(); end.After(now) {
		end = now
	}
	rows, err := s.DB.Query(ctx, `SELECT vehicle_id, at, what FROM fleet.events WHERE agency_id=$1 AND what IN ('in_service','out_of_service') AND at<$2 ORDER BY seq`, agency, end)
	if err != nil {
		return err
	}
	out := map[string]time.Time{}
	sum := map[string]time.Duration{}
	add := func(id string, a, z time.Time) {
		if a.Before(start) {
			a = start
		}
		if z.After(a) {
			sum[id] += z.Sub(a)
		}
	}
	var id, what string
	var at time.Time
	if _, err := pgx.ForEachRow(rows, []any{&id, &at, &what}, func() error {
		from, isOut := out[id]
		if what == "out_of_service" && !isOut {
			out[id] = at
		} else if what == "in_service" && isOut {
			add(id, from, at)
			delete(out, id)
		}
		return nil
	}); err != nil {
		return err
	}
	for id, from := range out {
		add(id, from, end)
	}
	for id, d := range sum {
		if l := lines[id]; l != nil {
			l.DownDays = int((d.Hours() + 12) / 24)
		}
	}
	return nil
}
