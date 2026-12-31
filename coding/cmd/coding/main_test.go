package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestService(t *testing.T) {
	h := handler()
	call := func(method, path, body string) (int, string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w.Code, w.Body.String()
	}
	chart, err := os.ReadFile("../../testdata/chart.json")
	if err != nil {
		t.Fatal(err)
	}
	ask, _ := json.Marshal(map[string]any{"chart": json.RawMessage(chart), "agency": map[string]any{"als_procedures": []string{"268400002"}}})
	for _, x := range []struct {
		method, path, body string
		status             int
		has                string
	}{
		{"GET", "/healthz", "", 200, `"ok":true`},
		{"POST", "/v1/propose", string(ask), 200, `"hcpcs":"A0427"`},
		{"POST", "/v1/propose", `{"chart":{}}`, 422, "not_a_chart"},
		{"POST", "/v1/propose", `{"chart":[1]}`, 422, "not_a_chart"},
		{"POST", "/v1/propose", `{"chrat":{}}`, 400, "bad_json"},
		{"POST", "/v1/check", `{"day":"2027-01-05","codes":["I21","R07.9","A0429","77030","R53.1","M62.81","GM"]}`, 200, `"never_together":[{"a":"R53.1","b":"M62.81"`},
		{"POST", "/v1/exact", `{"day":"2027-01-05","code":"M25.55","side":"left"}`, 200, `"code":"M25.552"`},
		{"GET", "/v1/search?day=2027-01-05&words=hip+fracture", "", 200, `S72`},
		{"GET", "/v1/search?day=x&words=hip", "", 400, "bad_question"},
		{"GET", "/v1/nothing", "", 404, "not_found"},
	} {
		if code, out := call(x.method, x.path, x.body); code != x.status || !strings.Contains(out, x.has) {
			t.Errorf("%s %s: %d %.300s", x.method, x.path, code, out)
		}
	}
}
