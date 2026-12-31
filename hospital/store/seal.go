package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Seal hides what strangers' messages say from anybody who has only the database.
type Seal struct {
	box   cipher.AEAD
	index []byte
}

// NewSeal makes one from 32 secret bytes.
func NewSeal(key []byte) (*Seal, error) {
	if len(key) != 32 {
		return nil, errors.New("the key has to have 32 bytes")
	}
	part := func(name string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte("loaded mile hospital " + name))
		return h.Sum(nil)
	}
	b, err := aes.NewCipher(part("messages"))
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(b)
	return &Seal{g, part("index")}, err
}

// KeyFile reads the key from a file, and makes one the first time.
func KeyFile(path string) (*Seal, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		key := make([]byte, 32)
		rand.Read(key) //nolint:errcheck // it never fails
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		_, err = f.WriteString(hex.EncodeToString(key) + "\n")
		if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
			return nil, err
		}
		return NewSeal(key)
	}
	if err != nil {
		return nil, err
	}
	return ParseKey(string(b), path)
}

// ParseKey reads a key written as 64 hex digits.
func ParseKey(s, from string) (*Seal, error) {
	key, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("%s does not hold a key of 64 hex digits", from)
	}
	return NewSeal(key)
}

func (s *Seal) close(b []byte, about string) []byte {
	n := make([]byte, s.box.NonceSize())
	rand.Read(n) //nolint:errcheck // it never fails
	return s.box.Seal(n, n, b, []byte(about))
}

func (s *Seal) open(b []byte, about string) ([]byte, error) {
	n := s.box.NonceSize()
	if len(b) < n {
		return nil, errors.New("a sealed message is too short")
	}
	return s.box.Open(nil, b[:n], b[n:], []byte(about))
}

// mark is a hash nobody can work out again without the key. An empty text has none.
func (s *Seal) mark(kind, v string) []byte {
	if v == "" {
		return nil
	}
	h := hmac.New(sha256.New, s.index)
	h.Write([]byte(kind + "\x00" + v))
	return h.Sum(nil)[:16]
}
