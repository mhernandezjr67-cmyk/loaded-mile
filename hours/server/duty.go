package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/hours/pay"
)

// Break is a time when a person was fully off duty in the middle of one.
type Break struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Duty is one time on duty, with what it counts for.
type Duty struct {
	DutyID    string     `json:"duty_id" db:"duty_id"`
	StaffID   string     `json:"staff_id" db:"staff_id"`
	ShiftID   string     `json:"shift_id" db:"shift_id"`
	Kind      string     `json:"kind" db:"kind"`
	From      time.Time  `json:"from" db:"from_at"`
	To        *time.Time `json:"to" db:"to_at"`
	PhoneFrom *time.Time `json:"phone_from" db:"phone_from"`
	PhoneTo   *time.Time `json:"phone_to" db:"phone_to"`
	Fixed     bool       `json:"fixed" db:"fixed"`
	Long      bool       `json:"long" db:"long"`
	Off       []Break    `json:"off" db:"off"`
	Okayed    []string   `json:"okayed" db:"okayed"`
	News      bool       `json:"phone_news" db:"phone_news"`
	Start     *time.Time `json:"planned_from" db:"start_at"`
	End       *time.Time `json:"planned_to" db:"end_at"`
	Vehicle   string     `json:"vehicle" db:"vehicle"`

	Forgot bool       `json:"forgot" db:"-"` // nobody clocked out, and it should be long over
	Parts  []pay.Part `json:"-" db:"-"`
	Rest   []Break    `json:"not_counted" db:"-"` // sleep and time off that are left out
	Work   int64      `json:"work_minutes" db:"-"`
	Sleep  int64      `json:"sleep_minutes" db:"-"`
	Notes  []Issue    `json:"notes" db:"-"`
}

// Issue is something to look at. A blocking one has to be settled before a period can be
// approved.
type Issue struct {
	Code    string `json:"code"`
	Block   bool   `json:"blocking"`
	StaffID string `json:"staff_id"`
	DutyID  string `json:"duty_id"`
	ShiftID string `json:"shift_id"`
	Words   string `json:"words"`
}

const dutyCols = `d.duty_id, d.staff_id, d.shift_id, d.kind, d.from_at, d.to_at, d.phone_from, d.phone_to, d.fixed, d.long, d.off, d.okayed, d.phone_news, s.start_at, s.end_at, coalesce(s.vehicle,'') AS vehicle`

func (s *Server) duties(ctx context.Context, q db, agency string, from, to time.Time, more string, a ...any) ([]*Duty, error) {
	rows, err := q.Query(ctx, `SELECT `+dutyCols+` FROM hours.duties d LEFT JOIN hours.shifts s ON s.agency_id=d.agency_id AND s.shift_id=d.shift_id AND s.staff_id=d.staff_id WHERE d.agency_id=$1 AND NOT d.removed AND d.from_at<$3 AND coalesce(d.to_at,$4)>=$2 `+more+` ORDER BY d.from_at, d.staff_id, d.duty_id`, append([]any{agency, from, to, s.Now()}, a...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[Duty])
}

type worked struct {
	set    Settings
	people []Person
	who    map[string]*Person
	duties []*Duty
	issues []Issue
	missed []missed
}

type missed struct {
	shift, staff string
	at           time.Time
}

// look reads all duties that touch a stretch of time, counts them, and finds what is
// wrong with them.
func (s *Server) look(ctx context.Context, q db, agency string, from, to time.Time) (*worked, error) {
	set, _, err := s.settings(ctx, q, agency)
	if err != nil {
		return nil, err
	}
	past, err := s.approved(ctx, q, agency, 60)
	if err != nil {
		return nil, err
	}
	return s.count(ctx, q, agency, from, to, set, past)
}

// count is look with the setup that the weeks are cut by. A duty that began in an approved
// period is counted by the rules of that approval.
func (s *Server) count(ctx context.Context, q db, agency string, from, to time.Time, set Settings, past []Approved) (*worked, error) {
	var err error
	w := &worked{set: set, who: map[string]*Person{}, issues: []Issue{}}
	weeks := s.rules(set)
	if w.people, err = s.people(ctx, q, agency); err != nil {
		return nil, err
	}
	for i := range w.people {
		w.who[w.people[i].StaffID] = &w.people[i]
	}
	if w.duties, err = s.duties(ctx, q, agency, from, to, ""); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT shift_id, from_at, coalesce(to_at,$4) FROM hours.calls WHERE agency_id=$1 AND from_at<$3 AND coalesce(to_at,$4)>=$2 ORDER BY from_at`, agency, from.AddDate(0, 0, -3), to.AddDate(0, 0, 3), s.Now())
	if err != nil {
		return nil, err
	}
	calls := map[string][]pay.Between{}
	var shift string
	var b pay.Between
	if _, err := pgx.ForEachRow(rows, []any{&shift, &b.From, &b.To}, func() error { calls[shift] = append(calls[shift], b); return nil }); err != nil {
		return nil, err
	}
	now := s.Now()
	last := map[string]*Duty{}
	noRate := map[string]bool{}
	for _, d := range w.duties {
		p := w.who[d.StaffID]
		add := func(code string, block bool, form string, a ...any) {
			if !slices.Contains(d.Okayed, code) {
				w.issues = append(w.issues, Issue{code, block, d.StaffID, d.DutyID, d.ShiftID, fmt.Sprintf(form, a...)})
			}
		}
		end := now
		if d.To != nil {
			end = *d.To
		}
		// Still open long after it should have ended: somebody forgot to clock out.
		if d.To == nil {
			until := d.From.Add(16 * time.Hour)
			if d.End != nil {
				until = *d.End
			}
			if now.After(until.Add(time.Duration(set.OpenAfter) * time.Minute)) {
				d.Forgot, end = true, until // until somebody says when it ended
				add("open", true, "Nobody clocked out. When did it end?")
			}
		}
		in := pay.Duty{ID: d.DutyID, Kind: d.Kind, From: d.From, To: end, Long: d.Long, Agreed: p.agreed(d.From.In(s.Zone)), Calls: calls[d.ShiftID]}
		if d.ShiftID == "" {
			in.Calls = nil
		}
		if d.Start != nil && d.End != nil {
			in.Planned = &pay.Between{From: *d.Start, To: *d.End}
		}
		for _, o := range d.Off {
			in.Off = append(in.Off, pay.Between(o))
		}
		var notes []pay.Note
		rules := weeks
		for _, a := range past {
			if !d.From.Before(a.From) && d.From.Before(a.To) {
				rules = s.rules(a.Set)
			}
		}
		d.Parts, notes = rules.Count(in)
		if rules.WeekDay != weeks.WeekDay || rules.WeekStart != weeks.WeekStart {
			d.Parts = weeks.Cut(d.Parts)
		}
		d.Notes, d.Rest = []Issue{}, []Break{}
		for _, n := range notes {
			d.Notes = append(d.Notes, Issue{n.Code, false, d.StaffID, d.DutyID, d.ShiftID, n.Words})
		}
		for _, x := range d.Parts {
			switch {
			case x.Work:
				d.Work += x.Minutes()
				if c := cmp.Or(x.Kind, p.Kind, set.Kinds[0].Key); !noRate[d.StaffID+"|"+c] {
					if _, ok := p.rate(set)(x.Kind, x.From.In(s.Zone)); !ok && !p.Exempt {
						noRate[d.StaffID+"|"+c] = true
						w.issues = append(w.issues, Issue{"no_rate", true, d.StaffID, "", "", fmt.Sprintf("%s has no hourly rate on %s.", p.Name, x.From.In(s.Zone).Format("January 2"))})
					}
				}
			default:
				if x.Why == "sleep" {
					d.Sleep += x.Minutes()
				}
				if n := len(d.Rest); n > 0 && d.Rest[n-1].To.Equal(x.From) {
					d.Rest[n-1].To = x.To // cut by the start of a workweek
				} else {
					d.Rest = append(d.Rest, Break{x.From, x.To})
				}
			}
		}
		if b := last[d.StaffID]; b != nil {
			switch gap := d.From.Sub(ended(b, now)); {
			case gap < 0:
				w.issues = append(w.issues, Issue{"overlap", true, d.StaffID, d.DutyID, d.ShiftID, "This time is also in another entry, so it would be paid twice."})
			case gap < time.Duration(set.Rest)*time.Minute && gap > 0 && b.Work+d.Work > 12*60:
				d.Notes = append(d.Notes, Issue{"little_rest", false, d.StaffID, d.DutyID, d.ShiftID, fmt.Sprintf("Only %s of rest before this duty.", pay.Clock(int64(gap/time.Minute)))})
			}
		}
		if b := last[d.StaffID]; b == nil || ended(d, now).After(ended(b, now)) {
			last[d.StaffID] = d
		}
		if d.Work > set.LongDuty && set.LongDuty > 0 {
			d.Notes = append(d.Notes, Issue{"long_duty", false, d.StaffID, d.DutyID, d.ShiftID, fmt.Sprintf("%s of work in one duty.", pay.Clock(d.Work))})
		}
		if d.News {
			add("phone_news", true, "The phone sent another time after a person had fixed this one. Which is right?")
		}
		if d.End != nil && d.To != nil && !d.Fixed && set.LateOut > 0 {
			late := time.Duration(set.LateOut) * time.Minute
			busy := func(t time.Time) bool { // a call that went over the end explains it
				return slices.ContainsFunc(calls[d.ShiftID], func(c pay.Between) bool { return !c.From.After(t) && !c.To.Before(t.Add(-late)) })
			}
			if d.To.Sub(*d.End) > late && !busy(*d.To) {
				add("late_out", true, "Clocked out %s after the planned end, and no call explains it. Did they work until then?", pay.Clock(int64(d.To.Sub(*d.End)/time.Minute)))
			}
			if d.Start.Sub(d.From) > late {
				add("early_in", true, "Clocked in %s before the planned start. Did they work from then on?", pay.Clock(int64(d.Start.Sub(d.From)/time.Minute)))
			}
		}
	}
	// Planned, and nobody clocked in.
	rows, err = q.Query(ctx, `SELECT s.shift_id, s.staff_id, s.start_at, s.end_at, s.vehicle FROM hours.shifts s JOIN hours.people p USING (agency_id, staff_id) WHERE s.agency_id=$1 AND s.end_at>=$2 AND s.start_at<$3 AND s.end_at<$4 AND NOT s.not_worked
		AND NOT EXISTS (SELECT 1 FROM hours.duties d WHERE d.agency_id=s.agency_id AND d.staff_id=s.staff_id AND (d.shift_id=s.shift_id OR NOT d.removed AND d.from_at<s.end_at AND coalesce(d.to_at,s.end_at)>s.start_at)) ORDER BY s.start_at, s.staff_id`, agency, from, to, now.Add(-time.Hour))
	if err != nil {
		return nil, err
	}
	var staff, vehicle string
	var a, z time.Time
	_, err = pgx.ForEachRow(rows, []any{&shift, &staff, &a, &z, &vehicle}, func() error {
		w.missed = append(w.missed, missed{shift, staff, a})
		w.issues = append(w.issues, Issue{"missed", true, staff, "", shift, fmt.Sprintf("Planned for %s from %s to %s, and did not clock in. Did they work?", cmp.Or(vehicle, "a shift"), a.In(s.Zone).Format("Mon Jan 2 3:04 PM"), z.In(s.Zone).Format("Mon Jan 2 3:04 PM"))})
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Came to a class, and no time is on file for it.
	old := from
	if e := now.AddDate(0, 0, -75); e.Before(old) {
		old = e // also in periods that are approved: the pay comes with the next one
	}
	rows, err = q.Query(ctx, `SELECT c.class_id, c.staff_id, c.from_at, c.to_at, c.title FROM hours.classes c JOIN hours.people p USING (agency_id, staff_id) WHERE c.agency_id=$1 AND c.to_at>=$2 AND c.from_at<$3 AND c.not_work='' AND NOT p.exempt
		AND NOT EXISTS (SELECT 1 FROM hours.duties d WHERE d.agency_id=c.agency_id AND d.staff_id=c.staff_id AND NOT d.removed AND d.from_at<c.to_at AND coalesce(d.to_at,$4)>c.from_at) ORDER BY c.from_at, c.staff_id`, agency, old, to, now)
	if err != nil {
		return nil, err
	}
	_, err = pgx.ForEachRow(rows, []any{&shift, &staff, &a, &z, &vehicle}, func() error {
		w.missed = append(w.missed, missed{shift, staff, a})
		w.issues = append(w.issues, Issue{"class", true, staff, "", shift, fmt.Sprintf("Came to the class %q on %s, for %s, and has no time for it.", vehicle, a.In(s.Zone).Format("Mon Jan 2, 3:04 PM"), pay.Clock(int64(z.Sub(a)/time.Minute)))})
		return nil
	})
	return w, err
}

func ended(d *Duty, now time.Time) time.Time {
	switch {
	case d.To != nil:
		return *d.To
	case d.Forgot && d.End != nil:
		return *d.End
	case d.Forgot:
		return d.From
	}
	return now
}

// Change is what a person makes of a duty.
type Change struct {
	StaffID string     `json:"staff_id"` // for a new one
	ShiftID string     `json:"shift_id"` // for a new one: the planned shift it belongs to
	Kind    string     `json:"kind"`
	From    time.Time  `json:"from"`
	To      *time.Time `json:"to"`
	Long    bool       `json:"long"`
	Off     []Break    `json:"off"`
	Why     string     `json:"why"`
}

func (s *Server) checkChange(set Settings, c *Change) error {
	c.Why = clip(c.Why, 300)
	if c.Why == "" {
		return no(400, "no_why", "Say in a few words how you know. It is kept with the change.")
	}
	if c.Kind != "" && !slices.Contains(keys(set.Kinds), c.Kind) {
		return no(400, "bad_kind", "There is no such kind of work.")
	}
	if c.To != nil && (c.To.Before(c.From) || c.To.Sub(c.From) > 96*time.Hour) {
		return no(400, "bad_time", "The end has to come after the start, and within four days.")
	}
	if c.From.After(s.Now()) || c.To != nil && c.To.After(s.Now().Add(time.Minute)) {
		return no(400, "bad_time", "This time has not come yet.")
	}
	if c.Off == nil {
		c.Off = []Break{}
	}
	for _, o := range c.Off {
		if !o.To.After(o.From) || o.From.Before(c.From) || c.To != nil && o.To.After(*c.To) {
			return no(400, "bad_off", "Time off has to lie inside the duty.")
		}
	}
	return nil
}

// NewDuty adds time that no phone knows of.
func (s *Server) NewDuty(ctx context.Context, agency, who string, c Change) (string, error) {
	id := newID("DTY")
	return id, s.do(ctx, agency, who, "duty_added", c.StaffID, c.Why, func(tx pgx.Tx) error {
		set, _, err := s.settings(ctx, tx, agency)
		if err != nil {
			return err
		}
		if err := s.checkChange(set, &c); err != nil {
			return err
		}
		if c.To == nil {
			return no(400, "bad_time", "Give the time it ended.")
		}
		if c.ShiftID != "" {
			var there bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM hours.shifts WHERE agency_id=$1 AND shift_id=$2 AND staff_id=$3)`, agency, c.ShiftID, c.StaffID).Scan(&there); err != nil {
				return err
			}
			if !there {
				return no(404, "no_shift", "They are not planned on this shift.")
			}
		}
		got, err := tx.Exec(ctx, `INSERT INTO hours.duties (duty_id, agency_id, staff_id, shift_id, kind, from_at, to_at, fixed, long, off) SELECT $1,$2,staff_id,$4,$5,$6,$7,true,$8,$9 FROM hours.people WHERE agency_id=$2 AND staff_id=$3`, id, agency, c.StaffID, c.ShiftID, c.Kind, c.From, c.To, c.Long, c.Off)
		if err != nil {
			return err
		}
		if got.RowsAffected() == 0 {
			return no(404, "no_person", "There is no such person.")
		}
		return s.fix(ctx, tx, agency, who, id, nil, c, c.Why)
	})
}

func (s *Server) fix(ctx context.Context, tx pgx.Tx, agency, who, duty string, before, after any, why string) error {
	a, err := json.Marshal(after)
	if err != nil {
		return err
	}
	var b []byte
	if before != nil {
		if b, err = json.Marshal(before); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO hours.fixes (agency_id, duty_id, who, at, before, after, why) VALUES ($1,$2,$3,$4,$5,$6,$7)`, agency, duty, who, s.Now(), b, a, why)
	return err
}

func (s *Server) duty(ctx context.Context, tx pgx.Tx, agency, id string) (*Duty, error) {
	list, err := s.duties(ctx, tx, agency, time.Unix(0, 0), s.Now().AddDate(1, 0, 0), "AND d.duty_id=$5", id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, no(404, "no_duty", "There is no such entry.")
	}
	return list[0], nil
}

// OneDuty gives one entry.
func (s *Server) OneDuty(ctx context.Context, agency, id string) (d *Duty, err error) {
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { d, err = s.duty(ctx, tx, agency, id); return err })
	return d, err
}

// ChangeDuty sets a duty's times. What the phone sent stays beside them.
func (s *Server) ChangeDuty(ctx context.Context, agency, who, id string, c Change) error {
	return s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		set, _, err := s.settings(ctx, tx, agency)
		if err != nil {
			return err
		}
		d, err := s.duty(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if err := s.checkChange(set, &c); err != nil {
			return err
		}
		was := Change{Kind: d.Kind, From: d.From, To: d.To, Long: d.Long, Off: d.Off}
		// Only another kind of work, or a 24-hour duty: the times are still the phone's.
		same := was.From.Equal(c.From) && (was.To == nil) == (c.To == nil) && (c.To == nil || was.To.Equal(*c.To))
		if _, err := tx.Exec(ctx, `UPDATE hours.duties SET kind=$2, from_at=$3, to_at=$4, long=$5, off=$6, fixed=fixed OR $7, phone_news=false WHERE duty_id=$1`, id, c.Kind, c.From, c.To, c.Long, c.Off, !same); err != nil {
			return err
		}
		return s.fix(ctx, tx, agency, who, id, was, c, c.Why)
	})
}

// RemoveDuty takes a duty out of the count. It stays in the record.
func (s *Server) RemoveDuty(ctx context.Context, agency, who, id, why string) error {
	why = clip(why, 300)
	if why == "" {
		return no(400, "no_why", "Say in a few words how you know. It is kept with the change.")
	}
	return s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		d, err := s.duty(ctx, tx, agency, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE hours.duties SET removed=true, fixed=true WHERE duty_id=$1`, id); err != nil {
			return err
		}
		return s.fix(ctx, tx, agency, who, id, Change{Kind: d.Kind, From: d.From, To: d.To, Long: d.Long, Off: d.Off}, map[string]bool{"removed": true}, why)
	})
}

// Okay says that what an issue points out is right as it is.
func (s *Server) Okay(ctx context.Context, agency, who, id, code string) error {
	if !slices.Contains([]string{"late_out", "early_in", "phone_news"}, code) {
		return no(400, "bad_code", "This cannot be left as it is. It has to be put right.")
	}
	return s.do(ctx, agency, who, "", "", "", func(tx pgx.Tx) error {
		if _, err := s.duty(ctx, tx, agency, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE hours.duties SET okayed=array_append(array_remove(okayed,$2),$2), phone_news=phone_news AND $2<>'phone_news' WHERE duty_id=$1`, id, code); err != nil {
			return err
		}
		return s.fix(ctx, tx, agency, who, id, nil, map[string]string{"okay": code}, "right as it is")
	})
}

// NotWorked says that a person planned on a shift did not come.
func (s *Server) NotWorked(ctx context.Context, agency, who, shift, staff string) error {
	return s.do(ctx, agency, who, "not_worked", staff, shift, func(tx pgx.Tx) error {
		got, err := tx.Exec(ctx, `UPDATE hours.shifts SET not_worked=true WHERE agency_id=$1 AND shift_id=$2 AND staff_id=$3`, agency, shift, staff)
		if err == nil && got.RowsAffected() == 0 {
			return no(404, "no_shift", "They are not planned on this shift.")
		}
		return err
	})
}

// NotWork says why a class was not working time. That takes all four conditions of
// 29 CFR 785.27, so the reason is kept.
func (s *Server) NotWork(ctx context.Context, agency, who, class, staff, why string) error {
	why = clip(why, 300)
	if why == "" {
		return no(400, "no_why", "Say why it was not work. It is kept.")
	}
	return s.do(ctx, agency, who, "not_work", staff, why, func(tx pgx.Tx) error {
		got, err := tx.Exec(ctx, `UPDATE hours.classes SET not_work=$4 WHERE agency_id=$1 AND class_id=$2 AND staff_id=$3`, agency, class, staff, why)
		if err == nil && got.RowsAffected() == 0 {
			return no(404, "no_class", "They did not come to this class.")
		}
		return err
	})
}

// fixes lists the changes to one duty, newest first.
func (s *Server) fixes(ctx context.Context, agency, id string) (any, error) {
	rows, err := s.DB.Query(ctx, `SELECT who, at, before, after, why FROM hours.fixes WHERE agency_id=$1 AND duty_id=$2 ORDER BY seq DESC`, agency, id)
	if err != nil {
		return nil, err
	}
	type row struct {
		Who    string          `json:"who"`
		At     time.Time       `json:"at"`
		Before json.RawMessage `json:"before"`
		After  json.RawMessage `json:"after"`
		Why    string          `json:"why"`
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	return map[string]any{"changes": list}, err
}
