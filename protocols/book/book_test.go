package book

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

func TestInForce(t *testing.T) {
	l := []Version{{1, true, "2025-01-01"}, {2, true, "2026-03-01"}, {3, false, "2026-05-01"}, {4, true, "2026-03-01"}, {5, true, "2027-01-01"}}
	for day, want := range map[string]int{"2024-12-31": -1, "2025-01-01": 0, "2026-02-28": 0, "2026-03-01": 3, "2026-06-01": 3, "2027-01-01": 4} {
		if got := InForce(l, "", day); got != want {
			t.Error(day, got, want)
		}
	}
	if InForce(l, "2026-04-01", "2026-04-01") != 3 || InForce(l, "2026-04-01", "2026-04-02") != -1 {
		t.Error("the last day")
	}
	// Whatever is signed, exactly one version counts from the first day on.
	r := rand.New(rand.NewPCG(1, 2))
	d0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for range 2000 {
		l = nil
		for n := range r.IntN(8) {
			l = append(l, Version{n + 1, r.IntN(3) > 0, d0.AddDate(0, 0, r.IntN(40)).Format(iso)})
		}
		day := d0.AddDate(0, 0, r.IntN(50)).Format(iso)
		i := InForce(l, "", day)
		for k, v := range l {
			if v.Signed && v.From <= day && (i < 0 || v.From > l[i].From || v.From == l[i].From && v.Number > l[i].Number) {
				t.Fatal(l, day, i, k)
			}
		}
	}
}

func TestDueAndReview(t *testing.T) {
	if d := Due("2026-01-10", "2026-02-01", "2020-01-01", 14); d != "2026-02-15" {
		t.Error(d)
	}
	if d := Due("2026-01-10", "2026-01-01", "2026-06-01", 14); d != "2026-06-15" {
		t.Error(d)
	}
	if d := Review("2025-08-31", 6); d != "2026-02-28" {
		t.Error(d)
	}
	if d := Review("2024-02-29", 12); d != "2025-02-28" {
		t.Error(d)
	}
	if Review("2025-08-31", 0) != "" || !For(nil, "driver") || For([]string{"emt"}, "driver") {
		t.Error("levels or no review")
	}
}

func TestCut(t *testing.T) {
	l := Cut("Preface, which belongs to nothing\r\n# 4.10 Chest pain\r\n\r\nCall early.\r\n## Steps\r\n- One\r\n# Lifting\nTwo people.\n# 4.2 Stroke\n# 911 calls\nx")
	if len(l) != 4 || l[0].Section != "4.10" || l[0].Title != "Chest pain" || l[0].Text != "Call early.\n## Steps\n- One" || l[1].Section != "" || l[2].Text != "" || l[3].Section != "911" {
		t.Fatalf("%+v", l)
	}
	slices.SortFunc(l, func(a, b Part) int { return Before(a.Section, b.Section, a.Title, b.Title) })
	if l[0].Title != "Stroke" || l[1].Title != "Chest pain" || l[3].Title != "Lifting" {
		t.Fatalf("%+v", l)
	}
	if Print("a", nil) == Print("", []byte("a")) || Print("a", nil) != Print("a", nil) {
		t.Error("fingerprints")
	}
	seen := map[string]bool{}
	for _, s := range Subjects {
		if seen[s.Key] || s.Name == "" || s.Rule == "" {
			t.Error(s)
		}
		seen[s.Key] = true
	}
}
