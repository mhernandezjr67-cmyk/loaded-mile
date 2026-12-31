package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"loadedmile/facilities/internal/desk"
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
		{srv, "GET", "AAA/rides?from=2026-01-01&to=2026-12-31", "", "", 401, ""}, {srv, "GET", "AAA/rides?from=2026-01-01&to=2026-12-31", key, "", 200, `{"rides":[`}, {srv, "GET", "AAA/rides?from=x", key, "", 400, ""}, {srv, "GET", "AAA/rides?from=%00", key, "", 404, ""},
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

// The measured cost reaches the contract check: a price that was fine on the price list alone is refused.
func TestMeasuredCostArrives(t *testing.T) {
	x := open(t)
	const key = "a-made-up-key-for-this-test"
	srv := httptest.NewServer(Office(x.s, key))
	defer srv.Close()
	put := func(id, with, body string) int {
		t.Helper()
		q, _ := http.NewRequest("PUT", srv.URL+"/v1/agencies/"+id+"/cost", strings.NewReader(body))
		q.Header.Set("Authorization", "Bearer "+with)
		r, err := http.DefaultClient.Do(q)
		x.ok(err)
		r.Body.Close() //nolint:errcheck // only its number matters
		return r.StatusCode
	}
	ctx := context.Background()
	one, two := &desk.Who{ID: "a", Name: "A", May: map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}}, &desk.Who{ID: "b", Name: "B", May: map[string][]string{"*": {desk.Look, desk.Work, desk.Approve}}}
	x.ok(x.s.PutAgency(ctx, desk.Agency{ID: "CST", Name: "Cost EMS", Timezone: "America/Chicago", BilledThrough: "2025-12-31"}))
	id, err := x.s.Propose(ctx, one, "CST", desk.Contract{StartsOn: "2020-01-01", Terms: desk.Terms{LevelCents: map[string]int64{"A0428": 60000}, CostCents: map[string]int64{"A0428": 20000}, DueDays: 30}})
	x.ok(err)
	x.ok(x.s.DecideContract(ctx, two, "CST", id, true))
	x.ok(x.s.In(ctx, "CST", func(t *desk.Tx) error {
		_, err := t.Exec(ctx, "INSERT INTO facilities (agency_id, facility_id, version, name, kind, public_entity, monthly_board, address, email, contact) VALUES ('CST','F1',1,'Oak Hospital','hospital',false,false,'','','')")
		return err
	}))
	offer := func() error {
		_, err := x.s.Propose(ctx, one, "CST", desk.Contract{FacilityID: "F1", StartsOn: "2026-01-01", Terms: desk.Terms{LevelCents: map[string]int64{"A0428": 25000}, MileCents: 500, DueDays: 30}})
		return err
	}
	x.ok(offer())
	good := `{"agency_id":"CST","cost_cents":{"A0428":26000,"A0427":99000},"cost_mile_cents":400,"rides":{"A0428":50,"A0427":9},"months":["2026-10","2026-11"]}`
	for _, c := range []struct {
		id, key, body string
		want          int
	}{{"CST", "", good, 401}, {"OTHER", key, good, 400}, {"CST", key, "{", 400}, {"CST", key, `{"agency_id":"CST"}`, 400}, {"CST", key, strings.Replace(good, "A0428", "B0428", 1), 400}, {"CST", key, strings.Replace(good, "26000", "-1", 1), 400},
		{"CST", key, strings.Replace(good, "2026-11", "2026-13", 1), 400}, {"NONE", key, strings.Replace(good, "CST", "NONE", 1), 404}, {"CST", key, good, 200}, {"CST", key, good, 200}} {
		if got := put(c.id, c.key, c.body); got != c.want {
			t.Errorf("%s %.90s answers %d, should be %d", c.id, c.body, got, c.want)
		}
	}
	if err := offer(); err == nil || !strings.Contains(err.Error(), "$250.00 for basic life support, planned is less than the $260.00 it costs you") {
		t.Fatal(err)
	}
	m, err := x.s.Measured(ctx, one, "CST")
	x.ok(err)
	if len(m.CostCents) != 1 || len(m.Months) != 2 {
		t.Fatalf("nine trips were enough: %+v", m)
	}
}
