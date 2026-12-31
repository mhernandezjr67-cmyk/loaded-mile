// Package server is the hiring program: it keeps people from their application to their last
// day, and says what has to be looked up, signed and reported by when.
package server

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/hiring/law"
	"loadedmile/state/site"
)

//go:embed schema.sql
var schema string

// Server is the program.
type Server struct {
	DB       *pgxpool.Pool
	Dispatch *Part // nil when there is no dispatch part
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
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7301165)`); err != nil {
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

type db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// at gives the program with the clock of one agency: its days begin when they do
// there. An agency without a time zone of its own has the program's.
func (s *Server) at(ctx context.Context, agency string) (*Server, error) {
	var name string
	if err := s.DB.QueryRow(ctx, `SELECT timezone FROM hiring.agencies WHERE agency_id=$1`, agency).Scan(&name); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	zone, err := time.LoadLocation(name)
	if name == "" || err != nil {
		return s, nil
	}
	return &Server{DB: s.DB, Dispatch: s.Dispatch, Gated: s.Gated, Now: s.Now, Zone: zone, Log: s.Log, files: s.files}, nil
}

// Settings are one agency's.
type Settings struct {
	law.Goals
}

func (s *Server) settings(ctx context.Context, q db, agency string) (set Settings, version int, err error) {
	err = q.QueryRow(ctx, `SELECT settings, version FROM hiring.agencies WHERE agency_id=$1`, agency).Scan(&set, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		err = no(404, "no_agency", "There is no agency %s here.", clip(agency, 60))
	}
	return set, version, err
}

// SaveSettings keeps new settings.
func (s *Server) SaveSettings(ctx context.Context, agency, who string, base int, set Settings) error {
	if set.Own == nil {
		set.Own = []law.Own{}
	}
	if min(set.Answer, set.Alone, set.Talk) < 1 || max(set.Answer, set.Alone, set.Talk) > 365 || len(set.Own) > 60 {
		return no(400, "bad_settings", "Give whole numbers of days, from 1 to 365.")
	}
	for i := range set.Own {
		o := &set.Own[i]
		if o.Title = clip(o.Title, 200); o.Title == "" || !in(law.Parts, o.Part) || o.Days < 0 || o.Days > 365 {
			return no(400, "bad_step", "Each step of your own needs words, a place on the way and a number of days from 0 to 365.")
		}
		if o.OwnID == "" {
			o.OwnID = newID("OWN")
			if o.Since == "" { // who is here already is not late with it
				o.Since = s.today().Format(isoDay)
			}
		}
		if o.Since != "" {
			if _, err := s.day(o.Since); err != nil {
				return err
			}
		}
		if len(o.OwnID) > 40 || strings.ContainsAny(o.OwnID, "|/ :") {
			return no(400, "bad_step", "A step's ID is not right.")
		}
	}
	return s.do(ctx, agency, who, "settings", "", "", func(tx pgx.Tx) error {
		got, err := tx.Exec(ctx, `UPDATE hiring.agencies SET settings=$2, version=version+1 WHERE agency_id=$1 AND version=$3`, agency, set, base)
		if err == nil && got.RowsAffected() == 0 {
			return no(409, "changed", "Somebody else saved the setup while you were working on it. Load it again.")
		}
		return err
	})
}

// First is the setup of a new agency.
var First = Settings{Goals: law.Goals{Answer: 7, Alone: 60, Talk: 30, Background: true, Driving: true, Twenty: true, Own: []law.Own{}}}

// AddAgency makes sure an agency is known here.
func (s *Server) AddAgency(ctx context.Context, id, name, timezone string) error {
	if id == "" || len(id) > 60 {
		return no(400, "bad_agency", "An agency needs an ID of up to 60 characters.")
	}
	if _, err := time.LoadLocation(timezone); err != nil || timezone == "Local" {
		return no(400, "bad_zone", "A time zone has to look like America/Chicago.")
	}
	_, err := s.DB.Exec(ctx, `INSERT INTO hiring.agencies (agency_id, name, timezone, settings) VALUES ($1,$2,$3,$4) ON CONFLICT (agency_id) DO UPDATE SET name=coalesce(nullif(EXCLUDED.name,''),hiring.agencies.name), timezone=coalesce(nullif(EXCLUDED.timezone,''),hiring.agencies.timezone)
		WHERE EXCLUDED.name NOT IN ('', hiring.agencies.name) OR EXCLUDED.timezone NOT IN ('', hiring.agencies.timezone)`, id, name, timezone, First)
	return err
}

// do runs one change under the agency's lock and writes down who did it.
func (s *Server) do(ctx context.Context, agency, who, what, staff, detail string, f func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var ok bool
		err := tx.QueryRow(ctx, `SELECT true FROM hiring.agencies WHERE agency_id=$1 FOR UPDATE`, agency).Scan(&ok)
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
		_, err = tx.Exec(ctx, `INSERT INTO hiring.events (agency_id, at, who, what, staff_id, detail) VALUES ($1,$2,$3,$4,$5,$6)`, agency, s.Now(), who, what, staff, clip(detail, 1000))
		return err
	})
}

func (s *Server) event(ctx context.Context, tx pgx.Tx, agency, who, what, staff, detail string) error {
	_, err := tx.Exec(ctx, `INSERT INTO hiring.events (agency_id, at, who, what, staff_id, detail) VALUES ($1,$2,$3,$4,$5,$6)`, agency, s.Now(), who, what, staff, clip(detail, 1000))
	return err
}
