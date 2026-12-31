package main

import (
	"context"
	"os"
	"testing"
)

// With the books of a finished "app prove" (LASTPAYER_TEST_APP, LASTPAYER_TEST_SETUP)
// the rides are compared with a count in plain SQL.
func TestRealBooks(t *testing.T) {
	dsn, setup := os.Getenv("LASTPAYER_TEST_APP"), os.Getenv("LASTPAYER_TEST_SETUP")
	if dsn == "" {
		t.Skip("LASTPAYER_TEST_APP is not set, so no real books were read")
	}
	ctx := context.Background()
	b, err := openBooks(ctx, dsn, setup)
	if err != nil {
		t.Fatal(err)
	}
	defer b.db.Close()
	d, _, _ := desk(t)
	d.look(ctx, b)
	if len(d.trouble) != 0 {
		t.Fatal(d.trouble)
	}
	l := d.all(everybody)
	for _, v := range l {
		if v.PatientName == "" || v.ChargeCents <= 0 || v.PatientID == "" || v.BirthDate == "" || v.Reason == "" || v.From == "" {
			t.Errorf("%+v", v.Ride)
		}
		t.Logf("%s %s %s %d emergency=%v next=%s by %s, from %q, %q", v.AgencyID, v.TripID, v.ServiceDate, v.ChargeCents, v.Emergency, v.Next, v.LastDay, v.From, v.Reason)
	}
	n := len(d.items)
	if d.look(ctx, b); len(d.items) != n || len(d.trouble) != 0 {
		t.Error("the second look found something else")
	}
}
