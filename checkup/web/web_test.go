package web

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"loadedmile/checkup/fake"
)

type client struct {
	t *testing.T
	h http.Handler
}

func (c client) do(method, at, kind string, body []byte, head bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, at, bytes.NewReader(body))
	r.Host, r.RemoteAddr = "127.0.0.1:8410", "127.0.0.1:5000"
	if kind != "" {
		r.Header.Set("Content-Type", kind)
	}
	if head {
		r.Header.Set("X-Checkup", "yes")
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	return w
}

func form(files map[string][]byte) (string, []byte) {
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	m.WriteField("agency", "Palo <b>Duro</b> EMS") //nolint:errcheck // a buffer
	for n, f := range files {
		p, _ := m.CreateFormFile("file", n)
		p.Write(f) //nolint:errcheck // a buffer
	}
	m.Close()
	return m.FormDataContentType(), b.Bytes()
}

func TestLook(t *testing.T) {
	now := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	s := &Server{Now: func() time.Time { return now }}
	c := client{t, s.Handler()}
	kind, body := form(fake.Make(4, 300, now).Files)
	w := c.do("POST", "/v1/looks", kind, body, true)
	var o one
	if err := json.Unmarshal(w.Body.Bytes(), &o); err != nil || w.Code != 200 || o.Report.Missed.Rides == 0 {
		t.Fatalf("%d %.300s", w.Code, w.Body)
	}
	at := "/v1/looks/" + o.ID
	if w = c.do("GET", at+"/report", "", nil, false); w.Code != 200 || !strings.Contains(w.Body.String(), "Palo &lt;b&gt;Duro") || strings.Contains(w.Body.String(), "PD100") {
		t.Errorf("%d %.300s", w.Code, w.Body)
	}
	if w = c.do("GET", at+"/list", "", nil, false); w.Code != 200 || !strings.Contains(w.Body.String(), "PD100") {
		t.Errorf("%d %.300s", w.Code, w.Body)
	}
	if w = c.do("DELETE", at, "", nil, true); w.Code != 200 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	for _, x := range []string{at, at + "/report", at + "/list"} {
		if w = c.do("GET", x, "", nil, false); w.Code != 404 {
			t.Errorf("%s after it was thrown away: %d", x, w.Code)
		}
	}
	// It also goes by itself.
	json.Unmarshal(c.do("POST", "/v1/looks", kind, body, true).Body.Bytes(), &o) //nolint:errcheck // seen below
	if w = c.do("GET", "/v1/looks/"+o.ID, "", nil, false); w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
	now = now.Add(keep + time.Minute)
	s.Sweep()
	if len(s.looks) != 0 {
		t.Error("an old look is still in memory")
	}
}

func TestRefuses(t *testing.T) {
	c := client{t, (&Server{Now: time.Now}).Handler()}
	kind, body := form(map[string][]byte{"a.pdf": []byte("%PDF")})
	for _, x := range []struct {
		name, method, at, kind string
		body                   []byte
		head                   bool
		code                   int
	}{
		{"no header, as from another site", "POST", "/v1/looks", kind, body, false, 400},
		{"nothing to use", "POST", "/v1/looks", kind, body, true, 400},
		{"no form", "POST", "/v1/looks", "application/json", []byte("{}"), true, 415},
		{"cut off", "POST", "/v1/looks", kind, body[:len(body)/2], true, 400},
		{"never there", "GET", "/v1/looks/x", "", nil, false, 404},
	} {
		if w := c.do(x.method, x.at, x.kind, x.body, x.head); w.Code != x.code {
			t.Errorf("%s: %d %s", x.name, w.Code, w.Body)
		}
	}
	r := httptest.NewRequest("GET", "/v1/me", nil)
	r.Host, r.RemoteAddr = "evil.example", "127.0.0.1:5000"
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("under another name: %d", w.Code)
	}
}

// Nobody gets at another person's look, also not with its number.
func TestMine(t *testing.T) {
	s := &Server{Now: time.Now}
	s.looks = map[string]*one{"A": {ID: "A", who: "person ana", gone: time.Now().Add(time.Hour)}}
	r := httptest.NewRequest("GET", "/v1/looks/A", nil)
	r.SetPathValue("look_id", "A")
	if _, err := s.get(r); err == nil {
		t.Error("somebody else read it")
	}
}
