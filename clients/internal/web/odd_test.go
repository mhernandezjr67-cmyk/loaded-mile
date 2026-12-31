package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Values that no person types and every attacker does.
var odd = []string{"\x00", "a\x00b", "\xff\xfe", "\xed\xa0\x80", "9223372036854775807", "-9223372036854775808", "99999999999999999999999", "92233720368547758.07", "-1", "NaN", "1e308",
	"2026-02-31", "0000-00-00", "9999-12-31", "0001-01-01", "2026-13", "0000-01", "9999-12", "' OR 1=1 --", "%", "\u202egnp.exe", strings.Repeat("x", 70000)}

// No text makes a server error, in any address, question or field.
func TestOddText(t *testing.T) {
	x := open(t)
	fill(x, "AAA", "Alpha")
	c := x.login("m@x.example", "manager")
	good := url.Values{"trip_id": {"aaa-t1"}, "run_id": {"aaa-r1"}, "kind": {"pcs"}, "why": {"It is needed for this"}, "note": {"A note"}, "do": {"accept"}, "code": {"cancelled"}, "reason": {"Cancelled on the way"},
		"from": {"2026-03-01"}, "starts": {"2026-05"}, "amount": {"5"}, "date": {"2026-03-09"}, "reference": {"R1"}, "days": {"7"}, "due_days": {"30"}, "minimum": {"100"}, "money_goes_to": {"agency"},
		"type_medicare": {"percent"}, "amount_medicare": {"6"}, "q": {"a"}, "status": {"sent"}, "show": {"all"}, "to": {"2026-03-31"}, "page": {"1"}, "limit": {"5"}, "done": {"sent"}}
	tried := 0
	see := func(r *http.Response, err error, what, field, v string) {
		x.ok(err)
		tried++
		if code, _ := x.read(r); code >= 500 {
			if len(v) > 30 {
				v = v[:30] + "..."
			}
			t.Errorf("%s with %s=%q answers %d", what, field, v, code)
		}
	}
	for _, p := range []string{"clients", "a/AAA/", "a/AAA/trips", "a/AAA/trips/{id}", "a/AAA/papers", "a/AAA/papers/{id}", "a/AAA/files/{id}", "a/AAA/runs", "a/AAA/statements", "a/AAA/statements/{id}", "a/AAA/statements/{id}/csv",
		"a/AAA/invoices", "a/AAA/invoices/{id}", "a/AAA/contracts", "a/AAA/log", "a/{id}/trips", "a/{id}/log", "v1/events"} {
		for _, v := range odd {
			if strings.Contains(p, "{id}") {
				if len(v) < 1000 {
					r, err := c.Get(x.url + "/" + strings.Replace(p, "{id}", url.PathEscape(v), 1))
					see(r, err, "GET "+p, "id", v)
				}
				continue
			}
			for f := range good {
				q, _ := http.NewRequest("GET", x.url+"/"+p+"?"+url.Values{f: {v}}.Encode(), nil)
				q.Header.Set("Authorization", "Bearer "+x.keys["AAA"])
				r, err := c.Do(q)
				see(r, err, "GET "+p, f, v)
			}
		}
	}
	for _, p := range []string{"signin", "a/AAA/papers", "a/AAA/papers/aaa-q1/send", "a/AAA/papers/aaa-q1/decide", "a/AAA/runs/aaa-r1", "a/AAA/invoices/1001", "a/AAA/contracts", "a/AAA/contracts/1",
		"a/AAA/papers/{id}/send", "a/AAA/papers/{id}/decide", "a/AAA/runs/{id}", "a/AAA/invoices/{id}", "a/AAA/contracts/{id}"} {
		for _, v := range odd {
			if strings.Contains(p, "{id}") {
				if len(v) < 1000 {
					r, err := c.PostForm(x.url+"/"+strings.Replace(p, "{id}", url.PathEscape(v), 1), good)
					see(r, err, "POST "+p, "id", v)
				}
				continue
			}
			fields := good
			if p == "signin" {
				fields = url.Values{"email": {"a@x.example"}, "password": {"p"}, "code": {"123456"}}
			}
			for f := range fields {
				form := url.Values{}
				for k, l := range fields {
					form[k] = l
				}
				form[f] = []string{v}
				r, err := c.PostForm(x.url+"/"+p, form)
				see(r, err, "POST "+p, f, v)
			}
		}
	}
	for _, body := range []string{`{"message_id":"m\u0000","agency_id":"AAA"}`, `{"message_id":"m9","agency_id":"AAA","trips":[{"trip_id":"t\ud800","version":1,"service_date":"2026-02-31"}]}`, "{\"message_id\":\"\xff\",\"agency_id\":\"AAA\"}",
		`{"message_id":"m8","agency_id":"AAA","entries":[{"entry_id":"e","trip_id":"aaa-t1","date":"9999-99-99","kind":"charge","cents":9223372036854775807}]}`,
		`{"message_id":"m7","agency_id":"AAA","entries":[{"entry_id":"e","trip_id":"aaa-t1","date":"2026-03-01","kind":"charge","payer_kind":"medicare","payer":"Medicare","cents":9223372036854775807}]}`,
		`[]`, `null`, `{}`, `{"trips":null}`, strings.Repeat("[", 100000), `{"message_id":1e999}`} {
		for _, m := range [][2]string{{"POST", "/v1/feed"}, {"POST", "/v1/events/%00/ack"}, {"POST", "/v1/events/%ff/ack"}} {
			if code, _ := x.api(m[0], m[1], x.keys["AAA"], body); code >= 500 {
				t.Errorf("%s %s with %.80q answers %d", m[0], m[1], body, code)
			}
		}
	}
	for _, k := range []string{"%00", "\xff", strings.Repeat("k", 5000)} {
		if code, _ := x.api("GET", "/v1/events", k, ""); code != 401 {
			t.Errorf("the key %.20q answers %d", k, code)
		}
	}
	t.Logf("%d requests", tried)
}
