package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/safety/law"
)

// Form is what the reports ask about a case beside the facts that the rules look at.
type Form struct {
	Where     string `json:"where"`
	Doing     string `json:"doing"`    // just before it happened
	Happened  string `json:"happened"` // how
	Harm      string `json:"harm"`     // what was hurt, and how
	Object    string `json:"object"`   // what hurt them
	Cause     string `json:"cause"`    // one of Causes
	Body      string `json:"body"`     // one of Bodies
	TripID    string `json:"trip_id"`
	Began     string `json:"began_work"` // 07:00
	Job       string `json:"job"`
	Address   string `json:"home_address"`
	Birth     string `json:"birth_date"`
	Hired     string `json:"hired_on"`
	Sex       string `json:"sex"`
	Doctor    string `json:"doctor"`
	Clinic    string `json:"clinic"` // where they were treated
	Emergency bool   `json:"emergency_room"`
	Notes     string `json:"notes"`
	Sharp     Sharp  `json:"sharp"`
}

// Sharp is what the log of sharps asks (29 CFR 1910.1030(h)(5), 25 TAC 96.401).
type Sharp struct {
	Device    string `json:"device"` // type and brand
	For       string `json:"meant_for"`
	When      string `json:"when"`       // before, during or after its use
	Guard     string `json:"guard"`      // none, not_used, used: a built-in protection
	Gloves    string `json:"gloves"`     // yes, no
	Container string `json:"container"`  // yes, no: one was within reach
	Vaccine   string `json:"vaccinated"` // yes, no: hepatitis B, all of it
	Trained   string `json:"trained"`    // yes, no: in the 12 months before
}

// Causes and Bodies are the lists to choose from.
var (
	Causes = [][2]string{{"lift", "Lifting or moving a patient"}, {"stretcher", "The stretcher or other equipment"}, {"fall", "A slip, trip or fall"}, {"crash", "A crash"}, {"attack", "A person hurt them"}, {"sharp", "A needle or something sharp"}, {"blood", "Blood or a body fluid"}, {"air", "A disease in the air"}, {"heat", "Heat, cold or weather"}, {"strain", "Doing the same thing again and again"}, {"other", "Something else"}}
	Bodies = [][2]string{{"back", "Back"}, {"shoulder", "Shoulder"}, {"arm", "Arm or elbow"}, {"hand", "Hand, wrist or finger"}, {"knee", "Knee"}, {"leg", "Leg, ankle or foot"}, {"head", "Head or neck"}, {"eye", "Eye"}, {"chest", "Chest or belly"}, {"mind", "Mind"}, {"whole", "The whole body"}, {"other", "Something else"}}
)

// Case is one thing that happened to one person.
type Case struct {
	CaseID   string       `json:"case_id"`
	StaffID  string       `json:"staff_id"`
	Name     string       `json:"name"`
	Number   *int         `json:"number"` // on the log
	On       string       `json:"happened_on"`
	Facts    law.Facts    `json:"facts"`
	Form     Form         `json:"form"`
	Version  int          `json:"version"`
	By       string       `json:"by"`
	At       time.Time    `json:"at"`
	Closed   bool         `json:"closed"`
	Decision law.Decision `json:"decision"`
	Steps    []Step       `json:"steps"`
}

// Step is one thing to do, and whether it was done.
type Step struct {
	law.Step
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
	rows, err := q.Query(ctx, `SELECT of_id, step, done_at, needed, note, by_whom FROM safety.done WHERE agency_id=$1`, agency)
	if err != nil {
		return nil, err
	}
	out := map[string]done{}
	var of, step string
	var d done
	_, err = pgx.ForEachRow(rows, []any{&of, &step, &d.at, &d.needed, &d.note, &d.by}, func() error { out[of+"|"+step] = d; return nil })
	return out, err
}

func steps(of string, list []law.Step, all map[string]done) []Step {
	out := make([]Step, 0, len(list))
	for _, x := range list {
		y := Step{Step: x, Needed: true}
		if d, ok := all[of+"|"+x.ID]; ok {
			y.Done, y.Needed, y.Note, y.By = &d.at, d.needed, d.note, d.by
		}
		out = append(out, y)
	}
	return out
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
	rows, err := q.Query(ctx, `SELECT c.case_id, c.staff_id, p.name, c.number, to_char(c.happened_on,'YYYY-MM-DD'), c.facts, c.form, c.version, c.by_whom, c.at, c.closed FROM safety.cases c JOIN safety.people p USING (agency_id, staff_id) WHERE c.agency_id=$1 `+more+` ORDER BY c.happened_on DESC, c.at DESC, c.case_id`, append([]any{agency}, a...)...)
	if err != nil {
		return nil, err
	}
	today := s.today().Format(isoDay)
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (c Case, err error) {
		err = r.Scan(&c.CaseID, &c.StaffID, &c.Name, &c.Number, &c.On, &c.Facts, &c.Form, &c.Version, &c.By, &c.At, &c.Closed)
		c.Decision = law.Decide(c.Facts, s.Zone, today)
		c.Steps = steps(c.CaseID, law.Steps(c.Facts, set.Employer, s.Zone, today), all)
		return c, err
	})
}

func (s *Server) one(ctx context.Context, q db, agency, id string) (Case, error) {
	l, err := s.cases(ctx, q, agency, `AND c.case_id=$2`, id)
	if err == nil && len(l) == 0 {
		err = no(404, "no_case", "There is no such case.")
	}
	if err != nil {
		return Case{}, err
	}
	return l[0], nil
}

var word = map[string][]string{
	"kind": {"injury", "sharps", "splash", "airborne", "illness", "near"}, "yes": {"", "yes", "no"}, "care": {"", "none", "first_aid", "medical"}, "type": {"", "injury", "skin", "breathing", "poisoning", "hearing", "other"},
	"when": {"", "before", "during", "after"}, "guard": {"", "none", "not_used", "used"},
}

// check refuses what cannot be, and makes the words short enough to keep.
func (s *Server) check(f *law.Facts, m *Form) error {
	now := s.Now().Add(5 * time.Minute)
	bad := func(form string, a ...any) error { return no(400, "bad_case", form, a...) }
	switch {
	case !slices.Contains(word["kind"], f.Kind):
		return bad("Choose what kind of case it is.")
	case !slices.Contains(word["yes"], f.Work) || !slices.Contains(word["yes"], f.New) || !slices.Contains(word["care"], f.Care) || !slices.Contains(word["type"], f.Type):
		return bad("One of the choices is not in the list.")
	case f.At.IsZero() || f.At.After(now) || f.At.Year() < 1990:
		return bad("Say when it happened. It cannot be to come.")
	}
	if f.Known.IsZero() {
		f.Known = s.Now()
	}
	if f.Known.Before(f.At) || f.Known.After(now) {
		return bad("Somebody heard of it after it happened, and not later than now.")
	}
	for _, x := range []struct {
		t *time.Time
		w string
	}{{f.Died, "death"}, {f.Hospital, "hospital"}, {f.LostPart, "loss"}} {
		if x.t != nil && (x.t.Before(f.At) || x.t.After(now)) {
			return bad("The time of the %s is before it happened, or still to come.", x.w)
		}
	}
	if f.Seen != "" {
		if d, err := s.day(f.Seen); err != nil || d.AddDate(0, 0, 1).Before(f.At) || d.After(now) {
			return bad("The day the doctor finished the check is not right.")
		}
	}
	if f.Absences == nil {
		f.Absences = []law.Absence{}
	}
	if len(f.Absences) > 100 {
		return bad("These are too many stretches of days.")
	}
	for i := range f.Absences {
		a := &f.Absences[i]
		if a.Kind != "away" && a.Kind != "limited" {
			return bad("Days are either away from work, or with limited work.")
		}
		d, err := s.day(a.From)
		if err != nil {
			return err
		}
		if d.AddDate(0, 0, 1).Before(f.At) {
			return bad("Days off work begin when it happened, or later.")
		}
		if a.To != "" {
			z, err := s.day(a.To)
			if err != nil {
				return err
			}
			if z.Before(d) || z.Sub(d) > 3700*24*time.Hour {
				return bad("The last day off work is before the first.")
			}
		}
	}
	slices.SortStableFunc(f.Absences, func(a, b law.Absence) int { return cmp.Compare(a.From, b.From) })
	for _, t := range []struct {
		p *string
		n int
	}{{&m.Where, 200}, {&m.Doing, 1000}, {&m.Happened, 2000}, {&m.Harm, 500}, {&m.Object, 200}, {&m.TripID, 60}, {&m.Began, 5}, {&m.Job, 100}, {&m.Address, 200}, {&m.Sex, 20}, {&m.Doctor, 100}, {&m.Clinic, 200}, {&m.Notes, 4000}, {&m.Sharp.Device, 200}, {&m.Sharp.For, 200}} {
		*t.p = clip(*t.p, t.n)
	}
	in := func(l [][2]string, k string) bool {
		return k == "" || slices.ContainsFunc(l, func(x [2]string) bool { return x[0] == k })
	}
	if !in(Causes, m.Cause) || !in(Bodies, m.Body) || !slices.Contains(word["when"], m.Sharp.When) || !slices.Contains(word["guard"], m.Sharp.Guard) {
		return bad("One of the choices is not in the list.")
	}
	for _, y := range []string{m.Sharp.Gloves, m.Sharp.Container, m.Sharp.Vaccine, m.Sharp.Trained} {
		if !slices.Contains(word["yes"], y) {
			return bad("One of the choices is not in the list.")
		}
	}
	for _, d := range []string{m.Birth, m.Hired} {
		if d != "" {
			if t, err := time.Parse(isoDay, d); err != nil || t.Year() < 1900 {
				return no(400, "bad_date", "A date has to look like 2026-12-31.")
			}
		}
	}
	return nil
}

func (s *Server) person(ctx context.Context, tx pgx.Tx, agency, staff string) error {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT true FROM safety.people WHERE agency_id=$1 AND staff_id=$2`, agency, staff).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return no(404, "no_person", "There is no such person.")
	}
	return err
}

// Report keeps what somebody saw, at once and with few words. Anyone who works in dispatch may.
func (s *Server) Report(ctx context.Context, agency, who, report, staff string, f law.Facts, m Form) (Case, error) {
	var out Case
	if err := s.check(&f, &m); err != nil {
		return out, err
	}
	if m.Happened == "" {
		return out, no(400, "no_words", "Say in a few words what happened.")
	}
	if len(report) > 60 {
		return out, no(400, "bad_report", "A report ID has up to 60 characters.")
	}
	id := newID("CAS")
	if report != "" {
		err := s.DB.QueryRow(ctx, `SELECT case_id FROM safety.cases WHERE agency_id=$1 AND report_id=$2 AND by_whom=$3`, agency, report, who).Scan(&id)
		if err == nil {
			return s.one(ctx, s.DB, agency, id)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return out, err
		}
	}
	err := s.do(ctx, agency, who, "reported", staff, id, func(tx pgx.Tx) error {
		if err := s.person(ctx, tx, agency, staff); err != nil {
			return err
		}
		if m.Job == "" {
			if err := tx.QueryRow(ctx, `SELECT job FROM safety.people WHERE agency_id=$1 AND staff_id=$2`, agency, staff).Scan(&m.Job); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO safety.cases (case_id, agency_id, staff_id, happened_on, facts, form, by_whom, at, report_id) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,nullif($9,''))`, id, agency, staff, f.At.In(s.Zone).Format(isoDay), f, m, who, s.Now(), report); err != nil {
			return err
		}
		if err := s.number(ctx, tx, agency, id); err != nil {
			return err
		}
		var err error
		out, err = s.one(ctx, tx, agency, id)
		return err
	})
	return out, err
}

// number gives a case its place on the log of its year when it belongs there. It keeps the
// number when it turns out later that it did not: the line is crossed out then.
func (s *Server) number(ctx context.Context, tx pgx.Tx, agency, id string) error {
	c, err := s.one(ctx, tx, agency, id)
	if err != nil || c.Decision.Record != "yes" || c.Number != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE safety.cases SET number=(SELECT coalesce(max(number),0)+1 FROM safety.cases WHERE agency_id=$1 AND extract(year FROM happened_on)=extract(year FROM $3::date)) WHERE case_id=$2`, agency, id, c.On)
	return err
}

// Save changes a case. The state before is kept.
func (s *Server) Save(ctx context.Context, agency, who, id, staff string, version int, f law.Facts, m Form) error {
	if err := s.check(&f, &m); err != nil {
		return err
	}
	return s.do(ctx, agency, who, "case", staff, id, func(tx pgx.Tx) error {
		if err := s.person(ctx, tx, agency, staff); err != nil {
			return err
		}
		old, err := s.one(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if old.Version != version {
			return no(409, "changed", "Somebody else changed this case while you were working on it. Load it again.")
		}
		day := f.At.In(s.Zone).Format(isoDay)
		if old.Number != nil && day[:4] != old.On[:4] {
			return no(409, "other_year", "It is on the log of %s already, so it cannot move to another year.", old.On[:4])
		}
		if _, err := tx.Exec(ctx, `INSERT INTO safety.versions SELECT case_id, version, staff_id, facts, form, $2, $3 FROM safety.cases WHERE case_id=$1`, id, who, s.Now()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE safety.cases SET staff_id=$2, happened_on=$3, facts=$4, form=$5, version=version+1 WHERE case_id=$1`, id, staff, day, f, m); err != nil {
			return err
		}
		return s.number(ctx, tx, agency, id)
	})
}

// Close puts a case away, or takes it out again. It cannot go while something is still to do.
func (s *Server) Close(ctx context.Context, agency, who, id string, closed bool) error {
	return s.do(ctx, agency, who, map[bool]string{true: "closed", false: "reopened"}[closed], "", id, func(tx pgx.Tx) error {
		c, err := s.one(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if closed {
			for _, x := range c.Steps {
				if x.Done == nil {
					return no(409, "open_steps", "Something is still to do: %s.", x.Title)
				}
			}
			if slices.ContainsFunc(c.Facts.Absences, func(a law.Absence) bool { return a.To == "" }) {
				return no(409, "still_off", "They are still off work, or on limited work. Give the last day first.")
			}
			if c.Decision.Record == "ask" {
				return no(409, "undecided", "%s", c.Decision.Why)
			}
		}
		_, err = tx.Exec(ctx, `UPDATE safety.cases SET closed=$2 WHERE case_id=$1`, id, closed)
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
		list, err := s.stepsOf(ctx, tx, agency, of)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(list, func(x Step) bool { return x.ID == step }) {
			return no(404, "no_step", "There is no such step.")
		}
		if step == "log" {
			if c, err := s.one(ctx, tx, agency, of); err != nil {
				return err
			} else if c.Decision.Record == "ask" {
				return no(409, "undecided", "%s", c.Decision.Why)
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO safety.done VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT (agency_id, of_id, step) DO UPDATE SET done_at=EXCLUDED.done_at, needed=EXCLUDED.needed, note=EXCLUDED.note, by_whom=EXCLUDED.by_whom, at=EXCLUDED.at`, agency, of, step, at, needed, note, who, s.Now())
		return err
	})
}

// Undo says that a step was not done after all.
func (s *Server) Undo(ctx context.Context, agency, who, of, step string) error {
	return s.do(ctx, agency, who, "step_undone", "", of+" "+step, func(tx pgx.Tx) error {
		got, err := tx.Exec(ctx, `DELETE FROM safety.done WHERE agency_id=$1 AND of_id=$2 AND step=$3`, agency, of, step)
		if err == nil && got.RowsAffected() == 0 {
			return no(404, "no_step", "It was not marked.")
		}
		return err
	})
}

func (s *Server) stepsOf(ctx context.Context, q db, agency, of string) ([]Step, error) {
	if y, err := strconv.Atoi(of); err == nil {
		l, err := s.YearLog(ctx, q, agency, y)
		if err != nil {
			return nil, err
		}
		return l.Steps, nil
	}
	c, err := s.one(ctx, q, agency, of)
	return c.Steps, err
}

// ---------- the year's log ----------

// Log is one year's 300 log with the 300A summary.
type Log struct {
	Year      int            `json:"year"`
	Rows      []Row          `json:"rows"`
	Sum       law.Year       `json:"-"`
	Totals    map[string]int `json:"totals"`
	People    int            `json:"people"`
	Hours     int64          `json:"hours"`
	Executive string         `json:"executive"`
	Title     string         `json:"title"`
	Phone     string         `json:"phone"`
	All       int64          `json:"rate_all_tenths"`  // cases for each 100 full-time people
	Lost      int64          `json:"rate_lost_tenths"` // those with days away or limited work
	Steps     []Step         `json:"steps"`
	Undecided int            `json:"undecided"`
	Asked     bool           `json:"asked"` // the federal rules ask this agency for a log
}

// Row is one line of it.
type Row struct {
	CaseID   string       `json:"case_id"`
	Number   int          `json:"number"`
	Name     string       `json:"name"` // "Privacy case" where the rules want that
	Job      string       `json:"job"`
	On       string       `json:"happened_on"`
	Where    string       `json:"where"`
	Harm     string       `json:"harm"`
	Struck   bool         `json:"struck"` // it did not belong here after all
	Decision law.Decision `json:"decision"`
}

// YearLog makes one year's.
func (s *Server) YearLog(ctx context.Context, q db, agency string, year int) (*Log, error) {
	if year < 1990 || year > 2100 {
		return nil, no(400, "bad_year", "A year has to look like 2026.")
	}
	set, _, err := s.settings(ctx, q, agency)
	if err != nil {
		return nil, err
	}
	l := &Log{Year: year, Rows: []Row{}, Asked: !set.Public && !set.Small}
	if err := q.QueryRow(ctx, `SELECT people, hours, executive, title, phone FROM safety.years WHERE agency_id=$1 AND year=$2`, agency, year).Scan(&l.People, &l.Hours, &l.Executive, &l.Title, &l.Phone); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	list, err := s.cases(ctx, q, agency, `AND extract(year FROM c.happened_on)=$2`, year)
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		if c.Decision.Record == "ask" {
			l.Undecided++
		}
		if c.Number == nil {
			continue
		}
		r := Row{CaseID: c.CaseID, Number: *c.Number, Name: c.Name, Job: c.Form.Job, On: c.On, Where: c.Form.Where, Harm: strings.Trim(c.Form.Harm+", "+c.Form.Object, ", "), Struck: c.Decision.Record != "yes", Decision: c.Decision}
		if c.Decision.Private {
			r.Name = "Privacy case"
		}
		if !r.Struck {
			l.Sum.Add(c.Decision)
		}
		l.Rows = append(l.Rows, r)
	}
	slices.SortFunc(l.Rows, func(a, b Row) int { return a.Number - b.Number })
	y := l.Sum
	l.Totals = map[string]int{"death": y.Death, "away": y.Away, "limited": y.Limited, "other": y.Other, "days_away": y.DaysAway, "days_limited": y.DaysLimited, "injury": y.Injury, "skin": y.Skin, "breathing": y.Breathing, "poisoning": y.Poisoning, "hearing": y.Hearing, "all_other": y.AllOther}
	l.All, l.Lost = law.Rate(y.Death+y.Away+y.Limited+y.Other, l.Hours), law.Rate(y.Away+y.Limited, l.Hours)
	all, err := s.done(ctx, q, agency)
	if err != nil {
		return nil, err
	}
	l.Steps = steps(strconv.Itoa(year), law.Yearly(year, set.Employer, l.People, s.Zone), all)
	return l, nil
}

// CSV is the log as a table.
func (l *Log) CSV() []byte {
	var b bytes.Buffer
	b.WriteString("\ufeff")
	w := csv.NewWriter(&b)
	x := func(yes bool) string {
		if yes {
			return "X"
		}
		return ""
	}
	w.Write([]string{"Case", "Name", "Job", "Date", "Where", "What and which part of the body", "Death", "Days away", "Job transfer or restriction", "Other", "Days away from work", "Days of transfer or restriction", "Kind"}) //nolint:errcheck // into memory
	for _, r := range l.Rows {
		if r.Struck {
			continue
		}
		c := r.Decision.Column
		row := []string{strconv.Itoa(r.Number), r.Name, r.Job, r.On, r.Where, r.Harm, x(c == "death"), x(c == "away"), x(c == "limited"), x(c == "other"), strconv.Itoa(r.Decision.Away), strconv.Itoa(r.Decision.Limited), r.Decision.Type}
		for i, t := range row { // words that a spreadsheet would run get a mark in front
			if t != "" && strings.ContainsRune("=+-@\t\r", rune(t[0])) {
				row[i] = "'" + t
			}
		}
		w.Write(row) //nolint:errcheck // same
	}
	w.Flush()
	return b.Bytes()
}

// SaveYear keeps what only a person knows about a year.
func (s *Server) SaveYear(ctx context.Context, agency, who string, l Log) error {
	if l.Year < 1990 || l.Year > 2100 || l.People < 0 || l.People > 1e6 || l.Hours < 0 || l.Hours > 1e10 {
		return no(400, "bad_year", "A number is not right.")
	}
	return s.do(ctx, agency, who, "year", "", strconv.Itoa(l.Year), func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO safety.years VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (agency_id, year) DO UPDATE SET people=EXCLUDED.people, hours=EXCLUDED.hours, executive=EXCLUDED.executive, title=EXCLUDED.title, phone=EXCLUDED.phone`, agency, l.Year, l.People, l.Hours, clip(l.Executive, 100), clip(l.Title, 100), clip(l.Phone, 40))
		return err
	})
}

// ---------- the first page ----------

// Today lists what is open, by what is due first.
func (s *Server) Today(ctx context.Context, agency string) (map[string]any, error) {
	list, err := s.cases(ctx, s.DB, agency, `AND NOT c.closed`)
	if err != nil {
		return nil, err
	}
	type todo struct {
		Step
		CaseID string `json:"case_id"`
		Name   string `json:"name"`
		Year   int    `json:"year"`
	}
	due := []todo{}
	for _, c := range list {
		for _, x := range c.Steps {
			if x.Done == nil {
				due = append(due, todo{x, c.CaseID, c.Name, 0})
			}
		}
	}
	y := s.today().Year() - 1
	l, err := s.YearLog(ctx, s.DB, agency, y)
	if err != nil {
		return nil, err
	}
	var had bool // it kept a log here in that year
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM safety.cases WHERE agency_id=$1 AND extract(year FROM happened_on)=$2) OR EXISTS (SELECT 1 FROM safety.years WHERE agency_id=$1 AND year=$2)`, agency, y).Scan(&had); err != nil {
		return nil, err
	}
	if had {
		for _, x := range l.Steps {
			if x.Done == nil && s.Now().After(x.Due.AddDate(0, 0, -60)) {
				due = append(due, todo{x, "", "", y})
			}
		}
	}
	slices.SortStableFunc(due, func(a, b todo) int { return a.Due.Compare(b.Due) })
	var trouble string
	var last *string
	if err := s.DB.QueryRow(ctx, `SELECT trouble, (SELECT to_char(max(happened_on),'YYYY-MM-DD') FROM safety.cases WHERE agency_id=$1 AND number IS NOT NULL AND facts->'absences'<>'[]') FROM safety.agencies WHERE agency_id=$1`, agency).Scan(&trouble, &last); err != nil {
		return nil, err
	}
	set, _, err := s.settings(ctx, s.DB, agency)
	return map[string]any{"due": due, "open": list, "last_lost_day_case": last, "settings": set, "trouble": trouble, "now": s.Now()}, err
}

// Causes counts what hurts people, over some days.
func (s *Server) Causes(ctx context.Context, agency, from, to string) (map[string]any, error) {
	if _, err := s.day(from); err != nil {
		return nil, err
	}
	if _, err := s.day(to); err != nil {
		return nil, err
	}
	list, err := s.cases(ctx, s.DB, agency, `AND c.happened_on BETWEEN $2 AND $3`, from, to)
	if err != nil {
		return nil, err
	}
	type count struct {
		Key   string `json:"key"`
		Name  string `json:"name"`
		Cases int    `json:"cases"`
		Log   int    `json:"on_the_log"`
		Days  int    `json:"days"`
		Near  int    `json:"near"`
	}
	sum := func(names [][2]string, key func(Case) string) []count {
		out := []count{}
		for _, n := range append(slices.Clone(names), [2]string{"", "Nobody said"}) {
			c := count{Key: n[0], Name: n[1]}
			for _, x := range list {
				if key(x) != n[0] {
					continue
				}
				if x.Facts.Kind == "near" {
					c.Near++
					continue
				}
				c.Cases++
				c.Log += btoi(x.Decision.Record == "yes")
				c.Days += x.Decision.Away + x.Decision.Limited
			}
			if c.Cases+c.Near > 0 {
				out = append(out, c)
			}
		}
		slices.SortStableFunc(out, func(a, b count) int { return cmp.Or(b.Days-a.Days, b.Cases-a.Cases, b.Near-a.Near) })
		return out
	}
	return map[string]any{"from": from, "to": to, "cases": len(list), "causes": sum(Causes, func(c Case) string { return c.Form.Cause }), "bodies": sum(Bodies, func(c Case) string { return c.Form.Body })}, nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---------- scans ----------

const biggest = 10 << 20

// NewFile keeps a scan or a photo with a case.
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
		if _, err := s.one(ctx, tx, agency, id); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM safety.files WHERE case_id=$1`, id).Scan(&n); err != nil {
			return err
		}
		if n >= 50 {
			return no(400, "too_many", "Fifty files are enough for one case.")
		}
		_, err := tx.Exec(ctx, `INSERT INTO safety.files VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, file, agency, id, cmp.Or(name, "scan")+ends, kind, b, who, s.Now())
		return err
	})
}

type scan struct {
	name, kind string
	b          []byte
}

func (s *Server) file(ctx context.Context, agency, id string) (*scan, error) {
	var f scan
	err := s.DB.QueryRow(ctx, `SELECT name, type, bytes FROM safety.files WHERE agency_id=$1 AND file_id=$2`, agency, id).Scan(&f.name, &f.kind, &f.b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "no_file", "There is no such file.")
	}
	return &f, err
}

// One gives a case with its files and what was said before.
func (s *Server) One(ctx context.Context, agency, id string) (map[string]any, error) {
	c, err := s.one(ctx, s.DB, agency, id)
	if err != nil {
		return nil, err
	}
	type file struct {
		ID   string `json:"file_id"`
		Name string `json:"name"`
	}
	rows, err := s.DB.Query(ctx, `SELECT file_id, name FROM safety.files WHERE agency_id=$1 AND case_id=$2 ORDER BY at`, agency, id)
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
	}
	rows, err = s.DB.Query(ctx, `SELECT version, by_whom, at, facts, form FROM safety.versions WHERE case_id=$1 ORDER BY version DESC`, id)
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

// Person is somebody who works here.
type Person struct {
	StaffID string `json:"staff_id"`
	Name    string `json:"name"`
	Job     string `json:"job"`
}

func (s *Server) people(ctx context.Context, agency string) ([]Person, error) {
	rows, err := s.DB.Query(ctx, `SELECT staff_id, name, job FROM safety.people WHERE agency_id=$1 AND active ORDER BY name, staff_id`, agency)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Person])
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
		_, err := tx.Exec(ctx, `INSERT INTO safety.people VALUES ($1,$2,$3,$4) ON CONFLICT (agency_id, staff_id) DO UPDATE SET name=EXCLUDED.name, job=EXCLUDED.job`, agency, id, name, job)
		return err
	})
}
