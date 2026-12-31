package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/state/site"
)

// Part is another part of Loaded Mile, asked with a key both know.
type Part struct {
	Name, URL, Key string
	HTTP           *http.Client
}

func (p *Part) get(ctx context.Context, path string, out any) error {
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	r, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(p.URL, "/")+path, nil)
	if err != nil {
		return err
	}
	r.Header.Set("X-User-Id", "hours")
	if p.Key != "" {
		r.SetBasicAuth("hours", p.Key)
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
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("%s: %w", p.Name, err)
	}
	if res.StatusCode != 200 {
		return fmt.Errorf("%s answered with status %d: %s", p.Name, res.StatusCode, clip(string(b), 200))
	}
	return json.Unmarshal(site.Clean(b), out)
}

// Work asks the other parts for news. far reads ten weeks back and three ahead, and not
// only the days around now.
func (s *Server) Work(ctx context.Context, far bool) error {
	s.tick.Lock()
	defer s.tick.Unlock()
	back, ahead := 2, 1
	if far {
		back, ahead = 70, 15
	}
	var errs []error
	if s.Dispatch != nil {
		errs = append(errs, s.fromDispatch(ctx, back, ahead))
	}
	if s.Crews != nil {
		errs = append(errs, s.fromCrews(ctx, back))
	}
	if s.Training != nil {
		errs = append(errs, s.fromTraining(ctx, back))
	}
	err := errors.Join(errs...)
	said := ""
	if err != nil {
		said = err.Error()
	}
	_, e := s.DB.Exec(ctx, `UPDATE hours.agencies SET trouble=$1 WHERE trouble<>$1`, clip(said, 1000))
	return errors.Join(err, e)
}

// Unit is a crew on a vehicle for one shift, as dispatch gives it.
type Unit struct {
	ShiftID string    `json:"shift_id"`
	Vehicle string    `json:"vehicle_name"`
	Start   time.Time `json:"start_at"`
	End     time.Time `json:"end_at"`
	Date    string    `json:"service_date"`
	Status  string    `json:"status"`
	Crew    []Member  `json:"crew"`
}

// Member is one person on it.
type Member struct {
	StaffID string `json:"staff_id"`
	Name    string `json:"name"`
}

// MakeUnit makes one for a made-up agency.
func MakeUnit(id, vehicle, day string, from, to time.Time, who []string) Unit {
	u := Unit{ShiftID: id, Vehicle: vehicle, Date: day, Start: from, End: to, Status: "ready"}
	for _, w := range who {
		u.Crew = append(u.Crew, Member{w, w})
	}
	return u
}

func (s *Server) fromDispatch(ctx context.Context, back, ahead int) error {
	var all struct {
		Agencies []struct {
			AgencyID string `json:"agency_id"`
			Name     string `json:"name"`
			Zone     string `json:"timezone"`
		} `json:"agencies"`
	}
	if err := s.Dispatch.get(ctx, "/api/agencies", &all); err != nil {
		return err
	}
	var errs []error
	for _, a := range all.Agencies {
		if err := s.AddAgency(ctx, a.AgencyID, a.Name, a.Zone); err != nil {
			errs = append(errs, err)
			continue
		}
		one, err := s.at(ctx, a.AgencyID)
		if err != nil {
			return err
		}
		errs = append(errs, one.agencyShifts(ctx, a.AgencyID, back, ahead))
	}
	return errors.Join(errs...)
}

func (s *Server) agencyShifts(ctx context.Context, agency string, back, ahead int) error {
	var setup struct {
		Staff []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"staff"`
	}
	path := "/api/agencies/" + url.PathEscape(agency)
	if err := s.Dispatch.get(ctx, path+"/setup?patients=no", &setup); err != nil {
		return err
	}
	err := s.do(ctx, agency, "", "", "", "", func(tx pgx.Tx) error {
		for _, p := range setup.Staff {
			if _, err := tx.Exec(ctx, `INSERT INTO hours.people (agency_id, staff_id, name, in_dispatch) VALUES ($1,$2,$3,true) ON CONFLICT (agency_id, staff_id) DO UPDATE SET name=EXCLUDED.name, in_dispatch=true WHERE hours.people.name<>EXCLUDED.name OR NOT hours.people.in_dispatch`, agency, p.ID, p.Name); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := -back; i <= ahead; i++ {
		day := s.today().AddDate(0, 0, i).Format(isoDay)
		var board struct {
			Units []Unit `json:"units"`
		}
		if err := s.Dispatch.get(ctx, path+"/board?date="+day, &board); err != nil {
			return err
		}
		if err := s.TakeShifts(ctx, agency, day, board.Units); err != nil {
			return err
		}
	}
	_, err = s.DB.Exec(ctx, `UPDATE hours.agencies SET dispatch_at=$2 WHERE agency_id=$1`, agency, s.Now())
	return err
}

// TakeShifts keeps who is planned on the shifts of one day, and forgets who no longer is.
func (s *Server) TakeShifts(ctx context.Context, agency, day string, units []Unit) error {
	return s.do(ctx, agency, "", "", "", "", func(tx pgx.Tx) error {
		ids := []string{}
		for _, u := range units {
			if u.Date != "" && u.Date != day {
				continue // it runs into this day, and belongs to the one before
			}
			if u.Status == "dropped" || u.Status == "cancelled" {
				continue
			}
			for _, p := range u.Crew {
				if _, err := tx.Exec(ctx, `INSERT INTO hours.people (agency_id, staff_id, name, in_dispatch) VALUES ($1,$2,$3,true) ON CONFLICT DO NOTHING`, agency, p.StaffID, p.Name); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO hours.shifts (agency_id, shift_id, staff_id, start_at, end_at, vehicle) VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (agency_id, shift_id, staff_id) DO UPDATE SET start_at=EXCLUDED.start_at, end_at=EXCLUDED.end_at, vehicle=EXCLUDED.vehicle`, agency, u.ShiftID, p.StaffID, u.Start, u.End, u.Vehicle); err != nil {
					return err
				}
				ids = append(ids, u.ShiftID+"|"+p.StaffID)
			}
		}
		a, err := s.day(day)
		if err != nil {
			return err
		}
		// Someone who clocked in keeps the plan they came for, also when dispatch took them
		// off in the middle.
		_, err = tx.Exec(ctx, `DELETE FROM hours.shifts s WHERE agency_id=$1 AND start_at>=$2 AND start_at<$3 AND NOT shift_id||'|'||staff_id=ANY($4) AND NOT EXISTS (SELECT 1 FROM hours.duties d WHERE d.agency_id=s.agency_id AND d.shift_id=s.shift_id AND d.staff_id=s.staff_id)`, agency, a, a.AddDate(0, 0, 1), ids)
		return err
	})
}

// Clocked and Called are what the crews' program knows.
type Clocked struct {
	AgencyID string     `json:"agency_id"`
	StaffID  string     `json:"staff_id"`
	ShiftID  string     `json:"shift_id"`
	In       time.Time  `json:"in_at"`
	Out      *time.Time `json:"out_at"`
}

// Called is the time a crew was busy with a trip.
type Called struct {
	AgencyID string     `json:"agency_id"`
	ShiftID  string     `json:"shift_id"`
	TripID   string     `json:"trip_id"`
	From     time.Time  `json:"from_at"`
	To       *time.Time `json:"to_at"`
}

func (s *Server) fromCrews(ctx context.Context, back int) error {
	for to := s.Now().Add(time.Hour); back > 0; back -= 14 {
		from := to.AddDate(0, 0, -min(back, 14)-1)
		var log struct {
			Clocks []Clocked `json:"clocks"`
			Calls  []Called  `json:"calls"`
		}
		q := url.Values{"from": {from.Format(time.RFC3339)}, "to": {to.Format(time.RFC3339)}}
		if err := s.Crews.get(ctx, "/api/v1/time-log?"+q.Encode(), &log); err != nil {
			return err
		}
		if err := s.TakeTimes(ctx, log.Clocks, log.Calls); err != nil {
			return err
		}
		to = from
	}
	_, err := s.DB.Exec(ctx, `UPDATE hours.agencies SET crew_at=$1`, s.Now())
	return err
}

// TakeTimes keeps what the phones say. A time that a person has fixed stays as they left
// it; when the phone then says something new, somebody has to look.
func (s *Server) TakeTimes(ctx context.Context, clocks []Clocked, calls []Called) error {
	by := map[string][]Clocked{}
	more := map[string][]Called{}
	for _, c := range clocks {
		by[c.AgencyID] = append(by[c.AgencyID], c)
	}
	for _, c := range calls {
		more[c.AgencyID] = append(more[c.AgencyID], c)
	}
	for agency := range more {
		if by[agency] == nil {
			by[agency] = []Clocked{}
		}
	}
	for agency, list := range by {
		err := s.do(ctx, agency, "", "", "", "", func(tx pgx.Tx) error {
			for _, c := range list {
				if _, err := tx.Exec(ctx, `INSERT INTO hours.people (agency_id, staff_id, name, in_dispatch) VALUES ($1,$2,$2,true) ON CONFLICT DO NOTHING`, agency, c.StaffID); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO hours.duties (duty_id, agency_id, staff_id, shift_id, from_at, to_at, phone_from, phone_to) VALUES ($1,$2,$3,$4,$5,$6,$5,$6)
					ON CONFLICT (duty_id) DO UPDATE SET phone_from=EXCLUDED.phone_from, phone_to=EXCLUDED.phone_to,
						from_at=CASE WHEN hours.duties.fixed THEN hours.duties.from_at ELSE EXCLUDED.from_at END, to_at=CASE WHEN hours.duties.fixed THEN hours.duties.to_at ELSE EXCLUDED.to_at END,
						phone_news=hours.duties.phone_news OR hours.duties.fixed AND NOT hours.duties.removed AND (EXCLUDED.from_at<>hours.duties.from_at OR EXCLUDED.to_at IS DISTINCT FROM hours.duties.to_at)
					WHERE (hours.duties.phone_from, hours.duties.phone_to) IS DISTINCT FROM (EXCLUDED.phone_from, EXCLUDED.phone_to)`,
					"DTY-"+c.ShiftID+"-"+c.StaffID, agency, c.StaffID, c.ShiftID, c.In, c.Out); err != nil {
					return err
				}
			}
			for _, c := range more[agency] {
				if _, err := tx.Exec(ctx, `INSERT INTO hours.calls VALUES ($1,$2,$3,$4,$5) ON CONFLICT (agency_id, shift_id, trip_id) DO UPDATE SET from_at=EXCLUDED.from_at, to_at=EXCLUDED.to_at WHERE (hours.calls.from_at, hours.calls.to_at) IS DISTINCT FROM (EXCLUDED.from_at, EXCLUDED.to_at)`, agency, c.ShiftID, c.TripID, c.From, c.To); err != nil {
					return err
				}
			}
			return nil
		})
		var bad *Refusal
		if errors.As(err, &bad) {
			s.Log("times of %s were left out: %v", agency, err)
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Attended is a class that was held, with those who came.
type Attended struct {
	AgencyID string    `json:"agency_id"`
	ClassID  string    `json:"class_id"`
	Title    string    `json:"title"`
	From     time.Time `json:"from_at"`
	To       time.Time `json:"to_at"`
	Came     []string  `json:"came"`
}

func (s *Server) fromTraining(ctx context.Context, back int) error {
	from, to := s.today().AddDate(0, 0, -max(back, 14)), s.today()
	var all struct {
		Classes []Attended `json:"classes"`
	}
	q := url.Values{"from": {from.Format(isoDay)}, "to": {to.Format(isoDay)}}
	if err := s.Training.get(ctx, "/api/v1/attended?"+q.Encode(), &all); err != nil {
		return err
	}
	return s.TakeClasses(ctx, from, all.Classes)
}

// TakeClasses keeps who came to the classes since a day, and forgets who did not after all.
func (s *Server) TakeClasses(ctx context.Context, since time.Time, list []Attended) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		ids := []string{}
		for _, c := range list {
			for _, p := range c.Came {
				if _, err := tx.Exec(ctx, `INSERT INTO hours.classes (agency_id, class_id, staff_id, title, from_at, to_at) SELECT $1,$2,$3,$4,$5,$6 WHERE EXISTS (SELECT 1 FROM hours.agencies WHERE agency_id=$1) ON CONFLICT (agency_id, class_id, staff_id) DO UPDATE SET title=EXCLUDED.title, from_at=EXCLUDED.from_at, to_at=EXCLUDED.to_at`, c.AgencyID, c.ClassID, p, clip(c.Title, 200), c.From, c.To); err != nil {
					return err
				}
				ids = append(ids, c.AgencyID+"|"+c.ClassID+"|"+p)
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM hours.classes WHERE from_at>=$1 AND NOT agency_id||'|'||class_id||'|'||staff_id=ANY($2)`, since.AddDate(0, 0, 1), ids)
		return err
	})
}

// Run works until the program ends: the days around now each time, and ten weeks once
// an hour, because a phone can come back late.
func (s *Server) Run(ctx context.Context, every time.Duration) {
	said, soon := "", 2*time.Second // the parts start together, so the first tries may come too early
	var far time.Time
	for {
		all := time.Since(far) > time.Hour
		err := s.Work(ctx, all)
		if ctx.Err() != nil {
			return
		}
		if err == nil && all {
			far = time.Now()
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
		case <-time.After(wait):
		}
	}
}
