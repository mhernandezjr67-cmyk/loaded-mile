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
	r.Header.Set("X-User-Id", "protocols")
	if p.Key != "" {
		r.SetBasicAuth("protocols", p.Key)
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

// Work asks dispatch who works at each agency.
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
	_, e := s.DB.Exec(ctx, `UPDATE protocols.agencies SET trouble=$1 WHERE trouble<>$1`, clip(said, 1000))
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
		var setup struct {
			Staff []Member `json:"staff"`
		}
		err := s.AddAgency(ctx, a.AgencyID, a.Name, a.Zone)
		if err == nil {
			err = s.Dispatch.get(ctx, "/api/agencies/"+url.PathEscape(a.AgencyID)+"/setup?patients=no", &setup)
		}
		if err == nil {
			err = s.TakeStaff(ctx, a.AgencyID, setup.Staff)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Member is somebody who works there, as dispatch has them.
type Member struct {
	StaffID string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
}

// TakeStaff keeps the names that dispatch has.
func (s *Server) TakeStaff(ctx context.Context, agency string, list []Member) error {
	return s.do(ctx, agency, "", "", "", "", func(tx pgx.Tx) error {
		ids := []string{}
		for _, p := range list {
			ids = append(ids, p.StaffID)
			if _, err := tx.Exec(ctx, `INSERT INTO protocols.people (agency_id, staff_id, name, level, came, in_dispatch) VALUES ($1,$2,$3,$4,$5,true) ON CONFLICT (agency_id, staff_id) DO UPDATE SET name=EXCLUDED.name, in_dispatch=true, level=CASE WHEN protocols.people.set_here THEN protocols.people.level ELSE EXCLUDED.level END
				WHERE protocols.people.name<>EXCLUDED.name OR NOT protocols.people.in_dispatch OR NOT protocols.people.set_here AND protocols.people.level<>EXCLUDED.level`, agency, p.StaffID, p.Name, level(p.Kind), s.today().Format(isoDay)); err != nil {
				return err
			}
		}
		if len(ids) == 0 { // an empty answer is more likely a mistake than an empty agency
			return nil
		}
		// Whoever dispatch has no more is asked no more. What they read stays.
		_, err := tx.Exec(ctx, `UPDATE protocols.people SET in_dispatch=false, active=false WHERE agency_id=$1 AND in_dispatch AND staff_id<>ALL($2)`, agency, ids)
		return err
	})
}

func level(kind string) string {
	switch k := strings.ToLower(kind); k {
	case "driver", "eca", "emt", "aemt", "paramedic":
		return k
	case "ccp":
		return "paramedic"
	}
	return "office"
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
