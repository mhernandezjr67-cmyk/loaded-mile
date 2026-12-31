package store

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"loadedmile/handback/fake"
)

func fresh(t *testing.T) (*Store, *time.Time) {
	b := fake.Books(t)
	dsn := os.Getenv("HANDBACK_TEST_DB")
	if dsn == "" {
		t.Skip("HANDBACK_TEST_DB is not set")
	}
	ctx := context.Background()
	s, err := Open(ctx, dsn, t.TempDir(), b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(ctx, "DROP SCHEMA handback CASCADE"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(ctx, dsn, t.TempDir(), b); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	now := time.Now()
	s.Now = func() time.Time { return now }
	return s, &now
}

func TestPackage(t *testing.T) {
	s, now := fresh(t)
	ctx := context.Background()
	p, err := s.Make(ctx, "BAY", "Rosa")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Make(ctx, "BAY", "Rosa"); err == nil {
		t.Log("the first was done before the second was asked for") // both are fine
	}
	s.jobs.Wait()
	if p, err = s.One(ctx, "BAY", p.ID); err != nil || p.State != "ready" || !p.Result.OK() {
		t.Fatalf("%+v %v", p, err)
	}
	f, _, err := s.Fetch(ctx, "BAY", p.ID, "Rosa")
	if err != nil {
		t.Fatal(err)
	}
	i, _ := f.Stat()
	f.Close()
	if i.Size() != p.Result.Bytes || i.Mode().Perm() != 0o600 {
		t.Errorf("%d bytes, %v", i.Size(), i.Mode())
	}
	if _, _, err := s.Fetch(ctx, "CFA", p.ID, "Rosa"); err == nil {
		t.Error("another agency's package was given out")
	}
	l, _ := s.Log(ctx, "BAY")
	if len(l) < 2 || l[0].What != "took a package" || l[0].By != "Rosa" {
		t.Errorf("%+v", l)
	}
	if _, err := s.DB.Exec(ctx, "DELETE FROM handback.log"); err == nil {
		t.Error("the log could be deleted")
	}

	// After three days the file is gone, and what was in it is still known.
	*now = now.Add(Keep + time.Minute)
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.path(p.ID)); !os.IsNotExist(err) {
		t.Error("the file is still here")
	}
	if _, _, err := s.Fetch(ctx, "BAY", p.ID, "Rosa"); err == nil {
		t.Error("a deleted file was given out")
	}
	if p, _ = s.One(ctx, "BAY", p.ID); p.State != "gone" || p.Result == nil {
		t.Errorf("%+v", p)
	}
}

// A program that is stopped while it makes a package leaves nothing behind, and says so.
func TestStopped(t *testing.T) {
	s, _ := fresh(t)
	ctx := context.Background()
	if _, err := s.DB.Exec(ctx, "INSERT INTO handback.package (package_id, agency_id, state, made_by, asked_at) VALUES ('BAY-x', 'BAY', 'making', 'Rosa', now())"); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"BAY-x.zip.part", "BAY-unknown.zip"} {
		if err := os.WriteFile(s.Dir+"/"+n, []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	x, err := Open(ctx, os.Getenv("HANDBACK_TEST_DB"), s.Dir, s.Books)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	p, err := x.One(ctx, "BAY", "BAY-x")
	if err != nil || p.State != "failed" || !strings.Contains(p.Why, "stopped") {
		t.Errorf("%+v %v", p, err)
	}
	if l, _ := os.ReadDir(s.Dir); len(l) != 0 {
		t.Errorf("%v is still here", l)
	}
	if _, err := x.Make(ctx, "BAY", "Rosa"); err != nil {
		t.Errorf("the next one: %v", err)
	}
}

func TestLeaving(t *testing.T) {
	s, now := fresh(t)
	ctx := context.Background()
	today := s.Today("BAY")
	in := func(n int) string { return now.AddDate(0, 0, n).Format(time.DateOnly) }
	save := func(l Leaving, v int) error { return s.Save(ctx, "BAY", &l, v, "Rosa") }
	base := Leaving{LastRide: in(-1), Next: "Other Billing"}
	if err := save(Leaving{}, 0); err == nil {
		t.Error("nothing was said, and it was kept")
	}
	if err := save(base, 0); err != nil {
		t.Fatal(err)
	}
	if err := save(base, 0); err == nil {
		t.Error("two people wrote over each other")
	}
	given := base
	given.GivenOn, given.GivenTo = today, "Chief Diaz"
	if err := save(given, 1); err == nil {
		t.Error("a package was given that was never made")
	}
	if _, err := s.Make(ctx, "BAY", "Rosa"); err != nil {
		t.Fatal(err)
	}
	s.jobs.Wait()
	if err := save(given, 1); err != nil {
		t.Error(err)
	}
	gone := given
	gone.DestroyedOn, gone.DestroyedBy, gone.How = today, "Sam", "deleted"
	if err := save(gone, 2); err == nil {
		t.Error("the data was destroyed before the agency could open the package")
	}
	gone.ReceivedOn = today
	if err := save(gone, 2); err != nil {
		t.Error(err)
	}
	l, v, err := s.Leaving(ctx, "BAY")
	if err != nil || v != 3 || l.DestroyedBy != "Sam" {
		t.Errorf("%+v %d %v", l, v, err)
	}
	ready, _ := s.Ready(ctx, "BAY")
	open := ""
	for _, x := range l.Tasks(today, ready) {
		if !x.Done {
			open += x.Code + " "
		}
	}
	if open != "payers " { // nobody said that the insurers were told
		t.Errorf("still to do: %s", open)
	}
	list, _ := s.List(ctx, "BAY")
	if x := l.Letter("Bayline", &list[0]); !strings.Contains(x, list[0].Result.SHA256) || !strings.Contains(x, "$2,365.20 charged") || !strings.Contains(x, "Sam destroyed all patient data") {
		t.Error(x)
	}
}

func TestTasks(t *testing.T) {
	l := &Leaving{LastRide: "2027-03-31", FinishUntil: "2027-06-30"}
	late := func(today, ready string) (s string) {
		for _, x := range l.Tasks(today, ready) {
			if x.Late {
				s += x.Code + " "
			}
		}
		return s
	}
	if s := late("2027-03-31", ""); s != "" {
		t.Error(s)
	}
	if s := late("2027-04-01", ""); s != "next payers " {
		t.Error(s)
	}
	if s := late("2027-07-06", "2027-06-30"); s != "next payers package " { // made too early to hold everything
		t.Error(s)
	}
	if s := late("2027-07-06", "2027-07-01"); s != "next payers " {
		t.Error(s)
	}
	l.CalledOff = true
	if len(l.Tasks("2027-07-06", "")) != 0 {
		t.Error("they stay, and there is still something to do")
	}
}
