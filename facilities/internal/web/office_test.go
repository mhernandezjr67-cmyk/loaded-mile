package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// One program with the key may start an agency or correct it. Nobody else.
func TestOffice(t *testing.T) {
	x := open(t)
	const key = "a-made-up-key-for-this-test"
	ask := func(server *httptest.Server, method, id, with, body string) (int, string) {
		t.Helper()
		q, _ := http.NewRequest(method, server.URL+"/v1/agencies/"+id, strings.NewReader(body))
		q.Header.Set("Authorization", "Bearer "+with)
		r, err := http.DefaultClient.Do(q)
		x.ok(err)
		defer r.Body.Close() //nolint:errcheck // read
		b := make([]byte, 4096)
		n, _ := r.Body.Read(b)
		return r.StatusCode, string(b[:n])
	}
	srv := httptest.NewServer(Office(x.s, key))
	defer srv.Close()
	shut := httptest.NewServer(Office(x.s, "short"))
	defer shut.Close()
	first, second := `{"agency_id":"NEW","name":"New EMS","timezone":"America/Chicago","billed_through":"2026-02-28"}`, `{"agency_id":"NEW","name":"Renamed EMS","timezone":"America/Denver","remit_to":"PO Box 1","billed_through":"2020-01-31"}`
	for _, c := range []struct {
		srv                   *httptest.Server
		method, id, key, body string
		want                  int
		has                   string
	}{
		{shut, "PUT", "NEW", "short", first, 401, ""}, {srv, "PUT", "NEW", "", first, 401, ""}, {srv, "GET", "AAA", x.keys["AAA"], "", 401, ""},
		{srv, "GET", "NEW", key, "", 404, ""}, {srv, "GET", "%00", key, "", 404, ""},
		{srv, "PUT", "OTHER", key, first, 400, ""}, {srv, "PUT", "NEW", key, `{"agency_id":"NEW","nme":"x"}`, 400, ""}, {srv, "PUT", "NEW", key, `{"agency_id":"NEW"}`, 400, ""},
		{srv, "PUT", "NEW", key, first, 200, "New EMS"}, {srv, "PUT", "NEW", key, first, 200, "New EMS"},
		{srv, "PUT", "NEW", key, second, 200, "Renamed EMS"}, {srv, "GET", "NEW", key, "", 200, `"billed_through":"2026-02-28"`},
		{srv, "PUT", "NEW", key, strings.Replace(second, "America/Denver", "Mars/Base", 1), 400, "time zone"},
	} {
		if code, out := ask(c.srv, c.method, c.id, c.key, c.body); code != c.want || !strings.Contains(out, c.has) {
			t.Errorf("%s %s %s answers %d %s, should be %d with %q", c.method, c.id, c.body, code, out, c.want, c.has)
		}
	}
}
