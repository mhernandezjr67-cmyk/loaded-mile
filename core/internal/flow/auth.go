package flow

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
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	sessionLength = 8 * time.Hour
	maxTries      = 5
	lockFor       = 15 * time.Minute
)

func newToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ErrSignIn is the one answer for every failed sign-in, so nobody can learn
// which part was wrong.
var ErrSignIn = &Problem{401, "sign_in", "That did not match. Check and try again."}

// ErrLocked means too many wrong tries.
var ErrLocked = &Problem{429, "locked", "Too many tries. Wait 15 minutes and try again."}

// SignOut ends a session.
func (s *Service) SignOut(ctx context.Context, token string) error {
	_, err := s.DB.Exec(ctx, "DELETE FROM sessions WHERE token_hash = $1", hash(token))
	return err
}

const pbkdfRounds = 600_000

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	k, err := pbkdf2.Key(sha256.New, pw, salt, pbkdfRounds, 32)
	if err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(append(salt, k...))
}

func checkPassword(stored, pw string) bool {
	b, err := base64.StdEncoding.DecodeString(stored)
	if err != nil || len(b) != 48 {
		return false
	}
	k, err := pbkdf2.Key(sha256.New, pw, b[:16], pbkdfRounds, 32)
	return err == nil && subtle.ConstantTimeCompare(k, b[16:]) == 1
}

var noUser = hashPassword("nobody has this password")

// TOTP gives the six-digit code an authenticator app shows for a time step.
func TOTP(secret string, step int64) string {
	key, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	h := hmac.New(sha1.New, key)
	binary.Write(h, binary.BigEndian, step)
	sum := h.Sum(nil)
	o := sum[19] & 15
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum[o:o+4])&0x7fffffff%1_000_000)
}

// AddUser makes a login. roles maps agency_id to a role.
// It returns the secret for the person's authenticator app.
func (s *Service) AddUser(ctx context.Context, email, name, password string, roles map[string]string) (id, secret string, err error) {
	if len(password) < 12 {
		return "", "", bad("short_password", "Use at least 12 characters.")
	}
	b := make([]byte, 20)
	rand.Read(b)
	secret = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	id = NewID("usr")
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO users (user_id, email, name, password_hash, totp_secret) VALUES ($1,lower($2),$3,$4,$5)",
			id, email, name, hashPassword(password), secret); err != nil {
			return err
		}
		for agency, role := range roles {
			if _, err := tx.Exec(ctx, "INSERT INTO user_roles (user_id, agency_id, role) VALUES ($1,$2,$3)", id, agency, role); err != nil {
				return err
			}
		}
		return nil
	})
	return
}

// SignIn needs the password and the six-digit code. A code works once.
func (s *Service) SignIn(ctx context.Context, email, password, code string) (token string, err error) {
	var ok, locked bool
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var id, stored, secret string
		var last int64
		var failed int
		var until *time.Time
		err := tx.QueryRow(ctx, "SELECT user_id, password_hash, totp_secret, last_totp_step, failed, locked_until FROM users WHERE email = lower($1) AND NOT disabled FOR UPDATE",
			strings.TrimSpace(email)).Scan(&id, &stored, &secret, &last, &failed, &until)
		if errors.Is(err, pgx.ErrNoRows) {
			checkPassword(noUser, password) // take the same time either way
			return nil
		}
		if err != nil {
			return err
		}
		if until != nil && until.After(s.Now()) {
			locked = true
			return nil
		}
		good := checkPassword(stored, password)
		step := s.Now().Unix() / 30
		var used int64
		for _, n := range []int64{step, step - 1, step + 1} {
			if n > last && hmac.Equal([]byte(TOTP(secret, n)), []byte(strings.TrimSpace(code))) {
				used = n
			}
		}
		if !good || used == 0 {
			failed++
			until = nil
			if failed >= maxTries {
				t := s.Now().Add(lockFor)
				until, failed = &t, 0
			}
			if _, err := tx.Exec(ctx, "UPDATE users SET failed=$2, locked_until=$3 WHERE user_id=$1", id, failed, until); err != nil {
				return err
			}
			return s.auditSignIn(ctx, tx, id, "sign_in.failed")
		}
		ok, token = true, newToken()
		if _, err := tx.Exec(ctx, "UPDATE users SET failed=0, locked_until=NULL, last_totp_step=$2 WHERE user_id=$1", id, used); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1,$2,$3)", hash(token), id, s.Now().Add(sessionLength)); err != nil {
			return err
		}
		return s.auditSignIn(ctx, tx, id, "sign_in")
	})
	switch {
	case err != nil:
		return "", err
	case locked:
		return "", ErrLocked
	case !ok:
		return "", ErrSignIn
	}
	return token, nil
}

// User is a signed-in person. Role belongs to the agency being worked on.
type User struct{ ID, Name, Role string }

// Workplace is one agency a person may work on, and as what.
type Workplace struct{ ID, Name, Role string }

func (s *Service) Session(ctx context.Context, token string) (who User, agencies []Workplace, err error) {
	err = s.DB.QueryRow(ctx, "SELECT user_id, name FROM sessions JOIN users USING (user_id) WHERE token_hash=$1 AND expires_at > $2 AND NOT disabled",
		hash(token), s.Now()).Scan(&who.ID, &who.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return who, nil, ErrSignIn
	}
	if err != nil {
		return
	}
	rows, _ := s.DB.Query(ctx, "SELECT agency_id, name, role FROM user_roles JOIN agencies USING (agency_id) WHERE user_id=$1 ORDER BY name", who.ID)
	agencies, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Workplace])
	return
}

// Guest makes room for a person who signed in at the gate, so work can carry
// their name. They have no password here and can never sign in here.
func (s *Service) Guest(ctx context.Context, id, name string) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO users (user_id, email, name, password_hash, totp_secret, disabled) VALUES ($1,$1,$2,'','',true)
		ON CONFLICT (user_id) DO UPDATE SET name=$2 WHERE users.name<>$2`, id, name)
	return err
}

// Agencies lists every agency by name.
func (s *Service) Agencies(ctx context.Context) ([]Workplace, error) {
	rows, _ := s.DB.Query(ctx, "SELECT agency_id, name, '' FROM agencies ORDER BY name")
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Workplace])
}

// AddKey makes a machine key for one agency. It is shown once and stored hashed.
func (s *Service) AddKey(ctx context.Context, agencyID, label string) (string, error) {
	key := "pk_test_" + newToken()
	_, err := s.DB.Exec(ctx, "INSERT INTO api_keys (key_hash, agency_id, label) VALUES ($1,$2,$3)", hash(key), agencyID, label)
	return key, err
}

func (s *Service) KeyAgency(ctx context.Context, key string) (agencyID string, err error) {
	err = s.DB.QueryRow(ctx, "SELECT agency_id FROM api_keys WHERE key_hash=$1", hash(key)).Scan(&agencyID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = &Problem{401, "bad_key", "This key is not valid."}
	}
	return
}

// auditSignIn records a sign-in at every agency the person can work on.
func (s *Service) auditSignIn(ctx context.Context, tx pgx.Tx, userID, action string) error {
	rows, err := tx.Query(ctx, "SELECT agency_id FROM user_roles WHERE user_id=$1", userID)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.agency_id', $1, true)", id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO audit_log (at, agency_id, who, action, detail) VALUES ($1,$2,$3,$4,'{}')", s.Now(), id, userID, action); err != nil {
			return err
		}
	}
	return nil
}

// DisableUser ends a person's access everywhere, at once.
func (s *Service) DisableUser(ctx context.Context, email string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(ctx, "UPDATE users SET disabled = true WHERE email = lower($1) RETURNING user_id", email).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("person")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM sessions WHERE user_id=$1", id); err != nil {
			return err
		}
		return s.auditSignIn(ctx, tx, id, "access.ended")
	})
}
