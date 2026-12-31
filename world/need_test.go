package world

import "testing"

func TestNeed(t *testing.T) {
	for _, c := range []struct {
		n    Need
		p    int64
		half int64
	}{
		{Need{Household: 1, Income: 1_596_000}, 100, 10_001},
		{Need{Household: 1, Income: 3_192_000 + 15_959}, 200, 10_001},
		{Need{Household: 1, Income: 3_192_000 + 15_960}, 201, 5_000},
		{Need{Household: 4, Income: 3_300_000 * 3}, 300, 5_000},
		{Need{Household: 4, Income: 3_300_000*3 + 33_000}, 301, 0},
		{Need{Household: 6}, 0, 10_001},
	} {
		if got := c.n.Poverty(); got != c.p {
			t.Errorf("%+v is %d percent, want %d", c.n, got, c.p)
		}
		if got := c.n.Forgiven(10_001); got != c.half {
			t.Errorf("%+v is forgiven %d, want %d", c.n, got, c.half)
		}
	}
	w := Make(3, 20000)
	asked, plain, full := 0, 0, 0
	for _, x := range w.Trips {
		if n := w.NeedOf(x); n != nil {
			asked++
			if n.Income%100 != 0 || n.Household < 1 {
				t.Fatalf("%s: %+v", x.TripID, n)
			}
			if n.Poverty() <= 200 {
				full++
			}
			if len(x.Covers) == 0 {
				plain++
			}
		}
	}
	if asked == 0 || plain == 0 || full == 0 || full == asked {
		t.Errorf("asked %d, without insurance %d, fully forgiven %d", asked, plain, full)
	}
	t.Logf("asked %d, without insurance %d, fully forgiven %d", asked, plain, full)
}
