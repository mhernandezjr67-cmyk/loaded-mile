package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/claims/engine"
	"loadedmile/intake/care"
)

// Run is one line of what dispatch says happened.
type Run struct {
	Key       string `json:"run_key"`
	Number    string `json:"run_number"`
	Unit      string `json:"unit"`
	Date      string `json:"date"`
	SentAt    string `json:"sent_at,omitempty"`   // when the unit was sent
	TripID    string `json:"trip_id,omitempty"`   // the id our dispatch gave it
	Cancelled bool   `json:"cancelled,omitempty"` // called off, so no report is due
	Note      string `json:"note,omitempty"`

	State     string `json:"state,omitempty"` // reported, late, not_yet_due, excused or cancelled
	HoursLate int    `json:"hours_late,omitempty"`
	Excused   string `json:"excused,omitempty"`
	ExcusedBy string `json:"excused_by,omitempty"`
}

// SaveRuns adds runs or changes ones already here. Sending a list twice changes nothing.
func (d *Desk) SaveRuns(ctx context.Context, agency string, runs []Run, who string) (added int, err error) {
	return added, d.change(ctx, agency, func(j *job) error {
		s, err := j.settings()
		if err != nil {
			return err
		}
		zone, err := time.LoadLocation(s.TimeZone)
		if err != nil {
			return err
		}
		for i, r := range runs {
			r.Number, r.Unit = strings.TrimSpace(r.Number), strings.TrimSpace(r.Unit)
			if r.Number == "" || !engine.Date(r.Date).Valid() {
				return bad("bad_run", "Run %d of the list needs a run_number and a date written YYYY-MM-DD.", i+1)
			}
			if r.TripID != "" && !idRE.MatchString(r.TripID) {
				return bad("bad_run", "Run %s has a trip_id that is not letters, digits, - and _.", r.Number)
			}
			var sent *time.Time
			if r.SentAt != "" {
				t, err := time.Parse(time.RFC3339, r.SentAt)
				if err != nil {
					if t, err = time.ParseInLocation("2006-01-02T15:04", r.SentAt, zone); err != nil {
						return bad("bad_run", "Run %s: sent_at must be a time such as 2026-12-30T14:05:00-06:00.", r.Number)
					}
				}
				sent = &t
			}
			r.Key = r.Date + "|" + r.Number + "|" + strings.ToLower(r.Unit)
			tag, err := j.tx.Exec(ctx, `INSERT INTO intake.run (agency_id, run_key, run, unit, day, sent_at, trip_id, needs, doc) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING`,
				agency, r.Key, r.Number, r.Unit, r.Date, sent, r.TripID, !r.Cancelled, r)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 1 {
				added++
				continue
			}
			if _, err := j.tx.Exec(ctx, "UPDATE intake.run SET sent_at = coalesce($3, sent_at), trip_id = CASE WHEN $4 = '' THEN trip_id ELSE $4 END, needs = $5, doc = $6 WHERE agency_id = $1 AND run_key = $2", agency, r.Key, sent, r.TripID, !r.Cancelled, r); err != nil {
				return err
			}
		}
		return j.log("", who, "runs", map[string]any{"runs": len(runs), "added": added})
	})
}

// covered says whether a report came for run r. A unit is only compared when
// dispatch sent more than one to the call, because the two systems may name it differently.
const covered = `EXISTS (SELECT 1 FROM intake.trip t WHERE t.agency_id = r.agency_id AND (t.run = r.run AND t.run <> '' OR t.incident = r.run AND t.incident <> '')
	AND (t.day = '' OR abs(t.day::date - r.day::date) <= 1)
	AND (r.unit = '' OR t.unit = '' OR lower(t.unit) = lower(r.unit) OR (SELECT count(*) FROM intake.run x WHERE x.agency_id = r.agency_id AND x.run = r.run AND x.day = r.day) = 1))`

const runState = `CASE WHEN NOT r.needs THEN 'cancelled' WHEN r.excused <> '' THEN 'excused' WHEN ` + covered + ` THEN 'reported'
	WHEN coalesce(r.sent_at, (r.day::date + 1)::timestamp AT TIME ZONE $2) + make_interval(hours => $3) <= $4 THEN 'late' ELSE 'not_yet_due' END`

// Runs lists runs in one state, oldest first.
func (d *Desk) Runs(ctx context.Context, agency, state string, limit int) ([]Run, error) {
	s, err := d.Settings(ctx, agency)
	if err != nil {
		return nil, err
	}
	now := d.Now()
	rows, err := d.DB.Query(ctx, `SELECT * FROM (SELECT r.run_key, r.run, r.unit, r.day, r.sent_at, r.trip_id, r.excused, r.excused_by, r.doc->>'note', `+runState+` AS state,
		(extract(epoch FROM $4 - coalesce(r.sent_at, (r.day::date + 1)::timestamp AT TIME ZONE $2)) / 3600)::int FROM intake.run r WHERE r.agency_id = $1) q WHERE $5 = '' OR state = $5 ORDER BY day, run, unit LIMIT $6`,
		agency, s.TimeZone, s.LateHours, now, state, limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(x pgx.CollectableRow) (r Run, err error) {
		var sent *time.Time
		var note *string
		var hours int
		err = x.Scan(&r.Key, &r.Number, &r.Unit, &r.Date, &sent, &r.TripID, &r.Excused, &r.ExcusedBy, &note, &r.State, &hours)
		if sent != nil {
			r.SentAt = sent.UTC().Format(time.RFC3339)
		}
		if note != nil {
			r.Note = *note
		}
		if r.State == "late" {
			r.HoursLate = hours
		}
		r.Cancelled = r.State == "cancelled"
		return
	})
	if out == nil {
		out = []Run{}
	}
	return out, err
}

// Excuse says why no report will come for a run. An empty reason takes it back.
func (d *Desk) Excuse(ctx context.Context, agency, key, reason, by string) error {
	return d.change(ctx, agency, func(j *job) error {
		tag, err := j.tx.Exec(ctx, "UPDATE intake.run SET excused = $3, excused_by = CASE WHEN $3 = '' THEN '' ELSE $4 END WHERE agency_id = $1 AND run_key = $2", agency, key, strings.TrimSpace(reason), by)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return Problem{404, "no_run", "There is no such run here."}
		}
		return j.log("", by, "excuse_run", map[string]any{"run_key": key, "reason": reason})
	})
}

// Summary counts everything. Each group adds up to its total, so nothing can
// go missing between the lines.
type Summary struct {
	AgencyID string         `json:"agency_id"`
	Name     string         `json:"name"`
	Runs     map[string]int `json:"runs"`
	AllRuns  int            `json:"all_runs"`
	Trips    map[string]int `json:"trips"`
	AllTrips int            `json:"all_trips"`
	Billable int            `json:"billable_trips"`
	NoRun    int            `json:"trips_not_on_the_run_list"`
	Asks     map[string]int `json:"questions"`
	LastFile string         `json:"last_file_at,omitempty"`
	Quiet    bool           `json:"nothing_for_a_day"` // files used to come, and stopped
}

func (d *Desk) Summary(ctx context.Context, agency string) (*Summary, error) {
	s, err := d.Settings(ctx, agency)
	if err != nil {
		return nil, err
	}
	out := &Summary{AgencyID: agency, Name: s.Name, Runs: map[string]int{"reported": 0, "late": 0, "not_yet_due": 0, "excused": 0, "cancelled": 0}, Trips: map[string]int{Waiting: 0, Ready: 0, Released: 0, Changed: 0, SetAside: 0}, Asks: map[string]int{}}
	count := func(into map[string]int, sql string, args ...any) (int, error) {
		rows, err := d.DB.Query(ctx, sql, args...)
		if err != nil {
			return 0, err
		}
		all := 0
		var k string
		var n int
		_, err = pgx.ForEachRow(rows, []any{&k, &n}, func() error { into[k] = n; all += n; return nil })
		return all, err
	}
	if out.AllRuns, err = count(out.Runs, "SELECT state, count(*) FROM (SELECT "+runState+" AS state FROM intake.run r WHERE r.agency_id = $1) q GROUP BY 1", agency, s.TimeZone, s.LateHours, d.Now()); err != nil {
		return nil, err
	}
	if out.AllTrips, err = count(out.Trips, "SELECT status, count(*) FROM intake.trip WHERE agency_id = $1 GROUP BY 1", agency); err != nil {
		return nil, err
	}
	if _, err = count(out.Asks, "SELECT q, count(*) FROM intake.trip, unnest(asks) q WHERE agency_id = $1 AND status <> 'set_aside' GROUP BY 1", agency); err != nil {
		return nil, err
	}
	var last *time.Time
	if err := d.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM intake.trip WHERE agency_id = $1 AND billable), (SELECT max(at) FROM intake.file WHERE agency_id = $1),
		(SELECT CASE WHEN EXISTS (SELECT 1 FROM intake.run WHERE agency_id = $1) THEN count(*) ELSE 0 END FROM intake.trip t WHERE t.agency_id = $1 AND NOT EXISTS (SELECT 1 FROM intake.run r WHERE r.agency_id = $1 AND r.run = ANY(ARRAY[t.run, t.incident])))`, agency).
		Scan(&out.Billable, &last, &out.NoRun); err != nil {
		return nil, err
	}
	if last != nil {
		out.LastFile, out.Quiet = last.UTC().Format(time.RFC3339), d.Now().Sub(*last) > 24*time.Hour
	}
	return out, nil
}

// Tick does what only time brings: it hands on trips whose waiting time is over,
// and writes the daily note about missing reports. Nothing is sent anywhere.
func (d *Desk) Tick(ctx context.Context) (handed, notes int, err error) {
	all, err := d.Agencies(ctx)
	if err != nil {
		return 0, 0, err
	}
	var errs []error
	for _, a := range all {
		if err := d.change(ctx, a.AgencyID, func(j *job) error {
			const waits = "(status = 'ready' OR status = 'waiting' AND 'other_report_missing' = ANY(asks))"
			var before, after int
			if err := j.tx.QueryRow(ctx, "SELECT coalesce(max(seq),0) FROM intake.feed WHERE agency_id = $1", a.AgencyID).Scan(&before); err != nil {
				return err
			}
			if n, err := j.rejudge("", waits); err != nil || n == 0 {
				return err
			}
			err := j.tx.QueryRow(ctx, "SELECT coalesce(max(seq),0) FROM intake.feed WHERE agency_id = $1", a.AgencyID).Scan(&after)
			handed += after - before
			return err
		}); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.AgencyID, err)) // the other agencies still get their turn
			continue
		}
		late, err := d.Runs(ctx, a.AgencyID, "late", 10_000)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if len(late) == 0 {
			continue
		}
		zone, err := time.LoadLocation(a.TimeZone)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		day := d.Now().In(zone).Format(time.DateOnly)
		tag, err := d.DB.Exec(ctx, "INSERT INTO intake.message VALUES ($1,$2,'missing_reports',$3,$4) ON CONFLICT DO NOTHING", a.AgencyID, day, d.Now(), note(a.Name, late))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		notes += int(tag.RowsAffected())
	}
	return handed, notes, errors.Join(errs...)
}

func note(agency string, late []Run) map[string]any {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d runs have no care report yet.\n\n", agency, len(late))
	for i, r := range late {
		if i == 200 {
			fmt.Fprintf(&b, "... and %d more.\n", len(late)-i)
			break
		}
		fmt.Fprintf(&b, "%s  run %s", r.Date, r.Number)
		if r.Unit != "" {
			b.WriteString("  unit " + r.Unit)
		}
		fmt.Fprintf(&b, "  %d hours\n", r.HoursLate)
	}
	b.WriteString("\nPlease finish these reports or say why there is none.")
	return map[string]any{"subject": fmt.Sprintf("%d care reports are missing", len(late)), "text": b.String(), "runs": len(late), "sent": false}
}

// ---- reading ----

// TripLine is one trip in a list.
type TripLine struct {
	TripID    string          `json:"trip_id"`
	Status    string          `json:"status"`
	Date      string          `json:"date_of_service"`
	Patient   string          `json:"patient"`
	Run       string          `json:"run_number"`
	Unit      string          `json:"unit"`
	Report    string          `json:"report_number"`
	Billable  bool            `json:"billable"`
	Version   int             `json:"report_version"`
	Questions []care.Question `json:"questions"`
}

// Trips lists trips, oldest first, a page at a time.
func (d *Desk) Trips(ctx context.Context, agency, status, find string, offset, limit int) (out []TripLine, total int, err error) {
	where := `agency_id = $1 AND ($2 = '' OR status = $2) AND ($3 = '' OR patient ILIKE '%'||$3||'%' OR run ILIKE $3||'%' OR trip_id ILIKE '%'||$3||'%' OR report ILIKE $3||'%' OR day = $3)`
	find = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(find))
	if err = d.DB.QueryRow(ctx, "SELECT count(*) FROM intake.trip WHERE "+where, agency, status, find).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := d.DB.Query(ctx, "SELECT trip_id, status, day, patient, run, unit, report, billable, version, chart->'questions' FROM intake.trip JOIN (SELECT trip_id FROM intake.trip WHERE "+where+" ORDER BY day, trip_id OFFSET $4 LIMIT $5) p USING (trip_id) WHERE agency_id = $1 ORDER BY day, trip_id", agency, status, find, offset, limit)
	if err != nil {
		return nil, 0, err
	}
	out, err = pgx.CollectRows(rows, func(x pgx.CollectableRow) (t TripLine, err error) {
		err = x.Scan(&t.TripID, &t.Status, &t.Date, &t.Patient, &t.Run, &t.Unit, &t.Report, &t.Billable, &t.Version, &t.Questions)
		return
	})
	if out == nil {
		out = []TripLine{}
	}
	return out, total, err
}

// TripPage is everything about one trip.
type TripPage struct {
	TripID      string          `json:"trip_id"`
	AgencyID    string          `json:"agency_id"`
	Status      string          `json:"status"`
	Aside       string          `json:"set_aside_because,omitempty"`
	Version     int             `json:"report_version"`
	Chart       json.RawMessage `json:"chart"`
	Answers     []Answer        `json:"answers"`
	Differences []Difference    `json:"differences,omitempty"` // between what billing has and what the newest report says
	Reports     []ReportLine    `json:"reports"`
	Log         []LogLine       `json:"log"`
}

// ReportLine is one version of the report.
type ReportLine struct {
	Version int       `json:"version"`
	FileID  string    `json:"file_id"`
	At      time.Time `json:"at"`
	Changes int       `json:"-"`
}

// LogLine is one thing that happened.
type LogLine struct {
	At     time.Time       `json:"at"`
	Who    string          `json:"who"`
	What   string          `json:"what"`
	Detail json.RawMessage `json:"detail"`
}

func (d *Desk) Trip(ctx context.Context, agency, trip string) (*TripPage, error) {
	p := &TripPage{TripID: trip, AgencyID: agency}
	var key string
	var released json.RawMessage
	err := d.DB.QueryRow(ctx, "SELECT status, aside, version, chart, answers, released, report_key FROM intake.trip WHERE agency_id = $1 AND trip_id = $2", agency, trip).Scan(&p.Status, &p.Aside, &p.Version, &p.Chart, &p.Answers, &released, &key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Problem{404, "no_trip", "There is no such trip here."}
	}
	if err != nil {
		return nil, err
	}
	if p.Status == Changed {
		var c struct {
			Trip json.RawMessage `json:"trip"`
		}
		if err := json.Unmarshal(p.Chart, &c); err != nil {
			return nil, err
		}
		p.Differences = Differences(released, c.Trip)
	}
	rows, err := d.DB.Query(ctx, "SELECT version, file_id, at FROM intake.report WHERE agency_id = $1 AND report_key = $2 ORDER BY version", agency, key)
	if err != nil {
		return nil, err
	}
	if p.Reports, err = pgx.CollectRows(rows, func(x pgx.CollectableRow) (r ReportLine, err error) {
		err = x.Scan(&r.Version, &r.FileID, &r.At)
		return
	}); err != nil {
		return nil, err
	}
	rows, err = d.DB.Query(ctx, "SELECT at, who, what, detail FROM intake.log WHERE agency_id = $1 AND trip_id = $2 ORDER BY line", agency, trip)
	if err != nil {
		return nil, err
	}
	p.Log, err = pgx.CollectRows(rows, func(x pgx.CollectableRow) (l LogLine, err error) {
		err = x.Scan(&l.At, &l.Who, &l.What, &l.Detail)
		return
	})
	return p, err
}

// FeedLine is one line of what billing reads.
type FeedLine struct {
	Seq    int64           `json:"seq"`
	TripID string          `json:"trip_id"`
	Kind   string          `json:"kind"`
	At     time.Time       `json:"at"`
	Doc    json.RawMessage `json:"doc"`
}

// Feed gives the lines after one, in order.
func (d *Desk) Feed(ctx context.Context, agency string, after int64, limit int) ([]FeedLine, error) {
	rows, err := d.DB.Query(ctx, "SELECT seq, trip_id, kind, at, doc FROM intake.feed WHERE agency_id = $1 AND seq > $2 ORDER BY seq LIMIT $3", agency, after, limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(x pgx.CollectableRow) (l FeedLine, err error) {
		err = x.Scan(&l.Seq, &l.TripID, &l.Kind, &l.At, &l.Doc)
		return
	})
	if out == nil {
		out = []FeedLine{}
	}
	return out, err
}

// FileLine is one file that came.
type FileLine struct {
	FileID  string          `json:"file_id"`
	At      time.Time       `json:"at"`
	Channel string          `json:"channel"`
	Sender  string          `json:"sender"`
	Name    string          `json:"name"`
	Result  json.RawMessage `json:"result"`
}

func (d *Desk) FileList(ctx context.Context, agency string, limit int) ([]FileLine, error) {
	rows, err := d.DB.Query(ctx, "SELECT file_id, at, channel, sender, name, result FROM intake.file WHERE agency_id = $1 ORDER BY number DESC LIMIT $2", agency, limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(x pgx.CollectableRow) (l FileLine, err error) {
		err = x.Scan(&l.FileID, &l.At, &l.Channel, &l.Sender, &l.Name, &l.Result)
		return
	})
	if out == nil {
		out = []FileLine{}
	}
	return out, err
}

// File gives a file back as it was kept, without the private numbers.
func (d *Desk) File(ctx context.Context, agency, id string) ([]byte, error) {
	var b []byte
	err := d.DB.QueryRow(ctx, "SELECT body FROM intake.file WHERE agency_id = $1 AND file_id = $2", agency, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Problem{404, "no_file", "There is no such file here."}
	}
	if err != nil {
		return nil, err
	}
	return unpack(b)
}

// Result gives the receipt of a file by its handle, for a program that asks later.
func (d *Desk) Result(ctx context.Context, handle int64) (*Receipt, string, error) {
	r := &Receipt{}
	var agency string
	err := d.DB.QueryRow(ctx, "SELECT result, agency_id FROM intake.file WHERE number = $1", handle).Scan(r, &agency)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", Problem{404, "no_file", "There is no such file here."}
	}
	return r, agency, err
}

// Message is a note that would be sent. This part sends nothing.
type Message struct {
	Day  string          `json:"day"`
	Kind string          `json:"kind"`
	Body json.RawMessage `json:"body"`
}

func (d *Desk) Messages(ctx context.Context, agency string) ([]Message, error) {
	rows, err := d.DB.Query(ctx, "SELECT day, kind, body FROM intake.message WHERE agency_id = $1 ORDER BY day DESC LIMIT 60", agency)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(x pgx.CollectableRow) (m Message, err error) { err = x.Scan(&m.Day, &m.Kind, &m.Body); return })
	if out == nil {
		out = []Message{}
	}
	return out, err
}

// AsCharting lists handed-on trips the way charting lists finished charts.
func (d *Desk) AsCharting(ctx context.Context, agency string, after int64) ([]map[string]any, error) {
	rows, err := d.DB.Query(ctx, `SELECT f.trip_id, f.seq, t.day, t.run, t.unit FROM (SELECT DISTINCT ON (trip_id) trip_id, seq, kind FROM intake.feed WHERE agency_id = $1 ORDER BY trip_id, seq DESC) f
		JOIN intake.trip t ON t.agency_id = $1 AND t.trip_id = f.trip_id WHERE f.seq > $2 AND f.kind <> 'withdrawn' ORDER BY f.seq LIMIT 1000`, agency, after)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	var id, day, run, unit string
	var seq int64
	_, err = pgx.ForEachRow(rows, []any{&id, &seq, &day, &run, &unit}, func() error {
		out = append(out, map[string]any{"agency_id": agency, "trip_id": id, "service_date": day, "status": "finished", "run_number": run, "unit_id": unit, "last_seq": seq, "needs_review": []string{}, "same_run_as": []string{}})
		return nil
	})
	return out, err
}

// AsChartingTrip gives one handed-on trip in charting's shape, as billing has it:
// a newer report that nobody agreed to yet does not show.
func (d *Desk) AsChartingTrip(ctx context.Context, agency, trip string) (map[string]any, error) {
	var doc json.RawMessage
	var version int
	var key string
	err := d.DB.QueryRow(ctx, `SELECT f.doc, (f.doc->>'report_version')::int, t.report_key FROM intake.feed f JOIN intake.trip t ON t.agency_id = f.agency_id AND t.trip_id = f.trip_id
		WHERE f.agency_id = $1 AND f.trip_id = $2 AND t.released IS NOT NULL ORDER BY f.seq DESC LIMIT 1`, agency, trip).Scan(&doc, &version, &key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Problem{404, "no_trip", "There is no such trip here."}
	}
	if err != nil {
		return nil, err
	}
	var body []byte
	if err := d.DB.QueryRow(ctx, "SELECT body FROM intake.report WHERE agency_id = $1 AND report_key = $2 AND version = $3", agency, key, version).Scan(&body); err != nil {
		return nil, err
	}
	root, err := readNode(body)
	if err != nil {
		return nil, err
	}
	s, err := d.Settings(ctx, agency)
	if err != nil {
		return nil, err
	}
	var c care.Chart
	if err := json.Unmarshal(doc, &c); err != nil {
		return nil, err
	}
	return care.AsCharting(&c, root, s.TimeZone), nil
}
