package door

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Agency is one ambulance agency.
type Agency struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
	Timezone string `json:"timezone"`
}

// Person is one person as the people screen shows them.
type Person struct {
	UserID  string     `json:"user_id"`
	Name    string     `json:"name"`
	Email   string     `json:"email"`
	State   string     `json:"state"`
	Phone   bool       `json:"phone"` // two-step sign-in is set up
	Spare   int        `json:"spare_codes"`
	Seen    *time.Time `json:"last_sign_in"`
	Grants  []Grant    `json:"grants"`
	Names   []PartName `json:"names"`
	Session int        `json:"signed_in"` // browsers signed in now
	Keys    int        `json:"passkeys"`
}

// PartName is what another part calls a person at an agency.
type PartName struct {
	Part     string `json:"part"`
	AgencyID string `json:"agency_id"`
	TheirID  string `json:"their_id"`
}

// SaveAgency adds an agency or changes its name or time zone.
func (d *Door) SaveAgency(ctx context.Context, by string, a Agency) error {
	if !goodID.MatchString(a.AgencyID) || strings.TrimSpace(a.Name) == "" {
		return bad("agency", "An agency needs an agency_id of letters, digits, - or _, and a name.")
	}
	if a.Timezone == "" {
		a.Timezone = "America/Chicago"
	}
	if _, err := time.LoadLocation(a.Timezone); err != nil {
		return bad("timezone", "There is no time zone called %q.", a.Timezone)
	}
	return d.in(ctx, func(tx pgx.Tx) error {
		t, err := tx.Exec(ctx, "INSERT INTO agencies AS a VALUES ($1,$2,$3) ON CONFLICT (agency_id) DO UPDATE SET name = $2, timezone = $3 WHERE (a.name, a.timezone) IS DISTINCT FROM ($2, $3)", a.AgencyID, short(a.Name, 200), a.Timezone)
		if err != nil || t.RowsAffected() == 0 {
			return err
		}
		return logIn(ctx, tx, d.Now(), Line{UserID: by, AgencyID: a.AgencyID, Part: "access", Action: "agency", What: "Saved the agency " + a.Name})
	})
}

// Agencies lists every agency.
func (d *Door) Agencies(ctx context.Context) ([]Agency, error) {
	rows, _ := d.DB.Query(ctx, "SELECT agency_id, name, timezone FROM agencies ORDER BY name")
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Agency])
}

const peopleSQL = `SELECT user_id, name, email, state, secret IS NOT NULL, (SELECT count(*) FROM spare_codes s WHERE s.user_id = p.user_id),
	seen_at,
	coalesce((SELECT jsonb_agg(jsonb_build_object('role', role, 'agency_id', agency_id) ORDER BY role, agency_id) FROM grants g WHERE g.user_id = p.user_id), '[]'),
	coalesce((SELECT jsonb_agg(jsonb_build_object('part', part, 'agency_id', agency_id, 'their_id', their_id) ORDER BY part, agency_id) FROM names n WHERE n.user_id = p.user_id), '[]'),
	(SELECT count(*) FROM sessions s WHERE s.user_id = p.user_id), (SELECT count(*) FROM passkeys k WHERE k.user_id = p.user_id) FROM people p `

func scanPerson(r pgx.CollectableRow) (p Person, err error) {
	var g, n []byte
	if err = r.Scan(&p.UserID, &p.Name, &p.Email, &p.State, &p.Phone, &p.Spare, &p.Seen, &g, &n, &p.Session, &p.Keys); err == nil {
		err = errors.Join(json.Unmarshal(g, &p.Grants), json.Unmarshal(n, &p.Names))
	}
	return
}

// manages says whether someone may see and change a person: every job that person
// has must be one they could have given.
func (w *Who) manages(p *Person) bool {
	return w.Can(PeopleManage, Everywhere) || len(p.Grants) > 0 && !slices.ContainsFunc(p.Grants, func(g Grant) bool { return !w.mayGive(g) })
}

// People lists the people someone may manage. Removed people show only to owners.
func (d *Door) People(ctx context.Context, who *Who) ([]Person, error) {
	if !who.Anywhere(PeopleManage) {
		return nil, no("Your job does not include managing people.")
	}
	rows, _ := d.DB.Query(ctx, peopleSQL+"ORDER BY state = 'removed', name, user_id")
	list, err := pgx.CollectRows(rows, scanPerson)
	return slices.DeleteFunc(list, func(p Person) bool { return !who.manages(&p) }), err
}

// Person gives one person, or the same refusal whether they are hidden or not there.
func (d *Door) Person(ctx context.Context, who *Who, userID string) (*Person, error) {
	return d.person(ctx, d.DB, who, userID)
}

func (d *Door) person(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, who *Who, userID string) (*Person, error) {
	rows, _ := q.Query(ctx, peopleSQL+"WHERE user_id = $1", userID)
	p, err := pgx.CollectOneRow(rows, scanPerson)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !who.manages(&p) && p.UserID != who.UserID {
		return nil, &Problem{404, "not_found", "There is no such person, or they are not yours to manage."}
	}
	return &p, err
}

func (d *Door) checkGrants(ctx context.Context, tx pgx.Tx, who *Who, gs []Grant) error {
	if len(gs) == 0 {
		return bad("role", "Give the person at least one job.")
	}
	for _, g := range gs {
		r := role(g.Role)
		if r == nil {
			return bad("role", "There is no job called %q.", g.Role)
		}
		if g.Role == "owner" && g.AgencyID != Everywhere {
			return bad("role", "An owner has every agency.")
		}
		if !who.mayGive(g) {
			return no("You cannot give the job %s there.", strings.ToLower(r.Name))
		}
		if g.AgencyID != Everywhere {
			var ok bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM agencies WHERE agency_id = $1)", g.AgencyID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return bad("agency", "There is no agency %q.", g.AgencyID)
			}
		}
	}
	return nil
}

func say(gs []Grant) string {
	out := []string{}
	for _, g := range gs {
		at := g.AgencyID
		if at == Everywhere {
			at = "every agency"
		}
		out = append(out, g.Role+" at "+at)
	}
	return strings.Join(out, ", ")
}

func (d *Door) setGrants(ctx context.Context, tx pgx.Tx, who *Who, userID string, gs []Grant) error {
	if _, err := tx.Exec(ctx, "DELETE FROM grants WHERE user_id = $1", userID); err != nil {
		return err
	}
	for _, g := range gs {
		if _, err := tx.Exec(ctx, "INSERT INTO grants VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING", userID, g.Role, g.AgencyID, who.UserID, d.Now()); err != nil {
			return err
		}
	}
	return nil
}

func isOwner(gs []Grant) bool {
	return slices.ContainsFunc(gs, func(g Grant) bool { return g.Role == "owner" })
}

// Invite adds a person and writes them a letter with a link. userID may be empty.
func (d *Door) Invite(ctx context.Context, who *Who, userID, email, name string, gs []Grant) (*Person, error) {
	if !who.Fresh {
		return nil, ErrFresh
	}
	email, name = clean(email), short(strings.TrimSpace(name), 100)
	if a, err := mail.ParseAddress(email); err != nil || a.Address != email || len(email) > 200 {
		return nil, bad("email", "That is not an email address.")
	}
	if name == "" {
		return nil, bad("name", "Type the person's name.")
	}
	if userID == "" {
		userID = newID("U")
	}
	if !goodID.MatchString(userID) {
		return nil, bad("user_id", "A user_id is letters, digits, - or _.")
	}
	var p *Person
	err := d.in(ctx, func(tx pgx.Tx) error {
		if err := d.checkGrants(ctx, tx, who, gs); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO people (user_id, email, name, added_at) VALUES ($1,$2,$3,$4)", userID, email, name, d.Now()); err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23505" {
				return &Problem{409, "taken", "Someone already has that email or user_id. A person who left keeps theirs, so the log stays clear."}
			}
			return err
		}
		if err := d.setGrants(ctx, tx, who, userID, gs); err != nil {
			return err
		}
		if err := d.link(ctx, tx, who.UserID, userID, email, "invite"); err != nil {
			return err
		}
		if err := logIn(ctx, tx, d.Now(), Line{UserID: who.UserID, SessionID: who.SessionID, Part: "access", Action: "person_added", What: fmt.Sprintf("Added %s (%s): %s", name, userID, say(gs)), Address: who.Address}); err != nil {
			return err
		}
		if isOwner(gs) {
			if err := d.alert(ctx, tx, "owner "+userID+" "+d.Now().Format(time.RFC3339Nano), Alert{Kind: "new_owner", UserID: who.UserID, What: fmt.Sprintf("%s made %s an owner.", who.Name, name)}); err != nil {
				return err
			}
		}
		var err error
		p, err = d.person(ctx, tx, who, userID)
		return err
	})
	return p, err
}

// SetJobs changes what a person may do. It counts from their next click. Nobody
// changes their own jobs, not even an owner.
func (d *Door) SetJobs(ctx context.Context, who *Who, userID string, gs []Grant) error {
	return d.manage(ctx, who, userID, func(tx pgx.Tx, p *Person) (string, error) {
		if err := d.checkGrants(ctx, tx, who, gs); err != nil {
			return "", err
		}
		if isOwner(gs) && !isOwner(p.Grants) {
			if err := d.alert(ctx, tx, "owner "+userID+" "+d.Now().Format(time.RFC3339Nano), Alert{Kind: "new_owner", UserID: who.UserID, What: fmt.Sprintf("%s made %s an owner.", who.Name, p.Name)}); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("Changed the jobs of %s from %s to %s", p.Name, say(p.Grants), say(gs)), d.setGrants(ctx, tx, who, userID, gs)
	})
}

// SetNames says what the other parts call a person.
func (d *Door) SetNames(ctx context.Context, who *Who, userID string, names []PartName) error {
	return d.manage(ctx, who, userID, func(tx pgx.Tx, p *Person) (string, error) {
		if _, err := tx.Exec(ctx, "DELETE FROM names WHERE user_id = $1", userID); err != nil {
			return "", err
		}
		out := []string{}
		for _, n := range names {
			if n.Part == "" || n.AgencyID == "" || strings.TrimSpace(n.TheirID) == "" || len(n.TheirID) > 100 {
				return "", bad("names", "Each name needs a part, an agency and the name used there.")
			}
			if !who.Can(PeopleManage, n.AgencyID) {
				return "", no("You do not manage people at %s.", n.AgencyID)
			}
			var other string
			err := tx.QueryRow(ctx, "SELECT p.name FROM names n JOIN people p USING (user_id) WHERE n.part = $1 AND n.their_id = $2 AND (n.agency_id IN ($3, '*') OR $3 = '*') AND n.user_id <> $4 AND p.state <> 'removed' LIMIT 1", n.Part, strings.TrimSpace(n.TheirID), n.AgencyID, userID).Scan(&other)
			if err == nil {
				return "", bad("names", "%s is already %s in %s. Two people cannot have one name there.", other, strings.TrimSpace(n.TheirID), n.Part)
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return "", err
			}
			if _, err := tx.Exec(ctx, "INSERT INTO names VALUES ($1,$2,$3,$4)", userID, n.Part, n.AgencyID, strings.TrimSpace(n.TheirID)); err != nil {
				return "", err
			}
			out = append(out, n.TheirID+" in "+n.Part+" at "+n.AgencyID)
		}
		return fmt.Sprintf("%s is now: %s", p.Name, strings.Join(out, ", ")), nil
	})
}

// Remove ends a person's access everywhere, at once. Their name stays in the log.
func (d *Door) Remove(ctx context.Context, who *Who, userID string) error {
	return d.manage(ctx, who, userID, func(tx pgx.Tx, p *Person) (string, error) {
		if _, err := tx.Exec(ctx, "UPDATE people SET state = 'removed', removed_at = $2, password_hash = '', secret = NULL WHERE user_id = $1", userID, d.Now()); err != nil {
			return "", err
		}
		for _, t := range []string{"sessions", "grants", "links", "spare_codes", "devices", "passkeys"} {
			if _, err := tx.Exec(ctx, "DELETE FROM "+t+" WHERE user_id = $1", userID); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("Removed %s, who was %s", p.Name, say(p.Grants)), nil // emergencies stay on record; without a session they open nothing
	})
}

// SendLink writes a new link: "phone" for a lost phone, "invite" to start over. The
// person sending it has to know it is really them who asked.
func (d *Door) SendLink(ctx context.Context, who *Who, userID, kind string) error {
	if kind != "phone" && kind != "invite" {
		return bad("kind", "There is no link of that kind.")
	}
	return d.manage(ctx, who, userID, func(tx pgx.Tx, p *Person) (string, error) {
		if kind == "phone" && p.State != "active" {
			return "", bad("state", "They have not set up their sign-in yet. Send the first link again.")
		}
		if err := d.link(ctx, tx, who.UserID, userID, p.Email, kind); err != nil {
			return "", err
		}
		what := fmt.Sprintf("%s sent %s a link to set up a new phone.", who.Name, p.Name)
		if kind == "invite" {
			what = fmt.Sprintf("%s sent %s a link to set a new password and phone.", who.Name, p.Name)
		}
		if p.State == "active" {
			if err := d.alert(ctx, tx, "link "+userID+" "+d.Now().Format(time.RFC3339Nano), Alert{Kind: "new_phone", UserID: who.UserID, What: what}); err != nil {
				return "", err
			}
		}
		return what, nil
	})
}

// manage does one thing to another person, checked and written down.
func (d *Door) manage(ctx context.Context, who *Who, userID string, f func(tx pgx.Tx, p *Person) (string, error)) error {
	if !who.Anywhere(PeopleManage) {
		return no("Your job does not include managing people.")
	}
	if userID == who.UserID {
		return no("Someone else has to change your own access.")
	}
	if !who.Fresh {
		return ErrFresh
	}
	return d.in(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT 1 FROM people WHERE user_id = $1 FOR UPDATE", userID); err != nil {
			return err
		}
		p, err := d.person(ctx, tx, who, userID)
		if err != nil {
			return err
		}
		if p.State == "removed" {
			return &Problem{409, "removed", "They were removed. Add them again with a new user_id and email."}
		}
		what, err := f(tx, p)
		if err != nil {
			return err
		}
		agency := ""
		if len(p.Grants) == 1 && p.Grants[0].AgencyID != Everywhere {
			agency = p.Grants[0].AgencyID
		}
		return logIn(ctx, tx, d.Now(), Line{UserID: who.UserID, SessionID: who.SessionID, AgencyID: agency, Part: "access", Action: "person_changed", What: what, Address: who.Address})
	})
}

// FirstOwner adds the first owner, from the command line of the server.
func (d *Door) FirstOwner(ctx context.Context, userID, email, name string) error {
	var any bool
	if err := d.DB.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM grants WHERE role = 'owner')").Scan(&any); err != nil {
		return err
	}
	if any {
		return bad("owner", "There is an owner already. Sign in as one to add people.")
	}
	_, err := d.Invite(ctx, &Who{UserID: "server", Name: "The server's own command line", Fresh: true, Grants: []Grant{{"owner", Everywhere}}}, userID, email, name, []Grant{{"owner", Everywhere}})
	return err
}

/* ---- links and passwords ---- */

var linkText = map[string]struct {
	subject, body string
	life          func(Limits) time.Duration
}{
	"invite":   {"Your Loaded Mile sign-in", "Set your password and connect your phone here:", func(l Limits) time.Duration { return l.Invite }},
	"password": {"Set a new Loaded Mile password", "Set a new password here. You also need the code from your authenticator app:", func(l Limits) time.Duration { return l.Reset }},
	"phone":    {"Connect a new phone to Loaded Mile", "Connect your new phone here. You also need your password:", func(l Limits) time.Duration { return l.Phone }},
}

func (d *Door) link(ctx context.Context, tx pgx.Tx, by, userID, email, kind string) error {
	t := linkText[kind]
	token, life := newToken(), t.life(d.Limits)
	if _, err := tx.Exec(ctx, "DELETE FROM links WHERE user_id = $1", userID); err != nil { // only the newest works
		return err
	}
	if _, err := tx.Exec(ctx, "INSERT INTO links VALUES ($1,$2,$3,$4,$5,$6)", hash(token), userID, kind, by, d.Now().Add(life), d.Keys.hide(newSecret(), userID)); err != nil {
		return err
	}
	return d.mail(ctx, tx, email, t.subject, fmt.Sprintf("%s\n\n%s/set?link=%s\n\nThe link works once and stops working in %s. If you did not ask for it, tell an owner.", t.body, d.Hub, token, nice(life)))
}

func nice(t time.Duration) string {
	if t >= 48*time.Hour {
		return fmt.Sprintf("%d days", int(t.Hours()/24))
	}
	if t >= 2*time.Hour {
		return fmt.Sprintf("%d hours", int(t.Hours()))
	}
	return fmt.Sprintf("%d minutes", int(t.Minutes()))
}

// Forgot writes a letter with a link if the person exists. The page never waits for
// it, so neither its words nor its speed tell a stranger who has a sign-in.
func (d *Door) Forgot(ctx context.Context, email, address string) error {
	email = clean(email)
	a, err := d.account(ctx, d.DB, "email", email)
	if err != nil {
		return err
	}
	one, err := d.try(ctx, "forgot "+email, 3)
	if err != nil {
		return err
	}
	two, err := d.try(ctx, "forgot from "+address, d.Limits.AddressTries)
	if err != nil {
		return err
	}
	return d.in(ctx, func(tx pgx.Tx) error {
		if a == nil || a.state != "active" || !one || !two {
			return logIn(ctx, tx, d.Now(), Line{Part: "access", Action: "forgot", What: "Asked for a new password, and no letter was sent", Address: address})
		}
		if err := d.link(ctx, tx, a.id, a.id, a.email, "password"); err != nil {
			return err
		}
		return logIn(ctx, tx, d.Now(), Line{UserID: a.id, Part: "access", Action: "forgot", What: "Asked for a new password", Address: address})
	})
}

// Link is what a one-time link is for. Secret is for the phone, when one is being set up.
type Link struct {
	Kind, UserID, Name, Email, Secret string
}

// ErrLink is the one answer for every link that does not work.
var ErrLink = &Problem{410, "link", "This link has been used or has run out. Ask for a new one."}

// Link looks at a link without using it up.
func (d *Door) Link(ctx context.Context, token string) (*Link, error) {
	return d.readLink(ctx, d.DB, token, "")
}

func (d *Door) readLink(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, token, lock string) (*Link, error) {
	var l Link
	var draft []byte
	err := q.QueryRow(ctx, "SELECT l.kind, p.user_id, p.name, p.email, l.draft FROM links l JOIN people p USING (user_id) WHERE l.token_hash = $1 AND l.expires_at > $2 AND p.state <> 'removed'"+lock, hash(token), d.Now()).Scan(&l.Kind, &l.UserID, &l.Name, &l.Email, &draft)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrLink
	}
	if err == nil && l.Kind != "password" {
		l.Secret, err = d.Keys.show(draft, l.UserID)
	}
	return &l, err
}

// UseLink finishes what the link was for. spare holds new spare codes to show once.
// Every browser the person had open is signed out.
func (d *Door) UseLink(ctx context.Context, token, password, code, address string) (spare []string, err error) {
	ok, err := d.try(ctx, "link "+plain32.EncodeToString(hash(token)[:10]), 10)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrLocked
	}
	l, err := d.Link(ctx, token)
	if err != nil {
		return nil, err
	}
	if l.Kind != "phone" {
		if why := weak(password, l.Email, l.Name); why != "" {
			return nil, bad("password", "%s", why)
		}
	}
	// The slow part happens before anything is locked.
	stored := ""
	if l.Kind == "phone" {
		a, err := d.account(ctx, d.DB, "user_id", l.UserID)
		if err != nil {
			return nil, err
		}
		if !checkPassword(a.password, password) {
			return nil, bad("password", "That password did not match.")
		}
	} else {
		stored = hashPassword(password)
	}
	err = d.in(ctx, func(tx pgx.Tx) error {
		l, err := d.readLink(ctx, tx, token, " FOR UPDATE")
		if err != nil {
			return err
		}
		a, err := d.account(ctx, tx, "user_id", l.UserID)
		if err != nil {
			return err
		}
		what := "Set a new password"
		if l.Kind == "password" {
			good, _, err := d.useCode(ctx, tx, a, code)
			if err != nil {
				return err
			}
			if !good {
				return bad("code", "That code did not work. Type the one your app shows now, or a spare code.")
			}
			if _, err := tx.Exec(ctx, "UPDATE people SET password_hash = $2 WHERE user_id = $1", a.id, stored); err != nil {
				return err
			}
		} else {
			n := stepOf(l.Secret, code, d.Now().Unix())
			if n == 0 {
				return bad("code", "That code did not match. Check that your phone's clock is right, and type the code it shows now.")
			}
			if _, err := tx.Exec(ctx, "UPDATE people SET secret = $2, last_step = $3, state = 'active', password_hash = CASE WHEN $4 = '' THEN password_hash ELSE $4 END WHERE user_id = $1", a.id, d.Keys.hide(l.Secret, a.id), n, stored); err != nil {
				return err
			}
			if spare, err = d.newSpares(ctx, tx, a.id); err != nil {
				return err
			}
			what = map[string]string{"invite": "Set a password and connected a phone", "phone": "Connected a new phone"}[l.Kind]
		}
		for _, q := range []string{"DELETE FROM links WHERE user_id = $1", "DELETE FROM sessions WHERE user_id = $1", "DELETE FROM devices WHERE user_id = $1"} {
			if _, err := tx.Exec(ctx, q, a.id); err != nil {
				return err
			}
		}
		// A new phone, or starting over, mostly means the old one is gone, and its
		// passkey with it.
		if l.Kind != "password" {
			t, err := tx.Exec(ctx, "DELETE FROM passkeys WHERE user_id = $1", a.id)
			if err != nil {
				return err
			}
			if t.RowsAffected() > 0 {
				what += ". The passkeys were taken out"
			}
		}
		if err := d.forgive(ctx, tx, "email "+a.email); err != nil {
			return err
		}
		if a.state == "active" {
			if err := d.mail(ctx, tx, a.email, "Your Loaded Mile sign-in changed", what+". Every browser was signed out. If this was not you, tell an owner now."); err != nil {
				return err
			}
		}
		return logIn(ctx, tx, d.Now(), Line{UserID: a.id, Part: "access", Action: "sign_in_changed", What: what, Address: address})
	})
	if err != nil {
		return nil, err
	}
	return spare, nil
}

func (d *Door) newSpares(ctx context.Context, tx pgx.Tx, userID string) ([]string, error) {
	if _, err := tx.Exec(ctx, "DELETE FROM spare_codes WHERE user_id = $1", userID); err != nil {
		return nil, err
	}
	out := []string{}
	for range 10 {
		c := plain32.EncodeToString(random(10))
		if _, err := tx.Exec(ctx, "INSERT INTO spare_codes VALUES ($1,$2)", userID, hash(c)); err != nil {
			return nil, err
		}
		out = append(out, c[:4]+"-"+c[4:8]+"-"+c[8:12]+"-"+c[12:])
	}
	return out, nil
}

// NewSpares replaces a person's own spare codes.
func (d *Door) NewSpares(ctx context.Context, who *Who) (out []string, err error) {
	if !who.Fresh {
		return nil, ErrFresh
	}
	err = d.in(ctx, func(tx pgx.Tx) error {
		if out, err = d.newSpares(ctx, tx, who.UserID); err != nil {
			return err
		}
		return logIn(ctx, tx, d.Now(), Line{UserID: who.UserID, SessionID: who.SessionID, Part: "access", Action: "sign_in_changed", What: "Made new spare codes", Address: who.Address})
	})
	return
}

// OwnLink lets a signed-in person change their own password or phone.
func (d *Door) OwnLink(ctx context.Context, who *Who, kind string) error {
	if kind != "password" && kind != "phone" {
		return bad("kind", "There is no link of that kind.")
	}
	if !who.Fresh {
		return ErrFresh
	}
	return d.in(ctx, func(tx pgx.Tx) error {
		if err := d.link(ctx, tx, who.UserID, who.UserID, who.Email, kind); err != nil {
			return err
		}
		return logIn(ctx, tx, d.Now(), Line{UserID: who.UserID, SessionID: who.SessionID, Part: "access", Action: "forgot", What: "Asked for a link to change their own " + kind, Address: who.Address})
	})
}

// SignOutOthers ends every other browser a person has open.
func (d *Door) SignOutOthers(ctx context.Context, who *Who) error {
	return d.in(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM sessions WHERE user_id = $1 AND session_id <> $2", who.UserID, who.SessionID); err != nil {
			return err
		}
		return logIn(ctx, tx, d.Now(), Line{UserID: who.UserID, SessionID: who.SessionID, Part: "access", Action: "sign_out", What: "Signed out every other browser", Address: who.Address})
	})
}

// TheirID is what a part calls a person at an agency: a name set for that agency,
// one set for every agency, or their user_id.
func (d *Door) TheirID(ctx context.Context, userID, part, agencyID string) (string, error) {
	var id string
	err := d.DB.QueryRow(ctx, "SELECT their_id FROM names WHERE user_id = $1 AND part = $2 AND agency_id IN ($3, '*') ORDER BY agency_id = '*' LIMIT 1", userID, part, agencyID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return userID, nil
	}
	return id, err
}

/* ---- the other parts ---- */

// staffOf says whose names a part uses when it has none of its own: the crews' programs know people by the
// staff_id that dispatch gave them.
var staffOf = map[string]string{"crew": "dispatch", "charting": "dispatch"}

// OurID turns what a part calls a person into our user_id. A name that was set for the part, or for the part whose
// names it uses, comes first. Without one it is taken for the user_id itself. A name that two people have is nobody's.
func (d *Door) OurID(ctx context.Context, theirID, part, agencyID string) (string, error) {
	for _, p := range []string{part, staffOf[part]} {
		if p == "" {
			continue
		}
		// Somebody who left keeps the name until it is given to another person.
		rows, _ := d.DB.Query(ctx, `WITH found AS (SELECT DISTINCT user_id, state = 'removed' AS gone, removed_at FROM names JOIN people USING (user_id) WHERE their_id = $1 AND part = $2 AND agency_id IN ($3, '*'))
			(SELECT user_id FROM found WHERE NOT gone LIMIT 2) UNION ALL (SELECT user_id FROM found WHERE NOT EXISTS (SELECT 1 FROM found WHERE NOT gone) ORDER BY removed_at DESC LIMIT 1)`, theirID, p, agencyID)
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return "", err
		}
		switch len(ids) {
		case 1:
			return ids[0], nil
		case 2:
			return "", &Problem{404, "two_people", "Two people have this name in that part. Change one under People."}
		}
	}
	return theirID, nil
}

// AddService makes a key for another part. It is shown once.
func (d *Door) AddService(ctx context.Context, part string) (string, error) {
	if !goodID.MatchString(part) {
		return "", bad("part", "Name the part, such as dispatch.")
	}
	key := "lm_" + newToken()
	return key, d.in(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM services WHERE part = $1", part); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO services VALUES ($1,$2,$3)", hash(key), part, d.Now()); err != nil {
			return err
		}
		return logIn(ctx, tx, d.Now(), Line{UserID: "server", Part: "access", Action: "service", What: "Made a key for the part " + part})
	})
}

// Service finds which part a key belongs to.
func (d *Door) Service(ctx context.Context, key string) (part string, err error) {
	err = d.DB.QueryRow(ctx, "SELECT part FROM services WHERE key_hash = $1", hash(key)).Scan(&part)
	if errors.Is(err, pgx.ErrNoRows) {
		err = &Problem{401, "bad_key", "This key is not valid."}
	}
	return
}

// Ended says when somebody was removed. The zero time means that they were not, or that nobody knows them.
func (d *Door) Ended(ctx context.Context, userID string) (at time.Time, err error) {
	err = d.DB.QueryRow(ctx, "SELECT removed_at FROM people WHERE user_id = $1 AND state = 'removed'", userID).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return at, err
}

// Lookup finds an active person for another part, with their jobs and no session.
func (d *Door) Lookup(ctx context.Context, userID string) (*Who, error) {
	rows, _ := d.DB.Query(ctx, peopleSQL+"WHERE user_id = $1 AND state = 'active'", userID)
	p, err := pgx.CollectOneRow(rows, scanPerson)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, &Problem{404, "not_found", "There is no such person."}
	}
	if err != nil {
		return nil, err
	}
	w := &Who{UserID: p.UserID, Name: p.Name, Email: p.Email, Grants: p.Grants}
	rows, _ = d.DB.Query(ctx, "SELECT emergency_id, agency_id, ends_at::text FROM emergencies WHERE user_id = $1 AND ends_at > $2", userID, d.Now())
	w.Emergencies, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Emergency])
	return w, err
}

// Letters are the newest letters written. Nothing is really sent.
func (d *Door) Letters(ctx context.Context, email string, limit int) (out []Letter, err error) {
	rows, _ := d.DB.Query(ctx, "SELECT mail_id, at, email, subject, body FROM outbox WHERE $1 = '' OR email = $1 ORDER BY mail_id DESC LIMIT $2", clean(email), limit)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Letter])
}

// Letter is one letter that would have been sent.
type Letter struct {
	MailID  int64     `json:"mail_id"`
	At      time.Time `json:"at"`
	Email   string    `json:"email"`
	Subject string    `json:"subject"`
	Body    string    `json:"body"`
}

// NamesOf gives every person's name, those who left included, for the log.
func (d *Door) NamesOf(ctx context.Context) (map[string]string, error) {
	rows, _ := d.DB.Query(ctx, "SELECT user_id, name FROM people")
	type one struct{ ID, Name string }
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
	out := map[string]string{"server": "The server"}
	for _, x := range list {
		out[x.ID] = x.Name
	}
	return out, err
}

// Member is a person as the other parts may list them: no email, no sign-in details.
type Member struct {
	UserID string   `json:"user_id"`
	Name   string   `json:"name"`
	Roles  []string `json:"roles"`
}

// Staff lists who works at an agency, for a part that lets people give work to each other.
func (d *Door) Staff(ctx context.Context, agencyID string) ([]Member, error) {
	rows, _ := d.DB.Query(ctx, "SELECT user_id, name, array_agg(DISTINCT role ORDER BY role) FROM people JOIN grants USING (user_id) WHERE state = 'active' AND agency_id IN ($1, '*') GROUP BY 1, 2 ORDER BY 2, 1", agencyID)
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Member])
	if out == nil {
		out = []Member{}
	}
	return out, err
}

// Browser is one place a person is signed in.
type Browser struct {
	SessionID string    `json:"session_id"`
	Name      string    `json:"name"`
	Address   string    `json:"address"`
	Since     time.Time `json:"since"`
	Used      time.Time `json:"used_at"`
	This      bool      `json:"this"`
}

// Browsers lists where someone is signed in now, the newest use first.
func (d *Door) Browsers(ctx context.Context, who *Who) ([]Browser, error) {
	now := d.Now()
	rows, err := d.DB.Query(ctx, "SELECT session_id, browser, address, made_at, used_at, session_id = $2 FROM sessions WHERE user_id = $1 AND ends_at > $3 AND used_at > $4 ORDER BY used_at DESC, session_id", who.UserID, who.SessionID, now, now.Add(-d.Limits.Idle))
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Browser])
	for i := range list {
		list[i].Name = browserName(list[i].Name)
	}
	return list, err
}

// SignOutOne ends one of a person's own sessions.
func (d *Door) SignOutOne(ctx context.Context, who *Who, sessionID string) error {
	return d.in(ctx, func(tx pgx.Tx) error {
		t, err := tx.Exec(ctx, "DELETE FROM sessions WHERE user_id = $1 AND session_id = $2", who.UserID, sessionID)
		if err != nil {
			return err
		}
		if t.RowsAffected() == 0 {
			return bad("browser", "That browser is signed out already.")
		}
		return logIn(ctx, tx, d.Now(), Line{UserID: who.UserID, SessionID: sessionID, Part: "access", Action: "sign_out", What: "Signed out from another browser", Address: who.Address})
	})
}

// browserName turns what a browser says about itself into words. The order matters: most
// of them also claim to be Chrome or Safari.
func browserName(agent string) string {
	find := func(list ...[2]string) string {
		for _, x := range list {
			if strings.Contains(agent, x[0]) {
				return x[1]
			}
		}
		return ""
	}
	name := find([2]string{"Edg", "Edge"}, [2]string{"OPR/", "Opera"}, [2]string{"SamsungBrowser", "Samsung Internet"}, [2]string{"Firefox/", "Firefox"}, [2]string{"FxiOS", "Firefox"}, [2]string{"CriOS", "Chrome"}, [2]string{"Chrome/", "Chrome"}, [2]string{"Safari/", "Safari"})
	on := find([2]string{"iPhone", "an iPhone"}, [2]string{"iPad", "an iPad"}, [2]string{"Android", "Android"}, [2]string{"Windows", "Windows"}, [2]string{"CrOS", "a Chromebook"}, [2]string{"Mac OS X", "a Mac"}, [2]string{"Linux", "Linux"})
	if name == "" {
		name = "A browser"
	}
	if on == "" {
		return name
	}
	return name + " on " + on
}
