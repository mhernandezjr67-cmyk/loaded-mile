package pass

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// pass.go is a copy. This fails when the access folder changes its own.
func TestSameAsAccess(t *testing.T) {
	theirs, err := os.ReadFile("../../../access/pass/pass.go")
	if err != nil {
		t.Skip("the access folder is not here")
	}
	ours, err := os.ReadFile("pass.go")
	if err != nil || !bytes.Equal(ours, theirs) {
		t.Fatal("copy access/pass/pass.go here again, and read what changed")
	}
}

func TestKeysComeLateAndChange(t *testing.T) {
	file := filepath.Join(t.TempDir(), "public.txt")
	f := &File{Part: "x", Path: file}
	try := func(id string, key ed25519.PrivateKey) error {
		r := httptest.NewRequest("GET", "/a", nil)
		r.Header.Set(Header, Sign(Pass{Part: "x", UserID: "u", Method: "GET", Path: "/a", Expires: time.Now().Add(Life).Unix()}, id, key))
		_, err := f.Who(r)
		return err
	}
	line := func(id string, k ed25519.PublicKey) string {
		return id + " " + base64.StdEncoding.EncodeToString(k) + "\n"
	}
	pub1, key1, _ := ed25519.GenerateKey(nil)
	pub2, key2, _ := ed25519.GenerateKey(nil)
	if try("K1", key1) == nil {
		t.Fatal("let in with no keys at all")
	}
	f.read = time.Time{}
	os.WriteFile(file, []byte(line("K1", pub1)), 0o600)
	if err := try("K1", key1); err != nil {
		t.Fatal("the gate started after us:", err)
	}
	if try("K1", key2) == nil || try("K2", key2) == nil {
		t.Fatal("let in with someone else's key")
	}
	os.WriteFile(file, []byte(line("K2", pub2)), 0o600)
	f.read = time.Time{}
	if err := try("K2", key2); err != nil {
		t.Fatal("the new key is not known:", err)
	}
	if try("K1", key1) == nil {
		t.Fatal("the old key still works after it was taken out")
	}
	os.Remove(file)
	f.read = time.Time{}
	if err := try("K2", key2); err != nil {
		t.Fatal("a file that is gone for a moment locked everyone out:", err)
	}
}
