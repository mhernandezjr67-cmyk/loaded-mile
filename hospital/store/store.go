// Package store keeps hospitals, trips and messages in PostgreSQL.
package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/hospital/hl7"
	"loadedmile/hospital/match"
	"loadedmile/hospital/visit"
)

//go:embed schema.sql
var schema string

const (
	// Hold is how long a message that fits none of our trips is kept, sealed. A chart may
	// be finished a day or two after the ride; longer than that nobody needs a stranger.
	Hold = 4 * 24 * time.Hour
	// Keep is how long the messages about our own patients stay after the newest one.
	// Hospitals put insurance right for months. What was learned stays with the trip.
	Keep = 180 * 24 * time.Hour
	// Ask is how long the messages about a possible patient of ours wait for a person.
	Ask = 30 * 24 * time.Hour
	// GiveUp is after how many days without a sign a person hears that a hospital says nothing.
	GiveUp = 7
)

// Store is the database.
type Store struct {
	DB   *pgxpool.Pool
	Now  func() time.Time
	Zone *time.Location
	seal *Seal
}

// Problem is an answer to a request that can not be done, and why.
type Problem struct {
	Status     int
	Code, Text string
}

func (p Problem) Error() string { return p.Text }

var (
	errNoHospital = Problem{404, "no_hospital", "There is no such hospital here."}
	errNoTrip     = Problem{404, "no_trip", "There is no such trip here."}
)

func refuse(text string, args ...any) Problem {
	return Problem{400, "refused", fmt.Sprintf(text, args...)}
}

// Open connects and makes the tables.
func Open(ctx context.Context, dsn string, seal *Seal) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = max(cfg.MaxConns, 8)
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203188);\n"+schema+"\nCOMMIT;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("making the tables: %w", err)
	}
	check := seal.mark("check", "check")
	var have []byte
	if _, err = db.Exec(ctx, "INSERT INTO hospital.meta (key_check) VALUES ($1) ON CONFLICT DO NOTHING", check); err == nil {
		err = db.QueryRow(ctx, "SELECT key_check FROM hospital.meta").Scan(&have)
	}
	if err == nil && !hmac.Equal(have, check) {
		err = errors.New("the key is not the one this database was sealed with. Put the old key file back")
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	zone, err := time.LoadLocation("America/Chicago")
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{DB: db, Now: time.Now, Zone: zone, seal: seal}, nil
}

func (s *Store) Close() { s.DB.Close() }

// Today is the day it is in Texas.
func (s *Store) Today() string { return s.Now().In(s.Zone).Format(visit.Day) }

type reader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// job is one change at one hospital, alone.
type job struct {
	ctx context.Context
	s   *Store
	tx  pgx.Tx
	h   *visit.Hospital
	by  string
	new int // answers given
}

func (s *Store) change(ctx context.Context, hospital, by string, do func(*job) error) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // after a commit this does nothing
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('hospital ' || $1, 0))", hospital); err != nil {
		return err
	}
	h, _, err := one(ctx, tx, hospital)
	if errors.Is(err, errNoHospital) {
		h = &visit.Hospital{HospitalID: hospital}
	} else if err != nil {
		return err
	}
	if err := do(&job{ctx: ctx, s: s, tx: tx, h: h, by: by}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (j *job) log(agency, about, what string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = j.tx.Exec(j.ctx, "INSERT INTO hospital.log (agency_id, about, what, detail, by, at) VALUES ($1, $2, $3, $4, $5, $6)", agency, about, what, b, j.by, j.s.Now())
	return err
}

func one(ctx context.Context, db reader, id string) (*visit.Hospital, int, error) {
	var b []byte
	var v int
	err := db.QueryRow(ctx, "SELECT body, version FROM hospital.hospital WHERE hospital_id = $1", id).Scan(&b, &v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, errNoHospital
	}
	if err != nil {
		return nil, 0, err
	}
	h := &visit.Hospital{}
	return h, v, json.Unmarshal(b, h)
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	var p, q any
	return json.Unmarshal(x, &p) == nil && json.Unmarshal(y, &q) == nil && reflect.DeepEqual(p, q)
}

// SaveHospital keeps how a hospital sends. version is the one the change was made from, 0
// for a new one. Every trip at the hospital is looked at again.
func (s *Store) SaveHospital(ctx context.Context, h *visit.Hospital, version int, by string) error {
	h.HospitalID, h.Name = strings.TrimSpace(h.HospitalID), strings.TrimSpace(h.Name)
	if h.HospitalID == "" || h.Name == "" || len(h.HospitalID) > 100 {
		return refuse("A hospital needs a hospital_id and a name.")
	}
	if h.Zone != "" {
		if _, err := time.LoadLocation(h.Zone); err != nil || h.Zone == "Local" {
			return refuse("There is no time zone %q. Write it as America/Chicago.", h.Zone)
		}
	}
	if !slices.Contains([]string{"", "PV1-19", "PID-18"}, h.VisitNumber) {
		return refuse("visit_number_in has to be PV1-19 or PID-18.")
	}
	if !slices.Contains([]string{"", "IN1-49", "IN1-36", "IN1-2"}, h.MemberID) {
		return refuse("member_id_in has to be IN1-49, IN1-36 or IN1-2.")
	}
	if h.Quiet < 0 || h.Quiet > 24*30 {
		return refuse("quiet_hours has to be between 0 and 720.")
	}
	for i, x := range h.Senders {
		h.Senders[i] = strings.ToUpper(strings.TrimSpace(x))
		if h.Senders[i] == "" {
			return refuse("A sender is empty.")
		}
	}
	for i, x := range h.Observation {
		h.Observation[i] = strings.ToUpper(strings.TrimSpace(x))
	}
	up := map[string]visit.Plan{}
	for code, p := range h.Plans {
		if !slices.Contains(visit.Kinds, p.Kind) || strings.TrimSpace(p.Name) == "" {
			return refuse("The plan %s needs a payer_name, and a kind from this list: %s.", code, strings.Join(visit.Kinds, ", "))
		}
		up[strings.ToUpper(strings.TrimSpace(code))] = p
	}
	if h.Plans != nil {
		h.Plans = up
	}
	if f := h.FHIR; f != nil {
		u, err := url.Parse(f.URL)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost")) {
			return refuse("The address for questions has to begin with https://.")
		}
		f.URL = strings.TrimRight(f.URL, "/")
		if f.ClientID == "" {
			return refuse("The hospital gives a client_id for questions. It is missing.")
		}
	}
	return s.change(ctx, h.HospitalID, by, func(j *job) error {
		_, have, err := one(ctx, j.tx, h.HospitalID)
		if err != nil && !errors.Is(err, errNoHospital) {
			return err
		}
		if have != version {
			return Problem{409, "changed_meanwhile", "Somebody changed this hospital meanwhile. Look at it again."}
		}
		all, err := hospitals(ctx, j.tx)
		if err != nil {
			return err
		}
		for _, o := range all {
			for _, x := range h.Senders {
				if o.HospitalID != h.HospitalID && slices.Contains(o.Senders, x) {
					return Problem{409, "sender_taken", fmt.Sprintf("%s sends as %s already.", o.Name, x)}
				}
			}
		}
		b, err := json.Marshal(h)
		if err != nil {
			return err
		}
		if _, err := j.tx.Exec(ctx, "INSERT INTO hospital.hospital VALUES ($1, $2, $3) ON CONFLICT (hospital_id) DO UPDATE SET version = $2, body = $3", h.HospitalID, version+1, b); err != nil {
			return err
		}
		j.h = h
		return j.log("", h.HospitalID, "hospital_saved", h)
	})
}

func hospitals(ctx context.Context, db reader) ([]visit.Hospital, error) {
	rows, err := db.Query(ctx, "SELECT body FROM hospital.hospital ORDER BY body->>'name', hospital_id")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (h visit.Hospital, err error) {
		var b []byte
		if err = r.Scan(&b); err == nil {
			err = json.Unmarshal(b, &h)
		}
		return h, err
	})
}

// Whose says which hospital a message is from, by its first line.
func (s *Store) Whose(ctx context.Context, m *hl7.Message) (*visit.Hospital, string, error) {
	h := m.Head(time.UTC)
	place, both := strings.ToUpper(h.FromPlace), strings.ToUpper(h.FromApp+"|"+h.FromPlace)
	all, err := hospitals(ctx, s.DB)
	if err != nil {
		return nil, both, err
	}
	for _, x := range []string{both, place} {
		for i := range all {
			if x != "" && slices.Contains(all[i].Senders, x) {
				return &all[i], both, nil
			}
		}
	}
	return nil, both, nil
}

type writer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// count adds to the day's numbers of a hospital.
func (s *Store) count(ctx context.Context, db writer, hospital, what, note string, n int64) error {
	_, err := db.Exec(ctx, `INSERT INTO hospital.count VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (hospital_id, on_day, what)
		DO UPDATE SET n = hospital.count.n + $4, last_at = $5, note = $6`, hospital, s.Today(), what, n, s.Now(), note)
	return err
}

// sealed is a message as the database keeps it.
type sealed struct {
	id                                        int64
	mrn, visit, oldMRN, oldVisit, last, birth []byte
	body                                      []byte
}

func (s *Store) pack(h string, e *visit.Event) (*sealed, error) {
	b, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	x := &sealed{mrn: s.seal.mark("mrn", e.MRN), visit: s.seal.mark("visit", e.Visit), oldMRN: s.seal.mark("mrn", e.OldMRN), oldVisit: s.seal.mark("visit", e.OldVisit), body: s.seal.close(b, h)}
	if !e.Person.Unnamed() {
		x.last = s.seal.mark("last", visit.LastKey(e.Person.Last))
	}
	if e.Person.DOB != hl7.Null {
		x.birth = s.seal.mark("birth", e.Person.DOB)
	}
	return x, nil
}

// Took is what became of a message.
type Took struct {
	What  string `json:"what"` // kept, again, not_used, test, bad or unknown_sender
	Why   string `json:"why,omitempty"`
	Trips int    `json:"trips"` // how many trips learned something
}

// Message takes one HL7 message in. The error is only for a fault here, after which the
// sender should send it again; what is wrong with a message is in Took.
func (s *Store) Message(ctx context.Context, h *visit.Hospital, m *hl7.Message) (Took, error) {
	e, err := visit.From(m, h)
	var skip visit.Skip
	var bad visit.Bad
	switch {
	case errors.As(err, &skip):
		t := Took{What: "not_used", Why: string(skip)}
		if skip != visit.NotAboutVisits {
			t.What = "test"
		}
		return t, s.count(ctx, s.DB, h.HospitalID, t.What, "", 1)
	case errors.As(err, &bad):
		return Took{What: "bad", Why: string(bad)}, s.count(ctx, s.DB, h.HospitalID, "bad", string(bad), 1)
	case err != nil:
		return Took{}, err
	}
	return s.Take(ctx, h.HospitalID, []*visit.Event{e}, "the hospital")
}

// Take keeps events and looks at every trip they may be about.
func (s *Store) Take(ctx context.Context, hospital string, es []*visit.Event, by string) (Took, error) {
	t := Took{What: "again"}
	err := s.change(ctx, hospital, by, func(j *job) error {
		t = Took{What: "again"}
		for _, e := range es {
			x, err := s.pack(hospital, e)
			if err != nil {
				return err
			}
			twin := s.seal.mark("twin", e.Type+"\x00"+e.Control+"\x00"+e.Sent.UTC().Format(time.RFC3339Nano))
			if e.Control == "" { // no number: only the same content is the same message
				b, _ := json.Marshal(e)
				h := sha256.Sum256(b)
				twin = s.seal.mark("twin", string(h[:]))
			}
			tag, err := j.tx.Exec(ctx, `INSERT INTO hospital.event (hospital_id, twin, mrn, visit, old_mrn, old_visit, last_name, birth, got_at, keep_until, body, nameless, sent_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) ON CONFLICT DO NOTHING`,
				hospital, twin, x.mrn, x.visit, x.oldMRN, x.oldVisit, x.last, x.birth, s.Now(), s.Now().Add(Hold), x.body, e.Person.Unnamed(), e.Sent)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			t.What = "kept"
			rows, err := j.tx.Query(ctx, `SELECT agency_id, trip_id FROM hospital.trip WHERE hospital_id = $1 AND state <> 'cancelled' AND (
				tied_mrn = ANY($2) OR tied_visit = ANY($3)
				OR on_day BETWEEN $4::date - 60 AND $4::date + 60 AND (mrn = ANY($2) OR visit = ANY($3) OR last_name = $5 OR birth = $6)
				OR on_day BETWEEN $4::date - 60 AND $4::date + 60 AND EXISTS (SELECT 1 FROM hospital.event e WHERE e.hospital_id = $1 AND e.visit = ANY($3) AND (e.last_name = trip.last_name OR e.birth = trip.birth)))
				UNION SELECT agency_id, trip_id FROM hospital.trip WHERE hospital_id = $1 AND $7 AND nameless_at BETWEEN $8::timestamptz - interval '2 hours' AND $8::timestamptz + interval '2 hours'
				ORDER BY 1, 2`, hospital, some(x.mrn, x.oldMRN), some(x.visit, x.oldVisit), e.Sent.In(s.Zone).Format(visit.Day), x.last, x.birth, e.Person.Unnamed(), e.Sent)
			if err != nil {
				return err
			}
			keys, err := pgx.CollectRows(rows, pgx.RowToStructByPos[key])
			if err != nil {
				return err
			}
			for _, k := range keys {
				changed, err := j.refresh(k)
				if err != nil {
					return err
				}
				if changed {
					t.Trips++
				}
			}
		}
		return s.count(ctx, j.tx, hospital, t.What, "", 1)
	})
	return t, err
}

type key struct{ Agency, Trip string }

func some(l ...[]byte) [][]byte {
	out := [][]byte{}
	for _, b := range l {
		if b != nil {
			out = append(out, b)
		}
	}
	return out
}

// row is a trip as the database keeps it.
type row struct {
	match.Trip
	State    string
	TiedBy   string
	Decided  []Decision
	Answer   *Answer
	tiedMRN  []byte
	tiedVis  []byte
	marks    sealed
	nameless *time.Time
	AskedAt  *time.Time
}

// Decision is what a person said about one visit.
type Decision struct {
	Key string `json:"key"`
	Yes bool   `json:"yes"`
}

const rowFields = "body, state, tied_by, ids, answer, tied_mrn, tied_visit, last_name, birth, mrn, visit, asked_at, nameless_at"

func scanRow(r pgx.CollectableRow) (*row, error) {
	x := &row{}
	var body, ids, ans []byte
	if err := r.Scan(&body, &x.State, &x.TiedBy, &ids, &ans, &x.tiedMRN, &x.tiedVis, &x.marks.last, &x.marks.birth, &x.marks.mrn, &x.marks.visit, &x.AskedAt, &x.nameless); err != nil {
		return nil, err
	}
	err := errors.Join(json.Unmarshal(body, &x.Trip), json.Unmarshal(ids, &x.Decided))
	if ans != nil {
		x.Answer = &Answer{}
		err = errors.Join(err, json.Unmarshal(ans, x.Answer))
	}
	return x, err
}

func trip(ctx context.Context, db reader, k key) (*row, error) {
	rows, err := db.Query(ctx, "SELECT "+rowFields+" FROM hospital.trip WHERE agency_id = $1 AND trip_id = $2", k.Agency, k.Trip)
	if err != nil {
		return nil, err
	}
	x, err := pgx.CollectExactlyOneRow(rows, scanRow)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoTrip
	}
	return x, err
}

// gather opens every message that may be about a trip, and those of the same patients and
// visits.
func (s *Store) gather(ctx context.Context, db reader, r *row) ([]*visit.Event, error) {
	seen := map[int64]sealed{}
	mrns, visits := map[string]bool{}, map[string]bool{}
	read := func(where string, args ...any) error {
		rows, err := db.Query(ctx, "SELECT event_id, mrn, visit, old_mrn, old_visit, last_name, birth, body FROM hospital.event WHERE hospital_id = $1 AND ("+where+")", append([]any{r.HospitalID}, args...)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x sealed
			if err := rows.Scan(&x.id, &x.mrn, &x.visit, &x.oldMRN, &x.oldVisit, &x.last, &x.birth, &x.body); err != nil {
				return err
			}
			seen[x.id] = x
			for _, m := range some(x.mrn, x.oldMRN) {
				mrns[string(m)] = true
			}
			for _, v := range some(x.visit, x.oldVisit) {
				visits[string(v)] = true
			}
		}
		return rows.Err()
	}
	m := &r.marks
	if err := read("last_name = $2 OR birth = $3 OR mrn = ANY($4) OR visit = ANY($5)", m.last, m.birth, some(m.mrn, r.tiedMRN), some(m.visit, r.tiedVis)); err != nil {
		return nil, err
	}
	if r.nameless != nil {
		if err := read("nameless AND sent_at BETWEEN $2::timestamptz - interval '2 hours' AND $2::timestamptz + interval '2 hours'", *r.nameless); err != nil {
			return nil, err
		}
	}
	list := func(m map[string]bool) [][]byte {
		out := make([][]byte, 0, len(m))
		for k := range m {
			out = append(out, []byte(k))
		}
		return out
	}
	for range 8 { // a merge leads to other numbers, and they to others
		n := len(mrns) + len(visits)
		if n == 0 {
			break
		}
		a, b := list(mrns), list(visits)
		if err := read("mrn = ANY($2) OR visit = ANY($3) OR old_mrn = ANY($2) OR old_visit = ANY($3)", a, b); err != nil {
			return nil, err
		}
		if len(mrns)+len(visits) == n {
			break
		}
	}
	ids := make([]int64, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]*visit.Event, 0, len(ids))
	for _, id := range ids {
		b, err := s.seal.open(seen[id].body, r.HospitalID)
		if err != nil {
			return nil, fmt.Errorf("message %d can not be opened: %w", id, err)
		}
		e := &visit.Event{}
		if err := json.Unmarshal(b, e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func (s *Store) keyOf(number string) string { return hex.EncodeToString(s.seal.mark("visit", number)) }

func (s *Store) is(v *visit.Visit, key string) bool {
	return slices.ContainsFunc(v.Keys, func(n string) bool { return s.keyOf(n) == key })
}

// pick says which visit a trip is tied to now, or which ones a person should look at.
func (s *Store) pick(r *row, h *visit.Hospital, es []*visit.Event) (*match.Fit, []match.Fit, string) {
	zone := h.Place()
	vs := visit.All(r.HospitalID, zone, es)
	left := []*visit.Visit{}
	for _, v := range vs {
		no := false
		for _, d := range r.Decided {
			if s.is(v, d.Key) {
				if d.Yes && v.Status != "cancelled" {
					f := match.Look(&r.Trip, v, zone)
					return &f, nil, "person"
				}
				no = no || !d.Yes
			}
		}
		if !no {
			left = append(left, v)
		}
	}
	if r.TiedBy == "rules" && r.tiedVis != nil {
		// What was sure stays, even when another visit now fits as well.
		for _, v := range left {
			if s.is(v, hex.EncodeToString(r.tiedVis)) {
				if f := match.Look(&r.Trip, v, zone); f.Level == match.Sure {
					return &f, nil, "rules"
				}
			}
		}
	}
	f, l := match.Choose(&r.Trip, left, zone)
	return f, l, "rules"
}

// refresh works out again what the hospital says about one trip.
func (j *job) refresh(k key) (changed bool, err error) {
	s := j.s
	// Another hospital's work may touch the trip when it was moved. One waits for the other.
	if _, err := j.tx.Exec(j.ctx, "SELECT 1 FROM hospital.trip WHERE agency_id = $1 AND trip_id = $2 FOR UPDATE", k.Agency, k.Trip); err != nil {
		return false, err
	}
	r, err := trip(j.ctx, j.tx, k)
	if err != nil || r.HospitalID != j.h.HospitalID {
		return false, err
	}
	was, wasState := r.Answer, r.State
	var f *match.Fit
	var maybe []match.Fit
	by := ""
	if r.State != "cancelled" {
		es, err := s.gather(j.ctx, j.tx, r)
		if err != nil {
			return false, err
		}
		f, maybe, by = s.pick(r, j.h, es)
	}
	var now *Answer
	var tiedMRN, tiedVis []byte
	switch {
	case f != nil:
		r.State = "tied"
		now = answer(r, j.h, f, by, s)
		tiedMRN, tiedVis = s.seal.mark("mrn", f.Visit.MRN), s.seal.mark("visit", f.Visit.Number)
		vis, mrns := [][]byte{tiedVis}, some(tiedMRN)
		for _, n := range f.Visit.Keys {
			vis = append(vis, s.seal.mark("visit", n))
		}
		// These messages are about our own patient. The rest of the patient's messages, about
		// other visits, still go away.
		if _, err := j.tx.Exec(j.ctx, `UPDATE hospital.event SET keep_until = $4 WHERE hospital_id = $1 AND keep_until < $4::timestamptz - interval '1 day'
			AND (visit = ANY($2) OR old_visit = ANY($2) OR visit IS NULL AND mrn = ANY($3) OR old_mrn IS NOT NULL AND (mrn = ANY($3) OR old_mrn = ANY($3)))`,
			r.HospitalID, vis, mrns, s.Now().Add(Keep)); err != nil {
			return false, err
		}
	case r.State == "cancelled":
	case len(maybe) > 0:
		r.State = "asking"
		// They stay until a person had time to look.
		var vis [][]byte
		for _, f := range maybe {
			for _, n := range f.Visit.Keys {
				vis = append(vis, s.seal.mark("visit", n))
			}
		}
		if _, err := j.tx.Exec(j.ctx, "UPDATE hospital.event SET keep_until = $3 WHERE hospital_id = $1 AND visit = ANY($2) AND keep_until < $3::timestamptz - interval '1 day'",
			r.HospitalID, vis, s.Now().Add(Ask)); err != nil {
			return false, err
		}
	default:
		r.State = "waiting"
	}
	if f == nil {
		by = ""
		if was != nil && (was.Tied || r.State == "tied") {
			now = &Answer{AgencyID: r.AgencyID, TripID: r.TripID, HospitalID: r.HospitalID, HospitalName: j.h.Name, Why: "The visit this was tied to does not fit any more. What was said before does not count."}
			if r.State == "cancelled" {
				now.Why = "The trip was taken back."
			}
		} else {
			now = was
		}
	}
	if now != nil && (was == nil || !same(now.plain(), was.plain())) {
		changed = true
		now.Version = 1
		if was != nil {
			now.Version = was.Version + 1
		}
		now.At = s.Now().UTC().Format(time.RFC3339)
	} else {
		now = was
	}
	var b []byte
	if now != nil {
		if b, err = json.Marshal(now); err != nil {
			return false, err
		}
	}
	if _, err := j.tx.Exec(j.ctx, "UPDATE hospital.trip SET state = $3, tied_by = $4, tied_mrn = $5, tied_visit = $6, answer = $7 WHERE agency_id = $1 AND trip_id = $2",
		k.Agency, k.Trip, r.State, by, tiedMRN, tiedVis, b); err != nil {
		return false, err
	}
	if r.State != wasState {
		if err := j.log(k.Agency, k.Trip, r.State, map[string]any{"by": by, "candidates": len(maybe)}); err != nil {
			return false, err
		}
	}
	if !changed {
		return false, nil
	}
	j.new++
	// One at a time from here on, so that a reader who saw number 7 never misses number 6.
	if _, err := j.tx.Exec(j.ctx, "SELECT pg_advisory_xact_lock(7203189)"); err != nil {
		return false, err
	}
	_, err = j.tx.Exec(j.ctx, "INSERT INTO hospital.news SELECT coalesce(max(seq), 0) + 1, $1::text, $2::text, $3::timestamptz, $4::jsonb FROM hospital.news", k.Agency, k.Trip, s.Now(), b)
	return true, err
}
