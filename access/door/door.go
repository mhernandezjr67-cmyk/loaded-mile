// Package door knows who may come in: people, their jobs, passwords, two-step
// codes and sessions, and the log of everything they looked at.
package door

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

// Limits are the times and counts everything goes by.
type Limits struct {
	Idle, Longest, Fresh           time.Duration // signed out after no use; after this long anyway; a typed code counts this long
	Tries, AddressTries            int
	Lock                           time.Duration
	Invite, Reset, Phone           time.Duration
	Emergency                      time.Duration
	ManyLooks, NightLooks, Refused int // when a count of records or refusals is odd
	ManyListed                     int
	NightFrom, NightTo             int // hours, in the agency's own time
}

// Usual suits normal running.
var Usual = Limits{Idle: 15 * time.Minute, Longest: 12 * time.Hour, Fresh: 10 * time.Minute, Tries: 5, AddressTries: 30, Lock: 15 * time.Minute,
	Invite: 72 * time.Hour, Reset: 30 * time.Minute, Phone: 24 * time.Hour, Emergency: time.Hour,
	ManyLooks: 60, NightLooks: 10, Refused: 5, ManyListed: 2000, NightFrom: 22, NightTo: 5}

// Door is the whole thing. Its methods are safe to call from many goroutines.
type Door struct {
	DB     *pgxpool.Pool
	Keys   *Keys
	Now    func() time.Time
	Limits Limits
	Hub    string // the address in letters, such as https://signin.example.com
	seals  string // the file that holds a copy of every seal
	lines  chan *waiting
	stop   chan struct{}
	done   chan struct{}
}

// Problem is a refusal in words for the person.
type Problem struct {
	Status int
	Code   string
	Text   string
}

func (p *Problem) Error() string { return p.Text }

func bad(code, f string, a ...any) error { return &Problem{400, code, fmt.Sprintf(f, a...)} }
func no(f string, a ...any) error        { return &Problem{403, "not_allowed", fmt.Sprintf(f, a...)} }

// ErrSignIn is the one answer for every failed sign-in, so nobody can learn which
// part was wrong, or whether the person exists.
var ErrSignIn = &Problem{401, "sign_in", "That did not match. Check all three and try again."}

// ErrLocked means too many wrong tries.
var ErrLocked = &Problem{429, "locked", "Too many tries. Wait 15 minutes and try again."}

// ErrOut means there is no session, or it has ended.
var ErrOut = &Problem{401, "signed_out", "You are signed out."}

// ErrFresh means this needs a code typed just now.
var ErrFresh = &Problem{403, "code", "Type a code from your authenticator app first."}

// Migrate builds or updates the tables. It needs an owner login.
func Migrate(ctx context.Context, dsn string) error {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer c.Close(context.WithoutCancel(ctx))
	_, err = c.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203140);\n"+schema+"\nCOMMIT;")
	return err
}

// Open connects with the narrow role the program works under.
func Open(ctx context.Context, dsn, dir string) (*Door, error) {
	c, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	c.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, "SET ROLE access_app; SET search_path = access; SET timezone = 'UTC'")
		return err
	}
	c.MaxConns = max(c.MaxConns, 10)
	db, err := pgxpool.NewWithConfig(ctx, c)
	if err != nil {
		return nil, err
	}
	k, err := OpenKeys(filepath.Join(dir, "keys"))
	if err == nil {
		err = db.Ping(ctx)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	d := &Door{DB: db, Keys: k, Now: time.Now, Limits: Usual, seals: filepath.Join(dir, "seals.jsonl"), lines: make(chan *waiting, 1024), stop: make(chan struct{}), done: make(chan struct{})}
	go d.write()
	return d, nil
}

// Close finishes the log and lets go of the database.
func (d *Door) Close() {
	close(d.stop)
	<-d.done
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := d.Seal(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "access: the last seal was not made:", err)
	}
	d.DB.Close()
}

func (d *Door) in(ctx context.Context, f func(tx pgx.Tx) error) error {
	err := pgx.BeginFunc(ctx, d.DB, f)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "LM001" {
		return bad("last_owner", "There has to be an owner. Make someone else an owner first.")
	}
	return err
}

// see runs f with only the named agencies in view.
func (d *Door) see(ctx context.Context, who *Who, f func(tx pgx.Tx) error) error {
	ids, all := who.Agencies(LogLook)
	if all {
		ids = []string{Everywhere}
	} else if len(ids) == 0 {
		return no("Your job does not include the log.")
	}
	return d.in(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('access.see', $1, true)", strings.Join(ids, ",")); err != nil {
			return err
		}
		return f(tx)
	})
}

// try counts a guess before it is checked, so guesses made at the same moment all
// count. It says whether this one may go on.
func (d *Door) try(ctx context.Context, what string, limit int) (bool, error) {
	now, failed := d.Now(), 0
	err := d.DB.QueryRow(ctx, `INSERT INTO tries AS t (what, failed, since) VALUES ($1, 1, $2)
		ON CONFLICT (what) DO UPDATE SET
			failed = CASE WHEN t.locked_until <= $2 OR t.locked_until IS NULL AND t.since < $4 THEN 1 ELSE t.failed + 1 END,
			since  = CASE WHEN t.locked_until <= $2 OR t.locked_until IS NULL AND t.since < $4 THEN $2 ELSE t.since END,
			locked_until = CASE WHEN t.locked_until > $2 THEN t.locked_until
				WHEN t.locked_until IS NULL AND t.since >= $4 AND t.failed + 1 >= $3 THEN $5 ELSE NULL END
		RETURNING failed`, what, now, limit, now.Add(-d.Limits.Lock), now.Add(d.Limits.Lock)).Scan(&failed)
	return failed <= limit, err
}

func (d *Door) forgive(ctx context.Context, tx pgx.Tx, what ...string) error {
	_, err := tx.Exec(ctx, "DELETE FROM tries WHERE what = ANY($1)", what)
	return err
}

// Try is what a person typed to sign in, and where they typed it.
type Try struct {
	Email, Password, Code string
	Device                string // the browser's own cookie, from an earlier sign-in
	Address, Browser      string
}

type account struct {
	id, email, name, state, password string
	secret                           []byte
	last                             int64
}

func (d *Door) account(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, by, v string) (*account, error) {
	a := &account{}
	err := q.QueryRow(ctx, "SELECT user_id, email, name, state, password_hash, secret, last_step FROM people WHERE "+by+" = $1", v).Scan(&a.id, &a.email, &a.name, &a.state, &a.password, &a.secret, &a.last)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

func clean(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// useCode takes a code from the app, or a spare one. Either works once.
func (d *Door) useCode(ctx context.Context, tx pgx.Tx, a *account, code string) (ok, spare bool, err error) {
	secret, err := d.Keys.show(a.secret, a.id)
	if err != nil {
		return false, false, nil // no phone yet
	}
	if n := stepOf(secret, code, d.Now().Unix()); n > 0 {
		t, err := tx.Exec(ctx, "UPDATE people SET last_step = $2 WHERE user_id = $1 AND last_step < $2", a.id, n)
		return err == nil && t.RowsAffected() == 1, false, err
	}
	t, err := tx.Exec(ctx, "DELETE FROM spare_codes WHERE user_id = $1 AND code_hash = $2", a.id, hash(plainCode(code)))
	ok = err == nil && t.RowsAffected() == 1
	return ok, ok, err
}

func plainCode(s string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(s))
}

// SignIn needs the email, the password and a code. device is the browser's cookie
// for next time: a browser that signed in before has its own count of tries, so a
// stranger's guesses cannot lock the real person out.
func (d *Door) SignIn(ctx context.Context, t Try) (token, device string, err error) {
	email := clean(t.Email)
	key := "email " + email
	var known bool
	if t.Device != "" {
		if err := d.DB.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM devices JOIN people USING (user_id) WHERE device_hash = $1 AND email = $2)", hash(t.Device), email).Scan(&known); err != nil {
			return "", "", err
		}
	}
	if known {
		key += " " + plain32.EncodeToString(hash(t.Device)[:10])
	}
	okAddress, err := d.try(ctx, "address "+t.Address, d.Limits.AddressTries)
	if err != nil {
		return "", "", err
	}
	okPerson, err := d.try(ctx, key, d.Limits.Tries)
	if err != nil {
		return "", "", err
	}
	if !okAddress || !okPerson {
		return "", "", ErrLocked
	}
	a, err := d.account(ctx, d.DB, "email", email)
	if err != nil {
		return "", "", err
	}
	stored := ""
	if a != nil && a.state == "active" {
		stored = a.password
	}
	good := checkPassword(stored, t.Password)
	line := Line{Part: "access", Action: "sign_in_failed", What: "Wrong password or code", Address: t.Address}
	if a != nil {
		line.UserID = a.id
	}
	err = d.in(ctx, func(tx pgx.Tx) error {
		spare := false
		if good {
			if good, spare, err = d.useCode(ctx, tx, a, t.Code); err != nil {
				return err
			}
		}
		if !good {
			return logIn(ctx, tx, d.Now(), line)
		}
		what := "Signed in"
		if spare {
			var left int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM spare_codes WHERE user_id = $1", a.id).Scan(&left); err != nil {
				return err
			}
			what = fmt.Sprintf("Signed in with a spare code, %d left", left)
		}
		if err := d.forgive(ctx, tx, key); err != nil {
			return err
		}
		token, device, err = d.begin(ctx, tx, a, t, known, what)
		return err
	})
	if err != nil {
		return "", "", err
	}
	if !good {
		return "", "", ErrSignIn
	}
	return token, device, nil
}

// begin starts a session for someone who has shown who they are.
func (d *Door) begin(ctx context.Context, tx pgx.Tx, a *account, t Try, known bool, what string) (token, device string, err error) {
	now, sid := d.Now(), newID("S")
	token, device = newToken(), t.Device
	if _, err := tx.Exec(ctx, "INSERT INTO sessions VALUES ($1,$2,$3,$4,$4,$5,$4,$6,$7)", sid, hash(token), a.id, now, now.Add(d.Limits.Longest), t.Address, short(t.Browser, 200)); err != nil {
		return "", "", err
	}
	if !known {
		device = newToken()
		if _, err := tx.Exec(ctx, "INSERT INTO devices VALUES ($1,$2,$3)", hash(device), a.id, now); err != nil {
			return "", "", err
		}
		if err := d.mail(ctx, tx, a.email, "New sign-in to Loaded Mile", fmt.Sprintf("Someone signed in as you from a browser we have not seen before, on %s, from address %s.\n\nIf that was not you, tell an owner now and set a new password: %s/forgot", now.Format("January 2, 15:04 MST"), t.Address, d.Hub)); err != nil {
			return "", "", err
		}
	}
	// A good sign-in takes back its own try only. Otherwise one real account could
	// be used to wipe the count while guessing at others.
	if _, err := tx.Exec(ctx, "UPDATE tries SET failed = failed - 1 WHERE what = $1 AND locked_until IS NULL", "address "+t.Address); err != nil {
		return "", "", err
	}
	if _, err := tx.Exec(ctx, "UPDATE people SET seen_at = $2 WHERE user_id = $1", a.id, now); err != nil {
		return "", "", err
	}
	return token, device, logIn(ctx, tx, now, Line{UserID: a.id, SessionID: sid, Part: "access", Action: "sign_in", What: what, Address: t.Address})
}

func short(s string, n int) string {
	r := []rune(strings.ToValidUTF8(strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return ' '
		}
		return r
	}, s), "?"))
	return string(r[:min(n, len(r))])
}

const whoSQL = `SELECT s.session_id, s.address, s.used_at, s.ends_at, s.checked_at, p.user_id, p.name, p.email,
	coalesce((SELECT jsonb_agg(jsonb_build_object('role', role, 'agency_id', agency_id) ORDER BY role, agency_id) FROM grants g WHERE g.user_id = p.user_id), '[]'),
	coalesce((SELECT jsonb_agg(jsonb_build_object('emergency_id', emergency_id, 'agency_id', agency_id, 'ends_at', ends_at) ORDER BY ends_at) FROM emergencies e WHERE e.user_id = p.user_id AND e.ends_at > $2), '[]')
	FROM sessions s JOIN people p USING (user_id) `

// Session finds who a browser belongs to. used says the person did something just
// now, as opposed to a page that refreshes itself.
func (d *Door) Session(ctx context.Context, token string, used bool) (*Who, error) {
	return d.who(ctx, whoSQL+"WHERE s.token_hash = $1 AND p.state = 'active'", hash(token), used)
}

// AtDoor finds who a part's own cookie belongs to.
func (d *Door) AtDoor(ctx context.Context, token, part string, used bool) (*Who, error) {
	return d.who(ctx, whoSQL+"JOIN doors USING (session_id) WHERE doors.token_hash = $1 AND doors.part = $3 AND p.state = 'active'", hash(token), used, part)
}

func (d *Door) who(ctx context.Context, sql string, token []byte, used bool, more ...any) (*Who, error) {
	now := d.Now()
	var w Who
	var usedAt, ends, checked time.Time
	var grants, emergencies []byte
	err := d.DB.QueryRow(ctx, sql, append([]any{token, now}, more...)...).Scan(&w.SessionID, &w.Address, &usedAt, &ends, &checked, &w.UserID, &w.Name, &w.Email, &grants, &emergencies)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrOut
	}
	if err != nil {
		return nil, err
	}
	if !now.Before(ends) || now.Sub(usedAt) >= d.Limits.Idle {
		why := "Signed out after 15 minutes without use"
		if !now.Before(ends) {
			why = "Signed out at the end of the day"
		}
		if err := d.end(ctx, &w, why); err != nil {
			return nil, err
		}
		return nil, ErrOut
	}
	if err := errors.Join(json.Unmarshal(grants, &w.Grants), json.Unmarshal(emergencies, &w.Emergencies)); err != nil {
		return nil, err
	}
	w.Fresh = now.Sub(checked) < d.Limits.Fresh
	if used && now.Sub(usedAt) > 20*time.Second {
		if _, err := d.DB.Exec(ctx, "UPDATE sessions SET used_at = $2 WHERE session_id = $1 AND used_at < $2", w.SessionID, now); err != nil {
			return nil, err
		}
	}
	return &w, nil
}

// Left is how long until the person is signed out for want of use.
func (d *Door) Left(ctx context.Context, w *Who) (time.Duration, error) {
	var used, ends time.Time
	if err := d.DB.QueryRow(ctx, "SELECT used_at, ends_at FROM sessions WHERE session_id = $1", w.SessionID).Scan(&used, &ends); err != nil {
		return 0, err
	}
	return min(used.Add(d.Limits.Idle).Sub(d.Now()), ends.Sub(d.Now())), nil
}

func (d *Door) end(ctx context.Context, w *Who, why string) error {
	return d.in(ctx, func(tx pgx.Tx) error {
		t, err := tx.Exec(ctx, "DELETE FROM sessions WHERE session_id = $1", w.SessionID)
		if err != nil || t.RowsAffected() == 0 {
			return err // another request already wrote it down
		}
		return logIn(ctx, tx, d.Now(), Line{UserID: w.UserID, SessionID: w.SessionID, Part: "access", Action: "sign_out", What: why, Address: w.Address})
	})
}

// SignOut ends the session, and with it every part it opened.
func (d *Door) SignOut(ctx context.Context, w *Who) error { return d.end(ctx, w, "Signed out") }

// Confirm takes a code from someone who is already signed in.
func (d *Door) Confirm(ctx context.Context, w *Who, code string) error {
	ok, err := d.try(ctx, "confirm "+w.UserID, d.Limits.Tries)
	if err != nil {
		return err
	}
	if !ok {
		return ErrLocked
	}
	good := false
	err = d.in(ctx, func(tx pgx.Tx) error {
		a, err := d.account(ctx, tx, "user_id", w.UserID)
		if err != nil {
			return err
		}
		if good, _, err = d.useCode(ctx, tx, a, code); err != nil || !good {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE sessions SET checked_at = $2 WHERE session_id = $1", w.SessionID, d.Now()); err != nil {
			return err
		}
		return d.forgive(ctx, tx, "confirm "+w.UserID)
	})
	if err == nil && !good {
		return &Problem{403, "code", "That code did not work. Wait for the next one and try again."}
	}
	w.Fresh = err == nil
	return err
}

// Carry makes a one-time code that takes a sign-in to one part. state is what that
// part gave this browser, so nobody can be tricked into someone else's session.
func (d *Door) Carry(ctx context.Context, w *Who, part, state string) (string, error) {
	code := newToken()
	_, err := d.DB.Exec(ctx, "INSERT INTO passes_in VALUES ($1,$2,$3,$4,$5)", hash(code), w.SessionID, part, hash(state), d.Now().Add(30*time.Second))
	return code, err
}

// Arrive swaps the code for the part's own cookie. The code works once.
func (d *Door) Arrive(ctx context.Context, code, part, state string) (token string, err error) {
	err = d.in(ctx, func(tx pgx.Tx) error {
		var session, forPart string
		var st []byte
		var until time.Time
		err := tx.QueryRow(ctx, "DELETE FROM passes_in WHERE code_hash = $1 RETURNING session_id, part, state_hash, expires_at", hash(code)).Scan(&session, &forPart, &st, &until)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if forPart != part || !slices.Equal(st, hash(state)) || state == "" || !d.Now().Before(until) {
			return nil // the code is used up either way
		}
		token = newToken()
		_, err = tx.Exec(ctx, "INSERT INTO doors VALUES ($1,$2,$3)", hash(token), session, part)
		return err
	})
	if err == nil && token == "" {
		err = ErrOut
	}
	return
}

var goodID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (d *Door) mail(ctx context.Context, tx pgx.Tx, email, subject, body string) error {
	_, err := tx.Exec(ctx, "INSERT INTO outbox (at, email, subject, body) VALUES ($1,$2,$3,$4)", d.Now(), email, subject, body)
	return err
}

// owners are told about anything that could be trouble.
func (d *Door) tellOwners(ctx context.Context, tx pgx.Tx, subject, body string) error {
	_, err := tx.Exec(ctx, `INSERT INTO outbox (at, email, subject, body) SELECT $1, email, $2, $3 FROM people JOIN grants USING (user_id) WHERE role = 'owner' AND state = 'active' GROUP BY email`, d.Now(), subject, body)
	return err
}
