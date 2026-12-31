package server

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/hours/pay"
)

// Row is one person's workweek: what is done, and what the plan still holds.
type Row struct {
	StaffID string  `json:"staff_id"`
	Name    string  `json:"name"`
	Exempt  bool    `json:"exempt"`
	Done    int64   `json:"done_minutes"`
	Planned int64   `json:"planned_minutes"` // still to come
	Over    int64   `json:"over_minutes"`    // over 40 hours when the plan stays as it is
	Next    string  `json:"next"`            // the next planned shift
	Now     bool    `json:"on_duty"`
	Cents   *int64  `json:"overtime_cents,omitempty"` // what the half on top comes to
	Notes   []Issue `json:"notes"`
}

// Week gives everyone's workweek. money adds what the overtime costs.
func (s *Server) Week(ctx context.Context, agency, day string, money bool) (map[string]any, error) {
	set, _, err := s.settings(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	rules := s.rules(set)
	now := s.Now()
	at := now
	if day != "" {
		d, err := s.day(day)
		if err != nil {
			return nil, err
		}
		at = time.Date(d.Year(), d.Month(), d.Day(), 0, set.WeekStart, 0, 0, s.Zone)
	}
	from := rules.Week(at)
	to := rules.WeekEnd(from)
	w, err := s.look(ctx, s.DB, agency, from, to)
	if err != nil {
		return nil, err
	}
	type sums struct {
		row   *Row
		parts []pay.Part
	}
	by := map[string]*sums{}
	for i := range w.people {
		p := &w.people[i]
		by[p.StaffID] = &sums{row: &Row{StaffID: p.StaffID, Name: p.Name, Exempt: p.Exempt, Notes: []Issue{}}}
	}
	inside := func(list []pay.Part, a, z time.Time) (out []pay.Part) {
		for _, x := range list {
			if x.From.Before(a) {
				x.From = a
			}
			if x.To.After(z) {
				x.To = z
			}
			if x.Work && x.To.After(x.From) {
				out = append(out, x)
			}
		}
		return out
	}
	minutes := func(list []pay.Part) (n int64) {
		for _, x := range list {
			n += x.Minutes()
		}
		return n
	}
	for _, d := range w.duties {
		x := by[d.StaffID]
		x.row.Notes = append(x.row.Notes, d.Notes...)
		if d.Forgot {
			continue
		}
		done := inside(d.Parts, from, to)
		if d.To == nil && d.End != nil && d.End.After(now) { // at work: count to the planned end
			whole, _ := rules.Count(pay.Duty{Kind: d.Kind, From: d.From, To: *d.End, Long: d.Long, Agreed: w.who[d.StaffID].agreed(d.From.In(s.Zone)), Planned: &pay.Between{From: *d.Start, To: *d.End}})
			all := inside(whole, from, to)
			x.row.Planned += max(0, minutes(all)-minutes(done))
			x.parts = append(x.parts, all...)
			x.row.Now = true
		} else {
			x.parts = append(x.parts, done...)
			x.row.Now = x.row.Now || d.To == nil
		}
		x.row.Done += minutes(done)
	}
	rows, err := s.DB.Query(ctx, `SELECT s.staff_id, s.start_at, s.end_at, s.vehicle FROM hours.shifts s WHERE s.agency_id=$1 AND s.start_at<$3 AND s.end_at>$2 AND s.end_at>$4 AND NOT s.not_worked AND NOT EXISTS (SELECT 1 FROM hours.duties d WHERE d.agency_id=s.agency_id AND d.shift_id=s.shift_id AND d.staff_id=s.staff_id) ORDER BY s.start_at`, agency, from, to, now)
	if err != nil {
		return nil, err
	}
	var staff, vehicle string
	var b pay.Between
	if _, err := pgx.ForEachRow(rows, []any{&staff, &b.From, &b.To, &vehicle}, func() error {
		x, p := by[staff], w.who[staff]
		if x == nil {
			return nil
		}
		plan := b
		parts, _ := rules.Count(pay.Duty{From: b.From, To: b.To, Agreed: p.agreed(b.From.In(s.Zone)), Planned: &plan})
		all := inside(parts, from, to)
		x.row.Planned += minutes(all)
		x.parts = append(x.parts, all...)
		if x.row.Next == "" {
			x.row.Next = b.From.In(s.Zone).Format("Mon 3:04 PM")
		}
		return nil
	}); err != nil {
		return nil, err
	}
	out := []*Row{}
	var over int64
	var cost int64
	for _, x := range by {
		if len(x.parts) == 0 && len(x.row.Notes) == 0 && !w.who[x.row.StaffID].Active {
			continue
		}
		if x.row.Exempt {
			out = append(out, x.row)
			continue
		}
		find := w.who[x.row.StaffID].rate(set)
		pays, _ := rules.WeekPay(from, x.parts, func(k string, on time.Time) (int64, bool) { c, _ := find(k, on.In(s.Zone)); return c, true }, nil, false)
		x.row.Over = pays.Over
		over += pays.Over
		if money {
			x.row.Cents = &pays.Premium
			cost += pays.Premium
		}
		out = append(out, x.row)
	}
	slices.SortFunc(out, func(a, b *Row) int {
		return cmp.Or(-cmp.Compare(a.Done+a.Planned, b.Done+b.Planned), cmp.Compare(a.Name, b.Name))
	})
	m := map[string]any{"start_date": from.In(s.Zone).Format(isoDay), "end_date": to.In(s.Zone).AddDate(0, 0, -1).Format(isoDay), "people": out, "over_minutes": over, "past": !now.Before(to)}
	if money {
		m["overtime_cents"] = cost
	}
	return m, nil
}

// Fix lists what has to be put right in the current and the last pay period, and further
// back when that is not approved yet.
func (s *Server) Fix(ctx context.Context, agency string) (map[string]any, error) {
	set, _, err := s.settings(ctx, s.DB, agency)
	if err != nil {
		return nil, err
	}
	p := s.period(set, s.Now())
	from := s.periodOn(set, p.From.In(s.Zone).AddDate(0, 0, -1)).From
	past, err := s.approved(ctx, s.DB, agency, 1)
	if err != nil {
		return nil, err
	}
	if len(past) > 0 {
		last, _ := s.day(past[0].Last)
		from = last.AddDate(0, 0, 1)
	} else {
		var first *time.Time
		if err := s.DB.QueryRow(ctx, `SELECT min(from_at) FROM hours.duties WHERE agency_id=$1`, agency).Scan(&first); err != nil {
			return nil, err
		}
		if first != nil && first.Before(from) {
			from = *first
		}
	}
	if old := s.Now().AddDate(0, 0, -75); from.Before(old) {
		from = old
	}
	w, err := s.look(ctx, s.DB, agency, from, s.Now().Add(time.Minute))
	if err != nil {
		return nil, err
	}
	need := map[string]*Duty{}
	for _, i := range w.issues {
		for _, d := range w.duties {
			if d.DutyID == i.DutyID && i.DutyID != "" {
				need[i.DutyID] = d
			}
		}
	}
	names := map[string]string{}
	for _, p := range w.people {
		names[p.StaffID] = p.Name
	}
	rows, err := s.DB.Query(ctx, `SELECT shift_id, staff_id, start_at, end_at, vehicle, '' FROM hours.shifts WHERE agency_id=$1 AND end_at>=$2 AND start_at<$3
		UNION ALL SELECT class_id, staff_id, from_at, to_at, title, 'training' FROM hours.classes WHERE agency_id=$1 AND not_work='' AND to_at>=$4`, agency, from, s.Now(), s.Now().AddDate(0, 0, -80))
	if err != nil {
		return nil, err
	}
	type plan struct {
		ShiftID string    `json:"shift_id"`
		StaffID string    `json:"staff_id"`
		Start   time.Time `json:"planned_from"`
		End     time.Time `json:"planned_to"`
		Vehicle string    `json:"vehicle"`
		Kind    string    `json:"kind"`
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[plan])
	if err != nil {
		return nil, err
	}
	plans := []plan{}
	for _, x := range all {
		if slices.ContainsFunc(w.missed, func(m missed) bool { return m.shift == x.ShiftID && m.staff == x.StaffID }) {
			plans = append(plans, x)
		}
	}
	return map[string]any{"issues": w.issues, "duties": need, "shifts": plans, "names": names, "kinds": set.Kinds, "from": from.In(s.Zone).Format(isoDay)}, nil
}

// Time lists the duties of one person, or of everyone, between two dates.
func (s *Server) Time(ctx context.Context, agency, from, to, staff string) (map[string]any, error) {
	a, err := s.day(from)
	if err != nil {
		return nil, err
	}
	z, err := s.day(to)
	if err != nil {
		return nil, err
	}
	if z.Before(a) || z.Sub(a) > 100*24*time.Hour {
		return nil, no(400, "bad_date", "Choose no more than 100 days.")
	}
	w, err := s.look(ctx, s.DB, agency, a, z.AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	list := []*Duty{}
	for _, d := range w.duties {
		if (staff == "" || d.StaffID == staff) && !d.From.Before(a) {
			list = append(list, d)
		}
	}
	issues := []Issue{}
	for _, i := range w.issues {
		if staff == "" || i.StaffID == staff {
			issues = append(issues, i)
		}
	}
	names := map[string]string{}
	for _, p := range w.people {
		names[p.StaffID] = p.Name
	}
	return map[string]any{"from": from, "to": to, "duties": list, "issues": issues, "names": names, "kinds": w.set.Kinds}, nil
}

// StaffHours gives each person's hours and wages over a time, for a cost report. It has
// no names.
func (s *Server) StaffHours(ctx context.Context, agency, from, to string) (map[string]any, error) {
	past, err := s.approved(ctx, s.DB, agency, 1000)
	if err != nil {
		return nil, err
	}
	if _, err := s.day(from); err != nil {
		return nil, err
	}
	if _, err := s.day(to); err != nil {
		return nil, err
	}
	type row struct {
		StaffID string `json:"staff_id"`
		Minutes int64  `json:"minutes"`
		Cents   int64  `json:"wages_cents"`
	}
	by := map[string]*row{}
	n := 0
	for _, a := range past {
		if a.First < from || a.Last > to {
			continue
		}
		n++
		for _, x := range a.Slips {
			if by[x.StaffID] == nil {
				by[x.StaffID] = &row{StaffID: x.StaffID}
			}
			by[x.StaffID].Minutes += x.Minutes
			for _, l := range x.Lines {
				if l.Code != "expense" {
					by[x.StaffID].Cents += l.Cents
				}
			}
		}
	}
	list := []*row{}
	for _, x := range by {
		list = append(list, x)
	}
	slices.SortFunc(list, func(a, b *row) int { return cmp.Compare(a.StaffID, b.StaffID) })
	return map[string]any{"agency_id": agency, "from": from, "to": to, "periods": n, "staff": list}, nil
}
