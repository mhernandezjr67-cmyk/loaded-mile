package sample

import (
	"encoding/json"
	"regexp"
	"testing"

	"loadedmile/workspace/records"
)

// Every reason in the whole book must point at words that are really there.
func TestEveryTripHoldsTogether(t *testing.T) {
	n := 100_000
	if testing.Short() {
		n = 10_000
	}
	b := Book{N: n}
	kindsSeen, status, events, items := map[string]int{}, map[string]int{}, 0, 0
	broken := regexp.MustCompile(`%!|\bNaN\b|undefined|\$-|  `)
	for i := range n {
		tr := b.make(i)
		if err := tr.Check(); err != nil {
			t.Fatal(err)
		}
		if records.Statuses[tr.Status] == "" || tr.StatusText == "" || tr.Last.Did == "" {
			t.Fatalf("trip %s has no status or no software action: %q %q", tr.TripID, tr.Status, tr.StatusText)
		}
		if tr.DateOfService > AsOf {
			t.Fatalf("trip %s is in the future", tr.TripID)
		}
		last := ""
		for _, e := range tr.History {
			events++
			if e.At[:10] > AsOf {
				t.Fatalf("trip %s: %q happens on %s, which is in the future", tr.TripID, e.Did, e.At)
			}
			if e.At < last {
				t.Fatalf("trip %s (%v): history is out of order at %q, %s after %s", tr.TripID, b.make(i).Items, e.Did, e.At, last)
			}
			last = e.At
		}
		for _, x := range tr.Items {
			items++
			kindsSeen[x.Kind]++
			if x.Due != "" && x.Due < AsOf {
				t.Fatalf("item %s was due %s", x.ItemID, x.Due)
			}
			if x.AmountCents <= 0 || x.Since > AsOf || x.Rule.Text == "" {
				t.Fatalf("item %s: %+v", x.ItemID, x)
			}
		}
		for _, r := range tr.All() {
			if m := broken.FindString(r.Text); m != "" {
				t.Fatalf("trip %s, %s has %q: %s", tr.TripID, r.RecordID, m, r.Text)
			}
		}
		status[tr.Status]++
	}
	t.Logf("%d events, %d items, %v, %v", events, items, status, kindsSeen)
	if len(kindsSeen) != len(kinds) {
		t.Errorf("only %d of %d kinds of problem appear", len(kindsSeen), len(kinds))
	}
}

func TestSameNumberSameTrip(t *testing.T) {
	b := Book{N: 5000}
	i := 0
	if err := b.Each(func(s records.Summary) error {
		full, err := b.Trip(s.AgencyID, s.TripID)
		if err != nil {
			return err
		}
		x, _ := json.Marshal(s)
		y, _ := json.Marshal(full.Summary)
		if string(x) != string(y) {
			t.Fatalf("trip %s changed between the list and the page", s.TripID)
		}
		i++
		return nil
	}); err != nil || i != 5000 {
		t.Fatal(i, err)
	}
	for _, bad := range [][2]string{{"BAY", "1"}, {"BAY", "x"}, {"NOPE", "700001"}, {"BAY", "0700001"}, {"BAY", "+700001"}} {
		if _, err := b.Trip(bad[0], bad[1]); err != records.ErrNotFound {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

func BenchmarkEach(b *testing.B) {
	for b.Loop() {
		Book{N: 100_000}.Each(func(records.Summary) error { return nil })
	}
}
