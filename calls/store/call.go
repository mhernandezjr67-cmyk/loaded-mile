package store

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/calls/books"
	"loadedmile/calls/desk"
)

// Call is one call as it lies here.
type Call struct {
	CallID   string      `json:"call_id"`
	Out      bool        `json:"we_called"`
	Payer    string      `json:"payer_key,omitempty"`
	Caller   desk.Caller `json:"caller"`
	Started  time.Time   `json:"started_at"`
	By       string      `json:"by"`
	AgencyID string      `json:"agency_id"`
	Person   string      `json:"person"`
	Patient  string      `json:"patient"`
	Facts    []desk.Fact `json:"facts"`
	Proof    string      `json:"proof"`
	Told     string      `json:"told"`
	Reasons  []string    `json:"reasons"`
	Note     string      `json:"note"`
	Outcome  string      `json:"outcome"`
	Talk     desk.Talk   `json:"talk"`
	Back     string      `json:"back_id,omitempty"`
	Ended    *time.Time  `json:"ended_at"`
	Later    []Note      `json:"later,omitempty"`
}

// Note is something added after the call.
type Note struct {
	At   time.Time `json:"at"`
	By   string    `json:"by"`
	Text string    `json:"text"`
}

const columns = "call_id, out, payer_key, caller, started_at, by, agency_id, person, patient, facts, proof, told, reasons, note, outcome, talk, back_id, ended_at"

func scan(r pgx.CollectableRow) (c Call, err error) {
	err = r.Scan(&c.CallID, &c.Out, &c.Payer, &c.Caller, &c.Started, &c.By, &c.AgencyID, &c.Person, &c.Patient, &c.Facts, &c.Proof, &c.Told, &c.Reasons, &c.Note, &c.Outcome, &c.Talk, &c.Back, &c.Ended)
	return
}

// Start opens a call. backID names the promise it keeps, or nothing.
func (s *Store) Start(ctx context.Context, by string, out bool, c desk.Caller, payer, backID string) (*Call, error) {
	by, err := name(by)
	if err != nil {
		return nil, err
	}
	if payer != "" {
		c, out = desk.Caller{Kind: "insurer", Firm: payer}, true
	} else if err := c.Tidy(); err != nil {
		return nil, err
	}
	x := Call{CallID: newID("CALL"), Out: out, Payer: payer, Caller: c, Started: s.Now(), By: by, Back: backID}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if backID != "" {
			// The promise knows whom it was about, so that nobody has to be looked for again. They are still asked who they are.
			if err := tx.QueryRow(ctx, "SELECT agency_id, person, patient FROM calls.backs WHERE back_id = $1 AND done_at IS NULL", backID).Scan(&x.AgencyID, &x.Person, &x.Patient); errors.Is(err, pgx.ErrNoRows) {
				return no(409, "done", "Somebody has made this call already.")
			} else if err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, "INSERT INTO calls.calls (call_id, out, payer_key, caller, started_at, by, back_id, agency_id, person, patient) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)", x.CallID, out, payer, c, x.Started, by, backID, x.AgencyID, x.Person, x.Patient)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Call(ctx, x.CallID)
}

// Call reads one, with what was added later.
func (s *Store) Call(ctx context.Context, id string) (*Call, error) {
	rows, err := s.DB.Query(ctx, "SELECT "+columns+" FROM calls.calls WHERE call_id = $1", id)
	if err != nil {
		return nil, err
	}
	c, err := pgx.CollectExactlyOneRow(rows, scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "not_found", "There is no such call.")
	} else if err != nil {
		return nil, err
	}
	rows, err = s.DB.Query(ctx, "SELECT at, by, text FROM calls.notes WHERE call_id = $1 ORDER BY seq", id)
	if err != nil {
		return nil, err
	}
	c.Later, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Note])
	return &c, err
}

// change runs f on a call that is still going on, one at a time.
func (s *Store) change(ctx context.Context, id string, f func(pgx.Tx, *Call) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT "+columns+" FROM calls.calls WHERE call_id = $1 FOR UPDATE", id)
		if err != nil {
			return err
		}
		c, err := pgx.CollectExactlyOneRow(rows, scan)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(404, "not_found", "There is no such call.")
		} else if err != nil {
			return err
		}
		if c.Ended != nil {
			return no(409, "ended", "This call has ended. Add a note to it instead.")
		}
		return f(tx, &c)
	})
}

// Check holds answers against the books and says what may be said. The answers are not kept, only whether they matched.
func (s *Store) Check(ctx context.Context, id, agency, person string, said map[string]string, proof string) (*Call, desk.May, error) {
	var may desk.May
	p, err := s.Person(ctx, agency, person)
	if err != nil {
		return nil, may, err
	}
	proof = strings.TrimSpace(proof)
	if len([]rune(proof)) > 500 {
		return nil, may, no(400, "proof", "This is too long. Say in short where the paper lies, or when and how the patient said yes.")
	}
	err = s.change(ctx, id, func(tx pgx.Tx, c *Call) error {
		if c.Payer != "" {
			return no(409, "insurer", "This is a call to an insurer about its claims.")
		}
		wrong := 0
		for _, f := range c.Facts {
			if !f.Good {
				wrong++
			}
		}
		if (c.AgencyID != agency || c.Person != person) && c.Person != "" {
			// Another patient: what matched for the last one says nothing here. What did not match still counts against the caller.
			c.Facts = slices.DeleteFunc(c.Facts, func(f desk.Fact) bool { return f.Good })
			c.Proof = ""
		}
		for _, k := range desk.Facts {
			if v := strings.TrimSpace(said[k.ID]); v != "" && wrong < desk.Tries {
				good := desk.Hold(p, k.ID, v, s.Today())
				if !good {
					wrong++
				} else if slices.Contains(c.Facts, desk.Fact{What: k.ID, Good: true}) {
					continue
				}
				c.Facts = append(c.Facts, desk.Fact{What: k.ID, Good: good})
			}
		}
		if proof != "" {
			c.Proof = proof
		}
		may = desk.Decide(c.Caller.Kind, desk.Passed(c.Facts), c.Proof, p, s.Today())
		_, err := tx.Exec(ctx, "UPDATE calls.calls SET agency_id = $2, person = $3, patient = $4, facts = $5, proof = $6, told = CASE WHEN $7 = 'nothing' THEN told ELSE $7 END WHERE call_id = $1", id, agency, person, p.First+" "+p.Last, c.Facts, c.Proof, may.Level)
		return err
	})
	if err != nil {
		return nil, may, err
	}
	c, err := s.Call(ctx, id)
	return c, may, err
}

// Before is an earlier call about the same patient.
type Before struct {
	CallID  string      `json:"call_id"`
	At      time.Time   `json:"started_at"`
	By      string      `json:"by"`
	Out     bool        `json:"we_called"`
	Caller  desk.Caller `json:"caller"`
	Reasons []string    `json:"reasons"`
	Note    string      `json:"note"`
	Outcome string      `json:"outcome"`
	Proof   string      `json:"proof"`
}

// Told is what may be said now, ride by ride.
type Told struct {
	May     desk.May    `json:"may"`
	Agency  string      `json:"agency"`
	ID      string      `json:"agency_id"`
	Phone   string      `json:"agency_phone"`
	Patient string      `json:"patient"`
	Lang    string      `json:"language"`
	Owes    int64       `json:"owes_cents"`
	Rides   []desk.Told `json:"rides"`
	Contact *Contact    `json:"contact,omitempty"`
	Before  []Before    `json:"before"`
	Wishes  []string    `json:"wishes"`   // what the patient asked for, once
	Left    int         `json:"left_out"` // rides that this caller must not hear of
	Unasked bool        `json:"unasked"`  // Privacy did not answer
	// Rides that were never billed to the insurer on the line, and to whom they were.
	NotTheirs int      `json:"not_theirs"`
	Others    []string `json:"others"`
	trips     []string
}

// Contact is what we have on file. It is there to be compared with what the caller says, not to be read aloud.
type Contact struct {
	Street string   `json:"street"`
	City   string   `json:"city"`
	State  string   `json:"state"`
	Zip    string   `json:"zip"`
	Phones []string `json:"phones"`
}

// Trips are the rides that were shown.
func (t *Told) Trips() []string { return t.trips }

// Tell gives what may be said on a call, or why nothing may.
func (s *Store) Tell(ctx context.Context, c *Call, lang string) (*Told, error) {
	if c.Person == "" {
		return nil, no(409, "nobody", "Look up the patient first.")
	}
	p, err := s.Person(ctx, c.AgencyID, c.Person)
	if err != nil {
		return nil, err
	}
	out := &Told{May: desk.Decide(c.Caller.Kind, desk.Passed(c.Facts), c.Proof, p, s.Today()), Rides: []desk.Told{}, Before: []Before{}, Wishes: []string{}, Others: []string{}, Patient: c.Patient, Lang: lang, ID: c.AgencyID}
	a := s.Agency(c.AgencyID)
	if a == nil {
		return nil, no(404, "not_found", "This agency is not in the setup any more.")
	}
	out.Agency, out.Phone = a.Name, a.Phone
	if out.May.Level == desk.Nothing {
		return out, nil
	}
	if lang == "" {
		out.Lang = "en"
		if p.Language == "es" {
			out.Lang = "es"
		}
	}
	wishes := make([]desk.Wish, len(p.Trips))
	if s.Wishes != nil {
		q := make([]desk.Question, len(p.Trips))
		for i, t := range p.Trips {
			q[i] = desk.Before(c.Caller, p, t.TripID)
		}
		got, err := s.Wishes(ctx, c.AgencyID, q)
		if err != nil || len(got) != len(q) {
			slog.Warn("privacy was not asked what the patient wanted", "call", c.CallID, "error", err)
			out.Unasked = true
		} else {
			wishes = got
		}
	}
	for i := range p.Trips {
		for _, w := range wishes[i].Lines() {
			if !slices.Contains(out.Wishes, w) {
				out.Wishes = append(out.Wishes, w)
			}
		}
		if wishes[i].Go == "no" {
			out.Left++
			continue
		}
		if c.Caller.Kind == "insurer" {
			if mine, others := desk.Billed(c.Caller.Firm, &p.Trips[i], a); !mine {
				out.NotTheirs++
				for _, x := range others {
					if !slices.Contains(out.Others, x) {
						out.Others = append(out.Others, x)
					}
				}
				continue
			}
		}
		t := desk.Tell(p, &p.Trips[i], a, c.Caller.Kind, out.May.Level, out.Lang, s.Today())
		if t.State == "pay" || t.State == "plan" || t.State == "hold" {
			out.Owes += t.Owes
		}
		out.Rides = append(out.Rides, t)
		out.trips = append(out.trips, t.TripID)
	}
	if out.May.Level == desk.All {
		out.Contact = &Contact{p.Street, p.City, p.State, p.Zip, p.Phones}
	}
	rows, err := s.DB.Query(ctx, "SELECT "+columns+" FROM calls.calls WHERE agency_id = $1 AND person = $2 AND call_id <> $3 AND ended_at IS NOT NULL ORDER BY started_at DESC LIMIT 20", c.AgencyID, c.Person, c.CallID)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, scan)
	for _, x := range list {
		out.Before = append(out.Before, Before{x.CallID, x.Started, x.By, x.Out, x.Caller, x.Reasons, x.Note, x.Outcome, x.Proof})
	}
	return out, err
}

// End closes a call and writes down a promise.
func (s *Store) End(ctx context.Context, id string, e desk.Ending) (*Call, error) {
	err := s.change(ctx, id, func(tx pgx.Tx, c *Call) error {
		if c.Payer != "" {
			return no(409, "insurer", "End this call on the insurer's page.")
		}
		if err := e.Tidy(c.Caller, c.Out, s.Today()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE calls.calls SET reasons = $2, note = $3, outcome = $4, ended_at = $5 WHERE call_id = $1", id, some(e.Reasons), e.Note, e.Outcome, s.Now()); err != nil {
			return err
		}
		if c.Back != "" {
			// A machine or nobody: the promise still stands.
			q, args := "UPDATE calls.backs SET tries = tries + 1 WHERE back_id = $1 AND done_at IS NULL", []any{c.Back}
			if e.Outcome != "nobody" && e.Outcome != "voicemail" && e.Outcome != "ended" {
				var b desk.Back
				if err := tx.QueryRow(ctx, "SELECT doc FROM calls.backs WHERE back_id = $1", c.Back).Scan(&b); err != nil {
					return err
				}
				q, args = "UPDATE calls.backs SET tries = tries + 1, done_at = $2, done_by = $3, done_how = 'called', in_time = $4 WHERE back_id = $1 AND done_at IS NULL", append(args, s.Now(), c.By, !b.Late(c.Started.In(s.Zone)))
			}
			if _, err := tx.Exec(ctx, q, args...); err != nil {
				return err
			}
		}
		if e.Back != nil {
			_, err := tx.Exec(ctx, "INSERT INTO calls.backs (back_id, call_id, agency_id, person, patient, kind, doc) VALUES ($1,$2,$3,$4,$5,$6,$7)", newID("BACK"), id, c.AgencyID, c.Person, c.Patient, c.Caller.Kind, e.Back)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Call(ctx, id)
}

// AddNote adds to a call that has ended.
func (s *Store) AddNote(ctx context.Context, id, by, text string) error {
	by, err := name(by)
	if err != nil {
		return err
	}
	if text = strings.TrimSpace(text); text == "" || len([]rune(text)) > 4000 {
		return no(400, "text", "Write a note of up to 4,000 letters.")
	}
	_, err = s.DB.Exec(ctx, "INSERT INTO calls.notes (call_id, at, by, text) VALUES ($1,$2,$3,$4)", id, s.Now(), by, text)
	return err
}

// Promise is a call back that is still open.
type Promise struct {
	BackID   string    `json:"back_id"`
	CallID   string    `json:"call_id"`
	AgencyID string    `json:"agency_id"`
	Patient  string    `json:"patient"`
	Kind     string    `json:"kind"`
	Back     desk.Back `json:"back"`
	Tries    int       `json:"tries"`
	Late     bool      `json:"late"`
	By       string    `json:"promised_by"`
}

// Promises lists them, the late ones first.
func (s *Store) Promises(ctx context.Context, scope []string) ([]Promise, error) {
	rows, err := s.DB.Query(ctx, "SELECT b.back_id, b.call_id, b.agency_id, b.patient, b.kind, b.doc, b.tries, false, c.by FROM calls.backs b JOIN calls.calls c USING (call_id) WHERE b.done_at IS NULL AND (b.agency_id = '' OR b.agency_id = ANY($1)) ORDER BY b.doc->>'on', coalesce(nullif(b.doc->>'until', ''), '17:00'), b.back_id", scope)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Promise])
	now := s.Now().In(s.Zone)
	for i := range list {
		list[i].Late = list[i].Back.Late(now)
	}
	return list, err
}

// PromiseOf finds the agency of a promise.
func (s *Store) PromiseOf(ctx context.Context, id string) (agency string, err error) {
	err = s.DB.QueryRow(ctx, "SELECT agency_id FROM calls.backs WHERE back_id = $1", id).Scan(&agency)
	if errors.Is(err, pgx.ErrNoRows) {
		err = no(404, "not_found", "There is no such promise.")
	}
	return
}

// Settle ends a promise without a call, or moves it. Both say why, on the call where it was made.
func (s *Store) Settle(ctx context.Context, id, by, why string, move *desk.Back) error {
	by, err := name(by)
	if err != nil {
		return err
	}
	if why = strings.TrimSpace(why); why == "" || len([]rune(why)) > 500 {
		return no(400, "why", "Say why, in a sentence.")
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var call string
		var old desk.Back
		err := tx.QueryRow(ctx, "SELECT call_id, doc FROM calls.backs WHERE back_id = $1 AND done_at IS NULL FOR UPDATE", id).Scan(&call, &old)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(409, "done", "This is settled already.")
		} else if err != nil {
			return err
		}
		text := "The call back was taken off the list: " + why
		if move != nil {
			n := old
			n.On, n.Until = move.On, move.Until
			if err := n.Tidy(s.Today()); err != nil {
				return err
			}
			text = "The call back moved from " + old.On + " to " + n.On + ": " + why
			_, err = tx.Exec(ctx, "UPDATE calls.backs SET doc = $2 WHERE back_id = $1", id, n)
		} else {
			_, err = tx.Exec(ctx, "UPDATE calls.backs SET done_at = $2, done_by = $3, done_how = $4 WHERE back_id = $1", id, s.Now(), by, why)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "INSERT INTO calls.notes (call_id, at, by, text) VALUES ($1,$2,$3,$4)", call, s.Now(), by, text)
		return err
	})
}

// Filter picks calls for a list.
type Filter struct {
	Scope    []string
	From, To string // days
	Kind     string
	Open     bool
	Before   string // the call to go on after
}

// List gives calls, the newest first, a hundred at a time.
func (s *Store) List(ctx context.Context, f Filter) ([]Call, bool, error) {
	from, to := time.Time{}, s.Now().Add(time.Hour)
	for _, x := range []struct {
		s   string
		t   *time.Time
		add int
	}{{f.From, &from, 0}, {f.To, &to, 1}} {
		if x.s != "" {
			d, err := time.ParseInLocation(time.DateOnly, x.s, s.Zone)
			if err != nil {
				return nil, false, no(400, "day", "Write days like 2026-12-30.")
			}
			*x.t = d.AddDate(0, 0, x.add)
		}
	}
	rows, err := s.DB.Query(ctx, "SELECT "+columns+` FROM calls.calls c WHERE (agency_id = '' OR agency_id = ANY($1)) AND started_at >= $2 AND started_at < $3 AND ($4 = '' OR caller->>'kind' = $4 OR $4 = 'insurers' AND payer_key <> '')
		AND (NOT $5 OR ended_at IS NULL) AND ($6 = '' OR (started_at, call_id) < (SELECT started_at, call_id FROM calls.calls WHERE call_id = $6)) ORDER BY started_at DESC, call_id DESC LIMIT 101`, f.Scope, from, to, f.Kind, f.Open, f.Before)
	if err != nil {
		return nil, false, err
	}
	list, err := pgx.CollectRows(rows, scan)
	if len(list) > 100 {
		return list[:100], true, err
	}
	return list, false, err
}

var _ books.Books = (*books.Joined)(nil)
