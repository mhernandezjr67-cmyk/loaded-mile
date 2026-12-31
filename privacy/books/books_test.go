package books

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"loadedmile/privacy/book"
	"loadedmile/privacy/books/bookstest"
)

func TestBooks(t *testing.T) {
	ctx, db := context.Background(), bookstest.Open(t)
	if _, err := db.Exec(ctx, bookstest.Rows); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "setup.json")
	if err := os.WriteFile(file, []byte(bookstest.Setup), 0o600); err != nil {
		t.Fatal(err)
	}
	ags, err := Setup(file)
	if err != nil || len(ags) != 3 {
		t.Fatal(ags, err)
	}
	if a := ags[0]; a.Name != "A EMS (made up)" || a.State != "TX" || a.Zone != "America/Chicago" || a.Address != "1 Test St, Houston, TX 77002" {
		t.Error(a)
	}
	got := map[string]book.Trip{}
	take := func(l []book.Trip) error {
		for _, x := range l {
			got[x.TripID] = x
		}
		return nil
	}
	if n, err := Trips(ctx, db, ags[0], take); err != nil || n != 5 {
		t.Fatal(n, err)
	}
	who := func(name, dob string) book.Patient { return book.Patient{Name: name, DOB: dob} }
	want := map[string]book.Trip{
		"T1": {AgencyID: "A", TripID: "T1", Patient: who("Madeup, Ana", "1950-01-02"), Service: "2026-03-02", Closed: true, Money: "2026-04-09", Medicare: true}, // the chart's name comes first, and the second payer counts
		"T2": {AgencyID: "A", TripID: "T2", Patient: who("Madeup, Bo", "2015-01-02"), Service: "2026-03-03"},
		"T3": {AgencyID: "A", TripID: "T3", Patient: who("Cy Madeup", ""), Service: "2026-03-04", Closed: true},
		"T5": {AgencyID: "A", TripID: "T5", Patient: who("Madeup, Di", ""), Service: "2026-03-06", Medicare: true}, // a question came up after the end, and month 13 is no birth date
		"T6": {AgencyID: "A", TripID: "T6", Patient: who("Madeup, Ed", "1940-01-02"), Service: "2026-03-06", Closed: true},
	}
	if !maps.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	clear(got)
	if n, err := Trips(ctx, db, ags[2], take); err != nil || n != 1 || got["T1"].Patient.Name != "Flo Madeup" || got["T1"].Closed {
		t.Error("B:", n, err, got)
	}
}

// More than one round of a thousand, and a stop in the middle.
func TestManyTrips(t *testing.T) {
	ctx, db := context.Background(), bookstest.Open(t)
	if _, err := db.Exec(ctx, `SELECT set_config('app.agency_id','A',false)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.trips (agency_id,trip_id,claim_id,stage,service_date,record,created_at)
		SELECT 'A', 'T'||lpad(n::text,5,'0'), 'C'||n, 'preparing', '2026-03-02', CASE WHEN n BETWEEN 1 AND 1000 THEN '{}'::jsonb ELSE '{"booking":{"patient_name":"M"}}' END, now() FROM generate_series(1,2500) n`); err != nil {
		t.Fatal(err)
	}
	seen := []string{}
	n, err := Trips(ctx, db, Agency{Agency: book.Agency{AgencyID: "A"}}, func(l []book.Trip) error {
		for _, x := range l {
			seen = append(seen, x.TripID)
		}
		return nil
	})
	// The first thousand have no name at all. The rest still has to come.
	if err != nil || n != 1500 || len(slices.Compact(seen)) != 1500 || seen[0] != "T01001" {
		t.Error(n, err, len(seen))
	}
}

func TestSetupRefuses(t *testing.T) {
	if _, err := Setup("nowhere.json"); err == nil {
		t.Error("a missing file was taken")
	}
	f := filepath.Join(t.TempDir(), "x.json")
	os.WriteFile(f, []byte(`{"agencies":`), 0o600)
	if _, err := Setup(f); err == nil {
		t.Error("half a file was taken")
	}
}
