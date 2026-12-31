package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/hospital/match"
	"loadedmile/hospital/visit"
)

// Answer is what the hospital says about the patient of one trip.
type Answer struct {
	AgencyID     string   `json:"agency_id"`
	TripID       string   `json:"trip_id"`
	Version      int      `json:"version"`
	At           string   `json:"at"`
	HospitalID   string   `json:"hospital_id"`
	HospitalName string   `json:"hospital_name"`
	Tied         bool     `json:"tied"`
	By           string   `json:"tied_by"` // rules or person
	Why          string   `json:"why,omitempty"`
	Agrees       []string `json:"agrees"`
	Differs      []string `json:"differs"`

	VisitNumber    string            `json:"visit_number"`
	PatientNumber  string            `json:"patient_number"`
	Patient        *visit.Person     `json:"patient"`
	Status         string            `json:"status"`
	Arrived        string            `json:"arrived_at"`
	Left           string            `json:"left_at"`
	LeftTo         string            `json:"left_to"`
	Stays          []visit.Spell     `json:"stays"`
	InsuranceKnown bool              `json:"insurance_known"`
	Insurance      []visit.Card      `json:"insurance"`
	Guarantor      *visit.Guarantor  `json:"guarantor"`
	Accident       *visit.Accident   `json:"accident"`
	Diagnoses      []visit.Diagnosis `json:"diagnoses,omitempty"`

	ForCoverage   *Question `json:"for_coverage"`
	ForFacilities []Stay    `json:"for_facilities"`
}

// Question is the body for coverage's POST /eligibility.
type Question struct {
	AgencyID    string `json:"agency_id"`
	TripID      string `json:"trip_id"`
	Last        string `json:"last_name"`
	First       string `json:"first_name"`
	DOB         string `json:"birth_date"`
	Sex         string `json:"sex"`
	ServiceDate string `json:"service_date"`
	Payer       string `json:"payer_name"`
	Member      string `json:"member_id"`
	Others      []Card `json:"other_cards"`
}

// Card is one more insurance for coverage.
type Card struct {
	Payer  string `json:"payer_name"`
	Member string `json:"member_id"`
}

// Stay is a time as an inpatient, as facilities takes it.
type Stay struct {
	Kind       string `json:"kind"`
	FacilityID string `json:"facility_id"`
	From       string `json:"from"`
	To         string `json:"to"`
}

func (a *Answer) plain() Answer {
	b := *a
	b.Version, b.At = 0, ""
	return b
}

func answer(r *row, h *visit.Hospital, f *match.Fit, by string, s *Store) *Answer {
	v := f.Visit
	p := v.Person
	a := &Answer{AgencyID: r.AgencyID, TripID: r.TripID, HospitalID: r.HospitalID, HospitalName: h.Name, Tied: true, By: by, Agrees: f.Agrees, Differs: f.Differs,
		VisitNumber: v.Number, PatientNumber: v.MRN, Patient: &p, Status: v.Status, Arrived: v.Admit, Left: v.Discharge, LeftTo: v.LeftTo, Stays: v.Spells,
		InsuranceKnown: v.CardsAsked, Insurance: v.Cards, Accident: v.Accident, ForFacilities: []Stay{}}
	if h.Outcome {
		a.Diagnoses = v.Diagnoses
	}
	if strings.Contains(v.Number, "/") && strings.HasPrefix(v.Number, v.MRN) {
		a.VisitNumber = "" // the hospital does not number visits
	}
	// Who pays for the patient matters for a child only.
	if b, err := time.Parse(visit.Day, p.DOB); err == nil && v.Guarantor != nil {
		if on, err := time.Parse(visit.Day, r.Date); err == nil && b.AddDate(18, 0, 0).After(on) {
			a.Guarantor = v.Guarantor
		}
	}
	for _, x := range v.Spells {
		if x.Kind == "inpatient" {
			to := x.To
			a.ForFacilities = append(a.ForFacilities, Stay{"hospital_inpatient", r.HospitalID, x.From[:min(10, len(x.From))], to[:min(10, len(to))]})
		}
	}
	if !p.Unnamed() && p.DOB != "" {
		q := &Question{AgencyID: r.AgencyID, TripID: r.TripID, Last: p.Last, First: p.First, DOB: p.DOB, Sex: p.Sex, ServiceDate: r.Date, Others: []Card{}}
		n := 0
		for _, c := range v.Cards {
			if c.Kind == "none" {
				continue
			}
			if n == 0 {
				q.Payer, q.Member = c.Payer, c.Member
			} else {
				q.Others = append(q.Others, Card{c.Payer, c.Member})
			}
			n++
		}
		a.ForCoverage = q
	}
	return a
}

// Placed is what became of a trip that was sent.
type Placed struct {
	AgencyID string `json:"agency_id"`
	TripID   string `json:"trip_id"`
	State    string `json:"state"` // waiting, asking, tied, cancelled or old
}

func checkTrip(t *match.Trip) error {
	for _, x := range []*string{&t.AgencyID, &t.TripID, &t.HospitalID} {
		*x = strings.TrimSpace(*x)
		if *x == "" || len(*x) > 100 {
			return refuse("A trip needs agency_id, trip_id and hospital_id.")
		}
	}
	if t.Way != "to" && t.Way != "from" {
		return refuse("Trip %s: way has to be to or from.", t.TripID)
	}
	if t.Version < 1 {
		return refuse("Trip %s: version has to be 1 or more, and to grow with each change.", t.TripID)
	}
	d, err := time.Parse(visit.Day, t.Date)
	if err != nil || d.Year() < 2000 || d.Year() > 2100 {
		return refuse("Trip %s: service_date %q is not a date like 2026-12-30.", t.TripID, t.Date)
	}
	if t.At != "" {
		at, err := time.Parse(time.RFC3339, t.At)
		if err != nil {
			return refuse("Trip %s: at %q is not a time like 2026-12-30T14:20:00-06:00.", t.TripID, t.At)
		}
		if n := at.Sub(d); n < -36*time.Hour || n > 60*time.Hour {
			return refuse("Trip %s: at and service_date are days apart.", t.TripID)
		}
	}
	if t.Patient.DOB != "" {
		if _, err := time.Parse(visit.Day, t.Patient.DOB); err != nil {
			return refuse("Trip %s: birth_date %q is not a date like 1943-06-19.", t.TripID, t.Patient.DOB)
		}
	}
	return nil
}

// Trips takes trips in. An older version never replaces a newer one.
func (s *Store) Trips(ctx context.Context, ts []match.Trip, by string) ([]Placed, error) {
	for i := range ts {
		if err := checkTrip(&ts[i]); err != nil {
			return nil, err
		}
	}
	out := make([]Placed, 0, len(ts))
	for i := range ts {
		t := &ts[i]
		p := Placed{t.AgencyID, t.TripID, "old"}
		k := key{t.AgencyID, t.TripID}
		err := s.change(ctx, t.HospitalID, by, func(j *job) error {
			// The trip may be sent for another hospital now, while a message comes in at the old one.
			if _, err := j.tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('trip ' || $1 || ' ' || $2, 0))", t.AgencyID, t.TripID); err != nil {
				return err
			}
			was, err := trip(ctx, j.tx, k)
			if err != nil && !errors.Is(err, errNoTrip) {
				return err
			}
			if was != nil && was.Version >= t.Version {
				if was.Version == t.Version && !same(was.Trip, t) {
					return Problem{409, "same_version", fmt.Sprintf("Trip %s came before with version %d and says something else now. Give a change a higher version.", t.TripID, t.Version)}
				}
				p.State = "old"
				if was.Version == t.Version {
					p.State = was.State
				}
				return nil
			}
			b, err := json.Marshal(t)
			if err != nil {
				return err
			}
			m := s.seal
			var last []byte
			var nameless *time.Time
			if q := (visit.Person{Last: t.Patient.Last, First: t.Patient.First}); !q.Unnamed() {
				last = m.mark("last", visit.LastKey(t.Patient.Last))
			} else if at, err := time.Parse(time.RFC3339, t.At); err == nil && t.Way == "to" {
				nameless = &at
			}
			state := "waiting"
			if t.Cancelled {
				state = "cancelled"
			} else if was != nil && was.State != "cancelled" {
				state = was.State
			}
			up := strings.ToUpper
			if _, err := j.tx.Exec(ctx, `INSERT INTO hospital.trip (agency_id, trip_id, version, hospital_id, on_day, state, last_name, birth, mrn, visit, body, find, nameless_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) ON CONFLICT (agency_id, trip_id) DO UPDATE
				SET version = $3, hospital_id = $4, on_day = $5, state = $6, last_name = $7, birth = $8, mrn = $9, visit = $10, body = $11, find = $12, nameless_at = $13,
				ids = CASE WHEN hospital.trip.hospital_id = $4 THEN hospital.trip.ids ELSE '[]' END, asked_at = NULL`,
				t.AgencyID, t.TripID, t.Version, t.HospitalID, t.Date, state, last, m.mark("birth", t.Patient.DOB), m.mark("mrn", up(t.PatientNumber)), m.mark("visit", up(t.VisitNumber)), b,
				strings.ToLower(strings.Join([]string{t.TripID, t.Patient.Last, t.Patient.First, t.Patient.Last}, " ")), nameless); err != nil {
				return err
			}
			if _, err := j.refresh(k); err != nil {
				return err
			}
			return j.tx.QueryRow(ctx, "SELECT state FROM hospital.trip WHERE agency_id = $1 AND trip_id = $2", k.Agency, k.Trip).Scan(&p.State)
		})
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// Candidate is a visit a person may choose. It says no more about somebody who may be a
// stranger than is needed to choose.
type Candidate struct {
	Key     string   `json:"key"`
	Name    string   `json:"name"`
	DOB     string   `json:"birth_date"`
	Sex     string   `json:"sex"`
	Arrived string   `json:"arrived_at"`
	Left    string   `json:"left_at"`
	Agrees  []string `json:"agrees"`
	Differs []string `json:"differs"`
}

// Item is one trip on the screen.
type Item struct {
	Trip       match.Trip  `json:"trip"`
	Hospital   string      `json:"hospital_name"`
	State      string      `json:"state"`
	Quiet      string      `json:"quiet,omitempty"` // why nothing came
	Answer     *Answer     `json:"answer"`
	Candidates []Candidate `json:"candidates,omitempty"`
	Log        []Entry     `json:"log,omitempty"`
}

// Entry is one line of what happened.
type Entry struct {
	What   string          `json:"what"`
	Detail json.RawMessage `json:"detail"`
	By     string          `json:"by"`
	At     time.Time       `json:"at"`
}

func (s *Store) item(r *row, names map[string]string) Item {
	it := Item{Trip: r.Trip, State: r.State, Answer: r.Answer, Hospital: names[r.HospitalID]}
	if r.State == "waiting" {
		d, _ := time.Parse(visit.Day, r.Date)
		now, _ := time.Parse(visit.Day, s.Today())
		_, there := names[r.HospitalID]
		switch {
		case !there:
			it.Quiet = "This hospital is not connected."
		case now.Sub(d) >= GiveUp*24*time.Hour:
			it.Quiet = fmt.Sprintf("Nothing from the hospital in %d days. Ask it for a face sheet.", int(now.Sub(d).Hours()/24))
		}
	}
	return it
}

func (s *Store) names(ctx context.Context) (map[string]string, error) {
	l, err := hospitals(ctx, s.DB)
	m := map[string]string{}
	for _, h := range l {
		m[h.HospitalID] = h.Name
	}
	return m, err
}

// List gives an agency's trips. state is empty for all, or silent for those nothing came for.
func (s *Store) List(ctx context.Context, agency, state, find string, limit int) ([]Item, int, error) {
	names, err := s.names(ctx)
	if err != nil {
		return nil, 0, err
	}
	where, args := "agency_id = $1 AND state <> 'cancelled'", []any{agency}
	add := func(cond string, v any) {
		args = append(args, v)
		where += " AND " + strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args)))
	}
	switch state {
	case "":
	case "silent":
		where += " AND state = 'waiting'"
		add("on_day <= ?::date - "+strconv.Itoa(GiveUp), s.Today())
		add("on_day > ?::date - 120", s.Today())
		add("hospital_id IN (SELECT hospital_id FROM hospital.hospital) AND ? <> ''", "x")
	case "waiting", "asking", "tied":
		add("state = ?", state)
	default:
		return nil, 0, refuse("state has to be waiting, asking, tied or silent.")
	}
	for w := range strings.FieldsSeq(strings.ToLower(find)) {
		add("find LIKE ?", "%"+strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(w)+"%")
	}
	var n int
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM hospital.trip WHERE "+where, args...).Scan(&n); err != nil {
		return nil, 0, err
	}
	rows, err := s.DB.Query(ctx, "SELECT "+rowFields+" FROM hospital.trip WHERE "+where+" ORDER BY on_day DESC, trip_id LIMIT "+strconv.Itoa(limit), args...)
	if err != nil {
		return nil, 0, err
	}
	l, err := pgx.CollectRows(rows, scanRow)
	out := []Item{}
	for _, r := range l {
		out = append(out, s.item(r, names))
	}
	return out, n, err
}

// Trip gives one, with the visits to choose from.
func (s *Store) Trip(ctx context.Context, agency, id string) (*Item, error) {
	r, err := trip(ctx, s.DB, key{agency, id})
	if err != nil {
		return nil, err
	}
	names, err := s.names(ctx)
	if err != nil {
		return nil, err
	}
	it := s.item(r, names)
	h, _, err := one(ctx, s.DB, r.HospitalID)
	if err != nil && !errors.Is(err, errNoHospital) {
		return nil, err
	}
	if h != nil && r.State != "cancelled" {
		es, err := s.gather(ctx, s.DB, r)
		if err != nil {
			return nil, err
		}
		if f, maybe, _ := s.pick(r, h, es); f == nil {
			for _, m := range maybe {
				p := m.Visit.Person
				it.Candidates = append(it.Candidates, Candidate{s.keyOf(m.Visit.Number), strings.TrimSuffix(p.Last+", "+strings.TrimSpace(p.First+" "+p.Middle), ", "), p.DOB, p.Sex, m.Visit.Admit, m.Visit.Discharge, m.Agrees, m.Differs})
			}
		}
	}
	rows, err := s.DB.Query(ctx, "SELECT what, detail, by, at FROM hospital.log WHERE agency_id = $1 AND about = $2 ORDER BY log_id DESC LIMIT 100", agency, id)
	if err != nil {
		return nil, err
	}
	it.Log, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Entry])
	return &it, err
}

// Decide keeps what a person said about one visit. An empty key takes everything said
// about this trip back.
func (s *Store) Decide(ctx context.Context, agency, id, visitKey string, yes bool, by string) (*Item, error) {
	r, err := trip(ctx, s.DB, key{agency, id})
	if err != nil {
		return nil, err
	}
	err = s.change(ctx, r.HospitalID, by, func(j *job) error {
		r, err := trip(ctx, j.tx, key{agency, id})
		if err != nil {
			return err
		}
		if r.HospitalID != j.h.HospitalID {
			return Problem{409, "changed_meanwhile", "The trip was changed meanwhile. Look at it again."}
		}
		l := []Decision{}
		what := "decisions_taken_back"
		detail := map[string]any{}
		if visitKey != "" {
			es, err := s.gather(ctx, j.tx, r)
			if err != nil {
				return err
			}
			vs := visit.All(r.HospitalID, j.h.Place(), es)
			i := slices.IndexFunc(vs, func(v *visit.Visit) bool { return s.is(v, visitKey) })
			if i < 0 {
				return Problem{404, "no_visit", "There is no such visit any more."}
			}
			if yes && vs[i].Status == "cancelled" {
				return Problem{409, "visit_cancelled", "The hospital has taken this visit back."}
			}
			for _, d := range r.Decided {
				if !s.is(vs[i], d.Key) && !(yes && d.Yes) {
					l = append(l, d)
				}
			}
			l = append(l, Decision{visitKey, yes})
			what = map[bool]string{true: "person_said_yes", false: "person_said_no"}[yes]
			f := match.Look(&r.Trip, vs[i], j.h.Place())
			detail["agrees"], detail["differs"] = f.Agrees, f.Differs
		}
		b, _ := json.Marshal(l)
		if _, err := j.tx.Exec(ctx, "UPDATE hospital.trip SET ids = $3 WHERE agency_id = $1 AND trip_id = $2", agency, id, b); err != nil {
			return err
		}
		if err := j.log(agency, id, what, detail); err != nil {
			return err
		}
		_, err = j.refresh(key{agency, id})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Trip(ctx, agency, id)
}

// News is one thing learned.
type News struct {
	Seq    int64   `json:"seq"`
	Answer *Answer `json:"answer"`
}

// News gives what was learned after a number, the oldest first. agency is empty for all.
func (s *Store) News(ctx context.Context, agency string, after int64, limit int) ([]News, error) {
	rows, err := s.DB.Query(ctx, "SELECT seq, body FROM hospital.news WHERE seq > $1 AND ($2 = '' OR agency_id = $2) ORDER BY seq LIMIT $3", after, agency, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (n News, err error) {
		var b []byte
		if err = r.Scan(&n.Seq, &b); err == nil {
			err = json.Unmarshal(b, &n.Answer)
		}
		return n, err
	})
}

// Line is how one hospital's feed does.
type Line struct {
	Hospital visit.Hospital   `json:"hospital"`
	Version  int              `json:"version"`
	Week     map[string]int64 `json:"week"` // messages of the last 7 days, by what became of them
	LastAt   *time.Time       `json:"last_at"`
	Holding  int64            `json:"holding"` // sealed messages that fit no trip yet
	Trips    map[string]int64 `json:"trips"`   // trips of the last 30 days, by state
	Problems []string         `json:"problems"`
}

// Lines gives every hospital, and the senders nobody knows.
func (s *Store) Lines(ctx context.Context) (lines []Line, strangers []string, err error) {
	rows, err := s.DB.Query(ctx, "SELECT body, version FROM hospital.hospital ORDER BY body->>'name', hospital_id")
	if err != nil {
		return nil, nil, err
	}
	lines, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (l Line, err error) {
		var b []byte
		if err = r.Scan(&b, &l.Version); err == nil {
			err = json.Unmarshal(b, &l.Hospital)
		}
		l.Week, l.Trips, l.Problems = map[string]int64{}, map[string]int64{}, []string{}
		return l, err
	})
	if err != nil {
		return nil, nil, err
	}
	at := func(id string) *Line {
		for i := range lines {
			if lines[i].Hospital.HospitalID == id {
				return &lines[i]
			}
		}
		return nil
	}
	rows, err = s.DB.Query(ctx, "SELECT hospital_id, what, sum(n)::bigint, max(last_at), (array_agg(note ORDER BY on_day DESC))[1] FROM hospital.count WHERE on_day > $1::date - 7 GROUP BY 1, 2 ORDER BY 1, 2", s.Today())
	if err != nil {
		return nil, nil, err
	}
	strangers = []string{}
	notes := map[string]string{}
	var id, what, note string
	var n int64
	var last time.Time
	if _, err = pgx.ForEachRow(rows, []any{&id, &what, &n, &last, &note}, func() error {
		if what == "unknown_sender" {
			strangers = append(strangers, note)
		}
		if l := at(id); l != nil {
			l.Week[what] = n
			if what == "bad" || what == "ask_failed" {
				notes[id+what] = note
			}
			if what != "thrown_away" && what != "ask_failed" && (l.LastAt == nil || last.After(*l.LastAt)) {
				t := last
				l.LastAt = &t
			}
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	rows, err = s.DB.Query(ctx, `SELECT hospital_id, 'holding', count(*) FROM hospital.event WHERE keep_until <= $1 GROUP BY 1
		UNION ALL SELECT hospital_id, state, count(*) FROM hospital.trip WHERE on_day > $2::date - 30 GROUP BY 1, 2`, s.Now().Add(Hold), s.Today())
	if err != nil {
		return nil, nil, err
	}
	if _, err = pgx.ForEachRow(rows, []any{&id, &what, &n}, func() error {
		if l := at(id); l != nil {
			if what == "holding" {
				l.Holding = n
			} else {
				l.Trips[what] = n
			}
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	for i := range lines {
		l := &lines[i]
		quiet := time.Duration(cmp.Or(l.Hospital.Quiet, 12)) * time.Hour
		say := func(f string, a ...any) { l.Problems = append(l.Problems, fmt.Sprintf(f, a...)) }
		if len(l.Hospital.Senders) > 0 {
			if l.LastAt == nil {
				say("Nothing came in the last 7 days.")
			} else if d := s.Now().Sub(*l.LastAt); d > quiet {
				say("Nothing came for %d hours. Ask the hospital whether its line is down.", int(d.Hours()))
			}
		}
		used := l.Week["kept"] + l.Week["again"]
		if b := l.Week["bad"]; b > 0 && b*50 > used {
			say("%s this week could not be used. The last one: %s.", many(b, "message"), notes[l.Hospital.HospitalID+"bad"])
		}
		if f := l.Week["ask_failed"]; f > 0 && f*4 > l.Week["asked"] {
			say("%s this week got no answer. The last time: %s.", many(f, "question"), notes[l.Hospital.HospitalID+"ask_failed"])
		}
		if t := l.Week["test"]; t > 0 && used == 0 {
			say("Only test messages come.")
		}
		if tied, wait := l.Trips["tied"], l.Trips["waiting"]; tied+wait >= 20 && wait > tied {
			say("%d of %d trips found no visit. The hospital may send only some of its patients.", wait, tied+wait+l.Trips["asking"])
		}
	}
	return lines, strangers, nil
}

func many(n int64, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// Stranger counts a message from a sender nobody set up.
func (s *Store) Stranger(ctx context.Context, from string) error {
	return s.count(ctx, s.DB, "?"+from[:min(80, len(from))], "unknown_sender", from[:min(80, len(from))], 1)
}

// Clean throws away the messages nobody claimed in time.
func (s *Store) Clean(ctx context.Context) (int64, error) {
	var all int64
	for {
		rows, err := s.DB.Query(ctx, `DELETE FROM hospital.event WHERE event_id IN (SELECT event_id FROM hospital.event WHERE keep_until <= $1 ORDER BY keep_until LIMIT 5000 FOR UPDATE SKIP LOCKED) RETURNING hospital_id`, s.Now())
		if err != nil {
			return all, err
		}
		n := map[string]int64{}
		var id string
		if _, err := pgx.ForEachRow(rows, []any{&id}, func() error { n[id]++; return nil }); err != nil {
			return all, err
		}
		for h, k := range n {
			all += k
			if err := s.count(ctx, s.DB, h, "thrown_away", "", k); err != nil {
				return all, err
			}
		}
		if len(n) == 0 {
			return all, nil
		}
	}
}

// Agencies are those with trips here.
func (s *Store) Agencies(ctx context.Context) ([]string, error) {
	rows, err := s.DB.Query(ctx, "SELECT DISTINCT agency_id FROM hospital.trip ORDER BY 1")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
