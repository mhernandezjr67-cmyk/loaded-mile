// Package server keeps charts for many agencies and serves the tablet app.
package server

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"loadedmile/charting/chart"
	"loadedmile/charting/setup"
)

// The database refuses to change or delete an entry, whatever the program does.
const schema = `
CREATE TABLE IF NOT EXISTS events (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  agency_id TEXT NOT NULL, trip_id TEXT NOT NULL, event_id TEXT NOT NULL,
  kind TEXT NOT NULL, user_id TEXT NOT NULL, user_name TEXT NOT NULL, synced_by TEXT NOT NULL,
  received_at TEXT NOT NULL, clock_offset_ms INTEGER NOT NULL, body TEXT NOT NULL,
  UNIQUE (agency_id, event_id));
CREATE INDEX IF NOT EXISTS events_trip ON events (agency_id, trip_id, seq, kind);
CREATE TABLE IF NOT EXISTS refused (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  agency_id TEXT NOT NULL, synced_by TEXT NOT NULL, received_at TEXT NOT NULL, reason TEXT NOT NULL,
  body_hash TEXT NOT NULL, body TEXT NOT NULL, UNIQUE (agency_id, body_hash));
CREATE TABLE IF NOT EXISTS reads (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  at TEXT NOT NULL, user_id TEXT NOT NULL, agency_id TEXT NOT NULL, trip_id TEXT NOT NULL, what TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS pins (user_id TEXT PRIMARY KEY, salt BLOB NOT NULL, hash BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS sessions (token_hash TEXT PRIMARY KEY, user_id TEXT NOT NULL, device_id TEXT NOT NULL, expires_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS standing (user_id TEXT PRIMARY KEY, may INTEGER NOT NULL, ended_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS told (one INTEGER PRIMARY KEY CHECK (one=1), last_read INTEGER NOT NULL);
CREATE TRIGGER IF NOT EXISTS events_no_update BEFORE UPDATE ON events BEGIN SELECT RAISE(ABORT, 'chart entries cannot be changed'); END;
CREATE TRIGGER IF NOT EXISTS events_no_delete BEFORE DELETE ON events BEGIN SELECT RAISE(ABORT, 'chart entries cannot be deleted'); END;
CREATE TRIGGER IF NOT EXISTS events_no_replace BEFORE INSERT ON events
  WHEN EXISTS (SELECT 1 FROM events WHERE seq=NEW.seq OR (agency_id=NEW.agency_id AND event_id=NEW.event_id))
  BEGIN SELECT RAISE(ABORT, 'chart entries cannot be replaced'); END;
CREATE TRIGGER IF NOT EXISTS refused_no_update BEFORE UPDATE ON refused BEGIN SELECT RAISE(ABORT, 'refused entries cannot be changed'); END;
CREATE TRIGGER IF NOT EXISTS refused_no_delete BEFORE DELETE ON refused BEGIN SELECT RAISE(ABORT, 'refused entries cannot be deleted'); END;
`

type Store struct {
	db    *sql.DB
	setup *setup.File
	Now   func() time.Time
}

// Person is whoever is signed in. Billing people read finished charts of the
// agencies they work for; crew read and write charts of their own agency.
type Person struct {
	UserID    string   `json:"user_id"`
	Name      string   `json:"name"`
	Role      string   `json:"role"` // crew, billing
	AgencyIDs []string `json:"agency_ids"`
	Level     string   `json:"level,omitempty"`
	// Ended is when this person was removed in access. What they charted before
	// that still belongs in the chart; what they charted later does not.
	Ended time.Time `json:"-"`
}

func Open(dir string, f *setup.File) (*Store, error) {
	// FULL makes every saved entry reach the disk before the tablet is told it is safe.
	q := url.Values{"_pragma": {"journal_mode(WAL)", "synchronous(FULL)", "busy_timeout(10000)", "foreign_keys(1)"}, "_txlock": {"immediate"}}
	db, err := sql.Open("sqlite", "file:"+strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(filepath.ToSlash(filepath.Join(dir, "charting.db")))+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, setup: f, Now: time.Now}
	if _, err := db.Exec(schema); err != nil {
		return nil, fmt.Errorf("open the chart database: %w", err)
	}
	set := func(id, pin string) error {
		if ok, _ := s.checkPIN(id, pin); ok {
			return nil
		}
		salt := make([]byte, 16)
		rand.Read(salt)
		_, err := db.Exec(`INSERT INTO pins VALUES (?,?,?) ON CONFLICT (user_id) DO UPDATE SET salt=excluded.salt, hash=excluded.hash`, id, salt, hashPIN(pin, salt))
		return err
	}
	for i := range f.Agencies {
		for j := range f.Agencies[i].Crew {
			c := &f.Agencies[i].Crew[j]
			if err := set(c.UserID, c.PIN); err != nil {
				return nil, err
			}
			c.PIN = ""
		}
	}
	for i := range f.BillingUsers {
		if err := set(f.BillingUsers[i].UserID, f.BillingUsers[i].PIN); err != nil {
			return nil, err
		}
		f.BillingUsers[i].PIN = ""
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

var pinRounds = 210_000

func hashPIN(pin string, salt []byte) []byte {
	h, err := pbkdf2.Key(sha256.New, pin, salt, pinRounds, 32)
	if err != nil {
		panic(err)
	}
	return h
}

func (s *Store) checkPIN(user, pin string) (bool, error) {
	var salt, want []byte
	err := s.db.QueryRow(`SELECT salt, hash FROM pins WHERE user_id=?`, user).Scan(&salt, &want)
	if errors.Is(err, sql.ErrNoRows) {
		hashPIN(pin, make([]byte, 16)) // take as long as for a real user
		return false, nil
	} else if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(hashPIN(pin, salt), want) == 1, nil
}

func (s *Store) person(id string) *Person {
	for _, a := range s.setup.Agencies {
		for _, c := range a.Crew {
			if c.UserID == id {
				return &Person{UserID: id, Name: c.FirstName + " " + c.LastName, Role: "crew", AgencyIDs: []string{a.AgencyID}, Level: c.Level}
			}
		}
	}
	for _, b := range s.setup.BillingUsers {
		if b.UserID == id {
			return &Person{UserID: id, Name: b.FirstName + " " + b.LastName, Role: "billing", AgencyIDs: b.AgencyIDs}
		}
	}
	return nil
}

const sessionLength = 30 * 24 * time.Hour

// Who returns the person with this ID and PIN, or nil.
func (s *Store) Who(user, pin string) (*Person, error) {
	if ok, err := s.checkPIN(user, pin); err != nil || !ok {
		return nil, err
	}
	return s.person(user), nil
}

// Begin starts a session for someone whose PIN was right.
func (s *Store) Begin(p *Person, device string) (token string, expires time.Time, err error) {
	raw := make([]byte, 32)
	rand.Read(raw)
	token = base64.RawURLEncoding.EncodeToString(raw)
	expires = s.Now().Add(sessionLength).UTC()
	_, err = s.db.Exec(`INSERT INTO sessions VALUES (?,?,?,?)`, digest(token), p.UserID, device, expires.Format(time.RFC3339))
	return
}

func (s *Store) SignOut(token string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash=?`, digest(token))
	return err
}

func (s *Store) Session(token string) (*Person, error) {
	var user, expires string
	err := s.db.QueryRow(`SELECT user_id, expires_at FROM sessions WHERE token_hash=?`, digest(token)).Scan(&user, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if t, err := time.Parse(time.RFC3339, expires); err != nil || s.Now().After(t) {
		return nil, nil
	}
	return s.person(user), nil
}

func digest(b string) string {
	h := sha256.Sum256([]byte(b))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// Result tells the tablet what happened to one entry it sent.
type Result struct {
	EventID string `json:"event_id"`
	Status  string `json:"status"` // stored, already_stored, refused
	Reason  string `json:"reason,omitempty"`
}

// How long a tablet has to send what someone charted before they were removed.
const lateAfterRemoval = 7 * 24 * time.Hour

// Add saves entries in the order given, all or nothing. An entry that breaks a
// rule is put aside with the reason, never dropped, and does not hold up the
// rest. Nothing is reported as stored until it is on disk.
func (s *Store) Add(p *Person, raw []json.RawMessage, offsetMS int64) ([]Result, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	at := s.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	out := make([]Result, 0, len(raw))
	for _, body := range raw {
		var e chart.Event
		why := ""
		d := json.NewDecoder(bytes.NewReader(body))
		d.DisallowUnknownFields() // a field this server does not know must not vanish quietly
		if err := d.Decode(&e); err != nil {
			why = "not a chart entry: " + err.Error()
		} else if err := e.Validate(); err != nil {
			why = err.Error()
		} else if e.UserID != p.UserID {
			why = "the entry was made by someone other than the person signed in"
		} else if p.Role != "crew" || !slices.Contains(p.AgencyIDs, e.AgencyID) {
			why = "this person cannot chart for that agency"
		} else if !p.Ended.IsZero() {
			made, _ := time.Parse(time.RFC3339, e.MadeAt) // Validate read it already
			if made.Add(-time.Duration(offsetMS) * time.Millisecond).After(p.Ended) {
				why = "it was made after this person was removed"
			} else if s.Now().Sub(p.Ended) > lateAfterRemoval {
				why = "it arrived more than 7 days after this person was removed"
			}
		}
		clean, _ := json.Marshal(e)
		if why == "" {
			var have string
			err := tx.QueryRow(`SELECT body FROM events WHERE agency_id=? AND event_id=?`, e.AgencyID, e.EventID).Scan(&have)
			switch {
			case err == nil && have == string(clean):
				out = append(out, Result{e.EventID, "already_stored", ""})
				continue
			case err == nil:
				why = "a different entry already has this event_id"
			case !errors.Is(err, sql.ErrNoRows):
				return nil, err
			}
		}
		if why != "" {
			agency := p.AgencyIDs[0]
			if slices.Contains(p.AgencyIDs, e.AgencyID) {
				agency = e.AgencyID
			}
			if _, err := tx.Exec(`INSERT INTO refused (agency_id, synced_by, received_at, reason, body_hash, body) VALUES (?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
				agency, p.UserID, at, why, digest(string(body)), string(body)); err != nil {
				return nil, err
			}
			out = append(out, Result{e.EventID, "refused", why})
			continue
		}
		if _, err := tx.Exec(`INSERT INTO events (agency_id, trip_id, event_id, kind, user_id, user_name, synced_by, received_at, clock_offset_ms, body) VALUES (?,?,?,?,?,?,?,?,?,?)`,
			e.AgencyID, e.TripID, e.EventID, e.Kind, e.UserID, p.Name, p.UserID, at, offsetMS, string(clean)); err != nil {
			return nil, err
		}
		out = append(out, Result{e.EventID, "stored", ""})
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// Records returns up to limit entries of a chart after a given seq, and
// whether there are more.
func (s *Store) Records(agency, trip string, after int64, limit int) ([]chart.Record, bool, error) {
	rows, err := s.db.Query(`SELECT seq, user_name, received_at, clock_offset_ms, body FROM events WHERE agency_id=? AND trip_id=? AND seq>? ORDER BY seq LIMIT ?`, agency, trip, after, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []chart.Record{}
	for rows.Next() {
		var r chart.Record
		var body string
		if err := rows.Scan(&r.Seq, &r.UserName, &r.ReceivedAt, &r.ClockOffsetMS, &body); err != nil {
			return nil, false, err
		}
		if err := json.Unmarshal([]byte(body), &r.Event); err != nil {
			return nil, false, err
		}
		out = append(out, r)
	}
	if len(out) > limit {
		return out[:limit], true, rows.Err()
	}
	return out, false, rows.Err()
}

// Chart works out one chart, or returns nil if there is none.
func (s *Store) Chart(agency, trip string) (*chart.State, error) {
	r, _, err := s.Records(agency, trip, 0, 1<<30)
	if err != nil || len(r) == 0 {
		return nil, err
	}
	return chart.Fold(r, s.Now()), nil
}

// Trips lists an agency's trip IDs with entries after a seq, oldest change
// first. status is "open", "finished" or empty for both.
func (s *Store) Trips(agency, status string, after int64) ([]string, error) {
	rows, err := s.db.Query(`SELECT trip_id FROM events WHERE agency_id=?1 GROUP BY trip_id
		HAVING MAX(seq)>?2 AND (?3='' OR MAX(kind='close')=(?3='finished')) ORDER BY MAX(seq)`, agency, after, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Refused lists entries that were put aside for an agency.
func (s *Store) Refused(agency string) ([]map[string]any, error) {
	rows, err := s.db.Query(`SELECT received_at, synced_by, reason, body FROM refused WHERE agency_id=? ORDER BY id`, agency)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var at, by, why, body string
		if err := rows.Scan(&at, &by, &why, &body); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"received_at": at, "synced_by": by, "reason": why, "entry": json.RawMessage(body)})
	}
	return out, rows.Err()
}

// Looked records that someone opened a chart.
func (s *Store) Looked(p *Person, agency, trip, what string) error {
	_, err := s.db.Exec(`INSERT INTO reads (at, user_id, agency_id, trip_id, what) VALUES (?,?,?,?,?)`, s.Now().UTC().Format(time.RFC3339), p.UserID, agency, trip, what)
	return err
}

// initials keeps full names out of lists.
func initials(s *chart.State) string {
	var b strings.Builder
	for _, p := range []string{"patient/first_name", "patient/last_name"} {
		if v := []rune(s.Str(p)); len(v) > 0 {
			b.WriteString(strings.ToUpper(string(v[0])) + ".")
		}
	}
	return b.String()
}
