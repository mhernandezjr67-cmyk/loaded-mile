package server_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/fleet/sample"
	"loadedmile/fleet/server"
)

func open(t *testing.T) *server.Server {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := pgxpool.New(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if _, err := db.Exec(t.Context(), `DROP SCHEMA IF EXISTS fleet CASCADE`); err != nil {
		t.Fatal(err)
	}
	s, err := server.New(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	s.Log = t.Logf
	s.Zone, err = time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Files(fstest.MapFS{"index.html": {Data: []byte("<p>")}}); err != nil {
		t.Fatal(err)
	}
	return s
}

// Four months at a made-up agency, and then the books are added up from nothing.
func TestFourMonths(t *testing.T) {
	s := open(t)
	now := time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC) // the clocks change on the way
	s.Now = func() time.Time { return now }
	ctx := context.Background()
	began := time.Now()
	c, err := sample.Fill(ctx, s, 120, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v in %s", c, time.Since(began).Round(time.Millisecond))
	if c.Trips < 1000 || c.Faults < 10 || c.Jobs < 10 || c.Orders < 5 || c.Corrected == 0 {
		t.Fatalf("too little happened: %+v", c)
	}
	for name, q := range map[string]string{
		"stock is the sum of its moves": `SELECT count(*) FROM (
			SELECT place, lot_id, sum(n) AS n FROM (SELECT to_place AS place, lot_id, n FROM fleet.moves WHERE to_place IS NOT NULL AND lot_id IS NOT NULL UNION ALL SELECT from_place, lot_id, -n FROM fleet.moves WHERE from_place IS NOT NULL AND lot_id IS NOT NULL) m GROUP BY 1,2 HAVING sum(n)<>0) m
			FULL JOIN fleet.stock s ON s.place_id=m.place AND s.lot_id=m.lot_id WHERE m.n IS DISTINCT FROM s.n`,
		"each trip's uses are its moves": `SELECT count(*) FROM (SELECT trip_id, item_id, sum(CASE WHEN to_place IS NOT NULL THEN -n ELSE n END) AS n FROM fleet.moves WHERE trip_id<>'' GROUP BY 1,2 HAVING sum(CASE WHEN to_place IS NOT NULL THEN -n ELSE n END)<>0) m
			FULL JOIN fleet.uses u USING (trip_id, item_id) WHERE m.n IS DISTINCT FROM u.n`,
		"nothing left a place before it came":               `SELECT count(*) FROM (SELECT sum(CASE WHEN to_place=p THEN n ELSE -n END) OVER (PARTITION BY p, lot_id ORDER BY move_id) AS still FROM fleet.moves CROSS JOIN LATERAL (VALUES (from_place),(to_place)) v(p) WHERE p IS NOT NULL AND lot_id IS NOT NULL) x WHERE still<0`,
		"an unsafe vehicle is not on the road for two days": `SELECT count(*) FROM fleet.vehicles v JOIN fleet.faults f USING (vehicle_id) WHERE v.status='in_service' AND f.status='open' AND f.must AND f.first_at<timestamptz '2026-11-20 15:00Z'-interval '3 days'`,
		"a finished job closed what it named":               `SELECT count(*) FROM fleet.work w JOIN fleet.faults f USING (work_id) WHERE (w.status='done')<>(f.status='fixed')`,
		"repairs cost what the jobs say":                    `SELECT count(*) FROM fleet.work w LEFT JOIN fleet.costs c USING (work_id) WHERE w.status='done' AND w.parts_cents+w.labor_cents<>coalesce(c.cents,0)`,
		"a slipped finger moved no odometer":                `SELECT count(*) FROM fleet.vehicles v WHERE odometer_tenths>start_tenths+300000 OR odometer_tenths<>(SELECT max(odometer_tenths) FROM fleet.readings r WHERE r.vehicle_id=v.vehicle_id AND doubt='')`,
	} {
		var n int
		if err := s.DB.QueryRow(ctx, q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if n != 0 {
			t.Errorf("%s: %d do not fit", name, n)
		}
	}
	var doubts, unbooked int
	if err := s.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM fleet.readings WHERE doubt<>''), (SELECT count(*) FROM fleet.moves WHERE why='not_on_books')`).Scan(&doubts, &unbooked); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d readings in doubt, %d uses not on the books", doubts, unbooked)
	if doubts == 0 {
		t.Error("no slipped finger was tried")
	}

	// The books cannot be changed, only added to.
	for _, q := range []string{`UPDATE fleet.moves SET n=n+1`, `DELETE FROM fleet.moves`, `TRUNCATE fleet.moves`, `DELETE FROM fleet.events`, `UPDATE fleet.readings SET doubt=''`} {
		if _, err := s.DB.Exec(ctx, q); err == nil {
			t.Errorf("%s went through", q)
		}
	}
	// Every page answers, and quickly.
	web := httptest.NewServer(s.Handler())
	defer web.Close()
	for _, p := range []string{"/today", "/vehicles/VEH-202", "/work", "/costs?from=2026-08-01&to=2026-11-20", "/costs?from=2026-08-01&to=2026-11-20&as=csv", "/supplies", "/supplies?as=csv", "/places/PLC-201", "/places/PLC-201/moves", "/lots?q=SMP0", "/setup", "/events"} {
		at := time.Now()
		res, err := http.Get(web.URL + "/api/agencies/" + sample.Agency + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if took := time.Since(at); res.StatusCode != 200 || took > time.Second {
			t.Errorf("%s: %d in %s", p, res.StatusCode, took)
		}
	}
}
