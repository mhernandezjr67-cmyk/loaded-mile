package law

import (
	"strings"
	"testing"
	"time"
)

func TestDaysForACopy(t *testing.T) {
	for _, c := range []struct {
		received, state     string
		written, electronic bool
		first, more, texas  string
	}{
		{"2026-12-31", "OK", true, true, "2027-01-30", "2027-03-01", ""},
		{"2026-12-31", "TX", true, true, "2027-01-30", "2027-03-01", "2027-01-21"}, // Thursday, so the 15th weekday is a Thursday three weeks on
		{"2026-12-31", "TX", false, true, "2027-01-30", "2027-03-01", ""},          // only a written request starts the Texas clock
		{"2026-12-31", "TX", true, false, "2027-01-30", "2027-03-01", ""},
		{"2027-07-18", "TX", true, true, "2027-08-17", "2027-09-16", "2027-08-06"}, // a Sunday, the last day of the old rule
		{"2027-07-19", "TX", true, true, "2027-08-03", "2027-09-02", "2027-08-09"}, // the first day of the new one
		{"2028-02-14", "TX", true, true, "2028-02-29", "2028-03-30", "2028-03-06"}, // a leap year
	} {
		got := Access(c.received, c.state, c.written, c.electronic)
		texas := ""
		if len(got) > 1 {
			texas = got[1].On
			if got[1].More != "" {
				t.Error("Texas gives no more time")
			}
		}
		if got[0].On != c.first || got[0].More != c.more || texas != c.texas {
			t.Errorf("%s: %+v, want %s, %s, %q", c.received, got, c.first, c.more, c.texas)
		}
	}
	// The new rule is never slower than the old one, on any day.
	for d := "2027-07-19"; d < "2028-07-19"; d = Add(d, 1) {
		if got := Access(d, "", true, true)[0]; Between(d, got.On) != 15 || Between(d, got.More) != 45 {
			t.Fatal(d, got)
		}
	}
}

func TestCounting(t *testing.T) {
	if Add("2027-02-28", 1) != "2027-03-01" || AddYears("2028-02-29", 7) != "2035-03-01" || AddYears("2028-02-29", 4) != "2032-02-29" {
		t.Error("the calendar is wrong")
	}
	if AfterYear("2026-01-01") != "2027-03-01" || AfterYear("2026-12-31") != "2027-03-01" || AfterYear("2027-06-01") != "2028-02-29" {
		t.Error("60 days after the year is March 1, or February 29 in a leap year")
	}
	// Held against counting day by day.
	for i := range 400 {
		from := Add("2027-01-01", i)
		day, n := from, 0
		for n < 15 {
			day = Add(day, 1)
			if x, _ := time.Parse(form, day); x.Weekday() != time.Saturday && x.Weekday() != time.Sunday {
				n++
			}
		}
		if AddWork(from, 15) != day {
			t.Fatal(from)
		}
		if n := Between(from, day); n < 19 || n > 21 {
			t.Fatal(from, n)
		}
	}
	for _, s := range []string{"", "2027-02-30", "27-01-01", "2027-1-1", "1700-01-01", "2027-01-01T00:00:00Z"} {
		if _, err := Parse(s); err == nil {
			t.Errorf("%q was taken as a day", s)
		}
	}
}

func TestEveryRuleSaysWhereItIsFrom(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Sources {
		if seen[s.ID] || s.Title == "" || s.Says == "" || s.Read == "" || !strings.HasPrefix(s.URL, "https://") {
			t.Errorf("%+v", s)
		}
		seen[s.ID] = true
	}
	for _, c := range append(append(Access("2027-01-01", "TX", true, true), Amend("2027-01-01")...), append(List("2027-01-01"), Access("2028-01-01", "", true, true)...)...) {
		if !seen[c.Source] {
			t.Errorf("no source %q", c.Source)
		}
	}
	shown := 0
	for _, b := range Bases {
		if b.Shown {
			shown++
		}
	}
	if shown != 14 || len(Bases)-shown != 8 {
		t.Errorf("164.528(a)(1) leaves out eight kinds, and this list %d", len(Bases)-shown)
	}
	if g, ok := Find(NoCopy, "danger"); !ok || !g.Review {
		t.Error("a refusal for danger can be reviewed")
	}
	if _, ok := Find(Bases, "nothing"); ok {
		t.Error("found nothing")
	}
}
