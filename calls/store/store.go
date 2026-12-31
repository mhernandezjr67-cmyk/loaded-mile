// Package store keeps calls in PostgreSQL. A call that has ended never changes, and nothing is ever taken away.
package store

import (
	"cmp"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base32"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/calls/books"
	"loadedmile/calls/desk"
)

//go:embed schema.sql
var schema string

// Store is the database, with the books beside it.
type Store struct {
	DB    *pgxpool.Pool
	Books books.Books
	Now   func() time.Time
	Zone  *time.Location // of the billing office
	// Wishes asks the part privacy what the patient wanted. Without it, nobody is asked.
	Wishes func(ctx context.Context, agency string, q []desk.Question) ([]desk.Wish, error)

	mu    sync.Mutex
	quiet map[string]held
}

type held struct {
	list []books.Quiet
	at   time.Time
	day  string
}

// Open connects and makes the tables.
func Open(ctx context.Context, dsn, zone string, b books.Books) (*Store, error) {
	z, err := time.LoadLocation(cmp.Or(zone, "America/Chicago"))
	if err != nil {
		return nil, err
	}
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203378);\n"+schema+"\nCOMMIT;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("the tables were not made: %w", err)
	}
	return &Store{DB: db, Books: b, Now: time.Now, Zone: z, quiet: map[string]held{}}, nil
}

// Today is the day at the office.
func (s *Store) Today() string { return s.Now().In(s.Zone).Format(time.DateOnly) }

func no(status int, code, f string, a ...any) error {
	return desk.Refusal{Status: status, Code: code, Text: fmt.Sprintf(f, a...)}
}

func newID(prefix string) string {
	b := make([]byte, 5)
	rand.Read(b)
	return prefix + "-" + base32.StdEncoding.EncodeToString(b)
}

func name(by string) (string, error) {
	if by = strings.TrimSpace(by); by == "" || len(by) > 200 {
		return "", no(400, "by", "Write your name first.")
	}
	return by, nil
}

// Refresh takes what changed in the books into the list that callers are found by. Once a day it reads everything again.
func (s *Store) Refresh(ctx context.Context) error {
	var all []error
	for _, a := range s.Books.Agencies() {
		if err := s.refresh(ctx, a.AgencyID); err != nil {
			all = append(all, fmt.Errorf("%s: %w", a.AgencyID, err))
		}
	}
	return errors.Join(all...)
}

// refresh reads what changed. When the books have more trips than the list then, some came in with an old date, such as
// from another system, and everything is read again.
func (s *Store) refresh(ctx context.Context, agency string) error {
	whole, err := s.read(ctx, agency, false)
	if err != nil || s.Now().Sub(whole) < 10*time.Minute {
		return err
	}
	there, err := s.Books.Count(ctx, agency)
	if err != nil {
		return err
	}
	var here int
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM calls.found WHERE agency_id = $1", agency).Scan(&here); err != nil || here == there {
		return err
	}
	_, err = s.read(ctx, agency, true)
	return err
}

func (s *Store) read(ctx context.Context, agency string, all bool) (whole time.Time, err error) {
	var since time.Time
	err = s.DB.QueryRow(ctx, "SELECT since, whole_at FROM calls.marks WHERE agency_id = $1", agency).Scan(&since, &whole)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return whole, err
	}
	if all || s.Now().Sub(whole) > 24*time.Hour {
		since, whole = time.Time{}, s.Now()
	}
	next, err := s.Books.Changed(ctx, agency, since, func(list []books.Entry) error {
		rows := make([][]any, 0, len(list))
		for _, e := range list {
			nums := []string{plain(e.TripID), plain(e.ClaimID)}
			for _, n := range e.Numbers {
				nums = append(nums, plain(n))
			}
			rows = append(rows, []any{e.AgencyID, e.TripID, cmp.Or(e.Person, "trip:"+e.TripID), e.Last, e.First, e.Born, e.Day, words(e.Last + " " + e.First), some(e.Phones), nums})
		}
		return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "CREATE TEMP TABLE fresh (LIKE calls.found) ON COMMIT DROP"); err != nil {
				return err
			}
			if _, err := tx.CopyFrom(ctx, pgx.Identifier{"fresh"}, []string{"agency_id", "trip_id", "person", "last", "first", "born", "day", "words", "phones", "numbers"}, pgx.CopyFromRows(rows)); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO calls.found AS f SELECT * FROM fresh ON CONFLICT (agency_id, trip_id) DO UPDATE SET person = excluded.person, last = excluded.last, first = excluded.first, born = excluded.born, day = excluded.day, words = excluded.words, phones = excluded.phones, numbers = excluded.numbers
				WHERE (f.person, f.last, f.first, f.born, f.day, f.phones, f.numbers) IS DISTINCT FROM (excluded.person, excluded.last, excluded.first, excluded.born, excluded.day, excluded.phones, excluded.numbers)`)
			return err
		})
	})
	if err != nil {
		return whole, err
	}
	_, err = s.DB.Exec(ctx, "INSERT INTO calls.marks VALUES ($1, $2, $3) ON CONFLICT (agency_id) DO UPDATE SET since = excluded.since, whole_at = excluded.whole_at", agency, next, whole)
	return whole, err
}

func some(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func words(s string) []string { return some(desk.Words(s)) }
func plain(s string) string   { return strings.ToUpper(strings.Join(desk.Words(s), "")) }

// Mind keeps the list fresh until ctx ends.
func (s *Store) Mind(ctx context.Context, every time.Duration, trouble func(error)) {
	for {
		if err := s.Refresh(ctx); err != nil && ctx.Err() == nil {
			trouble(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// Query is what a caller said so far.
type Query struct {
	Name   string `json:"name"`
	Born   string `json:"born"`
	Phone  string `json:"phone"`
	Number string `json:"number"`
}

// Hit is somebody who may be meant. It says only what the caller has said already, and how many rides there are.
type Hit struct {
	AgencyID string      `json:"agency_id"`
	Person   string      `json:"person"`
	Name     string      `json:"name"`
	Rides    int         `json:"rides"`
	Facts    []desk.Fact `json:"facts"` // what they said, held against the books
	good     int
}

const most = 8

// Find looks for the patient. scope is the agencies this person may work for.
func (s *Store) Find(ctx context.Context, scope []string, q Query) (hits []Hit, more bool, err error) {
	where, args := []string{}, []any{scope}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	w := desk.Words(q.Name)
	born := desk.Date(q.Born, s.Today())
	if strings.TrimSpace(q.Born) != "" && born == "" {
		return nil, false, no(400, "born", "Write the birth date like 7/4/1962.")
	}
	phone := books.Digits(q.Phone)
	number := plain(q.Number)
	switch {
	case len(number) > 5:
		add("numbers @> ARRAY[$%d::text]", number)
	case len(phone) == 10:
		add("phones @> ARRAY[$%d::text]", phone)
	case born != "" && len(w) >= 2:
		add("born = $%d", born)
	case len(w) >= 2:
		add("words && $%d::text[]", w)
	case len(w) == 1 || born != "":
		return nil, false, no(400, "more", "Ask for the first name, the last name and the birth date.")
	default:
		return nil, false, no(400, "more", "Ask for the name and the birth date, or for the number on the letter.")
	}
	rows, err := s.DB.Query(ctx, `SELECT agency_id, person, (array_agg(last ORDER BY day DESC, trip_id DESC))[1], (array_agg(first ORDER BY day DESC, trip_id DESC))[1], (array_agg(born ORDER BY day DESC, trip_id DESC))[1]
		FROM calls.found WHERE agency_id = ANY($1) AND last <> '' AND `+strings.Join(where, " AND ")+` GROUP BY 1, 2 LIMIT 5000`, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var h Hit
		var last, first, b string
		if err := rows.Scan(&h.AgencyID, &h.Person, &last, &first, &b); err != nil {
			return nil, false, err
		}
		h.Name = first + " " + last
		if len(w) > 0 {
			f := desk.Fact{What: "name", Good: desk.SameName(q.Name, last, first)}
			if !f.Good && len(number) <= 5 && len(phone) != 10 && !(born != "" && desk.Kin(q.Name, last)) {
				continue // found by a day or by one word, and it is somebody else
			}
			h.Facts = append(h.Facts, f)
		}
		if born != "" {
			h.Facts = append(h.Facts, desk.Fact{What: "born", Good: born == b})
		}
		if len(number) > 5 {
			h.Facts = append(h.Facts, desk.Fact{What: "number", Good: true})
		}
		for _, f := range h.Facts {
			if f.Good {
				h.good++
			}
		}
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	slices.SortFunc(hits, func(a, b Hit) int {
		return cmp.Or(cmp.Compare(b.good, a.good), cmp.Compare(a.Name, b.Name), cmp.Compare(a.AgencyID, b.AgencyID), cmp.Compare(a.Person, b.Person))
	})
	if len(hits) > most {
		hits, more = hits[:most], true
	}
	for i := range hits {
		h := &hits[i]
		ids, err := s.trips(ctx, h.AgencyID, h.Person)
		if err != nil {
			return nil, false, err
		}
		h.Rides = len(ids)
		if len(phone) == 10 {
			var there bool
			if err := s.DB.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM calls.found WHERE agency_id = $1 AND person = $2 AND phones @> ARRAY[$3::text])", h.AgencyID, h.Person, phone).Scan(&there); err != nil {
				return nil, false, err
			}
			h.Facts = append(h.Facts, desk.Fact{What: "phone", Good: there})
		}
	}
	return hits, more, nil
}

func (s *Store) trips(ctx context.Context, agency, person string) ([]string, error) {
	rows, err := s.DB.Query(ctx, "SELECT trip_id FROM calls.found WHERE agency_id = $1 AND person = $2 ORDER BY day DESC, trip_id DESC LIMIT 200", agency, person)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Person reads somebody from the books.
func (s *Store) Person(ctx context.Context, agency, person string) (*books.Person, error) {
	ids, err := s.trips(ctx, agency, person)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, no(404, "not_found", "There is no such patient at this agency.")
	}
	p, err := s.Books.Person(ctx, agency, ids)
	if errors.Is(err, books.ErrGone) {
		return nil, no(404, "not_found", "The books have no such patient any more. Search again in a minute.")
	}
	return p, err
}

// Agency finds one by its ID.
func (s *Store) Agency(id string) *books.Agency {
	for _, a := range s.Books.Agencies() {
		if a.AgencyID == id {
			return &a
		}
	}
	return nil
}
