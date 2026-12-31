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
	r.Header.Set("X-User-Id", "hiring")
	if p.Key != "" {
		r.SetBasicAuth("hiring", p.Key)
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

// Work asks dispatch who works at each agency, and on which shifts.
func (s *Server) Work(ctx context.Context, _ bool) error {
	s.tick.Lock()
	defer s.tick.Unlock()
	if s.Dispatch == nil {
		return nil
	}
	err := s.fromDispatch(ctx)
	said := ""
	if err != nil {
		said = err.Error()
	}
	_, e := s.DB.Exec(ctx, `UPDATE hiring.agencies SET trouble=$1 WHERE trouble<>$1`, clip(said, 1000))
	return errors.Join(err, e)
}

func (s *Server) fromDispatch(ctx context.Context) error {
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
		err := s.AddAgency(ctx, a.AgencyID, a.Name, a.Zone)
		var staff struct {
			Staff []Member `json:"staff"`
		}
		var shifts struct {
			Shifts []Shift `json:"shifts"`
		}
		path := "/api/agencies/" + url.PathEscape(a.AgencyID)
		if err == nil {
			err = s.Dispatch.get(ctx, path+"/staff", &staff)
		}
		if err == nil {
			one, e := s.at(ctx, a.AgencyID)
			if err = e; err == nil {
				d := one.today()
				err = s.Dispatch.get(ctx, path+"/shifts?from="+d.Format(isoDay)+"&to="+d.AddDate(0, 0, 60).Format(isoDay), &shifts)
			}
		}
		if err == nil {
			err = s.TakeDispatch(ctx, a.AgencyID, staff.Staff, shifts.Shifts)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Member is somebody who works there, as dispatch has them.
type Member struct {
	StaffID string `json:"staff_id"`
	Name    string `json:"name"`
	Role    string `json:"role"`
}

// Shift is one that is planned.
type Shift struct {
	ShiftID string    `json:"shift_id"`
	Day     string    `json:"service_date"`
	Start   time.Time `json:"start_at"`
	Vehicle string    `json:"vehicle_name"`
	Status  string    `json:"status"`
	Crew    []string  `json:"crew"`
}

// TakeDispatch keeps who works in dispatch, and which shifts to come have whom.
func (s *Server) TakeDispatch(ctx context.Context, agency string, staff []Member, shifts []Shift) error {
	if staff == nil {
		staff = []Member{}
	}
	keep := []Shift{}
	for _, x := range shifts {
		if x.Status != "dropped" && x.Status != "cancelled" && len(x.Crew) > 0 {
			keep = append(keep, x)
		}
	}
	return s.do(ctx, agency, "", "", "", "", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE hiring.agencies SET staff=$2, shifts=$3 WHERE agency_id=$1 AND (staff IS DISTINCT FROM $2::jsonb OR shifts IS DISTINCT FROM $3::jsonb)`, agency, staff, keep)
		return err
	})
}

// Run works until the program ends.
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
