package web

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/handback/fake"
	"loadedmile/handback/pass"
	"loadedmile/handback/store"
)

// Who may see, take and end: a manager gets the own agency's data and nobody else's, a
// biller gets none, and only the owner ends a contract.
func TestWhoMay(t *testing.T) {
	b := fake.Books(t)
	dsn := os.Getenv("HANDBACK_TEST_DB")
	if dsn == "" {
		t.Skip("HANDBACK_TEST_DB is not set")
	}
	st, err := store.Open(context.Background(), dsn, t.TempDir(), b)
	if err != nil {
		t.Fatal(err)
	}
	st.DB.Exec(context.Background(), "TRUNCATE handback.package, handback.leaving") //nolint:errcheck // a test
	defer st.Close()
	pub, key, _ := ed25519.GenerateKey(nil)
	file := filepath.Join(t.TempDir(), "keys")
	if err := os.WriteFile(file, []byte("K1 "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st, Keys: &pass.File{Part: "handback", Path: file}}).Handler()
	who := map[string]map[string][]string{
		"manager": {"BAY": {"bills.look", "people.manage"}},
		"biller":  {"*": {"bills.look", "bills.work"}},
		"owner":   {"*": {"bills.look", "bills.work", "people.manage"}},
		"crew":    {"BAY": {"dispatch.step"}},
	}
	do := func(name, method, at, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, at, strings.NewReader(body))
		r.Host, r.RemoteAddr = "127.0.0.1", "127.0.0.1:5000"
		r.Header.Set("Content-Type", "application/json")
		if name != "" {
			r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "handback", UserID: name, Name: name, May: who[name], Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(30 * time.Second).Unix()}, "K1", key))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	const bay = "/v1/agencies/BAY"
	leave := `{"version":0,"leaving":{"last_ride_on":"2027-03-31"}}`
	for _, x := range []struct {
		who, method, at, body string
		code                  int
	}{
		{"", "GET", bay, "", 401}, {"crew", "GET", bay, "", 403}, {"biller", "GET", bay, "", 200}, {"manager", "GET", bay, "", 200}, {"manager", "GET", "/v1/agencies/CFA", "", 403},
		{"biller", "POST", bay + "/packages", "{}", 403}, {"manager", "POST", "/v1/agencies/CFA/packages", "{}", 403},
		{"manager", "PUT", bay + "/leaving", leave, 403}, {"biller", "PUT", bay + "/leaving", leave, 403}, {"owner", "PUT", bay + "/leaving", leave, 200}, {"owner", "GET", "/v1/agencies/NOPE", "", 404},
	} {
		if w := do(x.who, x.method, x.at, x.body); w.Code != x.code {
			t.Errorf("%s %s %s: %d, not %d: %s", x.who, x.method, x.at, w.Code, x.code, w.Body)
		}
	}
	w := do("manager", "POST", bay+"/packages", "{}")
	var p store.Package
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	at := bay + "/packages/" + p.ID
	for range 200 {
		if json.Unmarshal(do("biller", "GET", at, "").Body.Bytes(), &p); p.State != "making" { //nolint:errcheck // the state tells
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if w = do("biller", "GET", at+"/file", ""); w.Code != 403 {
		t.Errorf("a biller took everything: %d", w.Code)
	}
	if w = do("manager", "GET", strings.Replace(at, "BAY/", "CFA/", 1)+"/file", ""); w.Code != 403 {
		t.Errorf("by way of another agency: %d", w.Code)
	}
	w = do("manager", "GET", at+"/file", "")
	if z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len())); err != nil || len(z.File) < 20 || !strings.Contains(w.Header().Get("Content-Disposition"), "BAY-20") {
		t.Errorf("%d %v %v", w.Code, err, w.Header())
	}
	if w = do("biller", "GET", bay+"/log", ""); !strings.Contains(w.Body.String(), `"what":"took a package","by":"manager"`) {
		t.Errorf("%s", w.Body)
	}
}
