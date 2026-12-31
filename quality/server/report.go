package server

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/quality/measure"
	"loadedmile/quality/stats"
	"loadedmile/state/nemsis"
)

// Score is one measure over a time, with how sure it is.
type Score struct {
	ID     string  `json:"id"`
	Title  string  `json:"title"`
	Met    int     `json:"met"`
	Of     int     `json:"of"`
	Low    float64 `json:"low"`  // the 95 percent range, from 0 to 1
	High   float64 `json:"high"` //
	Signal string  `json:"signal"`
	All    *Score  `json:"all,omitempty"` // the whole agency, beside one person's
}

// Line is one measure's row in the report.
type Line struct {
	Score
	Asks    string        `json:"asks"`
	Unit    string        `json:"unit"`   // charts or procedures
	Goal    int           `json:"goal"`   // percent, or 0
	Months  []stats.Point `json:"months"` // as the report's months
	Usual   stats.Point   `json:"usual"`  // the twelve months before this one, together
	Adult   stats.Point   `json:"adult"`
	Child   stats.Point   `json:"child"`
	Missing []string      `json:"missing"` // names of fields it looks at that no chart of these months has
}

// Report is one month for the medical director.
type Report struct {
	Agency  string         `json:"agency"`
	Month   string         `json:"month"`
	Months  []string       `json:"months"` // the month and the twelve before it
	Charts  []int          `json:"charts"` // as months
	Lines   []Line         `json:"measures"`
	Reviews ReviewCount    `json:"reviews"`
	Reasons map[string]int `json:"reasons"` // the month's reviews, by reason
	Open    int            `json:"open_tasks"`
	Late    int            `json:"late_tasks"`
}

// ReviewCount is the month's reviewing, by the date of the call.
type ReviewCount struct {
	Made     int            `json:"made"`
	Done     int            `json:"done"`
	Outcomes map[string]int `json:"outcomes"`
	No       []QuestionNo   `json:"answered_no"` // questions answered with no, most often first
	Days     *float64       `json:"days"`        // from the call to the end of the review, the middle one
	Letters  int            `json:"letters"`     // calls whose crew got a message
}

// QuestionNo is how often a question was answered with no.
type QuestionNo struct {
	Text string `json:"text"`
	No   int    `json:"no"`
	Of   int    `json:"of"`
}

func monthStart(month string) (time.Time, error) {
	t, err := time.Parse("2006-01", month)
	if err != nil || t.Year() < 2015 || t.Year() > 2100 {
		return t, no(400, "bad_month", "A month looks like 2026-12.")
	}
	return t, nil
}

// Months lists the months that have charts, newest first.
func (s *Server) Months(ctx context.Context, agency string) ([]string, error) {
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT to_char(service_date,'YYYY-MM') FROM quality.charts WHERE agency_id=$1 ORDER BY 1 DESC`, agency)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

const back = 12

type cell struct {
	Measure, Month, Group string
	Met, Of               int
}

// Report makes the month's report.
func (s *Server) Report(ctx context.Context, agency, month string) (*Report, error) {
	end, err := monthStart(month)
	if err != nil {
		return nil, err
	}
	set, _, err := s.settings(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	from, until := end.AddDate(0, -back, 0).Format(time.DateOnly), end.AddDate(0, 1, 0).Format(time.DateOnly)
	r := &Report{Month: month, Months: []string{}, Charts: make([]int, back+1), Lines: []Line{}, Reasons: map[string]int{}}
	at := map[string]int{}
	for i := range back + 1 {
		m := end.AddDate(0, i-back, 0).Format("2006-01")
		at[m] = i
		r.Months = append(r.Months, m)
	}
	if err := s.DB.QueryRow(ctx, `SELECT name FROM quality.agencies WHERE agency_id=$1`, agency).Scan(&r.Agency); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT to_char(service_date,'YYYY-MM'), count(*)::int FROM quality.charts WHERE agency_id=$1 AND service_date>=$2 AND service_date<$3 GROUP BY 1`, agency, from, until)
	if err != nil {
		return nil, err
	}
	var m string
	var n int
	if _, err := pgx.ForEachRow(rows, []any{&m, &n}, func() error { r.Charts[at[m]] = n; return nil }); err != nil {
		return nil, err
	}
	rows, err = s.DB.Query(ctx, `SELECT measure, to_char(service_date,'YYYY-MM'), grp, (count(*) FILTER (WHERE met))::int, count(*)::int FROM quality.results WHERE agency_id=$1 AND service_date>=$2 AND service_date<$3 GROUP BY 1,2,3`, agency, from, until)
	if err != nil {
		return nil, err
	}
	cells, err := pgx.CollectRows(rows, pgx.RowToStructByPos[cell])
	if err != nil {
		return nil, err
	}
	rows, err = s.DB.Query(ctx, `SELECT DISTINCT unnest(has) FROM quality.charts WHERE agency_id=$1 AND service_date>=$2 AND service_date<$3`, agency, from, until)
	if err != nil {
		return nil, err
	}
	has, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	any_ := slices.Max(r.Charts) > 0
	for _, d := range measure.All {
		l := Line{Score: Score{ID: d.ID, Title: d.Title}, Asks: d.Asks, Unit: d.Of, Goal: set.Goals[d.ID], Months: make([]stats.Point, back+1), Missing: []string{}}
		for _, c := range cells {
			if c.Measure != d.ID {
				continue
			}
			i := at[c.Month]
			l.Months[i].Met += c.Met
			l.Months[i].Of += c.Of
			if i == back && c.Group == "adult" {
				l.Adult = stats.Point{Met: c.Met, Of: c.Of}
			} else if i == back && c.Group == "child" {
				l.Child = stats.Point{Met: c.Met, Of: c.Of}
			}
		}
		now := l.Months[back]
		l.Met, l.Of = now.Met, now.Of
		l.Low, l.High = stats.Range(l.Met, l.Of)
		l.Signal = stats.Signal(l.Months)
		for _, p := range l.Months[:back] {
			l.Usual.Met += p.Met
			l.Usual.Of += p.Of
		}
		for _, f := range d.Needs {
			if any_ && !slices.Contains(has, f) {
				l.Missing = append(l.Missing, nemsis.D().Title(f))
			}
		}
		r.Lines = append(r.Lines, l)
	}
	if err := s.reviewed(ctx, agency, end, r); err != nil {
		return nil, err
	}
	err = s.DB.QueryRow(ctx, `SELECT count(*)::int, (count(*) FILTER (WHERE due<$2::date))::int FROM quality.tasks WHERE agency_id=$1 AND done_at IS NULL`, agency, s.today()).Scan(&r.Open, &r.Late)
	return r, err
}

func (s *Server) reviewed(ctx context.Context, agency string, month time.Time, r *Report) error {
	c := &r.Reviews
	c.Outcomes, c.No = map[string]int{}, []QuestionNo{}
	rows, err := s.DB.Query(ctx, `SELECT r.status, r.outcome, r.reasons, r.answers, r.done_at, c.service_date, EXISTS (SELECT 1 FROM quality.notes n WHERE n.agency_id=r.agency_id AND n.trip_id=r.trip_id AND n.kind='crew')
		FROM quality.reviews r JOIN quality.charts c USING (agency_id, trip_id) WHERE r.agency_id=$1 AND c.service_date>=$2 AND c.service_date<$3`, agency, month.Format(time.DateOnly), month.AddDate(0, 1, 0).Format(time.DateOnly))
	if err != nil {
		return err
	}
	var status, outcome string
	var reasons []measure.Found
	var answers []Answer
	var done *time.Time
	var date time.Time
	var told bool
	var days []float64
	asked := map[string]*QuestionNo{}
	_, err = pgx.ForEachRow(rows, []any{&status, &outcome, &reasons, &answers, &done, &date, &told}, func() error {
		c.Made++
		seen := map[string]bool{}
		for _, x := range reasons {
			if !seen[x.Code] {
				r.Reasons[x.Code]++
				seen[x.Code] = true
			}
		}
		if told {
			c.Letters++
		}
		if status != "done" {
			return nil
		}
		c.Done++
		c.Outcomes[outcome]++
		if done != nil {
			days = append(days, max(0, done.Sub(date).Hours()/24))
		}
		for _, a := range answers {
			if a.Answer != "yes" && a.Answer != "no" {
				continue
			}
			if asked[a.ID] == nil {
				asked[a.ID] = &QuestionNo{Text: a.Text}
			}
			asked[a.ID].Of++
			if a.Answer == "no" {
				asked[a.ID].No++
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, a := range asked {
		if a.No > 0 {
			c.No = append(c.No, *a)
		}
	}
	slices.SortFunc(c.No, func(a, b QuestionNo) int {
		if a.No != b.No {
			return b.No - a.No
		}
		if a.Text < b.Text {
			return -1
		}
		return 1
	})
	if len(days) > 0 {
		slices.Sort(days)
		m := days[len(days)/2]
		c.Days = &m
	}
	return nil
}

// Missed is one chart that did not meet a measure.
type Missed struct {
	TripID      string   `json:"trip_id"`
	RunNumber   string   `json:"run_number"`
	ServiceDate string   `json:"service_date"`
	About       string   `json:"about"`
	Crew        []string `json:"crew"`
	Why         string   `json:"why"`
	Review      string   `json:"review"` // its status, or blank
}

// Measure gives one measure in full: the charts that did not meet it in a month, and for
// the medical director each crew member's year.
func (s *Server) Measure(ctx context.Context, p *Person, id, month string) (map[string]any, error) {
	if measure.ByID(id) == nil {
		return nil, no(404, "no_measure", "There is no measure called %s.", clip(id, 40))
	}
	start, err := monthStart(month)
	if err != nil {
		return nil, err
	}
	until := start.AddDate(0, 1, 0).Format(time.DateOnly)
	rows, err := s.DB.Query(ctx, `SELECT x.trip_id, c.run_number, to_char(c.service_date,'YYYY-MM-DD'), c.about, c.crew, x.why, coalesce(r.status,'') FROM quality.results x JOIN quality.charts c USING (agency_id, trip_id) LEFT JOIN quality.reviews r USING (agency_id, trip_id)
		WHERE x.agency_id=$1 AND x.measure=$2 AND NOT x.met AND x.service_date>=$3 AND x.service_date<$4 ORDER BY x.service_date DESC, x.trip_id, x.n LIMIT 300`, p.AgencyID, id, start.Format(time.DateOnly), until)
	if err != nil {
		return nil, err
	}
	missed, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Missed])
	if err != nil {
		return nil, err
	}
	out := map[string]any{"missed": missed, "months": back}
	if p.Role != "director" {
		return out, nil
	}
	crew, err := s.byCrew(ctx, p.AgencyID, id, start.AddDate(0, 1-back, 0).Format(time.DateOnly), until)
	out["crew"] = crew
	return out, err
}

// CrewScore is one crew member's part in a measure. The whole crew of a call shares it.
type CrewScore struct {
	CrewID string  `json:"crew_id"`
	Name   string  `json:"name"`
	Met    int     `json:"met"`
	Of     int     `json:"of"`
	Low    float64 `json:"low"`
	High   float64 `json:"high"`
	Signal string  `json:"signal"` // up or down, when it is not chance beside everyone else
}

func (s *Server) byCrew(ctx context.Context, agency, id, from, until string) ([]CrewScore, error) {
	rows, err := s.DB.Query(ctx, `SELECT m.crew_id, coalesce(w.name, m.crew_id), (count(*) FILTER (WHERE x.met))::int, count(*)::int
		FROM quality.results x JOIN quality.charts c USING (agency_id, trip_id) CROSS JOIN LATERAL unnest(c.crew) AS m(crew_id) LEFT JOIN quality.crew w ON w.agency_id=x.agency_id AND w.crew_id=m.crew_id
		WHERE x.agency_id=$1 AND x.measure=$2 AND x.service_date>=$3 AND x.service_date<$4 GROUP BY 1,2 ORDER BY 2`, agency, id, from, until)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (CrewScore, error) {
		var c CrewScore
		return c, r.Scan(&c.CrewID, &c.Name, &c.Met, &c.Of)
	})
	if err != nil {
		return nil, err
	}
	var met, of int
	if err := s.DB.QueryRow(ctx, `SELECT (count(*) FILTER (WHERE met))::int, count(*)::int FROM quality.results WHERE agency_id=$1 AND measure=$2 AND service_date>=$3 AND service_date<$4`, agency, id, from, until).Scan(&met, &of); err != nil {
		return nil, err
	}
	for i := range all {
		c := &all[i]
		c.Low, c.High = stats.Range(c.Met, c.Of)
		c.Signal = beside(c.Met, c.Of, met-c.Met, of-c.Of)
	}
	return all, nil
}

// beside says whether one person's share is unlike everyone else's by more than chance.
// With fewer than 10 calls of their own or 30 of others it says nothing.
func beside(met, of, othersMet, others int) string {
	if of < 10 || others < 30 {
		return ""
	}
	fewer, more := stats.Tail(met, of, float64(othersMet)/float64(others))
	switch {
	case fewer < stats.Rare:
		return "down"
	case more < stats.Rare:
		return "up"
	}
	return ""
}

// own gives a crew member their last twelve months beside the whole agency's.
func (s *Server) own(ctx context.Context, p *Person) ([]Score, error) {
	now := s.Now().In(s.Zone)
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1-back, 0).Format(time.DateOnly)
	rows, err := s.DB.Query(ctx, `SELECT x.measure, (count(*) FILTER (WHERE x.met AND c.crew @> ARRAY[$3]))::int, (count(*) FILTER (WHERE c.crew @> ARRAY[$3]))::int, (count(*) FILTER (WHERE x.met))::int, count(*)::int
		FROM quality.results x JOIN quality.charts c USING (agency_id, trip_id) WHERE x.agency_id=$1 AND x.service_date>=$2 GROUP BY 1`, p.AgencyID, from, p.CrewID)
	if err != nil {
		return nil, err
	}
	out := []Score{}
	var id string
	var met, of, allMet, all int
	if _, err := pgx.ForEachRow(rows, []any{&id, &met, &of, &allMet, &all}, func() error {
		d := measure.ByID(id)
		if of == 0 || d == nil {
			return nil
		}
		x := Score{ID: id, Title: d.Title, Met: met, Of: of, All: &Score{ID: id, Title: d.Title, Met: allMet, Of: all}}
		x.Low, x.High = stats.Range(met, of)
		x.All.Low, x.All.High = stats.Range(allMet, all)
		out = append(out, x)
		return nil
	}); err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b Score) int { return order(a.ID) - order(b.ID) })
	return out, nil
}

func order(id string) int {
	return slices.IndexFunc(measure.All, func(m measure.Measure) bool { return m.ID == id })
}

// CSV gives the report as a table for a spreadsheet. It names no patient and no crew.
func (r *Report) CSV() []byte {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	head := []string{"measure", "title", "month", "met", "of", "percent", "range_low", "range_high", "goal"}
	w.Write(head) //nolint:errcheck // a Buffer never fails
	for _, l := range r.Lines {
		for i, p := range l.Months {
			row := []string{l.ID, l.Title, r.Months[i], strconv.Itoa(p.Met), strconv.Itoa(p.Of), "", "", "", ""}
			if p.Of > 0 {
				lo, hi := stats.Range(p.Met, p.Of)
				row[5], row[6], row[7] = pct(float64(p.Met)/float64(p.Of)), pct(lo), pct(hi)
			}
			if l.Goal > 0 {
				row[8] = strconv.Itoa(l.Goal)
			}
			w.Write(row) //nolint:errcheck // same
		}
	}
	w.Flush()
	return b.Bytes()
}

func pct(v float64) string { return fmt.Sprintf("%.1f", v*100) }
