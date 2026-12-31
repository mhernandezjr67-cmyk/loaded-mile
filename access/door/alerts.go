package door

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Alert is something a person should look at.
type Alert struct {
	AlertID  int64      `json:"alert_id"`
	At       time.Time  `json:"at"`
	Kind     string     `json:"kind"`
	UserID   string     `json:"user_id"`
	AgencyID string     `json:"agency_id"`
	What     string     `json:"what"`
	ClosedAt *time.Time `json:"closed_at"`
	ClosedBy string     `json:"closed_by"`
	Note     string     `json:"note"`
}

// alert tells the owners once. once names the event, so running a rule again on the
// same lines changes nothing.
func (d *Door) alert(ctx context.Context, tx pgx.Tx, once string, a Alert) error {
	t, err := tx.Exec(ctx, "INSERT INTO alerts (once, at, kind, user_id, agency_id, what) VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING", once, d.Now(), a.Kind, a.UserID, a.AgencyID, a.What)
	if err != nil || t.RowsAffected() == 0 {
		return err
	}
	// No patient details in a letter: only who, how many and where.
	return d.tellOwners(ctx, tx, "Loaded Mile alert", a.What+"\n\nLook at it here: "+d.Hub+"/alerts")
}

// Watch looks for odd behavior in what was just written down.
func (d *Door) Watch(ctx context.Context) error {
	now, l := d.Now().UTC(), d.Limits
	hour, day := now.Format("2006-01-02T15"), now.Format("2006-01-02")
	rules := []struct {
		kind, once, sql string
		args            []any
		say             func(who string, n int64) string
	}{
		{"many_records", hour, `SELECT user_id, count(DISTINCT agency_id || '/' || trip_id), CASE WHEN count(DISTINCT agency_id) = 1 THEN min(agency_id) ELSE '' END
			FROM log WHERE at > $1 AND action = 'look' AND trip_id <> '' GROUP BY 1 HAVING count(DISTINCT agency_id || '/' || trip_id) >= $2`,
			[]any{now.Add(-10 * time.Minute), l.ManyLooks}, func(who string, n int64) string {
				return fmt.Sprintf("%s opened %d patient records in 10 minutes.", who, n)
			}},
		{"many_listed", hour, `SELECT user_id, count(DISTINCT t), CASE WHEN count(DISTINCT split_part(t, '/', 1)) = 1 THEN min(split_part(t, '/', 1)) ELSE '' END
			FROM log, unnest(trips) t WHERE at > $1 GROUP BY 1 HAVING count(DISTINCT t) >= $2`,
			[]any{now.Add(-10 * time.Minute), l.ManyListed}, func(who string, n int64) string {
				return fmt.Sprintf("%s paged through lists of %d different patients in 10 minutes.", who, n)
			}},
		{"at_night", day, `SELECT user_id, count(DISTINCT agency_id || '/' || trip_id), CASE WHEN count(DISTINCT agency_id) = 1 THEN min(agency_id) ELSE '' END
			FROM log JOIN agencies USING (agency_id) WHERE at > $1 AND action = 'look' AND trip_id <> ''
			AND CASE WHEN $3::int > $4::int THEN extract(hour FROM at AT TIME ZONE timezone) >= $3::int OR extract(hour FROM at AT TIME ZONE timezone) < $4::int
				ELSE extract(hour FROM at AT TIME ZONE timezone) >= $3::int AND extract(hour FROM at AT TIME ZONE timezone) < $4::int END
			AND part <> 'dispatch' GROUP BY 1 HAVING count(DISTINCT agency_id || '/' || trip_id) >= $2`,
			[]any{now.Add(-time.Hour), l.NightLooks, l.NightFrom, l.NightTo}, func(who string, n int64) string {
				return fmt.Sprintf("%s opened %d patient records at night, within an hour.", who, n)
			}},
		{"refused", hour, `SELECT user_id, count(*), '' FROM log WHERE at > $1 AND action = 'refused' AND user_id <> '' GROUP BY 1 HAVING count(*) >= $2`,
			[]any{now.Add(-10 * time.Minute), l.Refused}, func(who string, n int64) string {
				return fmt.Sprintf("%s was turned away %d times in 10 minutes from things their job does not include.", who, n)
			}},
		{"guessed", hour, `SELECT s.user_id, (SELECT count(*) FROM log f WHERE f.user_id = s.user_id AND f.action = 'sign_in_failed' AND f.at > s.at - interval '1 hour' AND f.seq < s.seq), ''
			FROM log s WHERE s.at > $1 AND s.action = 'sign_in' AND (SELECT count(*) FROM log f WHERE f.user_id = s.user_id AND f.action = 'sign_in_failed' AND f.at > s.at - interval '1 hour' AND f.seq < s.seq) >= $2`,
			[]any{now.Add(-10 * time.Minute), l.Tries - 1}, func(who string, n int64) string {
				return fmt.Sprintf("Someone signed in as %s after %d wrong tries within an hour.", who, n)
			}},
		{"trying_everyone", hour, `SELECT '', count(*), '' FROM log WHERE at > $1 AND action = 'sign_in_failed' HAVING count(*) >= $2`,
			[]any{now.Add(-10 * time.Minute), l.AddressTries}, func(_ string, n int64) string {
				return fmt.Sprintf("There were %d wrong sign-ins in 10 minutes. Someone may be guessing passwords.", n)
			}},
	}
	var all error
	for _, r := range rules { // each by itself, so one that fails does not silence the others
		all = errors.Join(all, pgx.BeginFunc(ctx, d.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('access.see', '*', true)"); err != nil {
				return err
			}
			rows, _ := tx.Query(ctx, r.sql, r.args...)
			type found struct {
				User   string
				N      int64
				Agency string
			}
			list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[found])
			if err != nil {
				return fmt.Errorf("%s: %w", r.kind, err)
			}
			for _, f := range list {
				name := f.User
				if err := tx.QueryRow(ctx, "SELECT name FROM people WHERE user_id = $1", f.User).Scan(&name); err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				if err := d.alert(ctx, tx, r.kind+" "+f.User+" "+r.once, Alert{Kind: r.kind, UserID: f.User, AgencyID: f.Agency, What: r.say(name, f.N)}); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	return all
}

// Mind does what has to happen by itself: rules, seals and sweeping up.
func (d *Door) Mind(ctx context.Context, every time.Duration, warn func(string, error)) {
	last := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
		if err := d.Watch(ctx); err != nil && ctx.Err() == nil {
			warn("looking for odd behavior", err)
		}
		if time.Since(last) < time.Minute {
			continue
		}
		last = time.Now()
		_, err := d.Seal(ctx)
		var t *ErrTampered
		if errors.As(err, &t) {
			err = errors.Join(err, d.in(ctx, func(tx pgx.Tx) error {
				return d.alert(ctx, tx, "log "+t.What, Alert{Kind: "log_changed", What: "Someone changed the log. " + strings.ToUpper(t.What[:1]) + t.What[1:] + "."})
			}))
		}
		if err != nil && ctx.Err() == nil {
			warn("sealing the log", err)
		}
		if err := d.sweep(ctx); err != nil && ctx.Err() == nil {
			warn("sweeping up", err)
		}
	}
}

// sweep takes out what has run out, and signs out browsers that were just closed.
func (d *Door) sweep(ctx context.Context) error {
	now := d.Now()
	return d.in(ctx, func(tx pgx.Tx) error {
		rows, _ := tx.Query(ctx, "DELETE FROM sessions WHERE ends_at <= $1 OR used_at <= $2 RETURNING user_id, session_id, address", now, now.Add(-d.Limits.Idle))
		type gone struct{ User, Session, Address string }
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[gone])
		if err != nil {
			return err
		}
		for _, g := range list {
			if err := logIn(ctx, tx, now, Line{UserID: g.User, SessionID: g.Session, Part: "access", Action: "sign_out", What: "Signed out after 15 minutes without use", Address: g.Address}); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, "DELETE FROM passes_in WHERE expires_at < $1", now)
		if err == nil {
			_, err = tx.Exec(ctx, "DELETE FROM links WHERE expires_at < $1", now)
		}
		if err == nil {
			_, err = tx.Exec(ctx, "DELETE FROM tries WHERE coalesce(locked_until, since) < $1", now.Add(-24*time.Hour))
		}
		return err
	})
}

// Alerts lists what is open, or everything.
func (d *Door) Alerts(ctx context.Context, who *Who, closed bool) (out []Alert, err error) {
	err = d.see(ctx, who, func(tx pgx.Tx) error {
		rows, _ := tx.Query(ctx, "SELECT alert_id, at, kind, user_id, agency_id, what, closed_at, closed_by, note FROM alerts WHERE (closed_at IS NOT NULL) = $1 ORDER BY alert_id DESC LIMIT 500", closed)
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Alert])
		return err
	})
	return
}

// CloseAlert needs a few words, and somebody other than the person it is about. An
// auditor reads and never closes.
func (d *Door) CloseAlert(ctx context.Context, who *Who, id int64, note string) error {
	note = strings.TrimSpace(note)
	if len([]rune(note)) < 5 {
		return bad("note", "Say what you found, in a few words.")
	}
	return d.see(ctx, who, func(tx pgx.Tx) error {
		var user, agency, what string
		err := tx.QueryRow(ctx, "SELECT user_id, agency_id, what FROM alerts WHERE alert_id = $1 AND closed_at IS NULL FOR UPDATE", id).Scan(&user, &agency, &what)
		if errors.Is(err, pgx.ErrNoRows) {
			return &Problem{409, "closed", "Someone already closed that one."}
		}
		if err != nil {
			return err
		}
		if user == who.UserID {
			return no("This one is about you, so someone else has to close it.")
		}
		if !who.Can(PeopleManage, Everywhere) && (agency == "" || !who.Can(PeopleManage, agency)) {
			return no("Your job lets you read alerts, not close them.")
		}
		if _, err := tx.Exec(ctx, "UPDATE alerts SET closed_at = $2, closed_by = $3, note = $4 WHERE alert_id = $1", id, d.Now(), who.UserID, short(note, 500)); err != nil {
			return err
		}
		return logIn(ctx, tx, d.Now(), Line{UserID: who.UserID, SessionID: who.SessionID, AgencyID: agency, Part: "access", Action: "alert_closed", What: fmt.Sprintf("Alert %d: %s", id, note), Address: who.Address})
	})
}

// OpenEmergency lets someone read an agency that is not theirs for an hour. The
// owners hear about it at once, and a person has to look at it afterwards.
func (d *Door) OpenEmergency(ctx context.Context, who *Who, agencyID, reason string) (*Emergency, error) {
	reason = strings.TrimSpace(reason)
	switch {
	case !who.Anywhere(EmergencyOpen):
		return nil, no("Your job does not include emergency access.")
	case !who.Fresh:
		return nil, ErrFresh
	case len([]rune(reason)) < 15 || len(strings.Fields(reason)) < 3:
		return nil, bad("reason", "Say why you need it, in a full sentence. The owners will read it.")
	}
	e := &Emergency{EmergencyID: newID("E"), AgencyID: agencyID}
	now := d.Now()
	ends := now.Add(d.Limits.Emergency)
	e.EndsAt = ends.UTC().Format(time.RFC3339)
	return e, d.in(ctx, func(tx pgx.Tx) error {
		var name string
		var until string // in that agency's own time
		err := tx.QueryRow(ctx, "SELECT name, to_char($2::timestamptz AT TIME ZONE timezone, 'FMHH12:MI AM') FROM agencies WHERE agency_id = $1", agencyID, ends).Scan(&name, &until)
		if errors.Is(err, pgx.ErrNoRows) {
			return bad("agency", "There is no such agency.")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO emergencies VALUES ($1,$2,$3,$4,$5,$6)", e.EmergencyID, who.UserID, agencyID, short(reason, 1000), now, ends); err != nil {
			return err
		}
		if err := logIn(ctx, tx, now, Line{UserID: who.UserID, SessionID: who.SessionID, AgencyID: agencyID, Part: "access", Action: "emergency", What: reason, Emergency: e.EmergencyID, Address: who.Address}); err != nil {
			return err
		}
		return d.alert(ctx, tx, "emergency "+e.EmergencyID, Alert{Kind: "emergency", UserID: who.UserID, AgencyID: agencyID, What: fmt.Sprintf("%s opened %s with emergency access until %s, their time. Reason given: %s", who.Name, name, until, short(reason, 1000))})
	})
}
