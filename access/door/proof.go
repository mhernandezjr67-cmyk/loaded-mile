package door

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/access/pass"
)

// Proof is what this part can show about the sign-in and the log, for the part safeguards. It names the people who
// work here and no patient.
type Proof struct {
	At          time.Time     `json:"at"`
	People      []ProofPerson `json:"people"`
	Agencies    []ProofAgency `json:"agencies"`
	IdleMinutes int           `json:"idle_minutes"`   // a screen nobody uses is signed out after this long
	LongestHour int           `json:"longest_hours"`  // and any session after this long
	LeftOpen    int           `json:"left_open"`      // sessions of people who were removed. It has to be 0
	Failed30    int           `json:"failed_30_days"` // sign-ins that failed
	Refused30   int           `json:"refused_30_days"`
	Alerts      ProofAlerts   `json:"alerts"`
	Emergencies []ProofEmerg  `json:"emergencies_90_days"`
	Log         ProofLog      `json:"log"`
}

// ProofPerson is one person who may sign in, or who could until lately.
type ProofPerson struct {
	UserID    string     `json:"user_id"`
	Name      string     `json:"name"`
	State     string     `json:"state"` // invited, active or removed
	Grants    []Grant    `json:"grants"`
	AddedAt   time.Time  `json:"added_at"`
	SeenAt    *time.Time `json:"seen_at"`
	RemovedAt *time.Time `json:"removed_at"`
	Passkeys  int        `json:"passkeys"`
}

// ProofAgency is one agency whose records are here.
type ProofAgency struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
}

// ProofAlerts counts the alerts about odd behavior.
type ProofAlerts struct {
	Open     int        `json:"open"`
	Oldest   *time.Time `json:"oldest_open_at"`
	Closed30 int        `json:"closed_30_days"`
}

// ProofEmerg is one use of emergency access.
type ProofEmerg struct {
	UserID   string    `json:"user_id"`
	AgencyID string    `json:"agency_id"`
	At       time.Time `json:"at"`
	Reason   string    `json:"reason"`
}

// ProofLog says whether the log still says what it said when it was written.
type ProofLog struct {
	Lines    int64      `json:"lines"`
	Since    *time.Time `json:"since"`
	SealedAt *time.Time `json:"sealed_at"`
	Checked  bool       `json:"checked"` // every line was read again just now
	Trouble  string     `json:"trouble"`
}

// Prove collects it. With keys the whole log is read again, which takes a while when it is long.
func (d *Door) Prove(ctx context.Context, keys pass.Keys) (*Proof, error) {
	now := d.Now()
	p := &Proof{At: now, IdleMinutes: int(d.Limits.Idle.Minutes()), LongestHour: int(d.Limits.Longest.Hours()), Emergencies: []ProofEmerg{}}
	err := pgx.BeginTxFunc(ctx, d.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('access.see', '*', true)"); err != nil {
			return err
		}
		rows, _ := tx.Query(ctx, `SELECT user_id, name, state, coalesce((SELECT jsonb_agg(jsonb_build_object('role', role, 'agency_id', agency_id) ORDER BY role, agency_id) FROM grants g WHERE g.user_id = p.user_id), '[]'), added_at, seen_at, removed_at,
			(SELECT count(*) FROM passkeys k WHERE k.user_id = p.user_id) FROM people p WHERE state <> 'removed' OR removed_at > $1 ORDER BY name, user_id`, now.AddDate(-1, 0, 0))
		var err error
		if p.People, err = pgx.CollectRows(rows, pgx.RowToStructByPos[ProofPerson]); err != nil {
			return err
		}
		rows, _ = tx.Query(ctx, "SELECT agency_id, name FROM agencies ORDER BY name, agency_id")
		if p.Agencies, err = pgx.CollectRows(rows, pgx.RowToStructByPos[ProofAgency]); err != nil {
			return err
		}
		rows, _ = tx.Query(ctx, "SELECT user_id, agency_id, starts_at, reason FROM emergencies WHERE starts_at > $1 ORDER BY starts_at", now.AddDate(0, 0, -90))
		if p.Emergencies, err = pgx.CollectRows(rows, pgx.RowToStructByPos[ProofEmerg]); err != nil {
			return err
		}
		month := now.AddDate(0, 0, -30)
		return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM sessions s JOIN people USING (user_id) WHERE state = 'removed' AND s.ends_at > $1),
			(SELECT count(*) FROM log WHERE at > $2 AND action = 'sign_in_failed'), (SELECT count(*) FROM log WHERE at > $2 AND action = 'refused'),
			(SELECT count(*) FROM alerts WHERE closed_at IS NULL), (SELECT min(at) FROM alerts WHERE closed_at IS NULL), (SELECT count(*) FROM alerts WHERE closed_at > $2),
			(SELECT seq FROM log_end), (SELECT min(at) FROM log), (SELECT max(at) FROM seals)`, now, month).Scan(&p.LeftOpen, &p.Failed30, &p.Refused30, &p.Alerts.Open, &p.Alerts.Oldest, &p.Alerts.Closed30, &p.Log.Lines, &p.Log.Since, &p.Log.SealedAt)
	})
	if err != nil || keys == nil {
		return p, err
	}
	_, err = d.Verify(ctx, keys, d.SealFile())
	var t *ErrTampered
	if errors.As(err, &t) {
		p.Log.Trouble, err = t.What, nil
	}
	p.Log.Checked = err == nil
	return p, err
}
