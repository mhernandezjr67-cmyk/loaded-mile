package server

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/incidents/law"
)

// Form is what was reported.
type Form struct {
	Happened string   `json:"happened"`
	Where    string   `json:"where"`
	TripID   string   `json:"trip_id"`
	Patient  string   `json:"patient_name"`
	Vehicle  string   `json:"vehicle_id"`
	Staff    []string `json:"staff_ids"` // who was there
	Device   Device   `json:"device"`
	From     Person   `json:"from"` // who complained, or said thank you
}

// Device is what the FDA's form 3500A asks first.
type Device struct {
	Name   string `json:"name"`
	Maker  string `json:"maker"`
	Model  string `json:"model"`
	Serial string `json:"serial"`
}

// Person is somebody outside the agency.
type Person struct {
	Role    string `json:"role"` // one of Roles
	Name    string `json:"name"`
	Contact string `json:"contact"`
}

// Review is what was found, and what is done about it.
type Review struct {
	Findings string   `json:"findings"`
	Outcome  string   `json:"outcome"` // one of Outcomes
	Causes   []string `json:"causes"`
	Actions  []Action `json:"actions"`
	Answer   string   `json:"answer"` // the letter to whoever complained
}

// Action is something that somebody changes, so that it does not happen again.
type Action struct {
	ActionID string `json:"action_id"`
	What     string `json:"what"`
	Who      string `json:"who"`
	By       string `json:"by_date"`
}

// The lists to choose from.
var (
	Roles    = [][2]string{{"patient", "The patient"}, {"family", "Family or a friend"}, {"facility", "A hospital or a nursing home"}, {"public", "Somebody who saw it"}, {"responder", "Fire, police or another service"}, {"staff", "Somebody who works here"}, {"state", "The state"}, {"payer", "An insurer"}}
	Outcomes = [][2]string{{"yes", "It happened as reported"}, {"partly", "Some of it did"}, {"no", "It did not happen that way"}, {"unknown", "Nobody can tell"}}
	Causes   = [][2]string{{"talk", "People did not understand each other"}, {"training", "Somebody had not learned it"}, {"protocol", "The protocol was missing, unclear or not followed"}, {"equipment", "Equipment failed or was missing"}, {"vehicle", "The vehicle"}, {"tired", "Tired, or too few people"}, {"rush", "Too much at once"}, {"manner", "How somebody behaved"}, {"place", "The road, the weather or the place"}, {"dispatch", "The call, the address or the plan"}, {"other", "Something else"}}
)

// Case is one incident.
type Case struct {
	CaseID  string    `json:"case_id"`
	Number  int       `json:"number"`
	On      string    `json:"happened_on"`
	Facts   law.Facts `json:"facts"`
	Form    Form      `json:"form"`
	Review  Review    `json:"review"`
	Version int       `json:"version"`
	By      string    `json:"by"`
	At      time.Time `json:"at"`
	Closed  bool      `json:"closed"`
	Steps   []Step    `json:"steps"`
}

// Step is one thing to do, and whether it was done.
type Step struct {
	law.Step
	Who    string     `json:"who"` // of an action
	Done   *time.Time `json:"done_at"`
	Needed bool       `json:"needed"` // false: a person said why it was not
	Note   string     `json:"note"`
	By     string     `json:"by"`
}

type done struct {
	at     time.Time
	needed bool
	note   string
	by     string
}

func (s *Server) done(ctx context.Context, q db, agency string) (map[string]done, error) {
	rows, err := q.Query(ctx, `SELECT of_id, step, done_at, needed, note, by_whom FROM incidents.done WHERE agency_id=$1`, agency)
	if err != nil {
		return nil, err
	}
	out := map[string]done{}
	var of, step string
	var d done
	_, err = pgx.ForEachRow(rows, []any{&of, &step, &d.at, &d.needed, &d.note, &d.by}, func() error { out[of+"|"+step] = d; return nil })
	return out, err
}

func marked(of string, list []Step, all map[string]done) []Step {
	for i := range list {
		y := &list[i]
		y.Needed = true
		if d, ok := all[of+"|"+y.ID]; ok {
			y.Done, y.Needed, y.Note, y.By = &d.at, d.needed, d.note, d.by
		}
	}
	slices.SortStableFunc(list, func(a, b Step) int { return a.Due.Compare(b.Due) })
	return list
}

func (s *Server) steps(c *Case, set Settings, all map[string]done) []Step {
	out := []Step{}
	for _, x := range law.Steps(c.Facts, set.Goals, s.Zone) {
		out = append(out, Step{Step: x})
	}
	for _, a := range c.Review.Actions {
		d, _ := time.ParseInLocation(isoDay, a.By, s.Zone)
		out = append(out, Step{Who: a.Who, Step: law.Step{ID: "action:" + a.ActionID, Title: a.What, Due: d.Add(24*time.Hour - time.Minute), Why: "So that it does not happen again."}})
	}
	return marked(c.CaseID, out, all)
}

func (s *Server) cases(ctx context.Context, q db, agency, more string, a ...any) ([]Case, error) {
	set, _, err := s.settings(ctx, q, agency)
	if err != nil {
		return nil, err
	}
	all, err := s.done(ctx, q, agency)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT case_id, number, to_char(happened_on,'YYYY-MM-DD'), facts, form, review, version, by_whom, at, closed FROM incidents.cases WHERE agency_id=$1 `+more+` ORDER BY happened_on DESC, number DESC`, append([]any{agency}, a...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (c Case, err error) {
		err = r.Scan(&c.CaseID, &c.Number, &c.On, &c.Facts, &c.Form, &c.Review, &c.Version, &c.By, &c.At, &c.Closed)
		c.Steps = s.steps(&c, set, all)
		return c, err
	})
}

func (s *Server) one(ctx context.Context, q db, agency, id string) (Case, error) {
	l, err := s.cases(ctx, q, agency, `AND case_id=$2`, id)
	if err == nil && len(l) == 0 {
		err = no(404, "no_case", "There is no such incident.")
	}
	if err != nil {
		return Case{}, err
	}
	return l[0], nil
}

func in(l [][2]string, k string) bool {
	return slices.ContainsFunc(l, func(x [2]string) bool { return x[0] == k })
}

// check refuses what cannot be, and makes the words short enough to keep.
func (s *Server) check(f *law.Facts, m *Form, r *Review) error {
	now := s.Now().Add(5 * time.Minute)
	bad := func(form string, a ...any) error { return no(400, "bad_case", form, a...) }
	switch {
	case !in(law.Kinds, f.Kind):
		return bad("Choose what it is about.")
	case !in(law.Harm, f.Harm) || !slices.Contains([]string{"", "child", "adult"}, f.Victim) || m.From.Role != "" && !in(Roles, m.From.Role) || r.Outcome != "" && !in(Outcomes, r.Outcome):
		return bad("One of the choices is not in the list.")
	case f.At.IsZero() || f.At.After(now) || f.At.Year() < 1990:
		return bad("Say when it happened. It cannot be to come.")
	case f.Kind == "abuse" && f.Victim == "":
		return bad("Say whether it is about a child, or about an older or a disabled person.")
	}
	if f.Known.IsZero() {
		f.Known = s.Now()
	}
	if f.Known.Before(f.At) || f.Known.After(now) {
		return bad("The agency heard of it after it happened, and not later than now.")
	}
	if f.Kind != "abuse" {
		f.Victim, f.Suspected = "", nil
	}
	if f.Kind != "vehicle" {
		f.Injured, f.Damaged, f.Replaced = false, false, nil
	}
	if f.Kind == "device" {
		f.Device = true
	}
	for _, t := range []*time.Time{f.Suspected, f.Replaced} {
		if t != nil && (t.After(now) || t.Before(f.At.AddDate(-1, 0, 0))) {
			return bad("One of the times is not right.")
		}
	}
	if f.StateBy != "" {
		if _, err := s.day(f.StateBy); err != nil {
			return err
		}
	}
	for _, t := range []struct {
		p *string
		n int
	}{{&m.Happened, 5000}, {&m.Where, 200}, {&m.TripID, 60}, {&m.Patient, 100}, {&m.Vehicle, 60}, {&m.Device.Name, 100}, {&m.Device.Maker, 100}, {&m.Device.Model, 100}, {&m.Device.Serial, 100}, {&m.From.Name, 100}, {&m.From.Contact, 300}, {&r.Findings, 20000}, {&r.Answer, 10000}} {
		*t.p = clip(*t.p, t.n)
	}
	if m.Staff == nil {
		m.Staff = []string{}
	}
	if r.Causes == nil {
		r.Causes = []string{}
	}
	if r.Actions == nil {
		r.Actions = []Action{}
	}
	if len(m.Staff) > 50 || len(r.Actions) > 30 {
		return bad("These are too many.")
	}
	for _, c := range r.Causes {
		if !in(Causes, c) {
			return bad("One of the choices is not in the list.")
		}
	}
	for i := range r.Actions {
		a := &r.Actions[i]
		a.What, a.Who = clip(a.What, 300), clip(a.Who, 100)
		if a.What == "" {
			return bad("Say what is to be done.")
		}
		if _, err := s.day(a.By); err != nil {
			return err
		}
		if a.ActionID == "" {
			a.ActionID = newID("ACT")
		} else if len(a.ActionID) > 40 || strings.ContainsAny(a.ActionID, "|/ ") {
			return bad("An action's ID is not right.")
		}
	}
	return nil
}

// Report keeps what somebody saw or heard, with few words. Anyone who works in dispatch may.
// unnamed leaves out who it was.
func (s *Server) Report(ctx context.Context, agency, who, report string, unnamed bool, f law.Facts, m Form) (Case, error) {
	var out Case
	if err := s.check(&f, &m, &Review{}); err != nil {
		return out, err
	}
	if m.Happened == "" {
		return out, no(400, "no_words", "Say in a few words what happened.")
	}
	if len(report) > 60 {
		return out, no(400, "bad_report", "A report ID has up to 60 characters.")
	}
	if unnamed {
		who = "Somebody who works here"
	}
	id := newID("INC")
	if report != "" {
		err := s.DB.QueryRow(ctx, `SELECT case_id FROM incidents.cases WHERE agency_id=$1 AND report_id=$2 AND by_whom=$3`, agency, report, who).Scan(&id)
		if err == nil {
			return s.one(ctx, s.DB, agency, id)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return out, err
		}
	}
	err := s.do(ctx, agency, who, "reported", "", id, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO incidents.cases (case_id, agency_id, happened_on, number, facts, form, review, by_whom, at, report_id) SELECT $1,$2,$3,coalesce(max(number),0)+1,$4,$5,$6,$7,$8,nullif($9,'') FROM incidents.cases WHERE agency_id=$2`,
			id, agency, f.At.In(s.Zone).Format(isoDay), f, m, Review{Causes: []string{}, Actions: []Action{}}, who, s.Now(), report); err != nil {
			return err
		}
		var err error
		out, err = s.one(ctx, tx, agency, id)
		return err
	})
	return out, err
}

// own refuses somebody who was part of an incident: others look into it.
func (c *Case) own(who string) error {
	if slices.ContainsFunc(c.Form.Staff, func(id string) bool { return strings.EqualFold(id, who) }) {
		return no(403, "own", "You were part of it, so somebody else has to look into it.")
	}
	return nil
}

// hide keeps from somebody what others said about an incident that they were part of. They see
// that there is one, and no more.
func hide(l []Case, who string) []Case {
	for i := range l {
		if l[i].own(who) != nil {
			l[i].Form, l[i].Review, l[i].By = Form{Happened: "You were part of it, so others look into it.", Staff: []string{who}}, Review{Causes: []string{}, Actions: []Action{}}, ""
			l[i].Steps = slices.DeleteFunc(l[i].Steps, func(x Step) bool { return strings.HasPrefix(x.ID, "action:") })
		}
	}
	return l
}

// Save changes a case. The state before is kept.
func (s *Server) Save(ctx context.Context, agency, who, id string, version int, f law.Facts, m Form, r Review) error {
	if err := s.check(&f, &m, &r); err != nil {
		return err
	}
	return s.do(ctx, agency, who, "case", "", id, func(tx pgx.Tx) error {
		old, err := s.one(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if err := old.own(who); err != nil {
			return err
		}
		if old.Version != version {
			return no(409, "changed", "Somebody else changed this while you were working on it. Load it again.")
		}
		if old.Closed {
			return no(409, "closed", "It is closed. Open it again first.")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO incidents.versions SELECT case_id, version, facts, form, review, $2, $3 FROM incidents.cases WHERE case_id=$1`, id, who, s.Now()); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE incidents.cases SET happened_on=$2, facts=$3, form=$4, review=$5, version=version+1 WHERE case_id=$1`, id, f.At.In(s.Zone).Format(isoDay), f, m, r)
		return err
	})
}

// Close puts a case away, or takes it out again. It cannot go while something is still to do.
func (s *Server) Close(ctx context.Context, agency, who, id string, closed bool) error {
	return s.do(ctx, agency, who, map[bool]string{true: "closed", false: "reopened"}[closed], "", id, func(tx pgx.Tx) error {
		c, err := s.one(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if err := c.own(who); err != nil {
			return err
		}
		if closed {
			for _, x := range c.Steps {
				if x.Done == nil {
					return no(409, "open_steps", "Something is still to do: %s.", x.Title)
				}
			}
			if c.Facts.Kind != "praise" && (c.Review.Findings == "" || c.Review.Outcome == "") {
				return no(409, "no_findings", "Write down what was found, and whether it happened as reported.")
			}
		}
		_, err = tx.Exec(ctx, `UPDATE incidents.cases SET closed=$2 WHERE case_id=$1`, id, closed)
		return err
	})
}

// Did says that a step was done, when, or why it was not needed. of is a case or a year.
func (s *Server) Did(ctx context.Context, agency, who, of, step string, at time.Time, needed bool, note string) error {
	note = clip(note, 500)
	if at.IsZero() {
		at = s.Now()
	}
	if !needed && note == "" {
		return no(400, "no_why", "Say why it was not needed.")
	}
	if at.After(s.Now().Add(5 * time.Minute)) {
		return no(400, "bad_time", "This time is still to come.")
	}
	return s.do(ctx, agency, who, "step", "", of+" "+step, func(tx pgx.Tx) error {
		list, err := s.stepsOf(ctx, tx, agency, who, of)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(list, func(x Step) bool { return x.ID == step }) {
			return no(404, "no_step", "There is no such step.")
		}
		_, err = tx.Exec(ctx, `INSERT INTO incidents.done VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT (agency_id, of_id, step) DO UPDATE SET done_at=EXCLUDED.done_at, needed=EXCLUDED.needed, note=EXCLUDED.note, by_whom=EXCLUDED.by_whom, at=EXCLUDED.at`, agency, of, step, at, needed, note, who, s.Now())
		return err
	})
}

// Undo says that a step was not done after all.
func (s *Server) Undo(ctx context.Context, agency, who, of, step string) error {
	return s.do(ctx, agency, who, "step_undone", "", of+" "+step, func(tx pgx.Tx) error {
		if _, err := s.stepsOf(ctx, tx, agency, who, of); err != nil {
			return err
		}
		got, err := tx.Exec(ctx, `DELETE FROM incidents.done WHERE agency_id=$1 AND of_id=$2 AND step=$3`, agency, of, step)
		if err == nil && got.RowsAffected() == 0 {
			return no(404, "no_step", "It was not marked.")
		}
		return err
	})
}

func (s *Server) stepsOf(ctx context.Context, q db, agency, who, of string) ([]Step, error) {
	if y, err := strconv.Atoi(of); err == nil {
		return s.yearly(ctx, q, agency, y)
	}
	c, err := s.one(ctx, q, agency, of)
	if err != nil {
		return nil, err
	}
	return c.Steps, c.own(who)
}

// yearly is the report to the FDA, when the year had a device that harmed somebody.
func (s *Server) yearly(ctx context.Context, q db, agency string, year int) ([]Step, error) {
	var n int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM incidents.cases WHERE agency_id=$1 AND extract(year FROM happened_on)=$2 AND (facts->>'device')::boolean AND facts->>'harm' IN ('serious','death')`, agency, year).Scan(&n); err != nil || n == 0 {
		return []Step{}, err
	}
	all, err := s.done(ctx, q, agency)
	if err != nil {
		return nil, err
	}
	out := []Step{}
	for _, x := range law.Yearly(year, s.Zone) {
		out = append(out, Step{Step: x})
	}
	return marked(strconv.Itoa(year), out, all), nil
}

// ---------- the first page ----------

// Todo is a step with what it belongs to.
type Todo struct {
	Step
	CaseID string `json:"case_id"`
	Number int    `json:"number"`
	Kind   string `json:"kind"`
	Words  string `json:"happened"`
	Year   int    `json:"year"`
}

// Today lists the open cases, and what is due first.
func (s *Server) Today(ctx context.Context, agency, who string) (map[string]any, error) {
	list, err := s.cases(ctx, s.DB, agency, `AND NOT closed`)
	if err != nil {
		return nil, err
	}
	due := []Todo{}
	for _, c := range hide(list, who) {
		for _, x := range c.Steps {
			if x.Done == nil {
				due = append(due, Todo{x, c.CaseID, c.Number, c.Facts.Kind, c.Form.Happened, 0})
			}
		}
	}
	y := s.today().AddDate(0, 0, 45).Year() - 1
	year, err := s.yearly(ctx, s.DB, agency, y)
	if err != nil {
		return nil, err
	}
	for _, x := range year {
		if x.Done == nil {
			due = append(due, Todo{Step: x, Year: y})
		}
	}
	slices.SortStableFunc(due, func(a, b Todo) int { return a.Due.Compare(b.Due) })
	var trouble string
	if err := s.DB.QueryRow(ctx, `SELECT trouble FROM incidents.agencies WHERE agency_id=$1`, agency).Scan(&trouble); err != nil {
		return nil, err
	}
	return map[string]any{"due": due, "open": list, "trouble": trouble, "now": s.Now()}, nil
}

// Trends counts what went wrong over some days, and how fast complaints were answered.
func (s *Server) Trends(ctx context.Context, agency, from, to string) (map[string]any, error) {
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
	list, err := s.cases(ctx, s.DB, agency, `AND happened_on BETWEEN $2 AND $3`, from, to)
	if err != nil {
		return nil, err
	}
	type count struct {
		Key    string `json:"key"`
		Name   string `json:"name"`
		N      int    `json:"count"`
		Harmed int    `json:"harmed"` // serious or death
	}
	sum := func(names [][2]string, keys func(Case) []string) []count {
		out := []count{}
		for _, n := range names {
			c := count{Key: n[0], Name: n[1]}
			for _, x := range list {
				if slices.Contains(keys(x), n[0]) {
					c.N++
					if x.Facts.Harm == "serious" || x.Facts.Harm == "death" {
						c.Harmed++
					}
				}
			}
			if c.N > 0 {
				out = append(out, c)
			}
		}
		slices.SortStableFunc(out, func(a, b count) int { return b.N - a.N })
		return out
	}
	months := []map[string]any{}
	for m := time.Date(a.Year(), a.Month(), 1, 12, 0, 0, 0, time.UTC); m.Format("2006-01") <= to[:7]; m = m.AddDate(0, 1, 0) {
		n, thanks := 0, 0
		for _, c := range list {
			if c.On[:7] != m.Format("2006-01") {
				continue
			}
			if c.Facts.Kind == "praise" {
				thanks++
			} else {
				n++
			}
		}
		months = append(months, map[string]any{"month": m.Format("2006-01"), "count": n, "praise": thanks})
	}
	names, err := s.names(ctx, agency)
	if err != nil {
		return nil, err
	}
	var days []int
	answered, inTime := 0, 0
	for _, c := range list {
		for _, x := range c.Steps {
			if x.ID == "answer" && x.Done != nil && x.Needed {
				answered++
				days = append(days, int(x.Done.Sub(c.Facts.Known).Hours()/24))
				if !x.Done.After(x.Due) {
					inTime++
				}
			}
		}
	}
	slices.Sort(days)
	middle := 0
	if len(days) > 0 {
		middle = days[len(days)/2]
	}
	return map[string]any{"from": from, "to": to, "cases": len(list), "months": months, "kinds": sum(law.Kinds, func(c Case) []string { return []string{c.Facts.Kind} }), "causes": sum(Causes, func(c Case) []string { return c.Review.Causes }),
		"vehicles": sum(names.vehicles, func(c Case) []string {
			if c.Facts.Kind == "praise" {
				return nil
			}
			return []string{c.Form.Vehicle}
		}), "answered": answered, "answered_in_time": inTime, "middle_days": middle}, nil
}

type names struct{ staff, vehicles [][2]string }

func (s *Server) names(ctx context.Context, agency string) (n names, err error) {
	for q, to := range map[string]*[][2]string{`SELECT staff_id, name FROM incidents.people WHERE agency_id=$1 AND active ORDER BY name, staff_id`: &n.staff, `SELECT vehicle_id, name FROM incidents.vehicles WHERE agency_id=$1 ORDER BY name, vehicle_id`: &n.vehicles} {
		rows, err := s.DB.Query(ctx, q, agency)
		if err != nil {
			return n, err
		}
		*to = [][2]string{}
		var x [2]string
		if _, err := pgx.ForEachRow(rows, []any{&x[0], &x[1]}, func() error { *to = append(*to, x); return nil }); err != nil {
			return n, err
		}
	}
	return n, nil
}

// ---------- scans ----------

const biggest = 10 << 20

// NewFile keeps a letter or a photo with a case.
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
	return file, s.do(ctx, agency, who, "file", "", id, func(tx pgx.Tx) error {
		c, err := s.one(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if err := c.own(who); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM incidents.files WHERE case_id=$1`, id).Scan(&n); err != nil {
			return err
		}
		if n >= 50 {
			return no(400, "too_many", "Fifty files are enough for one incident.")
		}
		_, err = tx.Exec(ctx, `INSERT INTO incidents.files VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, file, agency, id, cmp.Or(name, "scan")+ends, kind, b, who, s.Now())
		return err
	})
}

type scan struct {
	name, kind string
	b          []byte
}

func (s *Server) file(ctx context.Context, agency, who, id string) (*scan, error) {
	var f scan
	var of string
	err := s.DB.QueryRow(ctx, `SELECT name, type, bytes, case_id FROM incidents.files WHERE agency_id=$1 AND file_id=$2`, agency, id).Scan(&f.name, &f.kind, &f.b, &of)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "no_file", "There is no such file.")
	}
	if err != nil {
		return nil, err
	}
	c, err := s.one(ctx, s.DB, agency, of)
	if err != nil {
		return nil, err
	}
	return &f, c.own(who)
}

// One gives a case with its files and what was said before.
func (s *Server) One(ctx context.Context, agency, who, id string) (map[string]any, error) {
	c, err := s.one(ctx, s.DB, agency, id)
	if err == nil {
		err = c.own(who)
	}
	if err != nil {
		return nil, err
	}
	type file struct {
		ID   string `json:"file_id"`
		Name string `json:"name"`
	}
	rows, err := s.DB.Query(ctx, `SELECT file_id, name FROM incidents.files WHERE agency_id=$1 AND case_id=$2 ORDER BY at`, agency, id)
	if err != nil {
		return nil, err
	}
	files, err := pgx.CollectRows(rows, pgx.RowToStructByPos[file])
	if err != nil {
		return nil, err
	}
	type before struct {
		Version int       `json:"version"`
		By      string    `json:"changed_by"`
		At      time.Time `json:"changed_at"`
		Facts   law.Facts `json:"facts"`
		Form    Form      `json:"form"`
		Review  Review    `json:"review"`
	}
	rows, err = s.DB.Query(ctx, `SELECT version, by_whom, at, facts, form, review FROM incidents.versions WHERE case_id=$1 ORDER BY version DESC`, id)
	if err != nil {
		return nil, err
	}
	old, err := pgx.CollectRows(rows, pgx.RowToStructByPos[before])
	if err != nil {
		return nil, err
	}
	if files == nil {
		files = []file{}
	}
	if old == nil {
		old = []before{}
	}
	set, _, err := s.settings(ctx, s.DB, agency)
	return map[string]any{"case": c, "files": files, "before": old, "settings": set}, err
}

// NewPerson adds somebody that dispatch does not have, such as office staff.
func (s *Server) NewPerson(ctx context.Context, agency, who, id, name, job string) (string, error) {
	if id, name, job = clip(id, 60), clip(name, 100), clip(job, 100); name == "" {
		return "", no(400, "no_name", "A person needs a name.")
	}
	if id == "" {
		id = newID("STF")
	}
	return id, s.do(ctx, agency, who, "person", id, "", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO incidents.people VALUES ($1,$2,$3,$4) ON CONFLICT (agency_id, staff_id) DO UPDATE SET name=EXCLUDED.name, job=EXCLUDED.job`, agency, id, name, job)
		return err
	})
}
