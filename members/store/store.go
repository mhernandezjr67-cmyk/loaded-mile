// Package store keeps programs, households, fees and answers in PostgreSQL.
package store

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/members/plan"
)

//go:embed schema.sql
var schema string

// Lag is how many days insurers are given before a ride counts in the federal test.
const Lag = 60

// Store is the database.
type Store struct {
	DB   *pgxpool.Pool
	Now  func() time.Time
	Zone *time.Location
}

// Problem is an answer to a request that can not be done, and why.
type Problem struct {
	Status     int
	Code, Text string
}

func (p Problem) Error() string { return p.Text }

var (
	errNoProgram    = Problem{404, "no_program", "This agency has no membership program here."}
	errNoMembership = Problem{404, "no_membership", "There is no such membership."}
)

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
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203187);\n"+schema+"\nCOMMIT;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("making the tables: %w", err)
	}
	zone, err := time.LoadLocation("America/Chicago")
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{DB: db, Now: time.Now, Zone: zone}, nil
}

func (s *Store) Close() { s.DB.Close() }

// Today is the day it is in Texas.
func (s *Store) Today() string { return s.Now().In(s.Zone).Format(plan.Day) }

type reader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func newID(kind string) string {
	b := make([]byte, 5)
	rand.Read(b) //nolint:errcheck // it never fails
	return kind + "-" + strings.ToUpper(hex.EncodeToString(b))
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	var p, q any
	return json.Unmarshal(x, &p) == nil && json.Unmarshal(y, &q) == nil && reflect.DeepEqual(p, q)
}

func program(ctx context.Context, db reader, agency string) (*plan.Program, int, error) {
	var b []byte
	var v int
	err := db.QueryRow(ctx, "SELECT body, version FROM members.program WHERE agency_id = $1", agency).Scan(&b, &v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, errNoProgram
	}
	if err != nil {
		return nil, 0, err
	}
	p := &plan.Program{}
	return p, v, json.Unmarshal(b, p)
}

// Agencies are those with a program.
func (s *Store) Agencies(ctx context.Context) ([]string, error) {
	rows, err := s.DB.Query(ctx, "SELECT agency_id FROM members.program ORDER BY 1")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// job is one change to one agency's program, alone.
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
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('members ' || $1, 0))", agency); err != nil {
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
	_, err = j.tx.Exec(j.ctx, "INSERT INTO members.log (agency_id, about, what, detail, by, at) VALUES ($1, $2, $3, $4, $5, $6)", j.agency, about, what, b, j.by, j.s.Now())
	return err
}

// Save keeps an agency's program. version is the one the change was made from, 0 for a
// new one, so that two people do not write over each other.
func (s *Store) Save(ctx context.Context, p *plan.Program, version int, by string) error {
	if err := p.Check(); err != nil {
		return err
	}
	return s.change(ctx, p.AgencyID, by, func(j *job) error {
		was, have, err := program(ctx, j.tx, p.AgencyID)
		if err != nil && !errors.Is(err, errNoProgram) {
			return err
		}
		if have != version {
			return Problem{409, "changed_meanwhile", "Somebody changed the program meanwhile. Look at it again."}
		}
		if was != nil {
			// What members bought may not change under them.
			for _, x := range was.Periods {
				var sold int
				if err := j.tx.QueryRow(ctx, "SELECT count(*) FROM members.membership WHERE agency_id = $1 AND period_id = $2", p.AgencyID, x.PeriodID).Scan(&sold); err != nil {
					return err
				}
				y := p.Period(x.PeriodID)
				if sold > 0 && (y == nil || y.CoverFrom != x.CoverFrom || y.CoverTo != x.CoverTo || !same(x.Prices, y.Prices)) {
					return Problem{409, "sold_already", fmt.Sprintf("%d memberships were sold for %s, so its year and its prices stay as they are.", sold, x.PeriodID)}
				}
			}
			if was.Terms != p.Terms {
				var n int
				if err := j.tx.QueryRow(ctx, "SELECT count(*) FROM members.membership WHERE agency_id = $1 AND cover_to >= $2", p.AgencyID, s.Today()).Scan(&n); err != nil {
					return err
				}
				if n > 0 {
					return Problem{409, "sold_already", fmt.Sprintf("%d memberships run on the terms as they are. New terms need a new year in which none do.", n)}
				}
			}
		}
		b, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if _, err := j.tx.Exec(ctx, "INSERT INTO members.program VALUES ($1, $2, $3) ON CONFLICT (agency_id) DO UPDATE SET version = $2, body = $3", p.AgencyID, version+1, b); err != nil {
			return err
		}
		return j.log("program", "program_saved", p)
	})
}

// held reads memberships with their money.
func held(ctx context.Context, db reader, agency, where string, args ...any) ([]plan.Held, error) {
	args = append([]any{agency}, args...)
	rows, err := db.Query(ctx, "SELECT m.body, coalesce((SELECT jsonb_agg(jsonb_build_object('on', p.paid_on, 'cents', p.cents) ORDER BY p.paid_on, p.at) FROM members.payment p WHERE p.agency_id = m.agency_id AND p.membership_id = m.membership_id), '[]') FROM members.membership m WHERE m.agency_id = $1 AND "+where, args...)
	if err != nil {
		return nil, err
	}
	out := []plan.Held{}
	for rows.Next() {
		var b, p []byte
		var h plan.Held
		if err := rows.Scan(&b, &p); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal(b, &h.Membership), json.Unmarshal(p, &h.Paid)); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// taken is the money that came for memberships that still run.
func taken(ctx context.Context, db reader, agency, today string) (cents int64, err error) {
	err = db.QueryRow(ctx, "SELECT coalesce(sum(p.cents), 0)::bigint FROM members.payment p JOIN members.membership m USING (agency_id, membership_id) WHERE m.agency_id = $1 AND m.cover_to >= $2", agency, today).Scan(&cents)
	return cents, err
}

// Enroll sells a membership. The same one sent twice is made once.
func (s *Store) Enroll(ctx context.Context, m *plan.Membership, by string) (*plan.Held, error) {
	given := m.MembershipID != ""
	if !given {
		m.MembershipID = newID("M")
	}
	asked := *m
	asked.People = slices.Clone(m.People)
	err := s.change(ctx, m.AgencyID, by, func(j *job) error {
		p, _, err := program(ctx, j.tx, m.AgencyID)
		if err != nil {
			return err
		}
		if given {
			was, err := held(ctx, j.tx, m.AgencyID, "m.membership_id = $2", m.MembershipID)
			if err != nil {
				return err
			}
			if len(was) > 0 {
				w := was[0]
				names := func(q []plan.Person) (k []string) {
					for _, x := range q {
						k = append(k, plan.Key(x.Name, x.DOB))
					}
					return k
				}
				if w.PeriodID != asked.PeriodID || w.Kind != asked.Kind || w.Address != asked.Address || !slices.Equal(names(w.People), names(asked.People)) {
					return Problem{409, "membership_exists", "There is another membership with this number."}
				}
				return nil
			}
		}
		today := s.Today()
		have, err := taken(ctx, j.tx, m.AgencyID, today)
		if err != nil {
			return err
		}
		// Fees that were promised and not paid yet count too, or the bond would be passed later.
		var open int64
		if err := j.tx.QueryRow(ctx, `SELECT coalesce(sum((m.body->>'fee_cents')::bigint - coalesce((SELECT sum(cents) FROM members.payment p WHERE p.agency_id = m.agency_id AND p.membership_id = m.membership_id), 0)), 0)::bigint
			FROM members.membership m WHERE m.agency_id = $1 AND m.cover_to >= $2 AND coalesce(m.body->>'ended_on', '') = ''`, m.AgencyID, today).Scan(&open); err != nil {
			return err
		}
		if err := p.Enroll(m, today, have+max(0, open)); err != nil {
			return err
		}
		for _, q := range m.People {
			twin, err := held(ctx, j.tx, m.AgencyID, "m.period_id = $2 AND m.membership_id IN (SELECT membership_id FROM members.person WHERE agency_id = $1 AND name_key = $3)", m.PeriodID, plan.Key(q.Name, ""))
			if err != nil {
				return err
			}
			for _, h := range twin {
				for _, o := range h.People {
					if h.EndedOn == "" && o.LeftOn == "" && plan.Key(o.Name, o.DOB) == plan.Key(q.Name, q.DOB) {
						return Problem{409, "member_already", q.Name + " is in membership " + h.MembershipID + " already."}
					}
				}
			}
		}
		if err := j.put(m, true); err != nil {
			return err
		}
		return j.log(m.MembershipID, "enrolled", m)
	})
	if err != nil {
		return nil, err
	}
	return s.Membership(ctx, m.AgencyID, m.MembershipID)
}

func (j *job) put(m *plan.Membership, fresh bool) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if fresh {
		_, err = j.tx.Exec(j.ctx, "INSERT INTO members.membership VALUES ($1, $2, $3, $4, $5, $6, $7)", m.AgencyID, m.MembershipID, m.PeriodID, m.CoverTo, b, j.by, j.s.Now())
	} else {
		_, err = j.tx.Exec(j.ctx, "UPDATE members.membership SET cover_to = $3, body = $4 WHERE agency_id = $1 AND membership_id = $2", m.AgencyID, m.MembershipID, m.CoverTo, b)
	}
	if err != nil {
		return err
	}
	for _, q := range m.People {
		if _, err := j.tx.Exec(j.ctx, "INSERT INTO members.person VALUES ($1, $2, $3, $4) ON CONFLICT (agency_id, membership_id, person_id) DO UPDATE SET name_key = $4", m.AgencyID, m.MembershipID, q.PersonID, plan.Key(q.Name, "")); err != nil {
			return err
		}
	}
	return nil
}

// Membership reads one.
func (s *Store) Membership(ctx context.Context, agency, id string) (*plan.Held, error) {
	h, err := held(ctx, s.DB, agency, "m.membership_id = $2", id)
	if err != nil {
		return nil, err
	}
	if len(h) == 0 {
		return nil, errNoMembership
	}
	return &h[0], nil
}

// Find lists memberships by a name, an address or a number.
func (s *Store) Find(ctx context.Context, agency, period, words string, limit int) (list []plan.Held, total int, err error) {
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(strings.TrimSpace(words))) + "%"
	const where = "($2 = '' OR m.period_id = $2) AND lower(m.membership_id || ' ' || (m.body->>'address') || ' ' || (m.body->'people')::text) LIKE $3"
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM members.membership m WHERE m.agency_id = $1 AND "+where, agency, period, like).Scan(&total); err != nil {
		return nil, 0, err
	}
	list, err = held(ctx, s.DB, agency, where+" ORDER BY m.body->'people'->0->>'name', m.membership_id LIMIT $4", period, like, limit)
	return list, total, err
}

// Pay writes down money for a membership. The same payment sent twice counts once.
func (s *Store) Pay(ctx context.Context, agency, id, payment, on, how string, cents int64, by string) (*plan.Held, error) {
	today := s.Today()
	switch {
	case !plan.OKDay(on) || on > today:
		return nil, Problem{400, "bad_date", "Give the day the money came, such as " + today + "."}
	case cents == 0 || cents < -100_000_000 || cents > 100_000_000:
		return nil, Problem{400, "bad_amount", "Give the amount in cents; below zero for money given back."}
	case strings.TrimSpace(how) == "" || len(how) > 200 || len(payment) > 100:
		return nil, Problem{400, "say_how", "Say how it was paid, with the check or card reference."}
	}
	err := s.change(ctx, agency, by, func(j *job) error {
		h, err := held(ctx, j.tx, agency, "m.membership_id = $2", id)
		if err != nil {
			return err
		}
		if len(h) == 0 {
			return errNoMembership
		}
		if payment == "" {
			payment = newID("F")
		} else {
			var m, o, w string
			var c int64
			err := j.tx.QueryRow(ctx, "SELECT membership_id, paid_on, cents, how FROM members.payment WHERE agency_id = $1 AND payment_id = $2", agency, payment).Scan(&m, &o, &c, &w)
			if err == nil {
				if m != id || o != on || c != cents || w != how {
					return Problem{409, "payment_exists", "There is another payment with this number."}
				}
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		sum := h[0].Sum() + cents
		if sum > h[0].FeeCents {
			return Problem{409, "too_much", "The fee is " + plan.Dollars(h[0].FeeCents) + " and " + plan.Dollars(h[0].Sum()) + " was paid. No more may be taken."}
		}
		if sum < 0 {
			return Problem{409, "too_much_back", "Only " + plan.Dollars(h[0].Sum()) + " was paid."}
		}
		if _, err := j.tx.Exec(ctx, "INSERT INTO members.payment VALUES ($1, $2, $3, $4, $5, $6, $7, $8)", agency, payment, id, on, cents, how, by, s.Now()); err != nil {
			return err
		}
		return j.log(id, "paid", map[string]any{"payment_id": payment, "paid_on": on, "cents": cents, "how": how})
	})
	if err != nil {
		return nil, err
	}
	return s.Membership(ctx, agency, id)
}

// Leave ends a membership, or takes one person out of it.
func (s *Store) Leave(ctx context.Context, agency, id, person, on, why string, by string) (*plan.Held, error) {
	if !plan.OKDay(on) || strings.TrimSpace(why) == "" || len(why) > 500 {
		return nil, Problem{400, "say_why", "Give the last day and the reason."}
	}
	err := s.change(ctx, agency, by, func(j *job) error {
		h, err := held(ctx, j.tx, agency, "m.membership_id = $2", id)
		if err != nil {
			return err
		}
		if len(h) == 0 {
			return errNoMembership
		}
		m := &h[0].Membership
		if on < m.CoverFrom && on < m.EnrolledOn || on > m.CoverTo {
			return Problem{400, "bad_date", "The membership runs from " + m.CoverFrom + " to " + m.CoverTo + "."}
		}
		if m.EndedOn != "" {
			return Problem{409, "ended_already", "The membership ended on " + m.EndedOn + "."}
		}
		left := 0
		if person != "" {
			i := slices.IndexFunc(m.People, func(q plan.Person) bool { return q.PersonID == person })
			if i < 0 || m.People[i].LeftOn != "" {
				return Problem{404, "no_person", "There is no such person in it now."}
			}
			m.People[i].LeftOn = on
			for _, q := range m.People {
				if q.LeftOn == "" {
					left++
				}
			}
		}
		if left == 0 {
			m.EndedOn, m.EndedWhy = on, why
		}
		if err := j.put(m, false); err != nil {
			return err
		}
		return j.log(id, "left", map[string]any{"person_id": person, "on": on, "why": why})
	})
	if err != nil {
		return nil, err
	}
	return s.Membership(ctx, agency, id)
}

// Ask says what a membership does for a trip, and keeps the answer. Only the newest
// answer for a trip counts. keep is false for a look that changes nothing.
func (s *Store) Ask(ctx context.Context, agency string, t *plan.Trip, keep bool, by string) (*plan.Answer, error) {
	if err := t.Check(); err != nil {
		return nil, err
	}
	var a plan.Answer
	do := func(j *job) error {
		p, _, err := program(ctx, j.tx, agency)
		if err != nil {
			return err
		}
		var was []byte
		var version int
		var whole []byte
		err = j.tx.QueryRow(ctx, "SELECT version, trip, answer FROM members.answer WHERE agency_id = $1 AND trip_id = $2 AND newest", agency, t.TripID).Scan(&version, &was, &whole)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		maybe, err := held(ctx, j.tx, agency, "m.membership_id IN (SELECT membership_id FROM members.person WHERE agency_id = $1 AND name_key = $2) ORDER BY m.cover_to, m.membership_id", plan.Key(t.PatientName, ""))
		if err != nil {
			return err
		}
		var bad error
		a = p.Decide(t, maybe, func(person string) int {
			var n int
			// Rides before this one, so that asking again gives the same answer.
			if err := j.tx.QueryRow(ctx, "SELECT count(*) FROM members.answer WHERE agency_id = $1 AND person_id = $2 AND newest AND outcome = 'waive' AND (trip_date, trip_id) < ($3, $4)", agency, person, t.TripDate, t.TripID).Scan(&n); err != nil {
				bad = err
			}
			return n
		})
		if bad != nil || !keep {
			return bad
		}
		var before plan.Answer
		var trip plan.Trip
		if version > 0 && json.Unmarshal(was, &trip) == nil && json.Unmarshal(whole, &before) == nil && trip == *t && before == a {
			return nil
		}
		tb, err := json.Marshal(t)
		if err != nil {
			return err
		}
		ab, err := json.Marshal(a)
		if err != nil {
			return err
		}
		if _, err := j.tx.Exec(ctx, "UPDATE members.answer SET newest = false WHERE agency_id = $1 AND trip_id = $2 AND newest", agency, t.TripID); err != nil {
			return err
		}
		_, err = j.tx.Exec(ctx, "INSERT INTO members.answer VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, true)", agency, t.TripID, version+1, a.PersonID, a.PeriodID, t.TripDate, a.Outcome, a.WaiveCents, a.Medicare, t.Payer != "none", tb, ab, by, s.Now())
		return err
	}
	if err := s.change(ctx, agency, by, do); err != nil {
		return nil, err
	}
	return &a, nil
}

// Overview is where a program stands today.
type Overview struct {
	Today   string        `json:"today"`
	Program *plan.Program `json:"program"`
	Version int           `json:"version"`
	Taken   int64         `json:"taken_cents"` // for memberships that still run
	Bonded  int64         `json:"bonded_cents"`
	Periods []Standing    `json:"periods"`
	Years   []Year        `json:"years"`
}

// Standing is one period.
type Standing struct {
	plan.Period
	Memberships int          `json:"memberships"`
	People      int          `json:"people"`
	FeesCents   int64        `json:"fees_cents"`
	OpenCents   int64        `json:"open_cents"` // promised and not paid
	MaySell     bool         `json:"may_sell"`   // today, in at least one area
	Issues      []plan.Issue `json:"issues"`
	Tests       []plan.Test  `json:"tests"`
}

// Year is what came in during a calendar year, which the state is told.
type Year struct {
	Year  int   `json:"year"`
	Cents int64 `json:"collected_cents"`
	Back  int64 `json:"given_back_cents"`
}

// Look gives the overview.
func (s *Store) Look(ctx context.Context, agency string) (*Overview, error) {
	p, v, err := program(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	today := s.Today()
	o := &Overview{Today: today, Program: p, Version: v, Bonded: p.Bonded(today), Periods: []Standing{}, Years: []Year{}}
	if o.Taken, err = taken(ctx, s.DB, agency, today); err != nil {
		return nil, err
	}
	for _, x := range p.Periods {
		h, err := held(ctx, s.DB, agency, "m.period_id = $2", x.PeriodID)
		if err != nil {
			return nil, err
		}
		rows, err := s.DB.Query(ctx, "SELECT trip_date, waive, medicare, insured FROM members.answer WHERE agency_id = $1 AND period_id = $2 AND newest AND outcome = 'waive'", agency, x.PeriodID)
		if err != nil {
			return nil, err
		}
		uses, err := pgx.CollectRows(rows, pgx.RowToStructByPos[plan.Use])
		if err != nil {
			return nil, err
		}
		st := Standing{Period: x, Memberships: len(h), Issues: p.Issues(&x, today, o.Taken), Tests: plan.Tests(&x, h, uses, today, Lag)}
		for i := range h {
			st.People += len(h[i].People)
			st.FeesCents += h[i].Sum()
			if h[i].EndedOn == "" {
				st.OpenCents += h[i].FeeCents - h[i].Sum()
			}
		}
		stopped := map[string]bool{}
		for _, i := range st.Issues {
			if i.Weight == "stop" {
				stopped[i.AreaID] = true
			}
		}
		if !stopped[""] && today >= x.EnrollFrom && today <= x.EnrollTo {
			for _, a := range p.Areas {
				st.MaySell = st.MaySell || !stopped[a.AreaID]
			}
		}
		o.Periods = append(o.Periods, st)
	}
	rows, err := s.DB.Query(ctx, "SELECT left(paid_on, 4)::int, coalesce(sum(cents) FILTER (WHERE cents > 0), 0)::bigint, coalesce(-sum(cents) FILTER (WHERE cents < 0), 0)::bigint FROM members.payment WHERE agency_id = $1 GROUP BY 1 ORDER BY 1 DESC", agency)
	if err != nil {
		return nil, err
	}
	if o.Years, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Year]); err != nil {
		return nil, err
	}
	return o, nil
}

// Row is a line of the list the state gets after enrollment.
type Row struct {
	MembershipID string `json:"membership_id"`
	Name         string `json:"name"`
	Address      string `json:"address"`
	EnrolledOn   string `json:"enrolled_on"`
	FeeCents     int64  `json:"fee_paid_cents"`
}

// List is every member of a period, with the fee on the first person of a household.
func (s *Store) List(ctx context.Context, agency, period string) ([]Row, error) {
	p, _, err := program(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	if p.Period(period) == nil {
		return nil, Problem{404, "no_period", "There is no such enrollment period."}
	}
	h, err := held(ctx, s.DB, agency, "m.period_id = $2 ORDER BY m.body->>'enrolled_on', m.membership_id", period)
	if err != nil {
		return nil, err
	}
	out := []Row{}
	for i := range h {
		if h[i].Sum() == 0 {
			continue // nobody is a subscriber who never paid
		}
		for k, q := range h[i].People {
			r := Row{h[i].MembershipID, q.Name, h[i].Address, h[i].EnrolledOn, 0}
			if k == 0 {
				r.FeeCents = h[i].Sum()
			}
			out = append(out, r)
		}
	}
	return out, nil
}

// Renewals are households whose year ends soon and who are not in the next one.
func (s *Store) Renewals(ctx context.Context, agency string, days int) ([]plan.Held, error) {
	today := s.Today()
	return held(ctx, s.DB, agency, `m.cover_to >= $2 AND m.cover_to <= $3 AND coalesce(m.body->>'ended_on', '') = ''
		AND NOT EXISTS (SELECT 1 FROM members.person a JOIN members.person b USING (agency_id, name_key) JOIN members.membership n ON n.agency_id = b.agency_id AND n.membership_id = b.membership_id
			WHERE a.agency_id = m.agency_id AND a.membership_id = m.membership_id AND n.cover_to > m.cover_to) ORDER BY m.cover_to, m.membership_id LIMIT 1000`, today, plan.Add(today, days))
}
