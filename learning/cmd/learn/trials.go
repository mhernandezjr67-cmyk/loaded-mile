package main

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"loadedmile/learning"
	"loadedmile/learning/sample"
)

// planted is a change put into a made-up year, and what the watch should call it.
type planted struct{ kind, payer, day, want string }

var plants = []planted{
	{"rule", "gulfstar", "2026-08-10", "more_denials document"}, // already in every sample year
	{"slow", "medicare", "2026-06-01", "slower_answers "},
	{"short", "medicare", "2026-06-01", "pays_short "},
}

// watchTrial plays made-up years every third day and counts what the payer watch saw, and what it only thought it saw.
func watchTrial(from, to uint64, trips int) error {
	for _, agency := range []string{"", "CFA"} {
		false_, years := 0, 0.0
		var said []string
		days := map[string][]int{}
		for s := from; s <= to; s++ {
			for _, x := range plants {
				b, _ := sample.Make(s, trips)
				start, end := "2026-03-01", b.AsOf
				if x.kind != "rule" { // stop before the built-in change begins
					b, start, end = sample.Shift(b, x.kind, x.payer, x.day, s), x.day, "2026-08-09"
				}
				if err := b.Prepare(); err != nil {
					return err
				}
				found, last := -1, map[string]string{}
				for d := start; d <= end; d = learning.AddDays(d, 3) {
					for _, c := range learning.WatchPayers(b.At(d), agency).Changes {
						k := c.Kind + " " + c.Reason
						if c.PayerID == x.payer && k == x.want && d >= x.day {
							if found < 0 {
								found = learning.Days(x.day, d)
							}
							continue
						}
						k = c.PayerID + " " + k
						if l, ok := last[k]; !ok || learning.Days(l, d) > 30 {
							false_++
							said = append(said, fmt.Sprintf("year %d, %s: %s", s, d, strings.TrimSpace(k)))
						}
						last[k] = d
					}
				}
				years += float64(learning.Days(start, end)) / 365
				days[x.kind] = append(days[x.kind], found)
			}
		}
		who := "all agencies together"
		if agency != "" {
			who = "the smallest agency alone (" + agency + ")"
		}
		fmt.Printf("%s: %d false alarms in %.1f years\n", who, false_, years)
		for _, x := range plants {
			l := days[x.kind]
			sort.Ints(l)
			missed := 0
			for _, d := range l {
				if d < 0 {
					missed++
				}
			}
			fmt.Printf("  %-5s missed %d of %d", x.kind, missed, len(l))
			if l = l[missed:]; len(l) > 0 {
				fmt.Printf(", noticed after %d days (quickest %d, slowest %d)", l[len(l)/2], l[0], l[len(l)-1])
			}
			fmt.Println()
		}
		for _, x := range said {
			fmt.Println("  false:", x)
		}
	}
	return nil
}

// forecastTrial forecasts four weeks from many past days and compares with what came in.
func forecastTrial(from, to uint64, trips int, book string) error {
	type tally struct{ n, inside, miss, lean, simple float64 }
	sums, names := map[string]*tally{}, []string{}
	play := func(b *learning.Book) {
		for _, a := range append([]learning.Agency{{AgencyID: "", Name: "all"}}, b.Agencies...) {
			for d := learning.AddDays(b.AsOf, -168); d <= learning.AddDays(b.AsOf, -28); d = learning.AddDays(d, 28) {
				f := learning.ForecastCash(b.At(d), a.AgencyID)
				var real, before float64
				for _, p := range b.Payments {
					if a.AgencyID != "" && p.AgencyID != a.AgencyID {
						continue
					}
					if p.PaidOn > d && p.PaidOn <= learning.AddDays(d, 28) {
						real += float64(p.PaidCents)
					} else if p.PaidOn <= d && p.PaidOn > learning.AddDays(d, -28) {
						before += float64(p.PaidCents)
					}
				}
				if f.PastMiss == nil || real == 0 {
					continue
				}
				if sums[a.Name] == nil {
					sums[a.Name] = &tally{}
					names = append(names, a.Name)
				}
				t := sums[a.Name]
				t.n++
				if float64(f.LowCents) <= real && real <= float64(f.HighCents) {
					t.inside++
				}
				off := float64(f.TotalCents)/real - 1
				t.miss, t.lean, t.simple = t.miss+math.Abs(off), t.lean+off, t.simple+math.Abs(before/real-1)
			}
		}
	}
	if book != "" {
		b, err := learning.ReadFile(book)
		if err != nil {
			return err
		}
		if end := "2026-12-31"; b.AsOf > end {
			b = b.At(end)
		}
		play(b)
	} else {
		for s := from; s <= to; s++ {
			b, _ := sample.Make(s, trips)
			if err := b.Prepare(); err != nil {
				return err
			}
			play(b)
		}
	}
	fmt.Println("agency                        forecasts  off by  leans   inside range  last four weeks again")
	for _, n := range names {
		t := sums[n]
		fmt.Printf("%-29s %9.0f  %5.1f%%  %+5.1f%%  %11.0f%%  off by %.1f%%\n", n, t.n, 100*t.miss/t.n, 100*t.lean/t.n, 100*t.inside/t.n, 100*t.simple/t.n)
	}
	return nil
}
