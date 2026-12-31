package door

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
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
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

// Keys are the secrets that never go in the database: one that encrypts the
// authenticator secrets, and one that signs passes and seals.
type Keys struct {
	ID   string
	Sign ed25519.PrivateKey
	box  cipher.AEAD
}

// OpenKeys reads the keys in a folder, and makes them on the first start. Losing
// this folder means every person needs a new phone link.
func OpenKeys(dir string) (*Keys, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	read := func(name string, size int) ([]byte, error) {
		file := filepath.Join(dir, name)
		b, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			b = []byte(base64.StdEncoding.EncodeToString(random(size)))
			// Made whole beside its place, so a crash never leaves half a key.
			if err := os.WriteFile(file+".new", b, 0o600); err != nil {
				return nil, err
			}
			err = os.Rename(file+".new", file)
			if err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
		k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(k) != size {
			return nil, fmt.Errorf("%s is not a key", file)
		}
		return k, nil
	}
	secret, err := read("secrets.key", 32)
	if err != nil {
		return nil, err
	}
	seed, err := read("sign.key", ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	k := &Keys{Sign: ed25519.NewKeyFromSeed(seed)}
	if k.box, err = cipher.NewGCM(block); err != nil {
		return nil, err
	}
	pub := k.Sign.Public().(ed25519.PublicKey)
	sum := sha256.Sum256(pub)
	k.ID = base32.StdEncoding.EncodeToString(sum[:5])
	line := k.ID + " " + base64.StdEncoding.EncodeToString(pub) + "\n"
	// The public half, for the parts and for whoever checks the log.
	file := filepath.Join(dir, "public.txt")
	old, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if !strings.Contains(string(old), line) {
		if err := os.WriteFile(file, append([]byte(line), old...), 0o644); err != nil {
			return nil, err
		}
	}
	return k, nil
}

// hide encrypts a secret for one person, so it cannot be moved to another.
func (k *Keys) hide(secret, userID string) []byte {
	nonce := random(k.box.NonceSize())
	return k.box.Seal(nonce, nonce, []byte(secret), []byte(userID))
}

func (k *Keys) show(b []byte, userID string) (string, error) {
	n := k.box.NonceSize()
	if len(b) < n {
		return "", errors.New("there is no authenticator secret")
	}
	out, err := k.box.Open(nil, b[:n], b[n:], []byte(userID))
	return string(out), err
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// Token is a random word nobody can guess.
func Token() string { return newToken() }

func newToken() string { return base64.RawURLEncoding.EncodeToString(random(32)) }

func hash(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

var plain32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func newID(kind string) string { return kind + "-" + plain32.EncodeToString(random(8)) }

const rounds = 600_000

// Checking a password is slow on purpose. Only so many at once, so a flood of
// guesses cannot take the whole machine.
var checking = make(chan struct{}, max(1, runtime.GOMAXPROCS(0)-1))

func stretch(pw string, salt []byte) []byte {
	checking <- struct{}{}
	defer func() { <-checking }()
	k, err := pbkdf2.Key(sha256.New, pw, salt, rounds, 32)
	if err != nil {
		panic(err)
	}
	return k
}

func hashPassword(pw string) string {
	salt := random(16)
	return base64.StdEncoding.EncodeToString(append(salt, stretch(pw, salt)...))
}

func checkPassword(stored, pw string) bool {
	b, err := base64.StdEncoding.DecodeString(stored)
	if err != nil || len(b) != 48 {
		b = make([]byte, 48) // take the same time for nobody
	}
	return subtle.ConstantTimeCompare(stretch(pw, b[:16]), b[16:]) == 1 && len(stored) == 64
}

// TOTP is the six-digit code an authenticator app shows for a time step (RFC 6238).
func TOTP(secret string, step int64) string {
	key, _ := plain32.DecodeString(secret)
	h := hmac.New(sha1.New, key)
	binary.Write(h, binary.BigEndian, step)
	sum := h.Sum(nil)
	o := sum[19] & 15
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum[o:o+4])&0x7fffffff%1_000_000)
}

func newSecret() string { return plain32.EncodeToString(random(20)) }

// stepOf finds which time step a code belongs to, one step early or late included.
func stepOf(secret, code string, now int64) int64 {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	for _, n := range []int64{now / 30, now/30 - 1, now/30 + 1} {
		if hmac.Equal([]byte(TOTP(secret, n)), []byte(code)) {
			return n
		}
	}
	return 0
}

// common holds long passwords people really pick. Short ones fail on length.
var common = strings.Fields(`password password1 password12 password123 password1234 passw0rd qwertyuiop qwertyuiop123 qwerty123456 1q2w3e4r5t6y 1qaz2wsx3edc
	iloveyou1234 letmein12345 welcome12345 welcome2026 changeme1234 administrator trustno1 superman1234 baseball1234 football1234 princess1234 sunshine1234
	dragon123456 monkey123456 ambulance1234 paramedic1234 loadedmile loadedmile123 billing12345 correcthorsebatterystaple`)

// weak says why a password will not do, or nothing.
func weak(pw, email, name string) string {
	n := len([]rune(pw))
	if n < 12 {
		return "Use at least 12 characters. A few words in a row work well."
	}
	if n > 200 {
		return "Use at most 200 characters."
	}
	low := strings.ToLower(pw)
	letters := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, low)
	kinds := map[rune]bool{}
	for _, r := range low {
		kinds[r] = true
	}
	if len(kinds) < 5 || strings.Contains("abcdefghijklmnopqrstuvwxyz01234567890123456789", letters) {
		return "That is too easy to guess. Use a few words in a row."
	}
	for _, c := range common {
		if letters == c || len(c) >= 10 && strings.HasPrefix(letters, c) && len(letters) < len(c)+4 {
			return "Many people use that password, so it is the first one a thief tries."
		}
	}
	user, _, _ := strings.Cut(strings.ToLower(email), "@")
	for _, own := range append(strings.Fields(strings.ToLower(name)), user) {
		if len(own) >= 4 && strings.Contains(low, own) && len(letters) < len(own)+8 {
			return "Leave your own name and email out of it."
		}
	}
	return ""
}
