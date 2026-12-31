package bill

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/mail"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// What an approver can change about an agency: what its letters say, how it bills,
// who may work here, and the keys of other programs. Every change is in the audit log.

// Zones are the time zones of the States.
var Zones = []string{"America/Chicago", "America/Denver", "America/New_York", "America/Los_Angeles", "America/Phoenix", "America/Anchorage", "Pacific/Honolulu", "America/Puerto_Rico"}

// Member is a person who may work at the agency. Waiting means that they have a
// link and have not used it yet.
type Member struct {
	ID, Name, Email, Role string
	Waiting               bool
	Elsewhere             bool // works at another agency too
}

// Key is a program that may send balances. The key itself is not kept.
type Key struct{ ID, Label string }

// Change is one line of what was changed here before.
type Change struct {
	At          time.Time
	Who, Action string
	Detail      json.RawMessage
}

type Settings struct {
	Agency
	People  []Member
	Keys    []Key
	Changes []Change
	Seen    string // says which version of the settings a page showed
}

func (a *Agency) seen() string {
	j, _ := json.Marshal(a)
	return hex.EncodeToString(hash(string(j))[:8])
}

func approver(who Staff) error {
	if who.Role != "approver" {
		return &Problem{403, "role", "Only an approver may see or change the settings."}
	}
	return nil
}

func (s *Service) Settings(ctx context.Context, agencyID string, who Staff) (out *Settings, err error) {
	if err := approver(who); err != nil {
		return nil, err
	}
	err = s.In(ctx, agencyID, func(t *Tx) error {
		out = &Settings{Agency: t.Agency, Seen: t.Agency.seen()}
		if err := collect(t, &out.People, `SELECT u.staff_id, u.name, u.email, r.role, u.password_hash='',
				EXISTS (SELECT 1 FROM staff_agencies o WHERE o.staff_id=u.staff_id AND o.agency_id<>$1)
			FROM staff_agencies r JOIN staff u USING (staff_id) WHERE r.agency_id=$1 ORDER BY u.name, u.email`, agencyID); err != nil {
			return err
		}
		if err := collect(t, &out.Changes, `SELECT l.at AT TIME ZONE $2, coalesce(u.name, l.who), l.action, l.detail FROM audit_log l LEFT JOIN staff u ON u.staff_id=l.who
			WHERE l.agency_id=$1 AND l.trip_id='' ORDER BY l.audit_id DESC LIMIT 50`, agencyID, t.Agency.Timezone); err != nil {
			return err
		}
		return collect(t, &out.Keys, "SELECT left(encode(key_hash,'hex'),16), label FROM api_keys WHERE agency_id=$1 ORDER BY label", agencyID)
	})
	return
}

// change saves one part of an agency's settings, unless somebody else changed them
// after the page was opened.
func (s *Service) change(ctx context.Context, agencyID string, who Staff, seen, action string, f func(t *Tx, a *Agency) (from, to any, err error)) error {
	if err := approver(who); err != nil {
		return err
	}
	return s.In(ctx, agencyID, func(t *Tx) error {
		// Hold the row, then read it again: it may have changed while we waited.
		a := Agency{ID: agencyID}
		if err := t.QueryRow(ctx, `SELECT name, phone, address, timezone, statement_every_days, statements_before_final, collections_after_days, plan_min_cents, plan_max_months
			FROM agencies WHERE agency_id=$1 FOR UPDATE`, agencyID).
			Scan(&a.Name, &a.Phone, &a.Address, &a.Timezone, &a.EveryDays, &a.BeforeFinal, &a.CollectionsAfter, &a.PlanMinCents, &a.PlanMaxMonths); err != nil {
			return err
		}
		if a.seen() != seen {
			return conflict("changed_since", "Somebody changed the settings after you opened this page. Look at them again, then make your change.")
		}
		from, to, err := f(t, &a)
		if err != nil || a.seen() == seen {
			return err
		}
		if err := t.exec(`UPDATE agencies SET name=$2, phone=$3, address=$4, timezone=$5, statement_every_days=$6, statements_before_final=$7,
			collections_after_days=$8, plan_min_cents=$9, plan_max_months=$10 WHERE agency_id=$1`,
			agencyID, a.Name, a.Phone, a.Address, a.Timezone, a.EveryDays, a.BeforeFinal, a.CollectionsAfter, a.PlanMinCents, a.PlanMaxMonths); err != nil {
			return err
		}
		return t.audit("", who.ID, action, map[string]any{"before": from, "after": to})
	})
}

// envelope keeps the lines of an address, without the empty ones. Browsers send \r\n.
func envelope(address string) string {
	var lines []string
	for line := range strings.Lines(address) {
		if line = strings.Join(strings.Fields(line), " "); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func goodAgency(name, phone, address, zone string) error {
	digits := 0
	for _, r := range phone {
		if unicode.IsDigit(r) {
			digits++
		}
	}
	switch _, err := time.LoadLocation(zone); {
	case name == "" || utf8.RuneCountInString(name) > 100:
		return bad("bad_name", "Enter the agency's name, up to 100 letters.")
	case digits < 10 || len(phone) > 40:
		return bad("bad_phone", "Enter the phone number that patients call, with its area code.")
	case utf8.RuneCountInString(address) < 10 || utf8.RuneCountInString(address) > 200 || strings.Count(address, "\n") > 3:
		return bad("bad_address", "Enter the whole mailing address: street, city, state and ZIP code, on at most four lines.")
	case err != nil || !slices.Contains(Zones, zone):
		return bad("bad_zone", "Choose a time zone from the list.")
	}
	return nil
}

// SaveAgency changes what the letters and the website say.
func (s *Service) SaveAgency(ctx context.Context, agencyID string, who Staff, seen, name, phone, address, zone string) error {
	name, phone, address = strings.TrimSpace(name), strings.TrimSpace(phone), envelope(address)
	return s.change(ctx, agencyID, who, seen, "settings.agency", func(t *Tx, a *Agency) (any, any, error) {
		if err := goodAgency(name, phone, address, zone); err != nil {
			return nil, nil, err
		}
		from := []string{a.Name, a.Phone, a.Address, a.Timezone}
		a.Name, a.Phone, a.Address, a.Timezone = name, phone, address, zone
		return from, []string{name, phone, address, zone}, nil
	})
}

// Terms are how an agency bills its patients.
type Terms struct {
	EveryDays, BeforeFinal, CollectionsAfter int
	PlanMinCents                             int64
	PlanMaxMonths                            int
}

func (x Terms) words() map[string]any {
	return map[string]any{"days between statements": x.EveryDays, "statements": x.BeforeFinal, "days before collections": x.CollectionsAfter,
		"smallest plan payment": Dollars(x.PlanMinCents), "longest plan in months": x.PlanMaxMonths}
}

// SaveTerms changes how the agency bills. A bill that has had its last notice, a due
// date already printed and a plan already agreed all stay as they are.
func (s *Service) SaveTerms(ctx context.Context, agencyID string, who Staff, seen string, x Terms) error {
	return s.change(ctx, agencyID, who, seen, "settings.terms", func(t *Tx, a *Agency) (any, any, error) {
		for _, c := range []struct {
			what           string
			n, least, most int
		}{{"Days between statements", x.EveryDays, 14, 90}, {"Statements before we stop", x.BeforeFinal, 3, 12},
			{"Days before collections may be asked for", x.CollectionsAfter, 120, 365}, {"Longest payment plan, in months", x.PlanMaxMonths, 2, 60}} {
			if c.n < c.least || c.n > c.most {
				return nil, nil, bad("bad_value", "%s: enter a whole number from %d to %d.", c.what, c.least, c.most)
			}
		}
		if x.PlanMinCents < 100 || x.PlanMinCents > 500_00 {
			return nil, nil, bad("bad_amount", "The smallest plan payment is from $1.00 to $500.00.")
		}
		from := Terms{a.EveryDays, a.BeforeFinal, a.CollectionsAfter, a.PlanMinCents, a.PlanMaxMonths}
		// Bills from before last_notice was kept are settled by the old number.
		if x.BeforeFinal != a.BeforeFinal {
			if err := t.exec("UPDATE accounts SET last_notice = statements_sent >= $2 WHERE agency_id=$1 AND last_notice IS NULL", agencyID, a.BeforeFinal); err != nil {
				return nil, nil, err
			}
		}
		a.EveryDays, a.BeforeFinal, a.CollectionsAfter, a.PlanMinCents, a.PlanMaxMonths = x.EveryDays, x.BeforeFinal, x.CollectionsAfter, x.PlanMinCents, x.PlanMaxMonths
		return from.words(), x.words(), nil
	})
}

// ---- people ----

var roles = []string{"biller", "approver"}

const joinFor = 72 * time.Hour

// newLink makes a link with which one person sets their own password and
// authenticator app. Older links stop working. Nobody else ever knows either.
func (t *Tx) newLink(userID string) (string, error) {
	token, b := newToken(), make([]byte, 20)
	rand.Read(b)
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	return token, errors.Join(t.exec("DELETE FROM joins WHERE staff_id=$1 OR expires_at < $2", userID, t.Now),
		t.exec("INSERT INTO joins (token_hash, staff_id, agency_id, totp_secret, expires_at) VALUES ($1,$2,$3,$4,$5)", hash(token), userID, t.Agency.ID, secret, t.Now.Add(joinFor)))
}

// Invite lets a person work at the agency. Somebody who has a sign-in keeps it, and
// link is empty.
func (s *Service) Invite(ctx context.Context, agencyID string, who Staff, email, name, role string) (link string, err error) {
	if err := approver(who); err != nil {
		return "", err
	}
	email, name = strings.ToLower(strings.TrimSpace(email)), strings.TrimSpace(name)
	if at, err := mail.ParseAddress(email); err != nil || at.Address != email || len(email) > 200 {
		return "", bad("bad_email", "Enter an email address such as name@example.com.")
	}
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return "", bad("bad_name", "Enter the person's name.")
	}
	if !slices.Contains(roles, role) {
		return "", bad("bad_value", "Choose what the person may do.")
	}
	err = s.In(ctx, agencyID, func(t *Tx) error {
		link = ""
		if err := t.exec("SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "email/"+email); err != nil {
			return err
		}
		var id, password string
		err := t.QueryRow(ctx, "SELECT staff_id, password_hash FROM staff WHERE email=$1", email).Scan(&id, &password)
		if errors.Is(err, pgx.ErrNoRows) {
			id = NewID("stf")
			err = t.exec("INSERT INTO staff (staff_id, email, name, password_hash, totp_secret) VALUES ($1,$2,$3,'','')", id, email, name)
		}
		if err != nil {
			return err
		}
		if password == "" {
			// A link from here would also open the other agency.
			var elsewhere bool
			if err := t.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM staff_agencies WHERE staff_id=$1 AND agency_id<>$2)", id, agencyID).Scan(&elsewhere); err != nil {
				return err
			}
			if elsewhere {
				return conflict("not_joined_yet", "Another agency has invited this person, who has not signed in yet. Add them here once they have.")
			}
		}
		tag, err := t.Exec(ctx, "INSERT INTO staff_agencies (staff_id, agency_id, role) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING", id, agencyID, role)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return conflict("already_here", "This person is on the list already.")
		}
		if password == "" {
			if link, err = t.newLink(id); err != nil {
				return err
			}
		}
		return t.audit("", who.ID, "person.added", map[string]any{"person": name + ", " + email, "role": role})
	})
	return
}

// member reads one person of this agency and holds them until the end.
func (t *Tx) member(userID string) (m Member, err error) {
	err = t.QueryRow(t.ctx, `SELECT u.staff_id, u.name, u.email, r.role, u.password_hash='' FROM staff_agencies r JOIN staff u USING (staff_id)
		WHERE r.agency_id=$1 AND r.staff_id=$2 FOR UPDATE`, t.Agency.ID, userID).Scan(&m.ID, &m.Name, &m.Email, &m.Role, &m.Waiting)
	if errors.Is(err, pgx.ErrNoRows) {
		err = notFound("person at this agency")
	}
	return
}

// SetRole changes what a person may do here. An empty role ends their access to
// this agency; elsewhere nothing changes. Nobody does this to themselves, so an
// agency always keeps an approver.
func (s *Service) SetRole(ctx context.Context, agencyID string, who Staff, userID, role string) error {
	if err := approver(who); err != nil {
		return err
	}
	if userID == who.ID {
		return conflict("yourself", "You cannot change your own access. Ask another approver.")
	}
	if role != "" && !slices.Contains(roles, role) {
		return bad("bad_value", "Choose what the person may do.")
	}
	return s.In(ctx, agencyID, func(t *Tx) error {
		// Two approvers who take each other's role away at once wait for each other here.
		if err := t.exec("SELECT 1 FROM agencies WHERE agency_id=$1 FOR UPDATE", agencyID); err != nil {
			return err
		}
		if me, err := t.member(who.ID); err != nil || me.Role != "approver" {
			return errors.Join(err, approver(Staff{Role: me.Role}))
		}
		m, err := t.member(userID)
		if err != nil || m.Role == role {
			return err
		}
		if role == "" {
			err = errors.Join(t.exec("DELETE FROM staff_agencies WHERE staff_id=$1 AND agency_id=$2", userID, agencyID),
				t.exec("DELETE FROM joins WHERE staff_id=$1 AND agency_id=$2", userID, agencyID))
		} else {
			err = t.exec("UPDATE staff_agencies SET role=$3 WHERE staff_id=$1 AND agency_id=$2", userID, agencyID, role)
		}
		if err != nil {
			return err
		}
		if role == "" {
			return t.audit("", who.ID, "person.removed", map[string]any{"person": m.Name + ", " + m.Email, "role": m.Role})
		}
		return t.audit("", who.ID, "person.changed", map[string]any{"person": m.Name + ", " + m.Email, "before": m.Role, "after": role})
	})
}

// NewLink is for a person who lost their password or phone. It takes over their
// sign-in, so it needs an approver of every agency where they work.
func (s *Service) NewLink(ctx context.Context, agencyID string, who Staff, userID string) (link string, err error) {
	if err := approver(who); err != nil {
		return "", err
	}
	if userID == who.ID {
		return "", conflict("yourself", "Ask another approver for a new link.")
	}
	err = s.In(ctx, agencyID, func(t *Tx) error {
		m, err := t.member(userID)
		if err != nil {
			return err
		}
		var beyond bool
		if err := t.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM staff_agencies p WHERE p.staff_id=$1 AND NOT EXISTS
			(SELECT 1 FROM staff_agencies w WHERE w.staff_id=$2 AND w.agency_id=p.agency_id AND w.role='approver'))`, userID, who.ID).Scan(&beyond); err != nil {
			return err
		}
		if beyond {
			return &Problem{403, "works_elsewhere", "This person also works at an agency where you do not approve. Whoever runs the program has to make the new link."}
		}
		if link, err = t.newLink(userID); err != nil {
			return err
		}
		return t.audit("", who.ID, "person.new_link", map[string]any{"person": m.Name + ", " + m.Email})
	})
	return
}

// Joining is what the page behind a link shows.
type Joining struct{ Name, Email, Agency, Secret string }

var errLink = &Problem{404, "link_over", "This link has been used, or is older than three days. Ask an approver for a new one."}

func (s *Service) Joining(ctx context.Context, link string) (j Joining, err error) {
	err = s.DB.QueryRow(ctx, `SELECT u.name, u.email, a.name, j.totp_secret FROM joins j JOIN staff u USING (staff_id) JOIN agencies a USING (agency_id)
		WHERE token_hash=$1 AND expires_at > $2`, hash(link), s.Now()).Scan(&j.Name, &j.Email, &j.Agency, &j.Secret)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errLink
	}
	return
}

// Join sets the password and the authenticator app, once the app shows the right code.
func (s *Service) Join(ctx context.Context, link, password, code string) error {
	if utf8.RuneCountInString(password) < 12 {
		return bad("short_password", "Use at least 12 characters.")
	}
	if len(password) > 1000 {
		return bad("long_password", "Use a shorter password.")
	}
	var agencyID, userID string
	err := s.DB.QueryRow(ctx, "SELECT agency_id, staff_id FROM joins WHERE token_hash=$1", hash(link)).Scan(&agencyID, &userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return errLink
	}
	if err != nil {
		return err
	}
	stored := hashPassword(password)
	return s.In(ctx, agencyID, func(t *Tx) error {
		var secret string
		err := t.QueryRow(ctx, "DELETE FROM joins USING staff u WHERE token_hash=$1 AND expires_at > $2 AND joins.staff_id=u.staff_id RETURNING joins.totp_secret", hash(link), t.Now).Scan(&secret)
		if errors.Is(err, pgx.ErrNoRows) {
			return errLink
		}
		if err != nil {
			return err
		}
		step, used := s.Now().Unix()/30, int64(0)
		for _, n := range []int64{step, step - 1, step + 1} {
			if hmac.Equal([]byte(TOTP(secret, n)), []byte(strings.TrimSpace(code))) {
				used = n
			}
		}
		if used == 0 { // the link comes back, because this is undone
			return bad("bad_code", "The six-digit code does not fit. Check that the app has this key, and use the code it shows now.")
		}
		if err := errors.Join(
			t.exec("UPDATE staff SET password_hash=$2, totp_secret=$3, last_totp_step=0, failed=0, locked_until=NULL WHERE staff_id=$1", userID, stored, secret),
			t.exec("DELETE FROM staff_sessions WHERE staff_id=$1", userID)); err != nil {
			return err
		}
		return t.audit("", userID, "person.joined", map[string]any{})
	})
}

// ---- keys of other programs ----

// NewKey makes a key, shown once.
func (s *Service) NewKey(ctx context.Context, agencyID string, who Staff, label string) (key string, err error) {
	if err := approver(who); err != nil {
		return "", err
	}
	if label = strings.TrimSpace(label); label == "" || utf8.RuneCountInString(label) > 60 {
		return "", bad("bad_name", "Say which program gets this key.")
	}
	key = "pk_test_" + newToken()
	err = s.In(ctx, agencyID, func(t *Tx) error {
		if err := t.exec("INSERT INTO api_keys (key_hash, agency_id, label) VALUES ($1,$2,$3)", hash(key), agencyID, label); err != nil {
			return err
		}
		return t.audit("", who.ID, "key.made", map[string]any{"label": label})
	})
	return
}

// EndKey stops a key at once.
func (s *Service) EndKey(ctx context.Context, agencyID string, who Staff, id string) error {
	if err := approver(who); err != nil {
		return err
	}
	return s.In(ctx, agencyID, func(t *Tx) error {
		var label string
		err := t.QueryRow(ctx, "DELETE FROM api_keys WHERE agency_id=$1 AND left(encode(key_hash,'hex'),16)=$2 RETURNING label", agencyID, id).Scan(&label)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("key")
		}
		if err != nil {
			return err
		}
		return t.audit("", who.ID, "key.ended", map[string]any{"label": label})
	})
}

// StartAgency adds an ambulance service. The caller checks that who may.
func (s *Service) StartAgency(ctx context.Context, who Staff, id, name, phone, address, zone string) error {
	id, name, phone, address = strings.TrimSpace(id), strings.TrimSpace(name), strings.TrimSpace(phone), envelope(address)
	if id == "" || len(id) > 64 || strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") != "" {
		return bad("bad_id", "The short name has letters without accents, digits, - and _, and no spaces. It must be the same in every part of the program.")
	}
	if err := goodAgency(name, phone, address, zone); err != nil {
		return err
	}
	_, err := s.DB.Exec(ctx, "INSERT INTO agencies (agency_id, name, phone, address, timezone) VALUES ($1,$2,$3,$4,$5)", id, name, phone, address, zone)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return conflict("already_here", "There is an agency with this short name already.")
	}
	if err != nil {
		return err
	}
	return s.In(ctx, id, func(t *Tx) error {
		return t.audit("", who.ID, "agency.added", map[string]any{"name": name})
	})
}
