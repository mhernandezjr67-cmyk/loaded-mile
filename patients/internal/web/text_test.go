package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTextTheDatabaseCannotKeep(t *testing.T) {
	const form, js = "application/x-www-form-urlencoded", "application/json"
	saw := ""
	h := safeHeaders(cleanText(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		saw = string(b)
	})))
	for _, c := range []struct {
		method, path, kind, body string
		status                   int
	}{
		{"GET", "/v1/trips/a%00b", "", "", 400},
		{"GET", "/v1/trips/a%ffb", "", "", 400},
		{"GET", "/v1/events?limit=%00", "", "", 400},
		{"GET", "/v1/trips/ni%C3%B1o", "", "", 200},
		{"POST", "/v1/trips", js, `{"note":"\u0000"}`, 400},
		{"POST", "/v1/trips", js, `{"note":"a\\\\\u0000"}`, 400},
		{"POST", "/v1/trips", js, `{"note":"C:\\u0000"}`, 200}, // a backslash, then u0000
		{"POST", "/v1/trips", js, `{"note":"\u00e9 \u00001"}`, 400},
		{"POST", "/v1/trips", js, "{\"note\":\"\x00\"}", 400},
		{"POST", "/v1/trips", js, "{\"note\":\"\xff\"}", 400},
		{"POST", "/v1/trips", js, `{"note":"José, 100%00 & more; ok"}`, 200},
		{"POST", "/v1/trips", form, `{"note":"100%00 & more"}`, 200}, // curl says "form" unless told otherwise
		{"POST", "/a/x/trip/y/close", form, "words=a%00b", 400},
		{"POST", "/a/x/trip/y/close", form, "words=a%ffb", 400},
		{"POST", "/a/x/trip/y/close", form, "words=Jos%C3%A9+%5Cu0000", 200},
		{"POST", "/a/x/trip/y/close", form, "words=100%", 200},
		{"POST", "/v1/trips", js, strings.Repeat("x", 1<<20+1), 413},
	} {
		saw = ""
		r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		r.Header.Set("Content-Type", c.kind)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, r)
		if rw.Code != c.status {
			t.Errorf("%s %s %.60q: %d, want %d", c.method, c.path, c.body, rw.Code, c.status)
		}
		if c.status == 200 && saw != c.body {
			t.Errorf("%s %.60q: the page got %.60q", c.path, c.body, saw)
		}
	}
}
