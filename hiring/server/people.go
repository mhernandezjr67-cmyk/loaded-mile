package server

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/hiring/law"
)

// Form is what is known about somebody, apart from the days that the steps depend on.
type Form struct {
	Phone   string `json:"phone"`
	Email   string `json:"email"`
	Source  string `json:"source"`   // how they heard of the job
	StaffID string `json:"staff_id"` // their ID in dispatch, once they have one
	Offer   string `json:"offer"`    // what was offered: pay, hours, place
	Reason  string `json:"reason"`   // why it ended before the first day, or why they left
	Trainer string `json:"trainer"`
}

// Person is somebody on the way from an application to a last day.
type Person struct {
	PersonID string     `json:"person_id"`
	Name     string     `json:"name"`
	Opening  string     `json:"opening_id"`
	Facts    law.Facts  `json:"facts"`
	Form     Form       `json:"form"`
	Version  int        `json:"version"`
	By       string     `json:"by"`
	At       time.Time  `json:"at"`
	Erased   *time.Time `json:"erased_at"`
	Stage    string     `json:"stage"`
	Steps    []Step     `json:"steps"`
	Keep     string     `json:"keep_until"` // their papers; empty while they are here
	KeepWhy  string     `json:"keep_why"`
	Wrong    []string   `json:"wrong"` // what cannot be right, such as a shift after the last day
}

// Step is one thing to do, and whether it was done.
type Step struct {
	law.Step
	Done   string `json:"done_on"`
	Needed bool   `json:"needed"` // false: a person said why it was not
	Note   string `json:"note"`
	By     string `json:"by"`
}

func in(l [][2]string, k string) bool {
	return slices.ContainsFunc(l, func(x [2]string) bool { return x[0] == k })
}

// known is what dispatch said last.
type known struct {
	ok     bool // it ever said something
	staff  map[string]bool
	shifts []Shift
}

func (s *Server) known(ctx context.Context, q db, agency string) (k known, err error) {
	var staff []Member
	k.staff = map[string]bool{}
	err = q.QueryRow(ctx, `SELECT staff IS NOT NULL, coalesce(staff,'[]'), coalesce(shifts,'[]') FROM hiring.agencies WHERE agency_id=$1`, agency).Scan(&k.ok, &staff, &k.shifts)
	for _, m := range staff {
		k.staff[m.StaffID] = true
	}
	return k, err
}

// people reads the people of an agency with all that follows from what is known.
func (s *Server) people(ctx context.Context, q db, agency, more string, a ...any) ([]Person, error) {
	set, _, err := s.settings(ctx, q, agency)
	if err != nil {
		return nil, err
	}
	k, err := s.known(ctx, q, agency)
	if err != nil {
		return nil, err
	}
	args := append([]any{agency}, a...)
	rows, err := q.Query(ctx, `SELECT d.person_id, step, to_char(done_on,'YYYY-MM-DD'), needed, note, d.by_whom FROM hiring.done d JOIN hiring.people p USING (person_id) WHERE p.agency_id=$1 `+more, args...)
	if err != nil {
		return nil, err
	}
	done := map[string]Step{}
	var who, step string
	var d Step
	if _, err := pgx.ForEachRow(rows, []any{&who, &step, &d.Done, &d.Needed, &d.Note, &d.By}, func() error { done[who+"|"+step] = d; return nil }); err != nil {
		return nil, err
	}
	rows, err = q.Query(ctx, `SELECT p.person_id, name, coalesce(opening_id,''), facts, form, version, p.by_whom, p.at, erased_at FROM hiring.people p WHERE p.agency_id=$1 `+more+` ORDER BY name, person_id`, args...)
	if err != nil {
		return nil, err
	}
	today := s.today().Format(isoDay)
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (p Person, err error) {
		err = r.Scan(&p.PersonID, &p.Name, &p.Opening, &p.Facts, &p.Form, &p.Version, &p.By, &p.At, &p.Erased)
		p.Stage, p.Steps, p.Wrong = law.Stage(p.Facts, today), []Step{}, []string{}
		p.Keep, p.KeepWhy = law.Keep(p.Facts, set.Goals)
		if p.Erased != nil {
			return p, err
		}
		for _, x := range law.Steps(p.Facts, set.Goals) {
			y := done[p.PersonID+"|"+x.ID]
			if y.Step = x; y.Done == "" {
				y.Needed = true
			}
			p.Steps = append(p.Steps, y)
		}
		p.check(k, today)
		return p, err
	})
}

// check finds what cannot be right.
func (p *Person) check(k known, today string) {
	f := p.Facts
	if p.Stage == "here" {
		var open []string
		for _, x := range p.Steps {
			if x.Stops && x.Done == "" {
				open = append(open, x.Title)
			}
		}
		if len(open) > 0 {
			p.Wrong = append(p.Wrong, "The first day has begun, and this is still open: "+strings.Join(open, "; ")+".")
		}
	}
	if !k.ok || p.Form.StaffID == "" {
		return
	}
	last := cmp.Or(f.Left, f.Ended)
	n, from := 0, ""
	for _, x := range k.shifts {
		if slices.Contains(x.Crew, p.Form.StaffID) && (last != "" && x.Day > last || last == "" && (f.Start == "" || x.Day < f.Start)) {
			if n++; from == "" || x.Day < from {
				from = x.Day
			}
		}
	}
	shifts := "a shift"
	if n > 1 {
		shifts = "shifts"
	}
	switch {
	case n > 0 && last != "":
		p.Wrong = append(p.Wrong, "Dispatch still has them on "+shifts+" after the last day, from "+from+" on. Find somebody else.")
	case n > 0:
		p.Wrong = append(p.Wrong, "Dispatch has them on "+shifts+" before the first day, from "+from+" on.")
	}
	if p.Stage == "left" && k.staff[p.Form.StaffID] {
		p.Wrong = append(p.Wrong, "Dispatch still lists them as working here. Take them out there.")
	}
	if p.Stage == "here" && !k.staff[p.Form.StaffID] {
		p.Wrong = append(p.Wrong, "Dispatch does not know the staff ID "+p.Form.StaffID+".")
	}
}

func (s *Server) one(ctx context.Context, q db, agency, id string) (Person, error) {
	l, err := s.people(ctx, q, agency, `AND p.person_id=$2`, id)
	if err == nil && len(l) == 0 {
		err = no(404, "no_person", "There is no such person here.")
	}
	if err != nil {
		return Person{}, err
	}
	return l[0], nil
}

// clean refuses what cannot be, and makes the words short enough to keep.
func (s *Server) clean(name *string, f *law.Facts, m *Form) error {
	bad := func(form string, a ...any) error { return no(400, "bad_person", form, a...) }
	if *name = clip(*name, 100); *name == "" {
		return bad("A person needs a name.")
	}
	if !in(law.Jobs, f.Job) {
		return bad("Choose the job.")
	}
	if f.Applied == "" {
		f.Applied = s.today().Format(isoDay)
	}
	for _, d := range []string{f.Applied, f.Talked, f.Offered, f.Start, f.Bad, f.Ended, f.Left, f.Payday} {
		if d != "" {
			if _, err := s.day(d); err != nil {
				return err
			}
		}
	}
	if f.End == "" {
		f.Ended = ""
	}
	if f.Left == "" {
		f.How, f.Payday = "", ""
	}
	today := s.today().Format(isoDay)
	switch {
	case !slices.Contains([]string{"", "not_hired", "declined"}, f.End) || !slices.Contains([]string{"", "quit", "let_go"}, f.How):
		return bad("One of the choices is not in the list.")
	case max(f.Applied, f.Talked, f.Offered, f.Bad, f.Ended) > today:
		return bad("What already happened cannot be on a day to come.")
	case f.Start != "" && f.Start < f.Applied:
		return bad("The first day comes after the application.")
	case f.End != "" && f.Ended == "":
		return bad("Say on which day it was decided.")
	case f.End != "" && f.Start != "" && f.Start <= f.Ended:
		return bad("They began before that. Write down their last day instead.")
	case f.Known && f.Start == "":
		return bad("Say on which day they began to work here, about.")
	case f.Left != "" && f.Start == "":
		return bad("Somebody who never began cannot leave. Say that it came to nothing instead.")
	case f.Left != "" && f.Left < f.Start:
		return bad("The last day comes after the first.")
	case f.Left != "" && f.How == "":
		return bad("Say whether they left by themselves or were let go. The day of the last pay depends on it.")
	case f.Payday != "" && f.Payday < f.Left:
		return bad("The next payday comes after the last day.")
	}
	for _, t := range []struct {
		p *string
		n int
	}{{&m.Phone, 60}, {&m.Email, 200}, {&m.Source, 200}, {&m.StaffID, 60}, {&m.Offer, 1000}, {&m.Reason, 1000}, {&m.Trainer, 100}} {
		*t.p = clip(*t.p, t.n)
	}
	return nil
}

// Add begins with a new person: an application, or somebody who works here already.
func (s *Server) Add(ctx context.Context, agency, who, name, opening string, f law.Facts, m Form) (string, error) {
	if err := s.clean(&name, &f, &m); err != nil {
		return "", err
	}
	id := newID("PER")
	return id, s.do(ctx, agency, who, "person", id, "", func(tx pgx.Tx) error {
		if err := s.opening(ctx, tx, agency, opening); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO hiring.people (person_id, agency_id, name, opening_id, facts, form, by_whom, at) VALUES ($1,$2,$3,nullif($4,''),$5,$6,$7,$8)`, id, agency, name, opening, f, m, who, s.Now())
		return err
	})
}

func (s *Server) opening(ctx context.Context, tx pgx.Tx, agency, id string) error {
	if id == "" {
		return nil
	}
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM hiring.openings WHERE agency_id=$1 AND opening_id=$2)`, agency, id).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return no(404, "no_opening", "There is no such opening.")
	}
	return nil
}

// Save changes somebody's page. The state before is kept.
func (s *Server) Save(ctx context.Context, agency, who, id string, version int, name, opening string, f law.Facts, m Form) error {
	if err := s.clean(&name, &f, &m); err != nil {
		return err
	}
	return s.do(ctx, agency, who, "changed", id, "", func(tx pgx.Tx) error {
		old, err := s.one(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if old.Erased != nil {
			return no(409, "erased", "This page was erased.")
		}
		if old.Version != version {
			return no(409, "changed", "Somebody else changed this while you were working on it. Load it again.")
		}
		if err := s.opening(ctx, tx, agency, opening); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO hiring.versions SELECT person_id, version, name, facts, form, $2, $3 FROM hiring.people WHERE person_id=$1`, id, who, s.Now()); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE hiring.people SET name=$2, opening_id=nullif($3,''), facts=$4, form=$5, version=version+1 WHERE person_id=$1`, id, name, opening, f, m)
		return err
	})
}

// Did says that a step was done, on which day, or why it was not needed.
func (s *Server) Did(ctx context.Context, agency, who, id, step, on string, needed bool, note string) error {
	note = clip(note, 500)
	if on == "" {
		on = s.today().Format(isoDay)
	}
	if _, err := s.day(on); err != nil {
		return err
	}
	if !needed && note == "" {
		return no(400, "no_why", "Say why it was not needed.")
	}
	if on > s.today().Format(isoDay) {
		return no(400, "bad_day", "This day is still to come.")
	}
	return s.do(ctx, agency, "", "", "", "", func(tx pgx.Tx) error {
		p, err := s.one(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(p.Steps, func(x Step) bool { return x.ID == step })
		if i < 0 {
			return no(404, "no_step", "There is no such step.")
		}
		if err := s.event(ctx, tx, agency, who, "step", id, p.Steps[i].Title); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO hiring.done VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (person_id, step) DO UPDATE SET done_on=EXCLUDED.done_on, needed=EXCLUDED.needed, note=EXCLUDED.note, by_whom=EXCLUDED.by_whom, at=EXCLUDED.at`, id, step, on, needed, note, who, s.Now())
		return err
	})
}

// Undo says that a step was not done after all.
func (s *Server) Undo(ctx context.Context, agency, who, id, step string) error {
	return s.do(ctx, agency, "", "", "", "", func(tx pgx.Tx) error {
		p, err := s.one(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		title := step
		for _, x := range p.Steps {
			if x.ID == step {
				title = x.Title
			}
		}
		if err := s.event(ctx, tx, agency, who, "step_undone", id, title); err != nil {
			return err
		}
		got, err := tx.Exec(ctx, `DELETE FROM hiring.done WHERE person_id=$1 AND step=$2`, id, step)
		if err == nil && got.RowsAffected() == 0 {
			return no(404, "no_step", "It was not marked.")
		}
		return err
	})
}

// Note keeps what somebody wrote about a person.
func (s *Server) Note(ctx context.Context, agency, who, id, words string) (string, error) {
	if words = clip(words, 5000); words == "" {
		return "", no(400, "no_words", "The note is empty.")
	}
	n := newID("NOT")
	return n, s.do(ctx, agency, who, "note", id, "", func(tx pgx.Tx) error {
		if err := s.open(ctx, tx, agency, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO hiring.notes VALUES ($1,$2,$3,$4,$5)`, n, id, words, who, s.Now())
		return err
	})
}

func (s *Server) open(ctx context.Context, tx pgx.Tx, agency, id string) error {
	p, err := s.one(ctx, tx, agency, id)
	if err == nil && p.Erased != nil {
		err = no(409, "erased", "This page was erased.")
	}
	return err
}

// Erase empties a page whose papers need not be kept any more. The name goes too. What stays
// is that there was somebody, for the record of use and the numbers.
func (s *Server) Erase(ctx context.Context, agency, who, id string) error {
	return s.do(ctx, agency, who, "erased", id, "", func(tx pgx.Tx) error {
		p, err := s.one(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if p.Erased != nil {
			return no(409, "erased", "This page was erased already.")
		}
		if p.Keep == "" || p.Keep >= s.today().Format(isoDay) {
			return no(409, "too_soon", "These papers have to be kept until %s.", cmp.Or(p.Keep, "the person has left"))
		}
		f := p.Facts
		left := law.Facts{Job: f.Job, Applied: f.Applied, Offered: f.Offered, Start: f.Start, End: f.End, Ended: f.Ended, Left: f.Left, How: f.How}
		if _, err := tx.Exec(ctx, `UPDATE hiring.people SET name='Erased', facts=$2, form=$3, version=version+1, erased_at=$4 WHERE person_id=$1`, id, left, Form{}, s.Now()); err != nil {
			return err
		}
		for _, t := range []string{"versions", "files", "notes", "done"} {
			if _, err := tx.Exec(ctx, `DELETE FROM hiring.`+t+` WHERE person_id=$1`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// Opening is a job to fill.
type Opening struct {
	OpeningID string  `json:"opening_id"`
	Title     string  `json:"title"`
	Job       string  `json:"job"`
	Wanted    int     `json:"wanted"`
	Words     string  `json:"words"`
	Since     string  `json:"since"`
	Closed    *string `json:"closed_on"`
}

// SaveOpening adds an opening, or changes one that has an ID.
func (s *Server) SaveOpening(ctx context.Context, agency, who string, o Opening) (string, error) {
	if o.Title, o.Words = clip(o.Title, 100), clip(o.Words, 2000); o.Title == "" || !in(law.Jobs, o.Job) || o.Wanted < 1 || o.Wanted > 999 {
		return "", no(400, "bad_opening", "An opening needs a title, a job, and how many people you look for.")
	}
	if o.Since == "" {
		o.Since = s.today().Format(isoDay)
	}
	if o.Closed != nil && *o.Closed == "" {
		o.Closed = nil
	}
	for _, d := range []*string{&o.Since, o.Closed} {
		if d != nil {
			if _, err := s.day(*d); err != nil {
				return "", err
			}
		}
	}
	id := o.OpeningID
	if id == "" {
		id = newID("OPN")
	}
	return id, s.do(ctx, agency, who, "opening", "", id, func(tx pgx.Tx) error {
		if o.OpeningID != "" {
			if err := s.opening(ctx, tx, agency, id); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO hiring.openings VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT (opening_id) DO UPDATE SET title=EXCLUDED.title, job=EXCLUDED.job, wanted=EXCLUDED.wanted, words=EXCLUDED.words, since=EXCLUDED.since, closed_on=EXCLUDED.closed_on`, id, agency, o.Title, o.Job, o.Wanted, o.Words, o.Since, o.Closed)
		return err
	})
}

func (s *Server) openings(ctx context.Context, agency string) ([]Opening, error) {
	rows, err := s.DB.Query(ctx, `SELECT opening_id, title, job, wanted, words, to_char(since,'YYYY-MM-DD'), to_char(closed_on,'YYYY-MM-DD') FROM hiring.openings WHERE agency_id=$1 ORDER BY closed_on IS NOT NULL, since DESC, title`, agency)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Opening])
	if l == nil {
		l = []Opening{}
	}
	return l, err
}

// People gives everybody, the openings, and what is wrong with dispatch.
func (s *Server) People(ctx context.Context, agency string) (map[string]any, error) {
	l, err := s.people(ctx, s.DB, agency, ``)
	if err != nil {
		return nil, err
	}
	o, err := s.openings(ctx, agency)
	if err != nil {
		return nil, err
	}
	var trouble string
	err = s.DB.QueryRow(ctx, `SELECT trouble FROM hiring.agencies WHERE agency_id=$1`, agency).Scan(&trouble)
	return map[string]any{"people": l, "openings": o, "trouble": trouble}, err
}

// Due counts what is open and due within a week, for the first page of the shared sign-in.
func (s *Server) Due(ctx context.Context, agency string) (map[string]any, error) {
	l, err := s.people(ctx, s.DB, agency, ``)
	if err != nil {
		return nil, err
	}
	type due struct {
		PersonID string `json:"person_id"`
		Name     string `json:"name"`
		Step
	}
	out, wrong := []due{}, 0
	soon := s.today().AddDate(0, 0, 7).Format(isoDay)
	for _, p := range l {
		wrong += len(p.Wrong)
		for _, x := range p.Steps {
			if x.Done == "" && x.Due != "" && x.Due <= soon {
				out = append(out, due{p.PersonID, p.Name, x})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b due) int { return cmp.Compare(a.Due, b.Due) })
	return map[string]any{"due": out, "wrong": wrong}, nil
}

// Numbers says how long hiring takes and who stays, for people who applied or began between two days.
func (s *Server) Numbers(ctx context.Context, agency, from, to string) (map[string]any, error) {
	a, err := s.day(from)
	if err != nil {
		return nil, err
	}
	z, err := s.day(to)
	if err != nil {
		return nil, err
	}
	if z.Before(a) || z.Sub(a) > 3700*24*time.Hour {
		return nil, no(400, "bad_span", "The last day comes after the first, within ten years.")
	}
	l, err := s.people(ctx, s.DB, agency, ``)
	if err != nil {
		return nil, err
	}
	type count struct {
		Key      string `json:"key"`
		Name     string `json:"name"`
		Applied  int    `json:"applied"`
		Offered  int    `json:"offered"`
		Began    int    `json:"began"`
		Declined int    `json:"declined"`
		Left     int    `json:"left"`
	}
	jobs := map[string]*count{}
	var wait, stay []int
	began, year, stayed := 0, 0, 0
	today := s.today().Format(isoDay)
	between := func(d string) bool { return d != "" && d >= from && d <= to }
	gap := func(a, b string) int {
		x, _ := time.Parse(isoDay, a)
		y, _ := time.Parse(isoDay, b)
		return int(y.Sub(x).Hours() / 24)
	}
	for _, p := range l {
		f := p.Facts
		c := jobs[f.Job]
		if c == nil {
			c = &count{Key: f.Job}
			jobs[f.Job] = c
		}
		if between(f.Applied) {
			c.Applied++
			if f.Offered != "" || f.Start != "" {
				c.Offered++
			}
			if f.End == "declined" {
				c.Declined++
			}
		}
		if between(f.Start) && f.Start <= today {
			began++
			c.Began++
			wait = append(wait, gap(f.Applied, f.Start))
			end := cmp.Or(f.Left, today)
			if f.Left != "" && f.Left < today {
				stay = append(stay, gap(f.Start, f.Left))
			}
			if gap(f.Start, today) >= 365 { // a year is over for them
				year++
				if gap(f.Start, end) >= 365 {
					stayed++
				}
			}
		}
		if between(f.Left) && f.Left < today {
			c.Left++
		}
	}
	middle := func(l []int) *int {
		if len(l) == 0 {
			return nil
		}
		slices.Sort(l)
		return &l[len(l)/2]
	}
	list := []count{}
	for _, j := range law.Jobs {
		if c := jobs[j[0]]; c != nil && c.Applied+c.Began+c.Left > 0 {
			c.Name = j[1]
			list = append(list, *c)
		}
	}
	return map[string]any{"from": from, "to": to, "jobs": list, "began": began, "middle_days_to_begin": middle(wait), "middle_days_stayed": middle(stay), "a_year_ago": year, "stayed_a_year": stayed}, nil
}

// ---------- scans ----------

const biggest = 10 << 20

// NewFile keeps a scan with a person.
func (s *Server) NewFile(ctx context.Context, agency, who, id, name string, b []byte) (string, error) {
	kind := http.DetectContentType(b)
	ends := map[string]string{"application/pdf": ".pdf", "image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}[kind]
	if ends == "" {
		return "", no(400, "bad_file", "Only a PDF or a picture (JPEG, PNG or WebP) can be kept.")
	}
	name = clip(regexp.MustCompile(`[^\pL\pN ._-]+`).ReplaceAllString(name, "_"), 100)
	if i := strings.LastIndex(name, "."); i > 0 {
		name = name[:i]
	}
	file := newID("FIL")
	return file, s.do(ctx, agency, who, "file", id, "", func(tx pgx.Tx) error {
		if err := s.open(ctx, tx, agency, id); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM hiring.files WHERE person_id=$1`, id).Scan(&n); err != nil {
			return err
		}
		if n >= 50 {
			return no(400, "too_many", "Fifty files are enough for one person.")
		}
		_, err := tx.Exec(ctx, `INSERT INTO hiring.files VALUES ($1,$2,$3,$4,$5,$6,$7)`, file, id, cmp.Or(name, "scan")+ends, kind, b, who, s.Now())
		return err
	})
}

type scan struct {
	name, kind string
	b          []byte
}

func (s *Server) file(ctx context.Context, agency, id string) (*scan, error) {
	var f scan
	err := s.DB.QueryRow(ctx, `SELECT f.name, type, bytes FROM hiring.files f JOIN hiring.people p USING (person_id) WHERE p.agency_id=$1 AND file_id=$2`, agency, id).Scan(&f.name, &f.kind, &f.b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "no_file", "There is no such file.")
	}
	return &f, err
}

// One gives somebody's page with notes, files and what it said before.
func (s *Server) One(ctx context.Context, agency, id string) (map[string]any, error) {
	p, err := s.one(ctx, s.DB, agency, id)
	if err != nil {
		return nil, err
	}
	type file struct {
		ID   string `json:"file_id"`
		Name string `json:"name"`
	}
	type note struct {
		Words string    `json:"words"`
		By    string    `json:"by"`
		At    time.Time `json:"at"`
	}
	type before struct {
		Version int       `json:"version"`
		By      string    `json:"changed_by"`
		At      time.Time `json:"changed_at"`
		Name    string    `json:"name"`
		Facts   law.Facts `json:"facts"`
		Form    Form      `json:"form"`
	}
	files, err := list[file](ctx, s.DB, `SELECT file_id, name FROM hiring.files WHERE person_id=$1 ORDER BY at`, id)
	if err != nil {
		return nil, err
	}
	notes, err := list[note](ctx, s.DB, `SELECT words, by_whom, at FROM hiring.notes WHERE person_id=$1 ORDER BY at DESC`, id)
	if err != nil {
		return nil, err
	}
	old, err := list[before](ctx, s.DB, `SELECT version, by_whom, at, name, facts, form FROM hiring.versions WHERE person_id=$1 ORDER BY version DESC`, id)
	if err != nil {
		return nil, err
	}
	o, err := s.openings(ctx, agency)
	return map[string]any{"person": p, "files": files, "notes": notes, "before": old, "openings": o}, err
}

func list[T any](ctx context.Context, q db, sql string, a ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, a...)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if l == nil {
		l = []T{}
	}
	return l, err
}
