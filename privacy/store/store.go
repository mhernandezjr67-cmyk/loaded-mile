// Package store keeps everything in PostgreSQL. What happened is only added to.
package store

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/privacy/book"
	"loadedmile/privacy/law"
)

//go:embed schema.sql
var schema string

// Store is the database.
type Store struct {
	DB  *pgxpool.Pool
	Now func() time.Time
}

func no(code, f string, a ...any) error {
	return book.Refusal{Code: code, Text: fmt.Sprintf(f, a...)}
}

// None is the answer for something that is not here.
func None(what string) error { return no("not_found", "There is no such %s here.", what) }

// Open connects and makes the tables.
func Open(ctx context.Context, dsn string) (*Store, error) {
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203199);\n"+schema+"\nCOMMIT;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("the tables were not made: %w", err)
	}
	return &Store{DB: db, Now: time.Now}, nil
}

// ID makes a new name for something, such as R-7K2M9QXA.
func ID(kind string) string {
	b := make([]byte, 5)
	rand.Read(b)
	return kind + "-" + base32.StdEncoding.EncodeToString(b)
}

func (s *Store) in(ctx context.Context, f func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.DB, f)
}

func (s *Store) did(ctx context.Context, tx pgx.Tx, agency, by, what string, doc any) error {
	b, _ := json.Marshal(doc)
	_, err := tx.Exec(ctx, "INSERT INTO privacy.did (agency_id, at, by, what, doc) VALUES ($1,$2,$3,$4,$5)", agency, s.Now(), by, what, b)
	return err
}

func docs[T any](rows pgx.Rows, err error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (v T, err error) {
		var b []byte
		if err = r.Scan(&b); err == nil {
			err = json.Unmarshal(b, &v)
		}
		return v, err
	})
	if out == nil {
		out = []T{}
	}
	return out, err
}

type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

/* ---- agencies ---- */

var goodID = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,63}$`)

// SaveAgency adds an agency or changes it.
func (s *Store) SaveAgency(ctx context.Context, by string, a book.Agency) error {
	if !goodID.MatchString(a.AgencyID) || strings.TrimSpace(a.Name) == "" {
		return no("agency", "An agency needs an agency_id of letters, digits, points, - or _, and a name.")
	}
	if len(a.State) != 2 || strings.ToUpper(a.State) != a.State {
		return no("state", "Write the state as two capital letters, such as TX.")
	}
	if _, err := time.LoadLocation(a.Zone); a.Zone == "" || err != nil {
		return no("timezone", "There is no time zone called %q. Use one such as America/Chicago.", a.Zone)
	}
	if a.TellDays < 0 || a.TellDays > 60 {
		return no("tell_within_days", "The rule allows 60 days at most. Use 0 when the contract says nothing.")
	}
	if a.Lawyer != "" || a.Years != 0 {
		if err := a.Check(); err != nil {
			return err
		}
		if a.SetOn == "" {
			a.SetBy, a.SetOn = by, s.Today(a)
		}
	}
	b, _ := json.Marshal(a)
	return s.in(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO privacy.agencies VALUES ($1,$2) ON CONFLICT (agency_id) DO UPDATE SET doc = $2", a.AgencyID, b); err != nil {
			return err
		}
		return s.did(ctx, tx, a.AgencyID, by, "Saved the agency's settings", a)
	})
}

// Agencies gives every agency by its ID.
func (s *Store) Agencies(ctx context.Context) (map[string]book.Agency, error) {
	list, err := docs[book.Agency](s.DB.Query(ctx, "SELECT doc FROM privacy.agencies"))
	out := map[string]book.Agency{}
	for _, a := range list {
		out[a.AgencyID] = a
	}
	return out, err
}

// Agency gives one.
func (s *Store) Agency(ctx context.Context, id string) (book.Agency, error) {
	list, err := docs[book.Agency](s.DB.Query(ctx, "SELECT doc FROM privacy.agencies WHERE agency_id = $1", id))
	if err == nil && len(list) == 0 {
		return book.Agency{}, None("agency")
	}
	if err != nil {
		return book.Agency{}, err
	}
	return list[0], nil
}

// Today is the day it is where the agency is.
func (s *Store) Today(a book.Agency) string {
	z, err := time.LoadLocation(a.Zone)
	if err != nil {
		z = time.UTC
	}
	return book.Day(s.Now(), z)
}

/* ---- trips ---- */

// kept is the new entry. The books do not say when a patient died, so a list without that
// day leaves it as it was, as long as the birth date is the same.
const kept = `(CASE WHEN t.dob = $3 AND t.doc#>'{patient,died_on}' IS NOT NULL AND $5::jsonb#>'{patient,died_on}' IS NULL THEN jsonb_set($5::jsonb, '{patient,died_on}', t.doc#>'{patient,died_on}') ELSE $5::jsonb END)`

// SaveTrips adds trips or brings them up to date. A trip whose papers are gone stays as it is.
func (s *Store) SaveTrips(ctx context.Context, agency string, list []book.Trip) error {
	if len(list) > 5000 {
		return no("too_many", "Send at most 5000 trips at once.")
	}
	// Most trips are the same as last time. Those are left alone.
	ids := make([]string, len(list))
	for i := range list {
		ids[i] = list[i].TripID
	}
	have, err := docs[book.Trip](s.DB.Query(ctx, "SELECT doc FROM privacy.trips WHERE agency_id = $1 AND trip_id = ANY($2)", agency, ids))
	if err != nil {
		return err
	}
	old := map[string]book.Trip{}
	for _, t := range have {
		old[t.TripID] = t
	}
	batch := &pgx.Batch{}
	for i := range list {
		t := &list[i]
		if t.AgencyID != "" && t.AgencyID != agency {
			return no("agency_id", "Trip %s names another agency.", t.TripID)
		}
		t.AgencyID, t.Gone, t.Batch = agency, "", ""
		if !goodID.MatchString(t.TripID) || strings.TrimSpace(t.Patient.Name) == "" {
			return no("trips", "Entry %d needs a trip_id and the patient's name.", i+1)
		}
		for name, d := range map[string]string{"service_date": t.Service, "dob": t.Patient.DOB, "died_on": t.Patient.Died, "last_money_on": t.Money} {
			if d == "" && name != "service_date" {
				continue
			}
			if _, err := law.Parse(d); err != nil {
				return no(name, "Trip %s: %s.", t.TripID, err)
			}
		}
		same := *t
		if o := old[t.TripID]; same.Patient.Died == "" && o.Patient.DOB == same.Patient.DOB {
			same.Patient.Died = o.Patient.Died
		}
		if same == old[t.TripID] {
			continue
		}
		b, _ := json.Marshal(t)
		batch.Queue(`INSERT INTO privacy.trips AS t VALUES ($1,$2,$3,$4,false,$5) ON CONFLICT (agency_id, trip_id) DO UPDATE SET dob = $3, service_date = $4, doc = `+kept+` WHERE NOT t.gone AND t.doc IS DISTINCT FROM `+kept, agency, t.TripID, t.Patient.DOB, t.Service, b)
		// What went out before the trip was known can now be put with its patient.
		p, _ := json.Marshal(t.Patient)
		batch.Queue(`UPDATE privacy.sent SET dob = $3, doc = jsonb_set(doc, '{patient}', $4) WHERE agency_id = $1 AND trip_id = $2 AND dob = '' AND $3 <> ''`, agency, t.TripID, t.Patient.DOB, p)
	}
	if batch.Len() == 0 {
		return nil
	}
	return s.in(ctx, func(tx pgx.Tx) error { return tx.SendBatch(ctx, batch).Close() })
}

// Trip gives one.
func (s *Store) Trip(ctx context.Context, agency, id string) (book.Trip, error) {
	list, err := docs[book.Trip](s.DB.Query(ctx, "SELECT doc FROM privacy.trips WHERE agency_id = $1 AND trip_id = $2", agency, id))
	if err == nil && len(list) == 0 {
		return book.Trip{}, None("trip")
	}
	if err != nil {
		return book.Trip{}, err
	}
	return list[0], nil
}

/* ---- requests ---- */

// AddRequest takes a new one.
func (s *Store) AddRequest(ctx context.Context, by string, r *book.Request) error {
	a, err := s.Agency(ctx, r.AgencyID)
	if err != nil {
		return err
	}
	if err := r.Check(s.Today(a)); err != nil {
		return err
	}
	if r.TripIDs == nil {
		r.TripIDs = []string{}
	}
	for _, id := range r.TripIDs {
		t, err := s.Trip(ctx, r.AgencyID, id)
		if err != nil {
			return no("trip_ids", "There is no trip %s here.", id)
		}
		if t.Patient.DOB != "" && !t.Patient.Same(r.Patient) {
			return no("trip_ids", "Trip %s belongs to another patient, by name or birth date.", id)
		}
	}
	r.RequestID, r.Events = ID("R"), []book.Event{}
	b, _ := json.Marshal(r)
	return s.in(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO privacy.requests VALUES ($1,$2,$3,$4)", r.AgencyID, r.RequestID, r.Patient.DOB, b); err != nil {
			return err
		}
		return s.did(ctx, tx, r.AgencyID, by, "Took request "+r.RequestID, map[string]string{"request_id": r.RequestID})
	})
}

const requestSQL = `SELECT jsonb_set(r.doc, '{events}', coalesce((SELECT jsonb_agg(e.doc ORDER BY e.seq) FROM privacy.request_events e WHERE (e.agency_id, e.request_id) = (r.agency_id, r.request_id)), '[]')) FROM privacy.requests r `

// Requests gives all of an agency, or those of one birth date.
func (s *Store) Requests(ctx context.Context, agency, dob string) ([]*book.Request, error) {
	return requests(ctx, s.DB, agency, dob)
}

func requests(ctx context.Context, q querier, agency, dob string) ([]*book.Request, error) {
	return docs[*book.Request](q.Query(ctx, requestSQL+"WHERE r.agency_id = $1 AND ($2 = '' OR r.dob = $2)", agency, dob))
}

// Request gives one.
func (s *Store) Request(ctx context.Context, agency, id string) (*book.Request, error) {
	return request(ctx, s.DB, agency, id)
}

func request(ctx context.Context, q querier, agency, id string) (*book.Request, error) {
	list, err := docs[*book.Request](q.Query(ctx, requestSQL+"WHERE r.agency_id = $1 AND r.request_id = $2", agency, id))
	if err == nil && len(list) == 0 {
		return nil, None("request")
	}
	if err != nil {
		return nil, err
	}
	return list[0], nil
}

// Happened adds an event to a request. When a list is given, a copy of it is kept.
func (s *Store) Happened(ctx context.Context, agency, id string, e book.Event) (*book.Request, error) {
	a, err := s.Agency(ctx, agency)
	if err != nil {
		return nil, err
	}
	var r *book.Request
	err = s.in(ctx, func(tx pgx.Tx) error {
		// The row lock puts two people's answers in order.
		if _, err := tx.Exec(ctx, "SELECT 1 FROM privacy.requests WHERE agency_id = $1 AND request_id = $2 FOR UPDATE", agency, id); err != nil {
			return err
		}
		if r, err = request(ctx, tx, agency, id); err != nil {
			return err
		}
		today := s.Today(a)
		if err := r.Take(e, a.State, today); err != nil {
			return err
		}
		e = r.Events[len(r.Events)-1]
		b, _ := json.Marshal(e)
		if _, err := tx.Exec(ctx, "INSERT INTO privacy.request_events VALUES ($1,$2,$3,$4,$5)", agency, id, e.Seq, s.Now(), b); err != nil {
			return err
		}
		if r.Kind == "list" && e.Type == "granted" {
			l, err := s.list(ctx, tx, r, today)
			if err != nil {
				return err
			}
			b, _ := json.Marshal(l)
			if _, err := tx.Exec(ctx, "INSERT INTO privacy.lists_given VALUES ($1,$2,$3,$4,$5)", agency, id, e.On, r.Patient.DOB, b); err != nil {
				return err
			}
		}
		return nil
	})
	return r, err
}

/* ---- what was sent ---- */

// AddSent writes down that a record went out. The same thing twice is written once.
func (s *Store) AddSent(ctx context.Context, x *book.Sent) (added bool, err error) {
	a, err := s.Agency(ctx, x.AgencyID)
	if err != nil {
		return false, err
	}
	if x.TripID != "" {
		t, err := s.Trip(ctx, x.AgencyID, x.TripID)
		var none book.Refusal
		switch {
		case err == nil:
			if x.Patient.DOB != "" && t.Patient.DOB != "" && !t.Patient.Same(x.Patient) {
				return false, no("patient", "Trip %s belongs to another patient, by name or birth date.", x.TripID)
			}
			x.Patient = t.Patient
		case !errors.As(err, &none):
			return false, err
		case x.Source == "typed":
			return false, no("trip_id", "There is no trip %s here.", x.TripID)
		}
	}
	if err := x.Check(s.Today(a)); err != nil {
		return false, err
	}
	if x.SourceID == "" {
		x.SourceID = ID("S")
	}
	b, _ := json.Marshal(x)
	err = s.DB.QueryRow(ctx, `INSERT INTO privacy.sent (agency_id, source, source_id, trip_id, dob, day, at, doc) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING RETURNING seq`,
		x.AgencyID, x.Source, x.SourceID, x.TripID, x.Patient.DOB, x.On, s.Now(), b).Scan(&x.Seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// SentLine is a line as it is shown to staff.
type SentLine struct {
	book.Sent
	Struck string `json:"struck,omitempty"` // why it does not count
}

const sentSQL = `SELECT s.doc || jsonb_build_object('seq', s.seq) || CASE WHEN k.seq IS NULL THEN '{}' ELSE jsonb_build_object('struck', k.why || ' (' || k.by || ')') END FROM privacy.sent s LEFT JOIN privacy.sent_struck k USING (seq) `

// Sent gives an agency's lines, the newest first.
func (s *Store) Sent(ctx context.Context, agency, trip string, limit int) ([]SentLine, error) {
	return docs[SentLine](s.DB.Query(ctx, sentSQL+"WHERE s.agency_id = $1 AND ($2 = '' OR s.trip_id = $2) ORDER BY s.day DESC, s.seq DESC LIMIT $3", agency, trip, limit))
}

// Strike says that a line was typed in wrongly.
func (s *Store) Strike(ctx context.Context, agency string, seq int64, by, why string) error {
	if strings.TrimSpace(why) == "" {
		return no("missing", "Say why.")
	}
	t, err := s.DB.Exec(ctx, "INSERT INTO privacy.sent_struck SELECT seq, $3, $4, $5 FROM privacy.sent WHERE agency_id = $1 AND seq = $2 ON CONFLICT DO NOTHING", agency, seq, by, why, s.Now())
	if err == nil && t.RowsAffected() == 0 {
		return None("line, or it is struck already")
	}
	return err
}

// List makes the list for a request, as it would be given today. Once given, it is the
// copy that was kept.
func (s *Store) List(ctx context.Context, r *book.Request) (book.List, error) {
	kept, err := docs[book.List](s.DB.Query(ctx, "SELECT doc FROM privacy.lists_given WHERE agency_id = $1 AND request_id = $2", r.AgencyID, r.RequestID))
	if err != nil {
		return book.List{}, err
	}
	if len(kept) > 0 {
		return kept[0], nil
	}
	a, err := s.Agency(ctx, r.AgencyID)
	if err != nil {
		return book.List{}, err
	}
	return s.list(ctx, s.DB, r, s.Today(a))
}

func (s *Store) list(ctx context.Context, q querier, r *book.Request, today string) (book.List, error) {
	lines, err := docs[SentLine](q.Query(ctx, sentSQL+"WHERE s.agency_id = $1 AND (s.dob = $2 OR s.dob = '')", r.AgencyID, r.Patient.DOB))
	if err != nil {
		return book.List{}, err
	}
	mine, unknown := []book.Sent{}, 0
	for _, l := range lines {
		switch {
		case l.Struck != "":
		case l.Patient.Same(r.Patient) && (len(r.TripIDs) == 0 || slices.Contains(r.TripIDs, l.TripID)):
			mine = append(mine, l.Sent)
		case l.Patient.DOB == "" && slices.Contains(r.TripIDs, l.TripID):
			mine = append(mine, l.Sent)
		case l.Patient.DOB == "":
			unknown++
		}
	}
	pauses, err := docs[book.Pause](q.Query(ctx, "SELECT doc FROM privacy.pauses WHERE agency_id = $1 AND dob = $2", r.AgencyID, r.Patient.DOB))
	if err != nil {
		return book.List{}, err
	}
	before := []string{}
	given, err := q.Query(ctx, "SELECT g.given_on, r.doc->'patient' FROM privacy.lists_given g JOIN privacy.requests r USING (agency_id, request_id) WHERE g.agency_id = $1 AND g.dob = $2 AND g.request_id <> $3", r.AgencyID, r.Patient.DOB, r.RequestID)
	if err != nil {
		return book.List{}, err
	}
	for given.Next() {
		var on string
		var b []byte
		var p book.Patient
		if err := errors.Join(given.Scan(&on, &b), json.Unmarshal(b, &p)); err != nil {
			given.Close()
			return book.List{}, err
		}
		if p.Same(r.Patient) {
			before = append(before, on)
		}
	}
	if err := given.Err(); err != nil {
		return book.List{}, err
	}
	l := book.MakeList(r, mine, pauses, before, today)
	switch {
	case unknown == 1:
		l.Staff = append(l.Staff, "1 record went out for a trip this program does not know, so nobody can say whose it was. Load that trip first.")
	case unknown > 1:
		l.Staff = append(l.Staff, fmt.Sprintf("%d records went out for trips this program does not know, so nobody can say whose they were. Load those trips first.", unknown))
	}
	return l, nil
}

// AddPause takes an official's request to leave something off a list.
func (s *Store) AddPause(ctx context.Context, p *book.Pause) error {
	a, err := s.Agency(ctx, p.AgencyID)
	if err != nil {
		return err
	}
	if err := p.Check(s.Today(a)); err != nil {
		return err
	}
	p.PauseID = ID("P")
	b, _ := json.Marshal(p)
	_, err = s.DB.Exec(ctx, "INSERT INTO privacy.pauses VALUES ($1,$2,$3,$4)", p.AgencyID, p.PauseID, p.Patient.DOB, b)
	return err
}

// Pauses gives an agency's.
func (s *Store) Pauses(ctx context.Context, agency string) ([]book.Pause, error) {
	return docs[book.Pause](s.DB.Query(ctx, "SELECT doc FROM privacy.pauses WHERE agency_id = $1 ORDER BY doc->>'until' DESC", agency))
}

// May answers another part that is about to send a record.
func (s *Store) May(ctx context.Context, x book.Ask) (book.Answer, error) {
	a, err := s.Agency(ctx, x.AgencyID)
	if err != nil {
		return book.Answer{}, err
	}
	if x.TripID != "" {
		t, err := s.Trip(ctx, x.AgencyID, x.TripID)
		var none book.Refusal
		if err != nil && !errors.As(err, &none) {
			return book.Answer{}, err
		}
		if err == nil {
			x.Patient = t.Patient
		}
	}
	if x.Patient.DOB == "" {
		return book.Answer{Go: "ask", Why: []string{"This program does not know whose trip that is, so it cannot say whether the patient asked for a limit."}, Along: []string{}}, nil
	}
	list, err := s.Requests(ctx, x.AgencyID, x.Patient.DOB)
	if err != nil {
		return book.Answer{}, err
	}
	return book.May(x, list, a.State, s.Today(a)), nil
}

// Did gives an agency's own log, the newest first.
func (s *Store) Did(ctx context.Context, agency string) ([]map[string]any, error) {
	return docs[map[string]any](s.DB.Query(ctx, "SELECT jsonb_build_object('at', at, 'by', by, 'what', what) FROM privacy.did WHERE agency_id = $1 ORDER BY seq DESC LIMIT 200", agency))
}
