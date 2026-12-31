// Package server is the hours program: it keeps when each person was on duty, finds what
// is wrong with it while somebody still remembers, and works out what a pay period comes to.
package server

import (
	"cmp"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/hours/pay"
	"loadedmile/state/site"
)

//go:embed schema.sql
var schema string

// Server is the program.
type Server struct {
	DB       *pgxpool.Pool
	Dispatch *Part // nil when there is no dispatch part
	Crews    *Part // nil when there is no crew part
	Training *Part // nil when there is no training part
	Gated    bool  // the shared sign-in is in front
	Now      func() time.Time
	Zone     *time.Location
	Log      func(string, ...any)

	files *site.Files
	tick  sync.Mutex
}

// New prepares the database.
func New(ctx context.Context, db *pgxpool.Pool) (*Server, error) {
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7301160)`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schema)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("preparing the database: %w", err)
	}
	return &Server{DB: db, Now: time.Now, Zone: time.Local, Log: log.Printf}, nil
}

// Refusal is an answer a person can act on.
type Refusal struct {
	Status      int
	Code, Words string
}

func (r *Refusal) Error() string { return r.Words }

func no(status int, code, form string, a ...any) error {
	return &Refusal{status, code, fmt.Sprintf(form, a...)}
}

func newID(kind string) string {
	b := make([]byte, 6)
	rand.Read(b) //nolint:errcheck // it never fails
	return kind + "-" + strings.ToUpper(hex.EncodeToString(b))
}

func clip(s string, most int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > most {
		return string(r[:most])
	}
	return string(r)
}

const isoDay = time.DateOnly

// day gives midnight at the agency.
func (s *Server) day(text string) (time.Time, error) {
	d, err := time.ParseInLocation(isoDay, text, s.Zone)
	if err != nil || d.Year() < 1990 || d.Year() > 2100 {
		return d, no(400, "bad_date", "A date has to look like 2026-12-31.")
	}
	return d, nil
}

func (s *Server) today() time.Time {
	n := s.Now().In(s.Zone)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, s.Zone)
}

// Settings are one agency's.
type Settings struct {
	WeekDay     int         `json:"week_day"`     // the workweek starts on this day, 0 is Sunday
	WeekStart   int         `json:"week_start"`   // at this many minutes past midnight
	Round       int         `json:"round"`        // clock times to the nearest 1, 5, 6 or 15 minutes
	Period      string      `json:"period"`       // week, two_weeks, half_month or month
	PeriodFirst string      `json:"period_first"` // the first day of one two-week period
	Sleep       bool        `json:"sleep"`        // leave sleep out of 24-hour duties, where people agreed
	SleepFrom   int         `json:"sleep_from"`
	SleepTo     int         `json:"sleep_to"`
	SleepPiece  bool        `json:"sleep_one_piece"` // the 5 hours have to be in one piece
	AfterCall   int64       `json:"after_call"`      // minutes until a person can sleep again after a call
	Extras      []pay.Extra `json:"extras"`
	Kinds       []Kind      `json:"kinds"`
	LongDuty    int64       `json:"long_duty"` // minutes on duty without a rest that are pointed out
	Rest        int64       `json:"rest"`      // less rest than this between two duties is pointed out
	OpenAfter   int64       `json:"open_after"`
	LateOut     int64       `json:"late_out"` // minutes after the planned end that are asked about
}

// Kind is a kind of work with its own rate.
type Kind struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

// Usual are the settings a new agency starts with.
func Usual() Settings {
	return Settings{Period: "two_weeks", PeriodFirst: "2026-01-04", Round: 1, SleepFrom: 22 * 60, SleepTo: 6 * 60, AfterCall: 30, Extras: []pay.Extra{},
		Kinds: []Kind{{"ambulance", "On the ambulance"}, {"training", "Training"}, {"office", "Office"}}, LongDuty: 16 * 60, Rest: 8 * 60, OpenAfter: 120, LateOut: 60}
}

func (s *Server) rules(set Settings) pay.Rules {
	return pay.Rules{Zone: s.Zone, WeekDay: time.Weekday(set.WeekDay), WeekStart: set.WeekStart, Round: set.Round, After: 2400,
		Sleep: pay.Sleep{On: set.Sleep, From: set.SleepFrom, To: set.SleepTo, Least: 300, OnePiece: set.SleepPiece, AfterCall: set.AfterCall}, Extras: set.Extras}
}

type db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *Server) settings(ctx context.Context, q db, agency string) (set Settings, version int, err error) {
	var b []byte
	err = q.QueryRow(ctx, `SELECT settings, version FROM hours.agencies WHERE agency_id=$1`, agency).Scan(&b, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return set, 0, no(404, "no_agency", "There is no agency %s here.", clip(agency, 60))
	}
	if err != nil {
		return set, 0, err
	}
	return set, version, json.Unmarshal(b, &set)
}

// SaveSettings keeps new settings.
func (s *Server) SaveSettings(ctx context.Context, agency, who string, base int, set Settings) error {
	bad := func(form string, a ...any) error { return no(400, "bad_setting", form, a...) }
	day := func(m int) bool { return m >= 0 && m < 1440 }
	switch {
	case set.WeekDay < 0 || set.WeekDay > 6 || !day(set.WeekStart):
		return bad("The start of the workweek is not right.")
	case !slices.Contains([]int{0, 1, 5, 6, 15}, set.Round):
		return bad("Clock times can be rounded to 5, 6 or 15 minutes, or not at all (29 CFR 785.48).")
	case !slices.Contains([]string{"week", "two_weeks", "half_month", "month"}, set.Period):
		return bad("The pay period is week, two_weeks, half_month or month.")
	case !day(set.SleepFrom) || !day(set.SleepTo):
		return bad("The sleeping time is not right.")
	case (set.SleepTo-set.SleepFrom+1440)%1440 > 480 || (set.SleepTo-set.SleepFrom+1440)%1440 < 300:
		return bad("The sleeping time has to be from 5 to 8 hours. No more than 8 may be left out (29 CFR 785.22).")
	case set.AfterCall < 0 || set.AfterCall > 240 || set.LongDuty < 0 || set.Rest < 0 || set.OpenAfter < 0 || set.LateOut < 0:
		return bad("A number is not right.")
	case len(set.Kinds) == 0 || len(set.Kinds) > 30 || len(set.Extras) > 20:
		return bad("There has to be at least one kind of work, and no more than 30.")
	}
	if set.Period == "two_weeks" {
		d, err := s.day(set.PeriodFirst)
		if err != nil {
			return err
		}
		if int(d.Weekday()) != set.WeekDay {
			return bad("The pay period has to start on the day the workweek starts, or overtime cannot be paid with its own hours.")
		}
	}
	seen := map[string]bool{}
	for i, k := range set.Kinds {
		k.Key, k.Name = clip(k.Key, 30), clip(k.Name, 60)
		if k.Name == "" {
			return bad("A kind of work needs a name.")
		}
		if k.Key == "" {
			k.Key = strings.ToLower(newID("k"))
		}
		if seen[k.Key] {
			return bad("Two kinds of work are the same.")
		}
		seen[k.Key] = true
		set.Kinds[i] = k
	}
	for i, e := range set.Extras {
		if set.Extras[i].Name = clip(e.Name, 60); set.Extras[i].Name == "" || e.Cents <= 0 || e.Cents > 100_00 || !day(e.From) || !day(e.To) || len(e.Weekdays) > 7 {
			return bad("Extra money for some hours needs a name, an amount and times.")
		}
	}
	b, err := json.Marshal(set)
	if err != nil {
		return err
	}
	return s.do(ctx, agency, who, "settings", "", "", func(tx pgx.Tx) error {
		// A kind that somebody has a rate or time for cannot go.
		var used string
		err := tx.QueryRow(ctx, `SELECT kind FROM (SELECT kind FROM hours.rates WHERE agency_id=$1 UNION SELECT kind FROM hours.duties WHERE agency_id=$1 AND kind<>'' AND NOT removed) x WHERE NOT kind=ANY($2) LIMIT 1`, agency, keys(set.Kinds)).Scan(&used)
		if err == nil {
			return bad("The kind of work %q is in use. Give it another name if you like, but keep it.", used)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		got, err := tx.Exec(ctx, `UPDATE hours.agencies SET settings=$2, version=version+1 WHERE agency_id=$1 AND version=$3`, agency, b, base)
		if err == nil && got.RowsAffected() == 0 {
			return no(409, "changed", "Somebody else saved the setup while you were working on it. Load it again.")
		}
		return err
	})
}

func keys(k []Kind) (out []string) {
	for _, x := range k {
		out = append(out, x.Key)
	}
	return out
}

// at gives the program with the clock of one agency: its workweeks and days begin when
// they do there. An agency without a time zone of its own has the program's.
func (s *Server) at(ctx context.Context, agency string) (*Server, error) {
	var name string
	if err := s.DB.QueryRow(ctx, `SELECT timezone FROM hours.agencies WHERE agency_id=$1`, agency).Scan(&name); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	zone, err := time.LoadLocation(name)
	if name == "" || err != nil {
		return s, nil
	}
	return &Server{DB: s.DB, Dispatch: s.Dispatch, Crews: s.Crews, Training: s.Training, Gated: s.Gated, Now: s.Now, Zone: zone, Log: s.Log, files: s.files}, nil
}

// AddAgency makes sure an agency is known here.
func (s *Server) AddAgency(ctx context.Context, id, name, timezone string) error {
	if id == "" || len(id) > 60 {
		return no(400, "bad_agency", "An agency needs an ID of up to 60 characters.")
	}
	if _, err := time.LoadLocation(timezone); err != nil || timezone == "Local" {
		return no(400, "bad_zone", "A time zone has to look like America/Chicago.")
	}
	b, err := json.Marshal(Usual())
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO hours.agencies (agency_id, name, settings, timezone) VALUES ($1,$2,$3,$4) ON CONFLICT (agency_id) DO UPDATE SET name=coalesce(nullif(EXCLUDED.name,''),hours.agencies.name), timezone=coalesce(nullif(EXCLUDED.timezone,''),hours.agencies.timezone)
		WHERE EXCLUDED.name NOT IN ('', hours.agencies.name) OR EXCLUDED.timezone NOT IN ('', hours.agencies.timezone)`, id, name, b, timezone)
	return err
}

// do runs one change under the agency's lock and writes down who did it.
func (s *Server) do(ctx context.Context, agency, who, what, staff, detail string, f func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var ok bool
		err := tx.QueryRow(ctx, `SELECT true FROM hours.agencies WHERE agency_id=$1 FOR UPDATE`, agency).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(404, "no_agency", "There is no agency %s here.", clip(agency, 60))
		}
		if err != nil {
			return err
		}
		if err := f(tx); err != nil {
			return err
		}
		if what == "" {
			return nil
		}
		_, err = tx.Exec(ctx, `INSERT INTO hours.events (agency_id, at, who, what, staff_id, detail) VALUES ($1,$2,$3,$4,$5,$6)`, agency, s.Now(), who, what, staff, clip(detail, 1000))
		return err
	})
}

// Person is somebody who works here.
type Person struct {
	StaffID     string  `json:"staff_id" db:"staff_id"`
	Name        string  `json:"name" db:"name"`
	InDispatch  bool    `json:"in_dispatch" db:"in_dispatch"`
	Active      bool    `json:"active" db:"active"`
	Exempt      bool    `json:"exempt" db:"exempt"`
	AgreedOn    *string `json:"agreed_on" db:"agreed_on"`
	AgreedUntil *string `json:"agreed_until" db:"agreed_until"`
	Kind        string  `json:"kind" db:"kind"` // of work they usually do
	PayrollID   string  `json:"payroll_id" db:"payroll_id"`
	Note        string  `json:"note" db:"note"`
	Rates       []Rate  `json:"rates" db:"-"`
}

// Rate is what an hour of one kind of work is worth from a day on.
type Rate struct {
	StaffID string `json:"-" db:"staff_id"`
	Kind    string `json:"kind" db:"kind"`
	From    string `json:"from_date" db:"from_date"`
	Cents   int64  `json:"cents" db:"cents"`
}

func (s *Server) people(ctx context.Context, q db, agency string) ([]Person, error) {
	rows, err := q.Query(ctx, `SELECT staff_id, name, in_dispatch, active, exempt, to_char(agreed_on,'YYYY-MM-DD') AS agreed_on, to_char(agreed_until,'YYYY-MM-DD') AS agreed_until, kind, payroll_id, note FROM hours.people WHERE agency_id=$1 ORDER BY active DESC, name, staff_id`, agency)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByName[Person])
	if err != nil {
		return nil, err
	}
	rows, err = q.Query(ctx, `SELECT staff_id, kind, to_char(from_date,'YYYY-MM-DD') AS from_date, cents FROM hours.rates WHERE agency_id=$1 ORDER BY kind, hours.rates.from_date DESC`, agency)
	if err != nil {
		return nil, err
	}
	rates, err := pgx.CollectRows(rows, pgx.RowToStructByName[Rate])
	if err != nil {
		return nil, err
	}
	at := map[string]int{}
	for i := range list {
		at[list[i].StaffID], list[i].Rates = i, []Rate{}
	}
	for _, r := range rates {
		if i, ok := at[r.StaffID]; ok {
			list[i].Rates = append(list[i].Rates, r)
		}
	}
	return list, nil
}

// rate gives what an hour is worth on a day. A kind without a rate of its own is paid at
// the person's usual one.
func (p *Person) rate(set Settings) func(kind string, on time.Time) (int64, bool) {
	usual := cmp.Or(p.Kind, set.Kinds[0].Key)
	find := func(kind, day string) (int64, bool) {
		for _, r := range p.Rates { // the newest first
			if r.Kind == kind && r.From <= day {
				return r.Cents, true
			}
		}
		return 0, false
	}
	return func(kind string, on time.Time) (int64, bool) {
		day := on.Format(isoDay)
		if c, ok := find(cmp.Or(kind, usual), day); ok {
			return c, true
		}
		return find(usual, day)
	}
}

func (p *Person) agreed(on time.Time) bool {
	d := on.Format(isoDay)
	return p.AgreedOn != nil && *p.AgreedOn <= d && (p.AgreedUntil == nil || *p.AgreedUntil >= d)
}

// SavePerson changes what is known about somebody, or adds one who is not in dispatch.
func (s *Server) SavePerson(ctx context.Context, agency, who string, p Person) (string, error) {
	p.Name, p.PayrollID, p.Note, p.StaffID = clip(p.Name, 100), clip(p.PayrollID, 40), clip(p.Note, 1000), clip(p.StaffID, 60)
	if p.Name == "" {
		return "", no(400, "no_name", "The person needs a name.")
	}
	var on, until *time.Time
	for _, x := range []struct {
		in *string
		to **time.Time
	}{{p.AgreedOn, &on}, {p.AgreedUntil, &until}} {
		if x.in != nil && *x.in != "" {
			d, err := s.day(*x.in)
			if err != nil {
				return "", err
			}
			*x.to = &d
		}
	}
	if until != nil && (on == nil || until.Before(*on)) {
		return "", no(400, "bad_date", "The agreement ends before it starts.")
	}
	if p.StaffID == "" {
		p.StaffID = newID("STF")
	}
	return p.StaffID, s.do(ctx, agency, who, "person_saved", p.StaffID, "", func(tx pgx.Tx) error {
		set, _, err := s.settings(ctx, tx, agency)
		if err != nil {
			return err
		}
		if p.Kind != "" && !slices.Contains(keys(set.Kinds), p.Kind) {
			return no(400, "bad_kind", "There is no such kind of work.")
		}
		_, err = tx.Exec(ctx, `INSERT INTO hours.people (agency_id, staff_id, name, active, exempt, agreed_on, agreed_until, kind, payroll_id, note) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT (agency_id, staff_id) DO UPDATE SET name=CASE WHEN hours.people.in_dispatch THEN hours.people.name ELSE EXCLUDED.name END, active=EXCLUDED.active, exempt=EXCLUDED.exempt, agreed_on=EXCLUDED.agreed_on, agreed_until=EXCLUDED.agreed_until, kind=EXCLUDED.kind, payroll_id=EXCLUDED.payroll_id, note=EXCLUDED.note`,
			agency, p.StaffID, p.Name, p.Active, p.Exempt, iso(on), iso(until), p.Kind, p.PayrollID, p.Note)
		return err
	})
}

func iso(t *time.Time) *string {
	if t == nil {
		return nil
	}
	d := t.Format(isoDay)
	return &d
}

// SaveRate sets a rate from a day on. A rate for a day that is in an approved period may
// change too: the difference is then owed with the next pay.
func (s *Server) SaveRate(ctx context.Context, agency, who, staff string, r Rate) error {
	d, err := s.day(r.From)
	if err != nil {
		return err
	}
	if r.Cents < 100 || r.Cents > 1_000_00 {
		return no(400, "bad_rate", "An hourly rate has to be from $1 to $1,000.")
	}
	return s.do(ctx, agency, who, "rate", staff, fmt.Sprintf("%s %d from %s", r.Kind, r.Cents, r.From), func(tx pgx.Tx) error {
		set, _, err := s.settings(ctx, tx, agency)
		if err != nil {
			return err
		}
		if !slices.Contains(keys(set.Kinds), r.Kind) {
			return no(400, "bad_kind", "There is no such kind of work.")
		}
		_, err = tx.Exec(ctx, `INSERT INTO hours.rates VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (agency_id, staff_id, kind, from_date) DO UPDATE SET cents=EXCLUDED.cents, by_whom=EXCLUDED.by_whom, at=EXCLUDED.at`, agency, staff, r.Kind, d.Format(isoDay), r.Cents, who, s.Now())
		var e *pgconn.PgError
		if errors.As(err, &e) && e.Code == "23503" {
			return no(404, "no_person", "There is no such person.")
		}
		return err
	})
}
