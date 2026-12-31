package law

import (
	"testing"
	"time"
)

var chicago, _ = time.LoadLocation("America/Chicago")

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, chicago)
	if err != nil {
		panic(err)
	}
	return t
}

func TestBusinessDays(t *testing.T) {
	for _, c := range []struct {
		from string
		days int
		want string
	}{
		{"2026-06-19 12:00", 1, "2026-06-22"}, // Juneteenth is a Friday
		{"2026-06-18 23:30", 1, "2026-06-22"},
		{"2026-12-31 09:00", 1, "2027-01-04"},
		{"2026-12-23 09:00", 5, "2026-12-31"}, // Christmas is a Friday
		{"2026-07-01 09:00", 2, "2026-07-06"}, // July 4 is a Saturday, so Friday is off
		{"2026-11-25 09:00", 1, "2026-11-27"},
		{"2026-06-05 09:00", 10, "2026-06-22"},
		{"2026-06-06 09:00", 1, "2026-06-08"},
	} {
		if got := Business(at(c.from), c.days, chicago).Format(time.DateOnly); got != c.want {
			t.Errorf("%s and %d: %s, not %s", c.from, c.days, got, c.want)
		}
	}
	// Eleven holidays a year, moved off the weekend.
	for y := 2024; y < 2040; y++ {
		n := 0
		for d := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC); d.Year() == y; d = d.AddDate(0, 0, 1) {
			if d.Weekday() != 0 && d.Weekday() != 6 && Holiday(d) {
				n++
			}
		}
		want := 11
		if time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC).Weekday() == time.Saturday { // it was kept on December 31 of the year before
			want--
		}
		if time.Date(y+1, 1, 1, 0, 0, 0, 0, time.UTC).Weekday() == time.Saturday {
			want++
		}
		if n != want {
			t.Error(y, n, want)
		}
	}
}

var goals = Goals{3, 30, 14}

func due(f Facts) string {
	s := ""
	for _, x := range Steps(f, goals, chicago) {
		s += x.ID + " " + x.Due.In(chicago).Format("01-02 15:04") + "; "
	}
	return s
}

func TestSteps(t *testing.T) {
	base := Facts{At: at("2026-06-16 08:00"), Known: at("2026-06-16 10:00")} // a Tuesday
	when := at("2026-06-16 07:30")
	for _, c := range []struct {
		name string
		f    func(*Facts)
		want string
	}{
		{"praise asks for nothing", func(f *Facts) { f.Kind = "praise" }, ""},
		{"a child: 24 hours from the first suspicion", func(f *Facts) { f.Kind, f.Victim, f.Suspected = "abuse", "child", &when }, "hotline 06-17 07:30; review 06-30 23:59; "},
		{"an older person: at once", func(f *Facts) { f.Kind, f.Victim = "abuse", "adult" }, "hotline 06-16 11:00; review 06-30 23:59; "},
		{"a crash that hurt somebody", func(f *Facts) { f.Kind, f.Injured, f.Damaged = "vehicle", true, true }, "crash 06-17 23:59; review 06-30 23:59; "},
		{"a crash with a patient aboard and nobody hurt, over Juneteenth", func(f *Facts) { f.Kind, f.Damaged = "vehicle", true }, "crash 06-24 23:59; review 06-30 23:59; "},
		{"a scratch", func(f *Facts) { f.Kind = "vehicle" }, "review 06-30 23:59; "},
		{"a device that killed", func(f *Facts) { f.Kind, f.Device, f.Harm = "device", true, "death" }, "keep_device 06-16 11:00; evidence 06-17 10:00; director 06-17 10:00; insurer 06-17 23:59; review 06-30 23:59; fda 07-01 23:59; "},
		{"a device that failed without harm", func(f *Facts) { f.Kind, f.Device, f.Harm = "device", true, "none" }, "keep_device 06-16 11:00; review 06-30 23:59; "},
		{"a complaint with a way back", func(f *Facts) { f.Kind, f.Answer, f.Statement = "complaint", true, true }, "thank 06-22 23:59; statement 06-22 23:59; review 06-30 23:59; answer 07-16 23:59; "},
		{"a complaint without a name", func(f *Facts) { f.Kind = "complaint" }, "review 06-30 23:59; "},
		{"the state asks", func(f *Facts) { f.Kind, f.StateBy = "complaint", "2026-06-25" }, "state 06-25 23:59; review 06-30 23:59; "},
		{"a new vehicle", func(f *Facts) { f.Kind, f.Replaced = "vehicle", &when }, "replaced 06-24 23:59; review 06-30 23:59; "},
	} {
		f := base
		c.f(&f)
		if got := due(f); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}
