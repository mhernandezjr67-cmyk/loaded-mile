// Package store keeps everything in PostgreSQL. Nothing is ever changed or taken away.
package store

import (
	"cmp"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/safeguards/work"
)

//go:embed schema.sql
var schema string

// Store is the database.
type Store struct {
	DB   *pgxpool.Pool
	Now  func() time.Time
	Zone *time.Location
}

// Open connects and makes the tables.
func Open(ctx context.Context, dsn, zone string) (*Store, error) {
	z, err := time.LoadLocation(cmp.Or(zone, "America/Chicago"))
	if err != nil {
		return nil, err
	}
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203377);\n"+schema+"\nCOMMIT;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("the tables were not made: %w", err)
	}
	return &Store{DB: db, Now: time.Now, Zone: z}, nil
}

// Today where the company is.
func (s *Store) Today() string { return s.Now().In(s.Zone).Format(time.DateOnly) }

// kinds are the lists, and what each holds.
var kinds = map[string]func() work.Entry{
	"company": func() work.Entry { return &work.Settings{} }, "contract": func() work.Entry { return &work.Contract{} }, "taught": func() work.Entry { return &work.Taught{} },
	"risk": func() work.Entry { return &work.Risk{} }, "device": func() work.Entry { return &work.Device{} }, "policy": func() work.Entry { return &work.Policy{} },
	"incident": func() work.Entry { return &work.Incident{} }, "round": func() work.Entry { return &work.Round{} }, "decision": func() work.Entry { return &work.Decision{} },
}

var letter = map[string]string{"contract": "C", "taught": "T", "risk": "R", "device": "D", "policy": "P", "incident": "I", "round": "W"}

func no(status int, code, f string, a ...any) error {
	return work.Refusal{Status: status, Code: code, Text: fmt.Sprintf(f, a...)}
}

var goodID = regexp.MustCompile(`^[A-Z]-[A-Z2-7]{8}$`)

// Saved is an entry as it lies here.
type Saved struct {
	Kind    string          `json:"kind"`
	ID      string          `json:"id"`
	Version int             `json:"version"`
	At      time.Time       `json:"at"`
	By      string          `json:"by"`
	Doc     json.RawMessage `json:"doc"`
}

// Save writes an entry down. version is the one the person saw, and 0 for something new. Two people who change the
// same thing at once do not wipe out each other's words: the second is told.
func (s *Store) Save(ctx context.Context, by, kind string, version int, text []byte) (*Saved, error) {
	made := kinds[kind]
	if made == nil {
		return nil, no(404, "not_found", "There is no list %q.", kind)
	}
	if by = strings.TrimSpace(by); by == "" || len(by) > 200 {
		return nil, no(400, "by", "Write your name first.")
	}
	x := made()
	d := json.NewDecoder(strings.NewReader(string(text)))
	d.DisallowUnknownFields()
	if err := d.Decode(x); err != nil {
		return nil, no(400, "bad_json", "This could not be read: %s.", err)
	}
	if err := x.Check(s.Today()); err != nil {
		return nil, err
	}
	id := x.Key()
	if version == 0 && letter[kind] != "" {
		if id != "" {
			return nil, no(400, "id", "Something new gets its number here.")
		}
		b := make([]byte, 5)
		rand.Read(b)
		id = letter[kind] + "-" + base32.StdEncoding.EncodeToString(b)
		reflect.ValueOf(x).Elem().FieldByName("ID").SetString(id)
	} else if letter[kind] != "" && !goodID.MatchString(id) {
		return nil, no(400, "id", "Say which one, by its number.")
	}
	doc, err := json.Marshal(x)
	if err != nil {
		return nil, err
	}
	out := &Saved{Kind: kind, ID: id, Version: version + 1, At: s.Now(), By: by, Doc: doc}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var last int
		if err := tx.QueryRow(ctx, "SELECT coalesce(max(version), 0) FROM safeguards.entries WHERE kind = $1 AND id = $2", kind, id).Scan(&last); err != nil {
			return err
		}
		if last == 0 && version > 0 {
			return no(404, "not_found", "There is no %s here.", id)
		}
		if last != version {
			return no(409, "changed", "Somebody else has changed this meanwhile. Load the page again and look.")
		}
		if kind == "round" && version > 0 {
			return no(409, "round", "A round that was done stays as it was written. Write down another one.")
		}
		_, err := tx.Exec(ctx, "INSERT INTO safeguards.entries (at, by, kind, id, version, doc) VALUES ($1,$2,$3,$4,$5,$6)", out.At, by, kind, id, out.Version, doc)
		var twice *pgconn.PgError
		if errors.As(err, &twice) && twice.Code == "23505" {
			return no(409, "changed", "Somebody else has changed this meanwhile. Load the page again and look.")
		}
		return err
	})
	return out, err
}

// All gives the entries that count, by kind.
func (s *Store) All(ctx context.Context) ([]Saved, error) {
	rows, _ := s.DB.Query(ctx, "SELECT DISTINCT ON (kind, id) kind, id, version, at, by, doc FROM safeguards.entries ORDER BY kind, id, version DESC")
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Saved])
}

// History gives every version of one entry, the newest first.
func (s *Store) History(ctx context.Context, kind, id string) ([]Saved, error) {
	rows, _ := s.DB.Query(ctx, "SELECT kind, id, version, at, by, doc FROM safeguards.entries WHERE kind = $1 AND id = $2 ORDER BY version DESC", kind, id)
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Saved])
	if err == nil && len(list) == 0 {
		err = no(404, "not_found", "There is no %s here.", id)
	}
	return list, err
}

// Proof keeps what a part showed, or why it could not be read.
func (s *Store) Proof(ctx context.Context, source string, doc any, trouble string) error {
	var b []byte
	if trouble == "" {
		var err error
		if b, err = json.Marshal(doc); err != nil {
			return err
		}
	}
	_, err := s.DB.Exec(ctx, "INSERT INTO safeguards.proofs (at, source, trouble, doc) VALUES ($1,$2,$3,$4)", s.Now(), source, trouble, b)
	return err
}

// Heard gives when a part was last asked with an answer.
func (s *Store) Heard(ctx context.Context, source string) (at time.Time, err error) {
	err = s.DB.QueryRow(ctx, "SELECT coalesce(max(at), '-infinity') FROM safeguards.proofs WHERE source = $1 AND trouble = ''", source).Scan(&at)
	if err != nil { // -infinity is no time in Go
		return time.Time{}, nil //nolint:nilerr // never heard
	}
	return at, nil
}

// Input collects everything for package work.
func (s *Store) Input(ctx context.Context) (in work.Input, saved []Saved, err error) {
	if saved, err = s.All(ctx); err != nil {
		return in, nil, err
	}
	in.Today, in.Zone, in.Settings, in.Trouble = s.Today(), s.Zone.String(), work.Usual(s.Today()), map[string]string{}
	for _, e := range saved {
		var to any
		switch e.Kind {
		case "company":
			in.Settings = work.Settings{}
			to = &in.Settings
		case "contract":
			in.Contracts = append(in.Contracts, work.Contract{})
			to = &in.Contracts[len(in.Contracts)-1]
		case "taught":
			in.Taught = append(in.Taught, work.Taught{})
			to = &in.Taught[len(in.Taught)-1]
		case "risk":
			in.Risks = append(in.Risks, work.Risk{})
			to = &in.Risks[len(in.Risks)-1]
		case "device":
			in.Devices = append(in.Devices, work.Device{})
			to = &in.Devices[len(in.Devices)-1]
		case "policy":
			in.Policies = append(in.Policies, work.Policy{})
			to = &in.Policies[len(in.Policies)-1]
		case "incident":
			in.Incidents = append(in.Incidents, work.Incident{})
			to = &in.Incidents[len(in.Incidents)-1]
		case "round":
			in.Rounds = append(in.Rounds, work.Round{})
			to = &in.Rounds[len(in.Rounds)-1]
		case "decision":
			in.Decisions = append(in.Decisions, work.Decision{})
			to = &in.Decisions[len(in.Decisions)-1]
		default:
			return in, nil, fmt.Errorf("an entry of the kind %q", e.Kind)
		}
		if err := json.Unmarshal(e.Doc, to); err != nil {
			return in, nil, fmt.Errorf("%s %s: %w", e.Kind, e.ID, err)
		}
	}
	var began *time.Time
	if err := s.DB.QueryRow(ctx, "SELECT min(at) FROM safeguards.entries").Scan(&began); err != nil {
		return in, nil, err
	}
	if began != nil {
		in.First = began.In(s.Zone).Format(time.DateOnly)
	}
	// The last good proof counts until it is two days old. Until then a part that is down for a moment is no trouble.
	rows, _ := s.DB.Query(ctx, "SELECT DISTINCT ON (source) source, trouble, doc FROM safeguards.proofs ORDER BY source, trouble <> '', seq DESC")
	type line struct {
		Source, Trouble string
		Doc             []byte
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[line])
	if err != nil {
		return in, nil, err
	}
	for _, p := range list {
		if p.Trouble != "" {
			in.Trouble[p.Source] = p.Trouble
			continue
		}
		to := map[string]any{"access": &in.Access, "ops": &in.Ops, "privacy": &in.Breaches}[p.Source]
		if to == nil {
			continue
		}
		if err := json.Unmarshal(p.Doc, to); err != nil {
			return in, nil, fmt.Errorf("the proof of %s: %w", p.Source, err)
		}
	}
	return in, saved, nil
}

// Close writes down where everything stands today, once.
func (s *Store) Close(ctx context.Context, v *work.View) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, "INSERT INTO safeguards.days (day, at, doc) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING", v.Today, s.Now(), b)
	return err
}

// Day is one day as it was kept.
type Day struct {
	Day    string          `json:"day"`
	Counts json.RawMessage `json:"counts"`
}

// Days gives the days that were kept, the newest first.
func (s *Store) Days(ctx context.Context, from, to string) ([]Day, error) {
	rows, _ := s.DB.Query(ctx, "SELECT day, doc->'counts' FROM safeguards.days WHERE day BETWEEN $1 AND $2 ORDER BY day DESC LIMIT 2300", from, to)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Day])
}

// On gives one day whole.
func (s *Store) On(ctx context.Context, day string) (json.RawMessage, error) {
	var b []byte
	err := s.DB.QueryRow(ctx, "SELECT doc FROM safeguards.days WHERE day = $1", day).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "not_found", "Nothing was kept on %s.", day)
	}
	return b, err
}
