package main

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"loadedmile/migrate/internal/books"
	"loadedmile/migrate/internal/office"
)

const testDay = "2026-12-30"

// TestMain lets the test program play the real one, so a test can kill it.
func TestMain(m *testing.M) {
	if os.Getenv("MIGRATE_PLAY") != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestWholeMove(t *testing.T) {
	for _, s := range []string{"a", "b", "c"} {
		t.Run(s, func(t *testing.T) {
			t.Parallel()
			r, err := trial(t.TempDir(), 1200, 11, s, testDay)
			if err != nil {
				t.Fatal(err)
			}
			if !r.OK || r.Score.WronglyJoined > 0 || r.Columns.WrongSure > 0 {
				t.Errorf("%+v\n%v\n%v", r.Score, r.Score.Details, r.Columns.Details)
			}
		})
	}
}

func open(t *testing.T, dir, day string) *office.Office {
	t.Helper()
	o, err := office.Open(filepath.Join(dir, "export"), filepath.Join(dir, "work"), day, stamp)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		if !d.IsDir() {
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			out[p[len(dir):]] = string(b)
		}
		return nil
	})
	return out
}

func acceptAll(t *testing.T, o *office.Office) {
	t.Helper()
	bs, err := o.Blockers()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bs {
		if !b.Accept {
			t.Fatalf("%+v", b)
		}
		if err := o.Accept(office.Accept{Kind: b.What, Count: b.Count, Amount: b.Amount, Person: "Pat", Date: testDay}); err != nil {
			t.Fatal(err)
		}
	}
}

func change(t *testing.T, path string, f func([]string) []string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(f(strings.SplitAfter(string(b), "\r\n")), "")), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A second export a month later: a new trip, a payment, and one trip gone. The
// ids stay, the change is seen, and undo brings back every byte of the first.
func TestSecondExportAndUndo(t *testing.T) {
	dir := t.TempDir()
	if r, err := trial(dir, 800, 5, "c", testDay); err != nil || !r.OK {
		t.Fatal(err)
	}
	v1 := files(t, filepath.Join(dir, "work", "books", "v00001"))
	first, err := books.Read(filepath.Join(dir, "work", "books", "v00001"))
	if err != nil {
		t.Fatal(err)
	}
	trips, receipts, totals := filepath.Join(dir, "export", "all_trips.txt"), filepath.Join(dir, "export", "receipts.txt"), filepath.Join(dir, "export", "old-totals.json")
	gone, paid := "", ""
	change(t, trips, func(l []string) []string {
		for i := 5; i < len(l); i++ { // an open claim gets a payment of $10
			c := strings.Split(l[i], "\t")
			if gone == "" && c[19] == "" { // a trip that was never billed disappears
				gone = c[1]
				l[i] = ""
				continue
			}
			if paid == "" && c[25] == "In process" && c[20] == "$0.00" && c[21] == "$0.00" && c[12] != "" {
				n := mustCents(t, c[24])
				c[20], c[24] = "$10.00", money(n-1000)
				paid = c[1]
				l[i] = strings.Join(c, "\t")
			}
		}
		n := strings.Split(l[7], "\t")
		n[1] = "27-900001"
		for i := 19; i < 25; i++ {
			n[i] = ""
		}
		n[25], n[26] = "Not billed", "\r\n"
		return append(l, strings.Join(n, "\t"))
	})
	if gone == "" || paid == "" {
		t.Fatal("the sample has no such trips")
	}
	change(t, receipts, func(l []string) []string {
		return append(l, paid+"\t29/12/2026\tInsurance\t$10.00\tE77\r\n")
	})
	if err := os.Remove(totals); err != nil {
		t.Fatal(err)
	}
	o := open(t, dir, testDay)
	defer func() { o.Close() }()
	r, err := o.Practice()
	if err != nil {
		t.Fatal(err) // the layout is remembered, so nothing is asked again
	}
	if !r.Proof.OK {
		t.Fatalf("%+v", r.Proof)
	}
	found := false
	for _, g := range r.Problems {
		if g.Name == "gone_from_old_system" {
			found = g.Count == 1
		}
	}
	if !found {
		t.Errorf("the trip that is gone was not noticed: %+v", r.Problems)
	}
	if _, err := o.GoLive("Pat", ""); !errors.Is(err, office.ErrInput) {
		t.Fatal("going live was possible with a trip gone:", err)
	}
	acceptAll(t, o)
	if n, err := o.GoLive("Pat", "January"); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	second, _, err := o.Live()
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, x := range first.Trips {
		ids[x.OldNumber] = x.TripID + x.PatientID
	}
	for _, x := range second.Trips {
		if was, ok := ids[x.OldNumber]; ok && was != x.TripID+x.PatientID {
			t.Errorf("trip %s changed its ids from %s to %s", x.OldNumber, was, x.TripID+x.PatientID)
		}
	}
	pays := map[string]bool{}
	for _, x := range first.Payments {
		pays[x.PaymentID] = true
	}
	fresh := 0
	for _, x := range second.Payments {
		if !pays[x.PaymentID] {
			fresh++
		}
	}
	if fresh != 1 {
		t.Errorf("%d payments have a new id, only one is new", fresh)
	}
	u, err := o.Undo("Pat", "changed my mind")
	if err != nil || u.To != 1 || len(u.Trips) != 1 {
		t.Fatalf("%+v %v", u, err)
	}
	if n, _ := o.LiveVersion(); n != 1 {
		t.Fatal("live is", n)
	}
	now := files(t, filepath.Join(dir, "work", "books", "v00001"))
	for k, v := range v1 {
		if now[k] != v {
			t.Errorf("%s is not as it was", k)
		}
	}
	if u, err = o.Undo("Pat", "all of it"); err != nil || u.To != 0 {
		t.Fatalf("%+v %v", u, err)
	}
	if d, n, err := o.Live(); d != nil || n != 0 || err != nil {
		t.Fatal("something is still live")
	}
	if _, err := o.Undo("Pat", ""); !errors.Is(err, office.ErrInput) {
		t.Fatal("there was nothing to undo:", err)
	}
	log, err := o.Log()
	if err != nil || len(log) != 4 {
		t.Fatal(len(log), err)
	}
	// Going live after an undo gives everybody the same ids again.
	if _, err = o.Practice(); err != nil {
		t.Fatal(err)
	}
	acceptAll(t, o)
	if n, err := o.GoLive("Pat", "again"); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	third, _, err := o.Live()
	if err != nil {
		t.Fatal(err)
	}
	for i, x := range third.Trips {
		if x.TripID != second.Trips[i].TripID {
			t.Fatal("ids changed after an undo")
		}
	}
}

func mustCents(t *testing.T, s string) int64 {
	var n int64
	for _, r := range s {
		if r >= '0' && r <= '9' {
			n = n*10 + int64(r-'0')
		}
	}
	return n
}

func money(n int64) string {
	b, _ := json.Marshal(n)
	s := string(b)
	return "$" + s[:len(s)-2] + "." + s[len(s)-2:]
}

func TestGoLiveNeedsTheSameFiles(t *testing.T) {
	dir := t.TempDir()
	if r, err := trial(dir, 300, 3, "c", testDay); err != nil || !r.OK {
		t.Fatal(err)
	}
	o := open(t, dir, testDay)
	defer o.Close()
	change(t, filepath.Join(dir, "export", "receipts.txt"), func(l []string) []string { return l[:len(l)-2] })
	if _, err := o.GoLive("Pat", ""); err == nil || !strings.Contains(err.Error(), "files changed") {
		t.Fatal("files changed after the practice run and it went live:", err)
	}
	// A practiced version that somebody edits by hand can not go live either.
	p := filepath.Join(dir, "work", "practice", "claims.jsonl")
	b, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(b), `"balance_cents":`, `"balance_cents":1`, 1)), 0o600)
	if _, err := books.Read(filepath.Dir(p)); err == nil {
		t.Fatal("a changed file was read as if it were whole")
	}
	if _, err := office.Open(filepath.Join(dir, "export"), filepath.Join(dir, "work"), testDay, stamp); err == nil {
		t.Fatal("two programs could use one work folder")
	}
}

func TestSideBySide(t *testing.T) {
	dir := t.TempDir()
	if r, err := trial(dir, 500, 8, "b", testDay); err != nil || !r.OK {
		t.Fatal(err)
	}
	o := open(t, dir, testDay)
	s, _ := o.Settings()
	s.CleanNeeded, s.CutoverOn = 2, testDay
	if err := o.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	c, err := o.Compare(filepath.Join(dir, "export"), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range c.Differences {
		if d.What != "billed_by_wrong_system" { // the sample bills some trips of the last day itself
			t.Errorf("%+v", d)
		}
	}
	s.CutoverOn = "2027-01-01"
	o.SaveSettings(s)
	if c, err = o.Compare(filepath.Join(dir, "export"), ""); err != nil || !c.Clean || c.Old != c.New {
		t.Fatalf("%v %+v", err, c.Differences)
	}
	if err := o.Finish("Pat", ""); !errors.Is(err, office.ErrInput) {
		t.Fatal("finished after one clean day of two:", err)
	}
	live, _, _ := o.Live()
	o.Close()

	// The new software bills a trip the old one billed too, and posts a payment
	// the old one does not have.
	var x, y = live.Claims[3], live.Claims[9]
	for _, k := range live.Claims {
		if k.CopyOf == "" && k.TripID != "" && k.Status == "open" && k.Order == 1 {
			y = k
		}
	}
	act := map[string]any{"claims": []any{
		map[string]any{"claim_id": "LMNEW1", "trip_id": x.TripID, "charge_cents": x.Charge, "paid_cents": 0, "adjusted_and_written_off_cents": 0, "balance_cents": x.Charge, "sent": true},
		map[string]any{"claim_id": y.ClaimID, "agency_id": "BAY", "charge_cents": y.Charge, "payer_paid_cents": 500, "contractual_cents": 0, "patient_paid_cents": 0, "written_off_cents": 0, "open_payer_cents": y.Charge - 500, "open_denied_cents": 0, "open_patient_cents": 0, "payer_credit_cents": 0, "patient_credit_cents": 0, "next": "wait_for_payer"},
	}}
	b, _ := json.Marshal(act)
	a := filepath.Join(dir, "activity.json")
	os.WriteFile(a, b, 0o644)
	o = open(t, dir, "2026-12-31")
	if c, err = o.Compare(filepath.Join(dir, "export"), a); err != nil {
		t.Fatal(err)
	}
	if c.By["billed_by_both"] != 1 || c.By["paid_differs"] != 1 || len(c.Differences) != 2 || c.Differences[0].What != "billed_by_both" {
		t.Fatalf("%+v", c.Differences)
	}
	if side, _ := o.Side(); side.InARow != 0 {
		t.Error("a day with a difference counted as clean")
	}
	o.Close()
	for _, day := range []string{"2027-01-01", "2027-01-02"} {
		o = open(t, dir, day)
		s.CutoverOn = "2027-02-01"
		o.SaveSettings(s)
		if c, err = o.Compare(filepath.Join(dir, "export"), ""); err != nil || !c.Clean {
			t.Fatal(err, c.Differences)
		}
		if day == "2027-01-02" {
			if err := o.Finish("Pat", "both agree"); err != nil {
				t.Fatal(err)
			}
		}
		o.Close()
	}
}

// The power goes out at random moments while a version goes live or is undone.
// Whatever happens, one whole version is live afterwards and the log is unbroken.
func TestPowerCuts(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	dir := t.TempDir()
	if r, err := trial(dir, 2500, 9, "b", testDay); err != nil || !r.OK {
		t.Fatal(err)
	}
	me, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(1, 2))
	shelf := books.Shelf{Dir: filepath.Join(dir, "work", "books")}
	killed, done := 0, 0
	for i := range 60 {
		what := []string{"live", "undo"}[i%2]
		c := exec.Command(me, what, "-in", filepath.Join(dir, "export"), "-work", filepath.Join(dir, "work"), "-person", "Pat", "-today", testDay)
		c.Env = append(os.Environ(), "MIGRATE_PLAY=1")
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(r.IntN(140)) * time.Millisecond)
		if c.Process.Kill() == nil {
			killed++
		}
		if c.Wait() == nil {
			done++
		}
		o := open(t, dir, testDay) // tidies up after the crash
		n, err := shelf.Live()
		if err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			if err := shelf.Check(n); err != nil {
				t.Fatalf("after %s number %d: %v", what, i, err)
			}
		}
		log, err := shelf.Log()
		if err != nil {
			t.Fatal(err)
		}
		if len(log) == 0 || log[len(log)-1].To != n {
			t.Fatalf("the log says %+v and version %d is live", log[len(log)-1], n)
		}
		o.Close()
	}
	t.Logf("%d runs were cut off, %d finished first", killed-done, done)
}
