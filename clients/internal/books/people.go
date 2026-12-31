package books

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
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
)

// Roles, and what each may do. Everything not listed is refused.
var may = map[string][]string{
	"manager":        {"see", "work", "statement", "money"},
	"biller":         {"see", "work", "statement"},
	"agency_manager": {"see", "answer", "statement", "invoice"},
	"agency_staff":   {"see", "answer"},
	"reader":         {"see", "statement", "invoice"}, // an auditor: reads everything, changes nothing
}

// RoleWords are for people.
var RoleWords = map[string]string{"manager": "Manager", "biller": "Biller", "agency_manager": "Agency manager", "agency_staff": "Agency staff", "reader": "Reader"}

// Viewer is a signed-in person and the agencies they may open.
type Viewer struct {
	ID, Name, Email, Side, Role string
	Agencies                    []string
	At                          map[string]string // the role at each agency, when the shared sign-in says so; "*" is every agency
}

// roleAt gives the person's role at one agency.
func (v *Viewer) roleAt(agency string) string {
	if v.At == nil {
		return v.Role
	}
	if r := v.At[agency]; r != "" {
		return r
	}
	return v.At["*"]
}

// FromAccess makes a viewer of someone the shared sign-in in front of this part let through. may
// is what that person may do at each agency, in the words of the access part.
func (s *Service) FromAccess(ctx context.Context, id, name string, may map[string][]string) (*Viewer, error) {
	v := &Viewer{ID: id, Name: name, Side: "agency", At: map[string]string{}}
	rank := []string{"agency_staff", "agency_manager", "reader", "biller", "manager"}
	for agency, l := range may {
		role := ""
		look, work, people := oneOf("bills.look", l...), oneOf("bills.work", l...), oneOf("people.manage", l...)
		switch {
		case look && work && people:
			role = "manager"
		case look && work:
			role = "biller"
		case look && people:
			role = "agency_manager"
		case look && agency == "*":
			role = "reader"
		case look:
			role = "agency_staff"
		default:
			continue
		}
		v.At[agency] = role
		if slices.Index(rank, role) > slices.Index(rank, v.Role) {
			v.Role = role
		}
	}
	if oneOf(v.Role, "reader", "biller", "manager") {
		v.Side = "company"
	}
	all, err := s.Agencies(ctx)
	for _, a := range all {
		if v.roleAt(a.ID) != "" {
			v.Agencies = append(v.Agencies, a.ID)
		}
	}
	return v, err
}

// Remember keeps the name of someone from the shared sign-in, for the papers they approve.
func (s *Service) Remember(ctx context.Context, v *Viewer) error {
	_, err := s.DB.Exec(ctx, "INSERT INTO names VALUES ($1,$2) ON CONFLICT (person_id) DO UPDATE SET name=excluded.name WHERE names.name <> excluded.name", v.ID, v.Name)
	return err
}

// Can says whether this person may do something at an agency.
func (v *Viewer) Can(agency, what string) bool { return v.can(agency, what) == nil }

func (v *Viewer) can(agency, what string) error {
	if v == nil || !oneOf(agency, v.Agencies...) {
		return ErrNotFound
	}
	role := v.roleAt(agency)
	if what == "invoice" && role == "manager" {
		return nil
	}
	if !oneOf(what, may[role]...) {
		return ErrNotAllowed
	}
	return nil
}

const (
	idleFor   = 30 * time.Minute
	longest   = 10 * time.Hour
	maxTries  = 5
	lockFor   = 15 * time.Minute
	hashTurns = 600000
)

func newToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	k, err := pbkdf2.Key(sha256.New, pw, salt, hashTurns, 32)
	if err != nil {
		panic(err) // fixed sizes always work
	}
	return fmt.Sprintf("%s$%s", base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(k))
}

func checkPassword(pw, stored string) bool {
	a, b, _ := strings.Cut(stored, "$")
	salt, _ := base64.RawStdEncoding.DecodeString(a)
	want, _ := base64.RawStdEncoding.DecodeString(b)
	got, err := pbkdf2.Key(sha256.New, pw, salt, hashTurns, 32)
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

// AddPerson makes a login. The password and the secret for the authenticator app are returned once.
func (s *Service) AddPerson(ctx context.Context, email, name, role string, agencies []string) (password, secret string, err error) {
	side := map[string]string{"manager": "company", "biller": "company", "agency_manager": "agency", "agency_staff": "agency"}[role]
	email = strings.ToLower(strings.TrimSpace(email))
	switch {
	case side == "":
		return "", "", bad("bad_role", "The role must be manager, biller, agency_manager or agency_staff.")
	case !strings.Contains(email, "@") || strings.TrimSpace(name) == "":
		return "", "", bad("bad_person", "A person needs a name and an email address.")
	case role == "manager" && len(agencies) > 0:
		return "", "", bad("bad_person", "A manager sees every agency, so name none.")
	case role != "manager" && len(agencies) == 0:
		return "", "", bad("bad_person", "Name at least one agency.")
	}
	b := make([]byte, 20)
	rand.Read(b)
	password, secret = newToken()[:16], base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	id := newID("per")
	return password, secret, pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "INSERT INTO people (person_id, email, name, side, role, password_hash, totp_secret) VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING", id, email, name, side, role, hashPassword(password), secret)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return clash("person_exists", "Someone already uses that email address.")
		}
		for _, a := range agencies {
			if _, err := tx.Exec(ctx, "INSERT INTO people_agencies VALUES ($1,$2)", id, a); err != nil {
				return err
			}
		}
		return nil
	})
}

// RemovePerson shuts a login at once, open pages included.
func (s *Service) RemovePerson(ctx context.Context, email string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(ctx, "UPDATE people SET active=false WHERE email=$1 RETURNING person_id", strings.ToLower(email)).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err == nil {
			_, err = tx.Exec(ctx, "DELETE FROM sessions WHERE person_id=$1", id)
		}
		return err
	})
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

// Who reads a session. It returns nil when there is none, or when it has rested too long.
func (s *Service) Who(ctx context.Context, token string) (*Viewer, error) {
	if token == "" {
		return nil, nil
	}
	now, v := s.Clock(), &Viewer{}
	err := s.DB.QueryRow(ctx, `UPDATE sessions x SET used_at=$2 FROM people p WHERE x.token_hash=$1 AND p.person_id=x.person_id AND p.active AND x.ends_at > $2 AND x.used_at > $3
		RETURNING p.person_id, p.name, p.email, p.side, p.role`, hash([]byte(token)), now, now.Add(-idleFor)).Scan(&v.ID, &v.Name, &v.Email, &v.Side, &v.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sql, args := "SELECT a.agency_id FROM agencies a JOIN people_agencies p USING (agency_id) WHERE p.person_id=$1 ORDER BY a.name", []any{v.ID}
	if v.Role == "manager" {
		sql, args = "SELECT agency_id FROM agencies ORDER BY name", nil
	}
	rows, err := s.DB.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	v.Agencies, err = pgx.CollectRows(rows, pgx.RowTo[string])
	return v, err
}

// SignOut ends a session.
func (s *Service) SignOut(ctx context.Context, token string) error {
	_, err := s.DB.Exec(ctx, "DELETE FROM sessions WHERE token_hash=$1", hash([]byte(token)))
	return err
}
