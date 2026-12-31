// Package server is the crew app's server. It takes what the phones send,
// keeps every word of it, passes trip steps on to dispatch in order, and
// gives a dispatcher one screen for what crews report.
package server

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

type Server struct {
	DB         *pgxpool.Pool
	Dispatch   *Dispatch
	Now        func() time.Time
	ChartURL   string // the charting part, for opening a trip's chart
	Sample     bool   // made-up people: everyone's PIN is SamplePIN
	ProgramKey string // lets another program read the vehicle log
	Kick       chan struct{}
	Access     *Access    // the shared sign-in part, if there is one
	Protocols  *Protocols // the medical director's book, if there is one
	Safety     *Program   // takes reports of injuries of the crews
	Incidents  *Program   // takes reports of everything else that went wrong

	mu    sync.Mutex
	view  map[string]*view // agency_id -> what dispatch last said
	tries map[string][]time.Time
	files map[string]asset
	tick  sync.Mutex

	allowed map[string]allowed
	books   map[string]bookSeen // agency_id -> the newest book
}

const SamplePIN = "246810"

// view is the newest picture of one agency.
type view struct {
	Agency Agency
	Setup  Setup
	Days   map[string]Board // date -> board
	At     time.Time        // when dispatch last answered
	OK     bool

	Care   Care
	careAt time.Time

	loc     *time.Location
	asked   map[string]time.Time
	setupAt time.Time
}

func New(ctx context.Context, db *pgxpool.Pool, d *Dispatch) (*Server, error) {
	if _, err := db.Exec(ctx, schema); err != nil {
		return nil, fmt.Errorf("set up the crew tables: %w", err)
	}
	if d.HTTP == nil {
		d.HTTP = &http.Client{}
	}
	s := &Server{DB: db, Dispatch: d, Now: time.Now, view: map[string]*view{}, tries: map[string][]time.Time{}, allowed: map[string]allowed{}, books: map[string]bookSeen{}, Kick: make(chan struct{}, 1)}
	rows, err := db.Query(ctx, `SELECT agency_id, what, body, at FROM crew.seen`)
	if err != nil {
		return nil, err
	}
	var id, what string
	var body []byte
	var when time.Time
	_, err = pgx.ForEachRow(rows, []any{&id, &what, &body, &when}, func() error {
		v := s.agency(id)
		switch {
		case what == "agency":
			return json.Unmarshal(body, &v.Agency)
		case what == "setup":
			return json.Unmarshal(body, &v.Setup)
		case what == "care":
			return json.Unmarshal(body, &v.Care)
		}
		var b Board
		if err := json.Unmarshal(body, &b); err != nil {
			return err
		}
		v.Days[what] = b
		if when.After(v.At) {
			v.At = when
		}
		return nil
	})
	return s, err
}

func (s *Server) agency(id string) *view {
	v := s.view[id]
	if v == nil {
		v = &view{Days: map[string]Board{}, asked: map[string]time.Time{}, loc: time.UTC}
		s.view[id] = v
	}
	if v.Agency.Timezone != "" {
		if l, err := time.LoadLocation(v.Agency.Timezone); err == nil {
			v.loc = l
		}
	}
	return v
}

func (s *Server) look(id string) view {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := *s.agency(id)
	v.Days = map[string]Board{}
	for k, b := range s.view[id].Days {
		v.Days[k] = b
	}
	return v
}

// Refresh asks dispatch what is going on: today and tomorrow often, the coming
// week and the lists of people and places now and then.
func (s *Server) Refresh(ctx context.Context) error {
	list, err := s.Dispatch.Agencies(ctx)
	if err != nil {
		s.mu.Lock()
		for _, v := range s.view {
			v.OK = false
		}
		s.mu.Unlock()
		return err
	}
	now := s.Now()
	for _, a := range list {
		s.mu.Lock()
		v := s.agency(a.AgencyID)
		v.Agency = a
		v = s.agency(a.AgencyID)
		loc, asked, setupAt := v.loc, v.asked, v.setupAt
		s.mu.Unlock()
		keep := map[string]any{}
		if now.Sub(setupAt) > time.Minute || now.Before(setupAt) {
			var st Setup
			if err := s.Dispatch.call(ctx, "GET", at(a.AgencyID, "/setup?patients=no"), "", nil, &st); err != nil {
				return err
			}
			keep["agency"], keep["setup"] = a, st
			s.mu.Lock()
			v.Setup, v.setupAt = st, now
			s.mu.Unlock()
		}
		today := now.In(loc)
		for n := range 8 {
			date := time.Date(today.Year(), today.Month(), today.Day()+n, 12, 0, 0, 0, loc).Format(time.DateOnly)
			wait := []time.Duration{0, time.Minute}[min(n, 1)]
			if n > 1 {
				wait = 10 * time.Minute
			}
			s.mu.Lock()
			last := asked[date]
			s.mu.Unlock()
			if !last.IsZero() && now.Sub(last) < wait && !now.Before(last) {
				continue
			}
			var b Board
			if err := s.Dispatch.call(ctx, "GET", at(a.AgencyID, "/board?date="+date), "", nil, &b); err != nil {
				return err
			}
			if n > 1 {
				b.Trips = nil // later days are only for shifts
			}
			keep[date] = b
			s.mu.Lock()
			v.Days[date], asked[date] = b, now
			s.mu.Unlock()
		}
		s.mu.Lock()
		v.At, v.OK = now, true
		first := today.AddDate(0, 0, -1).Format(time.DateOnly)
		for d := range v.Days {
			if d < first {
				delete(v.Days, d)
				delete(asked, d)
			}
		}
		s.mu.Unlock()
		for what, x := range keep {
			b, err := json.Marshal(x)
			if err != nil {
				return err
			}
			if _, err := s.DB.Exec(ctx, `INSERT INTO crew.seen VALUES ($1,$2,$3,$4) ON CONFLICT (agency_id, what) DO UPDATE SET body=excluded.body, at=excluded.at`, a.AgencyID, what, b, now); err != nil {
				return err
			}
		}
		if _, err := s.DB.Exec(ctx, `DELETE FROM crew.seen WHERE agency_id=$1 AND what ~ '^\d' AND what < $2`, a.AgencyID, first); err != nil {
			return err
		}
	}
	return nil
}

// Tick does everything that happens without anyone pressing a button.
func (s *Server) Tick(ctx context.Context) error {
	s.tick.Lock()
	defer s.tick.Unlock()
	fresh := s.Refresh(ctx)
	var errs []error
	for _, id := range s.agencies() {
		if fresh == nil {
			errs = append(errs, s.relay(ctx, id))
		}
		errs = append(errs, s.watch(ctx, id), s.relayReads(ctx, id), s.refreshBook(ctx, id), s.relayReports(ctx, id), s.refreshCare(ctx, id))
	}
	return errors.Join(append(errs, fresh, s.tellAccess(ctx))...)
}

func (s *Server) agencies() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for id := range s.view {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func (s *Server) kick() {
	select {
	case s.Kick <- struct{}{}:
	default:
	}
}

// Run keeps ticking until the program ends.
func (s *Server) Run(ctx context.Context, every time.Duration, fail func(error)) {
	for {
		if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
			fail(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.Kick:
		case <-time.After(every):
		}
	}
}

// Person is whoever is signed in.
type Person struct {
	AgencyID string `json:"agency_id"`
	StaffID  string `json:"staff_id"`
	Name     string `json:"name"`
	Role     string `json:"role"` // crew, dispatcher
	Cert     string `json:"cert,omitempty"`
}

// person looks someone up in dispatch's list, so a person taken off that list
// can no longer sign in or send anything.
func (s *Server) person(agency, staff string) *Person {
	v := s.look(agency)
	for _, x := range v.Setup.Staff {
		if x.ID == staff {
			if x.Kind == "dispatcher" {
				return &Person{agency, staff, x.Name, "dispatcher", ""}
			}
			return &Person{agency, staff, x.Name, "crew", x.Kind}
		}
	}
	return nil
}

func (s *Server) find(staff string) *Person {
	for _, id := range s.agencies() {
		if p := s.person(id, staff); p != nil {
			return p
		}
	}
	return nil
}

var pinRounds = 210_000

func hashPIN(pin string, salt []byte) []byte {
	h, err := pbkdf2.Key(sha256.New, pin, salt, pinRounds, 32)
	if err != nil {
		panic(err)
	}
	return h
}

func digest(b string) string {
	h := sha256.Sum256([]byte(b))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

var pinRE = regexp.MustCompile(`^\d{6,12}$`)

// SetPIN gives someone a new PIN and signs their phones out.
func (s *Server) SetPIN(ctx context.Context, staff, pin string) error {
	p := s.find(staff)
	if p == nil {
		return fmt.Errorf("dispatch has no active staff member %q", staff)
	}
	if !pinRE.MatchString(pin) {
		return errors.New("a PIN is 6 to 12 digits")
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO crew.pins VALUES ($1,$2,$3,$4) ON CONFLICT (staff_id) DO UPDATE SET salt=excluded.salt, hash=excluded.hash`, staff, p.AgencyID, salt, hashPIN(pin, salt)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM crew.sessions WHERE staff_id=$1`, staff)
		return err
	})
}

const sessionLength = 30 * 24 * time.Hour

// signIn checks a PIN. A nil person means it did not match.
func (s *Server) signIn(ctx context.Context, staff, pin, phone string) (string, *Person, error) {
	var salt, want []byte
	err := s.DB.QueryRow(ctx, `SELECT salt, hash FROM crew.pins WHERE staff_id=$1`, staff).Scan(&salt, &want)
	ok := false
	switch {
	case err == nil:
		ok = subtle.ConstantTimeCompare(hashPIN(pin, salt), want) == 1
	case errors.Is(err, pgx.ErrNoRows):
		hashPIN(pin, make([]byte, 16)) // take as long as for a real person
		ok = s.Sample && pin == SamplePIN
	default:
		return "", nil, err
	}
	p := s.find(staff)
	if !ok || p == nil {
		return "", nil, nil
	}
	if ok, err := s.may(ctx, p); err != nil {
		return "", nil, problem{503, "sign_in_away", "The sign-in service does not answer. Try again in a minute."}
	} else if !ok {
		return "", nil, problem{403, "not_allowed", "You no longer have access. Ask your manager."}
	}
	raw := make([]byte, 32)
	rand.Read(raw)
	token := base64.RawURLEncoding.EncodeToString(raw)
	_, err = s.DB.Exec(ctx, `INSERT INTO crew.sessions VALUES ($1,$2,$3,$4,$5)`, digest(token), p.AgencyID, staff, phone, s.Now().Add(sessionLength))
	return token, p, err
}

func (s *Server) session(ctx context.Context, token string) (*Person, error) {
	var agency, staff string
	var ends time.Time
	now := s.Now()
	err := s.DB.QueryRow(ctx, `SELECT agency_id, staff_id, expires_at FROM crew.sessions WHERE token_hash=$1 AND expires_at>$2`, digest(token), now).Scan(&agency, &staff, &ends)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	p := s.person(agency, staff)
	if p == nil {
		return nil, nil
	}
	if ok, err := s.may(ctx, p); err != nil || !ok {
		return nil, err
	}
	// A phone or a dispatcher's screen in use is never signed out in the middle of a
	// shift: the 30 days start again each day it is used.
	if ends.Before(now.Add(sessionLength - 24*time.Hour)) {
		if _, err := s.DB.Exec(ctx, `UPDATE crew.sessions SET expires_at=$2 WHERE token_hash=$1`, digest(token), now.Add(sessionLength)); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// item puts something in front of a dispatcher, once.
func (s *Server) item(ctx context.Context, tx pgx.Tx, i Item) error {
	d, err := json.Marshal(i.Detail)
	if err != nil {
		return err
	}
	if i.Detail == nil {
		d = []byte("{}")
	}
	_, err = tx.Exec(ctx, `INSERT INTO crew.items (agency_id, kind, key, urgent, staff_id, shift_id, vehicle_id, trip_id, message, detail, opened_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT (agency_id, kind, key) DO NOTHING`, i.AgencyID, i.Kind, i.Key, i.Urgent, i.StaffID, i.ShiftID, i.VehicleID, i.TripID, i.Message, d, s.Now())
	return err
}

// text writes down a text or push message that would go to someone's phone.
// This program has no code that can send one. The words never name a patient,
// because they would show on a locked screen.
func (s *Server) text(ctx context.Context, tx pgx.Tx, agency, staff, words string) error {
	_, err := tx.Exec(ctx, `INSERT INTO crew.outbox (agency_id, to_staff, at, text) VALUES ($1,$2,$3,$4)`, agency, staff, s.Now(), words)
	return err
}

func (s *Server) name(agency, staff string) string {
	if p := s.person(agency, staff); p != nil {
		return p.Name
	}
	return staff
}

// unit finds a shift in what dispatch has told us, newest news first.
func (v *view) unit(shift string) *Unit {
	for _, d := range v.dates() {
		b := v.Days[d]
		for i := range b.Units {
			if b.Units[i].ShiftID == shift {
				return &b.Units[i]
			}
		}
	}
	return nil
}

func (u *Unit) has(staff string) bool {
	return slices.ContainsFunc(u.Crew, func(m Member) bool { return m.StaffID == staff })
}

func (v *view) trip(id string) *Trip {
	for _, d := range v.dates() {
		b := v.Days[d]
		for i := range b.Trips {
			if b.Trips[i].TripID == id {
				return &b.Trips[i]
			}
		}
	}
	return nil
}

// dates lists the days we know, today first and past days last, because a past
// day is no longer asked about.
func (v *view) dates() []string {
	today := v.At.In(v.loc).Format(time.DateOnly)
	var ahead, past []string
	for d := range v.Days {
		if d >= today {
			ahead = append(ahead, d)
		} else {
			past = append(past, d)
		}
	}
	slices.Sort(ahead)
	slices.Sort(past)
	slices.Reverse(past)
	return append(ahead, past...)
}

func (v *view) place(id string) (lat, lon float64, ok bool) {
	for _, p := range v.Setup.Places {
		if p.ID == id {
			return p.Lat, p.Lon, true
		}
	}
	return 0, 0, false
}

func plural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, strings.TrimSuffix(one, "s"))
}
