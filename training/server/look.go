package server

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/training/need"
)

// Person is somebody who works here.
type Person struct {
	StaffID    string   `json:"staff_id" db:"staff_id"`
	Name       string   `json:"name" db:"name"`
	Level      string   `json:"level" db:"level"`
	Hired      need.Day `json:"hired_on" db:"hired_on"`
	Birth      need.Day `json:"birth_date" db:"birth_date"`
	InDispatch bool     `json:"in_dispatch" db:"in_dispatch"`
	Active     bool     `json:"active" db:"active"`
	Email      string   `json:"email" db:"email"`
	Note       string   `json:"note" db:"note"`
	Way        string   `json:"way" db:"way"`
	WayDone    need.Day `json:"way_done" db:"way_done"`
	DLevel     string   `json:"dispatch_level" db:"dispatch_level"`
	DUntil     need.Day `json:"dispatch_until" db:"dispatch_until"`
}

func (p Person) needs() need.Person { return need.Person{Level: p.Level, Hired: p.Hired} }

// Paper is one on file.
type Paper struct {
	need.Paper
	StaffID   string    `json:"staff_id"`
	CheckedBy string    `json:"checked_by"`
	ClassID   string    `json:"class_id"`
	Note      string    `json:"note"`
	By        string    `json:"by"`
	At        time.Time `json:"at"`
	Undone    bool      `json:"undone"`
	Files     []File    `json:"files"`
}

// Credit is one entry of continuing education.
type Credit struct {
	need.Credit
	StaffID  string    `json:"staff_id"`
	Approval string    `json:"approval"`
	ClassID  string    `json:"class_id"`
	By       string    `json:"by"`
	At       time.Time `json:"at"`
	Undone   bool      `json:"undone"`
	Files    []File    `json:"files"`
}

// File is a scan, without its content.
type File struct {
	ID   string `json:"file_id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

// book is all that is on file for one agency, or for one person of it.
type book struct {
	kinds   []need.Kind
	people  []Person
	papers  map[string][]Paper
	credits map[string][]Credit
	started map[string]bool // kinds of which somebody here has one
}

func (s *Server) kinds(ctx context.Context, q db, agency string) ([]need.Kind, error) {
	rows, err := q.Query(ctx, `SELECT kind FROM training.kinds WHERE agency_id=$1 ORDER BY place, kind_id`, agency)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[need.Kind])
}

const dayText = `coalesce(to_char(%s,'YYYY-MM-DD'),'')`

func text(col string) string { return strings.Replace(dayText, "%s", col, 1) }

func (s *Server) read(ctx context.Context, q db, agency, staff string) (*book, error) {
	b := &book{papers: map[string][]Paper{}, credits: map[string][]Credit{}, started: map[string]bool{}}
	var known bool
	if err := q.QueryRow(ctx, `SELECT true FROM training.agencies WHERE agency_id=$1`, agency).Scan(&known); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, no(404, "no_agency", "There is no agency %s here.", clip(agency, 60))
		}
		return nil, err
	}
	var err error
	if b.kinds, err = s.kinds(ctx, q, agency); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT staff_id, name, level, `+text("hired_on")+` AS hired_on, `+text("birth_date")+` AS birth_date, in_dispatch, active, email, note, way, `+text("way_done")+` AS way_done, dispatch_level, `+text("dispatch_until")+` AS dispatch_until
		FROM training.people WHERE agency_id=$1 AND ($2='' OR staff_id=$2) ORDER BY name, staff_id`, agency, staff)
	if err != nil {
		return nil, err
	}
	if b.people, err = pgx.CollectRows(rows, pgx.RowToStructByName[Person]); err != nil {
		return nil, err
	}
	if staff != "" && len(b.people) == 0 {
		return nil, no(404, "no_person", "There is no such person.")
	}
	files := map[string][]File{}
	var f File
	var of string
	rows, err = q.Query(ctx, `SELECT f.of_id, f.file_id, f.name, f.type FROM training.files f WHERE f.agency_id=$1 AND ($2='' OR f.of_id IN (SELECT paper_id FROM training.papers WHERE agency_id=$1 AND staff_id=$2 UNION SELECT credit_id FROM training.credits WHERE agency_id=$1 AND staff_id=$2)) ORDER BY f.at`, agency, staff)
	if err != nil {
		return nil, err
	}
	if _, err := pgx.ForEachRow(rows, []any{&of, &f.ID, &f.Name, &f.Type}, func() error { files[of] = append(files[of], f); return nil }); err != nil {
		return nil, err
	}
	var p Paper
	rows, err = q.Query(ctx, `SELECT paper_id, staff_id, kind_id, number, `+text("from_date")+`, `+text("to_date")+`, level, declined, `+text("checked_on")+`, checked_by, coalesce(class_id,''), note, by_whom, at, undone FROM training.papers WHERE agency_id=$1 AND ($2='' OR staff_id=$2) ORDER BY from_date DESC NULLS LAST, at DESC, paper_id`, agency, staff)
	if err != nil {
		return nil, err
	}
	if _, err := pgx.ForEachRow(rows, []any{&p.ID, &p.StaffID, &p.KindID, &p.Number, &p.From, &p.To, &p.Level, &p.Declined, &p.Checked, &p.CheckedBy, &p.ClassID, &p.Note, &p.By, &p.At, &p.Undone}, func() error {
		x := p
		x.Files = append([]File{}, files[p.ID]...)
		b.papers[p.StaffID] = append(b.papers[p.StaffID], x)
		return nil
	}); err != nil {
		return nil, err
	}
	var c Credit
	rows, err = q.Query(ctx, `SELECT credit_id, staff_id, title, `+text("on_date")+`, area, minutes, approval, coalesce(class_id,''), by_whom, at, undone FROM training.credits WHERE agency_id=$1 AND ($2='' OR staff_id=$2) ORDER BY on_date DESC, at DESC, credit_id`, agency, staff)
	if err != nil {
		return nil, err
	}
	if _, err := pgx.ForEachRow(rows, []any{&c.ID, &c.StaffID, &c.Title, &c.On, &c.Area, &c.Minutes, &c.Approval, &c.ClassID, &c.By, &c.At, &c.Undone}, func() error {
		x := c
		x.Files = append([]File{}, files[c.ID]...)
		b.credits[c.StaffID] = append(b.credits[c.StaffID], x)
		return nil
	}); err != nil {
		return nil, err
	}
	var k string
	rows, err = q.Query(ctx, `SELECT DISTINCT kind_id FROM training.papers WHERE agency_id=$1 AND NOT undone`, agency)
	if err != nil {
		return nil, err
	}
	_, err = pgx.ForEachRow(rows, []any{&k}, func() error { b.started[k] = true; return nil })
	return b, err
}

// asked are the kinds that count now: active, and somebody here has one. Before that the
// list is empty, and nobody is stopped for a card that no one typed in yet.
func (b *book) asked(private bool) []need.Kind {
	out := []need.Kind{}
	for _, k := range b.kinds {
		if k.Active && b.started[k.ID] && (private || !k.Private) {
			out = append(out, k)
		}
	}
	return out
}

func (b *book) held(staff string) []need.Paper {
	out := []need.Paper{}
	for _, p := range b.papers[staff] {
		if !p.Undone {
			out = append(out, p.Paper)
		}
	}
	return out
}

func (b *book) taken(staff string) []need.Credit {
	out := []need.Credit{}
	for _, c := range b.credits[staff] {
		if !c.Undone {
			out = append(out, c.Credit)
		}
	}
	return out
}

func (b *book) states(p Person, private bool, day need.Day) []need.State {
	out := []need.State{}
	held := b.held(p.StaffID)
	for _, k := range b.asked(private) {
		if p.needs().Needs(k) {
			out = append(out, need.Look(p.needs(), k, held, day))
		}
	}
	return out
}

// Row is one person in the list of everyone.
type Row struct {
	StaffID string        `json:"staff_id"`
	Name    string        `json:"name"`
	Level   string        `json:"level"`
	MayWork bool          `json:"may_work"`
	States  []need.State  `json:"states"`
	Renewal *need.Renewal `json:"renewal"`
	Dispute string        `json:"dispute"` // how dispatch's own date differs
}

// Shift is one that somebody is planned on who may not work then.
type Shift struct {
	ShiftID string    `json:"shift_id"`
	StaffID string    `json:"staff_id"`
	Name    string    `json:"name"`
	Date    need.Day  `json:"service_date"`
	Start   time.Time `json:"start_at"`
	End     time.Time `json:"end_at"`
	Vehicle string    `json:"vehicle"`
	Why     []string  `json:"why"` // names of what is missing
}

func (b *book) row(p Person, private bool, today need.Day) Row {
	r := Row{StaffID: p.StaffID, Name: p.Name, Level: p.Level, States: b.states(p, private, today)}
	r.MayWork = len(need.Stopped(p.needs(), b.asked(true), b.held(p.StaffID), today)) == 0
	if x, ok := need.Renew(p.Way, p.WayDone, b.kinds, b.held(p.StaffID), b.taken(p.StaffID), today); ok {
		r.Renewal = &x
		if p.DUntil != "" && p.DUntil != x.To {
			r.Dispute = string(p.DUntil)
		}
	}
	return r
}

// Today is the first page.
func (s *Server) Today(ctx context.Context, agency string, private bool) (map[string]any, error) {
	b, err := s.read(ctx, s.DB, agency, "")
	if err != nil {
		return nil, err
	}
	today := s.now()
	rows, stopped := []Row{}, map[string]bool{}
	for _, p := range b.people {
		if !p.Active {
			continue
		}
		r := b.row(p, private, today)
		rows = append(rows, r)
		stopped[p.StaffID] = !r.MayWork
	}
	ahead, err := s.shifts(ctx, b, agency, today, today.Add(21), private)
	if err != nil {
		return nil, err
	}
	ahead = slices.DeleteFunc(ahead, func(x Shift) bool { return x.End.Before(s.Now()) })
	classes, err := s.classes(ctx, s.DB, agency, `AND (status='planned' OR on_date>=$2::date-30)`, today)
	if err != nil {
		return nil, err
	}
	var trouble string
	var at *time.Time
	if err := s.DB.QueryRow(ctx, `SELECT trouble, dispatch_at FROM training.agencies WHERE agency_id=$1`, agency).Scan(&trouble, &at); err != nil {
		return nil, err
	}
	empty := []string{}
	for _, k := range b.kinds {
		if k.Active && len(k.Levels) > 0 && !b.started[k.ID] && (private || !k.Private) {
			empty = append(empty, k.ID)
		}
	}
	return map[string]any{"today": today, "people": rows, "kinds": visible(b.kinds, private), "shifts": ahead, "classes": classes, "not_started": empty, "areas": need.Areas,
		"other_parts": map[string]any{"dispatch": s.Dispatch != nil, "dispatch_at": at, "trouble": trouble}}, nil
}

func visible(kinds []need.Kind, private bool) []need.Kind {
	out := []need.Kind{}
	for _, k := range kinds {
		if private || !k.Private {
			out = append(out, k)
		}
	}
	return out
}

// shifts finds those that somebody is planned on, or worked, who may not work on that day.
func (s *Server) shifts(ctx context.Context, b *book, agency string, from, to need.Day, private bool) ([]Shift, error) {
	rows, err := s.DB.Query(ctx, `SELECT shift_id, staff_id, to_char(service_date,'YYYY-MM-DD'), start_at, end_at, vehicle FROM training.shifts WHERE agency_id=$1 AND service_date BETWEEN $2 AND $3 ORDER BY start_at, shift_id, staff_id`, agency, from, to)
	if err != nil {
		return nil, err
	}
	who, held := map[string]Person{}, map[string][]need.Paper{}
	for _, p := range b.people {
		who[p.StaffID], held[p.StaffID] = p, b.held(p.StaffID)
	}
	kinds, name := b.asked(true), map[string]string{}
	for _, k := range kinds {
		name[k.ID] = k.Name
		if k.Private && !private {
			name[k.ID] = "Something else"
		}
	}
	out := []Shift{}
	var x Shift
	_, err = pgx.ForEachRow(rows, []any{&x.ShiftID, &x.StaffID, &x.Date, &x.Start, &x.End, &x.Vehicle}, func() error {
		p, why := who[x.StaffID], map[string]bool{}
		// A shift over midnight has to be covered on both days.
		for _, d := range []need.Day{x.Date, need.Day(x.End.Add(-time.Minute).In(s.Zone).Format(isoDay))} {
			for _, st := range need.Stopped(p.needs(), kinds, held[x.StaffID], d) {
				why[name[st.KindID]] = true
			}
		}
		if len(why) == 0 {
			return nil
		}
		y := x
		y.Name, y.Why = p.Name, []string{}
		for w := range why {
			y.Why = append(y.Why, w)
		}
		slices.Sort(y.Why)
		out = append(out, y)
		return nil
	})
	return out, err
}

// Gaps lists the shifts in some days that somebody worked who should not have.
func (s *Server) Gaps(ctx context.Context, agency, from, to string, private bool) (map[string]any, error) {
	a, err := s.day(from)
	if err != nil {
		return nil, err
	}
	z, err := s.day(to)
	if err != nil {
		return nil, err
	}
	if z.Before(a) || z.Sub(a) > 370*24*time.Hour {
		return nil, no(400, "bad_date", "Ask for a year at most.")
	}
	b, err := s.read(ctx, s.DB, agency, "")
	if err != nil {
		return nil, err
	}
	list, err := s.shifts(ctx, b, agency, need.Day(from), need.Day(to), private)
	return map[string]any{"from": from, "to": to, "shifts": list}, err
}

// Current says for one day who may work. It gives a reason only where it is not about health.
func (s *Server) Current(ctx context.Context, agency, day string) (map[string]any, error) {
	if day == "" {
		day = string(s.now())
	}
	if _, err := s.day(day); err != nil {
		return nil, err
	}
	b, err := s.read(ctx, s.DB, agency, "")
	if err != nil {
		return nil, err
	}
	private := map[string]bool{}
	for _, k := range b.kinds {
		private[k.ID] = k.Private
	}
	type row struct {
		StaffID string   `json:"staff_id"`
		Level   string   `json:"level"`
		May     bool     `json:"may_work"`
		Why     []string `json:"why"`
	}
	list := []row{}
	for _, p := range b.people {
		if !p.Active {
			continue
		}
		r := row{p.StaffID, p.Level, true, []string{}}
		for _, x := range need.Stopped(p.needs(), b.asked(true), b.held(p.StaffID), need.Day(day)) {
			r.May = false
			if private[x.KindID] {
				r.Why = append(r.Why, "other")
			} else {
				r.Why = append(r.Why, x.KindID)
			}
		}
		list = append(list, r)
	}
	return map[string]any{"agency_id": agency, "day": day, "staff": list}, nil
}

// StaffList is the list in the words of the compliance part (its staff_load).
func (s *Server) StaffList(ctx context.Context, agency string) (map[string]any, error) {
	b, err := s.read(ctx, s.DB, agency, "")
	if err != nil {
		return nil, err
	}
	states := map[string]bool{}
	for _, k := range b.kinds {
		states[k.ID] = k.Role == "state"
	}
	type cert struct {
		Level  string   `json:"level"`
		Number string   `json:"number"`
		State  string   `json:"state"`
		From   need.Day `json:"valid_from"`
		To     need.Day `json:"valid_to"`
	}
	type row struct {
		StaffID string   `json:"staff_id"`
		Last    string   `json:"last_name"`
		First   string   `json:"first_name"`
		Chart   string   `json:"chart_name"`
		Birth   need.Day `json:"birth_date,omitempty"`
		Certs   []cert   `json:"certificates"`
	}
	list := []row{}
	for _, p := range b.people {
		first, last := split(p.Name)
		r := row{StaffID: p.StaffID, First: first, Last: last, Chart: p.Name, Birth: p.Birth, Certs: []cert{}}
		for _, h := range b.papers[p.StaffID] {
			if states[h.KindID] && !h.Undone && !h.Declined {
				l := h.Level
				if l != "emt" && l != "aemt" && l != "paramedic" {
					l = "other"
				}
				r.Certs = append(r.Certs, cert{l, h.Number, "TX", h.From, h.To})
			}
		}
		list = append(list, r)
	}
	return map[string]any{"agency_id": agency, "staff": list}, nil
}

func split(name string) (first, last string) {
	w := strings.Fields(name)
	if len(w) < 2 {
		return "", name
	}
	return strings.Join(w[:len(w)-1], " "), w[len(w)-1]
}

// One is one person's own page.
func (s *Server) One(ctx context.Context, agency, staff string, private bool) (map[string]any, error) {
	b, err := s.read(ctx, s.DB, agency, staff)
	if err != nil {
		return nil, err
	}
	p, today := b.people[0], s.now()
	hidden := map[string]bool{}
	for _, k := range b.kinds {
		hidden[k.ID] = k.Private && !private
	}
	papers := slices.DeleteFunc(slices.Clone(b.papers[staff]), func(x Paper) bool { return hidden[x.KindID] })
	if papers == nil {
		papers = []Paper{}
	}
	credits := b.credits[staff]
	if credits == nil {
		credits = []Credit{}
	}
	if !private {
		p.Birth, p.Email, p.Note = "", "", ""
	}
	out := map[string]any{"person": p, "row": b.row(p, private, today), "papers": papers, "credits": credits, "kinds": visible(b.kinds, private), "areas": need.Areas, "education": nil, "today": today}
	if r, ok := need.Renew(p.Way, p.WayDone, b.kinds, b.held(staff), b.taken(staff), today); ok {
		lv := p.Level
		for _, h := range b.papers[staff] {
			if !h.Undone && h.To == r.To && h.Level != "" {
				lv = h.Level
			}
		}
		if e, ok := need.Education(lv, r.From, max(r.To, today), today, b.taken(staff)); ok {
			out["education"] = e
		}
	}
	return out, nil
}
