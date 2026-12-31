// Package server keeps an agency's own data and sends it, with the agency's finished
// charts, to the states it reports to. It works alone: a person is needed for the
// agency's data, for a sign-in, and when a state refuses something.
package server

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/state/nemsis"
	"loadedmile/state/official"
	"loadedmile/state/site"
	"loadedmile/state/soap"
)

//go:embed schema.sql
var schema string

// Server is the program.
type Server struct {
	DB       *pgxpool.Pool
	Seal     *Seal
	Official *official.Checker // nil when the official check is not on this computer
	Charts   *Charting         // nil when there is no charting part
	Dispatch *Dispatch         // nil when there is no dispatch part
	HTTP     *http.Client      // to the states
	HomeOnly bool              // send only to addresses on this computer
	Settle   time.Duration     // how long after the last change agency data is sent
	Now      func() time.Time
	Log      func(string, ...any)

	kick  chan struct{}
	files *site.Files
	tick  sync.Mutex
}

// New prepares the database.
func New(ctx context.Context, db *pgxpool.Pool, seal *Seal) (*Server, error) {
	c, err := db.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Release()
	err = pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7301157)`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schema)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("preparing the database: %w", err)
	}
	return &Server{DB: db, Seal: seal, HTTP: soap.NewHTTP(5 * time.Minute), Settle: 10 * time.Minute, Now: time.Now, Log: log.Printf, kick: make(chan struct{}, 1)}, nil
}

// Refusal is an answer a person can act on.
type Refusal struct {
	Status int
	Code   string
	Words  string
	More   map[string]any
}

func (r *Refusal) Error() string { return r.Words }

func no(status int, code, form string, a ...any) error {
	return &Refusal{Status: status, Code: code, Words: fmt.Sprintf(form, a...)}
}

func (s *Server) event(ctx context.Context, tx pgx.Tx, agency, who, what, detail string) error {
	_, err := tx.Exec(ctx, `INSERT INTO state.events (agency_id, at, who, what, detail) VALUES ($1,$2,$3,$4,$5)`, agency, s.Now(), who, what, detail)
	return err
}

// Agency is one agency's data as it stands.
type Agency struct {
	AgencyID  string           `json:"agency_id"`
	Name      string           `json:"name"`
	Version   int64            `json:"version"`
	Record    nemsis.Record    `json:"record"`
	ChangedAt *time.Time       `json:"changed_at"`
	ChangedBy string           `json:"changed_by"`
	Problems  []nemsis.Problem `json:"problems"`
}

// AddAgency makes sure an agency is known here. first is what other parts already know
// of its data, for a person to start from.
func (s *Server) AddAgency(ctx context.Context, id, name string, first nemsis.Record) error {
	if id == "" || len(id) > 60 {
		return no(400, "bad_agency", "An agency needs an ID of up to 60 characters.")
	}
	if first == nil {
		first = nemsis.Record{}
	}
	b, err := json.Marshal(first)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO state.agencies (agency_id, name, record, changed_at, changed_by) VALUES ($1,$2,$3,$4,'')
		ON CONFLICT (agency_id) DO UPDATE SET name=EXCLUDED.name, record=EXCLUDED.record WHERE state.agencies.version=0 AND EXCLUDED.record<>'{}' AND state.agencies.record='{}'`, id, name, b, s.Now())
	return err
}

// Meet learns the agencies that charting and dispatch know.
func (s *Server) Meet(ctx context.Context) error {
	var errs []error
	if s.Charts != nil {
		all, err := s.Charts.Agencies(ctx)
		errs = append(errs, err)
		for _, a := range all {
			errs = append(errs, s.AddAgency(ctx, a.AgencyID, a.Name, fromCharting(a)))
		}
	}
	if s.Dispatch != nil {
		all, err := s.Dispatch.Agencies(ctx)
		errs = append(errs, err)
		for _, a := range all {
			errs = append(errs, s.AddAgency(ctx, a.AgencyID, a.Name, nil))
		}
	}
	return errors.Join(errs...)
}

func fromCharting(a ChartAgency) nemsis.Record {
	own := map[string]any{}
	for k, v := range map[string]string{"dAgency.01": a.StateID, "dAgency.02": a.Number, "dAgency.03": a.Name} {
		if v != "" {
			own[k] = v
		}
	}
	rec := nemsis.Record{"dAgency": own}
	for code, short := range nemsis.D().States {
		if short == a.State {
			own["dAgency.04"] = code
			own["dAgency.AgencyServiceGroup"] = []any{map[string]any{"dAgency.05": code}}
			rec["dConfiguration"] = map[string]any{"dConfiguration.ConfigurationGroup": []any{map[string]any{"dConfiguration.01": code}}}
		}
	}
	return rec
}

func getAgency(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id, lock string) (*Agency, error) {
	a := &Agency{AgencyID: id, Problems: []nemsis.Problem{}}
	var rec []byte
	err := q.QueryRow(ctx, `SELECT name, version, record, changed_at, changed_by FROM state.agencies WHERE agency_id=$1 `+lock, id).Scan(&a.Name, &a.Version, &rec, &a.ChangedAt, &a.ChangedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "no_agency", "There is no agency %s here.", id)
	}
	if err != nil {
		return nil, err
	}
	if a.Version == 0 {
		a.ChangedAt = nil
	}
	if err := json.Unmarshal(rec, &a.Record); err != nil {
		return nil, err
	}
	return a, nil
}

// Agency gives an agency's data with what is wrong with it.
func (s *Server) Agency(ctx context.Context, id string) (*Agency, error) {
	a, err := getAgency(ctx, s.DB, id, "")
	if err != nil {
		return nil, err
	}
	a.Problems, err = s.Problems(ctx, a.Record)
	return a, err
}

// Problems checks a record in every way this program can by itself: the structure,
// the national rules, and a few of its own.
func (s *Server) Problems(ctx context.Context, rec nemsis.Record) ([]nemsis.Problem, error) {
	setup, err := s.setupFor(ctx, rec)
	if err != nil {
		return nil, err
	}
	_, p := s.build(rec, s.Now(), setup)
	return p, nil
}

// Save keeps a new version. base is the version the person was changing; if somebody
// else saved since, nothing is lost: it is refused with both to compare.
func (s *Server) Save(ctx context.Context, id, who, note string, base int64, rec nemsis.Record) (*Agency, error) {
	var out *Agency
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		a, err := getAgency(ctx, tx, id, "FOR UPDATE")
		if err != nil {
			return err
		}
		if a.Version != base {
			return &Refusal{409, "changed", fmt.Sprintf("%s saved a newer version while you were typing.", who2(a.ChangedBy)), map[string]any{"version": a.Version, "record": a.Record, "changed_by": a.ChangedBy, "changed_at": a.ChangedAt}}
		}
		nemsis.Keep(a.Record, rec)
		nemsis.Mark(rec)
		b, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if len(b) > 20<<20 {
			return no(413, "too_big", "This is too large to keep.")
		}
		was, err := json.Marshal(a.Record)
		if err != nil {
			return err
		}
		if string(was) == string(b) && a.Version > 0 {
			out = a // nothing changed
			return nil
		}
		now := s.Now()
		name := a.Name
		if d, ok := rec["dAgency"].(map[string]any); ok {
			if n, ok := d["dAgency.03"].(string); ok && n != "" {
				name = n
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE state.agencies SET version=version+1, record=$2, changed_at=$3, changed_by=$4, name=$5 WHERE agency_id=$1`, id, b, now, who, name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO state.versions (agency_id, version, record, at, by_whom, note) VALUES ($1,$2,$3,$4,$5,$6)`, id, a.Version+1, b, now, who, note); err != nil {
			return err
		}
		out = &Agency{AgencyID: id, Name: name, Version: a.Version + 1, Record: rec, ChangedAt: &now, ChangedBy: who}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out.Problems, err = s.Problems(ctx, out.Record)
	s.Kick()
	return out, err
}

func who2(name string) string {
	if name == "" {
		return "Somebody"
	}
	return name
}

// Kick wakes the sender.
func (s *Server) Kick() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Version is one saved version, without its data.
type Version struct {
	Version int64     `json:"version"`
	At      time.Time `json:"at"`
	By      string    `json:"by"`
	Note    string    `json:"note"`
	Changes []string  `json:"changes"`
}

// History lists versions, newest first, each with what changed since the one before.
func (s *Server) History(ctx context.Context, id string, most int) ([]Version, error) {
	rows, err := s.DB.Query(ctx, `SELECT version, at, by_whom, note, record FROM state.versions WHERE agency_id=$1 ORDER BY version DESC LIMIT $2`, id, most+1)
	if err != nil {
		return nil, err
	}
	type row struct {
		v   Version
		rec nemsis.Record
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		var b []byte
		if err := r.Scan(&x.v.Version, &x.v.At, &x.v.By, &x.v.Note, &b); err != nil {
			return x, err
		}
		return x, json.Unmarshal(b, &x.rec)
	})
	if err != nil {
		return nil, err
	}
	out := []Version{}
	for i, x := range all {
		if i == most {
			break
		}
		var before nemsis.Record
		if i+1 < len(all) {
			before = all[i+1].rec
		}
		x.v.Changes = nemsis.Changes(before, x.rec)
		out = append(out, x.v)
	}
	return out, nil
}

// OldRecord gives one saved version's data.
func (s *Server) OldRecord(ctx context.Context, id string, version int64) (nemsis.Record, error) {
	var b []byte
	err := s.DB.QueryRow(ctx, `SELECT record FROM state.versions WHERE agency_id=$1 AND version=$2`, id, version).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "no_version", "There is no version %d.", version)
	}
	if err != nil {
		return nil, err
	}
	var rec nemsis.Record
	return rec, json.Unmarshal(b, &rec)
}

// Sample sets up a made-up agency that sends to a made-up state, once.
func (s *Server) Sample(ctx context.Context, agency string, rec nemsis.Record, url, user, password string) error {
	a, err := getAgency(ctx, s.DB, agency, "")
	if err != nil {
		return err
	}
	if a.Version == 0 {
		if _, err := s.Save(ctx, agency, "sample", "made-up data", 0, rec); err != nil {
			return err
		}
	}
	id := "PLC-SAMPLE-" + agency
	_, err = s.DB.Exec(ctx, `INSERT INTO state.places (place_id, agency_id, state_code, name, url, username, password, organization, version, active, send_charts, send_agency, from_date, days, empty_months)
		VALUES ($1,$2,'48','Made-up state (sample)',$3,$4,$5,'000101','3.5.1',true,true,true,$6,90,true) ON CONFLICT (place_id) DO UPDATE SET url=EXCLUDED.url`,
		id, agency, url, user, s.Seal.Close(password, id), s.Now().AddDate(0, -2, 0).Format("2006-01-02"))
	return err
}
