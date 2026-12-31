package desk

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // authenticator apps count with it
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/orders/need"
)

// Person is somebody at a facility who signed in here.
type Person struct {
	ID         string
	Agency     string
	Facility   string
	Name       string
	Email      string
	Credential string
	Leads      bool
}

// Office is somebody at the billing company or the ambulance agency, who comes through the shared sign-in.
type Office struct {
	ID, Name string
	Look     []string // agencies where they may read; "*" is every one
	Work     []string // and where they may act
	Manage   []string // and where they may set things up
}

func in(l []string, agency string) bool {
	return agency != "" && agency != "*" && (slices.Contains(l, agency) || slices.Contains(l, "*"))
}

// Can says whether this person may look, work or manage at an agency.
func (o *Office) Can(agency, what string) bool {
	if o == nil || o.ID == "" {
		return false
	}
	return in(map[string][]string{"look": o.Look, "work": o.Work, "manage": o.Manage}[what], agency)
}

func (o *Office) must(agency, what string) error {
	switch {
	case !o.Can(agency, "look"):
		return ErrNotFound
	case !o.Can(agency, what):
		return ErrNotAllowed
	}
	return nil
}

const (
	idleFor  = 30 * time.Minute
	longest  = 10 * time.Hour
	maxTries = 5
	lockFor  = 15 * time.Minute
)

// HashTurns is how often a password is hashed. Only tests lower it, because they sign in very often.
var HashTurns = 600000

func newToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	k, err := pbkdf2.Key(sha256.New, pw, salt, HashTurns, 32)
	if err != nil {
		panic(err) // fixed sizes always work
	}
	return fmt.Sprintf("%s$%s", base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(k))
}

func checkPassword(pw, stored string) bool {
	a, b, _ := strings.Cut(stored, "$")
	salt, _ := base64.RawStdEncoding.DecodeString(a)
	want, _ := base64.RawStdEncoding.DecodeString(b)
	got, err := pbkdf2.Key(sha256.New, pw, salt, HashTurns, 32)
	return err == nil && len(want) == 32 && subtle.ConstantTimeCompare(got, want) == 1
}

// Code is the six digits an authenticator app shows for a secret at one moment.
func Code(secret string, at time.Time) string { return codeAt(secret, at.Unix()/30) }

func codeAt(secret string, step int64) string {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		return ""
	}
	m := hmac.New(sha1.New, key)
	binary.Write(m, binary.BigEndian, step) //nolint:errcheck // a hash never fails
	h := m.Sum(nil)
	at := h[len(h)-1] & 15
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(h[at:])&0x7fffffff%1000000)
}

// ErrSignIn is the one answer for every failed sign-in, so nobody learns which part was wrong.
var ErrSignIn = &Problem{401, "sign_in", "That did not match. Check the email, the password and the six-digit code."}

var nobody = hashPassword(newToken()) // checked when the email is unknown, so the wait is the same

// SignIn checks a password and a code. A code works once.
func (s *Service) SignIn(ctx context.Context, email, password, code string) (token string, err error) {
	var id, hashed, secret string
	var failed int
	var locked *time.Time
	now := s.Clock()
	// The try is counted before the check, so guesses made at the same moment all count.
	err = s.DB.QueryRow(ctx, `UPDATE people SET failed = CASE WHEN locked_until <= $2 THEN 1 ELSE failed + 1 END,
		locked_until = CASE WHEN locked_until > $2 THEN locked_until WHEN locked_until IS NULL AND failed + 1 > $3 THEN $4 ELSE NULL END
		WHERE email=$1 AND active RETURNING person_id, password_hash, totp_secret, failed, locked_until`,
		strings.ToLower(strings.TrimSpace(email)), now, maxTries, now.Add(lockFor)).Scan(&id, &hashed, &secret, &failed, &locked)
	if errors.Is(err, pgx.ErrNoRows) {
		checkPassword(password, nobody)
		return "", ErrSignIn
	}
	if err != nil {
		return "", err
	}
	right := checkPassword(password, hashed)
	if locked != nil {
		return "", &Problem{429, "locked", "Too many tries. Wait 15 minutes and try again."}
	}
	step := int64(0)
	for _, d := range []int64{0, -1, 1} {
		if n := now.Unix()/30 + d; subtle.ConstantTimeCompare([]byte(codeAt(secret, n)), []byte(strings.TrimSpace(code))) == 1 {
			step = n
			break
		}
	}
	if !right || step == 0 {
		return "", ErrSignIn
	}
	token = newToken()
	return token, pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "UPDATE people SET failed=0, locked_until=NULL, last_step=$2 WHERE person_id=$1 AND last_step < $2", id, step)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrSignIn // this code was used already
		}
		_, err = tx.Exec(ctx, "INSERT INTO sessions VALUES ($1,$2,$3,$4)", hash([]byte(token)), id, now, now.Add(longest))
		return err
	})
}

// Who reads a session. It is nil when there is none, or when it has rested too long.
func (s *Service) Who(ctx context.Context, token string) (*Person, error) {
	if token == "" {
		return nil, nil
	}
	now, p := s.Clock(), &Person{}
	err := s.DB.QueryRow(ctx, `UPDATE sessions x SET used_at=$2 FROM people p WHERE x.token_hash=$1 AND p.person_id=x.person_id AND p.active AND x.ends_at > $2 AND x.used_at > $3
		RETURNING p.person_id, p.agency_id, p.facility_id, p.name, p.email, p.credential, p.leads`, hash([]byte(token)), now, now.Add(-idleFor)).Scan(&p.ID, &p.Agency, &p.Facility, &p.Name, &p.Email, &p.Credential, &p.Leads)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

// SignOut ends a session.
func (s *Service) SignOut(ctx context.Context, token string) error {
	_, err := s.DB.Exec(ctx, "DELETE FROM sessions WHERE token_hash=$1", hash([]byte(token)))
	return err
}

// Login is what a new person gets once.
type Login struct{ Password, Secret string }

// AddPerson makes a login at a facility. The office may, and whoever leads there. The password and
// the secret for the authenticator app are given out once.
func (s *Service) AddPerson(ctx context.Context, o *Office, lead *Person, p Person) (l *Login, err error) {
	who := ""
	switch {
	case lead != nil && lead.Leads:
		p.Agency, p.Facility, who = lead.Agency, lead.Facility, lead.Name
	case lead != nil:
		return nil, ErrNotAllowed
	default:
		if err := o.must(p.Agency, "manage"); err != nil {
			return nil, err
		}
		who = o.Name
	}
	p.Email, p.Name = strings.ToLower(strings.TrimSpace(p.Email)), strings.TrimSpace(p.Name)
	if !text(p.Name, 3, 100) || !text(p.Email, 5, 200) || strings.Count(p.Email, "@") != 1 || strings.ContainsAny(p.Email, " ,;<>\"") || p.Credential != "" && !need.Known(p.Credential) {
		return nil, bad("bad_person", "A person needs a full name, a work email address and, to sign, the letters behind the name.")
	}
	b := make([]byte, 20)
	rand.Read(b) //nolint:errcheck // it never fails
	l = &Login{newToken()[:16], base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)}
	return l, s.In(ctx, p.Agency, func(t *Tx) error {
		if _, err := t.facility(p.Facility); err != nil {
			return err
		}
		tag, err := t.Exec(ctx, "INSERT INTO people (person_id, agency_id, facility_id, email, name, credential, leads, password_hash, totp_secret) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING",
			newID("PER-"), p.Agency, p.Facility, p.Email, p.Name, p.Credential, p.Leads, hashPassword(l.Password), l.Secret)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return clash("person_exists", "Somebody already uses that email address.")
		}
		return t.log(p.Facility, who, "Gave a login to "+p.Name, p.Email)
	})
}

// RemovePerson shuts a login at once, open pages included.
func (s *Service) RemovePerson(ctx context.Context, o *Office, lead *Person, agency, id string) error {
	if lead != nil && lead.Leads {
		agency = lead.Agency
		if id == lead.ID {
			return clash("yourself", "You cannot remove yourself. Somebody else has to.")
		}
	} else if lead != nil {
		return ErrNotAllowed
	} else if err := o.must(agency, "manage"); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		var name, facility string
		ok, err := t.one("UPDATE people SET active=false WHERE person_id=$1 AND agency_id=$2 AND ($3='' OR facility_id=$3) AND active RETURNING name, facility_id", []any{id, agency, whose(lead)}, &name, &facility)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if err := t.exec("DELETE FROM sessions WHERE person_id=$1", id); err != nil {
			return err
		}
		who := ""
		if lead != nil {
			who = lead.Name
		} else {
			who = o.Name
		}
		return t.log(facility, who, "Shut the login of "+name, id)
	})
}

func whose(p *Person) string {
	if p == nil {
		return ""
	}
	return p.Facility
}

// People lists the logins at a facility.
func (s *Service) People(ctx context.Context, agency, facility string) ([]Person, error) {
	rows, err := s.DB.Query(ctx, "SELECT person_id, agency_id, facility_id, name, email, credential, leads FROM people WHERE agency_id=$1 AND facility_id=$2 AND active ORDER BY name", agency, facility)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Person])
}
