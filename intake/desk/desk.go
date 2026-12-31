// Package desk keeps what arrives: files, every version of every report, the
// trips made from them, the questions people answered, the runs dispatch says
// happened, and the list billing reads.
package desk

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/intake/care"
	"loadedmile/intake/nemsis"
)

//go:embed schema.sql
var schema string

// Desk is the store and everything that changes it.
type Desk struct {
	DB  *pgxpool.Pool
	Now func() time.Time
}

// Problem is an answer to a request that can not be done, and why.
type Problem struct {
	Status     int
	Code, Text string
}

func (p Problem) Error() string { return p.Text }

func bad(code, format string, a ...any) error {
	return Problem{400, code, fmt.Sprintf(format, a...)}
}

var errNoAgency = Problem{404, "no_agency", "There is no such agency here."}

// Open connects to PostgreSQL and makes the tables.
func Open(ctx context.Context, dsn string) (*Desk, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = max(cfg.MaxConns, 8)
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203161);\n"+schema+"\nCOMMIT;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("making the tables: %w", err)
	}
	return &Desk{DB: db, Now: time.Now}, nil
}

func (d *Desk) Close() { d.DB.Close() }

// change runs one change for one agency at a time, so that two files for the same
// agency never see half of each other. Everything in it happens, or nothing does.
func (d *Desk) change(ctx context.Context, agency string, do func(*job) error) error {
	tx, err := d.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // after a commit this does nothing
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('intake ' || $1, 0))", agency); err != nil {
		return err
	}
	j := &job{ctx: ctx, tx: tx, now: d.Now().UTC().Truncate(time.Microsecond), agency: agency}
	if err := do(j); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// job is one change under way.
type job struct {
	ctx    context.Context
	tx     pgx.Tx
	now    time.Time
	agency string
	set    *Settings
}

// Settings is what an agency chose, with the lists reports are read with.
type Settings struct {
	care.Agency
	LateHours int `json:"late_after_hours"` // a missing report is late after this long
	HoldHours int `json:"wait_hours"`       // a finished trip waits this long for a corrected report
}

func (j *job) settings() (*Settings, error) {
	if j.set != nil {
		return j.set, nil
	}
	s, err := loadSettings(j.ctx, j.tx, j.agency)
	j.set = s
	return s, err
}

type reader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func loadSettings(ctx context.Context, q reader, agency string) (*Settings, error) {
	s := &Settings{}
	err := q.QueryRow(ctx, "SELECT doc FROM intake.agency WHERE agency_id = $1", agency).Scan(s)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoAgency
	}
	if err != nil {
		return nil, err
	}
	if s.Staff, err = list[care.Person](ctx, q, "SELECT doc FROM intake.staff WHERE agency_id = $1 ORDER BY person_id", agency); err != nil {
		return nil, err
	}
	s.Places, err = list[care.Place](ctx, q, "SELECT doc FROM intake.place WHERE agency_id = $1 ORDER BY place_id", agency)
	return s, err
}

func list[T any](ctx context.Context, q reader, sql string, args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[T])
	if out == nil {
		out = []T{}
	}
	return out, err
}

func (j *job) log(trip, who, what string, detail any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	_, err := j.tx.Exec(j.ctx, "INSERT INTO intake.log (agency_id, trip_id, at, who, what, detail) VALUES ($1,$2,$3,$4,$5,$6)", j.agency, trip, j.now, who, what, detail)
	return err
}

// ---- agencies ----

var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// SaveAgency adds or changes an agency's settings. Its lists are kept apart.
func (d *Desk) SaveAgency(ctx context.Context, s Settings, who string) error {
	if !idRE.MatchString(s.AgencyID) {
		return bad("bad_agency_id", "agency_id must be letters, digits, - and _, at most 64.")
	}
	if _, err := time.LoadLocation(s.TimeZone); err != nil || s.TimeZone == "" {
		return bad("bad_time_zone", "time_zone must be a name such as America/Chicago.")
	}
	if care.StateNumber(s.State) == "" {
		return bad("bad_state", "state must be two letters, such as TX.")
	}
	for m := range s.Custom {
		if care.Meanings[m] == "" {
			return bad("bad_custom", "custom has %q. It can hold: %s.", m, strings.Join(keys(care.Meanings), ", "))
		}
	}
	if s.LateHours == 0 {
		s.LateHours = 24
	}
	if s.LateHours < 1 || s.LateHours > 24*60 || s.HoldHours < 0 || s.HoldHours > 24*30 {
		return bad("bad_hours", "late_after_hours must be 1 to 1440, and wait_hours 0 to 720.")
	}
	s.Staff, s.Places = nil, nil
	return d.change(ctx, s.AgencyID, func(j *job) error {
		for _, n := range s.StateNumbers {
			var other string
			err := j.tx.QueryRow(ctx, "SELECT agency_id FROM intake.agency WHERE agency_id <> $1 AND doc->>'state' = $2 AND doc->'state_numbers' ? $3", s.AgencyID, s.State, n).Scan(&other)
			if err == nil {
				return Problem{409, "number_taken", "Another agency already has the state number " + n + "."}
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if _, err := j.tx.Exec(ctx, "INSERT INTO intake.agency VALUES ($1,$2) ON CONFLICT (agency_id) DO UPDATE SET doc = excluded.doc", s.AgencyID, s); err != nil {
			return err
		}
		if err := j.log("", who, "settings", s); err != nil {
			return err
		}
		_, err := j.rejudge("", "status IN ('waiting','ready')")
		return err
	})
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Settings reads an agency's settings and lists.
func (d *Desk) Settings(ctx context.Context, agency string) (*Settings, error) {
	return loadSettings(ctx, d.DB, agency)
}

// Agencies lists every agency, by number.
func (d *Desk) Agencies(ctx context.Context) ([]Settings, error) {
	return list[Settings](ctx, d.DB, "SELECT doc FROM intake.agency ORDER BY agency_id")
}

// SavePeople and SavePlaces add to the lists. A person is known by any of the
// numbers, and a place by name and ZIP.
func (d *Desk) SavePeople(ctx context.Context, agency string, people []care.Person, who string) error {
	return d.change(ctx, agency, func(j *job) error {
		if err := j.savePeople(people, who); err != nil {
			return err
		}
		_, err := j.rejudge("", "status = 'waiting'")
		return err
	})
}

func (j *job) savePeople(people []care.Person, source string) error {
	s, err := j.settings()
	if err != nil {
		return err
	}
	for _, p := range people {
		p.Name = strings.Join(strings.Fields(p.Name), " ")
		p.Numbers = slices.DeleteFunc(slices.Clone(p.Numbers), func(n string) bool { return strings.TrimSpace(n) == "" })
		if p.Name == "" || len(p.Numbers) == 0 {
			return bad("bad_person", "Every person needs a name and a number.")
		}
		id, at := "", -1
		for i, have := range s.Staff { // one person, whichever number comes this time
			for _, n := range have.Numbers {
				if slices.Contains(p.Numbers, n) {
					id, at = have.Numbers[0], i
					for _, m := range have.Numbers {
						if !slices.Contains(p.Numbers, m) {
							p.Numbers = append(p.Numbers, m)
						}
					}
					if p.Level == "" {
						p.Level = have.Level
					}
					break
				}
			}
			if id != "" {
				break
			}
		}
		if id == "" {
			id = p.Numbers[0]
		}
		if i := slices.Index(p.Numbers, id); i > 0 { // the first number names the row, so it stays first
			p.Numbers[0], p.Numbers[i] = p.Numbers[i], p.Numbers[0]
		}
		if _, err := j.tx.Exec(j.ctx, "INSERT INTO intake.staff VALUES ($1,$2,$3,$4) ON CONFLICT (agency_id, person_id) DO UPDATE SET doc = excluded.doc, source = excluded.source", j.agency, id, p, source); err != nil {
			return err
		}
		if at < 0 {
			s.Staff = append(s.Staff, p)
		} else {
			s.Staff[at] = p
		}
	}
	return j.log("", source, "staff", map[string]any{"people": len(people)})
}

// Kinds are the sorts of places claims knows, and what they mean.
var Kinds = map[string]string{
	"hospital": "Hospital", "skilled_nursing": "Skilled nursing facility", "custodial_facility": "Home that looks after people, such as assisted living",
	"dialysis_center": "Dialysis center on its own", "hospital_dialysis": "Dialysis center that belongs to a hospital", "physician_office": "Doctor's office or clinic",
	"diagnostic_site": "Imaging or testing center", "residence": "Somebody's home", "scene": "Any other place", "transfer_point": "Where another ambulance or aircraft takes over",
}

func (d *Desk) SavePlaces(ctx context.Context, agency string, places []care.Place, who string) error {
	return d.change(ctx, agency, func(j *job) error {
		if err := j.savePlaces(places, who, true); err != nil {
			return err
		}
		_, err := j.rejudge("", "status = 'waiting'")
		return err
	})
}

// savePlaces adds places. What a person said about a place stays when a file from
// the agency's software says less.
func (j *job) savePlaces(places []care.Place, source string, person bool) error {
	for _, p := range places {
		p.Name = strings.Join(strings.Fields(p.Name), " ")
		if p.Name == "" || p.Kind != "" && p.Kind != care.NursingHome && Kinds[p.Kind] == "" {
			return bad("bad_place", "A place needs a name, and a kind out of: %s.", strings.Join(keys(Kinds), ", "))
		}
		id := care.PlaceKey(p.Name, p.Address.Zip)
		var old care.Place
		var by string
		err := j.tx.QueryRow(j.ctx, "SELECT doc, source FROM intake.place WHERE agency_id = $1 AND place_id = $2", j.agency, id).Scan(&old, &by)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			for _, c := range old.Codes {
				if !slices.Contains(p.Codes, c) {
					p.Codes = append(p.Codes, c)
				}
			}
			if !person && (p.Kind == "" || !strings.HasPrefix(by, "file ")) {
				p.Kind = old.Kind
				if !strings.HasPrefix(by, "file ") {
					source = by
				}
			}
			if p.Address.Street == "" {
				p.Address = old.Address
			}
		}
		if _, err := j.tx.Exec(j.ctx, "INSERT INTO intake.place VALUES ($1,$2,$3,$4) ON CONFLICT (agency_id, place_id) DO UPDATE SET doc = excluded.doc, source = excluded.source", j.agency, id, p, source); err != nil {
			return err
		}
	}
	j.set = nil
	return j.log("", source, "places", map[string]any{"places": len(places)})
}

// ---- small helpers ----

func pack(b []byte) []byte {
	var w bytes.Buffer
	z := gzip.NewWriter(&w)
	z.Write(b) //nolint:errcheck // a buffer does not fail
	z.Close()  //nolint:errcheck
	return w.Bytes()
}

func unpack(b []byte) ([]byte, error) {
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(z)
}

func newID(prefix string) string {
	b := make([]byte, 10)
	rand.Read(b) //nolint:errcheck // it never fails
	return prefix + hex.EncodeToString(b)
}

func short(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:6])
}

func toJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func readNode(body []byte) (*nemsis.Node, error) {
	b, err := unpack(body)
	if err != nil {
		return nil, err
	}
	n := &nemsis.Node{}
	return n, json.Unmarshal(b, n)
}
