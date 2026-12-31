package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"loadedmile/lastpayer/door"
	"loadedmile/lastpayer/pass"
)

// People see and change only what they may, and their name comes from the sign-in.
func TestSignedPeople(t *testing.T) {
	pub, private, _ := ed25519.GenerateKey(nil)
	keys := t.TempDir() + "/keys.txt"
	if err := os.WriteFile(keys, []byte("k "+base64.StdEncoding.EncodeToString(pub)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LM_ACCESS_KEYS", keys)
	t.Setenv("LM_LASTPAYER_KEY", "a-key-for-programs-that-is-long")
	d, _, _ := desk(t)
	other := child10
	other.AgencyID, other.PatientName = "agency-b", "Other Patient"
	if _, err := d.take("x", []Ride{child10, other}); err != nil {
		t.Fatal(err)
	}
	h := d.site(door.FromEnv("lastpayer", "LM_LASTPAYER_KEY"), "")
	ask := func(method, path string, form url.Values, may ...string) (int, string) {
		r := httptest.NewRequest(method, "http://127.0.0.1:9005"+path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set(pass.Header, pass.Sign(pass.Pass{Part: "lastpayer", UserID: "ms", Name: "Maya Salinas", May: map[string][]string{"agency-a": may}, Method: method, Path: r.URL.EscapedPath(), Expires: time.Now().Add(20 * time.Second).Unix()}, "k", private))
		a := httptest.NewRecorder()
		h.ServeHTTP(a, r)
		return a.Code, a.Body.String()
	}
	const at, theirs = "/rides/agency-a/trip-1", "/rides/agency-b/trip-1"
	for _, p := range []string{"/", "/v1/work", "/counties"} {
		if c, b := ask("GET", p, nil, look); c != 200 || strings.Contains(b, "Other Patient") || strings.Contains(b, "agency-b") {
			t.Error(p, c, "shows another agency")
		}
	}
	if c, b := ask("GET", at, nil, look); c != 200 || strings.Contains(b, "<form") {
		t.Error("somebody who may only look sees a form", c)
	}
	if c, b := ask("GET", at, nil, look, work); c != 200 || !strings.Contains(b, "<form") || strings.Contains(b, "Your name") {
		t.Error("the page for somebody who may work", c)
	}
	if c, b := ask("GET", theirs, nil, look, work); c != 404 || strings.Contains(b, "Other Patient") {
		t.Error(c)
	}
	shut := url.Values{"seen": {"1"}, "by": {"Somebody Else"}, "why": {"done"}}
	county := url.Values{"agency_id": {"agency-b"}, "county": {"Bexar"}}
	ask("POST", at+"/close", shut, look)
	ask("POST", theirs+"/close", shut, look, work)
	ask("POST", "/counties", county, look, work)
	if d.get("agency-a", "trip-1").Closed != "" || d.get("agency-b", "trip-1").Closed != "" || len(d.known("agency-b")) != 0 {
		t.Error("somebody changed what they may not")
	}
	if c, _ := ask("POST", "/v1/rides", nil, look, work); c != 403 {
		t.Error("a person sent rides like a program", c)
	}
	if c, _ := ask("POST", at+"/close", shut, work); c != 303 {
		t.Fatal(c)
	}
	if v := d.get("agency-a", "trip-1"); v.Closed != "done" || v.History[1].By != "Maya Salinas" {
		t.Errorf("%+v", v.History)
	}
}

func TestRefusals(t *testing.T) {
	d, _, _ := desk(t)
	if _, err := d.take("another program", []Ride{child10}); err != nil {
		t.Fatal(err)
	}
	if err := d.missing(inBooks, "agency-a", nil); err != nil || d.get("agency-a", "trip-1").Settled {
		t.Error("a ride from another program vanished because the books do not list it", err)
	}
	dir := t.TempDir()
	t.Setenv("LM_TEST", "")
	if err := run(context.Background(), []string{"serve", "-data", dir}); err == nil || !strings.Contains(err.Error(), "test mode") {
		t.Error(err)
	}
	t.Setenv("LM_TEST", "1")
	for _, a := range [][]string{nil, {"serve", "-addr", "0.0.0.0:9005", "-data", dir}, {"serve", "-data", ""}, {"serve", "-data", dir, "-every", "0s"}} {
		if err := run(context.Background(), a); err == nil {
			t.Errorf("%v was taken", a)
		}
	}
	if _, err := openBooks(context.Background(), "postgres://u:secret@db.example:5432/x", ""); err == nil || strings.Contains(err.Error(), "secret") {
		t.Error("a database elsewhere", err)
	}
	if _, err := openBooks(context.Background(), "postgres://u:secret@%zz", ""); err == nil || strings.Contains(err.Error(), "secret") {
		t.Error("the password is shown", err)
	}
}
