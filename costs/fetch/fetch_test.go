package fetch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/costs/calc"
	"loadedmile/costs/desk"
	"loadedmile/costs/scratch"
)

var ctx = context.Background()

type parts struct {
	*testing.T
	say  map[string]string // what each address answers; missing is 404
	down bool
	url  string
}

func (p *parts) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	if p.down {
		http.Error(w, "busy", 503)
		return
	}
	_, pass, _ := q.BasicAuth()
	want := map[string]bool{"/d": pass == "dk", "/h": pass == "hk", "/f": pass == "fk", "/x": q.Header.Get("Authorization") == "Bearer xk"}[q.URL.Path[:2]]
	if !want {
		p.Errorf("%s comes with the wrong key", q.URL.Path)
	}
	if v, ok := p.say[q.URL.Path]; ok {
		fmt.Fprint(w, v) //nolint:errcheck // a test
		return
	}
	http.NotFound(w, q)
}

func open(t *testing.T) (*parts, *From, *desk.Service) {
	t.Helper()
	dsn := scratch.DB(t)
	if err := desk.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	s, err := desk.Open(ctx, dsn, func() time.Time { return time.Date(2026, 12, 3, 18, 0, 0, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.DB.Close)
	p := &parts{T: t, say: map[string]string{}}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	p.url = srv.URL
	f := &From{S: s, Dispatch: &Part{URL: srv.URL + "/d", Key: "dk"}, Hours: &Part{URL: srv.URL + "/h", Key: "hk"}, Fleet: &Part{URL: srv.URL + "/f/", Key: "fk"}, Facilities: &Part{URL: srv.URL + "/x", Key: "xk", Bearer: true}, Back: 40 * 24 * time.Hour}
	p.say["/d/api/agencies"] = `{"agencies":[{"agency_id":"BAY","name":"Bayline","timezone":"America/Denver","autopilot":true}]}`
	p.say["/d/api/agencies/BAY/shifts"] = `{"agency_id":"BAY","shifts":[
		{"shift_id":"S1","vehicle_level":"ALS","service_date":"2026-11-02","start_at":"2026-11-02T07:00:00-07:00","end_at":"2026-11-02T19:00:00-07:00","status":"ready","held_for":""},
		{"shift_id":"S2","vehicle_level":"BLS","service_date":"2026-11-02","start_at":"2026-11-02T07:00:00-07:00","end_at":"2026-11-02T17:00:00-07:00","status":"dropped","held_for":""},
		{"shift_id":"S3","vehicle_level":"BLS","service_date":"2026-11-07","start_at":"2026-11-07T07:00:00-07:00","end_at":"2026-11-07T11:00:00-07:00","status":"ready","held_for":"Rodeo"},
		{"shift_id":"S0","vehicle_level":"BLS","service_date":"2026-10-30","start_at":"2026-10-30T07:00:00-06:00","end_at":"2026-10-30T11:00:00-06:00","status":"ready","held_for":""},
		{"shift_id":"S9","vehicle_level":"BLS","service_date":"2026-12-03","start_at":"2026-12-03T07:00:00-07:00","end_at":"2026-12-03T19:00:00-07:00","status":"ready","held_for":""}]}`
	p.say["/d/api/agencies/BAY/billing"] = `{"trips":[
		{"trip_id":"T1","service_date":"2026-11-02","priority":"scheduled","level":"BLS","payer_name":"Medicare","shift_id":"S1","quote_cents":60000,"miles_estimated_tenths":144,"miles_loaded_tenths":151,"status":"completed","enroute_at":"2026-11-02T08:00:00-07:00","completed_at":"2026-11-02T09:10:00-07:00","cancelled_at":null},
		{"trip_id":"T2","service_date":"2026-11-02","priority":"emergency","level":"ALS","payer_name":null,"shift_id":"S1","quote_cents":0,"miles_estimated_tenths":30,"miles_loaded_tenths":null,"status":"completed","enroute_at":"2026-11-02T10:00:00-07:00","completed_at":"2026-11-02T11:00:00-07:00","cancelled_at":null},
		{"trip_id":"T3","service_date":"2026-11-02","priority":"urgent","level":"ALS","payer_name":"X","shift_id":"S1","quote_cents":5,"miles_estimated_tenths":30,"miles_loaded_tenths":null,"status":"cancelled","enroute_at":"2026-11-02T12:00:00-07:00","completed_at":null,"cancelled_at":"2026-11-02T12:20:00-07:00"},
		{"trip_id":"T4","service_date":"2026-11-02","priority":"scheduled","level":"BLS","payer_name":"X","shift_id":null,"quote_cents":5,"miles_estimated_tenths":30,"miles_loaded_tenths":null,"status":"cancelled","enroute_at":null,"completed_at":null,"cancelled_at":"2026-11-01T12:20:00-07:00"},
		{"trip_id":"T5","service_date":"2026-12-03","priority":"scheduled","level":"CCT","payer_name":"X","shift_id":"S9","quote_cents":5,"miles_estimated_tenths":30,"miles_loaded_tenths":null,"status":"enroute","enroute_at":"2026-12-03T12:00:00-07:00","completed_at":null,"cancelled_at":null}]}`
	p.say["/x/v1/agencies/BAY/rides"] = `{"rides":[{"trip_id":"T1","facility":"Oak Hospital","cents":45000,"paid_cents":20000,"open_cents":25000}]}`
	p.say["/h/api/agencies/BAY/periods"] = `{"periods":[{"start_date":"2026-11-22","end_date":"2026-12-05","approved_by":null,"cents":null,"ended":false},{"start_date":"2026-11-08","end_date":"2026-11-21","approved_by":"HR","cents":140000,"ended":true},{"start_date":"2026-10-25","end_date":"2026-11-07","approved_by":"HR","cents":100001,"ended":true}]}`
	p.say["/f/api/agencies/BAY/costs"] = `{"total":{"kinds":{"fuel":1000,"repair":200,"tires":30,"other":4},"cents":1234,"supplies_cents":500}}`
	return p, f, s
}

func TestReads(t *testing.T) {
	p, f, s := open(t)
	boss := &desk.Who{ID: "m", Name: "M", Agencies: []string{"BAY"}}
	look := func() *desk.Month {
		t.Helper()
		m, _, err := s.Of(ctx, boss, "BAY", "2026-11")
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	for range 2 { // the same again changes nothing
		if err := f.All(ctx); err != nil {
			t.Fatal(err)
		}
		a, err := s.Agency(ctx, "BAY")
		if err != nil || a.Timezone != "America/Denver" {
			t.Fatal(a, err)
		}
		m := look()
		c := m.In.Calls
		if len(c) != 3 || m.In.Duty["ALS"] != 720 || m.In.Duty["BLS"] != 0 || m.In.Duty["Events"] != 240 {
			t.Fatalf("%+v %+v", c, m.In.Duty)
		}
		if c[0] != (calc.Call{ID: "T1", Pool: "ALS", Level: "A0428", Minutes: 70, Miles: 151, Payer: "The facility", Contract: "Oak Hospital", Charge: 45000, Paid: 20000, Open: 25000}) ||
			c[1] != (calc.Call{ID: "T2", Pool: "ALS", Level: "A0427", Minutes: 60, Miles: 30, Charge: 1, Open: 1}) || c[2] != (calc.Call{ID: "T3", Pool: "ALS", Minutes: 20}) {
			t.Fatalf("%+v", c)
		}
		// 7 of 14 days of the first period are in November: 100001 is cut 50000 and 50001.
		sum := map[string]int64{}
		for _, l := range m.In.Lines {
			sum[l.Kind] += l.Cents
		}
		if fmt.Sprint(sum) != "map[crew_pay:190001 fuel:1000 medical_supplies:500 other:4 repairs:230]" {
			t.Fatal(sum)
		}
		if q := m.Questions[len(m.Questions)-1]; q.Text != "Pay is here only up to November 21. The next pay period is not approved yet." {
			t.Fatal(q)
		}
		var versions int64
		if err := s.In(ctx, "BAY", func(t *desk.Tx) error {
			return t.QueryRow(ctx, "SELECT (SELECT sum(version) FROM trips) + (SELECT sum(version) FROM duties) + (SELECT sum(version) FROM lines)").Scan(&versions)
		}); err != nil {
			t.Fatal(err)
		}
		// 3 trips, 3 duties, and for October to December 4 lines of the fleet each, and 3 of pay.
		if versions != 3+3+3*4+3 {
			t.Fatal(versions)
		}
	}
	// Somebody corrects a time, the trip that never was goes, and the fuel was typed wrong.
	p.say["/d/api/agencies/BAY/billing"] = strings.Replace(strings.Replace(p.say["/d/api/agencies/BAY/billing"], "2026-11-02T11:00:00", "2026-11-02T11:30:00", 1), `"enroute_at":"2026-11-02T12:00:00-07:00"`, `"enroute_at":null`, 1)
	p.say["/f/api/agencies/BAY/costs"] = `{"total":{"kinds":{"repair":200},"supplies_cents":500}}`
	if err := f.All(ctx); err != nil {
		t.Fatal(err)
	}
	m := look()
	if len(m.In.Calls) != 2 || m.In.Calls[1].Minutes != 90 || len(m.Part) != 5-1 {
		t.Fatalf("%+v %+v", m.In.Calls, m.Part)
	}
	// While a part is away, what it said stays, and the page knows.
	p.down = true
	if err := f.All(ctx); err == nil {
		t.Fatal("nobody noticed")
	}
	if m = look(); len(m.In.Calls) != 2 {
		t.Fatal("calls are gone")
	}
	l, err := s.Sources(ctx, "BAY")
	if err != nil || len(l) != 3+1 {
		t.Fatalf("%+v %v", l, err)
	}
	for _, x := range l {
		if !strings.Contains(x.Trouble, "503") && x.Name != "dispatch" {
			t.Errorf("%+v", x)
		}
	}
	// A part that does not know the agency is no trouble.
	p.down = false
	delete(p.say, "/h/api/agencies/BAY/periods")
	delete(p.say, "/x/v1/agencies/BAY/rides")
	if err := f.All(ctx); err != nil {
		t.Fatal(err)
	}
}

// The books of a season that app played, trip by trip: what was charged is what came in, what was let go and what is open.
func TestBooks(t *testing.T) {
	at := os.Getenv("APP_PROVED_URL")
	if at == "" {
		t.Skip("set APP_PROVED_URL to a database that app prove left behind")
	}
	c, err := pgx.Connect(ctx, at)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx) //nolint:errcheck // the test is over
	setup := filepath.Join(t.TempDir(), "setup.json")
	if err := os.WriteFile(setup, []byte(`{"agencies":[{"agency_id":"BAY","payers":[{"payer_id":"MCR","name":"Medicare Part B"}]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f, n, medicare := &From{App: at, Setup: setup}, 0, 0
	rows, _ := c.Query(ctx, "SELECT DISTINCT agency_id FROM app.trips")
	agencies, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agencies {
		got, err := f.money(ctx, a, "2000-01-01", "2199-12-31")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Exec(ctx, "SELECT set_config('app.agency_id', $1, false)", a); err != nil {
			t.Fatal(err)
		}
		rows, err := c.Query(ctx, "SELECT trip_id, json_object_agg(account, cents) FROM (SELECT trip_id, account, sum(cents) AS cents FROM app.entries WHERE agency_id=$1 AND trip_id<>'' GROUP BY 1, 2) x GROUP BY 1", a)
		if err != nil {
			t.Fatal(err)
		}
		var id string
		var raw []byte
		if _, err := pgx.ForEachRow(rows, []any{&id, &raw}, func() error {
			b := map[string]int64{}
			if err := json.Unmarshal(raw, &b); err != nil {
				return err
			}
			m := got[id]
			let := b["contractual"] + b["written_off"] + b["collections"]
			if m.charge != -b["charges"] || m.charge-m.paid-let != b["owed"] || m.open != max(0, b["owed"]) || !m.known {
				return fmt.Errorf("%s: %+v from %v", id, m, b)
			}
			n++
			if m.payer == "Medicare Part B" {
				medicare++
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d trips with money at %d agencies, %d of them Medicare's", n, len(agencies), medicare)
}
