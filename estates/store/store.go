// Package store keeps deaths, bankruptcies, debts and what was done about them in PostgreSQL.
package store

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/estates/law"
)

//go:embed schema.sql
var schema string

// Store is the database.
type Store struct {
	DB  *pgxpool.Pool
	Now func() time.Time
}

// Problem is an answer to a request that can not be done, and why.
type Problem struct {
	Status     int
	Code, Text string
}

func (p Problem) Error() string { return p.Text }

var errNoMatter = Problem{404, "no_matter", "There is no such matter."}

// Open connects and makes the tables.
func Open(ctx context.Context, dsn string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = max(cfg.MaxConns, 8)
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203927);\n"+schema+"\nCOMMIT;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("making the tables: %w", err)
	}
	return &Store{DB: db, Now: time.Now}, nil
}

func (s *Store) Close() { s.DB.Close() }

type reader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// job is one change to one agency's matters, alone.
type job struct {
	ctx    context.Context
	s      *Store
	tx     pgx.Tx
	agency string
	by     string
}

func (s *Store) change(ctx context.Context, agency, by string, do func(*job) error) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // after a commit this does nothing
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('estates ' || $1, 0))", agency); err != nil {
		return err
	}
	if err := do(&job{ctx, s, tx, agency, by}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (j *job) log(about, what string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = j.tx.Exec(j.ctx, "INSERT INTO estates.log (agency_id, about, what, detail, by, at) VALUES ($1, $2, $3, $4, $5, $6)", j.agency, about, what, b, j.by, j.s.Now())
	return err
}

// Zone is where the agencies are, for the day on the page.
var Zone = func() *time.Location {
	z, err := time.LoadLocation("America/Chicago")
	if err != nil {
		return time.UTC
	}
	return z
}()

// Today is the day it is in Texas.
func (s *Store) Today() string { return s.Now().In(Zone).Format(law.Day) }

// Case is a matter with all that is known.
type Case struct {
	law.Matter
	Version  int          `json:"version"`
	Debts    []law.Debt   `json:"debts"`
	Events   []Line       `json:"events"`
	Answer   law.Answer   `json:"answer"`
	Settings law.Settings `json:"settings"`
}

// Line is an event, perhaps one that was taken back.
type Line struct {
	law.Event
	BackBy string `json:"taken_back_by,omitempty"`
}

const cases = `SELECT m.body, m.version, coalesce((SELECT body FROM estates.settings s WHERE s.agency_id = m.agency_id), '{}'),
	coalesce((SELECT jsonb_agg(d.body ORDER BY d.body->>'day', d.trip_id) FROM estates.debt d WHERE d.agency_id = m.agency_id AND d.patient_id = m.patient_id), '[]'),
	coalesce((SELECT jsonb_agg(e.body || CASE WHEN e.back_by IS NULL THEN '{}' ELSE jsonb_build_object('taken_back_by', e.back_by) END ORDER BY e.line) FROM estates.event e WHERE e.agency_id = m.agency_id AND e.matter_id = m.matter_id), '[]')
	FROM estates.matter m WHERE m.agency_id = $1 AND `

func (s *Store) read(ctx context.Context, db reader, where string, args ...any) ([]*Case, error) {
	rows, err := db.Query(ctx, cases+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out, today := []*Case{}, s.Today()
	for rows.Next() {
		var matter, set, debts, events []byte
		c := &Case{}
		if err := rows.Scan(&matter, &c.Version, &set, &debts, &events); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal(matter, &c.Matter), json.Unmarshal(set, &c.Settings), json.Unmarshal(debts, &c.Debts), json.Unmarshal(events, &c.Events)); err != nil {
			return nil, err
		}
		es := []law.Event{}
		for _, e := range c.Events {
			if e.BackBy == "" {
				es = append(es, e.Event)
			}
		}
		c.Answer = law.Look(&c.Matter, &c.Settings, c.Debts, es, today)
		out = append(out, c)
	}
	return out, rows.Err()
}

// News is one line for the other parts: what became of one trip's debt.
type News struct {
	Seq       int64  `json:"seq"`
	PatientID string `json:"patient_id"`
	TripID    string `json:"trip_id"`
	MayBill   string `json:"may_bill"`
	Why       string `json:"why"`
	Paid      int64  `json:"paid_cents"`
	WriteOff  int64  `json:"write_off_cents"`
	At        string `json:"at"`
}

// the strictest answer of all matters of a person counts.
var strict = []string{"never", "no", "ask", "estate", "yes"}

// told puts the answers of all matters of one patient together, one line for each trip.
func told(cs []*Case) []News {
	out := []News{}
	if len(cs) == 0 {
		return out
	}
	for _, d := range cs[0].Debts {
		n := News{PatientID: cs[0].PatientID, TripID: d.TripID, MayBill: "yes"}
		for _, c := range cs {
			for _, b := range c.Answer.Bills {
				if b.TripID != d.TripID {
					continue
				}
				if n.Why == "" || slices.Index(strict, b.May) < slices.Index(strict, n.MayBill) {
					n.MayBill, n.Why = b.May, b.Why
				}
				n.Paid += b.Paid
			}
		}
		if n.MayBill == "never" {
			n.WriteOff = max(0, d.BalanceCents-n.Paid)
		}
		out = append(out, n)
	}
	return out
}

// settle looks at a patient again and tells the other parts what changed.
func (j *job) settle(patient string) ([]News, error) {
	cs, err := j.s.read(j.ctx, j.tx, "m.patient_id = $2 ORDER BY m.matter_id", j.agency, patient)
	if err != nil {
		return nil, err
	}
	for _, c := range cs {
		if _, err := j.tx.Exec(j.ctx, "UPDATE estates.matter SET closed = $3 WHERE agency_id = $1 AND matter_id = $2 AND closed <> $3", j.agency, c.MatterID, c.Answer.Stage == "closed"); err != nil {
			return nil, err
		}
	}
	now := told(cs)
	for i := range now {
		n := &now[i]
		n.At = j.s.Now().UTC().Format(time.RFC3339)
		tag, err := j.tx.Exec(j.ctx, "UPDATE estates.debt SET may = $3, paid = $4, off = $5 WHERE agency_id = $1 AND trip_id = $2 AND (may, paid, off) IS DISTINCT FROM ($3::text, $4::bigint, $5::bigint)", j.agency, n.TripID, n.MayBill, n.Paid, n.WriteOff)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		if err := j.tx.QueryRow(j.ctx, "SELECT coalesce(max(seq), 0) + 1 FROM estates.news WHERE agency_id = $1", j.agency).Scan(&n.Seq); err != nil {
			return nil, err
		}
		b, err := json.Marshal(n)
		if err != nil {
			return nil, err
		}
		if _, err := j.tx.Exec(j.ctx, "INSERT INTO estates.news VALUES ($1, $2, $3)", j.agency, n.Seq, b); err != nil {
			return nil, err
		}
	}
	return now, nil
}

// Save keeps an agency's settings.
func (s *Store) Save(ctx context.Context, agency string, x *law.Settings, by string) error {
	if err := x.Check(); err != nil {
		return err
	}
	b, err := json.Marshal(x)
	if err != nil {
		return err
	}
	return s.change(ctx, agency, by, func(j *job) error {
		if _, err := j.tx.Exec(ctx, "INSERT INTO estates.settings VALUES ($1, $2) ON CONFLICT (agency_id) DO UPDATE SET body = $2", agency, b); err != nil {
			return err
		}
		return j.log("settings", "settings", x)
	})
}

// Settings gives an agency's settings.
func (s *Store) Settings(ctx context.Context, agency string) (*law.Settings, error) {
	x := &law.Settings{}
	var b []byte
	err := s.DB.QueryRow(ctx, "SELECT body FROM estates.settings WHERE agency_id = $1", agency).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return x, nil
	}
	if err != nil {
		return nil, err
	}
	return x, json.Unmarshal(b, x)
}

func (j *job) debts(patient string, ds []law.Debt) error {
	seen := map[string]bool{}
	all := []string{} // not nil: SQL would compare with nothing
	for i := range ds {
		if err := ds[i].Check(); err != nil {
			return fmt.Errorf("debt %d: %w", i+1, err)
		}
		if seen[ds[i].TripID] {
			return law.Refused("trip " + ds[i].TripID + " is there twice")
		}
		seen[ds[i].TripID] = true
		all = append(all, ds[i].TripID)
		b, err := json.Marshal(ds[i])
		if err != nil {
			return err
		}
		tag, err := j.tx.Exec(j.ctx, "INSERT INTO estates.debt (agency_id, trip_id, patient_id, body) VALUES ($1, $2, $3, $4) ON CONFLICT (agency_id, trip_id) DO UPDATE SET body = $4 WHERE estates.debt.patient_id = $3", j.agency, ds[i].TripID, patient, b)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return Problem{409, "other_patient", "Trip " + ds[i].TripID + " is here for another patient."}
		}
	}
	// A debt that is not in the list any more is not owed any more.
	_, err := j.tx.Exec(j.ctx, "UPDATE estates.debt SET body = body || '{\"balance_cents\": 0, \"insurance\": \"done\"}' WHERE agency_id = $1 AND patient_id = $2 AND trip_id <> ALL($3) AND (body->>'balance_cents' <> '0' OR body->>'insurance' = 'open')", j.agency, patient, all)
	return err
}

// Debts takes everything a patient owes. A debt left out counts as settled.
func (s *Store) Debts(ctx context.Context, agency, patient string, ds []law.Debt, by string) ([]News, error) {
	var out []News
	err := s.change(ctx, agency, by, func(j *job) error {
		var n int
		if err := j.tx.QueryRow(ctx, "SELECT count(*) FROM estates.matter WHERE agency_id = $1 AND patient_id = $2", agency, patient).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return Problem{404, "no_patient", "Nothing is written down here about this patient."}
		}
		if err := j.debts(patient, ds); err != nil {
			return err
		}
		var err error
		out, err = j.settle(patient)
		return err
	})
	return out, err
}

// sameCase tells bankruptcies apart by their number, and by the day while one has none.
func sameCase(a, b *law.Bankruptcy) bool {
	if a.CaseNumber == "" || b.CaseNumber == "" {
		return a.FiledOn == b.FiledOn
	}
	return a.CaseNumber == b.CaseNumber
}

func key(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// Open writes down a death or a bankruptcy. The same one told twice, by two parts or
// people, is one matter.
func (s *Store) Open(ctx context.Context, agency string, m *law.Matter, ds []law.Debt, by string) (*Case, bool, error) {
	if m.MatterID != "" {
		return nil, false, law.Refused("matter_id is given here")
	}
	if e := m.Estate; e != nil && e.Proof == "" {
		e.Proof = "other"
	}
	if err := m.Check(); err != nil {
		return nil, false, err
	}
	today := s.Today()
	if m.Estate != nil && m.Estate.DiedOn > today || m.Bankruptcy != nil && m.Bankruptcy.FiledOn > today {
		return nil, false, law.Refused("that day is still to come")
	}
	made := false
	var out *Case
	err := s.change(ctx, agency, by, func(j *job) error {
		was, err := s.read(ctx, j.tx, "m.patient_id = $2 AND m.kind = $3 ORDER BY m.matter_id", agency, m.PatientID, m.Kind)
		if err != nil {
			return err
		}
		for _, c := range was {
			// A person dies once. Another day is for a person to put right, not a second death.
			if c.Answer.Stage == "closed" && slices.ContainsFunc(c.Events, func(l Line) bool { return l.Kind == "close" && l.Why == "mistake" && l.BackBy == "" }) {
				continue
			}
			if m.Kind == "estate" || sameCase(c.Bankruptcy, m.Bankruptcy) {
				out = c
			}
		}
		if out == nil {
			made = true
			b := make([]byte, 5)
			rand.Read(b) //nolint:errcheck // it never fails
			m.MatterID, m.BeganOn = strings.ToUpper(m.Kind[:1])+"-"+strings.ToUpper(hex.EncodeToString(b)), today
			if m.Bankruptcy != nil && m.Bankruptcy.LearnedOn == "" {
				m.Bankruptcy.LearnedOn = today
			}
			body, err := json.Marshal(m)
			if err != nil {
				return err
			}
			if _, err := j.tx.Exec(ctx, "INSERT INTO estates.matter (agency_id, matter_id, patient_id, kind, version, name_key, body) VALUES ($1, $2, $3, $4, 1, $5, $6)", agency, m.MatterID, m.PatientID, m.Kind, key(m.LastName+", "+m.FirstName), body); err != nil {
				return err
			}
			if err := j.log(m.MatterID, "opened", m); err != nil {
				return err
			}
			out = &Case{Matter: *m}
		}
		if ds != nil {
			if err := j.debts(m.PatientID, ds); err != nil {
				return err
			}
		}
		if _, err := j.settle(m.PatientID); err != nil {
			return err
		}
		c, err := s.read(ctx, j.tx, "m.matter_id = $2", agency, out.MatterID)
		if err != nil {
			return err
		}
		out = c[0]
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return out, made, nil
}

// Matter gives one matter.
func (s *Store) Matter(ctx context.Context, agency, id string) (*Case, error) {
	c, err := s.read(ctx, s.DB, "m.matter_id = $2", agency, id)
	if err != nil {
		return nil, err
	}
	if len(c) == 0 {
		return nil, errNoMatter
	}
	return c[0], nil
}

func (s *Store) touch(ctx context.Context, agency, id, by string, do func(*job, *Case) error) (*Case, error) {
	var out *Case
	err := s.change(ctx, agency, by, func(j *job) error {
		cs, err := s.read(ctx, j.tx, "m.matter_id = $2", agency, id)
		if err != nil {
			return err
		}
		if len(cs) == 0 {
			return errNoMatter
		}
		if err := do(j, cs[0]); err != nil {
			return err
		}
		if _, err := j.settle(cs[0].PatientID); err != nil {
			return err
		}
		if cs, err = s.read(ctx, j.tx, "m.matter_id = $2", agency, id); err != nil {
			return err
		}
		out = cs[0]
		return nil
	})
	return out, err
}

// Facts changes what is known. version is the one the change was made from, so that two
// people do not write over each other.
func (s *Store) Facts(ctx context.Context, agency, id string, version int, e *law.Estate, b *law.Bankruptcy, by string) (*Case, error) {
	return s.touch(ctx, agency, id, by, func(j *job, c *Case) error {
		if c.Version != version {
			return Problem{409, "changed_meanwhile", "Somebody changed this meanwhile. Look at it again."}
		}
		if c.Answer.Stage == "closed" {
			return Problem{409, "closed", "This matter is closed. Take the closing back first."}
		}
		m := c.Matter
		m.Estate, m.Bankruptcy = e, b
		if err := m.Check(); err != nil {
			return err
		}
		if m.Estate != nil && m.Estate.DiedOn > s.Today() {
			return law.Refused("that day is still to come")
		}
		body, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if _, err := j.tx.Exec(ctx, "UPDATE estates.matter SET body = $3, version = version + 1 WHERE agency_id = $1 AND matter_id = $2", agency, id, body); err != nil {
			return err
		}
		return j.log(id, "facts", m)
	})
}

// Event writes down one thing that was done or came.
func (s *Store) Event(ctx context.Context, agency, id string, e *law.Event, by string) (*Case, error) {
	given := e.EventID != ""
	if !given {
		b := make([]byte, 5)
		rand.Read(b) //nolint:errcheck // it never fails
		e.EventID = "E-" + strings.ToUpper(hex.EncodeToString(b))
	}
	return s.touch(ctx, agency, id, by, func(j *job, c *Case) error {
		if err := e.Check(&c.Matter); err != nil {
			return err
		}
		e.By, e.WrittenAt = by, s.Now().UTC().Format(time.RFC3339)
		has := func(kind string) bool {
			return slices.ContainsFunc(c.Events, func(l Line) bool { return l.Kind == kind && l.BackBy == "" })
		}
		for _, l := range c.Events {
			if l.EventID == e.EventID {
				w, x := l.Event, *e
				w.By, w.WrittenAt, x.By, x.WrittenAt = "", "", "", ""
				if w != x || l.BackBy != "" {
					return Problem{409, "event_exists", "There is another entry with this number."}
				}
				return nil
			}
		}
		if e.On > s.Today() {
			return law.Refused("that day is still to come")
		}
		if c.Estate != nil && e.On < c.Estate.DiedOn || c.Bankruptcy != nil && e.On < c.Bankruptcy.FiledOn {
			return law.Refused("that is before the matter began")
		}
		if c.Answer.Stage == "closed" && e.Kind != "paid" { // money still comes now and then
			return Problem{409, "closed", "This matter is closed. Take the closing back first."}
		}
		if (e.Kind == "allowed" || e.Kind == "rejected") && !has("claim") {
			return Problem{409, "no_claim", "Write down first when the claim was filed."}
		}
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if _, err := j.tx.Exec(ctx, "INSERT INTO estates.event (agency_id, matter_id, event_id, body) VALUES ($1, $2, $3, $4)", agency, id, e.EventID, b); err != nil {
			return err
		}
		return j.log(id, e.Kind, e)
	})
}

// TakeBack strikes an entry that was a mistake.
func (s *Store) TakeBack(ctx context.Context, agency, id, event, by string) (*Case, error) {
	return s.touch(ctx, agency, id, by, func(j *job, c *Case) error {
		tag, err := j.tx.Exec(ctx, "UPDATE estates.event SET back_by = $4, back_at = $5 WHERE agency_id = $1 AND matter_id = $2 AND event_id = $3 AND back_by IS NULL", agency, id, event, by, s.Now())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			if slices.ContainsFunc(c.Events, func(l Line) bool { return l.EventID == event }) {
				return nil
			}
			return Problem{404, "no_event", "There is no such entry."}
		}
		return j.log(id, "taken_back", map[string]string{"event_id": event})
	})
}

// Row is a matter in a list.
type Row struct {
	MatterID string     `json:"matter_id"`
	Kind     string     `json:"kind"`
	Name     string     `json:"name"`
	Day      string     `json:"day"` // of the death or the filing
	Stage    string     `json:"stage"`
	Owed     int64      `json:"owed_cents"`
	Paid     int64      `json:"paid_cents"`
	WriteOff int64      `json:"write_off_cents"`
	Tasks    []law.Task `json:"tasks"`
}

func row(c *Case) Row {
	a := &c.Answer
	r := Row{MatterID: c.MatterID, Kind: c.Kind, Name: strings.TrimSuffix(c.LastName+", "+c.FirstName, ", "), Stage: a.Stage, Owed: a.Owed, Paid: a.Paid, WriteOff: a.WriteOff, Tasks: a.Tasks}
	if c.Estate != nil {
		r.Day = c.Estate.DiedOn
	} else {
		r.Day = c.Bankruptcy.FiledOn
	}
	return r
}

// Board is everything somebody has to do, the first last day first.
type Board struct {
	Today    string           `json:"today"`
	Settings law.Settings     `json:"settings"`
	Do       []Row            `json:"do"`
	Total    int              `json:"total"`
	Open     map[string]int   `json:"open"` // open matters by kind
	Owed     int64            `json:"owed_cents"`
	Paid     map[string]int64 `json:"paid_cents"` // by year
}

// Board gives what there is to do.
func (s *Store) Board(ctx context.Context, agency string) (*Board, error) {
	set, err := s.Settings(ctx, agency)
	if err != nil {
		return nil, err
	}
	b := &Board{Today: s.Today(), Settings: *set, Do: []Row{}, Open: map[string]int{}, Paid: map[string]int64{}}
	cs, err := s.read(ctx, s.DB, "NOT m.closed", agency)
	if err != nil {
		return nil, err
	}
	for _, c := range cs {
		b.Open[c.Kind]++
		b.Owed += max(0, c.Answer.Owed-c.Answer.Paid)
		if len(c.Answer.Tasks) > 0 {
			b.Do = append(b.Do, row(c))
		}
	}
	slices.SortStableFunc(b.Do, func(x, y Row) int { return strings.Compare(x.Tasks[0].By+x.MatterID, y.Tasks[0].By+y.MatterID) })
	b.Total = len(b.Do)
	b.Do = b.Do[:min(len(b.Do), 500)]
	rows, err := s.DB.Query(ctx, "SELECT left(body->>'on', 4), sum((body->>'cents')::bigint)::bigint FROM estates.event WHERE agency_id = $1 AND back_by IS NULL AND body->>'kind' = 'paid' GROUP BY 1", agency)
	if err != nil {
		return nil, err
	}
	var k string
	var n int64
	_, err = pgx.ForEachRow(rows, []any{&k, &n}, func() error { b.Paid[k] = n; return nil })
	return b, err
}

// Find lists matters by kind and name, number or patient, the newest first.
func (s *Store) Find(ctx context.Context, agency, kind, find string, closed bool, limit int) ([]Row, int, error) {
	where, args := "($2 = '' OR m.kind = $2) AND ($3 = '' OR m.matter_id = $4 OR m.patient_id = $4 OR m.name_key LIKE $3 || '%') AND ($5 OR NOT m.closed)", []any{agency, kind, like(key(find)), strings.TrimSpace(find), closed}
	var n int
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM estates.matter m WHERE m.agency_id = $1 AND "+where, args...).Scan(&n); err != nil {
		return nil, 0, err
	}
	cs, err := s.read(ctx, s.DB, where+" ORDER BY m.body->>'began_on' DESC, m.matter_id LIMIT $6", append(args, limit)...)
	if err != nil {
		return nil, 0, err
	}
	out := []Row{}
	for _, c := range cs {
		out = append(out, row(c))
	}
	return out, n, nil
}

// Patient says what may be done about each debt of one patient, over all matters.
func (s *Store) Patient(ctx context.Context, agency, patient string) ([]News, error) {
	cs, err := s.read(ctx, s.DB, "m.patient_id = $2 ORDER BY m.matter_id", agency, patient)
	if err != nil {
		return nil, err
	}
	if len(cs) == 0 {
		return nil, Problem{404, "no_patient", "Nothing is written down here about this patient."}
	}
	out := told(cs)
	for i := range out {
		out[i].At = s.Now().UTC().Format(time.RFC3339)
	}
	return out, nil
}

// Agencies are those with settings or matters here.
func (s *Store) Agencies(ctx context.Context) ([]string, error) {
	rows, err := s.DB.Query(ctx, "SELECT agency_id FROM estates.settings UNION SELECT agency_id FROM estates.matter ORDER BY 1")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
func like(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// News gives the lines after one, in order.
func (s *Store) News(ctx context.Context, agency string, after int64) ([]News, error) {
	rows, err := s.DB.Query(ctx, "SELECT body FROM estates.news WHERE agency_id = $1 AND seq > $2 ORDER BY seq LIMIT 1000", agency, after)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[News])
	if out == nil {
		out = []News{}
	}
	return out, err
}
