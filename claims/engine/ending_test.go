package engine

import (
	"strings"
	"testing"
)

func TestListsThatEnd(t *testing.T) {
	for _, c := range []struct {
		on   Date
		n    int
		want string
	}{{"2026-12-31", 0, ""}, {"2027-08-15", 0, ""}, {"2027-08-16", 1, "diagnosis codes ends on 2027-09-30"}, {"2027-09-30", 1, "ends on"}, {"2027-10-01", 1, "diagnosis codes ended on"}, {"2027-12-01", 2, "ZIP codes ends on 2027-12-31"}, {"2028-01-01", 2, "ZIP codes ended"}} {
		b := &Batch{AsOf: c.on, Trips: []Trip{}}
		got := b.Check().Notices
		if len(got) != c.n || !strings.Contains(strings.Join(got, "\n"), c.want) {
			t.Errorf("%s: %q", c.on, got)
		}
	}
	(&Batch{}).Check() // no day at all
}
