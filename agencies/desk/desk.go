// Package desk keeps the profiles of the agencies, has a second person approve them, and
// sees that every part of Loaded Mile says the same.
package desk

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	dice "math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/agencies/ojson"
	"loadedmile/agencies/parts"
	"loadedmile/agencies/profile"
)

//go:embed schema.sql
var schema string

// Problem is an answer for the person or program that asked.
type Problem struct {
	Status int
	Code   string
	Text   string
}

func (p *Problem) Error() string { return p.Text }

func bad(code, text string, a ...any) error   { return &Problem{400, code, fmt.Sprintf(text, a...)} }
func clash(code, text string, a ...any) error { return &Problem{409, code, fmt.Sprintf(text, a...)} }

// ErrNotFound is also the answer for an agency the person may not see.
var ErrNotFound = &Problem{404, "not_found", "There is no agency by that name."}

// ErrNotAllowed is for a person whose role does not reach this far.
var ErrNotAllowed = &Problem{403, "not_allowed", "Your role does not allow that."}

// What a person may do.
const (
	Look    = "look"    // read an agency
	Work    = "work"    // write a new version, tick steps, start
	Approve = "approve" // approve what somebody else wrote; only people who work for every agency
)

// Who is the person asking. The sign-in in front of this part names them.
type Who struct {
	ID   string
	Name string
	May  map[string][]string // agency_id to what they may do there; "*" is every agency
}

// Can says whether this person may do something at an agency.
func (w *Who) Can(agency, what string) bool { return w.can(agency, what) == nil }

func (w *Who) can(agency, what string) error {
	if w == nil || w.ID == "" {
		return ErrNotFound
	}
	all := w.May["*"]
	may := slices.Concat(all, w.May[agency])
	switch {
	case !slices.Contains(may, Look) || agency == "*" && !slices.Contains(all, Look):
		return ErrNotFound
	case what == Approve && !slices.Contains(all, Approve), !slices.Contains(may, what):
		return ErrNotAllowed
	}
	return nil
}

// Migrate builds or updates the tables. When they are right already it only looks.
func Migrate(ctx context.Context, dsn string) error {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer c.Close(ctx) //nolint:errcheck // the statement below has its own answer
	h := sha256.Sum256([]byte(schema))
	want, have, there := hex.EncodeToString(h[:]), "", false
	if err := c.QueryRow(ctx, "SELECT to_regclass('agencies.built') IS NOT NULL AND EXISTS (SELECT 1 FROM pg_roles WHERE rolname='agencies_app' AND pg_has_role(current_user, oid, 'SET'))").Scan(&there); err != nil {
		return err
	}
	if there {
		if err := c.QueryRow(ctx, "SELECT hash FROM agencies.built").Scan(&have); err == nil && have == want {
			return nil
		}
	}
	for try := 1; ; try++ {
		_, err = c.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203162);\n"+schema+"\nCREATE TABLE IF NOT EXISTS agencies.built (one boolean PRIMARY KEY DEFAULT true CHECK (one), hash text NOT NULL);\n"+
			"INSERT INTO agencies.built (hash) VALUES ('"+want+"') ON CONFLICT (one) DO UPDATE SET hash=excluded.hash;\nCOMMIT;")
		if err == nil || try == 200 || !roleClash(err) {
			return err
		}
		if _, err := c.Exec(ctx, "ROLLBACK"); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50*time.Millisecond + dice.N(150*time.Millisecond)):
		}
	}
}

// roleClash is another program changing the same login role at the same moment.
// Roles belong to the whole server, so the lock on our own database does not keep it out.
func roleClash(err error) bool {
	var e *pgconn.PgError
	return errors.As(err, &e) && (e.Code == "42710" || e.Code == "23505" && (e.TableName == "pg_authid" || e.TableName == "pg_auth_members") ||
		e.Code == "XX000" && strings.HasPrefix(e.Message, "tuple concurrently"))
}

// Service is the running program.
type Service struct {
	DB      *pgxpool.Pool
	Clock   func() time.Time
	Targets []*parts.Target
	Zone    *time.Location // the billing office's own
}

// Open connects with the limited role.
func Open(ctx context.Context, dsn string, clock func() time.Time, targets []*parts.Target) (*Service, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, "SET ROLE agencies_app; SET search_path = agencies; SET timezone = 'UTC'")
		return err
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	zone, err := time.LoadLocation("America/Chicago")
	if err != nil {
		return nil, err
	}
	return &Service{DB: db, Clock: clock, Targets: targets, Zone: zone}, db.Ping(ctx)
}

// Today is the day at the billing office.
func (s *Service) Today() string { return s.Clock().In(s.Zone).Format(time.DateOnly) }

func (s *Service) in(ctx context.Context, f func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.DB, f)
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // plain data always turns into JSON
	}
	return b
}

func (s *Service) log(ctx context.Context, tx pgx.Tx, agency, who, what string, detail any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	_, err := tx.Exec(ctx, "INSERT INTO log (agency_id, at, who, what, detail) VALUES ($1,$2,$3,$4,$5)", agency, s.Clock(), who, what, mustJSON(detail))
	return err
}

func none(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// Version is one version of a profile.
type Version struct {
	Version  int
	Body     *profile.Profile
	Why      string
	By       string
	ByID     string
	On       string
	Approved string // who approved it
	State    string // draft, approved or dropped
}

func (s *Service) version(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, agency, where string, a ...any) (*Version, error) {
	v, raw := &Version{}, []byte{}
	var at time.Time
	err := q.QueryRow(ctx, `SELECT version, body, why, made_by, made_by_name, made_at, approved_by_name, CASE WHEN approved_at IS NOT NULL THEN 'approved' WHEN dropped_at IS NOT NULL THEN 'dropped' ELSE 'draft' END
		FROM versions WHERE agency_id=$1 AND `+where, append([]any{agency}, a...)...).Scan(&v.Version, &raw, &v.Why, &v.ByID, &v.By, &at, &v.Approved, &v.State)
	if err != nil {
		return nil, err
	}
	v.On, v.Body = at.In(s.Zone).Format(time.DateOnly), &profile.Profile{}
	return v, json.Unmarshal(raw, v.Body)
}

func reason(why string) error {
	if n := len(strings.TrimSpace(why)); n < 5 || n > 500 || strings.Contains(why, "\x00") {
		return bad("no_reason", "Say why, in 5 to 500 letters.")
	}
	return nil
}

func clashOf(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		if pg.ConstraintName == "agencies_npi_key" {
			return clash("npi_taken", "Another agency has this NPI already.")
		}
		return clash("changed", "Somebody else saved this agency at the same moment. Look again.")
	}
	return err
}

// Save keeps a new version as a draft. base is the newest version the writer had seen, 0 for a new agency.
// A profile with mistakes may be kept, so nobody loses work, but it cannot be approved.
func (s *Service) Save(ctx context.Context, w *Who, p *profile.Profile, base int, why string) (int, error) {
	if base == 0 {
		if err := w.can("*", Work); err != nil {
			return 0, err
		}
	} else if err := w.can(p.AgencyID, Work); err != nil {
		return 0, err
	}
	if err := reason(why); err != nil {
		return 0, err
	}
	for _, f := range p.Check(s.Today()) {
		if f.Field == "agency_id" || f.Field == "npi" && f.Level == "stop" || f.Field == "name" { // without these there is nothing to keep it under
			return 0, bad("bad_profile", "%s", f.Text)
		}
	}
	raw := mustJSON(p)
	if strings.Contains(string(raw), `\u0000`) {
		return 0, bad("bad_text", "There is a letter in it that cannot be saved.")
	}
	n := 0
	err := s.in(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 3))", p.AgencyID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "SELECT coalesce(max(version),0) FROM versions WHERE agency_id=$1", p.AgencyID).Scan(&n); err != nil {
			return err
		}
		switch {
		case base == 0 && n > 0:
			return clash("agency_exists", "There is an agency with the short name %s already.", p.AgencyID)
		case base != n:
			return clash("changed", "Somebody saved version %d while you were writing. Look at it first, and make your change there.", n)
		}
		if n > 0 {
			last, err := s.version(ctx, tx, p.AgencyID, "version=$2", n)
			if err != nil {
				return err
			}
			if last.State != "dropped" && string(mustJSON(last.Body)) == string(raw) {
				return clash("no_change", "Nothing is different from version %d.", n)
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE versions SET dropped_at=$2 WHERE agency_id=$1 AND approved_at IS NULL AND dropped_at IS NULL", p.AgencyID, s.Clock()); err != nil {
			return err
		}
		n++
		if _, err := tx.Exec(ctx, "INSERT INTO versions (agency_id, version, body, why, made_by, made_by_name, made_at) VALUES ($1,$2,$3,$4,$5,$6,$7)", p.AgencyID, n, raw, strings.TrimSpace(why), w.ID, w.Name, s.Clock()); err != nil {
			return err
		}
		// The NPI is held from the first draft on; the name follows the approved version.
		if _, err := tx.Exec(ctx, "INSERT INTO agencies (agency_id, npi, name) VALUES ($1,$2,$3) ON CONFLICT (agency_id) DO UPDATE SET npi=CASE WHEN agencies.version IS NULL THEN excluded.npi ELSE agencies.npi END, name=CASE WHEN agencies.version IS NULL THEN excluded.name ELSE agencies.name END", p.AgencyID, p.NPI, p.Name); err != nil {
			return err
		}
		return s.log(ctx, tx, p.AgencyID, w.Name, "wrote a version", map[string]any{"version": n, "why": why})
	})
	return n, clashOf(err)
}

// Decide approves or drops a draft. The one who wrote it cannot approve it.
func (s *Service) Decide(ctx context.Context, w *Who, agency string, version int, yes bool) error {
	need := Approve
	if !yes {
		need = Work
	}
	if err := w.can(agency, need); err != nil {
		return err
	}
	return clashOf(s.in(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 3))", agency); err != nil {
			return err
		}
		v, err := s.version(ctx, tx, agency, "version=$2", version)
		switch {
		case none(err):
			return ErrNotFound
		case err != nil:
			return err
		case v.State != "draft":
			return clash("decided", "Version %d is decided already.", version)
		case !yes:
			if _, err := tx.Exec(ctx, "UPDATE versions SET dropped_at=$3 WHERE agency_id=$1 AND version=$2", agency, version, s.Clock()); err != nil {
				return err
			}
			return s.log(ctx, tx, agency, w.Name, "dropped a version", map[string]any{"version": version})
		case v.ByID == w.ID:
			return clash("same_person", "Somebody else has to approve what you wrote.")
		}
		if l := v.Body.Check(s.Today()); profile.Stops(l) {
			for _, f := range l {
				if f.Level == "stop" {
					return clash("has_mistakes", "It still has a mistake: %s", f.Text)
				}
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE versions SET approved_by=$3, approved_by_name=$4, approved_at=$5 WHERE agency_id=$1 AND version=$2", agency, version, w.ID, w.Name, s.Clock()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE agencies SET version=$2, npi=$3, name=$4 WHERE agency_id=$1", agency, version, v.Body.NPI, v.Body.Name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO outbox (event_id, type, agency_id, body, at) VALUES ($1,'agency_approved',$2,$3,$4)", fmt.Sprintf("approved-%s-%d", agency, version), agency, mustJSON(map[string]any{"version": version, "profile": v.Body}), s.Clock()); err != nil {
			return err
		}
		return s.log(ctx, tx, agency, w.Name, "approved a version", map[string]any{"version": version})
	}))
}

// Mark ticks a step off, or takes the tick away.
func (s *Service) Mark(ctx context.Context, w *Who, agency, step string, done bool, note string) error {
	if err := w.can(agency, Work); err != nil {
		return err
	}
	if done {
		if err := reason(note); err != nil {
			return err
		}
	}
	return s.in(ctx, func(tx pgx.Tx) error {
		v, err := s.version(ctx, tx, agency, "approved_at IS NOT NULL ORDER BY version DESC LIMIT 1")
		if none(err) {
			return clash("not_approved", "Approve the profile first.")
		}
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(parts.Steps(v.Body), func(x parts.Step) bool { return x.ID == step }) {
			return ErrNotFound
		}
		if done {
			_, err = tx.Exec(ctx, "INSERT INTO steps VALUES ($1,$2,$3,$4,$5) ON CONFLICT (agency_id, step) DO UPDATE SET note=excluded.note, done_by=excluded.done_by, done_at=excluded.done_at", agency, step, strings.TrimSpace(note), w.Name, s.Clock())
		} else {
			_, err = tx.Exec(ctx, "DELETE FROM steps WHERE agency_id=$1 AND step=$2", agency, step)
		}
		if err != nil {
			return err
		}
		return s.log(ctx, tx, agency, w.Name, map[bool]string{true: "ticked a step", false: "took a tick away"}[done], map[string]string{"step": step, "note": note})
	})
}

// Start says that billing for the agency may begin. Everything has to be ready.
func (s *Service) Start(ctx context.Context, w *Who, agency string) error {
	if err := w.can(agency, Approve); err != nil {
		return err
	}
	v, err := s.One(ctx, w, agency)
	if err != nil {
		return err
	}
	if len(v.Missing) > 0 {
		return clash("not_ready", "Not yet. %s", v.Missing[0])
	}
	return s.in(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "UPDATE agencies SET started_by=$2, started_at=$3 WHERE agency_id=$1 AND started_at IS NULL", agency, w.Name, s.Clock())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return clash("started", "Billing has started already.")
		}
		if _, err := tx.Exec(ctx, "INSERT INTO outbox (event_id, type, agency_id, body, at) VALUES ($1,'agency_started',$2,$3,$4)", "started-"+agency, agency, mustJSON(map[string]any{"first_day": v.Approved.Body.FirstDay}), s.Clock()); err != nil {
			return err
		}
		return s.log(ctx, tx, agency, w.Name, "started billing", nil)
	})
}

// ---- the other parts ----

// Again asks for a part to be written once more.
func (s *Service) Again(ctx context.Context, w *Who, agency, part string) error {
	if err := w.can(agency, Work); err != nil {
		return err
	}
	return s.in(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "UPDATE parts SET state='waiting', version=0, tries=0, note='', at=$3 WHERE agency_id=$1 AND part=$2", agency, part, s.Clock())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return s.log(ctx, tx, agency, w.Name, "asked for a part to be written again", map[string]string{"part": part})
	})
}

type due struct {
	Agency  string
	Version int
	Name    string
	Tries   int
	At      *time.Time
	State   string
	Had     int
	Checked *time.Time
}

// Round writes every approved profile into the parts that do not have it, and once a day
// reads back what they say. It returns how many it wrote.
func (s *Service) Round(ctx context.Context) (wrote int, err error) {
	for _, t := range s.Targets {
		rows, err := s.DB.Query(ctx, `SELECT a.agency_id, a.version, $1::text, coalesce(p.tries,0), p.at, coalesce(p.state,'waiting'), coalesce(p.version,0), p.checked_at
			FROM agencies a LEFT JOIN parts p ON p.agency_id=a.agency_id AND p.part=$1 WHERE a.version IS NOT NULL ORDER BY a.agency_id`, t.Name)
		if err != nil {
			return wrote, err
		}
		l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
		if err != nil {
			return wrote, err
		}
		for _, d := range l {
			did, err := s.one(ctx, t, d)
			if err != nil {
				return wrote, err
			}
			if did {
				wrote++
			}
		}
	}
	return wrote, nil
}

// wait is how long to leave a part alone after a failed try.
func wait(tries int) time.Duration { return min(time.Minute<<min(tries, 10), 6*time.Hour) }

func (s *Service) one(ctx context.Context, t *parts.Target, d due) (wrote bool, err error) {
	now := s.Clock()
	stale := d.Checked == nil || now.Sub(*d.Checked) >= 24*time.Hour
	if d.State == "written" && d.Had == d.Version && !stale {
		return false, nil
	}
	if (d.State == "trying" || d.State == "broken" || d.State == "away") && d.Had == d.Version && d.At != nil && now.Sub(*d.At) < wait(d.Tries) {
		return false, nil
	}
	v, err := s.version(ctx, s.DB, d.Agency, "version=$2", d.Version)
	if err != nil {
		return false, err
	}
	if !t.Wants(v.Body) {
		return false, nil
	}
	state, note, diffs := "written", "", []parts.Difference{}
	found, l, err := t.Look(ctx, v.Body)
	switch {
	case err != nil:
	case found && len(l) == 0:
	case found && d.State == "written" && d.Had == d.Version:
		diffs = l // somebody changed it there. A person decides who is right
	default:
		wrote, err = t.Write(ctx, v.Body)
	}
	var b *parts.Broken
	tries := 0
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return false, ctx.Err()
	case errors.Is(err, parts.ErrAway):
		state, tries = "away", d.Tries+1
	case errors.As(err, &b):
		state, note, tries = "broken", b.Why, d.Tries+1
	default:
		state, note, tries = "trying", err.Error(), d.Tries+1
		slog.Warn("a part does not take an agency", "part", t.Name, "agency", d.Agency, "error", err)
	}
	return wrote, s.in(ctx, func(tx pgx.Tx) error {
		var checked *time.Time
		if err == nil {
			checked = &now
		}
		if _, err := tx.Exec(ctx, `INSERT INTO parts (agency_id, part, version, state, note, at, tries, checked_at, differences) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
			ON CONFLICT (agency_id, part) DO UPDATE SET version=excluded.version, state=excluded.state, note=excluded.note, at=excluded.at, tries=excluded.tries, checked_at=coalesce(excluded.checked_at, parts.checked_at), differences=excluded.differences`,
			d.Agency, t.Name, d.Version, state, note, now, tries, checked, mustJSON(diffs)); err != nil {
			return err
		}
		if wrote {
			return s.log(ctx, tx, d.Agency, "The program", "wrote the agency into a part", map[string]any{"part": t.Name, "version": d.Version})
		}
		return nil
	})
}

// Run makes rounds until ctx ends.
func (s *Service) Run(ctx context.Context, every time.Duration) {
	for {
		if n, err := s.Round(ctx); err != nil && ctx.Err() == nil {
			slog.Error("a round failed", "error", err)
		} else if n > 0 {
			slog.Info("agencies written into parts", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// ---- reading ----

// Line is one agency in the list.
type Line struct {
	ID, Name       string
	Version, Draft int
	Broken, Differ int
	Started        string
	Left           int // steps nobody has done
}

// PartNow is how one part stands.
type PartNow struct {
	Name, Does, State, Note, At string
	Restart                     bool
	Differences                 []parts.Difference
}

// StepNow is one step and who did it.
type StepNow struct {
	parts.Step
	By, On, Note string
}

// Change is one value that is different in a draft.
type Change struct{ Field, Was, Now string }

// Did is one line of the log.
type Did struct{ At, Who, What, Detail string }

// View is everything about one agency.
type View struct {
	ID, Name        string
	Approved, Draft *Version
	Newest          int
	Findings        []profile.Finding // of the draft, or else of the approved version
	Changes         []Change          // what the draft would change
	Parts           []PartNow
	Steps           []StepNow
	Missing         []string // why billing cannot start yet
	Started         string
	StartedBy       string
	Log             []Did
}

// Profile is what a form starts from: the draft, or else the approved version.
func (v *View) Profile() *profile.Profile {
	if v.Draft != nil {
		return v.Draft.Body
	}
	return v.Approved.Body
}

func (v *View) steps(done bool) (out []StepNow) {
	for _, x := range v.Steps {
		if (x.By != "") == done {
			out = append(out, x)
		}
	}
	return
}

// Open lists the steps nobody has done yet.
func (v *View) Open() []StepNow { return v.steps(false) }

// Ticked lists the steps that are done.
func (v *View) Ticked() []StepNow { return v.steps(true) }

// List shows the agencies a person may see.
func (s *Service) List(ctx context.Context, w *Who) ([]Line, error) {
	rows, err := s.DB.Query(ctx, `SELECT a.agency_id, a.name, coalesce(a.version,0), coalesce((SELECT version FROM versions v WHERE v.agency_id=a.agency_id AND v.approved_at IS NULL AND v.dropped_at IS NULL),0),
		(SELECT count(*)::int FROM parts p WHERE p.agency_id=a.agency_id AND p.state IN ('broken','trying')), (SELECT count(*)::int FROM parts p WHERE p.agency_id=a.agency_id AND p.differences<>'[]'), coalesce(to_char(a.started_at AT TIME ZONE 'America/Chicago','YYYY-MM-DD'),''), 0
		FROM agencies a ORDER BY a.name`)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Line])
	if err != nil {
		return nil, err
	}
	l = slices.DeleteFunc(l, func(x Line) bool { return !w.Can(x.ID, Look) })
	for i := range l {
		if l[i].Version == 0 || l[i].Started != "" {
			continue
		}
		v, err := s.One(ctx, w, l[i].ID)
		if err != nil {
			return nil, err
		}
		for _, x := range v.Steps {
			if x.By == "" {
				l[i].Left++
			}
		}
	}
	return l, nil
}

// One reads one agency.
func (s *Service) One(ctx context.Context, w *Who, agency string) (*View, error) {
	if err := w.can(agency, Look); err != nil {
		return nil, err
	}
	v := &View{ID: agency}
	var started *time.Time
	err := s.DB.QueryRow(ctx, "SELECT name, started_by, started_at, (SELECT max(version) FROM versions WHERE agency_id=$1) FROM agencies WHERE agency_id=$1", agency).Scan(&v.Name, &v.StartedBy, &started, &v.Newest)
	if none(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if started != nil {
		v.Started = started.In(s.Zone).Format(time.DateOnly)
	}
	if v.Approved, err = s.version(ctx, s.DB, agency, "approved_at IS NOT NULL ORDER BY version DESC LIMIT 1"); err != nil && !none(err) {
		return nil, err
	}
	if v.Draft, err = s.version(ctx, s.DB, agency, "approved_at IS NULL AND dropped_at IS NULL"); err != nil && !none(err) {
		return nil, err
	}
	if v.Approved == nil && v.Draft == nil { // the only draft was dropped
		if v.Draft, err = s.version(ctx, s.DB, agency, "version=$2", v.Newest); err != nil {
			return nil, err
		}
	}
	v.Findings = v.Profile().Check(s.Today())
	if v.Draft != nil && v.Approved != nil {
		v.Changes = changes(v.Approved.Body, v.Draft.Body)
	}
	if v.Approved != nil {
		if err := s.standing(ctx, v); err != nil {
			return nil, err
		}
	} else {
		v.Missing = append(v.Missing, "The profile is not approved.")
	}
	rows, err := s.DB.Query(ctx, "SELECT to_char(at AT TIME ZONE 'America/Chicago','Mon FMDD, YYYY HH24:MI'), who, what, detail::text FROM log WHERE agency_id=$1 ORDER BY seq DESC LIMIT 100", agency)
	if err != nil {
		return nil, err
	}
	v.Log, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Did])
	return v, err
}

func (s *Service) standing(ctx context.Context, v *View) error {
	p := v.Approved.Body
	type row struct {
		Part, State, Note string
		At                time.Time
		Version           int
		Diffs             []byte
	}
	rows, err := s.DB.Query(ctx, "SELECT part, state, note, at, version, differences FROM parts WHERE agency_id=$1", v.ID)
	if err != nil {
		return err
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		return err
	}
	for _, t := range s.Targets {
		if !t.Wants(p) {
			continue
		}
		x := PartNow{Name: t.Name, Does: t.Does, State: "waiting", Restart: t.Restart}
		for _, r := range l {
			if r.Part == t.Name && (r.Version == v.Approved.Version || r.State == "waiting") {
				x.State, x.Note, x.At = r.State, r.Note, r.At.In(s.Zone).Format("Jan 2, 15:04")
				if err := json.Unmarshal(r.Diffs, &x.Differences); err != nil {
					return err
				}
			}
		}
		switch {
		case x.State == "waiting" || x.State == "trying" || x.State == "broken":
			v.Missing = append(v.Missing, fmt.Sprintf("The part %q does not have this agency yet.", x.Name))
		case len(x.Differences) > 0:
			v.Missing = append(v.Missing, fmt.Sprintf("The part %q says something else than the profile.", x.Name))
		}
		v.Parts = append(v.Parts, x)
	}
	type tick struct {
		Step, Note, By string
		At             time.Time
	}
	if rows, err = s.DB.Query(ctx, "SELECT step, note, done_by, done_at FROM steps WHERE agency_id=$1", v.ID); err != nil {
		return err
	}
	ticks, err := pgx.CollectRows(rows, pgx.RowToStructByPos[tick])
	if err != nil {
		return err
	}
	for _, x := range parts.Steps(p) {
		n := StepNow{Step: x}
		for _, t := range ticks {
			if t.Step == x.ID {
				n.By, n.On, n.Note = t.By, t.At.In(s.Zone).Format(time.DateOnly), t.Note
			}
		}
		if n.By == "" {
			v.Missing = append(v.Missing, "Not done: "+x.What+".")
		}
		v.Steps = append(v.Steps, n)
	}
	if v.Draft != nil {
		v.Missing = append(v.Missing, "A newer version waits for approval.")
	}
	return nil
}

// flat lists every single value of a profile under its path.
func flat(at string, v ojson.Value, out map[string]string) {
	switch x := v.(type) {
	case *ojson.Object:
		for _, k := range x.Keys {
			flat(strings.TrimPrefix(at+"."+k, "."), x.Vals[k], out)
		}
	case *ojson.List:
		for i, y := range x.Items {
			name := fmt.Sprint(i + 1)
			if o, ok := y.(*ojson.Object); ok {
				for _, k := range []string{"payer_id", "user_id", "place_id"} {
					if s, ok := o.Vals[k].(string); ok {
						name = s
					}
				}
			}
			flat(at+" "+name, y, out)
		}
	case nil:
	default:
		out[at] = fmt.Sprint(x)
	}
}

// plainly writes cents as dollars and hundredths of a percent as percent, for people.
func plainly(field, v string) string {
	n, err := strconv.ParseInt(v, 10, 64)
	switch {
	case err != nil:
	case strings.Contains(field, "cents"):
		return fmt.Sprintf("$%d.%02d", n/100, n%100)
	case strings.Contains(field, "bps"):
		return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%d.%02d", n/100, n%100), "0"), ".") + "%"
	}
	return v
}

func changes(a, b *profile.Profile) (out []Change) {
	x, y := map[string]string{}, map[string]string{}
	flat("", ojson.From(a), x)
	flat("", ojson.From(b), y)
	all := maps.Clone(x)
	maps.Copy(all, y)
	for _, k := range slices.Sorted(maps.Keys(all)) {
		if x[k] != y[k] {
			out = append(out, Change{k, plainly(k, x[k]), plainly(k, y[k])})
		}
	}
	return
}

// Event is something another part should know.
type Event struct {
	EventID  string          `json:"event_id"`
	Type     string          `json:"type"`
	AgencyID string          `json:"agency_id"`
	At       string          `json:"at"`
	Body     json.RawMessage `json:"body"`
}

// Events lists what nobody has taken yet, oldest first.
func (s *Service) Events(ctx context.Context, limit int) ([]Event, error) {
	rows, err := s.DB.Query(ctx, `SELECT event_id, type, agency_id, to_char(at,'YYYY-MM-DD"T"HH24:MI:SS"Z"'), body FROM outbox WHERE taken_at IS NULL ORDER BY seq LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Event])
	if l == nil {
		l = []Event{}
	}
	return l, err
}

// Ack takes an event off the list. Doing it twice is harmless.
func (s *Service) Ack(ctx context.Context, id string) error {
	tag, err := s.DB.Exec(ctx, "UPDATE outbox SET taken_at=coalesce(taken_at,$2) WHERE event_id=$1", id, s.Clock())
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
