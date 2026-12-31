package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/quality/chart"
	"loadedmile/quality/measure"
	"loadedmile/state/nemsis"
)

// Answer is one answered question. The question's words are kept with it, because the
// director may change them later.
type Answer struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Answer string `json:"answer"` // yes, no, na or blank
	Note   string `json:"note"`
}

// Review is one chart's place in the work.
type Review struct {
	TripID      string          `json:"trip_id" db:"trip_id"`
	RunNumber   string          `json:"run_number" db:"run_number"`
	ServiceDate string          `json:"service_date" db:"service_date"`
	Unit        string          `json:"unit" db:"unit"`
	About       string          `json:"about" db:"about"`
	Crew        []string        `json:"crew" db:"crew"`
	Status      string          `json:"status" db:"status"`
	Reasons     []measure.Found `json:"reasons" db:"reasons"`
	First       bool            `json:"first" db:"first"`
	Due         string          `json:"due" db:"due"`
	Late        bool            `json:"late" db:"late"`
	PersonID    *string         `json:"person_id" db:"person_id"`
	Outcome     string          `json:"outcome" db:"outcome"`
	DoneAt      *time.Time      `json:"done_at" db:"done_at"`
	News        bool            `json:"news" db:"news"`       // the crew answered and nobody has looked since
	Changed     bool            `json:"changed" db:"changed"` // the chart was changed after it was looked at
}

const reviewCols = `r.trip_id, c.run_number, to_char(c.service_date,'YYYY-MM-DD') AS service_date, c.unit, c.about, c.crew, r.status, r.reasons, r.first, to_char(r.due,'YYYY-MM-DD') AS due, r.status<>'done' AND r.due<@today::date AS late, r.person_id, r.outcome, r.done_at, r.news IS NOT NULL AS news, r.version IS NOT NULL AND r.version<>c.version AS changed`

// Find is what to list.
type Find struct {
	Status string // waiting, mine, open, director, done, news
	Reason string
	Crew   string
	Words  string
	From   int
}

const pageSize = 50

// Reviews lists reviews for the people who do them.
func (s *Server) Reviews(ctx context.Context, p *Person, f Find) (list []Review, more bool, err error) {
	where := map[string]string{"waiting": `r.status='waiting'`, "mine": `r.status IN ('open') AND r.person_id=@me`, "open": `r.status='open'`, "director": `r.status='director'`, "done": `r.status='done'`, "news": `r.news IS NOT NULL`, "": `true`}[f.Status]
	if where == "" {
		return nil, false, no(400, "bad_status", "There is no such list.")
	}
	order := `r.first DESC, r.due, r.trip_id`
	if f.Status == "done" || f.Status == "" {
		order = `r.done_at DESC NULLS LAST, r.trip_id`
	}
	reason, _ := json.Marshal([]map[string]string{{"code": f.Reason}}) //nolint:errcheck // text is always JSON
	rows, err := s.DB.Query(ctx, `SELECT `+reviewCols+` FROM quality.reviews r JOIN quality.charts c USING (agency_id, trip_id)
		WHERE r.agency_id=@agency AND `+where+` AND (@reason='' OR r.reasons @> @json::jsonb) AND (@crew='' OR c.crew @> ARRAY[@crew])
		AND (@words='' OR position(lower(@words) in lower(c.run_number||' '||c.about||' '||c.unit||' '||to_char(c.service_date,'YYYY-MM-DD')||' '||r.trip_id))>0)
		ORDER BY `+order+` LIMIT @most OFFSET @from`,
		pgx.NamedArgs{"agency": p.AgencyID, "today": s.today(), "me": p.PersonID, "reason": f.Reason, "json": string(reason), "crew": f.Crew, "words": strings.TrimSpace(f.Words), "most": pageSize + 1, "from": max(f.From, 0)})
	if err != nil {
		return nil, false, err
	}
	list, err = pgx.CollectRows(rows, pgx.RowToStructByName[Review])
	if err != nil {
		return nil, false, err
	}
	if len(list) > pageSize {
		return list[:pageSize], true, nil
	}
	return list, false, nil
}

// Note is something a person wrote about a review.
type Note struct {
	NoteID int64     `json:"note_id"`
	At     time.Time `json:"at"`
	By     string    `json:"by"`
	Kind   string    `json:"kind"` // team, crew or answer
	Body   string    `json:"body"`
}

// Task is something to do because of a review, or by itself.
type Task struct {
	TaskID    string     `json:"task_id" db:"task_id"`
	TripID    string     `json:"trip_id" db:"trip_id"`
	RunNumber string     `json:"run_number" db:"run_number"`
	CrewID    string     `json:"crew_id" db:"crew_id"`
	What      string     `json:"what" db:"what"`
	Due       string     `json:"due" db:"due"`
	Late      bool       `json:"late" db:"late"`
	MadeBy    string     `json:"made_by" db:"made_by"`
	DoneAt    *time.Time `json:"done_at" db:"done_at"`
	DoneBy    string     `json:"done_by" db:"done_by"`
	Note      string     `json:"note" db:"note"`
}

// Whole is everything about one review.
type Whole struct {
	Review
	Mine      bool             `json:"mine"`    // this person has it
	Own       bool             `json:"own"`     // this person was on the call, so somebody else has to review it
	Answers   []Answer         `json:"answers"` //
	Edits     int              `json:"edits"`   // goes up with each save
	SentUpBy  string           `json:"sent_up_by"`
	DoneBy    string           `json:"done_by"`
	Notes     []Note           `json:"notes"`
	Tasks     []Task           `json:"tasks"`
	Chart     chart.View       `json:"chart"`
	Story     chart.Story      `json:"story"`
	Measures  []measure.Result `json:"measures"`
	Changes   []string         `json:"changes"` // in the chart, since it was looked at
	Questions []Question       `json:"questions"`
}

var errNoReview = no(404, "no_review", "There is no such review.")

func (s *Server) file(ctx context.Context, agency, trip string, version int) (*nemsis.Node, error) {
	var b []byte
	err := s.DB.QueryRow(ctx, `SELECT file FROM quality.files WHERE agency_id=$1 AND trip_id=$2 AND ($3=0 OR version=$3) ORDER BY version DESC LIMIT 1`, agency, trip, version).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "no_chart", "There is no such chart.")
	}
	if err != nil {
		return nil, err
	}
	return open(b)
}

// inFile puts a report back in a whole file, which is what the measures read.
func inFile(r *nemsis.Node) *nemsis.Node {
	return &nemsis.Node{Name: "EMSDataSet", Kids: []*nemsis.Node{{Name: "Header", Kids: []*nemsis.Node{r}}}}
}

// Look gives one review, and writes down that this person looked at the chart.
func (s *Server) Look(ctx context.Context, p *Person, trip string) (*Whole, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+reviewCols+` FROM quality.reviews r JOIN quality.charts c USING (agency_id, trip_id) WHERE r.agency_id=@agency AND r.trip_id=@trip`, pgx.NamedArgs{"agency": p.AgencyID, "trip": trip, "today": s.today()})
	if err != nil {
		return nil, err
	}
	r, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[Review])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoReview
	}
	if err != nil {
		return nil, err
	}
	w := &Whole{Review: r, Changes: []string{}}
	var version, saw int
	if err := s.DB.QueryRow(ctx, `SELECT r.answers, r.edits, coalesce(u.name,''), coalesce(d.name,''), c.version, coalesce(r.version,0) FROM quality.reviews r JOIN quality.charts c USING (agency_id, trip_id)
		LEFT JOIN quality.people u ON u.person_id=r.sent_up_by LEFT JOIN quality.people d ON d.person_id=r.done_by WHERE r.agency_id=$1 AND r.trip_id=$2`, p.AgencyID, trip).Scan(&w.Answers, &w.Edits, &w.SentUpBy, &w.DoneBy, &version, &saw); err != nil {
		return nil, err
	}
	w.Mine = r.PersonID != nil && *r.PersonID == p.PersonID
	w.Own = p.CrewID != "" && slices.Contains(r.Crew, p.CrewID)
	set, _, err := s.settings(ctx, s.DB, p.AgencyID)
	if err != nil {
		return nil, err
	}
	w.Questions = set.Questions
	node, err := s.file(ctx, p.AgencyID, trip, version)
	if err != nil {
		return nil, err
	}
	if saw > 0 && saw != version {
		old, err := s.file(ctx, p.AgencyID, trip, saw)
		if err != nil {
			return nil, err
		}
		def := nemsis.D().Care.Kid("Header").Kid("PatientCareReport")
		w.Changes = nemsis.ChangesIn(def, nemsis.ToJSON(def, old), nemsis.ToJSON(def, node))
	}
	facts := measure.Read(inFile(node))[0]
	w.Story, w.Measures = chart.Tell(facts), measure.Look(facts)
	w.Chart = chart.Look(node)
	if w.Notes, err = s.notes(ctx, p.AgencyID, trip, false); err != nil {
		return nil, err
	}
	if w.Tasks, err = s.tasks(ctx, `t.agency_id=$1 AND t.trip_id=$3`, p.AgencyID, s.today(), trip); err != nil {
		return nil, err
	}
	if r.News { // now somebody has looked
		if _, err := s.DB.Exec(ctx, `UPDATE quality.reviews SET news=NULL WHERE agency_id=$1 AND trip_id=$2`, p.AgencyID, trip); err != nil {
			return nil, err
		}
	}
	return w, s.looked(ctx, p, trip)
}

// looked writes down who saw a chart, once in ten minutes.
func (s *Server) looked(ctx context.Context, p *Person, trip string) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO quality.events (agency_id, at, person_id, what, trip_id, detail) SELECT $1,$2,$3,'looked',$4,'null'
		WHERE NOT EXISTS (SELECT 1 FROM quality.events WHERE agency_id=$1 AND trip_id=$4 AND person_id=$3 AND what='looked' AND at>$5)`, p.AgencyID, s.Now(), p.PersonID, trip, s.Now().Add(-10*time.Minute))
	return err
}

func (s *Server) notes(ctx context.Context, agency, trip string, forCrew bool) ([]Note, error) {
	rows, err := s.DB.Query(ctx, `SELECT n.note_id, n.at, CASE WHEN $3 AND p.role='director' THEN 'Medical director' WHEN $3 AND p.role='reviewer' THEN 'Quality reviewer' ELSE p.name END, n.kind, n.body
		FROM quality.notes n JOIN quality.people p USING (person_id) WHERE n.agency_id=$1 AND n.trip_id=$2 AND (NOT $3 OR n.kind<>'team') ORDER BY n.note_id`, agency, trip, forCrew)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Note])
}

func (s *Server) tasks(ctx context.Context, where string, a ...any) ([]Task, error) {
	rows, err := s.DB.Query(ctx, `SELECT t.task_id, t.trip_id, coalesce(c.run_number,'') AS run_number, t.crew_id, t.what, to_char(t.due,'YYYY-MM-DD') AS due, t.done_at IS NULL AND t.due<$2::date AS late, m.name AS made_by, t.done_at, coalesce(d.name,'') AS done_by, t.note
		FROM quality.tasks t JOIN quality.people m ON m.person_id=t.made_by LEFT JOIN quality.people d ON d.person_id=t.done_by LEFT JOIN quality.charts c ON c.agency_id=t.agency_id AND c.trip_id=t.trip_id
		WHERE `+where+` ORDER BY t.done_at IS NOT NULL, t.done_at DESC, t.due, t.task_id LIMIT 500`, a...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[Task])
}

// held is a review as it is while it is being changed.
type held struct {
	status  string
	person  *string
	crew    []string
	edits   int
	answers []Answer
	version int
	outcome string
	sentUp  *string
}

// change does something to one review. f may refuse.
func (s *Server) change(ctx context.Context, p *Person, trip, what string, detail any, f func(pgx.Tx, *held) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var h held
		err := tx.QueryRow(ctx, `SELECT r.status, r.person_id, c.crew, r.edits, r.answers, c.version, r.outcome, r.sent_up_by FROM quality.reviews r JOIN quality.charts c USING (agency_id, trip_id) WHERE r.agency_id=$1 AND r.trip_id=$2 FOR UPDATE OF r`, p.AgencyID, trip).
			Scan(&h.status, &h.person, &h.crew, &h.edits, &h.answers, &h.version, &h.outcome, &h.sentUp)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoReview
		}
		if err != nil {
			return err
		}
		if err := f(tx, &h); err != nil {
			return err
		}
		return s.event(ctx, tx, p, what, trip, detail)
	})
}

func (h *held) isHeldBy(p *Person) bool { return h.person != nil && *h.person == p.PersonID }

var (
	errOwn   = no(403, "own_call", "You were on this call, so somebody else has to review it.")
	errTaken = no(409, "taken", "Somebody else is reviewing this chart.")
)

// Open takes a review, so that two people do not do the same one.
func (s *Server) Open(ctx context.Context, p *Person, trip string) error {
	return s.change(ctx, p, trip, "opened", nil, func(tx pgx.Tx, h *held) error { return s.open(ctx, tx, p, trip, h) })
}

func (s *Server) open(ctx context.Context, tx pgx.Tx, p *Person, trip string, h *held) error {
	if p.CrewID != "" && slices.Contains(h.crew, p.CrewID) {
		return errOwn
	}
	switch h.status {
	case "waiting":
	case "director":
		if p.Role != "director" {
			return no(403, "director_only", "This one is with the medical director.")
		}
	case "open":
		if h.isHeldBy(p) {
			return nil
		}
		if p.Role != "director" { // the director may take over from someone who is away
			return errTaken
		}
	case "done":
		if p.Role != "director" && (h.person == nil || !h.isHeldBy(p)) {
			return no(403, "done", "This review is finished. The medical director can open it again.")
		}
	}
	_, err := tx.Exec(ctx, `UPDATE quality.reviews SET status='open', person_id=$3, opened_at=coalesce(opened_at,$4), version=$5, done_at=NULL, done_by=NULL, outcome='' WHERE agency_id=$1 AND trip_id=$2`, p.AgencyID, trip, p.PersonID, s.Now(), h.version)
	return err
}

// Next takes the review that should come first, skipping the person's own calls.
func (s *Server) Next(ctx context.Context, p *Person) (string, error) {
	var trip string
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var version int
		err := tx.QueryRow(ctx, `SELECT r.trip_id, c.version FROM quality.reviews r JOIN quality.charts c USING (agency_id, trip_id) WHERE r.agency_id=$1 AND (r.status='waiting' OR r.status='director' AND $3) AND ($2='' OR NOT c.crew @> ARRAY[$2]) ORDER BY (r.status='director') DESC, r.first DESC, r.due, r.trip_id LIMIT 1 FOR UPDATE OF r SKIP LOCKED`, p.AgencyID, p.CrewID, p.Role == "director").Scan(&trip, &version)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(404, "none_left", "No chart is waiting for you.")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE quality.reviews SET status='open', person_id=$3, opened_at=coalesce(opened_at,$4), version=$5 WHERE agency_id=$1 AND trip_id=$2`, p.AgencyID, trip, p.PersonID, s.Now(), version); err != nil {
			return err
		}
		return s.event(ctx, tx, p, "opened", trip, nil)
	})
	return trip, err
}

// PutBack lets go of a review. What was answered stays.
func (s *Server) PutBack(ctx context.Context, p *Person, trip string) error {
	return s.change(ctx, p, trip, "put_back", nil, func(tx pgx.Tx, h *held) error {
		if h.status != "open" || !h.isHeldBy(p) && p.Role != "director" {
			return errTaken
		}
		to := "waiting"
		if h.sentUp != nil {
			to = "director"
		}
		_, err := tx.Exec(ctx, `UPDATE quality.reviews SET status=$3, person_id=NULL WHERE agency_id=$1 AND trip_id=$2`, p.AgencyID, trip, to)
		return err
	})
}

// Save keeps the answers so far. edits is the number the person's screen had.
func (s *Server) Save(ctx context.Context, p *Person, trip string, edits int, answers []Answer) (int, error) {
	if len(answers) > 60 {
		return 0, no(400, "too_many", "There are too many answers.")
	}
	for i := range answers {
		a := &answers[i]
		a.ID, a.Text, a.Note = clip(a.ID, 60), clip(a.Text, 300), clip(strings.TrimSpace(a.Note), 2000)
		if !slices.Contains([]string{"", "yes", "no", "na"}, a.Answer) {
			return 0, no(400, "bad_answer", "An answer has to be yes, no or na.")
		}
	}
	if answers == nil {
		answers = []Answer{}
	}
	err := s.change(ctx, p, trip, "saved", answers, func(tx pgx.Tx, h *held) error {
		if h.status != "open" || !h.isHeldBy(p) {
			return errTaken
		}
		if h.edits != edits {
			return &Refusal{409, "changed", "This review was saved from another screen. Here is the newest.", map[string]any{"answers": h.answers, "edits": h.edits}}
		}
		b, err := json.Marshal(answers)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE quality.reviews SET answers=$3, edits=edits+1, saved_at=$4 WHERE agency_id=$1 AND trip_id=$2`, p.AgencyID, trip, b, s.Now())
		return err
	})
	return edits + 1, err
}

// Finish ends a review. A reviewer who has a concern sends it to the medical director
// instead: only a doctor decides about that.
func (s *Server) Finish(ctx context.Context, p *Person, trip, outcome, note string) error {
	note = clip(strings.TrimSpace(note), 4000)
	return s.change(ctx, p, trip, "finished", map[string]string{"outcome": outcome}, func(tx pgx.Tx, h *held) error {
		if h.status != "open" || !h.isHeldBy(p) {
			return errTaken
		}
		set, _, err := s.settings(ctx, tx, p.AgencyID)
		if err != nil {
			return err
		}
		switch outcome {
		case "good", "learn", "concern":
			if outcome == "concern" && p.Role != "director" {
				return no(403, "director_only", "Send this one to the medical director.")
			}
			for _, q := range set.Questions {
				i := slices.IndexFunc(h.answers, func(a Answer) bool { return a.ID == q.ID })
				if i < 0 || h.answers[i].Answer == "" {
					return no(400, "not_answered", "Answer every question first. This one is open: %s", q.Text)
				}
				if h.answers[i].Answer == "no" && h.answers[i].Note == "" {
					return no(400, "no_note", "Say in a few words what you saw for: %s", q.Text)
				}
			}
		case "not_needed":
			if note == "" {
				return no(400, "no_note", "Say in a few words why this chart needs no review.")
			}
		default:
			return no(400, "bad_outcome", "The outcome has to be good, learn, concern or not_needed.")
		}
		if outcome == "learn" || outcome == "concern" {
			// Something to learn has to reach somebody.
			var n int
			if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM quality.notes WHERE agency_id=$1 AND trip_id=$2 AND kind='crew')+(SELECT count(*) FROM quality.tasks WHERE agency_id=$1 AND trip_id=$2)`, p.AgencyID, trip).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return no(400, "nobody_told", "Write to the crew or make a follow-up task first, so that what was learned reaches somebody.")
			}
		}
		if err := s.addNote(ctx, tx, p, trip, "team", note); err != nil {
			return err
		}
		now := s.Now()
		_, err = tx.Exec(ctx, `UPDATE quality.reviews SET status='done', outcome=$3, done_at=$4, done_by=$5, version=$6 WHERE agency_id=$1 AND trip_id=$2`, p.AgencyID, trip, outcome, now, p.PersonID, h.version)
		return err
	})
}

// SendUp gives a review to the medical director.
func (s *Server) SendUp(ctx context.Context, p *Person, trip, note string) error {
	note = clip(strings.TrimSpace(note), 4000)
	if note == "" {
		return no(400, "no_note", "Say in a few words what the medical director should look at.")
	}
	return s.change(ctx, p, trip, "sent_up", nil, func(tx pgx.Tx, h *held) error {
		if h.status != "open" || !h.isHeldBy(p) {
			return errTaken
		}
		if err := s.addNote(ctx, tx, p, trip, "team", note); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE quality.reviews SET status='director', person_id=NULL, sent_up_by=$3 WHERE agency_id=$1 AND trip_id=$2`, p.AgencyID, trip, p.PersonID)
		return err
	})
}

func (s *Server) addNote(ctx context.Context, tx pgx.Tx, p *Person, trip, kind, body string) error {
	if body == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO quality.notes (agency_id, trip_id, at, person_id, kind, body) VALUES ($1,$2,$3,$4,$5,$6)`, p.AgencyID, trip, s.Now(), p.PersonID, kind, body)
	return err
}

// Write adds a note for the team, or a message for the crew of the call.
func (s *Server) Write(ctx context.Context, p *Person, trip, kind, body string) error {
	body = clip(strings.TrimSpace(body), 4000)
	if body == "" {
		return no(400, "no_words", "There is nothing written.")
	}
	if kind != "team" && kind != "crew" {
		return no(400, "bad_kind", "A note is for the team or for the crew.")
	}
	return s.change(ctx, p, trip, "wrote_"+kind, nil, func(tx pgx.Tx, h *held) error {
		if p.CrewID != "" && slices.Contains(h.crew, p.CrewID) {
			return errOwn
		}
		return s.addNote(ctx, tx, p, trip, kind, body)
	})
}

// Pick puts a chart in the queue because a person asks for it.
func (s *Server) Pick(ctx context.Context, p *Person, trip, why string) error {
	why = clip(strings.TrimSpace(why), 300)
	if why == "" {
		return no(400, "no_note", "Say in a few words why this chart should be reviewed.")
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		set, _, err := s.settings(ctx, tx, p.AgencyID)
		if err != nil {
			return err
		}
		var there bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM quality.charts WHERE agency_id=$1 AND trip_id=$2)`, p.AgencyID, trip).Scan(&there); err != nil {
			return err
		}
		if !there {
			return no(404, "no_chart", "There is no such chart.")
		}
		made, err := s.queue(ctx, tx, p.AgencyID, trip, []measure.Found{{Code: "hand", Detail: why}}, true, set, s.Now())
		if err != nil {
			return err
		}
		if !made {
			return no(409, "already", "This chart already has a review.")
		}
		return s.event(ctx, tx, p, "picked", trip, map[string]string{"why": why})
	})
}

// NewTask makes something to do.
func (s *Server) NewTask(ctx context.Context, p *Person, t Task) (string, error) {
	t.What, t.CrewID, t.TripID = clip(strings.TrimSpace(t.What), 500), clip(t.CrewID, 60), clip(t.TripID, 80)
	if t.What == "" {
		return "", no(400, "no_words", "Say what has to be done.")
	}
	if d, err := time.Parse(time.DateOnly, t.Due); err != nil || d.Year() < 2020 || d.Year() > 2100 {
		return "", no(400, "bad_date", "The date has to look like 2026-12-31.")
	}
	id := newID("T")
	return id, pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if t.TripID != "" {
			var crew []string
			err := tx.QueryRow(ctx, `SELECT crew FROM quality.charts WHERE agency_id=$1 AND trip_id=$2`, p.AgencyID, t.TripID).Scan(&crew)
			if errors.Is(err, pgx.ErrNoRows) {
				return no(404, "no_chart", "There is no such chart.")
			}
			if err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO quality.tasks (task_id, agency_id, trip_id, crew_id, what, due, made_at, made_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, id, p.AgencyID, t.TripID, t.CrewID, t.What, t.Due, s.Now(), p.PersonID); err != nil {
			return err
		}
		return s.event(ctx, tx, p, "task_made", t.TripID, map[string]string{"task_id": id, "what": t.What, "due": t.Due, "crew_id": t.CrewID})
	})
}

// DoneTask marks one as done, with how it went.
func (s *Server) DoneTask(ctx context.Context, p *Person, id, note string) error {
	note = clip(strings.TrimSpace(note), 2000)
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var trip string
		err := tx.QueryRow(ctx, `UPDATE quality.tasks SET done_at=$3, done_by=$4, note=$5 WHERE agency_id=$1 AND task_id=$2 AND done_at IS NULL RETURNING trip_id`, p.AgencyID, id, s.Now(), p.PersonID, note).Scan(&trip)
		if errors.Is(err, pgx.ErrNoRows) {
			return no(409, "already", "There is no such open task.")
		}
		if err != nil {
			return err
		}
		return s.event(ctx, tx, p, "task_done", trip, map[string]string{"task_id": id, "note": note})
	})
}

// Letter is feedback as a crew member sees it.
type Letter struct {
	TripID      string `json:"trip_id"`
	RunNumber   string `json:"run_number"`
	ServiceDate string `json:"service_date"`
	About       string `json:"about"`
	New         bool   `json:"new"`
	Notes       []Note `json:"notes"`
}

// Mine is what a crew member sees: messages about their own calls, their own tasks, and
// their own numbers beside the whole agency's.
func (s *Server) Mine(ctx context.Context, p *Person) (map[string]any, error) {
	letters := []Letter{}
	numbers := []Score{}
	tasks := []Task{}
	if p.CrewID != "" {
		rows, err := s.DB.Query(ctx, `SELECT c.trip_id, c.run_number, to_char(c.service_date,'YYYY-MM-DD'), c.about, bool_or(n.kind='crew' AND NOT EXISTS (SELECT 1 FROM quality.seen v WHERE v.note_id=n.note_id AND v.person_id=$3)) FROM quality.charts c JOIN quality.notes n USING (agency_id, trip_id)
			WHERE c.agency_id=$1 AND c.crew @> ARRAY[$2] AND EXISTS (SELECT 1 FROM quality.notes k WHERE k.agency_id=c.agency_id AND k.trip_id=c.trip_id AND k.kind='crew') GROUP BY 1,2,3,4 ORDER BY max(n.note_id) FILTER (WHERE n.kind='crew') DESC LIMIT 200`, p.AgencyID, p.CrewID, p.PersonID)
		if err != nil {
			return nil, err
		}
		letters, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Letter, error) {
			var l Letter
			return l, r.Scan(&l.TripID, &l.RunNumber, &l.ServiceDate, &l.About, &l.New)
		})
		if err != nil {
			return nil, err
		}
		for i := range letters {
			if letters[i].Notes, err = s.notes(ctx, p.AgencyID, letters[i].TripID, true); err != nil {
				return nil, err
			}
		}
		if tasks, err = s.tasks(ctx, `t.agency_id=$1 AND t.crew_id=$3`, p.AgencyID, s.today(), p.CrewID); err != nil {
			return nil, err
		}
		for i := range tasks {
			tasks[i].MadeBy, tasks[i].DoneBy = "", ""
		}
		if numbers, err = s.own(ctx, p); err != nil {
			return nil, err
		}
	}
	return map[string]any{"letters": letters, "tasks": tasks, "numbers": numbers}, nil
}

// onCall makes sure a crew member asks about their own call.
func (s *Server) onCall(ctx context.Context, p *Person, trip string) error {
	var ok bool
	err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM quality.charts c WHERE c.agency_id=$1 AND c.trip_id=$2 AND $3<>'' AND c.crew @> ARRAY[$3] AND EXISTS (SELECT 1 FROM quality.notes n WHERE n.agency_id=c.agency_id AND n.trip_id=c.trip_id AND n.kind='crew'))`, p.AgencyID, trip, p.CrewID).Scan(&ok)
	if err == nil && !ok {
		return no(404, "no_chart", "There is no feedback for you about that call.")
	}
	return err
}

// MyCall gives a crew member the chart that feedback is about, without the review.
func (s *Server) MyCall(ctx context.Context, p *Person, trip string) (map[string]any, error) {
	if err := s.onCall(ctx, p, trip); err != nil {
		return nil, err
	}
	node, err := s.file(ctx, p.AgencyID, trip, 0)
	if err != nil {
		return nil, err
	}
	notes, err := s.notes(ctx, p.AgencyID, trip, true)
	if err != nil {
		return nil, err
	}
	if _, err := s.DB.Exec(ctx, `INSERT INTO quality.seen SELECT note_id, $3, $4 FROM quality.notes WHERE agency_id=$1 AND trip_id=$2 AND kind='crew' ON CONFLICT DO NOTHING`, p.AgencyID, trip, p.PersonID, s.Now()); err != nil {
		return nil, err
	}
	f := measure.Read(inFile(node))[0]
	return map[string]any{"trip_id": trip, "run_number": f.Number, "service_date": f.Date, "about": about(f), "notes": notes, "chart": chart.Look(node), "story": chart.Tell(f)}, s.looked(ctx, p, trip)
}

// Reply is a crew member's answer to feedback.
func (s *Server) Reply(ctx context.Context, p *Person, trip, body string) error {
	body = clip(strings.TrimSpace(body), 4000)
	if body == "" {
		return no(400, "no_words", "There is nothing written.")
	}
	if err := s.onCall(ctx, p, trip); err != nil {
		return err
	}
	return s.change(ctx, p, trip, "answered", nil, func(tx pgx.Tx, h *held) error {
		if err := s.addNote(ctx, tx, p, trip, "answer", body); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE quality.reviews SET news=$3 WHERE agency_id=$1 AND trip_id=$2`, p.AgencyID, trip, s.Now())
		return err
	})
}
