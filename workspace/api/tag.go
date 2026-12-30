package api

import (
	"crypto/sha256"
	"encoding/hex"
)

func tag(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:8])
}
