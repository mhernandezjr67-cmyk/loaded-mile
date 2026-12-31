package desk

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Program is another program that may send reports or read trips.
type Program struct {
	Username string     `json:"username"`
	Kind     string     `json:"kind"` // sender or reader
	Agencies []string   `json:"agency_ids"`
	Name     string     `json:"name"`
	Active   bool       `json:"active"`
	MadeBy   string     `json:"made_by"`
	LastUsed *time.Time `json:"last_used_at"`
}

// ErrSignIn is the one answer for every sign-in that is not good.
var ErrSignIn = errors.New("the user name or password is wrong")

const rounds = 600_000

func hashed(password string, salt []byte) string {
	k, err := pbkdf2.Key(sha256.New, password, salt, rounds, 32)
	if err != nil {
		panic(err)
	}
	return hex.EncodeToString(salt) + "." + hex.EncodeToString(k)
}

// AddProgram makes a sign-in for a program and gives its password, which is shown
// once and kept only as a hash.
func (d *Desk) AddProgram(ctx context.Context, p Program, by string) (string, error) {
	p.Username, p.Name = strings.TrimSpace(p.Username), strings.TrimSpace(p.Name)
	if !idRE.MatchString(p.Username) || p.Name == "" || len(p.Agencies) == 0 || p.Kind != "sender" && p.Kind != "reader" {
		return "", bad("bad_program", "A program needs a username, a name, a kind (sender or reader) and its agencies.")
	}
	for _, a := range p.Agencies {
		if _, err := d.Settings(ctx, a); err != nil {
			return "", err
		}
	}
	b, salt := make([]byte, 24), make([]byte, 16)
	rand.Read(b)    //nolint:errcheck // it never fails
	rand.Read(salt) //nolint:errcheck
	password := base64.RawURLEncoding.EncodeToString(b)
	tag, err := d.DB.Exec(ctx, "INSERT INTO intake.program (username, kind, secret, agencies, name, made_by) VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING", p.Username, p.Kind, hashed(password, salt), p.Agencies, p.Name, by)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", Problem{409, "taken", "That username is taken."}
	}
	return password, nil
}

// StopProgram ends a program's sign-in at once.
func (d *Desk) StopProgram(ctx context.Context, username string) error {
	tag, err := d.DB.Exec(ctx, "UPDATE intake.program SET active = false WHERE username = $1", username)
	if err == nil && tag.RowsAffected() == 0 {
		return Problem{404, "no_program", "There is no such program here."}
	}
	return err
}

// Programs lists the sign-ins, without passwords.
func (d *Desk) Programs(ctx context.Context) ([]Program, error) {
	rows, err := d.DB.Query(ctx, "SELECT username, kind, agencies, name, active, made_by, last_used FROM intake.program ORDER BY username")
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(x pgx.CollectableRow) (p Program, err error) {
		err = x.Scan(&p.Username, &p.Kind, &p.Agencies, &p.Name, &p.Active, &p.MadeBy, &p.LastUsed)
		return
	})
	if out == nil {
		out = []Program{}
	}
	return out, err
}

// Door checks the sign-ins of programs. Wrong tries lock a name for a while, and a
// good password is remembered for ten minutes, as the hash is slow on purpose.
type Door struct {
	Desk  *Desk
	mu    sync.Mutex
	key   []byte
	good  map[string]good
	wrong map[string][]time.Time
}

type good struct {
	mark   string
	secret string
	until  time.Time
}

func (o *Door) SignIn(ctx context.Context, kind, username, password string) (*Program, error) {
	now := o.Desk.Now()
	o.mu.Lock()
	if o.key == nil {
		o.key = make([]byte, 32)
		rand.Read(o.key) //nolint:errcheck // it never fails
		o.good, o.wrong = map[string]good{}, map[string][]time.Time{}
	}
	tries := o.wrong[username]
	for len(tries) > 0 && now.Sub(tries[0]) > 15*time.Minute {
		tries = tries[1:]
	}
	if len(tries) == 0 {
		delete(o.wrong, username)
	} else {
		o.wrong[username] = tries
	}
	known := o.good[username]
	o.mu.Unlock()
	if len(username) > 100 || len(password) > 200 {
		return nil, ErrSignIn
	}
	m := hmac.New(sha256.New, o.key)
	m.Write([]byte(username + "\x00" + password)) //nolint:errcheck // a hash does not fail
	mark := string(m.Sum(nil))
	p := &Program{}
	var secret string
	err := o.Desk.DB.QueryRow(ctx, "SELECT username, kind, agencies, name, active, secret FROM intake.program WHERE username = $1", username).Scan(&p.Username, &p.Kind, &p.Agencies, &p.Name, &p.Active, &secret)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	fast := known.mark != "" && hmac.Equal([]byte(known.mark), []byte(mark)) && known.secret == secret && now.Before(known.until)
	if !fast {
		if len(tries) >= 10 {
			return nil, fmt.Errorf("%w; too many tries, wait 15 minutes", ErrSignIn)
		}
		salt, _, _ := strings.Cut(secret, ".")
		b, _ := hex.DecodeString(salt)
		same := hmac.Equal([]byte(hashed(password, b)), []byte(secret)) // done for unknown names too, so both take as long
		if !same || err != nil {
			o.mu.Lock()
			if len(o.wrong) < 100_000 {
				o.wrong[username] = append(o.wrong[username], now)
			}
			o.mu.Unlock()
			return nil, ErrSignIn
		}
	}
	if err != nil || !p.Active || p.Kind != kind {
		return nil, ErrSignIn
	}
	if !fast {
		o.mu.Lock()
		o.good[username] = good{mark, secret, now.Add(10 * time.Minute)}
		delete(o.wrong, username)
		o.mu.Unlock()
		if _, err := o.Desk.DB.Exec(ctx, "UPDATE intake.program SET last_used = $2 WHERE username = $1", username, now); err != nil {
			return nil, err
		}
	}
	return p, nil
}
