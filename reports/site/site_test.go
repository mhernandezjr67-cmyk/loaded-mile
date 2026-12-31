package site

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"loadedmile/reports/door"
	"loadedmile/reports/facts"
	"loadedmile/reports/sums"
)

func TestTheSite(t *testing.T) {
	d := func(s string) facts.Day { x, _ := facts.Date(s); return x }
	set := &facts.Setup{}
	for _, id := range []string{"A", "B"} {
		set.Agencies = append(set.Agencies, struct {
			AgencyID string `json:"agency_id"`
			Timezone string `json:"timezone"`
			Billing  struct {
				Name string `json:"name"`
			} `json:"billing"`
			Payers []facts.PayerInfo `json:"payers"`
		}{AgencyID: id})
	}
	s := &Site{Set: set, have: map[string]*facts.Agency{"A": {AgencyID: "A", Name: "A EMS", Read: d("2026-07-10"), Payers: []facts.PayerInfo{{PayerID: "MCR", Name: "=HYPERLINK(1)"}}, Trips: []facts.Trip{
		{TripID: "T1", Service: d("2026-07-01"), Level: "A0429", Payers: []string{"MCR"}, Chart: d("2026-07-01"), Charged: d("2026-07-01"), Money: []facts.Money{{Day: d("2026-07-01"), Kind: facts.Charge, Cents: 123456}}}}}}}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	get := func(path, host string) (int, string) {
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		if host != "" {
			req.Host = host
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	for _, c := range []struct {
		path, host string
		want       int
		has        string
	}{
		{"/", "", 200, "Reports"},
		{"/healthz", "", 200, "ok"},
		{"/healthz", "evil.example", 403, ""},
		{"/v1/agencies", "", 200, "A EMS"},
		{"/v1/report?agency_id=A", "", 200, `"cents":123456`},
		{"/v1/report?agency_id=A&as_of=2026-06-30&from=2026-01-01", "", 200, `"rides":0`},
		{"/v1/report?agency_id=B", "", 404, ""},
		{"/v1/report", "", 403, ""},
		{"/v1/report?agency_id=A&as_of=2027-01-01", "", 400, "2026-07-10"},
		{"/v1/report?agency_id=A&from=yesterday", "", 400, "bad_date"},
		{"/v1/report?agency_id=A&from=2026-07-09&to=2026-07-01", "", 400, "bad_dates"},
		{"/v1/trips?agency_id=A&cell=open", "", 200, `"all":1`},
		{"/v1/trips?agency_id=A&cell=nonsense", "", 200, `"all":0`},
		{"/v1/trips?agency_id=A&cell=open&as=csv", "", 200, "'=HYPERLINK(1)"},
		{"/v1/months.csv?agency_id=A", "", 200, "2026-07,1,1234.56"},
		{"/v1/report.pdf?agency_id=A", "", 200, "%PDF-"},
	} {
		if got, body := get(c.path, c.host); got != c.want || !strings.Contains(body, c.has) {
			t.Errorf("%s: %d %.300s, want %d with %q", c.path, got, body, c.want, c.has)
		}
	}
	// Behind the sign-in, nobody gets in without a pass.
	t.Setenv("LM_ACCESS_KEYS", t.TempDir()+"/none.txt")
	s.Door = door.FromEnv("reports", "LM_REPORTS_KEY")
	locked := httptest.NewServer(s.Handler())
	defer locked.Close()
	if resp, err := http.Get(locked.URL + "/v1/report?agency_id=A"); err != nil || resp.StatusCode != 401 {
		t.Error(resp, err)
	}
	for in, want := range map[int64]string{0: "$0.00", 5: "$0.05", 99999: "$999.99", 100000: "$1,000.00", -123456789: "-$1,234,567.89"} {
		if got := money(in); got != want {
			t.Errorf("%d: %s", in, got)
		}
	}
	if _, err := Paper(sums.Make(&facts.Agency{Name: "Empty", Read: d("2026-07-10")}, sums.Filter{AsOf: d("2026-07-10"), From: 1, To: d("2026-07-10")}), d("2026-07-10").Time()); err != nil {
		t.Error("a report without trips:", err)
	}
	r := sums.Make(&facts.Agency{Name: "Empty", Read: d("2026-07-10")}, sums.Filter{AsOf: d("2026-07-10"), From: 1, To: d("2026-07-10")})
	if Late(r) != "The books end on this day." {
		t.Error(Late(r))
	}
	if r.Filter.AsOf = d("2026-07-09"); !strings.Contains(Late(r), "up to 2026-07-10") || !strings.Contains(Late(r), "after 2026-07-09") {
		t.Error(Late(r))
	}
}
