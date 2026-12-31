package pay

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

var texas, _ = time.LoadLocation("America/Chicago")

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, texas)
	if err != nil {
		panic(err)
	}
	return t
}

func rules() Rules {
	return Rules{Zone: texas, WeekDay: time.Sunday, After: 2400, Sleep: Sleep{On: true, From: 22 * 60, To: 6 * 60, Least: 300, AfterCall: 30}}
}

func sum(parts []Part, work bool) (m int64) {
	for _, p := range parts {
		if p.Work == work {
			m += p.Minutes()
		}
	}
	return m
}

func codes(n []Note) string {
	s := ""
	for _, x := range n {
		s += x.Code + " "
	}
	return strings.TrimSpace(s)
}

func TestSleepOnALongShift(t *testing.T) {
	r := rules()
	day := func(calls ...string) Duty {
		d := Duty{ID: "S", Kind: "ambulance", From: at("2026-06-01 07:00"), To: at("2026-06-02 07:00"), Agreed: true}
		d.Planned = &Between{d.From, d.To}
		for _, c := range calls {
			d.Calls = append(d.Calls, Between{at(c[:16]), at(c[17:])})
		}
		return d
	}
	for _, c := range []struct {
		name  string
		d     Duty
		work  int64
		notes string
	}{
		{"a quiet night: 8 hours of sleep are left out", day(), 16 * 60, ""},
		{"a call by day changes nothing", day("2026-06-01 12:00/2026-06-01 13:00"), 16 * 60, ""},
		{"a call at 1:00 of one hour, and half an hour to get back to sleep", day("2026-06-02 01:00/2026-06-02 02:00"), 17*60 + 30, "sleep_broken"},
		{"a call that began before 22:00", day("2026-06-01 21:00/2026-06-01 22:15"), 16*60 + 45, "sleep_broken"},
		{"exactly 5 hours are left", day("2026-06-02 01:00/2026-06-02 03:30"), 19 * 60, "sleep_broken"},
		{"one minute less than 5 hours: the whole night is work", day("2026-06-02 01:00/2026-06-02 03:31"), 24 * 60, "little_sleep"},
		{"calls that overlap count once", day("2026-06-02 01:00/2026-06-02 02:00", "2026-06-02 01:30/2026-06-02 02:30"), 18 * 60, "sleep_broken"},
	} {
		p, n := r.Count(c.d)
		if sum(p, true) != c.work || codes(n) != c.notes || sum(p, true)+sum(p, false) != 24*60 {
			t.Errorf("%s: %s of work, wanted %s; notes %q", c.name, Clock(sum(p, true)), Clock(c.work), codes(n))
		}
	}
	// No agreement, a shorter duty, a 12-hour shift that ran long, or two 12-hour shifts.
	d := day()
	d.Agreed = false
	if p, n := r.Count(d); sum(p, true) != 1440 || codes(n) != "no_agreement" {
		t.Error("without an agreement all of it is work", codes(n))
	}
	d = day()
	d.To = at("2026-06-02 06:30")
	if p, n := r.Count(d); sum(p, true) != 1410 || codes(n) != "not_24" {
		t.Error("sent home early", codes(n))
	}
	d = day()
	d.From, d.To = at("2026-06-01 07:06"), at("2026-06-02 06:58")
	if p, _ := r.Count(d); sum(p, false) != 480 {
		t.Error("a few minutes at the change of shifts do not matter")
	}
	d = day()
	d.Planned = &Between{d.From, at("2026-06-01 19:00")}
	if p, n := r.Count(d); sum(p, true) != 1440 || len(n) != 0 {
		t.Error("a 12-hour shift that ran long is no 24-hour duty")
	}
	// In one piece.
	r.Sleep.OnePiece = true
	if p, n := r.Count(day("2026-06-02 02:00/2026-06-02 02:20")); sum(p, true) != 1440 || codes(n) != "little_sleep" {
		t.Error("in one piece only 4 hours are left", sum(p, true), codes(n))
	}
}

func TestClocksChange(t *testing.T) {
	r := rules()
	for _, c := range []struct {
		from, to    string
		work, sleep int64
	}{{"2026-10-31 07:00", "2026-11-01 07:00", 17 * 60, 8 * 60}, {"2026-03-07 07:00", "2026-03-08 07:00", 16 * 60, 7 * 60}} {
		d := Duty{From: at(c.from), To: at(c.to), Agreed: true, Long: true}
		if c.sleep == 7*60 { // this duty is only 23 hours long, but it was planned from 7 to 7
			d.To = d.To.Add(time.Hour)
			c.work += 60
		}
		p, n := r.Count(d)
		if sum(p, true) != c.work || sum(p, false) != c.sleep {
			t.Errorf("%s: work %s, sleep %s, %v", c.from, Clock(sum(p, true)), Clock(sum(p, false)), n)
		}
	}
}

func TestRounding(t *testing.T) {
	for _, c := range []struct {
		in   string
		m    int
		want string
	}{{"2026-06-01 06:52", 15, "2026-06-01 06:45"}, {"2026-06-01 06:53", 15, "2026-06-01 07:00"}, {"2026-06-01 07:07", 15, "2026-06-01 07:00"}, {"2026-06-01 07:08", 15, "2026-06-01 07:15"}, {"2026-06-01 07:03", 6, "2026-06-01 07:06"}, {"2026-06-01 07:02", 5, "2026-06-01 07:00"}, {"2026-06-01 07:02", 0, "2026-06-01 07:02"}} {
		if got := Nearest(at(c.in), c.m); !got.Equal(at(c.want)) {
			t.Errorf("%s to %d: %s", c.in, c.m, got.Format("15:04"))
		}
	}
	// It works both ways: over many days nobody loses.
	rnd := rand.New(rand.NewPCG(1, 1))
	var real, paid int64
	for range 200000 {
		a := at("2026-06-01 07:00").Add(time.Duration(rnd.IntN(60)-30) * time.Minute)
		b := a.Add(time.Duration(600+rnd.IntN(240)) * time.Minute)
		real += int64(b.Sub(a) / time.Minute)
		paid += int64(Nearest(b, 15).Sub(Nearest(a, 15)) / time.Minute)
	}
	if d := float64(paid-real) / 200000; d < -.05 || d > .05 {
		t.Errorf("rounding moves %.3f minutes a day", d)
	}
}

func work(kind, from string, hours float64) Part {
	return Part{Kind: kind, From: at(from), To: at(from).Add(time.Duration(hours * float64(time.Hour))), Work: true}
}

func flat(m map[string]int64) func(string, time.Time) (int64, bool) {
	return func(k string, _ time.Time) (int64, bool) { c, ok := m[k]; return c, ok }
}

func TestOvertime(t *testing.T) {
	r := rules()
	for _, c := range []struct {
		name     string
		parts    []Part
		rate     map[string]int64
		bonus    []Bonus
		straight int64
		premium  int64
	}{
		// 29 CFR 778.110(a): $12 an hour, 46 hours: $552 and $36.
		{"one rate", []Part{work("a", "2026-06-01 07:00", 46)}, map[string]int64{"a": 1200}, nil, 55200, 3600},
		// 29 CFR 778.110(b): the same with a production bonus of $46: regular rate $13, $637 in all.
		{"with a bonus", []Part{work("a", "2026-06-01 07:00", 46)}, map[string]int64{"a": 1200}, []Bonus{{"b", 4600}}, 55200, 3600 + 300},
		// Texas Workforce Commission: 44.5 hours at $10 and 8 at $8 give $509.00 and $60.60
		// (their page rounds the rate first and gets $60.63).
		{"two rates", []Part{work("a", "2026-06-01 07:00", 44.5), work("b", "2026-06-04 07:00", 8)}, map[string]int64{"a": 1000, "b": 800}, nil, 50900, 6060},
		// Municipal Technical Advisory Service, Tennessee: 48 hours, $672, $14.00: $728 in all.
		{"weighted average", []Part{work("a", "2026-06-01 07:00", 24), work("b", "2026-06-03 07:00", 24)}, map[string]int64{"a": 1600, "b": 1200}, nil, 67200, 5600},
		{"exactly 40 hours", []Part{work("a", "2026-06-01 07:00", 40)}, map[string]int64{"a": 1200}, []Bonus{{"b", 4600}}, 48000, 0},
	} {
		w, err := r.WeekPay(at("2026-05-31 00:00"), c.parts, flat(c.rate), c.bonus, false)
		if err != nil || w.Straight != c.straight || w.Premium != c.premium {
			t.Errorf("%s: %d and %d, wanted %d and %d (%v)", c.name, w.Straight, w.Premium, c.straight, c.premium, err)
		}
		if w, _ := r.WeekPay(at("2026-05-31 00:00"), c.parts, flat(c.rate), c.bonus, true); w.Premium != 0 {
			t.Errorf("%s: a person without overtime got some", c.name)
		}
	}
	if _, err := r.WeekPay(at("2026-05-31 00:00"), []Part{work("x", "2026-06-01 07:00", 4)}, flat(nil), nil, false); err == nil {
		t.Error("work with no rate went through")
	}
}

func TestWeeksAndExtras(t *testing.T) {
	r := rules()
	r.Extras = []Extra{{Name: "Night", Cents: 150, From: 19 * 60, To: 7 * 60}, {Name: "Sunday", Cents: 200, From: 0, To: 0, Weekdays: []time.Weekday{time.Sunday}}}
	// Saturday 19:00 to Sunday 07:00 lies in two workweeks, and Sunday is worth more.
	p, _ := r.Count(Duty{Kind: "a", From: at("2026-06-06 19:00"), To: at("2026-06-07 07:30")})
	if len(p) != 2 || p[0].Extra != 1 || p[0].Minutes() != 300 || p[1].Extra != 2 || p[1].Minutes() != 450 || !r.Week(p[0].From).Equal(at("2026-05-31 00:00")) || !r.Week(p[1].From).Equal(at("2026-06-07 00:00")) {
		t.Fatalf("%+v", p)
	}
	w, err := r.WeekPay(at("2026-06-07 00:00"), p[1:], flat(map[string]int64{"a": 2000}), nil, false)
	if err != nil || w.Straight != 15000+1500 {
		t.Fatalf("%+v %v", w, err)
	}
	r.WeekDay, r.WeekStart = time.Monday, 7*60
	if g := r.Week(at("2026-06-08 06:59")); !g.Equal(at("2026-06-01 07:00")) {
		t.Error(g)
	}
	if g := r.Week(at("2026-06-08 07:00")); !g.Equal(at("2026-06-08 07:00")) {
		t.Error(g)
	}
	if g := r.WeekEnd(at("2026-10-26 07:00")); !g.Equal(at("2026-11-02 07:00")) {
		t.Error("a week with a clock change", g)
	}
}

func TestMeals(t *testing.T) {
	r := rules()
	d := Duty{From: at("2026-06-01 07:00"), To: at("2026-06-01 19:00"), Off: []Between{{at("2026-06-01 12:00"), at("2026-06-01 12:30")}, {at("2026-06-01 16:00"), at("2026-06-01 16:20")}}}
	if p, n := r.Count(d); sum(p, true) != 690 || codes(n) != "short_meal" {
		t.Fatal(sum(p, true), codes(n))
	}
}

// Calls from phones carry seconds. Each once took up to a minute of work away (found by stress).
func TestSecondsAreWork(t *testing.T) {
	r := rules()
	d := Duty{ID: "S", From: at("2026-06-01 07:00"), To: at("2026-06-02 07:00"), Agreed: true, Long: true}
	d.Calls = []Between{{at("2026-06-02 01:12").Add(40 * time.Second), at("2026-06-02 02:05").Add(10 * time.Second)}}
	if p, _ := r.Count(d); sum(p, true) != 16*60+54+30 { // 1:12 to 2:06, and half an hour to get back to sleep
		t.Fatal(sum(p, true))
	}
	d.Calls, d.Off = nil, []Between{{at("2026-06-01 12:00").Add(40 * time.Second), at("2026-06-01 12:30").Add(50 * time.Second)}}
	if p, _ := r.Count(d); sum(p, true) != 15*60+31 || sum(p, true)+sum(p, false) != 24*60 {
		t.Fatal(sum(p, true), sum(p, false))
	}
}

// Whatever comes, no minute is lost, none is counted twice, and more work never pays less.
func TestAnyDuty(t *testing.T) {
	r := rules()
	r.Extras = []Extra{{Name: "Night", Cents: 150, From: 19 * 60, To: 7 * 60}, {Name: "Weekend", Cents: 100, Weekdays: []time.Weekday{0, 6}}}
	rnd := rand.New(rand.NewPCG(7, 7))
	for i := range 20000 {
		from := at("2026-01-01 00:00").Add(time.Duration(rnd.IntN(525600)) * time.Minute)
		d := Duty{ID: "x", Kind: "a", From: from, To: from.Add(time.Duration(1+rnd.IntN(4000)) * time.Minute), Agreed: rnd.IntN(4) > 0, Long: rnd.IntN(2) > 0}
		for range rnd.IntN(6) {
			c := from.Add(time.Duration(rnd.IntN(4000)) * time.Minute)
			c = c.Add(time.Duration(rnd.IntN(60)) * time.Second) // phones send seconds
			d.Calls = append(d.Calls, Between{c, c.Add(time.Duration(rnd.IntN(12000)) * time.Second)})
		}
		p, _ := r.Count(d)
		at := d.From
		var all int64
		for _, x := range p {
			all += x.Minutes()
			if !x.From.Equal(at) || !x.To.After(x.From) {
				t.Fatalf("%d: a gap or an overlap at %s: %+v", i, at, p)
			}
			at = x.To
			if !x.Work && x.Minutes() > 480 {
				t.Fatalf("%d: more than 8 hours of sleep", i)
			}
		}
		if !at.Equal(d.To) {
			t.Fatalf("%d: ends at %s and not %s", i, at, d.To)
		}
		if whole := int64(d.To.Sub(d.From) / time.Minute); all != whole {
			t.Fatalf("%d: %d minutes of %d are left", i, all, whole)
		}
		more := d
		more.Calls = append([]Between{{from, from.Add(300 * time.Minute)}}, d.Calls...)
		if q, _ := r.Count(more); sum(q, true) < sum(p, true) {
			t.Fatalf("%d: one more call made less work", i)
		}
		w, err := r.WeekPay(r.Week(d.From), p, flat(map[string]int64{"a": 1733}), []Bonus{{"b", 5000}}, false)
		if err != nil {
			t.Fatal(err)
		}
		var lines int64
		for _, l := range w.Lines {
			lines += l.Cents
		}
		if lines != w.Straight+w.Premium {
			t.Fatalf("%d: the lines are not the sum", i)
		}
	}
}
