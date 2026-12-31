package books

import (
	"context"
	"os"
	"testing"
	"time"
)

// With the books of a finished proof of app (LINKS_TEST_APP, LINKS_TEST_SETUP), every trip
// has to be readable and hang together.
func TestRealBooks(t *testing.T) {
	dsn, setup := os.Getenv("LINKS_TEST_APP"), os.Getenv("LINKS_TEST_SETUP")
	if dsn == "" {
		t.Skip("LINKS_TEST_APP is not set, so no real books were read")
	}
	ctx := context.Background()
	b, err := Open(ctx, dsn, setup)
	if err != nil {
		t.Fatal(err)
	}
	defer b.DB.Close()
	for _, a := range b.Agencies() {
		at := time.Now()
		p, err := b.Prints(ctx, a.AgencyID)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for id := range p {
			ids = append(ids, id)
		}
		quick := time.Since(at)
		ts, err := b.Trips(ctx, a.AgencyID, ids)
		if err != nil {
			t.Fatal(err)
		}
		n := map[string]int{}
		for _, x := range ts {
			if x.Carried {
				n["carried"]++
				if x.Last == "" || x.PickedUpAt == "" || x.To.Name == "" {
					t.Errorf("%s: %+v", x.ID, x)
				}
			}
			for _, y := range x.Payers {
				n[y.Kind+" "+y.State+" "+y.Why]++
			}
			if x.Account != nil {
				n["bill "+x.Account.Status]++
				for _, y := range x.Account.Pauses {
					n["pause "+y.Reason]++
				}
			}
			if x.Dead {
				n["died"]++
			}
			if x.NotCovered > 0 {
				n["not covered"]++
			}
			if x.Medicare > 0 {
				n["medicare price"]++
			}
			if x.Emergency {
				n["emergency"]++
			}
		}
		t.Logf("%s: %d trips, looked over in %s, opened in %s: %v", a.AgencyID, len(ts), quick, time.Since(at)-quick, n)
	}
	if _, err := b.DB.Exec(ctx, "CREATE TABLE app.x (y int)"); err == nil {
		t.Error("this login can write")
	}
}
