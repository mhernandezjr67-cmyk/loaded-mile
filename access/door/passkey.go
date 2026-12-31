package door

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// A passkey is a key pair that lives in a phone, a computer or a security key. The
// secret half never leaves it, and it signs only for this one site, so a page that
// imitates the sign-in gets nothing it can use. The device checks a finger, a face or a
// PIN first. That makes a passkey both steps in one: something the person has, and
// something they are or know. The rules are in https://www.w3.org/TR/webauthn-3/.

const (
	challengeLife = 5 * time.Minute
	mostPasskeys  = 10
)

// Passkey is one a person has added.
type Passkey struct {
	ID    string     `json:"id"`
	Label string     `json:"label"`
	Added time.Time  `json:"added_at"`
	Used  *time.Time `json:"used_at"`
}

var (
	raw64      = base64.RawURLEncoding
	errPasskey = &Problem{403, "passkey", "That passkey did not work here. Sign in with your password and code."}
)

// PasskeySite is the host passkeys belong to. It is empty where browsers refuse them: a
// bare number such as 127.0.0.1, or a site without HTTPS other than localhost.
func (d *Door) PasskeySite() string {
	u, err := url.Parse(d.Hub)
	if err != nil || net.ParseIP(u.Hostname()) != nil || u.Scheme != "https" && u.Hostname() != "localhost" {
		return ""
	}
	return u.Hostname()
}

// Challenge makes the number a device has to sign. It works once, for a few minutes. who
// is empty when nobody is signed in yet.
func (d *Door) Challenge(ctx context.Context, who *Who) (map[string]any, error) {
	site := d.PasskeySite()
	if site == "" {
		return nil, &Problem{404, "no_passkeys", "Passkeys need this site to have a name and HTTPS."}
	}
	c, user := newToken(), ""
	if who != nil {
		if !who.Fresh {
			return nil, ErrFresh
		}
		user = who.UserID
	}
	now := d.Now()
	if _, err := d.DB.Exec(ctx, "DELETE FROM challenges WHERE expires_at < $1", now); err != nil {
		return nil, err
	}
	if _, err := d.DB.Exec(ctx, "INSERT INTO challenges VALUES ($1,$2,$3)", hash(c), user, now.Add(challengeLife)); err != nil {
		return nil, err
	}
	if who == nil {
		return map[string]any{"challenge": c, "rpId": site, "userVerification": "required", "timeout": challengeLife.Milliseconds()}, nil
	}
	have := []map[string]string{}
	keys, err := d.Passkeys(ctx, user)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		have = append(have, map[string]string{"type": "public-key", "id": k.ID})
	}
	id := sha256.Sum256([]byte("loaded mile passkey " + user)) // the device keeps this, so it should not be the user ID itself
	return map[string]any{
		"challenge": c, "rp": map[string]string{"id": site, "name": "Loaded Mile"},
		"user":                   map[string]string{"id": raw64.EncodeToString(id[:]), "name": who.Email, "displayName": who.Name},
		"pubKeyCredParams":       []map[string]any{{"type": "public-key", "alg": -7}, {"type": "public-key", "alg": -8}, {"type": "public-key", "alg": -257}},
		"authenticatorSelection": map[string]any{"residentKey": "required", "userVerification": "required"},
		"attestation":            "none", "excludeCredentials": have, "timeout": challengeLife.Milliseconds(),
	}, nil
}

// clientData is what the browser itself wrote down about the request. The device signs it.
func (d *Door) clientData(ctx context.Context, tx pgx.Tx, b []byte, kind, user string) error {
	var c struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if json.Unmarshal(b, &c) != nil || c.Type != kind || c.Origin != strings.TrimSuffix(d.Hub, "/") || c.CrossOrigin {
		return errPasskey
	}
	t, err := tx.Exec(ctx, "DELETE FROM challenges WHERE challenge_hash = $1 AND user_id = $2 AND expires_at > $3", hash(c.Challenge), user, d.Now())
	if err == nil && t.RowsAffected() != 1 {
		return errPasskey
	}
	return err
}

// authData is what the device says about itself: which site, whether a person was there
// and was checked, how often the key was used, and a new key's name.
func (d *Door) authData(b []byte) (count uint32, id []byte, err error) {
	site := sha256.Sum256([]byte(d.PasskeySite()))
	const present, checked, hasKey = 0x01, 0x04, 0x40
	if d.PasskeySite() == "" || len(b) < 37 || subtle.ConstantTimeCompare(b[:32], site[:]) != 1 || b[32]&present == 0 || b[32]&checked == 0 {
		return 0, nil, errPasskey
	}
	count = binary.BigEndian.Uint32(b[33:37])
	if b[32]&hasKey != 0 {
		if len(b) < 55 {
			return 0, nil, errPasskey
		}
		n := int(binary.BigEndian.Uint16(b[53:55]))
		if n > 1023 || len(b) < 55+n {
			return 0, nil, errPasskey
		}
		id = b[55 : 55+n]
	}
	return count, id, nil
}

// publicKey reads a key and keeps to the kinds that were asked for.
func publicKey(der []byte) (crypto.PublicKey, error) {
	k, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, errPasskey
	}
	switch k := k.(type) {
	case *ecdsa.PublicKey:
		if k.Curve == elliptic.P256() {
			return k, nil
		}
	case ed25519.PublicKey:
		return k, nil
	case *rsa.PublicKey:
		if k.N.BitLen() >= 2048 && k.N.BitLen() <= 4096 {
			return k, nil
		}
	}
	return nil, errPasskey
}

func signed(key crypto.PublicKey, auth, client, sig []byte) bool {
	c := sha256.Sum256(client)
	text := append(bytes.Clone(auth), c[:]...)
	sum := sha256.Sum256(text)
	switch k := key.(type) {
	case *ecdsa.PublicKey:
		return ecdsa.VerifyASN1(k, sum[:], sig)
	case ed25519.PublicKey:
		return ed25519.Verify(k, text, sig)
	case *rsa.PublicKey:
		return rsa.VerifyPKCS1v15(k, crypto.SHA256, sum[:], sig) == nil
	}
	return false
}

// NewPasskey is what a browser sends after making one. All but the label is base64url.
type NewPasskey struct {
	Client string `json:"client_data"`
	Auth   string `json:"auth_data"`
	Key    string `json:"public_key"`
	Label  string `json:"label"`
}

// AddPasskey keeps a new one. No proof of the maker is asked for, since any device a
// signed-in person chooses is fine.
func (d *Door) AddPasskey(ctx context.Context, who *Who, n NewPasskey) error {
	if !who.Fresh {
		return ErrFresh
	}
	client, err1 := raw64.DecodeString(n.Client)
	auth, err2 := raw64.DecodeString(n.Auth)
	der, err3 := raw64.DecodeString(n.Key)
	if errors.Join(err1, err2, err3) != nil {
		return errPasskey
	}
	count, id, err := d.authData(auth)
	if err != nil {
		return err
	}
	if len(id) < 16 {
		return errPasskey
	}
	if _, err := publicKey(der); err != nil {
		return err
	}
	label := short(strings.Join(strings.Fields(n.Label), " "), 60)
	if label == "" {
		label = "Passkey"
	}
	return d.in(ctx, func(tx pgx.Tx) error {
		if err := d.clientData(ctx, tx, client, "webauthn.create", who.UserID); err != nil {
			return err
		}
		// Two at once would both see nine. The person's own row puts them in order.
		var state string
		var have int
		if err := tx.QueryRow(ctx, "SELECT state FROM people WHERE user_id = $1 FOR UPDATE", who.UserID).Scan(&state); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM passkeys WHERE user_id = $1", who.UserID).Scan(&have); err != nil {
			return err
		}
		if state != "active" {
			return ErrOut
		}
		if have >= mostPasskeys {
			return bad("passkey", "You have %d passkeys. Take out one you no longer use first.", have)
		}
		t, err := tx.Exec(ctx, "INSERT INTO passkeys VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING", id, who.UserID, der, int64(count), label, d.Now())
		if err != nil {
			return err
		}
		if t.RowsAffected() == 0 {
			return bad("passkey", "That passkey is already here.")
		}
		if err := d.mail(ctx, tx, who.Email, "A passkey was added to your Loaded Mile sign-in", fmt.Sprintf("%q can now sign in as you.\n\nIf that was not you, tell an owner now.", label)); err != nil {
			return err
		}
		return logIn(ctx, tx, d.Now(), Line{UserID: who.UserID, SessionID: who.SessionID, Part: "access", Action: "sign_in_changed", What: "Added the passkey " + label, Address: who.Address})
	})
}

// Passkeys lists a person's own.
func (d *Door) Passkeys(ctx context.Context, userID string) ([]Passkey, error) {
	rows, err := d.DB.Query(ctx, "SELECT credential_id, label, added_at, used_at FROM passkeys WHERE user_id = $1 ORDER BY added_at, credential_id", userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (k Passkey, err error) {
		var id []byte
		err = r.Scan(&id, &k.Label, &k.Added, &k.Used)
		k.ID = raw64.EncodeToString(id)
		return k, err
	})
}

// RemovePasskey takes one of a person's own away.
func (d *Door) RemovePasskey(ctx context.Context, who *Who, id string) error {
	if !who.Fresh {
		return ErrFresh
	}
	b, err := raw64.DecodeString(id)
	if err != nil {
		return bad("passkey", "There is no such passkey.")
	}
	return d.in(ctx, func(tx pgx.Tx) error {
		var label string
		err := tx.QueryRow(ctx, "DELETE FROM passkeys WHERE user_id = $1 AND credential_id = $2 RETURNING label", who.UserID, b).Scan(&label)
		if errors.Is(err, pgx.ErrNoRows) {
			return bad("passkey", "There is no such passkey.")
		}
		if err != nil {
			return err
		}
		return logIn(ctx, tx, d.Now(), Line{UserID: who.UserID, SessionID: who.SessionID, Part: "access", Action: "sign_in_changed", What: "Took out the passkey " + label, Address: who.Address})
	})
}

// SignedChallenge is what a browser sends to sign in. All of it is base64url.
type SignedChallenge struct {
	ID        string `json:"id"`
	Client    string `json:"client_data"`
	Auth      string `json:"auth_data"`
	Signature string `json:"signature"`
}

// SignInWithPasskey needs no email, password or code. Of t it reads the browser's
// cookie, address and name.
func (d *Door) SignInWithPasskey(ctx context.Context, s SignedChallenge, t Try) (token, device string, err error) {
	ok, err := d.try(ctx, "address "+t.Address, d.Limits.AddressTries)
	if err != nil {
		return "", "", err
	}
	if !ok {
		return "", "", ErrLocked
	}
	id, err1 := raw64.DecodeString(s.ID)
	client, err2 := raw64.DecodeString(s.Client)
	auth, err3 := raw64.DecodeString(s.Auth)
	sig, err4 := raw64.DecodeString(s.Signature)
	if errors.Join(err1, err2, err3, err4) != nil {
		return "", "", errPasskey
	}
	count, _, err := d.authData(auth)
	if err != nil {
		return "", "", err
	}
	good := false
	err = d.in(ctx, func(tx pgx.Tx) error {
		if err := d.clientData(ctx, tx, client, "webauthn.get", ""); err != nil {
			return err
		}
		var user, label string
		var der []byte
		var before int64
		err := tx.QueryRow(ctx, "SELECT user_id, public_key, count, label FROM passkeys WHERE credential_id = $1 FOR UPDATE", id).Scan(&user, &der, &before, &label)
		if errors.Is(err, pgx.ErrNoRows) {
			return logIn(ctx, tx, d.Now(), Line{Part: "access", Action: "sign_in_failed", What: "A passkey that is not on file", Address: t.Address})
		}
		if err != nil {
			return err
		}
		a, err := d.account(ctx, tx, "user_id", user)
		if err != nil {
			return err
		}
		line := Line{UserID: user, Part: "access", Action: "sign_in_failed", What: "The passkey " + label + " did not match", Address: t.Address}
		key, err := publicKey(der)
		if err != nil || a.state != "active" || !signed(key, auth, client, sig) {
			return logIn(ctx, tx, d.Now(), line)
		}
		// Some devices count each use. A count that goes back means there are two of a
		// key that should exist once. Shared passkeys always say 0.
		if (count > 0 || before > 0) && int64(count) <= before {
			line.What = "The passkey " + label + " may have been copied, so it was taken out"
			if _, err := tx.Exec(ctx, "DELETE FROM passkeys WHERE credential_id = $1", id); err != nil {
				return err
			}
			if err := d.tellOwners(ctx, tx, "A passkey may have been copied", fmt.Sprintf("%s's passkey %q was used in a way that means there may be a second copy of it. It no longer works. Call them.", a.name, label)); err != nil {
				return err
			}
			return logIn(ctx, tx, d.Now(), line)
		}
		good = true
		if _, err := tx.Exec(ctx, "UPDATE passkeys SET count = $2, used_at = $3 WHERE credential_id = $1", id, int64(count), d.Now()); err != nil {
			return err
		}
		known := false
		if t.Device != "" {
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM devices WHERE device_hash = $1 AND user_id = $2)", hash(t.Device), user).Scan(&known); err != nil {
				return err
			}
		}
		token, device, err = d.begin(ctx, tx, a, t, known, "Signed in with the passkey "+label)
		return err
	})
	if err != nil {
		return "", "", err
	}
	if !good {
		return "", "", errPasskey
	}
	return token, device, nil
}
