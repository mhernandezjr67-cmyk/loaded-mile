package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/hours/pay"
)

// Period is a pay period. To is the first moment after it.
type Period struct {
	First string    `json:"start_date"`
	Last  string    `json:"end_date"`
	From  time.Time `json:"-"`
	To    time.Time `json:"-"`
}

// period gives the pay period that a day is in.
func (s *Server) period(set Settings, day time.Time) Period {
	d := day.In(s.Zone)
	at := func(y int, m time.Month, n int) time.Time { return time.Date(y, m, n, 0, 0, 0, 0, s.Zone) }
	from := func(a, z time.Time, start int) Period {
		return Period{a.Format(isoDay), z.AddDate(0, 0, -1).Format(isoDay), a, z}.shift(start, s.Zone)
	}
	switch set.Period {
	case "month":
		return from(at(d.Year(), d.Month(), 1), at(d.Year(), d.Month()+1, 1), 0)
	case "half_month":
		if d.Day() <= 15 {
			return from(at(d.Year(), d.Month(), 1), at(d.Year(), d.Month(), 16), 0)
		}
		return from(at(d.Year(), d.Month(), 16), at(d.Year(), d.Month()+1, 1), 0)
	}
	w := s.rules(set).Week(d).In(s.Zone)
	a, n := at(w.Year(), w.Month(), w.Day()), 7
	if set.Period == "two_weeks" {
		n = 14
		first, err := time.ParseInLocation(isoDay, set.PeriodFirst, s.Zone)
		if err == nil {
			days := int((time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, time.UTC).Unix() - time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, time.UTC).Unix()) / 86400)
			if ((days/7)%2+2)%2 == 1 {
				a = at(a.Year(), a.Month(), a.Day()-7)
			}
		}
	}
	return from(a, at(a.Year(), a.Month(), a.Day()+n), set.WeekStart)
}

// periodOn gives the period of a date: the one that starts on it, on the day that periods
// change.
func (s *Server) periodOn(set Settings, d time.Time) Period {
	return s.period(set, time.Date(d.Year(), d.Month(), d.Day(), 0, set.WeekStart, 0, 0, s.Zone))
}

// shift moves both ends to the minute the workweek starts.
func (p Period) shift(minutes int, z *time.Location) Period {
	p.From = time.Date(p.From.Year(), p.From.Month(), p.From.Day(), 0, minutes, 0, 0, z)
	p.To = time.Date(p.To.Year(), p.To.Month(), p.To.Day(), 0, minutes, 0, 0, z)
	return p
}

// piece fits a period between those that are approved already. It matters only after the
// length of the periods or the start of the workweek was changed.
func (p Period) piece(day string, past []Approved) Period {
	move := func(d string, n int) string {
		t, _ := time.Parse(isoDay, d)
		return t.AddDate(0, 0, n).Format(isoDay)
	}
	for _, a := range past {
		if next := move(a.Last, 1); next <= day && next >= p.First {
			p.From, p.First = a.To, next
		}
		if prev := move(a.First, -1); prev >= day && prev <= p.Last {
			p.To, p.Last = a.From, prev
		}
	}
	return p
}

func on(day string, past []Approved) *Approved {
	for i, a := range past {
		if a.First <= day && day <= a.Last {
			return &past[i]
		}
	}
	return nil
}

// Other is pay that is not for time on duty.
type Other struct {
	OtherID string `json:"other_id" db:"other_id"`
	StaffID string `json:"staff_id" db:"staff_id"`
	OnDate  string `json:"on_date" db:"on_date"`
	Kind    string `json:"kind" db:"kind"`
	Minutes int64  `json:"minutes" db:"minutes"`
	Cents   int64  `json:"cents" db:"cents"`
	From    string `json:"from_date" db:"from_date"`
	To      string `json:"to_date" db:"to_date"`
	Note    string `json:"note" db:"note"`
	By      string `json:"by" db:"by_whom"`
	Undone  bool   `json:"undone" db:"undone"`
}

// OtherKind is one kind of other pay.
type OtherKind struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Rate  bool   `json:"in_regular_rate"`
	Hours bool   `json:"in_hours"`
	Why   string `json:"why"`
}

func otherKind(key string) (OtherKind, bool) {
	for _, k := range OtherKinds {
		if k.Key == key {
			return k, true
		}
	}
	return OtherKind{}, false
}

// OtherKinds are the kinds of other pay. Rate says that it is part of the regular rate,
// so that overtime is owed on it. Hours says that it is given in hours.
var OtherKinds = []OtherKind{
	{"leave", "Paid leave", false, true, "Hours that nobody worked count for no overtime (29 CFR 778.218)."},
	{"holiday", "Holiday not worked", false, true, "Hours that nobody worked count for no overtime (29 CFR 778.219)."},
	{"bonus", "Promised bonus", true, false, "It was promised, so overtime is owed on it (29 CFR 778.208 to 778.211)."},
	{"on_call", "On-call pay", true, false, "Pay for being ready at home raises the regular rate of that week (29 CFR 778.223)."},
	{"gift", "Gift, or a bonus nobody was promised", false, false, "Only when nothing was promised or announced (29 CFR 778.211 and 778.212)."},
	{"expense", "Paid back expense", false, false, "Not pay (29 CFR 778.217)."},
	{"deduction", "Agreed deduction", false, false, "Texas needs the person's written consent first (Labor Code 61.018)."},
}

func (s *Server) others(ctx context.Context, q db, agency, from, to string) ([]Other, error) {
	rows, err := q.Query(ctx, `SELECT other_id, staff_id, to_char(on_date,'YYYY-MM-DD') AS on_date, kind, minutes, cents, coalesce(to_char(from_date,'YYYY-MM-DD'),'') AS from_date, coalesce(to_char(to_date,'YYYY-MM-DD'),'') AS to_date, note, by_whom, undone FROM hours.others WHERE agency_id=$1 AND hours.others.on_date BETWEEN $2 AND $3 ORDER BY hours.others.on_date, other_id`, agency, from, to)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[Other])
}

// NewOther keeps one.
func (s *Server) NewOther(ctx context.Context, agency, who string, o Other) (string, error) {
	k, ok := otherKind(o.Kind)
	if !ok {
		return "", no(400, "bad_kind", "There is no such kind of pay.")
	}
	on, err := s.day(o.OnDate)
	if err != nil {
		return "", err
	}
	o.Note = clip(o.Note, 300)
	id := newID("OTH")
	return id, s.do(ctx, agency, who, "other", o.StaffID, k.Name+" "+o.OnDate, func(tx pgx.Tx) error {
		set, _, err := s.settings(ctx, tx, agency)
		if err != nil {
			return err
		}
		all, err := s.people(ctx, tx, agency)
		if err != nil {
			return err
		}
		n := slices.IndexFunc(all, func(p Person) bool { return p.StaffID == o.StaffID })
		if n < 0 {
			return no(404, "no_person", "There is no such person.")
		}
		if k.Hours {
			if o.Minutes < 1 || o.Minutes > 400*60 {
				return no(400, "bad_hours", "How many hours?")
			}
			c, ok := all[n].rate(set)("", on)
			if !ok {
				return no(400, "no_rate", "%s has no hourly rate on that day.", all[n].Name)
			}
			o.Cents = (o.Minutes*c + 30) / 60
		} else {
			o.Minutes = 0
			if o.Cents < 1 || o.Cents > 100_000_00 {
				return no(400, "bad_amount", "The amount is not right.")
			}
		}
		if o.Kind == "deduction" {
			if o.Note == "" {
				return no(400, "no_consent", "Say what it is for, and when the person agreed to it in writing. Without that, nothing may be taken from pay (Texas Labor Code 61.018).")
			}
			o.Cents = -o.Cents
		}
		var from, to *string
		if o.Kind == "bonus" {
			a, err := s.day(cmp.Or(o.From, o.OnDate))
			if err != nil {
				return err
			}
			z, err := s.day(cmp.Or(o.To, o.OnDate))
			if err != nil {
				return err
			}
			if z.Before(a) || z.Sub(a) > 370*24*time.Hour {
				return no(400, "bad_date", "The time the bonus was earned in is not right.")
			}
			from, to = iso(&a), iso(&z)
		} else if o.Kind == "on_call" {
			from, to = iso(&on), iso(&on)
		}
		_, err = tx.Exec(ctx, `INSERT INTO hours.others (other_id, agency_id, staff_id, on_date, kind, minutes, cents, from_date, to_date, note, by_whom, at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`, id, agency, o.StaffID, on.Format(isoDay), o.Kind, o.Minutes, o.Cents, from, to, o.Note, who, s.Now())
		return err
	})
}

// UndoOther takes one back. It stays in the record.
func (s *Server) UndoOther(ctx context.Context, agency, who, id string) error {
	return s.do(ctx, agency, who, "other_undone", "", id, func(tx pgx.Tx) error {
		got, err := tx.Exec(ctx, `UPDATE hours.others SET undone=true WHERE agency_id=$1 AND other_id=$2 AND NOT undone`, agency, id)
		if err == nil && got.RowsAffected() == 0 {
			return no(404, "no_other", "There is no such entry.")
		}
		return err
	})
}

// Slip is what one person is owed for a period.
type Slip struct {
	StaffID     string           `json:"staff_id"`
	Name        string           `json:"name"`
	PayrollID   string           `json:"payroll_id"`
	Exempt      bool             `json:"exempt"`
	Minutes     int64            `json:"minutes"`
	Over        int64            `json:"overtime_minutes"`
	Sleep       int64            `json:"sleep_minutes"`
	Cents       int64            `json:"cents"`
	Weeks       []SlipWeek       `json:"weeks"`
	Lines       []pay.Line       `json:"lines"`
	Corrections map[string]int64 `json:"corrections,omitempty"` // by the first day of the earlier period
	Issues      []Issue          `json:"issues"`
}

// SlipWeek is one workweek on a slip.
type SlipWeek struct {
	Start   string `json:"start_date"`
	Minutes int64  `json:"minutes"`
	Over    int64  `json:"overtime_minutes"`
	Regular int64  `json:"regular_rate_hundredths"`
	Days    []Day  `json:"days"`
	Later   bool   `json:"overtime_later"` // the week ends after the period, and its overtime comes with the next one
}

// Day is one day's work.
type Day struct {
	Date    string `json:"date"`
	Minutes int64  `json:"minutes"`
}

// slips works out a period from the times as they are now.
// set is the setup to work it out with, and then holds what it said about each person when
// the period was approved.
func (s *Server) slips(ctx context.Context, q db, agency string, p Period, set Settings, then map[string]Then, past []Approved) ([]*Slip, []Issue, error) {
	rules := s.rules(set)
	list, err := s.others(ctx, q, agency, p.First, p.Last)
	if err != nil {
		return nil, nil, err
	}
	list = slices.DeleteFunc(list, func(o Other) bool { return o.Undone })
	from, to := rules.Week(p.From), rules.Week(p.To.Add(-time.Minute))
	to = rules.WeekEnd(to)
	begin, stop := from, to
	for _, o := range list {
		if o.From != "" {
			a, _ := s.day(o.From)
			z, _ := s.day(o.To)
			if w := rules.Week(a.Add(12 * time.Hour)); w.Before(begin) {
				begin = w
			}
			if w := rules.WeekEnd(rules.Week(z.Add(12 * time.Hour))); w.After(stop) {
				stop = w
			}
		}
	}
	w, err := s.count(ctx, q, agency, begin, stop, set, past)
	if err != nil {
		return nil, nil, err
	}
	parts := map[string]map[int64][]pay.Part{} // by person and workweek
	for _, d := range w.duties {
		if d.Forgot {
			continue // it has an issue of its own, and no end to pay to
		}
		for _, x := range d.Parts {
			k := rules.Week(x.From).Unix()
			if parts[d.StaffID] == nil {
				parts[d.StaffID] = map[int64][]pay.Part{}
			}
			parts[d.StaffID][k] = append(parts[d.StaffID][k], x)
		}
	}
	name := map[string]string{"overtime": "Overtime", "bonus_overtime": "Overtime on a bonus"}
	for _, k := range set.Kinds {
		name[k.Key] = k.Name
	}
	out := []*Slip{}
	for i := range w.people {
		person := &w.people[i]
		if t, ok := then[person.StaffID]; ok {
			person.Exempt, person.Kind = t.Exempt, t.Kind
		}
		sl := &Slip{StaffID: person.StaffID, Name: person.Name, PayrollID: person.PayrollID, Exempt: person.Exempt, Weeks: []SlipWeek{}, Lines: []pay.Line{}, Issues: []Issue{}}
		find := person.rate(set)
		rate := func(kind string, on time.Time) (int64, bool) {
			c, _ := find(kind, on.In(s.Zone)) // without a rate it is 0, and an issue says so
			return c, true
		}
		usual := cmp.Or(person.Kind, set.Kinds[0].Key)
		all := map[int64]pay.WeekPay{}
		whole := func(at time.Time) pay.WeekPay {
			if x, ok := all[at.Unix()]; ok {
				return x
			}
			x, _ := rules.WeekPay(at, parts[person.StaffID][at.Unix()], rate, nil, person.Exempt)
			all[at.Unix()] = x
			return x
		}
		var straight []pay.Line
		for at := from; at.Before(to); at = rules.WeekEnd(at) {
			mine := parts[person.StaffID][at.Unix()]
			full := whole(at)
			var in []pay.Part
			days := map[string]int64{}
			var order []string
			for _, x := range mine {
				if x.From.Before(p.From) {
					x.From = p.From
				}
				if x.To.After(p.To) {
					x.To = p.To
				}
				if !x.To.After(x.From) {
					continue
				}
				if x.Kind == "" {
					x.Kind = usual
				}
				if !x.Work {
					if x.Why == "sleep" {
						sl.Sleep += x.Minutes()
					}
					continue
				}
				in = append(in, x)
				d := x.From.In(s.Zone).Format(isoDay)
				if days[d] == 0 {
					order = append(order, d)
				}
				days[d] += x.Minutes()
			}
			if len(in) == 0 && (full.Premium == 0 || rules.WeekEnd(at).After(p.To)) {
				continue
			}
			part, _ := rules.WeekPay(at, in, rate, nil, true)
			straight = append(straight, part.Lines...)
			sl.Minutes += part.Minutes
			end := rules.WeekEnd(at)
			week := SlipWeek{Start: at.In(s.Zone).Format(isoDay), Minutes: full.Minutes, Over: full.Over, Regular: full.Regular, Days: []Day{}, Later: end.After(p.To)}
			slices.Sort(order)
			for _, d := range order {
				week.Days = append(week.Days, Day{d, days[d]})
			}
			// Overtime is paid with the period in which its workweek ends (29 CFR 778.106).
			if !week.Later && full.Premium > 0 {
				sl.Over += full.Over
				l := full.Lines[len(full.Lines)-1]
				l.Kind = "week of " + at.In(s.Zone).Format("Jan 2")
				straight = append(straight, l)
			}
			if full.Minutes > 0 && full.Regular < 72500 && !person.Exempt && full.Straight > 0 {
				sl.Issues = append(sl.Issues, Issue{"low_wage", true, person.StaffID, "", "", fmt.Sprintf("In the week of %s this comes to less than $7.25 an hour.", at.In(s.Zone).Format("January 2"))})
			}
			sl.Weeks = append(sl.Weeks, week)
		}
		sl.Lines = join(straight)
		for _, o := range list {
			if o.StaffID != person.StaffID {
				continue
			}
			k, _ := otherKind(o.Kind)
			l := pay.Line{Code: o.Kind, Kind: k.Name, Minutes: o.Minutes, Cents: o.Cents, Why: o.Note}
			if o.Minutes > 0 {
				l.Rate = (o.Cents*60 + o.Minutes/2) / o.Minutes
			}
			sl.Lines = append(sl.Lines, l)
			if !k.Rate || person.Exempt {
				continue
			}
			// The bonus belongs in equal shares to the workweeks it was earned in.
			a, _ := s.day(o.From)
			z, _ := s.day(o.To)
			var weeks []time.Time
			for at := rules.Week(a.Add(12 * time.Hour)); !at.After(z.Add(12 * time.Hour)); at = rules.WeekEnd(at) {
				if whole(at).Minutes > 0 {
					weeks = append(weeks, at)
				}
			}
			var more, over int64
			for i, at := range weeks {
				share := o.Cents/int64(len(weeks)) + btoi(int64(i) < o.Cents%int64(len(weeks)))
				if x := pay.OnBonus(share, whole(at).Over, whole(at).Minutes); x > 0 {
					more += x
					over += whole(at).Over
				}
			}
			if more > 0 {
				sl.Lines = append(sl.Lines, pay.Line{Code: "bonus_overtime", Kind: "Overtime on it", Minutes: over, Cents: more, Why: fmt.Sprintf("%s over 40 in the weeks it was earned in. Half of what it adds to each hour (29 CFR 778.209).", pay.Clock(over))})
			}
		}
		for i := range sl.Lines {
			sl.Cents += sl.Lines[i].Cents
			if n := name[sl.Lines[i].Kind]; n != "" && sl.Lines[i].Code == "regular" {
				sl.Lines[i].Kind = n
			}
		}
		for _, x := range w.issues {
			if x.StaffID != person.StaffID {
				continue
			}
			if d := x.at(w, s); d.Before(p.From) || !d.Before(p.To) {
				if x.Code != "no_rate" {
					continue
				}
			}
			sl.Issues = append(sl.Issues, x)
		}
		if len(sl.Lines) > 0 || len(sl.Issues) > 0 || len(sl.Weeks) > 0 {
			out = append(out, sl)
		}
	}
	return out, w.issues, nil
}

// at says when the thing an issue is about began.
func (x Issue) at(w *worked, s *Server) time.Time {
	for _, d := range w.duties {
		if d.DutyID == x.DutyID && x.DutyID != "" {
			return d.From
		}
	}
	if x.Code == "missed" || x.Code == "class" { // its words hold the day; the shift itself is not loaded here
		for _, m := range w.missed {
			if m.shift == x.ShiftID && m.staff == x.StaffID {
				return m.at
			}
		}
	}
	return time.Time{}
}

func btoi(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// join puts lines of the same kind and rate together.
func join(l []pay.Line) []pay.Line {
	out := []pay.Line{}
	for _, x := range l {
		if x.Minutes == 0 && x.Cents == 0 {
			continue
		}
		i := -1
		if x.Code != "overtime" {
			i = slices.IndexFunc(out, func(y pay.Line) bool { return y.Code == x.Code && y.Kind == x.Kind && y.Rate == x.Rate })
		}
		if i < 0 {
			out = append(out, x)
			continue
		}
		out[i].Minutes += x.Minutes
		out[i].Cents += x.Cents
	}
	rank := map[string]int{"regular": 0, "extra": 1, "overtime": 2}
	slices.SortStableFunc(out, func(a, b pay.Line) int { return rank[a.Code] - rank[b.Code] })
	return out
}

// Approved is a period as a person approved it.
type Approved struct {
	First string    `json:"start_date" db:"start_date"`
	Last  string    `json:"end_date" db:"end_date"`
	By    string    `json:"approved_by" db:"approved_by"`
	At    time.Time `json:"approved_at" db:"approved_at"`
	Slips []*Slip   `json:"slips" db:"slips"`

	Set  Settings        `json:"-" db:"settings"`
	Then map[string]Then `json:"-" db:"people"`
	From time.Time       `json:"-" db:"from_at"`
	To   time.Time       `json:"-" db:"to_at"`
}

// Then is what the list of people said when a period was approved.
type Then struct {
	Exempt bool   `json:"exempt"`
	Kind   string `json:"kind"`
}

func (s *Server) approved(ctx context.Context, q db, agency string, most int) ([]Approved, error) {
	rows, err := q.Query(ctx, `SELECT to_char(start_date,'YYYY-MM-DD') AS start_date, to_char(end_date,'YYYY-MM-DD') AS end_date, approved_by, approved_at, slips, settings, people, from_at, to_at FROM hours.periods WHERE agency_id=$1 ORDER BY hours.periods.start_date DESC LIMIT $2`, agency, most)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[Approved])
}

// Sheet is a period with everything a person needs to approve it.
type Sheet struct {
	Period
	Approved *Approved `json:"approved"` // null until somebody approves it
	Ended    bool      `json:"ended"`
	Slips    []*Slip   `json:"slips"`
	Cents    int64     `json:"cents"`
	Minutes  int64     `json:"minutes"`
	Over     int64     `json:"overtime_minutes"`
	Blocked  int       `json:"blocked"` // issues to settle first
}

// PeriodSheet gives one period: as approved, or as it is now, with what is owed from
// earlier periods whose times were changed after they were approved.
func (s *Server) PeriodSheet(ctx context.Context, q db, agency, day string) (*Sheet, error) {
	set, _, err := s.settings(ctx, q, agency)
	if err != nil {
		return nil, err
	}
	d, err := s.day(day)
	if err != nil {
		return nil, err
	}
	past, err := s.approved(ctx, q, agency, 60)
	if err != nil {
		return nil, err
	}
	if a := on(day, past); a != nil {
		sh := &Sheet{Period: Period{a.First, a.Last, a.From, a.To}, Approved: a, Slips: a.Slips, Ended: true}
		a.Slips = nil
		sh.sum()
		return sh, nil
	}
	p := s.periodOn(set, d).piece(day, past)
	sh := &Sheet{Period: p, Ended: !s.Now().Before(p.To)}
	if sh.Slips, _, err = s.slips(ctx, q, agency, p, set, nil, past); err != nil {
		return nil, err
	}
	by := map[string]*Slip{}
	for _, x := range sh.Slips {
		by[x.StaffID] = x
	}
	// What was approved before, and what it comes to today.
	paid := map[string]map[string]int64{} // corrections already paid, by period and person
	for _, a := range past {
		for _, x := range a.Slips {
			for first, c := range x.Corrections {
				if paid[first] == nil {
					paid[first] = map[string]int64{}
				}
				paid[first][x.StaffID] += c
			}
		}
	}
	for i := min(len(past), 6) - 1; i >= 0; i-- {
		a := past[i]
		if a.First >= p.First {
			continue
		}
		now, _, err := s.slips(ctx, q, agency, Period{a.First, a.Last, a.From, a.To}, a.Set, a.Then, past)
		if err != nil {
			return nil, err
		}
		was := map[string]int64{}
		names := map[string]*Slip{}
		for _, x := range a.Slips {
			was[x.StaffID] = x.Cents
			for _, c := range x.Corrections { // these belong to still earlier periods
				was[x.StaffID] -= c
			}
			names[x.StaffID] = x
		}
		ids := map[string]int64{}
		for id := range was {
			ids[id] = 0
		}
		for _, x := range now {
			ids[x.StaffID] = x.Cents
			names[x.StaffID] = x
		}
		order := make([]string, 0, len(ids))
		for id := range ids {
			order = append(order, id)
		}
		slices.Sort(order)
		for _, id := range order {
			owed := ids[id] - was[id] - paid[a.First][id]
			if owed == 0 {
				continue
			}
			x := by[id]
			if x == nil {
				x = &Slip{StaffID: id, Name: names[id].Name, PayrollID: names[id].PayrollID, Weeks: []SlipWeek{}, Lines: []pay.Line{}, Issues: []Issue{}}
				by[id] = x
				sh.Slips = append(sh.Slips, x)
			}
			what := fmt.Sprintf("%s to %s", a.First, a.Last)
			f, _ := s.day(a.First)
			l, _ := s.day(a.Last)
			words := f.Format("January 2") + " to " + l.Format("January 2")
			if owed < 0 {
				x.Issues = append(x.Issues, Issue{"paid_too_much", false, id, "", "", fmt.Sprintf("For %s, $%d.%02d too much was approved. Nothing is taken off here. Texas needs the person's written consent for that (Labor Code 61.018).", words, -owed/100, -owed%100)})
				continue
			}
			x.Lines = append(x.Lines, pay.Line{Code: "correction", Kind: what, Cents: owed, Why: "A time or a rate was changed after that period was approved."})
			x.Cents += owed
			if x.Corrections == nil {
				x.Corrections = map[string]int64{}
			}
			x.Corrections[a.First] = owed
		}
	}
	slices.SortFunc(sh.Slips, func(a, b *Slip) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.StaffID, b.StaffID)) })
	sh.sum()
	return sh, nil
}

func (sh *Sheet) sum() {
	for _, x := range sh.Slips {
		sh.Cents += x.Cents
		sh.Minutes += x.Minutes
		sh.Over += x.Over
		if sh.Approved == nil {
			for _, i := range x.Issues {
				if i.Block {
					sh.Blocked++
				}
			}
		}
	}
}

// Approve keeps a period as it is now. seen is the sum that the person had before them,
// so that nothing they did not see is approved.
func (s *Server) Approve(ctx context.Context, agency, who, day string, seen int64) error {
	return s.do(ctx, agency, who, "approved", "", day, func(tx pgx.Tx) error {
		sh, err := s.PeriodSheet(ctx, tx, agency, day)
		switch {
		case err != nil:
			return err
		case sh.Approved != nil:
			return no(409, "approved", "This period is approved already.")
		case !sh.Ended:
			return no(409, "not_over", "This period is not over yet.")
		case sh.Blocked > 0:
			return no(409, "blocked", "There are still %d things to settle first.", sh.Blocked)
		case sh.Cents != seen:
			return no(409, "changed", "Something changed since you opened this page. Look at the numbers again.")
		}
		b, err := json.Marshal(sh.Slips)
		if err != nil {
			return err
		}
		// Older time that is not approved comes first, or its overtime could fall between two periods.
		past, err := s.approved(ctx, tx, agency, 1)
		if err != nil {
			return err
		}
		var since time.Time
		if len(past) > 0 {
			since = past[0].To
		}
		var older *time.Time
		if err := tx.QueryRow(ctx, `SELECT min(from_at) FROM hours.duties WHERE agency_id=$1 AND NOT removed AND from_at<$2 AND from_at>=$3`, agency, sh.From, since).Scan(&older); err != nil {
			return err
		}
		if older != nil {
			return no(409, "older", "Approve the older period first. There is time from %s.", older.In(s.Zone).Format("January 2, 2006"))
		}
		set, _, err := s.settings(ctx, tx, agency)
		if err != nil {
			return err
		}
		list, err := s.people(ctx, tx, agency)
		if err != nil {
			return err
		}
		then := map[string]Then{}
		for _, x := range list {
			then[x.StaffID] = Then{x.Exempt, x.Kind}
		}
		_, err = tx.Exec(ctx, `INSERT INTO hours.periods (agency_id, start_date, end_date, approved_by, approved_at, slips, settings, people, from_at, to_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, agency, sh.First, sh.Last, who, s.Now(), b, set, then, sh.From, sh.To)
		return err
	})
}

// Periods lists the periods, the newest first.
func (s *Server) Periods(ctx context.Context, agency string) ([]PeriodRow, error) {
	set, _, err := s.settings(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	past, err := s.approved(ctx, s.DB, agency, 60)
	if err != nil {
		return nil, err
	}
	out := []PeriodRow{}
	var first *time.Time
	if err := s.DB.QueryRow(ctx, `SELECT min(from_at) FROM hours.duties WHERE agency_id=$1`, agency).Scan(&first); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	at := s.Now().In(s.Zone)
	if set.Period == "week" || set.Period == "two_weeks" {
		at = at.Add(-time.Duration(set.WeekStart) * time.Minute) // the day starts then
	}
	for n := 0; n < 90; n++ {
		day, begin := at.Format(isoDay), ""
		if a := on(day, past); a != nil {
			begin = a.First
		} else {
			d, _ := s.day(day)
			p := s.periodOn(set, d).piece(day, past)
			keep := s.Now().Before(p.To)
			if !keep { // only when there is something to pay, which can be the overtime of a week that began before
				if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM hours.duties WHERE agency_id=$1 AND NOT removed AND from_at<$3 AND coalesce(to_at,$6)>$2) OR EXISTS (SELECT 1 FROM hours.others WHERE agency_id=$1 AND NOT undone AND on_date BETWEEN $4 AND $5)`, agency, p.From.AddDate(0, 0, -7), p.To, p.First, p.Last, s.Now()).Scan(&keep); err != nil {
					return nil, err
				}
			}
			if keep {
				out = append(out, PeriodRow{First: p.First, Last: p.Last, Ended: !s.Now().Before(p.To)})
			}
			begin = p.First
		}
		b, _ := s.day(begin)
		if first == nil || !b.After(*first) {
			break
		}
		at = b.AddDate(0, 0, -1)
	}
	for _, a := range past {
		var c int64
		for _, x := range a.Slips {
			c += x.Cents
		}
		out = append(out, PeriodRow{a.First, a.Last, &a.By, &c, true})
	}
	slices.SortFunc(out, func(a, b PeriodRow) int { return cmp.Compare(b.First, a.First) })
	return out, nil
}

// PeriodRow is one period in the list.
type PeriodRow struct {
	First string  `json:"start_date"`
	Last  string  `json:"end_date"`
	By    *string `json:"approved_by"`
	Cents *int64  `json:"cents"`
	Ended bool    `json:"ended"`
}

// OldestOpen gives the oldest period that is over and not approved.
func OldestOpen(list []PeriodRow) (first string, more bool) {
	for _, r := range list {
		if r.By == nil && r.Ended {
			first, more = r.First, true
		}
	}
	return first, more
}

// CSV is the file for the payroll company: one row for each line of each slip.
func (sh *Sheet) CSV() []byte {
	var b bytes.Buffer
	b.WriteString("\ufeff")
	w := csv.NewWriter(&b)
	w.Write([]string{"Period start", "Period end", "Payroll ID", "Staff ID", "Name", "Pay code", "Description", "Hours", "Rate", "Amount"}) //nolint:errcheck // into memory
	for _, x := range sh.Slips {
		for _, l := range x.Lines {
			hours, rate := "", ""
			if l.Minutes > 0 {
				hours = dollars((l.Minutes*100 + 30) / 60) // hundredths of an hour
			}
			if l.Rate > 0 {
				rate = dollars(l.Rate)
			}
			row := []string{sh.First, sh.Last, x.PayrollID, x.StaffID, x.Name, strings.ToUpper(l.Code), l.Kind, hours, rate, dollars(l.Cents)}
			for i, c := range row { // words that a spreadsheet would run get a mark in front
				if i >= 2 && i <= 6 && c != "" && strings.ContainsRune("=+-@\t\r", rune(c[0])) {
					row[i] = "'" + c
				}
			}
			w.Write(row) //nolint:errcheck // same
		}
	}
	w.Flush()
	return b.Bytes()
}

func dollars(c int64) string {
	if c < 0 {
		return "-" + dollars(-c)
	}
	return fmt.Sprintf("%d.%02d", c/100, c%100)
}
