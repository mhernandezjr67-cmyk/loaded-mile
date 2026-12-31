// Package store keeps the cases in PostgreSQL. Events are only added; one that was
// typed in wrongly is struck, with a reason, and stays readable.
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

	"loadedmile/audits/cases"
	"loadedmile/audits/rules"
	"loadedmile/audits/stat"
)

//go:embed schema.sql
var schema string

// Store is the database.
type Store struct {
	DB  *pgxpool.Pool
	Now func() time.Time
	// Zone decides which day it is. The letters' days are Texas days.
	Zone *time.Location
}

// Problem is an answer to a request that can not be done, and why.
type Problem struct {
	Status     int
	Code, Text string
}

func (p Problem) Error() string { return p.Text }

func bad(code, f string, a ...any) error { return Problem{400, code, fmt.Sprintf(f, a...)} }

var errNoCase = Problem{404, "no_case", "There is no such case here."}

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
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203173);\n"+schema+"\nCOMMIT;"); err != nil {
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

// Today is the day it is.
func (s *Store) Today() string { return s.Now().In(s.Zone).Format(rules.Day) }

type reader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// head is what is kept of the case itself.
type head struct {
	cases.Case
	Plan *cases.Sample `json:"plan,omitempty"`
}

// Struck is an event that somebody took back.
type Struck struct {
	cases.Event
	StruckBy string `json:"struck_by"`
	StruckAt string `json:"struck_at"`
	Why      string `json:"why"`
}

// Full is a case with everything that belongs to it.
type Full struct {
	Case   *cases.Case   `json:"case"`
	View   *cases.View   `json:"view"`
	Plan   *cases.Sample `json:"plan,omitempty"` // how the agency drew its own sample
	Struck []Struck      `json:"struck"`
	MadeBy string        `json:"made_by"`
	MadeAt string        `json:"made_at"`
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	var p, q any
	return json.Unmarshal(x, &p) == nil && json.Unmarshal(y, &q) == nil && reflect.DeepEqual(p, q)
}

// load reads cases. One query for each kind of row, however many cases there are.
func load(ctx context.Context, db reader, where string, args ...any) ([]*Full, error) {
	var out []*Full
	by := map[[2]string]*Full{}
	rows, err := db.Query(ctx, "SELECT body, made_by, made_at FROM audits.review r WHERE "+where+" ORDER BY agency_id, case_id", args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var b []byte
		var at time.Time
		f := &Full{Struck: []Struck{}}
		if err := rows.Scan(&b, &f.MadeBy, &at); err != nil {
			return nil, err
		}
		var h head
		if err := json.Unmarshal(b, &h); err != nil {
			return nil, err
		}
		h.Claims, h.Events = []cases.Claim{}, []cases.Event{}
		f.Case, f.Plan, f.MadeAt = &h.Case, h.Plan, stamp(at)
		by[[2]string{h.AgencyID, h.CaseID}] = f
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = db.Query(ctx, "SELECT c.agency_id, c.case_id, c.body FROM audits.claim c JOIN audits.review r USING (agency_id, case_id) WHERE "+where+" ORDER BY c.agency_id, c.case_id, c.n", args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var a, id string
		var b []byte
		var k cases.Claim
		if err := errors.Join(rows.Scan(&a, &id, &b), json.Unmarshal(b, &k)); err != nil {
			return nil, err
		}
		if f := by[[2]string{a, id}]; f != nil {
			f.Case.Claims = append(f.Case.Claims, k)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = db.Query(ctx, "SELECT e.agency_id, e.case_id, e.seq, e.body, e.by, e.at, e.struck_by, e.struck_at, e.struck_why FROM audits.event e JOIN audits.review r USING (agency_id, case_id) WHERE "+where+" ORDER BY e.agency_id, e.case_id, e.seq", args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var a, id, who string
		var b []byte
		var seq int
		var at time.Time
		var sby, why *string
		var sat *time.Time
		var e cases.Event
		if err := rows.Scan(&a, &id, &seq, &b, &who, &at, &sby, &sat, &why); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &e); err != nil {
			return nil, err
		}
		e.Seq, e.By, e.At = seq, who, stamp(at)
		f := by[[2]string{a, id}]
		switch {
		case f == nil:
		case sby != nil:
			f.Struck = append(f.Struck, Struck{e, *sby, stamp(*sat), *why})
		default:
			f.Case.Events = append(f.Case.Events, e)
		}
	}
	for _, f := range out {
		slices.SortStableFunc(f.Case.Events, func(x, y cases.Event) int { return strings.Compare(x.On, y.On) })
	}
	return out, rows.Err()
}

// Get reads one case and works out where it stands.
func (s *Store) Get(ctx context.Context, agency, id string) (*Full, error) {
	f, err := load(ctx, s.DB, "r.agency_id = $1 AND r.case_id = $2", agency, id)
	if err != nil {
		return nil, err
	}
	if len(f) == 0 {
		return nil, errNoCase
	}
	f[0].View = f[0].Case.Look(s.Today())
	return f[0], nil
}

// Open cases of some agencies, or of all with nil.
func (s *Store) Open(ctx context.Context, agencies []string) ([]*Full, error) {
	return s.list(ctx, "NOT r.closed AND ($1::text[] IS NULL OR r.agency_id = ANY($1))", agencies)
}

// All cases of some agencies, or of all with nil.
func (s *Store) All(ctx context.Context, agencies []string) ([]*Full, error) {
	return s.list(ctx, "($1::text[] IS NULL OR r.agency_id = ANY($1))", agencies)
}

// ByClaim gives the cases a claim is or was in.
func (s *Store) ByClaim(ctx context.Context, agency, claim string) ([]*Full, error) {
	return s.list(ctx, "r.agency_id = $1 AND EXISTS (SELECT 1 FROM audits.claim k WHERE k.agency_id = r.agency_id AND k.case_id = r.case_id AND k.claim_id = $2)", agency, claim)
}

func (s *Store) list(ctx context.Context, where string, args ...any) ([]*Full, error) {
	f, err := load(ctx, s.DB, where, args...)
	today := s.Today()
	for _, x := range f {
		x.View = x.Case.Brief(today)
	}
	return f, err
}

// Agencies are those that have a case.
func (s *Store) Agencies(ctx context.Context) ([]string, error) {
	rows, err := s.DB.Query(ctx, "SELECT DISTINCT agency_id FROM audits.review ORDER BY 1")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func newID() string {
	b := make([]byte, 6)
	rand.Read(b) //nolint:errcheck // it never fails
	return "AU-" + strings.ToUpper(hex.EncodeToString(b))
}

// Make begins a case. The same case sent twice is made once.
func (s *Store) Make(ctx context.Context, c *cases.Case, plan *cases.Sample, by string) (*Full, error) {
	if c.CaseID == "" {
		c.CaseID = newID()
	}
	if len(c.Events) > 0 {
		return nil, bad("no_events", "Make the case first, then add what happened.")
	}
	if err := c.Check(); err != nil {
		return nil, err
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // after a commit this does nothing
	claims := c.Claims
	h := head{*c, plan}
	h.Claims, h.Events = nil, nil
	b, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	tag, err := tx.Exec(ctx, "INSERT INTO audits.review (agency_id, case_id, body, made_by, made_at) VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING", c.AgencyID, c.CaseID, b, by, s.Now())
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		tx.Rollback(ctx) //nolint:errcheck // nothing was written
		f, err := s.Get(ctx, c.AgencyID, c.CaseID)
		if err != nil {
			return nil, err
		}
		was := *f.Case
		was.Claims, was.Events = nil, nil
		if !same(was, h.Case) {
			return nil, Problem{409, "case_exists", "There is another case with this number."}
		}
		return f, nil
	}
	if err := putClaims(ctx, tx, c, claims, 0); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.Get(ctx, c.AgencyID, c.CaseID)
}

func putClaims(ctx context.Context, tx pgx.Tx, c *cases.Case, claims []cases.Claim, from int) error {
	rows := make([][]any, len(claims))
	for i, k := range claims {
		b, err := json.Marshal(k)
		if err != nil {
			return err
		}
		rows[i] = []any{c.AgencyID, c.CaseID, from + i, k.ClaimID, b}
	}
	_, err := tx.CopyFrom(ctx, pgx.Identifier{"audits", "claim"}, []string{"agency_id", "case_id", "n", "claim_id", "body"}, pgx.CopyFromRows(rows))
	return err
}

// change locks one case, lets do work on it, and keeps what it says.
func (s *Store) change(ctx context.Context, agency, id string, do func(pgx.Tx, *Full) error) (*Full, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // after a commit this does nothing
	if err := tx.QueryRow(ctx, "SELECT 1 FROM audits.review WHERE agency_id = $1 AND case_id = $2 FOR UPDATE", agency, id).Scan(new(int)); errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoCase
	} else if err != nil {
		return nil, err
	}
	f, err := load(ctx, tx, "r.agency_id = $1 AND r.case_id = $2", agency, id)
	if err != nil {
		return nil, err
	}
	if err := do(tx, f[0]); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.Get(ctx, agency, id)
}

// Claims adds claims to a case, such as those of the next round. A claim that is
// there already must be the same.
func (s *Store) Claims(ctx context.Context, agency, id string, add []cases.Claim) (*Full, error) {
	return s.change(ctx, agency, id, func(tx pgx.Tx, f *Full) error {
		var fresh []cases.Claim
		for _, k := range add {
			i := slices.IndexFunc(f.Case.Claims, func(x cases.Claim) bool { return x.ClaimID == k.ClaimID })
			if i < 0 {
				fresh = append(fresh, k)
			} else if f.Case.Claims[i] != k {
				return Problem{409, "claim_differs", "Claim " + k.ClaimID + " is in the case with other facts."}
			}
		}
		n := len(f.Case.Claims)
		f.Case.Claims = append(f.Case.Claims, fresh...)
		if err := f.Case.Check(); err != nil {
			return err
		}
		return putClaims(ctx, tx, f.Case, fresh, n)
	})
}

// Add writes down that something happened. key is the sender's own name for it.
func (s *Store) Add(ctx context.Context, agency, id, key, by string, e cases.Event) (*Full, error) {
	if len(key) > 200 || strings.ToValidUTF8(key, "") != key || strings.ContainsRune(key, 0) {
		return nil, bad("bad_key", "The key can not be used.")
	}
	return s.change(ctx, agency, id, func(tx pgx.Tx, f *Full) error {
		e.Seq, e.By, e.At = 0, "", ""
		if key != "" {
			var b []byte
			err := tx.QueryRow(ctx, "SELECT body FROM audits.event WHERE agency_id = $1 AND case_id = $2 AND key = $3", agency, id, key).Scan(&b)
			if err == nil {
				var was cases.Event
				if err := json.Unmarshal(b, &was); err != nil {
					return err
				}
				if !same(was, e) {
					return Problem{409, "key_used", "Something else was sent with this key."}
				}
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if e.Type == "look_ended" && e.Sample == nil {
			e.Sample = f.Plan
		}
		if err := f.Case.Take(e, s.Today()); err != nil {
			return err
		}
		return s.put(ctx, tx, f, key, by, e)
	})
}

func (s *Store) put(ctx context.Context, tx pgx.Tx, f *Full, key, by string, e cases.Event) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	c := f.Case
	if _, err := tx.Exec(ctx, "INSERT INTO audits.event (agency_id, case_id, seq, key, body, by, at) SELECT $1, $2, coalesce(max(seq), 0) + 1, nullif($3, ''), $4, $5, $6 FROM audits.event WHERE agency_id = $1 AND case_id = $2", c.AgencyID, c.CaseID, key, b, by, s.Now()); err != nil {
		return err
	}
	if e.Type == "closed" {
		_, err = tx.Exec(ctx, "UPDATE audits.review SET closed = true WHERE agency_id = $1 AND case_id = $2", c.AgencyID, c.CaseID)
	}
	return err
}

// Strike takes back an event that was typed in wrongly. What came after it has to
// make sense without it.
func (s *Store) Strike(ctx context.Context, agency, id string, seq int, by, why string) (*Full, error) {
	if why = strings.TrimSpace(why); why == "" || len(why) > 1000 {
		return nil, bad("say_why", "Say why it is taken back, in up to 1,000 letters.")
	}
	return s.change(ctx, agency, id, func(tx pgx.Tx, f *Full) error {
		left := *f.Case
		left.Events = nil
		all := slices.Clone(f.Case.Events)
		slices.SortFunc(all, func(a, b cases.Event) int { return a.Seq - b.Seq })
		found := false
		closed := false
		for _, e := range all {
			if e.Seq == seq {
				found = true
				continue
			}
			closed = closed || e.Type == "closed"
			if err := left.Take(e, "2100-12-31"); err != nil {
				return Problem{409, "others_need_it", "Something that came after it needs it: " + cases.Types[e.Type] + " on " + e.On + ". Take that back first."}
			}
		}
		if !found {
			return Problem{404, "no_event", "There is no such event, or it was taken back already."}
		}
		if _, err := tx.Exec(ctx, "UPDATE audits.event SET struck_by = $4, struck_at = $5, struck_why = $6 WHERE agency_id = $1 AND case_id = $2 AND seq = $3", agency, id, seq, by, s.Now(), why); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE audits.review SET closed = $3 WHERE agency_id = $1 AND case_id = $2", agency, id, closed)
		return err
	})
}

// Part is one part of a list to draw from.
type Part struct {
	Name   string        `json:"name"`
	Take   int           `json:"take"`
	Claims []cases.Claim `json:"claims"`
}

// Drawing asks for an own review with a random sample.
type Drawing struct {
	CaseID string `json:"case_id"`
	Name   string `json:"name"`
	Payer  string `json:"payer"`
	Seed   string `json:"seed"`
	Parts  []Part `json:"parts"`
}

// Draw picks claims by chance and begins the agency's own review of them.
func (s *Store) Draw(ctx context.Context, agency string, d Drawing, by string) (*Full, error) {
	if len(d.Parts) == 0 || len(d.Parts) > 100 {
		return nil, bad("no_list", "Give the list of claims to draw from, in 1 to 100 parts.")
	}
	c := &cases.Case{AgencyID: agency, CaseID: d.CaseID, Name: d.Name, Kind: "own", Payer: d.Payer}
	plan := &cases.Sample{Unit: "claim", RandomSeed: d.Seed}
	seen := map[string]bool{}
	for _, p := range d.Parts {
		whole := cases.Case{AgencyID: agency, CaseID: "x", Name: "x", Kind: "own", Payer: d.Payer, Claims: p.Claims}
		if err := whole.Check(); err != nil {
			return nil, err
		}
		x := cases.Stratum{Name: p.Name, Units: len(p.Claims)}
		ids, at := make([]string, len(p.Claims)), map[string]cases.Claim{}
		for i, k := range p.Claims {
			if seen[k.ClaimID] {
				return nil, bad("twice", "Claim %s is in two parts.", k.ClaimID)
			}
			if k.PaidCents == 0 {
				return nil, bad("unpaid", "Claim %s was paid nothing, so it does not belong in the list.", k.ClaimID)
			}
			seen[k.ClaimID] = true
			ids[i], at[k.ClaimID] = k.ClaimID, k
			x.PaidCents += k.PaidCents
		}
		picks, err := stat.Draw(ids, p.Take, d.Seed)
		if err != nil {
			return nil, bad("can_not_draw", "%v", err)
		}
		for _, y := range picks {
			k := at[y.ID]
			k.Stratum = p.Name
			c.Claims = append(c.Claims, k)
			plan.RandomOrder = append(plan.RandomOrder, cases.Pick{Row: y.Row, ClaimID: y.ID})
		}
		plan.Strata = append(plan.Strata, x)
	}
	return s.Make(ctx, c, plan, by)
}
