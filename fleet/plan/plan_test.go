package plan

import (
	"math/rand/v2"
	"testing"
	"time"
)

var d0 = time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)

func on(days int) time.Time { return d0.AddDate(0, 0, days) }
func pt(days int) *time.Time {
	t := on(days)
	return &t
}

func TestReadings(t *testing.T) {
	b := &Reading{d0, 451000}
	for _, c := range []struct {
		hours  float64
		tenths int64
		good   bool
	}{{1, 451000, true}, {1, 451800, true}, {1, 460000, false}, {2, 450999, false}, {-1, 452000, false}, {24 * 7, 500000, true}, {24 * 7, 600000, false}, {48, 4510000, false}, {1, -5, false}} {
		got := Doubt(b, Reading{d0.Add(time.Duration(c.hours * float64(time.Hour))), c.tenths})
		if (got == "") != c.good {
			t.Errorf("%v hours, %d: %q", c.hours, c.tenths, got)
		}
	}
	if Doubt(nil, Reading{d0, 1}) != "" {
		t.Error("the first reading is taken as it is")
	}
	if p := PerDay([]Reading{{on(-30), 1000}, {on(-10), 21000}, {on(-200), 0}}, d0); p != 1000 {
		t.Errorf("%v a day", p)
	}
	if PerDay([]Reading{{on(-10), 0}, {on(0), 9000}}, d0) != 0 {
		t.Error("ten days are too few to tell")
	}
}

func TestServiceByMilesOrDate(t *testing.T) {
	oil := Service{EveryMiles: 5000, EveryDays: 180, WarnMiles: 500, WarnDays: 14}
	for _, c := range []struct {
		name   string
		done   int
		miles  int64
		perDay float64
		state  string
		exp    int
	}{
		{"new", -10, 1000, 1000, "ok", 40}, {"miles near", -30, 4600, 1000, "soon", 4}, {"miles over", -30, 5000, 1000, "late", 0}, {"date near", -170, 100, 0, "soon", 10}, {"the last day", -180, 100, 0, "soon", 0}, {"date over", -181, 100, 0, "late", -1}, {"date first", -100, 100, 10, "ok", 80},
	} {
		d := Next(oil, on(c.done), 0, c.miles*10, c.perDay, d0)
		if d.State != c.state || DaysTo(d0, *d.Expected) != int64(c.exp) {
			t.Errorf("%s: %s, expected in %d days", c.name, d.State, DaysTo(d0, *d.Expected))
		}
	}
	if d := Next(Service{EveryMiles: 100}, d0, 0, 0, 0, d0); d.On != nil || d.Expected != nil || d.State != "ok" {
		t.Errorf("miles only, and no knowing how fast: %+v", d)
	}
	if s, n := Ends(on(0), d0, 30); s != "soon" || n != 0 {
		t.Errorf("a paper is good on its last day: %s %d", s, n)
	}
}

// Whatever is on the shelves, what is taken adds up, comes from what is there, and the
// ones that expire first go first.
func TestTake(t *testing.T) {
	r := rand.New(rand.NewPCG(4, 4))
	for range 20000 {
		var lots []Lot
		total, good := int64(0), int64(0)
		for i := range r.IntN(6) {
			l := Lot{ID: string(rune('a' + i)), N: int64(r.IntN(8))}
			if r.IntN(4) > 0 {
				l.Expires = pt(r.IntN(60) - 20)
			}
			lots = append(lots, l)
			total += l.N
			if l.Good(d0) {
				good += l.N
			}
		}
		n, old := int64(r.IntN(20)), r.IntN(2) == 0
		from, short := Take(lots, n, d0, old)
		have := good
		if old {
			have = total
		}
		sum := int64(0)
		var last *Lot
		for _, f := range from {
			sum += f.N
			if !old && !f.Good(d0) {
				t.Fatal("an expired one was taken")
			}
			for _, l := range lots {
				if l.ID == f.ID && f.N > l.N {
					t.Fatal("more than there is")
				}
			}
			if last != nil && last.Good(d0) == f.Good(d0) && f.Expires != nil && (last.Expires == nil || f.Expires.Before(*last.Expires)) {
				t.Fatal("one that expires sooner came later")
			}
			last = &f
		}
		if sum+short != n || short != max(0, n-have) {
			t.Fatalf("wanted %d of %d: took %d, short %d", n, have, sum, short)
		}
	}
}

func TestOrder(t *testing.T) {
	for _, c := range []struct{ have, least, want, used, days, lead, order int64 }{
		{50, 10, 60, 0, 90, 7, 0},   // plenty
		{10, 10, 60, 0, 90, 7, 50},  // at the least
		{20, 5, 30, 180, 90, 7, 61}, // two a day: 21 are gone before an order comes, and then 30 days more
		{100, 5, 30, 180, 90, 7, 0}, // two a day and a hundred there
		{0, 0, 0, 0, 90, 7, 0},      // nobody wants it
		{0, 0, 12, 0, 0, 7, 12},     // a new item
		{3, 0, 0, 90, 90, 5, 35},    // used every day and no number set
	} {
		if got := Order(c.have, c.least, c.want, c.used, c.days, c.lead); got != c.order {
			t.Errorf("%+v: %d", c, got)
		}
	}
}

func TestPerMile(t *testing.T) {
	if v, ok := PerMile(123456, 10000); !ok || v != 12346 { // $1,234.56 over 1,000.0 miles is 123.456 cents a mile
		t.Error(v)
	}
	if _, ok := PerMile(5, 0); ok {
		t.Error("no miles")
	}
}
