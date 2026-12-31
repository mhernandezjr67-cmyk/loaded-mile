package books

import "context"

// RunState is one dispatched run and what became of it.
type RunState struct {
	RunID       string `json:"run_id"`
	ServiceDate string `json:"service_date"`
	Time        string `json:"time"`
	Unit        string `json:"unit"`
	Call        string `json:"call"`
	Outcome     string `json:"outcome"`
	TripID      string `json:"trip_id"`
	State       string `json:"state"` // billed, working, reason or missing
	Why         string `json:"why"`
	By          string `json:"by"`
	Asked       bool   `json:"asked"` // a request for its chart is open
}

// The rule: a run is accounted for when it has a charge in the books, someone is
// working it, or there is a written reason. A trip that only says it was billed,
// without a charge, is missing. A chart gets three days to arrive.
const runSQL = `SELECT r.run_id, r.service_date::text, r.time, r.unit, r.call, r.outcome, coalesce(t.trip_id,''),
	CASE WHEN t.trip_id IS NOT NULL THEN CASE
			WHEN t.status='not_billed' THEN 'reason'
			WHEN c.trip_id IS NOT NULL THEN 'billed'
			WHEN t.status IN ('checking','waiting_for_paper') THEN 'working'
			WHEN r.reason<>'' THEN 'reason'
			WHEN t.status='closed' AND t.reason<>'' THEN 'reason'
			WHEN t.status='waiting_for_chart' AND r.service_date > $4::date - 3 THEN 'working'
			ELSE 'missing' END
		WHEN r.reason<>'' OR r.outcome<>'transported' THEN 'reason' WHEN r.service_date > $4::date - 3 THEN 'working' ELSE 'missing' END,
	CASE WHEN t.trip_id IS NOT NULL AND t.status='not_billed' THEN t.reason WHEN c.trip_id IS NOT NULL THEN '' WHEN r.reason<>'' THEN r.reason
		WHEN t.trip_id IS NOT NULL AND t.status='closed' THEN t.reason WHEN t.trip_id IS NOT NULL AND t.status='waiting_for_chart' THEN 'No chart yet'
		WHEN t.trip_id IS NOT NULL AND t.status NOT IN ('checking','waiting_for_paper') THEN 'Marked as billed, but no charge is in the books'
		WHEN t.trip_id IS NULL AND r.outcome='transported' AND r.service_date > $4::date - 3 THEN 'No chart yet'
		WHEN t.trip_id IS NULL AND r.outcome='transported' THEN 'No chart, no bill and no reason' ELSE '' END,
	r.reason_by, EXISTS (SELECT 1 FROM requests q WHERE q.agency_id=r.agency_id AND q.run_id=r.run_id AND q.status IN ('open','sent'))
	FROM runs r LEFT JOIN trips t ON t.agency_id=r.agency_id AND t.trip_id=r.trip_id
	LEFT JOIN LATERAL (SELECT e.trip_id FROM entries e WHERE e.agency_id=r.agency_id AND e.trip_id=r.trip_id AND e.kind='charge' LIMIT 1) c ON true
	WHERE r.agency_id=$1 AND r.service_date BETWEEN $2 AND $3 ORDER BY r.service_date DESC, r.time DESC, r.run_id`

func (t *Tx) runs(from, to string) ([]RunState, error) {
	l, err := rowsOf[RunState](t, runSQL, t.Agency.ID, from, to, t.Today)
	for i := range l {
		if l[i].State == "reason" && l[i].Why == "" {
			l[i].Why, l[i].By = OutcomeWords[l[i].Outcome], "Dispatch"
		}
	}
	return l, err
}

// RunCheck compares the dispatch log with the trips and the books.
type RunCheck struct {
	Runs     []RunState     `json:"runs"`
	Counts   map[string]int `json:"counts"`
	Unlisted []string       `json:"trips_without_a_run"`
}

func countRuns(l []RunState) map[string]int {
	m := map[string]int{"billed": 0, "working": 0, "reason": 0, "missing": 0}
	for _, r := range l {
		m[r.State]++
	}
	return m
}

// Runs checks every run between two dates.
func (s *Service) Runs(ctx context.Context, v *Viewer, agency, from, to string) (*RunCheck, error) {
	if err := v.can(agency, "see"); err != nil {
		return nil, err
	}
	if !goodDay(from) || !goodDay(to) {
		return nil, bad("bad_date", "Dates must be written YYYY-MM-DD.")
	}
	out := &RunCheck{}
	return out, s.In(ctx, agency, func(t *Tx) (err error) {
		if out.Runs, err = t.runs(from, to); err != nil {
			return
		}
		out.Counts = countRuns(out.Runs)
		rows, err := rowsOf[struct{ ID string }](t, `SELECT t.trip_id FROM trips t WHERE t.agency_id=$1 AND t.service_date BETWEEN $2 AND $3
			AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.agency_id=t.agency_id AND r.trip_id=t.trip_id) ORDER BY 1 LIMIT 200`, agency, from, to)
		out.Unlisted = []string{}
		for _, r := range rows {
			out.Unlisted = append(out.Unlisted, r.ID)
		}
		return
	})
}

// ExplainRun writes down why a run will not be billed.
func (s *Service) ExplainRun(ctx context.Context, v *Viewer, agency, run, reason string) error {
	if err := v.can(agency, "work"); err != nil {
		return err
	}
	if len(reason) < 5 || len(reason) > 300 {
		return bad("reason_missing", "Say why it will not be billed, and who confirmed it.")
	}
	return s.In(ctx, agency, func(t *Tx) error {
		tag, err := t.Exec(ctx, "UPDATE runs SET reason=$3, reason_by=$4 WHERE agency_id=$1 AND run_id=$2", agency, run, reason, v.Name)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if err := t.exec("UPDATE requests SET status='cancelled', note='No longer needed' WHERE agency_id=$1 AND run_id=$2 AND status IN ('open','sent')", agency, run); err != nil {
			return err
		}
		return t.log(v.Name, "run.explained", run, map[string]string{"reason": reason})
	})
}
