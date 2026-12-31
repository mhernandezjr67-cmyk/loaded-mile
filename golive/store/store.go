// Package store keeps everything in PostgreSQL. Nothing is ever changed or taken away.
package store

import (
	"cmp"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/golive/gather"
	"loadedmile/golive/work"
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
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203391);\n"+schema+"\nCOMMIT;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("the tables were not made: %w", err)
	}
	return &Store{DB: db, Now: time.Now, Zone: z}, nil
}

// Today where the company is.
func (s *Store) Today() string { return s.Now().In(s.Zone).Format(time.DateOnly) }

const lock = "SELECT pg_advisory_xact_lock(7203392)" // one writer at a time: there is little to write

func no(status int, code, f string, a ...any) error {
	return work.Refusal{Status: status, Code: code, Text: fmt.Sprintf(f, a...)}
}

type row struct {
	came string
	work.Seen
}

func rows(ctx context.Context, tx pgx.Tx) ([]row, map[string]string, error) {
	r, err := tx.Query(ctx, "SELECT id, came, gone, own, doc FROM golive.seen ORDER BY seq")
	if err != nil {
		return nil, nil, err
	}
	defer r.Close()
	last, order, names := map[string]row{}, []string{}, map[string]string{}
	for r.Next() {
		var x row
		var id string
		var doc []byte
		if err := r.Scan(&id, &x.came, &x.Gone, &x.Own, &doc); err != nil {
			return nil, nil, err
		}
		if err := json.Unmarshal(doc, &x.Point); err != nil {
			return nil, nil, err
		}
		x.ID = id
		if _, ok := last[id]; !ok {
			order = append(order, id)
		}
		last[id], names[x.came] = x, id
	}
	out := make([]row, 0, len(order))
	for _, id := range order {
		out = append(out, last[id])
	}
	return out, names, r.Err()
}

var word = regexp.MustCompile(`[a-z0-9]+`)

// alike says how many of the words of two texts are the same, from 0 to 1.
func alike(a, b string) float64 {
	set := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, w := range word.FindAllString(strings.ToLower(s), -1) {
			m[w] = true
		}
		return m
	}
	x, y, both := set(a), set(b), 0
	for w := range x {
		if y[w] {
			both++
		}
	}
	return float64(both) / float64(max(1, len(x)+len(y)-both))
}

// Sync takes in what the parts say now. A point whose first words were written anew keeps its id and its answers when it
// is plainly the same one.
func (s *Store) Sync(ctx context.Context, points []gather.Point) (changed int, err error) {
	if len(points) == 0 {
		return 0, no(503, "nothing_read", "The parts' own descriptions were not found, so nothing was changed.")
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, lock); err != nil {
			return err
		}
		old, names, err := rows(ctx, tx)
		if err != nil {
			return err
		}
		was := map[string]row{}
		for _, x := range old {
			was[x.ID] = x
		}
		here := map[string]bool{}
		for _, p := range points {
			here[cmp.Or(names[p.ID], p.ID)] = true
		}
		add := func(id, came string, gone bool, p gather.Point) error {
			changed++
			p.ID = id
			doc, err := json.Marshal(p)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "INSERT INTO golive.seen (at, id, came, gone, own, doc) VALUES ($1,$2,$3,$4,false,$5)", s.Now(), id, came, gone, doc)
			return err
		}
		for _, p := range points {
			came, id := p.ID, cmp.Or(names[p.ID], p.ID)
			before, known := was[id]
			if !known { // new, or an old one in new words?
				best := 0.5
				for _, x := range old {
					if x.Part == p.Part && !x.Gone && !x.Own && !here[x.ID] {
						if n := alike(x.Text+" "+x.Until, p.Text+" "+p.Until); n >= best {
							best, id, before, known = n, x.ID, x, true
						}
					}
				}
				here[id] = true
			}
			q := p
			q.ID = id
			if !known || before.Gone || before.came != came || before.Point != q {
				if err := add(id, came, false, p); err != nil {
					return err
				}
			}
		}
		for _, x := range old {
			if !here[x.ID] && !x.Gone && !x.Own {
				if err := add(x.ID, x.came, true, x.Point); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return changed, err
}

// All gives the points and what was written about them.
func (s *Store) All(ctx context.Context) (seen []work.Seen, events []work.Event, err error) {
	err = pgx.BeginTxFunc(ctx, s.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		seen, events, err = all(ctx, tx, "")
		return err
	})
	return seen, events, err
}

func all(ctx context.Context, tx pgx.Tx, id string) ([]work.Seen, []work.Event, error) {
	list, _, err := rows(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	seen := make([]work.Seen, 0, len(list))
	for _, x := range list {
		seen = append(seen, x.Seen)
	}
	r, err := tx.Query(ctx, "SELECT seq, at, by, id, what, print, doc FROM golive.events WHERE $1 = '' OR id = $1 ORDER BY seq", id)
	if err != nil {
		return nil, nil, err
	}
	events, err := pgx.CollectRows(r, func(r pgx.CollectableRow) (work.Event, error) {
		var e work.Event
		var doc []byte
		if err := r.Scan(&e.Seq, &e.At, &e.By, &e.ID, &e.What, &e.Print, &doc); err != nil {
			return e, err
		}
		return e, json.Unmarshal(doc, &e.Note)
	})
	return seen, events, err
}

func name(by string) (string, error) {
	if by = strings.TrimSpace(by); by == "" || len(by) > 200 {
		return "", no(400, "by", "Write your name first.")
	}
	return by, nil
}

func insert(ctx context.Context, tx pgx.Tx, e *work.Event) error {
	doc, err := json.Marshal(e.Note)
	if err != nil {
		return err
	}
	return tx.QueryRow(ctx, "INSERT INTO golive.events (at, by, id, what, print, doc) VALUES ($1,$2,$3,$4,$5,$6) RETURNING seq", e.At, e.By, e.ID, e.What, e.Print, doc).Scan(&e.Seq)
}

// One is what a person writes about one point. Last is the number of the last thing they saw about it.
type One struct {
	ID   string `json:"id"`
	Last int64  `json:"last"`
}

// Write keeps the same note for one point or for several, all or none. Somebody who did not see the last thing written
// about one of them is told, and nothing is kept.
func (s *Store) Write(ctx context.Context, by, what string, on []One, n work.Note) ([]work.Event, error) {
	by, err := name(by)
	if err != nil {
		return nil, err
	}
	if err := n.Check(what, s.Today()); err != nil {
		return nil, err
	}
	if len(on) == 0 || len(on) > 1000 {
		return nil, no(400, "points", "Say which points.")
	}
	var out []work.Event
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, lock); err != nil {
			return err
		}
		seen, events, err := all(ctx, tx, "")
		if err != nil {
			return err
		}
		now := map[string]work.Item{}
		for _, it := range work.Look(seen, events, s.Today()).Items {
			now[it.ID] = it
		}
		for i, o := range on {
			it, ok := now[o.ID]
			if !ok {
				return no(404, "not_found", "There is no point %s here.", o.ID)
			}
			if it.Last != o.Last || slices.ContainsFunc(on[:i], func(x One) bool { return x.ID == o.ID }) {
				return no(409, "changed", "Somebody else has written about this meanwhile. Load the page again and look.")
			}
			if err := it.May(what); err != nil {
				return err
			}
			e := work.Event{At: s.Now(), By: by, ID: o.ID, What: what, Print: it.Print, Note: n}
			if err := insert(ctx, tx, &e); err != nil {
				return err
			}
			out = append(out, e)
		}
		return nil
	})
	return out, err
}

// Reach writes down whom we ask in a role.
func (s *Store) Reach(ctx context.Context, by, role string, n work.Note) (*work.Event, error) {
	by, err := name(by)
	if err != nil {
		return nil, err
	}
	if gather.RoleOf(role) == nil {
		return nil, no(404, "not_found", "There is no %q on the list of people.", role)
	}
	e := work.Event{At: s.Now(), By: by, ID: "role:" + role, What: "reach", Note: work.Note{Name: strings.TrimSpace(n.Name), Reach: strings.TrimSpace(n.Reach), Text: strings.TrimSpace(n.Text)}}
	if len(e.Name) > 200 || len(e.Note.Reach) > 400 || len(e.Text) > 4000 {
		return nil, no(400, "too_long", "This is too long.")
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return insert(ctx, tx, &e) })
	return &e, err
}

// Add writes down a point of our own, that no part knows of.
func (s *Store) Add(ctx context.Context, by string, n work.Note) (string, error) {
	by, err := name(by)
	if err != nil {
		return "", err
	}
	move := work.Note{Who: n.Who, Must: n.Must}
	if err := move.Check("moved", s.Today()); err != nil {
		return "", err
	}
	p := gather.Point{Part: "us", Under: "Written down by " + by, Text: strings.Join(strings.Fields(n.Text), " "), Until: strings.Join(strings.Fields(n.Until), " "), Who: n.Who, Must: *n.Must && n.Who != "know"}
	if p.Text == "" || len(p.Text) > 4000 || len(p.Until) > 4000 {
		return "", no(400, "text", "Write down what has to be found out, in at most 4,000 letters.")
	}
	b := make([]byte, 5)
	rand.Read(b)
	p.ID = "us-" + strings.ToLower(base32.StdEncoding.EncodeToString(b))
	p.Print = p.ID
	doc, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	_, err = s.DB.Exec(ctx, "INSERT INTO golive.seen (at, id, came, gone, own, doc) VALUES ($1,$2,$2,false,true,$3)", s.Now(), p.ID, doc)
	return p.ID, err
}

// Past is everything about one point: its words over time, and what was written.
type Past struct {
	Words []Words      `json:"words"`
	Notes []work.Event `json:"notes"`
}

// Words are those of a point since a moment.
type Words struct {
	At   time.Time `json:"at"`
	Gone bool      `json:"gone"`
	gather.Point
}

// History gives the past of a point, the last first.
func (s *Store) History(ctx context.Context, id string) (*Past, error) {
	r, err := s.DB.Query(ctx, "SELECT at, gone, doc FROM golive.seen WHERE id = $1 ORDER BY seq DESC", id)
	if err != nil {
		return nil, err
	}
	out := &Past{}
	out.Words, err = pgx.CollectRows(r, func(r pgx.CollectableRow) (Words, error) {
		var w Words
		var doc []byte
		if err := r.Scan(&w.At, &w.Gone, &doc); err != nil {
			return w, err
		}
		return w, json.Unmarshal(doc, &w.Point)
	})
	if err != nil {
		return nil, err
	}
	if len(out.Words) == 0 {
		return nil, no(404, "not_found", "There is no point %s here.", id)
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { _, out.Notes, err = all(ctx, tx, id); return err })
	slices.Reverse(out.Notes)
	return out, err
}
