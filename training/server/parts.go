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
	r.Header.Set("X-User-Id", "training")
	if p.Key != "" {
		r.SetBasicAuth("training", p.Key)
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

// Work asks dispatch for news. far reads ten weeks back and three ahead, and not only the
// days around now.
func (s *Server) Work(ctx context.Context, far bool) error {
	s.tick.Lock()
	defer s.tick.Unlock()
	if s.Dispatch == nil {
		return nil
	}
	back, ahead := 2, 21
	if far {
		back = 70
	}
	err := s.fromDispatch(ctx, back, ahead)
	said := ""
	if err != nil {
		said = err.Error()
	}
	_, e := s.DB.Exec(ctx, `UPDATE training.agencies SET trouble=$1 WHERE trouble<>$1`, clip(said, 1000))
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

// Member is one person on it, with the certificate that dispatch plans with.
type Member struct {
	StaffID string  `json:"staff_id"`
	Name    string  `json:"name"`
	Cert    string  `json:"cert"`
	Until   *string `json:"cert_expires"`
}

// level gives our word for dispatch's.
func level(cert string) string {
	switch strings.ToUpper(cert) {
	case "DRIVER":
		return "driver"
	case "ECA":
		return "eca"
	case "EMT":
		return "emt"
	case "AEMT":
		return "aemt"
	case "PARAMEDIC", "CCP":
		return "paramedic"
	}
	return ""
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
			Kind string `json:"kind"`
		} `json:"staff"`
	}
	path := "/api/agencies/" + url.PathEscape(agency)
	if err := s.Dispatch.get(ctx, path+"/setup?patients=no", &setup); err != nil {
		return err
	}
	list := make([]Member, 0, len(setup.Staff))
	for _, p := range setup.Staff {
		if level(p.Kind) != "" { // dispatchers and office staff do not ride
			list = append(list, Member{StaffID: p.ID, Name: p.Name, Cert: p.Kind})
		}
	}
	if err := s.TakeStaff(ctx, agency, list); err != nil {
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
	_, err := s.DB.Exec(ctx, `UPDATE training.agencies SET dispatch_at=$2 WHERE agency_id=$1`, agency, s.Now())
	return err
}

// TakeStaff keeps the names that dispatch has. A level that a person set here stays.
func (s *Server) TakeStaff(ctx context.Context, agency string, list []Member) error {
	return s.do(ctx, agency, "", "", "", "", func(tx pgx.Tx) error {
		for _, p := range list {
			if _, err := tx.Exec(ctx, `INSERT INTO training.people (agency_id, staff_id, name, level, dispatch_level, in_dispatch) VALUES ($1,$2,$3,$4,$4,true) ON CONFLICT (agency_id, staff_id) DO UPDATE SET name=EXCLUDED.name, in_dispatch=true, dispatch_level=EXCLUDED.dispatch_level
				WHERE training.people.name<>EXCLUDED.name OR NOT training.people.in_dispatch OR training.people.dispatch_level<>EXCLUDED.dispatch_level`, agency, p.StaffID, p.Name, level(p.Cert)); err != nil {
				return err
			}
		}
		return nil
	})
}

// TakeShifts keeps who is planned on the shifts of one day, and forgets who no longer is.
func (s *Server) TakeShifts(ctx context.Context, agency, day string, units []Unit) error {
	return s.do(ctx, agency, "", "", "", "", func(tx pgx.Tx) error {
		ids := []string{}
		for _, u := range units {
			if u.Date != "" && u.Date != day || u.Status == "dropped" || u.Status == "cancelled" {
				continue // or it runs into this day, and belongs to the one before
			}
			for _, p := range u.Crew {
				if _, err := tx.Exec(ctx, `INSERT INTO training.people (agency_id, staff_id, name, level, dispatch_level, in_dispatch) VALUES ($1,$2,$3,$4,$5,true) ON CONFLICT DO NOTHING`, agency, p.StaffID, p.Name, orEMT(level(p.Cert)), level(p.Cert)); err != nil {
					return err
				}
				if p.Until != nil {
					if _, err := tx.Exec(ctx, `UPDATE training.people SET dispatch_until=$3 WHERE agency_id=$1 AND staff_id=$2 AND dispatch_until IS DISTINCT FROM $3::date`, agency, p.StaffID, *p.Until); err != nil {
						return err
					}
				}
				if _, err := tx.Exec(ctx, `INSERT INTO training.shifts (agency_id, shift_id, staff_id, service_date, start_at, end_at, vehicle) VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (agency_id, shift_id, staff_id) DO UPDATE SET start_at=EXCLUDED.start_at, end_at=EXCLUDED.end_at, vehicle=EXCLUDED.vehicle, service_date=EXCLUDED.service_date`, agency, u.ShiftID, p.StaffID, day, u.Start, u.End, u.Vehicle); err != nil {
					return err
				}
				ids = append(ids, u.ShiftID+"|"+p.StaffID)
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM training.shifts WHERE agency_id=$1 AND service_date=$2 AND NOT shift_id||'|'||staff_id=ANY($3)`, agency, day, ids)
		return err
	})
}

func orEMT(l string) string {
	if l == "" {
		return "emt"
	}
	return l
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
