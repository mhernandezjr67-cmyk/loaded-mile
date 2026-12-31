package need

import (
	"math/rand/v2"
	"testing"
)

func TestMonths(t *testing.T) {
	for _, c := range []struct {
		from Day
		n    int
		to   Day
	}{{"2026-03-15", 24, "2028-03-14"}, {"2026-01-01", 12, "2026-12-31"}, {"2024-02-29", 48, "2028-02-28"}, {"2024-02-29", 12, "2025-02-28"}, {"2026-08-31", 6, "2027-02-28"}, {"2026-12-01", 1, "2026-12-31"}, {"2026-03-01", 12, "2027-02-28"}} {
		if got := c.from.Months(c.n); got != c.to {
			t.Errorf("%s and %d months: %s, not %s", c.from, c.n, got, c.to)
		}
	}
	if Day("2026-02-30").Valid() || Day("").Valid() || !Day("2026-02-28").Valid() {
		t.Error("dates")
	}
}

var cert = Kind{ID: "state", Name: "State", Levels: []string{"emt", "paramedic"}, Months: 48, Warn: 120, Stops: true, Check: true, Role: "state", Active: true}
var shot = Kind{ID: "hepb", Levels: []string{"emt"}, Grace: 14, Decline: true, Active: true}

func TestLook(t *testing.T) {
	emt := Person{Level: "emt", Hired: "2026-01-10"}
	old := Paper{ID: "1", KindID: "state", From: "2022-05-01", To: "2026-04-30", Level: "emt", Checked: "2026-01-02"}
	next := Paper{ID: "2", KindID: "state", From: "2026-05-01", To: "2030-04-30", Level: "emt", Checked: "2026-04-01"}
	late := Paper{ID: "3", KindID: "state", From: "2026-05-20", To: "2030-04-30", Level: "emt", Checked: "2026-04-01"}
	for _, c := range []struct {
		name  string
		p     Person
		k     Kind
		held  []Paper
		day   Day
		state string
		days  int
		stops bool
	}{
		{"nothing", emt, cert, nil, "2026-02-01", "missing", 0, true},
		{"good", emt, cert, []Paper{old}, "2025-12-31", "ok", 120 - 0, false},
		{"soon", emt, cert, []Paper{old}, "2026-01-01", "soon", 119, false},
		{"its last day", emt, cert, []Paper{old}, "2026-04-30", "soon", 0, false},
		{"the day after", emt, cert, []Paper{old}, "2026-05-01", "ended", -1, true},
		{"renewed in time", emt, cert, []Paper{old, next}, "2026-04-30", "ok", 0, false},
		{"the new one", emt, cert, []Paper{old, next}, "2026-05-01", "ok", 1460, false},
		{"renewed too late", emt, cert, []Paper{old, late}, "2026-04-30", "soon", 0, false},
		{"between them", emt, cert, []Paper{old, late}, "2026-05-10", "ended", -10, true},
		{"for a lower level", Person{Level: "paramedic"}, cert, []Paper{old}, "2025-06-01", "low", 0, true},
		{"a lower one that lasts longer", Person{Level: "paramedic"}, cert, []Paper{{KindID: "state", From: "2022-01-01", To: "2027-12-31", Level: "paramedic", Checked: "2022-01-01"}, {KindID: "state", From: "2025-01-01", To: "2028-12-31", Level: "emt"}}, "2026-06-01", "ok", 578, false},
		{"nobody looked it up", emt, cert, []Paper{{KindID: "state", From: "2025-01-01", To: "2028-12-31", Level: "emt"}}, "2026-06-01", "unchecked", 944, false},
		{"new here", emt, shot, nil, "2026-01-24", "due", 0, false},
		{"new for too long", emt, shot, nil, "2026-01-25", "missing", 0, false},
		{"said no", emt, shot, []Paper{{KindID: "hepb", From: "2026-01-12", Declined: true}}, "2026-03-01", "declined", 0, false},
		{"said no, then yes", emt, shot, []Paper{{KindID: "hepb", From: "2026-01-12", Declined: true}, {KindID: "hepb", From: "2026-02-12"}}, "2026-03-01", "ok", 0, false},
	} {
		k := c.k
		if c.name == "good" {
			k.Warn = 119
		}
		if got := Look(c.p, k, c.held, c.day); got.State != c.state || got.Days != c.days || got.Stops != c.stops {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	if len(Stopped(emt, []Kind{cert, shot}, nil, "2026-02-01")) != 1 || len(Stopped(Person{Level: "driver"}, []Kind{cert}, nil, "2026-02-01")) != 0 {
		t.Error("who is stopped")
	}
}

func TestEducation(t *testing.T) {
	total := map[string]int{"eca": 36, "emt": 72, "aemt": 108, "paramedic": 144} // what the state's own table adds up to
	inAreas := map[string]int{"eca": 27, "emt": 54, "aemt": 81, "paramedic": 108}
	for level, n := range total {
		c, ok := Education(level, "2024-01-01", "2027-12-31", "2024-01-01", nil)
		sum := 0
		for _, a := range c.Areas {
			sum += a.Need
		}
		if !ok || c.Need != n*50 || sum != inAreas[level]*50 || c.Left != n*50 || c.Done || c.Behind {
			t.Errorf("%s: %+v", level, c)
		}
	}
	// Everything in one area is not enough.
	c, _ := Education("emt", "2024-01-01", "2027-12-31", "2027-06-01", []Credit{{ID: "a", Title: "Long course", On: "2025-02-01", Area: "medical", Minutes: 100 * 50}})
	if c.Done || c.Have != (18+18)*50 || c.Left != 36*50 || c.Areas[4].Missing != 0 || !c.Behind {
		t.Errorf("%+v", c)
	}
	// The same class counts twice. Two sittings of one day are one.
	k := func(id string, on Day) Credit {
		return Credit{ID: id, Title: "CPR  refresher", On: on, Area: "airway", Minutes: 50}
	}
	c, _ = Education("emt", "2024-01-01", "2027-12-31", "2027-06-01", []Credit{k("d", "2027-01-01"), k("a", "2024-05-01"), k("b", "2024-05-01"), {ID: "c", Title: "cpr refresher", On: "2026-01-01", Area: "airway", Minutes: 50}, k("x", "2023-12-31"), k("y", "2028-01-01")})
	if c.Taken != 150 || len(c.Repeats) != 1 || c.Repeats[0] != "d" {
		t.Errorf("%+v", c)
	}
	if _, ok := Education("driver", "2024-01-01", "2027-12-31", "2027-06-01", nil); ok {
		t.Error("a driver has no hours to take")
	}
}

// However hours are spread, a person is done exactly when every area and the whole are full.
func TestEducationHoldsForAnySpread(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 1))
	done := 0
	for range 20000 {
		level := []string{"eca", "emt", "aemt", "paramedic"}[r.IntN(4)]
		var list []Credit
		by := map[string]int{}
		all := 0
		for i := range r.IntN(60) {
			a := Extra
			if n := r.IntN(9); n < 8 {
				a = Areas[n].ID
			}
			m := r.IntN(12) * 50
			list = append(list, Credit{ID: string(rune('a' + i)), Title: "class " + string(rune('a'+i)), On: "2025-01-01", Area: a, Minutes: m})
			by[a] += m
			all += m
		}
		c, _ := Education(level, "2024-01-01", "2027-12-31", "2025-06-01", list)
		want := all >= c.Need
		for _, a := range c.Areas {
			want = want && by[a.Area] >= a.Need
		}
		if c.Done != want || c.Have > c.Need || c.Taken != all {
			t.Fatalf("%s %v: %+v", level, by, c)
		}
		if c.Done {
			done++
		}
	}
	if done < 500 {
		t.Fatal("too few finished to say anything:", done)
	}
}

func TestRenew(t *testing.T) {
	kinds := []Kind{cert, {ID: "law", Role: "law", Active: true}, {ID: "nr", Role: "registry", Active: true}}
	state := Paper{KindID: "state", From: "2023-03-01", To: "2027-02-28", Level: "emt"}
	law := Paper{KindID: "law", From: "2026-06-01"}
	r, _ := Renew("", "", kinds, []Paper{state, {KindID: "law", From: "2022-06-01"}}, nil, "2026-10-27")
	if r.Begin != "2026-10-28" || r.Now || r.Ready || len(r.Missing) != 2 || r.Late != "" {
		t.Errorf("%+v", r)
	}
	r, _ = Renew("registry", "", kinds, []Paper{state, law, {KindID: "nr", From: "2025-04-01", To: "2027-03-31"}}, nil, "2026-11-01")
	if !r.Now || !r.Ready {
		t.Errorf("%+v", r)
	}
	if r, _ = Renew("exam", "2023-01-01", kinds, []Paper{state, law}, nil, "2026-11-01"); r.WayDone {
		t.Error("an exam from before this certificate")
	}
	for day, late := range map[Day]string{"2027-02-28": "", "2027-03-01": "late", "2027-05-29": "late", "2027-05-30": "very_late", "2028-02-28": "very_late", "2028-02-29": "over"} {
		if r, _ = Renew("exam", "2026-12-01", kinds, []Paper{state, law}, nil, day); r.Late != late || r.Ready != (late != "over") {
			t.Errorf("%s: %+v", day, r)
		}
	}
	if _, ok := Renew("", "", kinds, []Paper{law}, nil, "2026-11-01"); ok {
		t.Error("nothing to renew")
	}
}
