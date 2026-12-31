// Package server is the clinical quality program: it reads an agency's finished charts,
// works out the national quality measures, picks the charts a person should review, and
// keeps the reviews, the feedback to the crews and the medical director's report.
//
// All of it is kept apart from billing. Texas law keeps the records of an EMS quality
// committee confidential (Health and Safety Code 773.095), so this program has its own
// list of people, its own sign-in and its own place in the database.
package server

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/quality/measure"
	parts "loadedmile/state/server"
	"loadedmile/state/site"
)

//go:embed schema.sql
var schema string

// Server is the program.
type Server struct {
	DB     *pgxpool.Pool
	Charts *parts.Charting // nil when there is no charting part
	Gated  bool            // the shared sign-in is in front
	Now    func() time.Time
	Zone   *time.Location // the agency's, for what "today" is
	Log    func(string, ...any)

	files *site.Files
	tick  sync.Mutex
	mu    sync.Mutex
	tries map[string][]time.Time
}

// New prepares the database.
func New(ctx context.Context, db *pgxpool.Pool) (*Server, error) {
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7301158)`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schema)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("preparing the database: %w", err)
	}
	return &Server{DB: db, Now: time.Now, Zone: time.Local, Log: log.Printf, tries: map[string][]time.Time{}}, nil
}

func (s *Server) today() string { return s.Now().In(s.Zone).Format(time.DateOnly) }

// Refusal is an answer a person can act on.
type Refusal struct {
	Status      int
	Code, Words string
	More        map[string]any
}

func (r *Refusal) Error() string { return r.Words }

func no(status int, code, form string, a ...any) error {
	return &Refusal{Status: status, Code: code, Words: fmt.Sprintf(form, a...)}
}

// Rule is how the medical director wants one reason handled.
type Rule struct {
	On    bool `json:"on"`
	Share int  `json:"share"` // percent of such charts
	First bool `json:"first"`
}

// Question is asked about every chart that is reviewed.
type Question struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// Settings are the medical director's.
type Settings struct {
	Rules     map[string]Rule `json:"rules"`
	Missed    []string        `json:"missed"` // measures a chart is reviewed for when it does not meet them
	Random    int             `json:"random"` // percent of all charts, picked by chance
	Least     int             `json:"least"`  // reviews a month for each crew member, at the least
	Days      int             `json:"days"`   // to finish a review
	FirstDays int             `json:"first_days"`
	Questions []Question      `json:"questions"`
	Goals     map[string]int  `json:"goals"` // percent, by measure
}

// Usual are the settings a new agency starts with.
func Usual() Settings {
	s := Settings{Rules: map[string]Rule{}, Missed: []string{"Stroke-01", "Hypoglycemia-01", "Seizure-02", "Asthma-01", "Respiratory-02", "Airway-18"}, Random: 3, Least: 2, Days: 14, FirstDays: 7, Goals: map[string]int{},
		Questions: []Question{
			{"assessment", "Did the exam and vital signs fit the complaint?"},
			{"protocol", "Did the treatment follow the protocol?"},
			{"timing", "Was the treatment given soon enough?"},
			{"answered", "Was it checked how the patient did after treatment?"},
			{"destination", "Was the destination, or staying at home, right for the patient?"},
			{"chart", "Does the narrative agree with the rest of the chart?"},
		}}
	for _, r := range measure.Reasons {
		s.Rules[r.Code] = Rule{true, r.Share, r.First}
	}
	return s
}

func (x *Settings) check() error {
	if x.Rules == nil {
		x.Rules = map[string]Rule{}
	}
	if x.Goals == nil {
		x.Goals = map[string]int{}
	}
	for _, r := range measure.Reasons {
		if _, ok := x.Rules[r.Code]; !ok {
			x.Rules[r.Code] = Rule{true, r.Share, r.First}
		}
	}
	for code, r := range x.Rules {
		if !slices.ContainsFunc(measure.Reasons, func(m measure.Reason) bool { return m.Code == code }) {
			return no(400, "bad_reason", "There is no reason called %s.", clip(code, 40))
		}
		if r.Share < 1 || r.Share > 100 {
			return no(400, "bad_share", "A share has to be from 1 to 100 percent.")
		}
	}
	for _, id := range x.Missed {
		if measure.ByID(id) == nil {
			return no(400, "bad_measure", "There is no measure called %s.", clip(id, 40))
		}
	}
	for id, g := range x.Goals {
		if measure.ByID(id) == nil || g < 1 || g > 100 {
			return no(400, "bad_goal", "A goal has to be from 1 to 100 percent.")
		}
	}
	if x.Random < 0 || x.Random > 100 || x.Least < 0 || x.Least > 50 || x.Days < 1 || x.Days > 365 || x.FirstDays < 1 || x.FirstDays > 365 {
		return no(400, "bad_number", "Random charts have to be 0 to 100 percent, the monthly number 0 to 50, and the days 1 to 365.")
	}
	if len(x.Questions) == 0 || len(x.Questions) > 30 {
		return no(400, "bad_questions", "There have to be 1 to 30 questions.")
	}
	ids := map[string]bool{}
	for i := range x.Questions {
		q := &x.Questions[i]
		q.Text = clip(strings.TrimSpace(q.Text), 300)
		if q.Text == "" {
			return no(400, "bad_questions", "A question has no words.")
		}
		if q.ID == "" || len(q.ID) > 60 {
			q.ID = newID("Q")
		}
		if ids[q.ID] {
			return no(400, "bad_questions", "Two questions have the same ID.")
		}
		ids[q.ID] = true
	}
	if x.Missed == nil {
		x.Missed = []string{}
	}
	return nil
}

func newID(kind string) string {
	b := make([]byte, 9)
	rand.Read(b) //nolint:errcheck // it never fails
	return kind + "-" + strings.ToUpper(hex.EncodeToString(b))
}

func clip(s string, most int) string {
	r := []rune(s)
	if len(r) > most {
		return string(r[:most])
	}
	return s
}

// AddAgency makes sure an agency is known here.
func (s *Server) AddAgency(ctx context.Context, id, name string) error {
	if id == "" || len(id) > 60 {
		return no(400, "bad_agency", "An agency needs an ID of up to 60 characters.")
	}
	set, err := json.Marshal(Usual())
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO quality.agencies (agency_id, name, settings, secret) VALUES ($1,$2,$3,$4) ON CONFLICT (agency_id) DO UPDATE SET name=CASE WHEN EXCLUDED.name='' THEN quality.agencies.name ELSE EXCLUDED.name END`, id, name, set, newID("S"))
	return err
}

// NameCrew keeps the names behind crew numbers.
func (s *Server) NameCrew(ctx context.Context, agency, crewID, name string) error {
	if crewID == "" || name == "" {
		return nil
	}
	_, err := s.DB.Exec(ctx, `INSERT INTO quality.crew VALUES ($1,$2,$3) ON CONFLICT (agency_id, crew_id) DO UPDATE SET name=EXCLUDED.name`, agency, clip(crewID, 60), clip(name, 100))
	return err
}

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *Server) settings(ctx context.Context, q querier, agency string) (set Settings, version int, err error) {
	var b []byte
	err = q.QueryRow(ctx, `SELECT settings, settings_version FROM quality.agencies WHERE agency_id=$1`, agency).Scan(&b, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return set, 0, no(404, "no_agency", "There is no agency %s here.", clip(agency, 60))
	}
	if err != nil {
		return set, 0, err
	}
	if err := json.Unmarshal(b, &set); err != nil {
		return set, 0, err
	}
	return set, version, set.check()
}

// SaveSettings keeps new settings. They decide about charts read from now on.
func (s *Server) SaveSettings(ctx context.Context, p *Person, base int, set Settings) error {
	if err := set.check(); err != nil {
		return err
	}
	b, err := json.Marshal(set)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		got, err := tx.Exec(ctx, `UPDATE quality.agencies SET settings=$2, settings_version=settings_version+1 WHERE agency_id=$1 AND settings_version=$3`, p.AgencyID, b, base)
		if err != nil {
			return err
		}
		if got.RowsAffected() == 0 {
			return no(409, "changed", "Somebody else saved the setup while you were working on it. Load it again.")
		}
		return s.event(ctx, tx, p, "settings", "", set)
	})
}

func (s *Server) event(ctx context.Context, tx interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, p *Person, what, trip string, detail any) error {
	who, agency := "", ""
	if p != nil {
		who, agency = p.PersonID, p.AgencyID
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO quality.events (agency_id, at, person_id, what, trip_id, detail) VALUES ($1,$2,$3,$4,$5,$6)`, agency, s.Now(), who, what, trip, b)
	return err
}

// Person is somebody with a part in quality work at one agency.
type Person struct {
	PersonID string `json:"person_id"`
	AgencyID string `json:"agency_id"`
	UserID   string `json:"user_id"`
	Name     string `json:"name"`
	Role     string `json:"role"`
	CrewID   string `json:"crew_id"`
	Active   bool   `json:"active"`
}

const personCols = `person_id, agency_id, user_id, name, role, crew_id, active`

func scanPerson(r pgx.CollectableRow) (Person, error) {
	var p Person
	return p, r.Scan(&p.PersonID, &p.AgencyID, &p.UserID, &p.Name, &p.Role, &p.CrewID, &p.Active)
}

// People lists an agency's.
func (s *Server) People(ctx context.Context, agency string) ([]Person, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+personCols+` FROM quality.people WHERE agency_id=$1 ORDER BY active DESC, role='crew', name, person_id`, agency)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanPerson)
}

// SavePerson adds a person or changes one. pin may be blank: then the one they have
// stays, and a new person gets in only through the shared sign-in.
func (s *Server) SavePerson(ctx context.Context, by *Person, p Person, pin string) (*Person, error) {
	p.UserID, p.Name, p.CrewID = strings.ToUpper(strings.TrimSpace(p.UserID)), strings.TrimSpace(p.Name), strings.TrimSpace(p.CrewID)
	switch {
	case p.UserID == "" || len(p.UserID) > 60 || p.Name == "" || len(p.Name) > 100 || len(p.CrewID) > 60:
		return nil, no(400, "bad_person", "A person needs a name and a user ID.")
	case !slices.Contains([]string{"director", "reviewer", "crew"}, p.Role):
		return nil, no(400, "bad_role", "The role has to be director, reviewer or crew.")
	case p.Role == "crew" && p.CrewID == "":
		return nil, no(400, "no_crew_id", "A crew member needs the crew number that is on the charts, so that they see their own feedback and nobody else's.")
	case pin != "" && (len(pin) < 6 || len(pin) > 60):
		return nil, no(400, "bad_pin", "A PIN needs at least 6 characters.")
	}
	var salt, hash []byte
	if pin != "" {
		salt = make([]byte, 16)
		rand.Read(salt) //nolint:errcheck // it never fails
		hash = hashPIN(pin, salt)
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM quality.agencies WHERE agency_id=$1 FOR UPDATE`, p.AgencyID); err != nil {
			return err
		}
		what := "person_added"
		if p.PersonID == "" {
			p.PersonID, p.Active = newID("P"), true
			_, err := tx.Exec(ctx, `INSERT INTO quality.people (person_id, agency_id, user_id, name, role, crew_id, salt, hash) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, p.PersonID, p.AgencyID, p.UserID, p.Name, p.Role, p.CrewID, salt, hash)
			if unique(err) {
				return no(409, "taken", "Somebody here already has the user ID %s.", p.UserID)
			}
			if err != nil {
				return err
			}
		} else {
			what = "person_changed"
			got, err := tx.Exec(ctx, `UPDATE quality.people SET user_id=$3, name=$4, role=$5, crew_id=$6, active=$7, salt=coalesce($8,salt), hash=coalesce($9,hash) WHERE person_id=$1 AND agency_id=$2`, p.PersonID, p.AgencyID, p.UserID, p.Name, p.Role, p.CrewID, p.Active, salt, hash)
			if unique(err) {
				return no(409, "taken", "Somebody here already has the user ID %s.", p.UserID)
			}
			if err != nil {
				return err
			}
			if got.RowsAffected() == 0 {
				return no(404, "no_person", "There is no such person.")
			}
			if pin != "" || !p.Active {
				if _, err := tx.Exec(ctx, `DELETE FROM quality.sessions WHERE person_id=$1`, p.PersonID); err != nil {
					return err
				}
			}
			if !p.Active { // what they were working on goes back to the others
				if _, err := tx.Exec(ctx, `UPDATE quality.reviews SET status='waiting', person_id=NULL WHERE person_id=$1 AND status='open'`, p.PersonID); err != nil {
					return err
				}
			}
		}
		var directors int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM quality.people WHERE agency_id=$1 AND role='director' AND active`, p.AgencyID).Scan(&directors); err != nil {
			return err
		}
		if directors == 0 {
			return no(409, "last_director", "The agency needs at least one medical director here.")
		}
		who := by
		if who == nil {
			who = &p
		}
		return s.event(ctx, tx, who, what, "", map[string]any{"person": p, "new_pin": pin != ""})
	})
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func hashPIN(pin string, salt []byte) []byte {
	b, err := pbkdf2.Key(sha256.New, pin, salt, 210000, 32)
	if err != nil {
		panic(err) // only for sizes that are not allowed
	}
	return b
}

func digest(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

const sessionLength = 12 * time.Hour

// SignIn checks a PIN and gives a token.
func (s *Server) SignIn(ctx context.Context, agency, user, pin string) (string, *Person, error) {
	user = strings.ToUpper(strings.TrimSpace(user))
	if !s.mayTry(agency + " " + user) {
		return "", nil, no(429, "wait", "Too many tries. Wait one minute.")
	}
	var id string
	var salt, want []byte
	err := s.DB.QueryRow(ctx, `SELECT person_id, salt, hash FROM quality.people WHERE agency_id=$1 AND user_id=$2 AND active`, agency, user).Scan(&id, &salt, &want)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", nil, err
	}
	if salt == nil {
		salt, want = make([]byte, 16), make([]byte, 32) // take as long as for a real person
		id = ""
	}
	if ok := subtle.ConstantTimeCompare(hashPIN(pin, salt), want) == 1; !ok || id == "" {
		return "", nil, no(401, "wrong", "That user ID and PIN do not match.")
	}
	s.mu.Lock()
	delete(s.tries, agency+" "+user)
	s.mu.Unlock()
	b := make([]byte, 32)
	rand.Read(b) //nolint:errcheck // it never fails
	token := base64.RawURLEncoding.EncodeToString(b)
	if _, err := s.DB.Exec(ctx, `DELETE FROM quality.sessions WHERE expires_at<$1`, s.Now()); err != nil {
		return "", nil, err
	}
	if _, err := s.DB.Exec(ctx, `INSERT INTO quality.sessions VALUES ($1,$2,$3)`, digest(token), id, s.Now().Add(sessionLength)); err != nil {
		return "", nil, err
	}
	p, err := s.person(ctx, `person_id=$1`, id)
	if err == nil {
		err = s.event(ctx, s.DB, p, "signed_in", "", nil)
	}
	return token, p, err
}

func (s *Server) person(ctx context.Context, where string, a ...any) (*Person, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+personCols+` FROM quality.people WHERE active AND `+where, a...)
	if err != nil {
		return nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, scanPerson)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &p, err
}

// mayTry allows five tries a minute for each user ID.
func (s *Server) mayTry(user string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now()
	if len(s.tries) > 10000 {
		s.tries = map[string][]time.Time{}
	}
	keep := slices.DeleteFunc(s.tries[user], func(t time.Time) bool { return now.Sub(t) > time.Minute })
	if len(keep) >= 5 {
		s.tries[user] = keep
		return false
	}
	s.tries[user] = append(keep, now)
	return true
}
