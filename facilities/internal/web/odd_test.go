package web

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// Values that no person types and every attacker does.
var odd = []string{"\x00", "a\x00b", "\xff\xfe", "\xed\xa0\x80", "9223372036854775807", "-9223372036854775808", "99999999999999999999999", "92233720368547758.07", "-1", "NaN", "1e308",
	"2026-02-31", "0000-00-00", "9999-12-31", "0001-01-01", "2026-13", "0000-01", "9999-12", "' OR 1=1 --", "%", "\u202egnp.exe", strings.Repeat("x", 70000)}

// No text makes a server error, in any address, question or field.
func TestOddText(t *testing.T) {
	x := open(t)
	inv, charge, contract := fill(x, "AAA", "Alpha")
	good := url.Values{"field": {"purpose"}, "value": {"dialysis"}, "says": {"yes"}, "document": {"D-1"}, "kind": {"hospice"}, "facility": {"aaa-n1"}, "from": {"2026-02-01"}, "to": {"2026-02-20"}, "why": {"The record says so"}, "amount": {"5"}, "date": {"2026-04-01"},
		"reference": {"R1"}, "do": {"release"}, "reason": {"wrong_level"}, "invoice": {inv}, "starts": {"2026-06-01"}, "ends": {"2026-12-31"}, "price_A0428": {"900"}, "cost_A0428": {"400"}, "mile": {"20"}, "cost_mile": {"8"}, "due_days": {"30"}, "interest": {"12"},
		"signed_by": {"Ana Ruiz"}, "signed_on": {"2026-03-01"}, "lawyer": {"L. Stone"}, "lawyer_on": {"2026-03-02"}, "lawyer_note": {"Read"}, "id": {"1"}, "q": {"a"}, "state": {"all"}, "limit": {"5"}, "done": {"sent"}}
	tried := 0
	see := func(method, p, field, v string, form url.Values) {
		path, query, _ := strings.Cut(p, "?")
		code, _, _ := x.do("u", method, "/"+path+"?"+query, owner, form, nil)
		if tried++; code >= 500 {
			t.Errorf("%s %s with %s=%.30q answers %d", method, path, field, v, code)
		}
	}
	for _, p := range []string{"", "a/AAA/", "a/AAA/trips", "a/AAA/trips/{id}", "a/AAA/facilities", "a/AAA/facilities/{id}", "a/AAA/facilities/{id}/contract", "a/AAA/invoices/{id}", "a/AAA/invoices/{id}/csv", "a/AAA/prices", "a/AAA/log", "a/{id}/trips"} {
		for _, v := range odd {
			if strings.Contains(p, "{id}") {
				if len(v) < 1000 {
					see("GET", strings.Replace(p, "{id}", url.PathEscape(v), 1), "id", v, nil)
				}
				continue
			}
			for _, f := range []string{"q", "state", "limit", "done"} {
				see("GET", p+"?"+url.Values{f: {v}}.Encode(), f, v, nil)
			}
		}
	}
	for _, p := range []string{"a/AAA/trips/aaa-t2", "a/AAA/facilities/aaa-n1/payments", "a/AAA/invoices/" + inv, "a/AAA/charges/" + charge, "a/AAA/contracts", "a/AAA/contracts/" + contract, "a/AAA/credits/crd_x", "a/AAA/payments/pay_x",
		"a/AAA/trips/{id}", "a/AAA/facilities/{id}/payments", "a/AAA/invoices/{id}", "a/AAA/charges/{id}", "a/AAA/contracts/{id}", "a/AAA/credits/{id}", "a/AAA/payments/{id}"} {
		for _, v := range odd {
			if strings.Contains(p, "{id}") {
				if len(v) < 1000 {
					see("POST", strings.Replace(p, "{id}", url.PathEscape(v), 1), "id", v, good)
				}
				continue
			}
			for f := range good {
				form := url.Values{}
				for k, l := range good {
					form[k] = l
				}
				form[f] = []string{v}
				see("POST", p, f, v, form)
			}
		}
	}
	trip := func(more string) string {
		return `{"message_id":"m` + strconv.Itoa(len(more)) + `","agency_id":"AAA","trips":[{"trip_id":"t9","version":1,"patient":"A","level":"A0428",` + more + `}]}`
	}
	for _, body := range []string{`{"message_id":"m\u0000","agency_id":"AAA"}`, "{\"message_id\":\"\xff\",\"agency_id\":\"AAA\"}", trip(`"miles_tenths":9223372036854775807,"facts":{"service_date":"2026-02-02"}`), trip(`"miles_tenths":-5,"facts":{"service_date":"2026-02-02"}`),
		trip(`"facts":{"service_date":"2026-02-31"}`), trip(`"facts":{"service_date":"9999-12-31"}`), trip(`"facts":{"service_date":"2026-02-02","purpose":"\u0000"}`), trip(`"facts":{"service_date":"2026-02-02","stays":[{"kind":"\u0000","from":"x"}]}`),
		`[]`, `null`, `{}`, `{"trips":null}`, strings.Repeat("[", 100000), `{"message_id":1e999}`} {
		for _, p := range []string{"/v1/feed", "/v1/decide", "/v1/events/%00/ack", "/v1/events/%ff/ack"} {
			if code, _ := x.api("POST", p, x.keys["AAA"], body); code >= 500 {
				t.Errorf("POST %s with %.120q answers %d", p, body, code)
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
