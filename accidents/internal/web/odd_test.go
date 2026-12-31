package web

import (
	"net/url"
	"slices"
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
	cid, lien, offer := fill(x, "AAA", "Alpha")
	good := url.Values{"field": {"liable"}, "value": {"yes"}, "name": {"Other Side"}, "claim": {"C-9"}, "address": {"PO Box 1"}, "phone": {"555"}, "pip": {"no"}, "medpay": {"yes"}, "accepted": {"yes"}, "other_name": {"Dana"}, "why": {"The record says so"},
		"do": {"told"}, "on": {"2026-03-10"}, "filed": {"2026-03-10"}, "heard": {"2026-03-10"}, "number": {"I-2"}, "from": {"Other Side"}, "amount": {"5"}, "rest": {"forgive"}}
	tried := 0
	see := func(method, p, field, v string, form url.Values) {
		path, query, _ := strings.Cut(p, "?")
		code, _, _ := x.do("u", method, "/"+path+"?"+query, owner, form, nil)
		if tried++; code >= 500 {
			t.Errorf("%s %s with %s=%.30q answers %d", method, path, field, v, code)
		}
	}
	for _, p := range []string{"", "a/AAA/", "a/AAA/cases", "a/AAA/cases/{id}", "a/AAA/trips/{id}", "a/AAA/liens/{id}", "a/AAA/log", "a/{id}/cases"} {
		for _, v := range odd {
			if strings.Contains(p, "{id}") {
				if len(v) < 1000 {
					see("GET", strings.Replace(p, "{id}", url.PathEscape(v), 1), "id", v, nil)
				}
				continue
			}
			for _, f := range []string{"q", "state", "done"} {
				see("GET", p+"?"+url.Values{f: {v}}.Encode(), f, v, nil)
			}
		}
	}
	for _, p := range []string{"a/AAA/trips/aaa-t2", "a/AAA/cases/" + cid + "/offers", "a/AAA/liens/" + lien, "a/AAA/offers/" + offer, "a/AAA/trips/{id}", "a/AAA/cases/{id}/offers", "a/AAA/liens/{id}", "a/AAA/offers/{id}"} {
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
					form[k] = slices.Clone(l)
				}
				form[f] = []string{v}
				for _, k := range []string{"liable", "date", "time", "county", "fault", v} { // each kind of question
					if len(k) < 100 {
						form.Set("field", k)
					}
					if f == "value" || f == "field" || k == "liable" {
						see("POST", p, f, v, form)
					}
				}
			}
		}
	}
	n := 0
	trip := func(more string) string {
		n++
		return `{"message_id":"o` + strconv.Itoa(n) + `","agency_id":"AAA","trips":[{"trip_id":"t9","version":` + strconv.Itoa(n) + `,"patient_id":"p9",` + more + `}]}`
	}
	bill := `"bill":{"service_date":"2026-02-02","health":{"kind":"none"},"charge_cents":5,"open_cents":5}`
	for _, body := range []string{`{"message_id":"m\u0000","agency_id":"AAA"}`, "{\"message_id\":\"\xff\",\"agency_id\":\"AAA\"}", trip(`"patient":"\u0000",` + bill), trip(`"patient":"\ud800","clues":{"call":"injury"},` + bill), trip(`"birth_date":"0001-01-01","clues":{"call":"fall"},` + bill), trip(`"birth_date":"9999-12-31","clues":{"call":"fall"},` + bill),
		trip(`"clues":{"codes":["\u0000","é","Y","V\ud800","S06"],"call":"fall"},` + bill), trip(`"accident":{"date":"9999-12-31","happened":"yes"},` + bill), trip(`"accident":{"date":"2000-01-01","happened":"yes","settled_on":"9999-12-31"},` + bill),
		trip(`"bill":{"service_date":"9999-12-31","health":{"kind":"medicare"},"charge_cents":5,"open_cents":5}`), trip(`"bill":{"service_date":"2026-02-02","health":{"kind":"medicare"},"charge_cents":9223372036854775807,"open_cents":9223372036854775807}`),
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
