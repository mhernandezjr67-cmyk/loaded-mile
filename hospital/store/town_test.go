package store

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/hospital/fake"
	"loadedmile/hospital/hl7"
	"loadedmile/hospital/match"
)

func db(t testing.TB) (*Store, context.Context) {
	t.Helper()
	dsn := os.Getenv("HOSPITAL_TEST_DB")
	if dsn == "" {
		t.Skip("HOSPITAL_TEST_DB is not set")
	}
	ctx := context.Background()
	seal, err := NewSeal(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if c, err := pgx.Connect(ctx, dsn); err == nil { // other tests use another key
		c.Exec(ctx, "DROP SCHEMA IF EXISTS hospital CASCADE") //nolint:errcheck // it is made again
		c.Close(ctx)                                          //nolint:errcheck // a test
	}
	s, err := Open(ctx, dsn, seal)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, ctx
}

// TestTown runs made-up hospitals for some weeks and compares with the answer key.
func TestTown(t *testing.T) {
	s, ctx := db(t)
	trips, seed := 100, uint64(1)
	if n, _ := strconv.Atoi(os.Getenv("TOWN")); n > 0 {
		trips = n
	}
	if n, _ := strconv.Atoi(os.Getenv("SEED")); n > 0 {
		seed = uint64(n)
	}
	from := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC) // the clocks change in between
	town := fake.Make(seed, trips, trips*8, from, 14)
	for i := range town.Hospitals {
		if err := s.SaveHospital(ctx, &town.Hospitals[i], 0, "test"); err != nil {
			t.Fatal(err)
		}
	}
	type step struct {
		at   time.Time
		line *fake.Line
		trip *match.Trip
	}
	var steps []step
	for i := range town.Lines {
		steps = append(steps, step{at: town.Lines[i].At, line: &town.Lines[i]})
	}
	for i := range town.Trips {
		steps = append(steps, step{at: town.Ready[i], trip: &town.Trips[i]})
	}
	slices.SortStableFunc(steps, func(a, b step) int { return a.at.Compare(b.at) })
	var most, thrown int64
	next := steps[0].at
	start := time.Now()
	took := map[string]int{}
	var slowest time.Duration
	for _, x := range steps {
		s.Now = func() time.Time { return x.at }
		if x.at.After(next) {
			var n int64
			s.DB.QueryRow(ctx, "SELECT count(*) FROM hospital.event").Scan(&n)
			most = max(most, n)
			c, err := s.Clean(ctx)
			if err != nil {
				t.Fatal(err)
			}
			thrown += c
			next = x.at.Add(6 * time.Hour)
		}
		if x.trip != nil {
			if _, err := s.Trips(ctx, []match.Trip{*x.trip}, "test"); err != nil {
				t.Fatal(err)
			}
			continue
		}
		m, err := hl7.Parse([]byte(x.line.Text))
		if err != nil {
			t.Fatal(err, x.line.Text)
		}
		h, from, err := s.Whose(ctx, m)
		if err != nil || h == nil {
			t.Fatal(from, err)
		}
		a := time.Now()
		k, err := s.Message(ctx, h, m)
		if err != nil {
			t.Fatal(err)
		}
		slowest = max(slowest, time.Since(a))
		took[k.What]++
	}
	each := time.Since(start) / time.Duration(len(steps))
	type tally struct{ all, right, wrong, asked, askedRight, none, noneRight, card, cards, stay int }
	by := map[string]*tally{}
	sum := &tally{}
	for _, x := range town.Trips {
		tr := town.Truth[x.TripID]
		it, err := s.Trip(ctx, x.AgencyID, x.TripID)
		if err != nil {
			t.Fatal(err)
		}
		c := by[tr.Case]
		if c == nil {
			c = &tally{}
			by[tr.Case] = c
		}
		for _, c := range []*tally{c, sum} {
			c.all++
			switch it.State {
			case "tied":
				if it.Answer.VisitNumber != tr.Visit {
					c.wrong++
					t.Logf("WRONG %s: %s tied to %s, not %s. agrees %v differs %v", x.TripID, tr.Case, it.Answer.VisitNumber, tr.Visit, it.Answer.Agrees, it.Answer.Differs)
					continue
				}
				c.right++
				c.cards++
				if len(it.Answer.Insurance) > 0 && it.Answer.Insurance[0].Kind == tr.Payer && it.Answer.Insurance[0].Member == tr.Member {
					c.card++
				} else if c == sum {
					t.Logf("insurance of %s: %+v, not %s %s", x.TripID, it.Answer.Insurance, tr.Payer, tr.Member)
				}
				if (len(it.Answer.ForFacilities) > 0) == tr.Stay {
					c.stay++
				} else if c == sum {
					t.Logf("stay of %s: %+v, not %v", x.TripID, it.Answer.Stays, tr.Stay)
				}
			case "asking":
				c.asked++
				for _, k := range it.Candidates {
					if k.Key == s.keyOf(tr.Visit) {
						c.askedRight++
						break
					}
				}
			default:
				c.none++
				if tr.Visit == "" {
					c.noneRight++
				}
			}
		}
	}
	names := make([]string, 0, len(by))
	for k := range by {
		names = append(names, k)
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Compare(by[b].all, by[a].all) })
	row := func(n string, c *tally) string {
		return fmt.Sprintf("| %s | %d | %d | %d | %d (%d) | %d (%d) |\n", n, c.all, c.right, c.wrong, c.asked, c.askedRight, c.none, c.noneRight)
	}
	out := "| What is odd | Trips | Tied right | Tied wrong | A person asked (right one shown) | Nothing found (rightly) |\n|---|---|---|---|---|---|\n"
	for _, n := range names {
		out += row(n, by[n])
	}
	out += row("**All**", sum)
	t.Logf("%d patients at 3 hospitals, %d messages %v, %d trips\n%sInsurance right for %d of %d tied, inpatient or not right for %d.\nMost messages kept at once: %d. Thrown away: %d. Each step %v, the slowest %v.", town.Patients, len(town.Lines), took, len(town.Trips), out, sum.card, sum.cards, sum.stay, most, thrown, each, slowest)
	if sum.wrong > 0 {
		t.Errorf("%d trips were tied to a stranger", sum.wrong)
	}
	if sum.card < sum.cards*98/100 || sum.stay < sum.cards*98/100 {
		t.Error("too much insurance or too many stays are wrong")
	}
	// After the hold and the keep, nothing about anybody is left but the answers.
	s.Now = func() time.Time { return steps[len(steps)-1].at.Add(Hold + time.Hour) }
	if _, err := s.Clean(ctx); err != nil {
		t.Fatal(err)
	}
	var left, strangers int
	s.DB.QueryRow(ctx, "SELECT count(*) FROM hospital.event").Scan(&left)
	s.DB.QueryRow(ctx, "SELECT count(*) FROM hospital.event e WHERE NOT EXISTS (SELECT 1 FROM hospital.trip t WHERE t.hospital_id = e.hospital_id AND (t.tied_mrn IN (e.mrn, e.old_mrn) OR t.tied_visit = e.visit))").Scan(&strangers)
	t.Logf("after the hold: %d messages kept, %d of them for a person to look at", left, strangers)
	s.Now = func() time.Time { return steps[len(steps)-1].at.Add(Keep + 24*time.Hour) }
	if _, err := s.Clean(ctx); err != nil {
		t.Fatal(err)
	}
	if s.DB.QueryRow(ctx, "SELECT count(*) FROM hospital.event").Scan(&left); left != 0 {
		t.Errorf("%d messages stay for ever", left)
	}
}
