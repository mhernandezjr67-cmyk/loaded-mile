package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

// Access is the shared sign-in part. Phones must work with no network, so crews
// keep a PIN here; this asks access whether the person may still work, and
// hands on the record of whose trips they saw.
type Access struct {
	URL, Key string
	HTTP     *http.Client
}

func (a *Access) call(ctx context.Context, path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	r, err := http.NewRequestWithContext(ctx, "POST", a.URL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+a.Key)
	res, err := a.HTTP.Do(r)
	if err != nil {
		return fmt.Errorf("access cannot be reached: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("access answered with status %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
}

type allowed struct {
	yes bool
	at  time.Time
}

// may asks access about someone, at most once a minute. If access does not
// answer, a person it allowed before keeps working, because a crew with a
// patient aboard cannot wait for it. Someone it never allowed stays out.
func (s *Server) may(ctx context.Context, p *Person) (bool, error) {
	if s.Access == nil {
		return true, nil
	}
	s.mu.Lock()
	was, known := s.allowed[p.StaffID]
	s.mu.Unlock()
	now := s.Now()
	if known && now.Sub(was.at) < time.Minute && !now.Before(was.at) {
		return was.yes, nil
	}
	want := "dispatch.step"
	if p.Role == "dispatcher" {
		want = "dispatch.work"
	}
	var out struct{ Allowed bool }
	if err := s.Access.call(ctx, "/v1/may", map[string]string{"user_id": p.StaffID, "permission": want, "agency_id": p.AgencyID}, &out); err != nil {
		if !known {
			var n int
			if s.DB.QueryRow(ctx, `SELECT count(*) FROM crew.sessions WHERE staff_id=$1`, p.StaffID).Scan(&n) == nil && n > 0 {
				was.yes = true // it was allowed when this session began
			}
		}
		if was.yes {
			return true, nil
		}
		return false, err
	}
	s.mu.Lock()
	s.allowed[p.StaffID] = allowed{out.Allowed, now}
	s.mu.Unlock()
	if !out.Allowed {
		_, err := s.DB.Exec(ctx, `DELETE FROM crew.sessions WHERE staff_id=$1`, p.StaffID)
		return false, err
	}
	return true, nil
}

// saw writes down, before the answer goes out, that someone was shown a
// patient's details on a trip. Once a day for each trip and person is enough,
// because the phone keeps them between looks.
func (s *Server) saw(ctx context.Context, p *Person, trips []DayTrip) error {
	b := &pgx.Batch{}
	for _, t := range trips {
		if !t.Hidden {
			b.Queue(`INSERT INTO crew.looks (agency_id, staff_id, trip_id, day, at) VALUES ($1,$2,$3,$4::date,$5) ON CONFLICT DO NOTHING`, p.AgencyID, p.StaffID, t.TripID, s.Now().UTC().Format(time.DateOnly), s.Now())
		}
	}
	if b.Len() == 0 {
		return nil
	}
	return s.DB.SendBatch(ctx, b).Close()
}

// tellAccess hands on looks access has not heard of yet.
func (s *Server) tellAccess(ctx context.Context) error {
	if s.Access == nil {
		return nil
	}
	for range 200 {
		var agency, staff, trip string
		var day time.Time
		err := s.DB.QueryRow(ctx, `SELECT agency_id, staff_id, trip_id, day FROM crew.looks WHERE told_at IS NULL ORDER BY at LIMIT 1`).Scan(&agency, &staff, &trip, &day)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		var out struct{ Written bool }
		if err := s.Access.call(ctx, "/v1/seen", map[string]any{"user_id": staff, "agency_id": agency, "trip_ids": []string{trip}, "changed": false, "what": "Was shown the trip on the crew phone"}, &out); err != nil {
			return err
		}
		if _, err := s.DB.Exec(ctx, `UPDATE crew.looks SET told_at=$5 WHERE agency_id=$1 AND staff_id=$2 AND trip_id=$3 AND day=$4`, agency, staff, trip, day, s.Now()); err != nil {
			return err
		}
	}
	return nil
}
