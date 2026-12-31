package server

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Seal locks a state's password before it goes into the database. The key is kept
// apart from the database: a copy of one is worth nothing without the other.
type Seal struct{ box cipher.AEAD }

// NewSeal reads the key from LM_STATE_KEY (32 bytes as base64), or from the file
// state.key in the data folder, which it makes the first time.
func NewSeal(dataDir string) (*Seal, error) {
	text := os.Getenv("LM_STATE_KEY")
	if text == "" {
		at := filepath.Join(dataDir, "state.key")
		b, err := os.ReadFile(at)
		if errors.Is(err, os.ErrNotExist) {
			if err := os.MkdirAll(dataDir, 0o700); err != nil {
				return nil, err
			}
			key := make([]byte, 32)
			rand.Read(key) //nolint:errcheck // it never fails
			b = []byte(base64.StdEncoding.EncodeToString(key) + "\n")
			f, err := os.OpenFile(at, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return nil, err
			}
			_, err = f.Write(b)
			if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
		text = string(b)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil || len(key) != 32 {
		return nil, errors.New("the key for sealed passwords must be 32 bytes written as base64")
	}
	c, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	box, err := cipher.NewGCM(c)
	if err != nil {
		return nil, err
	}
	return &Seal{box}, nil
}

// Close seals text for one place, so that it opens nowhere else.
func (s *Seal) Close(text, place string) []byte {
	if text == "" {
		return nil
	}
	n := make([]byte, s.box.NonceSize())
	rand.Read(n) //nolint:errcheck // it never fails
	return s.box.Seal(n, n, []byte(text), []byte(place))
}

// Open gives the text back.
func (s *Seal) Open(b []byte, place string) (string, error) {
	if len(b) == 0 {
		return "", nil
	}
	if len(b) < s.box.NonceSize() {
		return "", errors.New("a sealed password is damaged")
	}
	out, err := s.box.Open(nil, b[:s.box.NonceSize()], b[s.box.NonceSize():], []byte(place))
	if err != nil {
		return "", fmt.Errorf("the password for this state cannot be opened with the key on this computer. Type it in again: %w", err)
	}
	return string(out), nil
}
