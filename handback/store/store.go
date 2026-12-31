// Package store keeps which packages were made, who took them, and what is agreed about an
// agency that leaves.
package store

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/handback/books"
	"loadedmile/handback/pack"
)

//go:embed schema.sql
var schema string

// Problem is an answer to a request that can not be done, and why.
type Problem struct {
	Status     int
	Code, Text string
}

func (p Problem) Error() string { return p.Text }

// Keep is how long a package lies here to be fetched.
const Keep = 72 * time.Hour

// Store is the database and the folder with the packages.
type Store struct {
	DB    *pgxpool.Pool
	Books *books.Books
	Dir   string
	Now   func() time.Time

	busy sync.Mutex // one package at a time
	jobs sync.WaitGroup
}

// Package is one package that was made.
type Package struct {
	ID      string       `json:"package_id"`
	State   string       `json:"state"` // making, ready, not_proved, failed, gone
	By      string       `json:"made_by"`
	AskedAt string       `json:"asked_at"`
	DoneAt  string       `json:"done_at,omitempty"`
	GoneAt  string       `json:"gone_at,omitempty"`
	Why     string       `json:"why,omitempty"`
	Result  *pack.Result `json:"result,omitempty"` // without the list of files
}

// Open connects, makes the tables, and clears up after a stop: a package that was being made
// is not finished by anybody.
func Open(ctx context.Context, dsn, dir string, b *books.Books) (*Store, error) {
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7204021);\n"+schema+"\nCOMMIT;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("making the tables: %w", err)
	}
	s := &Store{DB: db, Books: b, Dir: dir, Now: time.Now}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, "UPDATE handback.package SET state = 'failed', done_at = $1, why = 'The program stopped while this was being made. Make another one.' WHERE state = 'making'", s.Now()); err != nil {
		return nil, err
	}
	half, _ := filepath.Glob(filepath.Join(dir, "*.part"))
	for _, f := range half {
		os.Remove(f)
	}
	return s, s.Sweep(ctx)
}

// Close waits for the package that is being made.
func (s *Store) Close() { s.jobs.Wait(); s.DB.Close() }

func (s *Store) log(ctx context.Context, agency, what, by string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, "INSERT INTO handback.log (agency_id, what, detail, by, at) VALUES ($1, $2, $3, $4, $5)", agency, what, b, by, s.Now())
	return err
}

func (s *Store) path(id string) string { return filepath.Join(s.Dir, id+".zip") }

// Make begins a package. It goes on after the caller has left.
func (s *Store) Make(ctx context.Context, agency, by string) (*Package, error) {
	id := agency + "-" + strings.ToLower(rand.Text()[:10])
	_, err := s.DB.Exec(ctx, "INSERT INTO handback.package (package_id, agency_id, state, made_by, asked_at) VALUES ($1, $2, 'making', $3, $4)", id, agency, by, s.Now())
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return nil, Problem{409, "being_made", "A package for this agency is being made already."}
	}
	if err != nil {
		return nil, err
	}
	if err := s.log(ctx, agency, "asked for a package", by, map[string]string{"package_id": id}); err != nil {
		return nil, err
	}
	s.jobs.Add(1)
	go func() {
		defer s.jobs.Done()
		s.busy.Lock()
		defer s.busy.Unlock()
		ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Hour)
		defer stop()
		r, err := s.make(ctx, id, agency, by)
		state, why, now := "ready", "", s.Now()
		switch {
		case err != nil:
			slog.Error("a package failed", "agency", agency, "error", err)
			state, why = "failed", "Something went wrong. It was written in the log."
		case !r.OK():
			state, why = "not_proved", "The package does not agree with the books, so it is not given out."
			os.Remove(s.path(id))
		}
		var b []byte
		if r != nil {
			r.Manifest.Files = nil // the package has the list
			b, _ = json.Marshal(r)
		}
		if _, err := s.DB.Exec(ctx, "UPDATE handback.package SET state = $2, why = $3, done_at = $4, gone_at = $5, result = $6 WHERE package_id = $1", id, state, why, now, now.Add(Keep), b); err != nil {
			slog.Error("a package was made and could not be written down", "package", id, "error", err)
			os.Remove(s.path(id))
		}
	}()
	return s.One(ctx, agency, id)
}

func (s *Store) make(ctx context.Context, id, agency, by string) (*pack.Result, error) {
	part := s.path(id) + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer os.Remove(part)
	r, err := pack.Make(ctx, s.Books, agency, by, f)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return nil, err
	}
	return r, os.Rename(part, s.path(id))
}

const columns = "package_id, state, made_by, asked_at, done_at, gone_at, why, result"

func scan(r pgx.CollectableRow) (p Package, err error) {
	var asked, done, gone *time.Time
	var b []byte
	if err = r.Scan(&p.ID, &p.State, &p.By, &asked, &done, &gone, &p.Why, &b); err != nil {
		return p, err
	}
	at := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	p.AskedAt, p.DoneAt, p.GoneAt = at(asked), at(done), at(gone)
	if b != nil {
		err = json.Unmarshal(b, &p.Result)
	}
	return p, err
}

// One gives one package.
func (s *Store) One(ctx context.Context, agency, id string) (*Package, error) {
	rows, err := s.DB.Query(ctx, "SELECT "+columns+" FROM handback.package WHERE agency_id = $1 AND package_id = $2", agency, id)
	if err != nil {
		return nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Problem{404, "no_package", "There is no such package."}
	}
	return &p, err
}

// List gives the newest packages.
func (s *Store) List(ctx context.Context, agency string) ([]Package, error) {
	rows, err := s.DB.Query(ctx, "SELECT "+columns+" FROM handback.package WHERE agency_id = $1 ORDER BY asked_at DESC, package_id LIMIT 50", agency)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, scan)
	return append([]Package{}, l...), err
}

// Fetch opens the file of a package and writes down who took it.
func (s *Store) Fetch(ctx context.Context, agency, id, by string) (*os.File, *Package, error) {
	p, err := s.One(ctx, agency, id)
	if err != nil {
		return nil, nil, err
	}
	if p.State != "ready" {
		return nil, nil, Problem{409, "not_ready", map[string]string{"making": "It is still being made.", "gone": "The file was deleted. Make a new one."}[p.State] + p.Why}
	}
	f, err := os.Open(s.path(id))
	if err != nil {
		return nil, nil, Problem{410, "gone", "The file is not here any more. Make a new one."}
	}
	if err := s.log(ctx, agency, "took a package", by, map[string]string{"package_id": id, "sha256": p.Result.SHA256}); err != nil {
		f.Close()
		return nil, nil, err // nobody takes it without a trace
	}
	return f, p, nil
}

// Drop deletes the file of a package before its time.
func (s *Store) Drop(ctx context.Context, agency, id, by string) error {
	t, err := s.DB.Exec(ctx, "UPDATE handback.package SET state = 'gone', gone_at = $3 WHERE agency_id = $1 AND package_id = $2 AND state = 'ready'", agency, id, s.Now())
	if err != nil {
		return err
	}
	if t.RowsAffected() == 0 {
		return Problem{404, "no_package", "There is no such file."}
	}
	if err := os.Remove(s.path(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.log(ctx, agency, "deleted a package", by, map[string]string{"package_id": id})
}

// Sweep deletes files that lie here too long, and any that nobody knows.
func (s *Store) Sweep(ctx context.Context) error {
	if _, err := s.DB.Exec(ctx, "UPDATE handback.package SET state = 'gone' WHERE state = 'ready' AND gone_at <= $1", s.Now()); err != nil {
		return err
	}
	rows, err := s.DB.Query(ctx, "SELECT package_id FROM handback.package WHERE state IN ('ready', 'making')")
	if err != nil {
		return err
	}
	l, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, id := range l {
		keep[s.path(id)] = true
	}
	have, err := filepath.Glob(filepath.Join(s.Dir, "*.zip"))
	for _, f := range have {
		if !keep[f] {
			err = errors.Join(err, os.Remove(f))
		}
	}
	return err
}

// Leaving gives what is agreed, or nil.
func (s *Store) Leaving(ctx context.Context, agency string) (l *Leaving, version int, err error) {
	var b []byte
	err = s.DB.QueryRow(ctx, "SELECT body, version FROM handback.leaving WHERE agency_id = $1", agency).Scan(&b, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &l)
	}
	return l, version, err
}

// Save writes it down. version is the one that was changed, so that two people do not write
// over each other.
func (s *Store) Save(ctx context.Context, agency string, l *Leaving, version int, by string) error {
	if err := l.Check(); err != nil {
		return err
	}
	if l.GivenOn != "" {
		ready, err := s.Ready(ctx, agency)
		if err != nil {
			return err
		}
		if end := max(l.LastRide, l.FinishUntil); ready <= end {
			return refuse("No package was made after %s, so nothing holds everything yet. Make one first.", end)
		}
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	sql := "UPDATE handback.leaving SET body = $2, version = version + 1 WHERE agency_id = $1 AND version = $3"
	if version == 0 {
		sql = "INSERT INTO handback.leaving SELECT $1::text, $2::jsonb, 1 + $3::int ON CONFLICT DO NOTHING"
	}
	t, err := s.DB.Exec(ctx, sql, agency, b, version)
	if err != nil {
		return err
	}
	if t.RowsAffected() == 0 {
		return Problem{409, "changed", "Somebody else changed this meanwhile. Look at it again."}
	}
	return s.log(ctx, agency, "changed what is agreed about leaving", by, l)
}

// Ready is the day of the newest package that was proved, in the agency's own time.
func (s *Store) Ready(ctx context.Context, agency string) (day string, err error) {
	err = s.DB.QueryRow(ctx, "SELECT left(result#>>'{manifest,as_of}', 10) FROM handback.package WHERE agency_id = $1 AND state IN ('ready', 'gone') AND result IS NOT NULL ORDER BY done_at DESC LIMIT 1", agency).Scan(&day)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return day, err
}

// Entry is one line of the log.
type Entry struct {
	What   string          `json:"what"`
	By     string          `json:"by"`
	At     string          `json:"at"`
	Detail json.RawMessage `json:"detail"`
}

// Log gives the newest lines.
func (s *Store) Log(ctx context.Context, agency string) ([]Entry, error) {
	rows, err := s.DB.Query(ctx, "SELECT what, by, at, detail FROM handback.log WHERE agency_id = $1 ORDER BY log_id DESC LIMIT 100", agency)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (e Entry, err error) {
		var at time.Time
		err = r.Scan(&e.What, &e.By, &at, &e.Detail)
		e.At = at.UTC().Format(time.RFC3339)
		return e, err
	})
	return append([]Entry{}, l...), err
}

// Today is the day it is where the agency is.
func (s *Store) Today(agency string) string {
	z := time.UTC
	if a, ok := s.Books.Agency(agency); ok {
		if x, err := time.LoadLocation(a.Timezone); err == nil {
			z = x
		}
	}
	return s.Now().In(z).Format(time.DateOnly)
}
