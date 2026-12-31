package bill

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
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	patientSession = 30 * time.Minute
	staffSession   = 8 * time.Hour
	maxTries       = 5
	lockFor        = 15 * time.Minute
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

// PatientSignIn checks the code from the statement and the patient's birth date.
func (s *Service) PatientSignIn(ctx context.Context, code, birth string) (token string, err error) {
	code = strings.Map(func(r rune) rune {
		if strings.ContainsRune(plainLetters, r) {
			return r
		}
		return -1
	}, strings.ToUpper(code))
	var agency, trip string
	var failed int
	var locked *time.Time
	// Take a try before checking, so guesses made at the same time all count.
	err = s.DB.QueryRow(ctx, `UPDATE bill_codes SET failed = CASE WHEN locked_until <= $2 THEN 1 ELSE failed + 1 END,
		locked_until = CASE WHEN locked_until > $2 THEN locked_until WHEN locked_until IS NULL AND failed + 1 >= $3 THEN $4 ELSE NULL END
		WHERE code = $1 RETURNING agency_id, trip_id, failed, locked_until`,
		code, s.Now(), maxTries, s.Now().Add(lockFor)).Scan(&agency, &trip, &failed, &locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrSignIn
	}
	if err != nil {
		return "", err
	}
	if locked != nil && (failed > maxTries) {
		return "", ErrLocked
	}
	var ok bool
	err = s.In(ctx, agency, func(t *Tx) error {
		if err := t.QueryRow(ctx, "SELECT date_of_birth::text = $3 FROM accounts WHERE agency_id=$1 AND trip_id=$2", agency, trip, birth).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return t.audit(trip, "website", "sign_in.failed", map[string]any{})
		}
		token = newToken()
		if err := t.exec("UPDATE bill_codes SET failed = 0, locked_until = NULL WHERE code = $1", code); err != nil {
			return err
		}
		if err := t.exec("INSERT INTO patient_sessions (token_hash, agency_id, trip_id, expires_at) VALUES ($1,$2,$3,$4)",
			hash(token), agency, trip, s.Now().Add(patientSession)); err != nil {
			return err
		}
		return t.audit(trip, patientWho, "sign_in", map[string]any{})
	})
	if err == nil && !ok {
		if locked != nil {
			return "", ErrLocked
		}
		return "", ErrSignIn
	}
	return token, err
}

// PatientSession finds who a session belongs to and keeps it alive.
func (s *Service) PatientSession(ctx context.Context, token string) (agencyID, trip string, err error) {
	err = s.DB.QueryRow(ctx, `UPDATE patient_sessions SET expires_at = $3 WHERE token_hash = $1 AND expires_at > $2 RETURNING agency_id, trip_id`,
		hash(token), s.Now(), s.Now().Add(patientSession)).Scan(&agencyID, &trip)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrSignIn
	}
	return
}

func (s *Service) SignOut(ctx context.Context, token string) error {
	_, err := s.DB.Exec(ctx, "DELETE FROM patient_sessions WHERE token_hash = $1", hash(token))
	if err == nil {
		_, err = s.DB.Exec(ctx, "DELETE FROM staff_sessions WHERE token_hash = $1", hash(token))
	}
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

var noStaff = hashPassword("nobody has this password")

// TOTP gives the six-digit code an authenticator app shows for a time step.
func TOTP(secret string, step int64) string {
	key, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	h := hmac.New(sha1.New, key)
	binary.Write(h, binary.BigEndian, step)
	sum := h.Sum(nil)
	o := sum[19] & 15
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum[o:o+4])&0x7fffffff%1_000_000)
}

// AddStaff makes a staff login. roles maps agency_id to biller or approver.
// It returns the secret for the person's authenticator app.
func (s *Service) AddStaff(ctx context.Context, email, name, password string, roles map[string]string) (id, secret string, err error) {
	if len(password) < 12 {
		return "", "", bad("short_password", "Use at least 12 characters.")
	}
	b := make([]byte, 20)
	rand.Read(b)
	secret = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	id = NewID("stf")
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO staff (staff_id, email, name, password_hash, totp_secret) VALUES ($1,lower($2),$3,$4,$5)",
			id, email, name, hashPassword(password), secret); err != nil {
			return err
		}
		for agency, role := range roles {
			if _, err := tx.Exec(ctx, "INSERT INTO staff_agencies (staff_id, agency_id, role) VALUES ($1,$2,$3)", id, agency, role); err != nil {
				return err
			}
		}
		return nil
	})
	return
}

// StaffSignIn needs the password and the six-digit code. A code works once.
func (s *Service) StaffSignIn(ctx context.Context, email, password, code string) (token string, err error) {
	var ok, locked bool
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var id, stored, secret string
		var last int64
		var failed int
		var until *time.Time
		err := tx.QueryRow(ctx, "SELECT staff_id, password_hash, totp_secret, last_totp_step, failed, locked_until FROM staff WHERE email = lower($1) FOR UPDATE",
			strings.TrimSpace(email)).Scan(&id, &stored, &secret, &last, &failed, &until)
		if errors.Is(err, pgx.ErrNoRows) {
			checkPassword(noStaff, password) // take the same time either way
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
			_, err := tx.Exec(ctx, "UPDATE staff SET failed=$2, locked_until=$3 WHERE staff_id=$1", id, failed, until)
			return err
		}
		ok, token = true, newToken()
		if _, err := tx.Exec(ctx, "UPDATE staff SET failed=0, locked_until=NULL, last_totp_step=$2 WHERE staff_id=$1", id, used); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "INSERT INTO staff_sessions (token_hash, staff_id, expires_at) VALUES ($1,$2,$3)", hash(token), id, s.Now().Add(staffSession))
		return err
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

// StaffAgency is one agency a staff member may work on.
type StaffAgency struct{ ID, Name, Role string }

func (s *Service) StaffSession(ctx context.Context, token string) (who Staff, agencies []StaffAgency, err error) {
	err = s.DB.QueryRow(ctx, "SELECT staff_id, name FROM staff_sessions JOIN staff USING (staff_id) WHERE token_hash=$1 AND expires_at > $2",
		hash(token), s.Now()).Scan(&who.ID, &who.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return who, nil, ErrSignIn
	}
	if err != nil {
		return
	}
	rows, _ := s.DB.Query(ctx, "SELECT agency_id, name, role FROM staff_agencies JOIN agencies USING (agency_id) WHERE staff_id=$1 ORDER BY name", who.ID)
	agencies, err = pgx.CollectRows(rows, pgx.RowToStructByPos[StaffAgency])
	return
}

// Guest makes room for a person who signed in at the gate, so what they decide
// carries their name. They have no password here and can never sign in here.
func (s *Service) Guest(ctx context.Context, id, name string) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO staff (staff_id, email, name, password_hash, totp_secret) VALUES ($1,$1,$2,'','')
		ON CONFLICT (staff_id) DO UPDATE SET name=$2 WHERE staff.name<>$2`, id, name)
	return err
}

// Agencies lists every agency by name.
func (s *Service) Agencies(ctx context.Context) ([]StaffAgency, error) {
	rows, _ := s.DB.Query(ctx, "SELECT agency_id, name, '' FROM agencies ORDER BY name")
	return pgx.CollectRows(rows, pgx.RowToStructByPos[StaffAgency])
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

// Events lists what other systems have not picked up yet, oldest first.
func (s *Service) Events(ctx context.Context, agencyID string, limit int) (out []json.RawMessage, err error) {
	err = s.In(ctx, agencyID, func(t *Tx) error {
		rows, err := t.Query(ctx, "SELECT body FROM outbox WHERE agency_id=$1 AND acked_at IS NULL ORDER BY seq LIMIT $2", agencyID, limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
		return err
	})
	return
}

// Ack marks an event as picked up. Doing it twice is fine.
func (s *Service) Ack(ctx context.Context, agencyID, eventID string) error {
	return s.In(ctx, agencyID, func(t *Tx) error {
		tag, err := t.Exec(ctx, "UPDATE outbox SET acked_at = coalesce(acked_at, $3) WHERE agency_id=$1 AND event_id=$2", agencyID, eventID, t.Now)
		if err == nil && tag.RowsAffected() == 0 {
			return notFound("event")
		}
		return err
	})
}
