// Package store keeps missions, the crews' days, receipts and packets in PostgreSQL.
package store

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/deployments/papers"
	"loadedmile/deployments/rules"
)

//go:embed schema.sql
var schema string

// Store is the database.
type Store struct {
	DB  *pgxpool.Pool
	Now func() time.Time
}

// Problem is an answer to a request that can not be done, and why.
type Problem struct {
	Status     int
	Code, Text string
}

func (p Problem) Error() string { return p.Text }

var (
	errNoMission = Problem{404, "no_mission", "There is no such mission."}
	errNoFile    = Problem{404, "no_file", "There is no such file."}
	errChanged   = Problem{409, "changed", "Somebody else has changed this in the meantime. Look at it again."}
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
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203931);\n"+schema+"\nCOMMIT;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("making the tables: %w", err)
	}
	return &Store{DB: db, Now: time.Now}, nil
}

// Close ends the connections.
func (s *Store) Close() { s.DB.Close() }

type reader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Whole is a mission with everything.
type Whole struct {
	rules.Book
	ID      string         `json:"mission_id"`
	Version int            `json:"version"`
	Packets []rules.Packet `json:"packets"`
}

type job struct {
	ctx        context.Context
	s          *Store
	tx         pgx.Tx
	agency, by string
}

func (s *Store) change(ctx context.Context, agency, by string, do func(*job) error) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // after a commit this does nothing
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('deployments ' || $1, 0))", agency); err != nil {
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
	_, err = j.tx.Exec(j.ctx, "INSERT INTO deployments.log (agency_id, about, what, detail, by, at) VALUES ($1, $2, $3, $4, $5, $6)", j.agency, about, what, b, j.by, j.s.Now())
	return err
}

func newID(kind string) string {
	b := make([]byte, 6)
	rand.Read(b) //nolint:errcheck // it never fails
	return kind + strings.ToUpper(hex.EncodeToString(b))
}

// Settings reads the agency's own rules.
func (s *Store) Settings(ctx context.Context, agency string) (*rules.Settings, error) {
	return settings(ctx, s.DB, agency)
}

func settings(ctx context.Context, db reader, agency string) (*rules.Settings, error) {
	out := &rules.Settings{Zone: "America/Chicago", OverAfter: 40, PeriodDays: 7, PeriodFirst: "2026-01-04", Backfill: "half"}
	var b []byte
	var v int
	err := db.QueryRow(ctx, "SELECT version, body FROM deployments.settings WHERE agency_id = $1", agency).Scan(&v, &b)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(b, out)
	out.Version = v
	return out, err
}

// SaveSettings keeps them.
func (s *Store) SaveSettings(ctx context.Context, agency string, x *rules.Settings, by string) error {
	if err := x.Check(); err != nil {
		return err
	}
	return s.change(ctx, agency, by, func(j *job) error {
		old, err := settings(ctx, j.tx, agency)
		if err != nil {
			return err
		}
		if old.Version != x.Version {
			return errChanged
		}
		if err := j.haveFiles(x.PolicyFile); err != nil {
			return err
		}
		x.Version++
		if _, err := j.tx.Exec(ctx, "INSERT INTO deployments.settings VALUES ($1, $2, $3) ON CONFLICT (agency_id) DO UPDATE SET version = excluded.version, body = excluded.body", agency, x.Version, mustJSON(x)); err != nil {
			return err
		}
		return j.log("", "settings", map[string]any{"before": old, "after": x})
	})
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func (j *job) haveFiles(ids ...string) error {
	for _, id := range ids {
		if id == "" {
			continue
		}
		var ok bool
		if err := j.tx.QueryRow(j.ctx, "SELECT true FROM deployments.file WHERE agency_id = $1 AND file_id = $2", j.agency, id).Scan(&ok); errors.Is(err, pgx.ErrNoRows) {
			return errNoFile
		} else if err != nil {
			return err
		}
	}
	return nil
}

// Agencies lists those that have something here.
func (s *Store) Agencies(ctx context.Context) ([]string, error) {
	rows, err := s.DB.Query(ctx, "SELECT agency_id FROM deployments.settings UNION SELECT agency_id FROM deployments.mission ORDER BY 1")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Mission reads one with everything.
func (s *Store) Mission(ctx context.Context, agency, id string) (*Whole, error) {
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // it only read
	return whole(ctx, tx, agency, id)
}

func whole(ctx context.Context, db reader, agency, id string) (*Whole, error) {
	w := &Whole{ID: id}
	var b []byte
	err := db.QueryRow(ctx, "SELECT version, body FROM deployments.mission WHERE agency_id = $1 AND mission_id = $2", agency, id).Scan(&w.Version, &b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoMission
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &w.Mission); err != nil {
		return nil, err
	}
	set, err := settings(ctx, db, agency)
	if err != nil {
		return nil, err
	}
	w.Settings = *set
	w.Diaries, w.Packets = map[string]*rules.Diary{}, []rules.Packet{}
	w.Receipts, w.Drives, w.Home, w.Backfill, w.Stubs = []rules.Receipt{}, []rules.Drive{}, []rules.Home{}, []rules.Backfill{}, []rules.Stub{}
	rows, err := db.Query(ctx, `SELECT 'diary', person_id, body FROM deployments.diary WHERE agency_id = $1 AND mission_id = $2
		UNION ALL SELECT kind, item_id, body FROM deployments.item WHERE agency_id = $1 AND mission_id = $2
		UNION ALL SELECT 'packet', lpad(number::text, 6, '0'), body FROM deployments.packet WHERE agency_id = $1 AND mission_id = $2 ORDER BY 1, 2`, agency, id)
	if err != nil {
		return nil, err
	}
	var kind, item string
	_, err = pgx.ForEachRow(rows, []any{&kind, &item, &b}, func() error {
		switch kind {
		case "diary":
			d := &rules.Diary{}
			w.Diaries[item] = d
			return json.Unmarshal(b, d)
		case "receipt":
			return into(&w.Receipts, b)
		case "drive":
			return into(&w.Drives, b)
		case "home":
			return into(&w.Home, b)
		case "backfill":
			return into(&w.Backfill, b)
		case "stub":
			return into(&w.Stubs, b)
		case "packet":
			return into(&w.Packets, b)
		}
		return nil
	})
	return w, err
}

func into[T any](l *[]T, b []byte) error {
	var x T
	if err := json.Unmarshal(b, &x); err != nil {
		return err
	}
	*l = append(*l, x)
	return nil
}

// Missions reads all of an agency, the newest first.
func (s *Store) Missions(ctx context.Context, agency string) ([]*Whole, error) {
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // it only read
	rows, err := tx.Query(ctx, "SELECT mission_id FROM deployments.mission WHERE agency_id = $1 ORDER BY coalesce(nullif(body->>'from', ''), '9') DESC, mission_id", agency)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := []*Whole{}
	for _, id := range ids {
		w, err := whole(ctx, tx, agency, id)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

// SaveMission makes a mission (with an empty id) or changes one.
func (s *Store) SaveMission(ctx context.Context, agency, id string, version int, m *rules.Mission, by string) (string, error) {
	if m.Units == nil {
		m.Units = []rules.Unit{}
	}
	if m.People == nil {
		m.People = []rules.Person{}
	}
	if err := m.Check(); err != nil {
		return "", err
	}
	return id, s.change(ctx, agency, by, func(j *job) error {
		if err := j.haveFiles(m.SMAFile, m.Tasking); err != nil {
			return err
		}
		if id == "" {
			id = newID("DEP-")
			if _, err := j.tx.Exec(ctx, "INSERT INTO deployments.mission VALUES ($1, $2, 1, $3)", agency, id, mustJSON(m)); err != nil {
				return err
			}
			return j.log(id, "mission", map[string]any{"after": m})
		}
		w, err := whole(ctx, j.tx, agency, id)
		if err != nil {
			return err
		}
		if w.Version != version {
			return errChanged
		}
		for _, p := range w.Mission.People { // whose days are written down can not vanish
			d := w.Diaries[p.ID]
			if d != nil && len(d.Spans)+len(d.Acts) > 0 && !slices.ContainsFunc(m.People, func(q rules.Person) bool { return q.ID == p.ID }) {
				return rules.Refused(p.Name + " has written down days on this mission and has to stay on it")
			}
			if d != nil {
				for _, u := range d.Spans {
					if u.Unit != "" && !slices.ContainsFunc(m.Units, func(x rules.Unit) bool { return x.ID == u.Unit }) {
						return rules.Refused(u.Unit + " is in somebody's log and has to stay on this mission")
					}
				}
			}
		}
		if len(w.Packets) > 0 && m.Off != "" {
			return rules.Refused("a packet was sent for this mission, so it can not be called off")
		}
		if _, err := j.tx.Exec(ctx, "UPDATE deployments.mission SET version = version + 1, body = $3 WHERE agency_id = $1 AND mission_id = $2", agency, id, mustJSON(m)); err != nil {
			return err
		}
		return j.log(id, "mission", map[string]any{"before": w.Mission, "after": m})
	})
}

// Did writes down what a person tapped, in order. One that is refused stops the rest, and the
// answer says how many are in.
func (s *Store) Did(ctx context.Context, agency, id, person string, l []rules.Did, by string) (int, error) {
	n := 0
	var refused error
	err := s.change(ctx, agency, by, func(j *job) error {
		w, err := whole(ctx, j.tx, agency, id)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(w.Mission.People, func(p rules.Person) bool { return p.ID == person })
		if i < 0 {
			return Problem{404, "no_person", "That person is not on this mission."}
		}
		d := w.Diaries[person]
		if d == nil {
			d = &rules.Diary{}
		}
		for _, x := range l {
			done, err := d.Do(x, &w.Mission, &w.Mission.People[i], by, w.Now(s.Now()))
			if err != nil {
				refused = err
				break
			}
			n++
			if done {
				if err := j.log(id, "day", map[string]any{"person_id": person, "did": x}); err != nil {
					return err
				}
			}
		}
		if n == 0 {
			return nil
		}
		_, err = j.tx.Exec(ctx, "INSERT INTO deployments.diary VALUES ($1, $2, $3, $4) ON CONFLICT (agency_id, mission_id, person_id) DO UPDATE SET body = excluded.body", agency, id, person, mustJSON(d))
		return err
	})
	if err == nil {
		err = refused
	}
	return n, err
}

// Item is a receipt, a drive, hours at home, a backfill or a pay stub.
type Item interface{ Check() error }

// Put keeps one item of a mission. An empty id makes a new one.
func (s *Store) Put(ctx context.Context, agency, id, kind, item string, x Item, by string) (string, error) {
	if err := x.Check(); err != nil {
		return "", err
	}
	if item == "" {
		item = newID("")
	}
	var files []string
	switch v := x.(type) {
	case *rules.Receipt:
		v.ID, files = item, []string{v.File, v.Agreement}
	case *rules.Drive:
		v.ID = item
	case *rules.Backfill:
		v.ID, files = item, []string{v.File}
	case *rules.Stub:
		v.ID, files = item, []string{v.File}
	case *rules.Home:
		item = v.Person + "/" + v.Day
	}
	return item, s.change(ctx, agency, by, func(j *job) error {
		if _, err := whole(ctx, j.tx, agency, id); err != nil {
			return err
		}
		if err := j.haveFiles(files...); err != nil {
			return err
		}
		var before []byte
		err := j.tx.QueryRow(ctx, "SELECT body FROM deployments.item WHERE agency_id = $1 AND mission_id = $2 AND kind = $3 AND item_id = $4", agency, id, kind, item).Scan(&before)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err := j.tx.Exec(ctx, "INSERT INTO deployments.item VALUES ($1, $2, $3, $4, $5) ON CONFLICT (agency_id, mission_id, kind, item_id) DO UPDATE SET body = excluded.body", agency, id, kind, item, mustJSON(x)); err != nil {
			return err
		}
		return j.log(id, kind, map[string]any{"item_id": item, "before": json.RawMessage(orNull(before)), "after": x})
	})
}

func orNull(b []byte) []byte {
	if len(b) == 0 {
		return []byte("null")
	}
	return b
}

// Drop takes an item away. The log keeps what it said.
func (s *Store) Drop(ctx context.Context, agency, id, kind, item, by string) error {
	return s.change(ctx, agency, by, func(j *job) error {
		var before []byte
		err := j.tx.QueryRow(ctx, "DELETE FROM deployments.item WHERE agency_id = $1 AND mission_id = $2 AND kind = $3 AND item_id = $4 RETURNING body", agency, id, kind, item).Scan(&before)
		if errors.Is(err, pgx.ErrNoRows) {
			return Problem{404, "not_there", "That is not there any more."}
		}
		if err != nil {
			return err
		}
		return j.log(id, kind, map[string]any{"item_id": item, "before": json.RawMessage(before), "after": nil})
	})
}

// Types are what may be uploaded, told by the first bytes and not by the name.
var types = map[string]string{"application/pdf": ".pdf", "image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "application/zip": ".xlsx"}

// Upload keeps a file and gives its ID.
func (s *Store) Upload(ctx context.Context, agency, name string, body []byte, by string) (string, error) {
	t := http.DetectContentType(body)
	ext := types[t]
	if ext == "" || t == "application/zip" && !strings.HasSuffix(strings.ToLower(name), ".xlsx") && !strings.HasSuffix(strings.ToLower(name), ".docx") {
		return "", Problem{415, "file_type", "Send a photo (JPEG, PNG or WebP), a PDF, or an Excel or Word file."}
	}
	id := newID("F-")
	name = strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`/\:*?"<>|`, r) || r == '\uFFFD' {
			return '-'
		}
		return r
	}, name)
	if r := []rune(name); len(r) > 120 {
		name = string(r[len(r)-120:])
	}
	if !strings.Contains(name, ".") {
		name += ext
	}
	return id, s.change(ctx, agency, by, func(j *job) error {
		if _, err := j.tx.Exec(ctx, "INSERT INTO deployments.file VALUES ($1, $2, $3, $4, $5, $6, $7)", agency, id, name, t, body, by, s.Now()); err != nil {
			return err
		}
		return j.log("", "file", map[string]any{"file_id": id, "name": name, "bytes": len(body)})
	})
}

// File reads an upload.
func (s *Store) File(ctx context.Context, agency, id string) (*papers.File, error) {
	f := &papers.File{}
	err := s.DB.QueryRow(ctx, "SELECT name, type, body FROM deployments.file WHERE agency_id = $1 AND file_id = $2", agency, id).Scan(&f.Name, &f.Type, &f.Body)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoFile
	}
	return f, err
}

// Names tells the names of a mission's files.
func (s *Store) Names(ctx context.Context, agency string, ids []string) (map[string]string, error) {
	rows, err := s.DB.Query(ctx, "SELECT file_id, name FROM deployments.file WHERE agency_id = $1 AND file_id = ANY($2)", agency, ids)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	var id, name string
	_, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error { out[id] = name; return nil })
	return out, err
}

// Draft makes a packet without keeping it.
func (s *Store) Draft(ctx context.Context, w *Whole, agency, from, until, kind string, but int) ([]byte, string, []rules.Line, error) {
	l := rules.Ready(rules.Left(w.Lines(s.Now()), w.Packets, but), from, until)
	if len(l) == 0 {
		return nil, "", nil, rules.Refused("nothing in these days is ready to be claimed")
	}
	b, sha, err := papers.Pack(&w.Book, l, from, until, kind, s.Now(), func(id string) (*papers.File, error) { return s.File(ctx, agency, id) })
	return b, sha, l, err
}

// Send keeps a packet as it went out. on is the day a person sent it to the regional office.
func (s *Store) Send(ctx context.Context, agency, id, from, until, kind, on string, cents int64, by string) (*Whole, error) {
	if !slices.Contains([]string{"whole", "part", "supplement"}, kind) {
		return nil, rules.Refused("kind has to be whole, part or supplement")
	}
	err := s.change(ctx, agency, by, func(j *job) error {
		w, err := whole(ctx, j.tx, agency, id)
		if err != nil {
			return err
		}
		today := w.Now(s.Now())[:10]
		if len(on) != 10 || on > today || on < until && kind != "part" {
			return rules.Refused("the day it was sent is not right")
		}
		z, sha, l, err := s.Draft(ctx, w, agency, from, until, kind, 0)
		if err != nil {
			return err
		}
		if rules.Sum(l) != cents {
			return Problem{409, "changed", "The packet has another amount by now. Look at it again."}
		}
		p := rules.Packet{Number: len(w.Packets) + 1, Kind: kind, From: from, Until: until, SentOn: on, Cents: cents, Lines: l, SHA: sha, News: []rules.News{}}
		if err := j.keep(id, &p, z, 0); err != nil {
			return err
		}
		return j.log(id, "packet", map[string]any{"number": p.Number, "cents": p.Cents, "sent_on": on, "sha256": sha})
	})
	if err != nil {
		return nil, err
	}
	return s.Mission(ctx, agency, id)
}

func (j *job) keep(id string, p *rules.Packet, z []byte, round int) error {
	if _, err := j.tx.Exec(j.ctx, "INSERT INTO deployments.packet VALUES ($1, $2, $3, $4) ON CONFLICT (agency_id, mission_id, number) DO UPDATE SET body = excluded.body", j.agency, id, p.Number, mustJSON(p)); err != nil {
		return err
	}
	if z == nil {
		return nil
	}
	_, err := j.tx.Exec(j.ctx, "INSERT INTO deployments.sent VALUES ($1, $2, $3, $4, $5)", j.agency, id, p.Number, round, z)
	return err
}

// News writes down what was heard about a packet. Sending it again makes it new from what is
// right now.
func (s *Store) News(ctx context.Context, agency, id string, number int, n rules.News, by string) (*Whole, error) {
	n.By = by
	err := s.change(ctx, agency, by, func(j *job) error {
		w, err := whole(ctx, j.tx, agency, id)
		if err != nil {
			return err
		}
		if number < 1 || number > len(w.Packets) {
			return Problem{404, "no_packet", "There is no such packet."}
		}
		p := &w.Packets[number-1]
		if err := p.Tell(n, w.Now(s.Now())[:10]); err != nil {
			return err
		}
		var z []byte
		if n.What == "sent_again" {
			var l []rules.Line
			if z, p.SHA, l, err = s.Draft(ctx, w, agency, p.From, p.Until, p.Kind, number); err != nil {
				return err
			}
			p.Lines, p.Cents = l, rules.Sum(l)
		}
		if err := j.keep(id, p, z, p.Stand().Round); err != nil {
			return err
		}
		return j.log(id, "news", map[string]any{"number": number, "news": n, "cents": p.Cents})
	})
	if err != nil {
		return nil, err
	}
	return s.Mission(ctx, agency, id)
}

// Sent gives a packet as it went out last.
func (s *Store) Sent(ctx context.Context, agency, id string, number int) ([]byte, error) {
	var b []byte
	err := s.DB.QueryRow(ctx, "SELECT zip FROM deployments.sent WHERE agency_id = $1 AND mission_id = $2 AND number = $3 ORDER BY round DESC LIMIT 1", agency, id, number).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Problem{404, "no_packet", "There is no such packet."}
	}
	return b, err
}

// Mine are the missions a person is on, or came home from less than 60 days ago.
func (s *Store) Mine(ctx context.Context, person string) (map[string][]string, error) {
	rows, err := s.DB.Query(ctx, `SELECT agency_id, mission_id FROM deployments.mission WHERE body->'people' @> jsonb_build_array(jsonb_build_object('person_id', $1::text)) AND body->>'called_off' = '' ORDER BY body->>'from' DESC LIMIT 50`, person)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	var a, m string
	_, err = pgx.ForEachRow(rows, []any{&a, &m}, func() error { out[a] = append(out[a], m); return nil })
	return out, err
}

// LogLine is one line of who did what.
type LogLine struct {
	Line   int64           `json:"line"`
	What   string          `json:"what"`
	By     string          `json:"by"`
	At     time.Time       `json:"at"`
	Detail json.RawMessage `json:"detail"`
}

// Log tells who did what on a mission, the newest first.
func (s *Store) Log(ctx context.Context, agency, id string) ([]LogLine, error) {
	rows, err := s.DB.Query(ctx, "SELECT line, what, by, at, detail FROM deployments.log WHERE agency_id = $1 AND about = $2 ORDER BY line DESC LIMIT 500", agency, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[LogLine])
}
