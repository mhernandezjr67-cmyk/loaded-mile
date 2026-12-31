// Package fhir asks a hospital's FHIR server about one patient at a time. It signs in the
// way hospitals offer to programs (SMART Backend Services) and turns the answers into the
// same events HL7 messages become.
package fhir

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

var b64 = base64.RawURLEncoding

// Key is what this program signs in with. Hospitals get the public half.
type Key struct {
	private *ecdsa.PrivateKey
	ID      string
}

// NewKey makes one.
func NewKey() (*Key, error) {
	k, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return from(k)
}

func from(k *ecdsa.PrivateKey) (*Key, error) {
	if k.Curve != elliptic.P384() {
		return nil, errors.New("the key is not a P-384 key")
	}
	b, err := k.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(b)
	return &Key{k, b64.EncodeToString(h[:12])}, nil
}

// KeyFile reads the key from a file, and makes one the first time.
func KeyFile(path string) (*Key, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		k, err := NewKey()
		if err != nil {
			return nil, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(k.private)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		return k, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)
	}
	if err != nil {
		return nil, err
	}
	p, _ := pem.Decode(b)
	if p == nil {
		return nil, errors.New(path + " holds no key")
	}
	x, err := x509.ParsePKCS8PrivateKey(p.Bytes)
	if err != nil {
		return nil, err
	}
	k, ok := x.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New(path + " holds another kind of key")
	}
	return from(k)
}

// JWKS is the public half, as hospitals ask for it.
func (k *Key) JWKS() any {
	b, _ := k.private.PublicKey.Bytes()
	return map[string]any{"keys": []any{map[string]any{"kty": "EC", "crv": "P-384", "alg": "ES384", "use": "sig", "kid": k.ID, "x": b64.EncodeToString(b[1:49]), "y": b64.EncodeToString(b[49:])}}}
}

// ticket is the signed note that asks for a token. It holds for four minutes, and once.
func (k *Key) ticket(client, to string, now time.Time) (string, error) {
	id := make([]byte, 18)
	rand.Read(id) //nolint:errcheck // it never fails
	head, _ := json.Marshal(map[string]string{"alg": "ES384", "typ": "JWT", "kid": k.ID})
	body, _ := json.Marshal(map[string]any{"iss": client, "sub": client, "aud": to, "exp": now.Add(4 * time.Minute).Unix(), "iat": now.Unix(), "jti": b64.EncodeToString(id)})
	text := b64.EncodeToString(head) + "." + b64.EncodeToString(body)
	h := sha512.Sum384([]byte(text))
	r, s, err := ecdsa.Sign(rand.Reader, k.private, h[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 96)
	r.FillBytes(sig[:48])
	s.FillBytes(sig[48:])
	return text + "." + b64.EncodeToString(sig), nil
}
