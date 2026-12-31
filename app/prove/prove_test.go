package prove

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/workspace/records"
)

// TestSeason runs a small season through the real program, kills it as it goes,
// and checks every dollar. The 10,000-trip run is "app prove".
func TestSeason(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("set TEST_DATABASE_URL to an empty PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	pages, err := filepath.Abs("../../workspace/web")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LM_WORKSPACE_WEB", pages)
	empty(ctx, t, dsn)
	dir := t.TempDir()
	exe := filepath.Join(dir, "app")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", exe, "..").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	r, err := Start(ctx, Plan{Dir: filepath.Join(dir, "run"), Exe: exe, DSN: dsn, Trips: 60, Days: 4, Seed: 11, Chaos: 0.004, KillEvery: 25 * time.Second, Say: t.Logf})
	if r != nil {
		defer r.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	r.Rough(ctx)
	if err := r.Season(ctx); err != nil {
		t.Error(err) // the audit below shows where it stands
	}
	screen(t, r)
	r.Halt()
	if err := r.World.Save(filepath.Join(r.Dir, "world.json")); err != nil {
		t.Fatal(err)
	}
	rep, err := Audit(ctx, dsn, r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range rep.Checks {
		if !c.Pass {
			t.Errorf("%s: %s %v", c.Name, c.Detail, c.Bad)
		}
	}
	if r.Crashes.Load() == 0 {
		t.Error("the program never died, so nothing was proved")
	}
	t.Logf("%d trips, %d deaths of the program, outcomes %v", rep.Trips, r.Crashes.Load(), rep.Outcomes)
}

// screen opens the work screen's list and one trip, and holds the trip against
// that part's own rules for what it may be given.
func screen(t *testing.T, r *Run) {
	ports, err := Ports(r.cfg.Addr)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string, out any) {
		for try := 0; ; try++ { // the program may be starting again
			req, _ := http.NewRequest("GET", "http://"+ports[SiteWork]+path, nil)
			req.Header.Set("X-User-Id", "biller-BAY@example.com")
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				err = json.NewDecoder(resp.Body).Decode(out)
				resp.Body.Close()
				if err == nil && resp.StatusCode == 200 {
					return
				}
				err = fmt.Errorf("status %d, %v", resp.StatusCode, err)
			}
			if try > 100 {
				t.Fatalf("%s: %v", path, err)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	var list struct {
		Total struct{ Items int } `json:"total"`
	}
	get("/api/inbox", &list)
	var found struct {
		Rows []struct {
			AgencyID string `json:"agency_id"`
			TripID   string `json:"trip_id"`
		} `json:"rows"`
	}
	get("/api/trips?limit=20", &found)
	if len(found.Rows) == 0 {
		t.Error("the work screen lists no trips")
	}
	for _, x := range found.Rows {
		var page records.Trip
		get("/api/trips/"+x.AgencyID+"/"+x.TripID, &page)
		if err := page.Check(); err != nil {
			t.Error(err)
		}
	}
}

// empty removes the tables of an earlier test. It only touches a database whose
// name says it is for tests.
func empty(ctx context.Context, t *testing.T, dsn string) {
	u, err := url.Parse(dsn)
	if err != nil || len(u.Path) < 5 || u.Path[len(u.Path)-4:] != "test" {
		t.Fatalf("TEST_DATABASE_URL must name a database that ends in \"test\"")
	}
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx) //nolint:errcheck // the test has its answer
	for _, s := range []string{"app", "core", "patients", "dispatch"} {
		if _, err := c.Exec(ctx, "DROP SCHEMA IF EXISTS "+s+" CASCADE"); err != nil {
			t.Fatal(err)
		}
	}
}
