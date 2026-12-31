package law

import (
	"strings"
	"testing"
)

var g = Goals{Answer: 7, Alone: 60, Talk: 30, Background: true, Driving: true, Twenty: true}

func due(f Facts, g Goals) map[string]Step {
	out := map[string]Step{}
	for _, s := range Steps(f, g) {
		out[s.ID] = s
	}
	return out
}

func TestDays(t *testing.T) {
	hired := Facts{Job: "emt", Applied: "2026-05-01", Offered: "2026-05-10", Start: "2026-05-20"} // a Wednesday before Memorial Day
	left := hired
	left.Left, left.How, left.Payday, left.Withheld, left.Insured = "2026-08-31", "let_go", "2026-09-11", true, true
	quit := left
	quit.How = "quit"
	short := hired
	short.Short = true
	public := g
	public.Public = true
	small := g
	small.Twenty = false
	bad := hired
	bad.Bad = "2026-05-12"
	for _, x := range []struct {
		name string
		f    Facts
		g    Goals
		step string
		want string // empty: no such step
	}{
		{"an application", Facts{Job: "emt", Applied: "2026-05-01"}, g, "answer", "2026-05-08"},
		{"after talking", Facts{Job: "emt", Applied: "2026-05-01", Talked: "2026-05-04"}, g, "decide", "2026-05-11"},
		{"nothing before the offer", Facts{Job: "emt", Applied: "2026-05-01"}, g, "background", ""},
		{"three business days over Memorial Day", hired, g, "i9_2", "2026-05-26"},
		{"the first day for a short job", short, g, "i9_2", "2026-05-20"},
		{"the first part on the first day", hired, g, "i9_1", "2026-05-20"},
		{"twenty days", hired, g, "new_hire", "2026-06-09"},
		{"ten working days", hired, g, "hepatitis", "2026-06-04"},
		{"no answer to somebody who is hired", hired, g, "answer", ""},
		{"no mask in the office", Facts{Job: "office", Applied: "2026-05-01", Offered: "2026-05-02", Start: "2026-05-20"}, g, "mask", ""},
		{"no certificate for the office", Facts{Job: "office", Applied: "2026-05-01", Offered: "2026-05-02"}, g, "certificate", ""},
		{"five business days after the first notice", bad, g, "wait", "2026-05-19"},
		{"let go: six days", left, g, "last_pay", "2026-09-06"},
		{"quit: the next payday", quit, g, "last_pay", "2026-09-11"},
		{"a county: its own rules", left, public, "last_pay", "2026-09-11"},
		{"child support", left, g, "support", "2026-09-07"},
		{"the health plan", left, g, "plan", "2026-09-30"},
		{"fewer than twenty", left, small, "plan", ""},
		{"sign-ins end on the last day", left, g, "access_off", "2026-08-31"},
	} {
		if s, ok := due(x.f, x.g)[x.step]; s.Due != x.want || ok != (x.want != "") {
			t.Errorf("%s: %q, want %q", x.name, s.Due, x.want)
		}
	}
	if due(left, public)["last_pay"].Rule || !due(left, g)["last_pay"].Rule {
		t.Error("the payday law leaves out public bodies")
	}
	refused := Facts{Job: "emt", Applied: "2026-05-01", End: "not_hired", Ended: "2026-05-20", Bad: "2026-05-12"}
	if s := Steps(refused, g); len(s) != 1 || s[0].ID != "last_notice" {
		t.Error(s)
	}
	if s := Steps(Facts{Job: "emt", Applied: "2026-05-01", End: "declined", Ended: "2026-05-20"}, g); len(s) != 0 {
		t.Error(s)
	}
	own := g
	own.Own = []Own{{OwnID: "1", Title: "Uniform", Part: "first", Days: 3, Field: true, Stops: true}, {OwnID: "2", Title: "Cake", Part: "leaving"}}
	if d := due(hired, own); d["own:1"].Due != "2026-05-23" || !d["own:1"].Stops || d["own:2"].ID != "" {
		t.Error(d)
	}
	own.Own[0].Since = "2026-05-21"
	if d := due(hired, own); d["own:1"].ID != "" {
		t.Error("a new step is asked of somebody who began before it")
	}
	known := left
	known.Known = true
	if d := due(known, own); d["i9_2"].ID != "" || d["last_pay"].Due != "2026-09-06" || d["own:2"].ID == "" {
		t.Error(d)
	}
	if d := due(left, own); d["own:2"].Due != "2026-08-31" {
		t.Error(d["own:2"])
	}
}

func TestStageAndKeep(t *testing.T) {
	for _, x := range []struct {
		f          Facts
		public     bool
		want, keep string
	}{
		{Facts{}, false, "applied", ""}, {Facts{Talked: "2026-05-01"}, false, "talking", ""}, {Facts{Talked: "2026-05-01", Offered: "2026-05-02"}, false, "offered", ""},
		{Facts{Start: "2026-06-02"}, false, "starting", ""}, {Facts{Start: "2026-06-01"}, false, "here", ""}, {Facts{Start: "2026-05-01", Left: "2026-06-01"}, false, "here", "2029-05-01"},
		{Facts{Start: "2026-05-01", Left: "2026-05-31"}, false, "left", "2029-05-01"}, {Facts{Start: "2020-05-01", Left: "2026-05-31"}, false, "left", "2027-05-31"}, {Facts{Start: "2020-05-01", Left: "2026-05-31"}, true, "left", "2028-05-31"},
		{Facts{End: "not_hired", Ended: "2026-03-01"}, false, "ended", "2027-03-01"}, {Facts{End: "not_hired", Ended: "2026-03-01"}, true, "ended", "2028-03-01"},
	} {
		s := Stage(x.f, "2026-06-01")
		k, why := Keep(x.f, Goals{Public: x.public})
		if s != x.want || k != x.keep || (k == "") != (why == "") {
			t.Errorf("%+v: %s %s, want %s %s", x.f, s, k, x.want, x.keep)
		}
	}
}

func TestWords(t *testing.T) {
	f := Facts{Job: "paramedic", Applied: "2026-05-01", Offered: "2026-05-10", Start: "2026-05-20", Bad: "2026-05-12", Left: "2026-08-31", How: "let_go", Withheld: true, Insured: true}
	seen := map[string]bool{}
	for _, s := range Steps(f, g) {
		if seen[s.ID] || s.Title == "" || s.Why == "" || s.Rule && !strings.Contains(s.Why, "(") && s.ID != "certificate" {
			t.Errorf("%+v", s)
		}
		seen[s.ID] = true
	}
	if len(seen) < 24 {
		t.Error(len(seen))
	}
}
