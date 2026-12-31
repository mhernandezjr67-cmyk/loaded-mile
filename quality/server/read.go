package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"loadedmile/quality/chart"
	"loadedmile/quality/measure"
	"loadedmile/state/nemsis"
	parts "loadedmile/state/server"
	"loadedmile/state/site"
)

func unique(err error) bool {
	var e *pgconn.PgError
	return errors.As(err, &e) && e.Code == "23505"
}

func squeeze(b []byte) []byte {
	var z bytes.Buffer
	g := gzip.NewWriter(&z)
	g.Write(b) //nolint:errcheck // a Buffer never fails
	g.Close()  //nolint:errcheck // same
	return z.Bytes()
}

func open(b []byte) (*nemsis.Node, error) {
	g, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	b, err = io.ReadAll(g)
	if err != nil {
		return nil, err
	}
	return nemsis.Read(bytes.NewReader(b))
}

// Read counts what came out of a file.
type Read struct {
	New     int `json:"new"`
	Changed int `json:"changed"`
	Same    int `json:"same"`
	Reviews int `json:"reviews"` // how many new reviews were made
}

// Take keeps every care report in a NEMSIS file. trip is the ID of the one trip the
// file is about, or blank for a file from other software, where the report's own number
// is used. Who the patient is does not reach the database.
func (s *Server) Take(ctx context.Context, agency, trip string, file []byte) (Read, error) {
	var out Read
	top, err := nemsis.Read(bytes.NewReader(file))
	if err != nil {
		return out, no(400, "bad_file", "This is not a NEMSIS file: %v.", err)
	}
	if top.Name != "EMSDataSet" {
		return out, no(400, "wrong_file", "This is not a file of care reports.")
	}
	reports := []*nemsis.Node{}
	for _, h := range top.All("Header") {
		reports = append(reports, h.All("PatientCareReport")...)
	}
	facts := measure.Read(top)
	if len(reports) != len(facts) {
		return out, errors.New("reading a file gave two numbers of reports")
	}
	if len(reports) == 0 || trip != "" && len(reports) != 1 {
		return out, no(400, "no_report", "The file has %d care reports in it.", len(reports))
	}
	set, _, err := s.settings(ctx, s.DB, agency)
	if err != nil {
		return out, err
	}
	for i, r := range reports {
		id := trip
		if id == "" {
			id = facts[i].Number
		}
		if id = clip(string(site.Clean([]byte(id))), 80); id == "" {
			return out, no(400, "no_number", "Report %d in the file has no number.", i+1)
		}
		if err := s.take(ctx, agency, id, r, facts[i], set, &out); err != nil {
			return out, err
		}
	}
	return out, nil
}

func about(f *measure.Facts) string {
	d := nemsis.D()
	t := f.Complaint
	if len(f.Impressions) > 0 {
		t = d.Say("ProvidersImpression", f.Impressions[0])
	}
	if t == "" {
		t = "No impression"
	}
	who := "age " + f.Age()
	if f.Sex != "" {
		who += ", " + f.Sex
	}
	return t + ", " + who
}

func (s *Server) take(ctx context.Context, agency, trip string, r *nemsis.Node, f *measure.Facts, set Settings, out *Read) error {
	if f.Date == "" {
		return no(400, "no_date", "Report %s has no date.", trip)
	}
	chart.Hide(r)
	var b bytes.Buffer
	if err := nemsis.Write(&b, r, false); err != nil {
		return err
	}
	clean := bytes.ToValidUTF8(b.Bytes(), nil)
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var secret string
		if err := tx.QueryRow(ctx, `SELECT secret FROM quality.agencies WHERE agency_id=$1 FOR SHARE`, agency).Scan(&secret); err != nil {
			return err
		}
		// One at a time for each trip.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 7))`, agency+"\n"+trip); err != nil {
			return err
		}
		var version int
		var before []byte
		err := tx.QueryRow(ctx, `SELECT version, file FROM quality.files WHERE agency_id=$1 AND trip_id=$2 ORDER BY version DESC LIMIT 1`, agency, trip).Scan(&version, &before)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if version > 0 {
			g, err := gzip.NewReader(bytes.NewReader(before))
			if err != nil {
				return err
			}
			was, err := io.ReadAll(g)
			if err != nil {
				return err
			}
			if bytes.Equal(was, clean) {
				out.Same++
				return nil
			}
			out.Changed++
		} else {
			out.New++
		}
		version++
		now := s.Now()
		if _, err := tx.Exec(ctx, `INSERT INTO quality.files VALUES ($1,$2,$3,$4,$5)`, agency, trip, version, now, squeeze(clean)); err != nil {
			return err
		}
		results := measure.Look(f)
		why := measure.Why(f)
		reasons, err := json.Marshal(why)
		if err != nil {
			return err
		}
		if f.Crew == nil {
			f.Crew = []string{}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO quality.charts VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT (agency_id, trip_id) DO UPDATE SET version=EXCLUDED.version, service_date=EXCLUDED.service_date, run_number=EXCLUDED.run_number, unit=EXCLUDED.unit, crew=EXCLUDED.crew, about=EXCLUDED.about, has=EXCLUDED.has, reasons=EXCLUDED.reasons, read_at=EXCLUDED.read_at`,
			agency, trip, version, f.Date, f.Number, f.Unit, f.Crew, about(f), present(r), reasons, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM quality.results WHERE agency_id=$1 AND trip_id=$2`, agency, trip); err != nil {
			return err
		}
		nth := map[string]int{}
		var batch pgx.Batch
		for _, x := range results {
			nth[x.ID]++
			batch.Queue(`INSERT INTO quality.results VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, agency, trip, x.ID, nth[x.ID], f.Date, x.Met, x.Group, x.Why)
		}
		if err := tx.SendBatch(ctx, &batch).Close(); err != nil {
			return err
		}
		picked, first := choose(set, secret, trip, why, results)
		if len(picked) == 0 {
			return nil
		}
		made, err := s.queue(ctx, tx, agency, trip, picked, first, set, now)
		if made {
			out.Reviews++
		}
		return err
	})
}

// queue makes a review, or adds to the reasons of one that nobody has begun.
func (s *Server) queue(ctx context.Context, tx pgx.Tx, agency, trip string, picked []measure.Found, first bool, set Settings, now time.Time) (bool, error) {
	b, err := json.Marshal(picked)
	if err != nil {
		return false, err
	}
	days := set.Days
	if first {
		days = set.FirstDays
	}
	got, err := tx.Exec(ctx, `INSERT INTO quality.reviews (agency_id, trip_id, status, reasons, first, made_at, due) VALUES ($1,$2,'waiting',$3,$4,$5,$6)
		ON CONFLICT (agency_id, trip_id) DO NOTHING`, agency, trip, b, first, now, now.In(s.Zone).AddDate(0, 0, days).Format(time.DateOnly))
	if err != nil {
		return false, err
	}
	if got.RowsAffected() > 0 {
		return true, nil
	}
	_, err = tx.Exec(ctx, `UPDATE quality.reviews SET reasons=$3, first=first OR $4 WHERE agency_id=$1 AND trip_id=$2 AND status='waiting' AND person_id IS NULL AND NOT reasons @> '[{"code":"hand"}]'`, agency, trip, b, first)
	return false, err
}

// draw gives a chart its place in a lot that is the same each time it is drawn.
func draw(secret, what, trip string) float64 {
	h := sha256.Sum256([]byte(secret + "\n" + what + "\n" + trip))
	return float64(binary.BigEndian.Uint64(h[:8])>>11) / (1 << 53)
}

// choose says why a person should review a chart, or nothing.
func choose(set Settings, secret, trip string, why []measure.Found, results []measure.Result) (out []measure.Found, first bool) {
	out = []measure.Found{}
	for _, w := range why {
		r := set.Rules[w.Code]
		if !r.On || draw(secret, w.Code, trip)*100 >= float64(r.Share) {
			continue
		}
		out = append(out, w)
		first = first || r.First
	}
	for _, x := range results {
		if !x.Met && slices.Contains(set.Missed, x.ID) {
			out = append(out, measure.Found{Code: "missed", Detail: x.ID + ": " + x.Why})
		}
	}
	if draw(secret, "random", trip)*100 < float64(set.Random) {
		out = append(out, measure.Found{Code: "random", Detail: ""})
	}
	return out, first
}

// present lists the fields that the measures rest on and this chart has filled in.
func present(r *nemsis.Node) []string {
	have := map[string]bool{}
	r.Walk(func(n *nemsis.Node) {
		if len(n.Kids) == 0 && strings.TrimSpace(n.Text) != "" {
			have[n.Name] = true
		}
	})
	out := []string{}
	for _, m := range measure.All {
		for _, f := range m.Needs {
			if have[f] && !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	slices.Sort(out)
	return out
}

// Work reads what is new and tops up the random sample. It is called again and again.
func (s *Server) Work(ctx context.Context) error {
	s.tick.Lock()
	defer s.tick.Unlock()
	var errs []error
	if s.Charts != nil {
		all, err := s.Charts.Agencies(ctx)
		errs = append(errs, err)
		for _, a := range all {
			if err := s.AddAgency(ctx, a.AgencyID, a.Name); err != nil {
				errs = append(errs, err)
				continue
			}
			for _, c := range a.Crew {
				id := c.StateID
				if len(id) < 2 {
					id = c.UserID
				}
				errs = append(errs, s.NameCrew(ctx, a.AgencyID, id, strings.TrimSpace(c.First+" "+c.Last)))
			}
			err := s.follow(ctx, a.AgencyID)
			said := ""
			if err != nil {
				said = err.Error()
			}
			_, e := s.DB.Exec(ctx, `UPDATE quality.agencies SET read_at=CASE WHEN $2='' THEN $3 ELSE read_at END, read_error=$2 WHERE agency_id=$1`, a.AgencyID, said, s.Now())
			errs = append(errs, err, e)
		}
	}
	errs = append(errs, s.topUp(ctx))
	return errors.Join(errs...)
}

// follow reads an agency's finished charts from where it left off.
func (s *Server) follow(ctx context.Context, agency string) error {
	var seq int64
	if err := s.DB.QueryRow(ctx, `SELECT chart_seq FROM quality.agencies WHERE agency_id=$1`, agency).Scan(&seq); err != nil {
		return err
	}
	rows, err := s.Charts.After(ctx, agency, seq)
	if err != nil {
		return err
	}
	slices.SortFunc(rows, func(a, b parts.ChartRow) int { return int(a.LastSeq - b.LastSeq) })
	for _, r := range rows {
		b, err := s.Charts.File(ctx, agency, r.TripID)
		if err != nil {
			return fmt.Errorf("chart %s: %w", r.TripID, err)
		}
		if _, err := s.Take(ctx, agency, r.TripID, b); err != nil {
			var bad *Refusal
			if !errors.As(err, &bad) {
				return err
			}
			// One chart that cannot be read must not hold up the ones after it.
			s.Log("chart %s of %s was left out: %v", r.TripID, agency, err)
			if err := s.event(ctx, s.DB, &Person{AgencyID: agency}, "left_out", r.TripID, bad.Words); err != nil {
				return err
			}
		}
		if _, err := s.DB.Exec(ctx, `UPDATE quality.agencies SET chart_seq=$2 WHERE agency_id=$1`, agency, r.LastSeq); err != nil {
			return err
		}
	}
	return nil
}

// topUp gives every crew member the number of reviews the director set for each month,
// once the month has been over for 5 days, by picking more of their charts by chance.
func (s *Server) topUp(ctx context.Context) error {
	now := s.Now().In(s.Zone)
	last := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, s.Zone).AddDate(0, -1, 0)
	if now.Day() <= 5 {
		last = last.AddDate(0, -1, 0)
	}
	month := last.Format("2006-01")
	rows, err := s.DB.Query(ctx, `SELECT agency_id FROM quality.agencies a WHERE NOT EXISTS (SELECT 1 FROM quality.months m WHERE m.agency_id=a.agency_id AND m.month=$1)`, month)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := s.TopUp(ctx, id, month); err != nil {
			return err
		}
	}
	return nil
}

// TopUp does it for one agency and month.
func (s *Server) TopUp(ctx context.Context, agency, month string) (added int, err error) {
	from, err := time.Parse("2006-01", month)
	if err != nil {
		return 0, no(400, "bad_month", "A month looks like 2026-12.")
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var secret string
		if err := tx.QueryRow(ctx, `SELECT secret FROM quality.agencies WHERE agency_id=$1 FOR UPDATE`, agency).Scan(&secret); err != nil {
			return err
		}
		set, _, err := s.settings(ctx, tx, agency)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT c.trip_id, c.crew, r.trip_id IS NOT NULL FROM quality.charts c LEFT JOIN quality.reviews r USING (agency_id, trip_id) WHERE c.agency_id=$1 AND c.service_date>=$2 AND c.service_date<$3`, agency, from.Format(time.DateOnly), from.AddDate(0, 1, 0).Format(time.DateOnly))
		if err != nil {
			return err
		}
		type row struct {
			Trip string
			Crew []string
			Has  bool
		}
		all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
		if err != nil {
			return err
		}
		slices.SortFunc(all, func(a, b row) int {
			x, y := draw(secret, "month", a.Trip), draw(secret, "month", b.Trip)
			if x < y {
				return -1
			}
			return 1
		})
		have := map[string]int{}
		crew := []string{}
		for _, r := range all {
			for _, c := range r.Crew {
				if _, ok := have[c]; !ok {
					have[c] = 0
					crew = append(crew, c)
				}
				if r.Has {
					have[c]++
				}
			}
		}
		slices.Sort(crew)
		now := s.Now()
		for _, c := range crew {
			for i := range all {
				r := &all[i]
				if have[c] >= set.Least {
					break
				}
				if r.Has || !slices.Contains(r.Crew, c) {
					continue
				}
				if _, err := s.queue(ctx, tx, agency, r.Trip, []measure.Found{{Code: "random", Detail: "To reach the monthly number"}}, false, set, now); err != nil {
					return err
				}
				r.Has = true
				added++
				for _, x := range r.Crew {
					have[x]++
				}
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO quality.months VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, agency, month, now, added)
		return err
	})
	return added, err
}

// Run works until the program ends.
func (s *Server) Run(ctx context.Context, every time.Duration) {
	said := ""
	for {
		err := s.Work(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil && err.Error() != said {
			said = err.Error()
			s.Log("%v", err)
		} else if err == nil {
			said = ""
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
