package server

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

// Clocked is one person's time on one shift, as they pressed it.
type Clocked struct {
	AgencyID string     `json:"agency_id"`
	StaffID  string     `json:"staff_id"`
	ShiftID  string     `json:"shift_id"`
	In       time.Time  `json:"in_at"`
	Out      *time.Time `json:"out_at"` // null while they are at work
}

// Call is the time a crew was busy with one trip: from the moment they were told, or
// from their first step, to their last one.
type Call struct {
	AgencyID string     `json:"agency_id"`
	ShiftID  string     `json:"shift_id"`
	TripID   string     `json:"trip_id"`
	From     time.Time  `json:"from_at"`
	To       *time.Time `json:"to_at"` // null while it goes on
}

// TimeLog gives who was at work and when each crew was called out, for every shift that
// anyone was on between two moments.
func (s *Server) TimeLog(ctx context.Context, from, to time.Time) (clocks []Clocked, calls []Call, err error) {
	const during = `SELECT DISTINCT shift_id FROM crew.clock WHERE in_at<$2 AND coalesce(out_at,'infinity')>=$1`
	rows, err := s.DB.Query(ctx, `SELECT agency_id, staff_id, shift_id, in_at, out_at FROM crew.clock WHERE shift_id IN (`+during+`) ORDER BY in_at, staff_id`, from, to)
	if err != nil {
		return nil, nil, err
	}
	if clocks, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Clocked]); err != nil {
		return nil, nil, err
	}
	rows, err = s.DB.Query(ctx, `SELECT x.agency_id, x.shift_id, x.trip_id, least(min(x.at), min(c.first_at)), CASE WHEN bool_or(x.step='completed') OR max(x.at)<$3 THEN max(x.at) END
		FROM crew.steps x LEFT JOIN crew.calls c USING (trip_id, shift_id) WHERE x.shift_id IN (`+during+`) GROUP BY 1,2,3 ORDER BY 4,3`, from, to, s.Now().Add(-6*time.Hour))
	if err != nil {
		return nil, nil, err
	}
	calls, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Call])
	return clocks, calls, err
}

// getTimeLog is for a program, not a person.
func (s *Server) getTimeLog(_ http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.program(r); err != nil {
		return nil, err
	}
	from, err1 := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
	to, err2 := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
	if err1 != nil || err2 != nil || !to.After(from) || to.Sub(from) > 62*24*time.Hour {
		return nil, problem{400, "bad_time", "from and to are times such as 2026-12-31T00:00:00-06:00, no more than 62 days apart."}
	}
	clocks, calls, err := s.TimeLog(r.Context(), from, to)
	return map[string]any{"clocks": clocks, "calls": calls}, err
}
