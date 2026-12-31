package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/state/nemsis"
	"loadedmile/state/official"
	"loadedmile/state/soap"
)

// Place is one state an agency sends to, with its sign-in there.
type Place struct {
	PlaceID      string     `json:"place_id" db:"place_id"`
	AgencyID     string     `json:"agency_id" db:"agency_id"`
	State        string     `json:"state" db:"state_code"`
	Name         string     `json:"name" db:"name"`
	URL          string     `json:"url" db:"url"`
	Username     string     `json:"username" db:"username"`
	HasPassword  bool       `json:"has_password" db:"has_password"`
	Organization string     `json:"organization" db:"organization"`
	Version      string     `json:"schema_version" db:"version"`
	HasExtra     bool       `json:"has_additional_info" db:"has_extra"`
	Active       bool       `json:"active" db:"active"`
	SendCharts   bool       `json:"send_charts" db:"send_charts"`
	SendAgency   bool       `json:"send_agency_data" db:"send_agency"`
	From         string     `json:"from_date" db:"from_date"`
	Days         int        `json:"days_allowed" db:"days"`
	EmptyMonths  bool       `json:"report_empty_months" db:"empty_months"`
	Stopped      string     `json:"stopped" db:"stopped"`
	Trouble      string     `json:"trouble" db:"trouble"`
	TroubleSince *time.Time `json:"trouble_since" db:"trouble_since"`
	RestUntil    *time.Time `json:"rest_until" db:"rest_until"`
	LimitKB      *int       `json:"limit_kb" db:"limit_kb"`
	LimitAt      *time.Time `json:"-" db:"limit_at"`
	LastOK       *time.Time `json:"last_ok" db:"last_ok"`
	Fails        int        `json:"-" db:"fails"`
}

const placeCols = `place_id, agency_id, state_code, name, url, username, password IS NOT NULL AS has_password, organization, version, extra IS NOT NULL AS has_extra, active, send_charts, send_agency,
	from_date::text AS from_date, days, empty_months, stopped, trouble, trouble_since, rest_until, limit_kb, limit_at, last_ok, fails`

// Send is one version of one file for one place.
type Send struct {
	SendID      int64           `json:"send_id" db:"send_id"`
	PlaceID     string          `json:"place_id" db:"place_id"`
	AgencyID    string          `json:"agency_id" db:"agency_id"`
	Kind        string          `json:"kind" db:"kind"`
	Subject     string          `json:"subject" db:"subject"` // trip_id, or agency_id
	Version     int64           `json:"version" db:"version"`
	ServiceDate *string         `json:"service_date" db:"service_date"`
	Status      string          `json:"status" db:"status"`
	Code        *int            `json:"code" db:"code"`
	Said        string          `json:"said" db:"said"`
	Handle      string          `json:"receipt" db:"handle"`
	Messages    json.RawMessage `json:"messages" db:"messages"`
	More        int             `json:"more_messages" db:"more"`
	Hash        string          `json:"-" db:"hash"`
	Bytes       int64           `json:"bytes" db:"bytes"`
	Checked     string          `json:"checked" db:"checked"`
	Tries       int             `json:"tries" db:"tries"`
	Asks        int             `json:"-" db:"asks"`
	Unsure      bool            `json:"-" db:"unsure"`
	LostOnce    bool            `json:"-" db:"lost_once"`
	NextAt      time.Time       `json:"next_at" db:"next_at"`
	MadeAt      time.Time       `json:"made_at" db:"made_at"`
	SentAt      *time.Time      `json:"sent_at" db:"sent_at"`
	DoneAt      *time.Time      `json:"done_at" db:"done_at"`
}

const sendCols = `send_id, place_id, agency_id, kind, subject, version, service_date::text AS service_date, status, code, said, handle, messages, more, hash, bytes, checked, tries, asks, unsure, lost_once, next_at, made_at, sent_at, done_at`

func (s *Server) places(ctx context.Context, where string, args ...any) ([]Place, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+placeCols+` FROM state.places WHERE `+where+` ORDER BY name, place_id`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[Place])
}

func (s *Server) sends(ctx context.Context, rest string, args ...any) ([]Send, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+sendCols+` FROM state.sends WHERE `+rest, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[Send])
}

// Run looks for work until told to stop.
func (s *Server) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	last := ""
	var at time.Time
	for {
		if err := s.Tick(ctx); err != nil && ctx.Err() == nil && (err.Error() != last || time.Since(at) > 10*time.Minute) {
			last, at = err.Error(), time.Now()
			s.Log("%v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.kick:
		}
	}
}

// Tick reads what is new and sends what is due, once. Only one copy of the program
// does this at a time, because the same file sent twice looks like a mistake.
func (s *Server) Tick(ctx context.Context) error {
	s.tick.Lock()
	defer s.tick.Unlock()
	c, err := s.DB.Acquire(ctx)
	if err != nil {
		return err
	}
	defer c.Release()
	var mine bool
	if err := c.QueryRow(ctx, `SELECT pg_try_advisory_lock(7301158)`).Scan(&mine); err != nil || !mine {
		return err
	}
	defer func() {
		wait, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer done()
		if _, err := c.Exec(wait, `SELECT pg_advisory_unlock(7301158)`); err != nil {
			c.Conn().Close(wait) //nolint:errcheck // closing gives the lock back too
		}
	}()
	// What was being sent when the program stopped may or may not have arrived.
	if _, err := c.Exec(ctx, `UPDATE state.sends SET status='waiting', unsure=true, next_at=$1 WHERE status='sending'`, s.Now()); err != nil {
		return err
	}
	errs := []error{s.Meet(ctx), s.read(ctx), s.line(ctx)}
	places, err := s.places(ctx, `active AND stopped=''`)
	errs = append(errs, err)
	var wg sync.WaitGroup
	got := make([]error, len(places))
	for i, p := range places {
		wg.Go(func() { got[i] = s.work(ctx, p) })
	}
	wg.Wait()
	return errors.Join(append(errs, got...)...)
}

// read asks charting what is finished or changed.
func (s *Server) read(ctx context.Context) error {
	if s.Charts == nil {
		return nil
	}
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT a.agency_id, a.chart_seq FROM state.agencies a JOIN state.places p USING (agency_id) WHERE p.active AND p.send_charts ORDER BY 1`)
	if err != nil {
		return err
	}
	type at struct {
		id  string
		seq int64
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (at, error) { var a at; return a, r.Scan(&a.id, &a.seq) })
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range all {
		list, err := s.Charts.After(ctx, a.id, a.seq)
		if err != nil {
			errs = append(errs, err)
			if _, err := s.DB.Exec(ctx, `UPDATE state.agencies SET read_error=$2 WHERE agency_id=$1`, a.id, clip(err.Error(), 300)); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		errs = append(errs, pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			top := a.seq
			for _, t := range list {
				if t.Status != "finished" {
					continue
				}
				why := ""
				if len(t.NeedsReview) > 0 {
					why = reviewWords(t.NeedsReview)
				}
				if _, err := tx.Exec(ctx, `INSERT INTO state.charts (agency_id, trip_id, seq, service_date, run_number, ready, why, found_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
					ON CONFLICT (agency_id, trip_id) DO UPDATE SET seq=EXCLUDED.seq, service_date=EXCLUDED.service_date, run_number=EXCLUDED.run_number, ready=EXCLUDED.ready, why=EXCLUDED.why, found_at=EXCLUDED.found_at`,
					a.id, t.TripID, t.LastSeq, t.ServiceDate, t.RunNumber, why == "", why, s.Now()); err != nil {
					return err
				}
				top = max(top, t.LastSeq)
			}
			_, err := tx.Exec(ctx, `UPDATE state.agencies SET chart_seq=$2, read_at=$3, read_error='' WHERE agency_id=$1`, a.id, top, s.Now())
			return err
		}))
	}
	return errors.Join(errs...)
}

func reviewWords(r []string) string {
	say := map[string]string{"not_finished": "the crew is still writing it", "conflicts": "two people gave different corrections, and someone must pick", "late_entries_waiting": "a late entry must be added or left out", "entries_not_received": "part of it is still on a tablet"}
	out := []string{}
	for _, x := range r {
		if w := say[x]; w != "" {
			x = w
		}
		out = append(out, x)
	}
	return "Waiting on charting: " + strings.Join(out, "; ") + "."
}

// line puts new versions in line for each place, in place of older ones that have not
// gone yet.
func (s *Server) line(ctx context.Context) error {
	now := s.Now()
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO state.sends (place_id, agency_id, kind, subject, version, service_date, status, next_at, made_at)
			SELECT p.place_id, c.agency_id, 'chart', c.trip_id, c.seq, c.service_date, 'waiting', $1, $1 FROM state.places p JOIN state.charts c USING (agency_id)
			WHERE p.active AND p.send_charts AND c.ready AND c.service_date >= p.from_date
			AND NOT EXISTS (SELECT 1 FROM state.sends x WHERE x.place_id=p.place_id AND x.kind='chart' AND x.subject=c.trip_id AND x.version=c.seq)`, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO state.sends (place_id, agency_id, kind, subject, version, status, next_at, made_at)
			SELECT p.place_id, a.agency_id, 'agency', a.agency_id, a.version, 'waiting', a.changed_at + make_interval(secs => $2), $1 FROM state.places p JOIN state.agencies a USING (agency_id)
			WHERE p.active AND p.send_agency AND a.version > 0
			AND NOT EXISTS (SELECT 1 FROM state.sends x WHERE x.place_id=p.place_id AND x.kind='agency' AND x.version=a.version)`, now, s.Settle.Seconds()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE state.sends o SET status='replaced', said='A newer version took its place before it was sent.', done_at=$1
			WHERE status IN ('waiting','held','refused','too_big','lost','partly')
			AND EXISTS (SELECT 1 FROM state.sends n WHERE n.place_id=o.place_id AND n.kind=o.kind AND n.subject=o.subject AND n.version>o.version)`, now)
		return err
	})
}

const (
	batch   = 50 // files for one place in one round
	mostNap = 15 * time.Minute
)

// work sends and asks for one place, one request at a time.
func (s *Server) work(ctx context.Context, p Place) error {
	if s.HomeOnly && !soap.Home(p.URL) || p.RestUntil != nil && s.Now().Before(*p.RestUntil) {
		return nil
	}
	c, err := s.client(ctx, p)
	if err != nil {
		return s.halt(ctx, p, err.Error())
	}
	if p.LimitAt == nil || s.Now().Sub(*p.LimitAt) > 24*time.Hour {
		if ok, err := s.askLimit(ctx, &p, c); err != nil || !ok {
			return err
		}
	}
	due, err := s.sends(ctx, `place_id=$1 AND status='pending' AND next_at <= $2 ORDER BY next_at, send_id LIMIT `+fmt.Sprint(batch), p.PlaceID, s.Now())
	if err != nil {
		return err
	}
	for i := range due {
		if ok, err := s.ask(ctx, p, c, &due[i]); err != nil || !ok {
			return err
		}
	}
	// The state has to know the agency before it can file its charts.
	due, err = s.sends(ctx, `place_id=$1 AND kind='agency' AND status='waiting' AND next_at <= $2 ORDER BY version`, p.PlaceID, s.Now())
	if err != nil {
		return err
	}
	for i := range due {
		if ok, err := s.submit(ctx, p, c, &due[i]); err != nil || !ok {
			return err
		}
	}
	if p.SendAgency {
		known := false
		if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM state.sends WHERE place_id=$1 AND kind='agency' AND status IN ('accepted','already','partly'))`, p.PlaceID).Scan(&known); err != nil || !known {
			return err
		}
	}
	due, err = s.sends(ctx, `place_id=$1 AND kind='chart' AND status='waiting' AND next_at <= $2 ORDER BY service_date, send_id LIMIT `+fmt.Sprint(batch), p.PlaceID, s.Now())
	if err != nil {
		return err
	}
	for i := range due {
		if ok, err := s.submit(ctx, p, c, &due[i]); err != nil || !ok {
			return err
		}
	}
	if len(due) == batch {
		s.Kick()
	}
	return nil
}

func (s *Server) client(ctx context.Context, p Place) (*soap.Client, error) {
	var pw, extra []byte
	if err := s.DB.QueryRow(ctx, `SELECT password, extra FROM state.places WHERE place_id=$1`, p.PlaceID).Scan(&pw, &extra); err != nil {
		return nil, err
	}
	c := &soap.Client{URL: p.URL, Username: p.Username, Organization: p.Organization, Version: p.Version, HTTP: s.HTTP}
	var err error
	if c.Password, err = s.Seal.Open(pw, p.PlaceID); err != nil {
		return nil, err
	}
	c.Extra, err = s.Seal.Open(extra, p.PlaceID)
	return c, err
}

func (s *Server) request(ctx context.Context, p Place, send *int64, what string, code *int, result string, began time.Time) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO state.requests (place_id, send_id, at, what, code, result, ms) VALUES ($1,$2,$3,$4,$5,$6,$7)`, p.PlaceID, send, s.Now(), what, code, clip(result, 500), time.Since(began).Milliseconds())
	return err
}

// halt stops a place until a person looks. A wrong password tried over and over would
// lock the account.
func (s *Server) halt(ctx context.Context, p Place, why string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE state.places SET stopped=$2 WHERE place_id=$1`, p.PlaceID, clip(why, 500)); err != nil {
			return err
		}
		return s.event(ctx, tx, p.AgencyID, "", "stopped", p.Name+": "+clip(why, 500))
	})
}

// nap leaves a place alone for a while, longer each time it fails.
func (s *Server) nap(ctx context.Context, p *Place, why string) error {
	p.Fails++
	wait := min(mostNap, 30*time.Second<<min(p.Fails-1, 10))
	_, err := s.DB.Exec(ctx, `UPDATE state.places SET fails=$2, rest_until=$3, trouble=$4, trouble_since=COALESCE(trouble_since,$5) WHERE place_id=$1`, p.PlaceID, p.Fails, s.Now().Add(wait), clip(why, 500), s.Now())
	return err
}

func (s *Server) well(ctx context.Context, p *Place) error {
	p.Fails = 0
	_, err := s.DB.Exec(ctx, `UPDATE state.places SET fails=0, rest_until=NULL, trouble='', trouble_since=NULL, last_ok=$2 WHERE place_id=$1`, p.PlaceID, s.Now())
	return err
}

func (s *Server) askLimit(ctx context.Context, p *Place, c *soap.Client) (bool, error) {
	began := time.Now()
	kb, code, err := c.Limit(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, errors.Join(s.request(ctx, *p, nil, "QueryLimit", nil, err.Error(), began), s.nap(ctx, p, err.Error()))
	}
	what, say := soap.Meaning(code)
	if err := s.request(ctx, *p, nil, "QueryLimit", &code, say, began); err != nil {
		return false, err
	}
	switch what {
	case soap.Setup:
		return false, s.halt(ctx, *p, say)
	case soap.Again:
		if code == -50 {
			return false, s.nap(ctx, p, say)
		}
	}
	var limit *int
	if kb > 0 {
		limit = &kb
	}
	p.LimitKB = limit
	if _, err := s.DB.Exec(ctx, `UPDATE state.places SET limit_kb=$2, limit_at=$3 WHERE place_id=$1`, p.PlaceID, limit, s.Now()); err != nil {
		return false, err
	}
	return true, s.well(ctx, p)
}

// result is what happened to a send, to write down.
type result struct {
	status   string
	code     *int
	said     string
	messages []soap.Message
	more     int
	next     time.Time
	done     bool
}

func (s *Server) settle(ctx context.Context, x *Send, r result) error {
	if r.messages == nil {
		r.messages = []soap.Message{}
	}
	b, err := json.Marshal(r.messages)
	if err != nil {
		return err
	}
	var done *time.Time
	now := s.Now()
	if r.done {
		done = &now
	}
	if r.next.IsZero() {
		r.next = now
	}
	x.Status = r.status
	_, err = s.DB.Exec(ctx, `UPDATE state.sends SET status=$2, code=$3, said=$4, messages=$5, more=$6, next_at=$7, done_at=$8, handle=$9, hash=$10, bytes=$11, checked=$12, tries=$13, asks=$14, unsure=$15, lost_once=$16, sent_at=$17 WHERE send_id=$1`,
		x.SendID, r.status, r.code, clip(r.said, 1000), b, r.more, r.next, done, x.Handle, x.Hash, x.Bytes, x.Checked, x.Tries, x.Asks, x.Unsure, x.LostOnce, x.SentAt)
	return err
}

// file makes the file for a send. held says in words why it cannot be made yet.
func (s *Server) file(ctx context.Context, p Place, x *Send) (b []byte, held string, msgs []soap.Message, err error) {
	if x.Kind == "chart" {
		b, err = s.Charts.File(ctx, x.AgencyID, x.Subject)
		var e *partError
		if errors.As(err, &e) && e.status >= 400 && e.status < 500 && e.status != 401 && e.status != 429 {
			return nil, "Charting cannot give this chart: " + e.words, nil, nil
		}
		return b, "", nil, err
	}
	rec, err := s.OldRecord(ctx, x.AgencyID, x.Version)
	if err != nil {
		return nil, "", nil, err
	}
	var at time.Time
	if err := s.DB.QueryRow(ctx, `SELECT at FROM state.versions WHERE agency_id=$1 AND version=$2`, x.AgencyID, x.Version).Scan(&at); err != nil {
		return nil, "", nil, err
	}
	setup, err := s.Setup(ctx, p.State)
	if err != nil {
		return nil, "", nil, err
	}
	n, problems := s.build(rec, at, setup)
	if nemsis.Bad(problems) {
		for _, q := range problems {
			if q.Level == "error" {
				msgs = append(msgs, soap.Message{Level: q.Level, Rule: q.Rule, Text: q.Title + ": " + q.Message, Fields: []string{q.Field}, Location: q.Path})
			}
		}
		return nil, "The agency's own data has errors. Correct them and it goes out by itself.", msgs, nil
	}
	var out bytes.Buffer
	err = nemsis.Write(&out, n, true)
	return out.Bytes(), "", nil, err
}

// build makes an agency file for one state and checks it.
func (s *Server) build(rec nemsis.Record, at time.Time, setup *nemsis.Setup) (*nemsis.Node, []nemsis.Problem) {
	n, p := nemsis.Build(setup.WithQuestions(rec), at)
	p = append(p, nemsis.Structure(n)...)
	p = append(p, nemsis.Rules(n, s.Now())...)
	p = append(p, nemsis.Ours(n, setup, s.Now())...)
	seen := map[nemsis.Problem]bool{}
	out := []nemsis.Problem{}
	for _, x := range p {
		x.Path = strings.TrimPrefix(x.Path, "DemographicReport[1]/")
		if !seen[x] {
			out = append(out, x)
		}
		seen[x] = true
	}
	slices.SortStableFunc(out, func(a, b nemsis.Problem) int { return strings.Compare(a.Level, b.Level) }) // errors first
	return n, out
}

// inspect checks a file before it leaves: the structure here, and everything with the
// official check when this computer has it.
func (s *Server) inspect(ctx context.Context, x *Send, b []byte) (msgs []soap.Message, err error) {
	n, err := nemsis.Read(bytes.NewReader(b))
	if err != nil {
		return []soap.Message{{Level: "error", Rule: "structure", Text: err.Error(), Fields: []string{}}}, nil
	}
	for _, q := range nemsis.Structure(n) {
		msgs = append(msgs, soap.Message{Level: "error", Rule: "structure", Text: q.Title + ": " + q.Message, Fields: []string{q.Field}, Location: q.Path})
	}
	x.Checked = "structure"
	if len(msgs) > 0 {
		return msgs, nil
	}
	r, err := s.Official.Check(ctx, b, false)
	if err != nil {
		if errors.Is(err, official.ErrNotSetUp) {
			return nil, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s.Log("the official check did not run, so a file went out with its structure checked only: %v", err)
		return nil, nil
	}
	x.Checked = "structure and national rules"
	for _, f := range slices.Concat(r.Structure, r.Errors) {
		msgs = append(msgs, soap.Message{Level: "error", Rule: first(f.RuleID, "structure"), Text: f.Message, Fields: []string{}, Location: f.Location})
	}
	return msgs, nil
}

// sameAgency makes sure a chart names the agency the way the agency's own data does. A
// state files a chart under these three, so a difference loses it.
func (s *Server) sameAgency(ctx context.Context, agency string, chart []byte) ([]soap.Message, error) {
	a, err := getAgency(ctx, s.DB, agency, "")
	if err != nil {
		return nil, err
	}
	own, _ := a.Record["dAgency"].(map[string]any)
	n, err := nemsis.Read(bytes.NewReader(chart))
	if err != nil || own == nil {
		return nil, err
	}
	out := []soap.Message{}
	for _, f := range []string{"dAgency.01", "dAgency.02", "dAgency.04"} {
		want, _ := own[f].(string)
		if got := n.Value("Header", "DemographicGroup", f); want != "" && got != want {
			out = append(out, soap.Message{Level: "error", Rule: "ours", Text: fmt.Sprintf("%s: the chart says %s, and the agency's own data says %s. The two must agree. The chart's comes from charting's settings.", nemsis.D().Title(f), got, want), Fields: []string{f}})
		}
	}
	return out, nil
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func clip(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most]) + "…"
	}
	return s
}

// again is how long to wait after the nth try.
func again(n int) time.Duration { return min(6*time.Hour, time.Minute<<min(max(n-1, 0), 10)) }

// submit sends one file. It gives false when the place should be left alone now.
func (s *Server) submit(ctx context.Context, p Place, c *soap.Client, x *Send) (bool, error) {
	b, held, msgs, err := s.file(ctx, p, x)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, err // charting is away; nothing is wrong with the file
	}
	if held == "" {
		if msgs, err = s.inspect(ctx, x, b); err != nil {
			return false, err
		}
		if len(msgs) == 0 && x.Kind == "chart" {
			if msgs, err = s.sameAgency(ctx, x.AgencyID, b); err != nil {
				return false, err
			}
		}
		if len(msgs) > 0 {
			held = "It breaks a rule, so it was not sent. Correct the chart and it goes out by itself."
			if x.Kind == "agency" {
				held = "It breaks a rule, so it was not sent. Correct it and it goes out by itself."
			}
		}
	}
	if held != "" {
		return true, s.settle(ctx, x, result{status: "held", said: held, messages: msgs, done: true})
	}
	sum := sha256.Sum256(b)
	x.Hash, x.Bytes = hex.EncodeToString(sum[:]), int64(len(b))
	// A correction can leave the state's copy as it was, such as one to a note that
	// NEMSIS has no place for.
	var same bool
	if err := s.DB.QueryRow(ctx, `SELECT COALESCE((SELECT hash FROM state.sends WHERE place_id=$1 AND kind=$2 AND subject=$3 AND version<$4 AND status IN ('accepted','already') ORDER BY version DESC LIMIT 1), '')=$5`, p.PlaceID, x.Kind, x.Subject, x.Version, x.Hash).Scan(&same); err != nil {
		return false, err
	}
	if same {
		return true, s.settle(ctx, x, result{status: "already", said: "Nothing in it that the state gets has changed, so it was not sent again.", done: true})
	}
	env, err := c.Envelope(schemaOf(x.Kind), b)
	if err != nil {
		return false, err
	}
	if p.LimitKB != nil && len(env) > *p.LimitKB*1024 {
		return true, s.settle(ctx, x, result{status: "too_big", said: fmt.Sprintf("It is %d KB, and this state's service takes %d KB.", (len(env)+1023)/1024, *p.LimitKB), done: true})
	}
	now := s.Now()
	x.Tries++
	x.SentAt = &now
	if _, err := s.DB.Exec(ctx, `UPDATE state.sends SET status='sending', tries=$2, sent_at=$3, hash=$4 WHERE send_id=$1`, x.SendID, x.Tries, now, x.Hash); err != nil {
		return false, err
	}
	began := time.Now()
	a, err := c.Submit(ctx, schemaOf(x.Kind), b)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err() // it stays "sending", which the next start takes as unsure
		}
		if errors.Is(err, soap.ErrUnsure) {
			x.Unsure = true
		}
		var f *soap.Fault
		if errors.As(err, &f) && f.Status >= 500 {
			x.Unsure = true // some services file a chart and then fall over
		}
		return false, errors.Join(
			s.request(ctx, p, &x.SendID, "SubmitData", nil, err.Error(), began),
			s.settle(ctx, x, result{status: "waiting", said: sentence(err.Error()) + " It will be tried again.", next: s.Now().Add(again(x.Tries))}),
			s.nap(ctx, &p, err.Error()))
	}
	return s.answer(ctx, p, x, a, "SubmitData", began)
}

func sentence(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + strings.TrimRight(s[1:], ".") + "."
}

func schemaOf(kind string) int {
	if kind == "agency" {
		return soap.AgencyData
	}
	return soap.CareReports
}

// ask asks what became of a file the state took earlier.
func (s *Server) ask(ctx context.Context, p Place, c *soap.Client, x *Send) (bool, error) {
	began := time.Now()
	x.Asks++
	a, err := c.Retrieve(ctx, x.Handle)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, errors.Join(
			s.request(ctx, p, &x.SendID, "RetrieveStatus", nil, err.Error(), began),
			s.settle(ctx, x, result{status: "pending", code: x.Code, said: x.Said, next: s.Now().Add(again(x.Asks))}),
			s.nap(ctx, &p, err.Error()))
	}
	return s.answer(ctx, p, x, a, "RetrieveStatus", began)
}

// answer acts on what the state said. The status codes are in soap/codes.go.
func (s *Server) answer(ctx context.Context, p Place, x *Send, a *soap.Answer, what string, began time.Time) (bool, error) {
	means, say := soap.Meaning(a.Code)
	if err := s.request(ctx, p, &x.SendID, what, &a.Code, say, began); err != nil {
		return false, err
	}
	if a.Handle != "" && what == "SubmitData" {
		x.Handle = a.Handle
	}
	r := result{code: &a.Code, said: say, messages: a.Messages, more: a.More}
	asked := what == "RetrieveStatus"
	switch means {
	case soap.Accepted, soap.Partly:
		r.status, r.done = string(means), true
		x.Unsure = false
	case soap.Already:
		r.status, r.done = "already", true
		x.Unsure = false
	case soap.Pending:
		x.Unsure = false
		if x.Handle == "" { // it promised a receipt and gave none, so nothing can be asked
			r.status, r.done = "lost", true
			r.said = "The state took it but gave no receipt number, so it cannot be asked what became of it."
			break
		}
		r.status, r.next = "pending", s.Now().Add(again(x.Asks+1))
	case soap.Refused:
		r.status, r.done = "refused", true
		x.Unsure = false
	case soap.TooBig:
		r.status, r.done = "too_big", true
		x.Unsure = false
	case soap.Setup:
		r.status, r.next = "waiting", s.Now()
		if asked {
			r.status = "pending"
		}
		return false, errors.Join(s.settle(ctx, x, r), s.halt(ctx, p, say))
	case soap.Again:
		r.status, r.next = "waiting", s.Now().Add(again(x.Tries))
		if asked {
			r.status, r.next = "pending", s.Now().Add(again(x.Asks))
		} else {
			x.Unsure = true
		}
		r.said += " It will be tried again."
		return false, errors.Join(s.settle(ctx, x, r), s.nap(ctx, &p, say))
	default: // Lost
		if !x.LostOnce {
			// Send it once more. A state that does have it says so with -11.
			x.LostOnce, x.Asks, x.Unsure = true, 0, true
			r.status, r.next = "waiting", s.Now().Add(time.Minute)
			r.said += " It will be sent once more."
			break
		}
		r.status, r.done = "lost", true
		x.Unsure = false
	}
	if err := s.settle(ctx, x, r); err != nil {
		return false, err
	}
	return true, s.well(ctx, &p)
}

// setupFor gives the setup of the state an agency's data names, or nil.
func (s *Server) setupFor(ctx context.Context, rec nemsis.Record) (*nemsis.Setup, error) {
	a, _ := rec["dAgency"].(map[string]any)
	code, _ := a["dAgency.04"].(string)
	return s.Setup(ctx, code)
}

// Setup gives a state's own setup, or nil when its file was never loaded.
func (s *Server) Setup(ctx context.Context, code string) (*nemsis.Setup, error) {
	var b []byte
	err := s.DB.QueryRow(ctx, `SELECT record FROM state.setups WHERE state_code=$1`, code).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rec map[string]any
	if err := json.Unmarshal(b, &rec); err != nil {
		return nil, err
	}
	return nemsis.ReadSetup(rec), nil
}
