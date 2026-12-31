package flow

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/mail"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// What a manager can change about an agency: its name, prices and skills, who may
// work here, and the keys of other programs. Every change is in the audit log.

// Codes are the levels and the miles an agency has a price for.
var Codes = []string{"A0428", "A0429", "A0426", "A0427", "A0433", "A0434", "A0425"}

// Zones are the time zones of the States.
var Zones = []string{"America/Chicago", "America/Denver", "America/New_York", "America/Los_Angeles", "America/Phoenix", "America/Anchorage", "Pacific/Honolulu", "America/Puerto_Rico"}

// Member is a person who may work at the agency. Waiting means that they have a
// link and have not used it yet.
type Member struct {
	ID, Name, Email, Role string
	Waiting               bool
	Elsewhere             bool // works at another agency too
}

// Key is a program that may send trips. The key itself is not kept.
type Key struct{ ID, Label string }

type Settings struct {
	Agency
	People []Member
	Keys   []Key
	Seen   string // says which version of the settings a page showed
}

func (a *Agency) seen() string {
	j, _ := json.Marshal(a)
	return hex.EncodeToString(hash(string(j))[:8])
}

func manager(who User) error {
	if who.Role != "manager" {
		return forbidden("role", "Only a manager may see or change the settings.")
	}
	return nil
}

func (s *Service) Settings(ctx context.Context, agencyID string, who User) (out *Settings, err error) {
	if err := manager(who); err != nil {
		return nil, err
	}
	err = s.In(ctx, agencyID, func(t *Tx) error {
		out = &Settings{Agency: t.Agency, Seen: t.Agency.seen()}
		if err := collect(t, &out.People, `SELECT u.user_id, u.name, u.email, r.role, u.password_hash='',
				EXISTS (SELECT 1 FROM user_roles o WHERE o.user_id=u.user_id AND o.agency_id<>$1)
			FROM user_roles r JOIN users u USING (user_id) WHERE r.agency_id=$1 AND NOT u.disabled ORDER BY u.name, u.email`, agencyID); err != nil {
			return err
		}
		return collect(t, &out.Keys, "SELECT left(encode(key_hash,'hex'),16), label FROM api_keys WHERE agency_id=$1 ORDER BY label", agencyID)
	})
	return
}

// change saves one part of an agency's settings, unless somebody else changed them
// after the page was opened.
func (s *Service) change(ctx context.Context, agencyID string, who User, seen, action string, f func(t *Tx, a *Agency) (from, to any, err error)) error {
	if err := manager(who); err != nil {
		return err
	}
	defer s.rest.end(agencyID)
	return s.In(ctx, agencyID, func(t *Tx) error {
		// Hold the row, then read it again: it may have changed while we waited.
		var prices, als, bls, plans []byte
		a := Agency{ID: agencyID}
		if err := t.QueryRow(ctx, "SELECT name, timezone, npi, prices_cents, als_procedures, bls_procedures, plans FROM agencies WHERE agency_id=$1 FOR UPDATE", agencyID).
			Scan(&a.Name, &a.Timezone, &a.NPI, &prices, &als, &bls, &plans); err != nil {
			return err
		}
		if err := errors.Join(json.Unmarshal(prices, &a.Prices), json.Unmarshal(als, &a.ALS), json.Unmarshal(bls, &a.BLS), json.Unmarshal(plans, &a.Plans)); err != nil {
			return err
		}
		if a.seen() != seen {
			return conflict("changed_since", "Somebody changed the settings after you opened this page. Look at them again, then make your change.")
		}
		from, to, err := f(t, &a)
		if err != nil {
			return err
		}
		if a.seen() == seen {
			return nil // nothing is different
		}
		prices, _ = json.Marshal(a.Prices)
		als, _ = json.Marshal(append([]string{}, a.ALS...))
		bls, _ = json.Marshal(append([]string{}, a.BLS...))
		plans, _ = json.Marshal(append([]Plan{}, a.Plans...))
		if err := t.exec("UPDATE agencies SET name=$2, timezone=$3, npi=$4, prices_cents=$5, als_procedures=$6, bls_procedures=$7, plans=$8 WHERE agency_id=$1",
			agencyID, a.Name, a.Timezone, a.NPI, prices, als, bls, plans); err != nil {
			return err
		}
		return t.audit("", who.ID, action, map[string]any{"before": from, "after": to})
	})
}

// GoodNPI checks the last digit of a National Provider Identifier (45 CFR 162.406).
func GoodNPI(n string) bool {
	if len(n) != 10 {
		return false
	}
	sum := 24 // what the prefix 80840 adds
	for i, r := range n {
		d := int(r - '0')
		if d < 0 || d > 9 {
			return false
		}
		if i%2 == 0 {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return sum%10 == 0
}

func goodAgency(name, zone, npi string) error {
	switch _, err := time.LoadLocation(zone); {
	case name == "" || utf8.RuneCountInString(name) > 100:
		return bad("bad_name", "Enter the agency's name, up to 100 letters.")
	case err != nil || !slices.Contains(Zones, zone):
		return bad("bad_zone", "Choose a time zone from the list.")
	case !GoodNPI(npi):
		return bad("bad_npi", "The NPI has ten digits, and the last one checks the others. This one does not fit. Look for a typing mistake.")
	}
	return nil
}

func (s *Service) SaveAgency(ctx context.Context, agencyID string, who User, seen, name, zone, npi string) error {
	name, npi = strings.TrimSpace(name), strings.TrimSpace(npi)
	return s.change(ctx, agencyID, who, seen, "settings.agency", func(t *Tx, a *Agency) (from, to any, err error) {
		if err := goodAgency(name, zone, npi); err != nil {
			return nil, nil, err
		}
		from = []string{a.Name, a.Timezone, a.NPI}
		a.Name, a.Timezone, a.NPI = name, zone, npi
		return from, []string{name, zone, npi}, nil
	})
}

const maxPrice, maxPerMile = 50_000_00, 500_00

// SavePrices sets the prices. A code left empty has no price: a trip that needs it
// goes to a person. Claims already made keep the price they had.
func (s *Service) SavePrices(ctx context.Context, agencyID string, who User, seen string, prices map[string]string) error {
	return s.change(ctx, agencyID, who, seen, "settings.prices", func(t *Tx, a *Agency) (any, any, error) {
		from, to, all := map[string]string{}, map[string]string{}, maps.Clone(a.Prices)
		for _, code := range Codes {
			text, given := prices[code]
			if !given {
				continue
			}
			cents, ok := ParseCents(text)
			most := int64(maxPrice)
			if code == "A0425" {
				most = maxPerMile
			}
			if empty := strings.TrimSpace(text) == ""; !ok || cents <= 0 && !empty || cents > most {
				return nil, nil, bad("bad_amount", "%s: write a price such as 1,150.00, no more than %s. Leave it empty when there is no price.", code, Dollars(most))
			}
			if cents == a.Prices[code] {
				continue
			}
			from[code], to[code] = "no price", "no price"
			if a.Prices[code] > 0 {
				from[code] = Dollars(a.Prices[code])
			}
			if delete(all, code); cents > 0 {
				all[code], to[code] = cents, Dollars(cents)
			}
		}
		a.Prices = all
		return from, to, nil
	})
}

// SaveSkills sets both lists of procedures, one name to a line.
func (s *Service) SaveSkills(ctx context.Context, agencyID string, who User, seen, als, bls string) error {
	return s.change(ctx, agencyID, who, seen, "settings.skills", func(t *Tx, a *Agency) (any, any, error) {
		had := map[string]bool{}
		read := func(text string) (list []string, err error) {
			for line := range strings.Lines(text) {
				name := strings.TrimSpace(line)
				switch k := skill(name); {
				case name == "":
				case k == "" || utf8.RuneCountInString(name) > 100:
					return nil, bad("bad_value", "Write one procedure to a line, up to 100 letters each.")
				case had[k]:
					return nil, bad("listed_twice", "%s is listed twice. Each procedure goes in one list, once.", name)
				default:
					had[k] = true
					list = append(list, name)
				}
			}
			if len(list) > 300 {
				return nil, bad("too_many", "That is more than 300 procedures.")
			}
			return
		}
		x, err := read(als)
		if err != nil {
			return nil, nil, err
		}
		y, err := read(bls)
		if err != nil {
			return nil, nil, err
		}
		from := []string{strings.Join(a.ALS, ", "), strings.Join(a.BLS, ", ")}
		if slices.Equal(a.ALS, x) && slices.Equal(a.BLS, y) {
			return nil, nil, nil
		}
		a.ALS, a.BLS = x, y
		return from, []string{strings.Join(x, ", "), strings.Join(y, ", ")}, nil
	})
}

// ---- people ----

var roles = []string{"viewer", "reviewer", "biller", "manager"}

const joinFor = 72 * time.Hour

// newLink makes a link with which one person sets their own password and
// authenticator app. Older links stop working. Nobody else ever knows either.
func (t *Tx) newLink(userID string) (string, error) {
	token, b := newToken(), make([]byte, 20)
	rand.Read(b)
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	return token, errors.Join(t.exec("DELETE FROM joins WHERE user_id=$1 OR expires_at < $2", userID, t.Now),
		t.exec("INSERT INTO joins (token_hash, user_id, agency_id, totp_secret, expires_at) VALUES ($1,$2,$3,$4,$5)", hash(token), userID, t.Agency.ID, secret, t.Now.Add(joinFor)))
}

// Invite lets a person work at the agency. Somebody who has a sign-in keeps it, and
// link is empty.
func (s *Service) Invite(ctx context.Context, agencyID string, who User, email, name, role string) (link string, err error) {
	if err := manager(who); err != nil {
		return "", err
	}
	email, name = strings.ToLower(strings.TrimSpace(email)), strings.TrimSpace(name)
	if at, err := mail.ParseAddress(email); err != nil || at.Address != email || len(email) > 200 {
		return "", bad("bad_email", "Enter an email address such as name@example.com.")
	}
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return "", bad("bad_name", "Enter the person's name.")
	}
	if !oneOf(role, roles...) {
		return "", bad("bad_value", "Choose what the person may do.")
	}
	err = s.In(ctx, agencyID, func(t *Tx) error {
		link = ""
		if err := t.exec("SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "email/"+email); err != nil {
			return err
		}
		var id, password string
		var disabled bool
		err := t.QueryRow(ctx, "SELECT user_id, password_hash, disabled FROM users WHERE email=$1", email).Scan(&id, &password, &disabled)
		if errors.Is(err, pgx.ErrNoRows) {
			id = NewID("usr")
			err = t.exec("INSERT INTO users (user_id, email, name, password_hash, totp_secret) VALUES ($1,$2,$3,'','')", id, email, name)
		}
		if err != nil {
			return err
		}
		if disabled {
			return conflict("access_ended", "This person's access was ended everywhere. Whoever runs the program has to open it again.")
		}
		if password == "" {
			// A link from here would also open the other agency.
			var elsewhere bool
			if err := t.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM user_roles WHERE user_id=$1 AND agency_id<>$2)", id, agencyID).Scan(&elsewhere); err != nil {
				return err
			}
			if elsewhere {
				return conflict("not_joined_yet", "Another agency has invited this person, who has not signed in yet. Add them here once they have.")
			}
		}
		tag, err := t.Exec(ctx, "INSERT INTO user_roles (user_id, agency_id, role) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING", id, agencyID, role)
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
	err = t.QueryRow(t.ctx, `SELECT u.user_id, u.name, u.email, r.role, u.password_hash='' FROM user_roles r JOIN users u USING (user_id)
		WHERE r.agency_id=$1 AND r.user_id=$2 FOR UPDATE`, t.Agency.ID, userID).Scan(&m.ID, &m.Name, &m.Email, &m.Role, &m.Waiting)
	if errors.Is(err, pgx.ErrNoRows) {
		err = notFound("person at this agency")
	}
	return
}

// SetRole changes what a person may do here. An empty role ends their access to
// this agency; elsewhere nothing changes. Nobody does this to themselves, so an
// agency always keeps a manager.
func (s *Service) SetRole(ctx context.Context, agencyID string, who User, userID, role string) error {
	if err := manager(who); err != nil {
		return err
	}
	if userID == who.ID {
		return conflict("yourself", "You cannot change your own access. Ask another manager.")
	}
	if role != "" && !oneOf(role, roles...) {
		return bad("bad_value", "Choose what the person may do.")
	}
	return s.In(ctx, agencyID, func(t *Tx) error {
		// Two managers who take each other's role away at once wait for each other here.
		if err := t.exec("SELECT 1 FROM agencies WHERE agency_id=$1 FOR UPDATE", agencyID); err != nil {
			return err
		}
		if me, err := t.member(who.ID); err != nil || me.Role != "manager" {
			return errors.Join(err, manager(User{Role: me.Role}))
		}
		m, err := t.member(userID)
		if err != nil || m.Role == role {
			return err
		}
		if role == "" {
			err = errors.Join(t.exec("DELETE FROM user_roles WHERE user_id=$1 AND agency_id=$2", userID, agencyID),
				t.exec("DELETE FROM joins WHERE user_id=$1 AND agency_id=$2", userID, agencyID),
				t.exec("UPDATE tasks SET taken_by=NULL WHERE agency_id=$1 AND taken_by=$2 AND closed_at IS NULL", agencyID, userID))
		} else {
			err = t.exec("UPDATE user_roles SET role=$3 WHERE user_id=$1 AND agency_id=$2", userID, agencyID, role)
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
// sign-in, so it needs a manager of every agency where they work.
func (s *Service) NewLink(ctx context.Context, agencyID string, who User, userID string) (link string, err error) {
	if err := manager(who); err != nil {
		return "", err
	}
	if userID == who.ID {
		return "", conflict("yourself", "Ask another manager for a new link.")
	}
	err = s.In(ctx, agencyID, func(t *Tx) error {
		m, err := t.member(userID)
		if err != nil {
			return err
		}
		var beyond bool
		if err := t.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_roles p WHERE p.user_id=$1 AND NOT EXISTS
			(SELECT 1 FROM user_roles w WHERE w.user_id=$2 AND w.agency_id=p.agency_id AND w.role='manager'))`, userID, who.ID).Scan(&beyond); err != nil {
			return err
		}
		if beyond {
			return forbidden("works_elsewhere", "This person also works at an agency that you do not manage. Whoever runs the program has to make the new link.")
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

var errLink = &Problem{404, "link_over", "This link has been used, or is older than three days. Ask your manager for a new one."}

func (s *Service) Joining(ctx context.Context, link string) (j Joining, err error) {
	err = s.DB.QueryRow(ctx, `SELECT u.name, u.email, a.name, j.totp_secret FROM joins j JOIN users u USING (user_id) JOIN agencies a USING (agency_id)
		WHERE token_hash=$1 AND expires_at > $2 AND NOT u.disabled`, hash(link), s.Now()).Scan(&j.Name, &j.Email, &j.Agency, &j.Secret)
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
	err := s.DB.QueryRow(ctx, "SELECT agency_id, user_id FROM joins WHERE token_hash=$1", hash(link)).Scan(&agencyID, &userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return errLink
	}
	if err != nil {
		return err
	}
	stored := hashPassword(password)
	return s.In(ctx, agencyID, func(t *Tx) error {
		var secret string
		err := t.QueryRow(ctx, "DELETE FROM joins USING users u WHERE token_hash=$1 AND expires_at > $2 AND joins.user_id=u.user_id AND NOT u.disabled RETURNING joins.totp_secret", hash(link), t.Now).Scan(&secret)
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
			t.exec("UPDATE users SET password_hash=$2, totp_secret=$3, last_totp_step=0, failed=0, locked_until=NULL WHERE user_id=$1", userID, stored, secret),
			t.exec("DELETE FROM sessions WHERE user_id=$1", userID)); err != nil {
			return err
		}
		return t.audit("", userID, "person.joined", map[string]any{})
	})
}

// ---- keys of other programs ----

// NewKey makes a key, shown once.
func (s *Service) NewKey(ctx context.Context, agencyID string, who User, label string) (key string, err error) {
	if err := manager(who); err != nil {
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
func (s *Service) EndKey(ctx context.Context, agencyID string, who User, id string) error {
	if err := manager(who); err != nil {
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

// StartAgency adds an ambulance service without any price, so nothing is billed at a
// made-up one. who must be allowed to see every agency; the caller checks that.
func (s *Service) StartAgency(ctx context.Context, who User, id, name, zone, npi string) error {
	id, name, npi = strings.TrimSpace(id), strings.TrimSpace(name), strings.TrimSpace(npi)
	if id == "" || len(id) > 64 || strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") != "" {
		return bad("bad_id", "The short name has letters without accents, digits, - and _, and no spaces. It must be the same in every part of the program.")
	}
	if err := goodAgency(name, zone, npi); err != nil {
		return err
	}
	_, err := s.DB.Exec(ctx, "INSERT INTO agencies (agency_id, name, timezone, npi, prices_cents) VALUES ($1,$2,$3,$4,'{}')", id, name, zone, npi)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return conflict("already_here", "There is an agency with this short name already.")
	}
	if err != nil {
		return err
	}
	return s.In(ctx, id, func(t *Tx) error {
		return t.audit("", who.ID, "agency.added", map[string]any{"detail": name})
	})
}
