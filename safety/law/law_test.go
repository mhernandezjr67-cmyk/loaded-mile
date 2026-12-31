package law

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

var zone = func() *time.Location { z, _ := time.LoadLocation("America/Chicago"); return z }()

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, zone)
	if err != nil {
		panic(err)
	}
	return t
}
func ptr(s string) *time.Time { t := at(s); return &t }

func base(kind string) Facts {
	return Facts{Kind: kind, At: at("2026-06-05 14:00"), Known: at("2026-06-05 15:00"), Work: "yes", New: "yes", Care: "first_aid"}
}

func TestDecide(t *testing.T) {
	for _, c := range []struct {
		name   string
		f      func(*Facts)
		kind   string
		record string
		column string
	}{
		{"a band-aid", func(*Facts) {}, "injury", "no", ""},
		{"stitches", func(f *Facts) { f.Care = "medical" }, "injury", "yes", "other"},
		{"a broken bone with first aid", func(f *Facts) { f.Serious = true }, "injury", "yes", "other"},
		{"fainted", func(f *Facts) { f.Fainted = true }, "injury", "yes", "other"},
		{"home for a day", func(f *Facts) { f.Absences = []Absence{{"away", "2026-06-06", "2026-06-06"}} }, "injury", "yes", "away"},
		{"home only the same day", func(f *Facts) { f.Absences = []Absence{{"away", "2026-06-05", "2026-06-05"}} }, "injury", "no", ""},
		{"light work, then home", func(f *Facts) {
			f.Absences = []Absence{{"limited", "2026-06-06", "2026-06-09"}, {"away", "2026-06-10", "2026-06-10"}}
		}, "injury", "yes", "away"},
		{"light work", func(f *Facts) { f.Absences = []Absence{{"limited", "2026-06-06", ""}} }, "injury", "yes", "limited"},
		{"a needle with blood", func(f *Facts) { f.Blood, f.Care = true, "none" }, "sharps", "yes", "other"},
		{"a clean needle", func(f *Facts) { f.Care = "none" }, "sharps", "no", ""},
		{"a splash", func(f *Facts) { f.Care = "none" }, "splash", "no", ""},
		{"a splash and medicine", func(f *Facts) { f.Care = "medical" }, "splash", "yes", "other"},
		{"nobody hurt", func(f *Facts) { f.Care = "medical" }, "near", "no", ""},
		{"not from work", func(f *Facts) { f.Care, f.Work = "medical", "no" }, "injury", "no", ""},
		{"the old trouble again", func(f *Facts) { f.Care, f.New = "medical", "no" }, "injury", "no", ""},
		{"nobody said whether from work", func(f *Facts) { f.Care, f.Work = "medical", "" }, "injury", "ask", "other"},
		{"nobody said what care", func(f *Facts) { f.Care = "" }, "injury", "ask", ""},
		{"death", func(f *Facts) { f.Died = ptr("2026-06-06 01:00") }, "injury", "yes", "death"},
	} {
		f := base(c.kind)
		c.f(&f)
		if d := Decide(f, zone, "2026-06-20"); d.Record != c.record || d.Column != c.column || d.Why == "" {
			t.Errorf("%s: %+v", c.name, d)
		}
	}
	f := base("sharps")
	f.Blood = true
	if d := Decide(f, zone, "2026-06-20"); !d.Private || d.Type != "injury" {
		t.Errorf("%+v", d)
	}
	f = base("splash")
	f.Care = "medical"
	if d := Decide(f, zone, "2026-06-20"); d.Type != "other" {
		t.Errorf("a splash is an illness: %+v", d)
	}
}

func TestDays(t *testing.T) {
	f := base("injury")
	f.Absences = []Absence{{"away", "2026-06-01", "2026-06-08"}, {"limited", "2026-06-07", "2026-06-12"}}
	if a, l, c := Days(f, zone, "2026-06-30"); a != 3 || l != 4 || c { // 6 to 8, then 9 to 12
		t.Error(a, l, c)
	}
	f.Absences = []Absence{{"limited", "2026-06-06", "2026-07-05"}, {"away", "2026-07-06", ""}}
	if a, l, c := Days(f, zone, "2027-06-30"); a != 150 || l != 30 || !c {
		t.Error(a, l, c)
	}
	if a, _, c := Days(f, zone, "2026-07-10"); a != 5 || c {
		t.Error(a, c)
	}
	// However stretches overlap, no day counts twice.
	r := rand.New(rand.NewPCG(2, 2))
	for range 3000 {
		f.Absences = nil
		set := map[string]bool{}
		for range r.IntN(6) {
			d := at("2026-06-06 12:00").AddDate(0, 0, r.IntN(90))
			n := r.IntN(20)
			for i := range n + 1 {
				set[d.AddDate(0, 0, i).Format(iso)] = true
			}
			f.Absences = append(f.Absences, Absence{[]string{"away", "limited"}[r.IntN(2)], d.Format(iso), d.AddDate(0, 0, n).Format(iso)})
		}
		if a, l, _ := Days(f, zone, "2027-01-01"); a+l != len(set) {
			t.Fatal(a, l, len(set), f.Absences)
		}
	}
}

func ids(l []Step) string {
	out := []string{}
	for _, s := range l {
		out = append(out, s.ID+" "+s.Due.In(zone).Format("01-02 15:04"))
	}
	return strings.Join(out, ", ")
}

func TestSteps(t *testing.T) {
	private := Employer{Insured: true}
	for _, c := range []struct {
		name string
		f    func(*Facts)
		kind string
		e    Employer
		want string
	}{
		{"a band-aid", func(*Facts) {}, "injury", private, ""},
		{"a needle", func(f *Facts) { f.Blood = true }, "sharps", private, "doctor 06-05 17:00, patient 06-06 15:00, officer 06-07 15:00, log 06-12 23:59"},
		{"a needle, in a city's service", func(f *Facts) { f.Blood = true }, "sharps", Employer{Public: true}, "doctor 06-05 17:00, patient 06-06 15:00, officer 06-07 15:00, sharps 07-05 23:59"},
		{"the check is finished", func(f *Facts) { f.Seen = "2026-06-10" }, "splash", private, "doctor 06-05 17:00, patient 06-06 15:00, officer 06-07 15:00, opinion 06-25 23:59"},
		{"in the hospital", func(f *Facts) { f.Hospital = ptr("2026-06-05 20:00") }, "injury", private, "osha24 06-06 20:00, log 06-12 23:59"},
		{"heard of it later", func(f *Facts) { f.Hospital, f.Known = ptr("2026-06-05 20:00"), at("2026-06-08 09:00") }, "injury", private, "osha24 06-09 09:00, log 06-15 23:59"},
		{"in the hospital two days later", func(f *Facts) { f.Hospital = ptr("2026-06-07 20:00") }, "injury", private, "log 06-12 23:59"},
		{"a crash on the highway", func(f *Facts) { f.Hospital, f.Road = ptr("2026-06-05 20:00"), true }, "injury", private, "log 06-12 23:59"},
		{"death", func(f *Facts) { f.Died, f.Hospital = ptr("2026-06-09 22:00"), ptr("2026-06-05 20:00") }, "injury", private, "osha8 06-10 06:00, log 06-12 23:59, insurer 06-17 23:59"},
		{"death after two months", func(f *Facts) { f.Died = ptr("2026-08-09 22:00") }, "injury", private, "log 06-12 23:59, insurer 08-17 23:59"},
		{"two days at home", func(f *Facts) { f.Absences = []Absence{{"away", "2026-06-06", "2026-06-07"}} }, "injury", private, "log 06-12 23:59, insurer 06-14 23:59"},
		{"one day at home", func(f *Facts) { f.Absences = []Absence{{"away", "2026-06-06", "2026-06-06"}} }, "injury", private, "log 06-12 23:59"},
		{"no insurance", func(f *Facts) { f.Absences = []Absence{{"away", "2026-06-06", "2026-06-09"}} }, "injury", Employer{}, "log 06-12 23:59"},
		{"ten people or fewer still call OSHA", func(f *Facts) { f.LostPart = ptr("2026-06-05 14:00") }, "injury", Employer{Small: true}, "osha24 06-06 15:00"},
		{"not from work", func(f *Facts) { f.Hospital, f.Work = ptr("2026-06-05 20:00"), "no" }, "injury", private, ""},
	} {
		f := base(c.kind)
		c.f(&f)
		if got := ids(Steps(f, c.e, zone, "2026-08-20")); got != c.want {
			t.Errorf("%s:\n  %s\n  %s", c.name, got, c.want)
		}
	}
	if y := ids(Yearly(2026, private, 30, zone)); y != "certify 01-31 23:59, post 02-01 23:59, send 03-02 23:59" {
		t.Error(y)
	}
	if len(Yearly(2026, Employer{Public: true}, 30, zone))+len(Yearly(2026, private, 15, zone)) != 2 {
		t.Error("who sends nothing")
	}
}

func TestYear(t *testing.T) {
	var y Year
	for _, d := range []Decision{{Column: "away", Type: "injury", Away: 3, Limited: 2}, {Column: "other", Type: "injury"}, {Column: "limited", Type: "skin", Limited: 180}} {
		y.Add(d)
	}
	if y.Away != 1 || y.Other != 1 || y.Limited != 1 || y.DaysAway != 3 || y.DaysLimited != 182 || y.Injury != 2 || y.Skin != 1 {
		t.Errorf("%+v", y)
	}
	if Rate(3, 60000) != 100 || Rate(1, 0) != 0 || Rate(0, 100) != 0 {
		t.Error("rates")
	}
}
