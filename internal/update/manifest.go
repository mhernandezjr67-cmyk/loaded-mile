// Package update finds, checks and installs new versions of the app.
//
// Trust comes from one place: a private key that only the owner holds. The app
// carries the matching public key and ignores anything that key did not sign,
// so whoever runs the web host cannot push a program to anyone.
package update

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// App names this product inside the signed message, so a file signed for some
// other program can never be offered here.
const App = "loaded-mile-demo"

// ManifestName is the one fixed file name on the host.
const ManifestName = "latest.json"

const (
	signedPrefix = "loaded-mile-demo update v1\n"
	maxManifest  = 64 << 10
	maxProgram   = 200 << 20
)

// ErrUntrusted means the answer was readable but failed a safety check.
var ErrUntrusted = errors.New("the update failed its safety check")

// Manifest describes the newest version. SHA256 and Size pin the exact file.
type Manifest struct {
	App      string   `json:"app"`
	Version  string   `json:"version"`
	Released string   `json:"released"`
	File     string   `json:"file"`
	Size     int64    `json:"size"`
	SHA256   string   `json:"sha256"`
	Notes    []string `json:"notes"`
}

// One file holds both the message and its signature, so a half-finished upload
// can never pair an old signature with a new message.
type envelope struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}

var fileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,100}\.exe$`)

func (m Manifest) check() error {
	if m.App != App {
		return fmt.Errorf("%w: it is for %q", ErrUntrusted, m.App)
	}
	if _, err := parse(m.Version); err != nil {
		return fmt.Errorf("%w: %v", ErrUntrusted, err)
	}
	if !fileName.MatchString(m.File) {
		return fmt.Errorf("%w: bad file name %q", ErrUntrusted, m.File)
	}
	if b, err := hex.DecodeString(m.SHA256); err != nil || len(b) != 32 {
		return fmt.Errorf("%w: bad checksum", ErrUntrusted)
	}
	if m.Size <= 0 || m.Size > maxProgram {
		return fmt.Errorf("%w: bad size %d", ErrUntrusted, m.Size)
	}
	return nil
}

// Seal signs a manifest and returns the bytes to publish as latest.json.
func Seal(key ed25519.PrivateKey, m Manifest) ([]byte, error) {
	if err := m.check(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(key, append([]byte(signedPrefix), payload...))
	return json.Marshal(envelope{payload, sig})
}

// Open checks the signature first and reads the contents only after it passes.
func Open(key ed25519.PublicKey, data []byte) (Manifest, error) {
	var e envelope
	var m Manifest
	if err := json.Unmarshal(data, &e); err != nil || len(e.Payload) == 0 {
		// A Wi-Fi sign-in page looks like this. It is not an attack, just no answer.
		return m, errors.New("the update address did not return an update file")
	}
	if len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, append([]byte(signedPrefix), e.Payload...), e.Signature) {
		return m, fmt.Errorf("%w: wrong signature", ErrUntrusted)
	}
	if err := json.Unmarshal(e.Payload, &m); err != nil {
		return m, fmt.Errorf("%w: %v", ErrUntrusted, err)
	}
	return m, m.check()
}

func parse(v string) ([3]int, error) {
	var out [3]int
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, fmt.Errorf("version %q is not like 1.2.3", v)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 65535 || strconv.Itoa(n) != p {
			return out, fmt.Errorf("version %q is not like 1.2.3", v)
		}
		out[i] = n
	}
	return out, nil
}

// Valid reports whether v looks like 1.2.3.
func Valid(v string) bool { _, err := parse(v); return err == nil }

// Newer reports whether a is a later version than b. Bad input is never newer.
func Newer(a, b string) bool {
	x, err1 := parse(a)
	y, err2 := parse(b)
	if err1 != nil || err2 != nil {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}
