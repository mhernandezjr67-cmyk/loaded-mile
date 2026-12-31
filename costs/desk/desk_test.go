package desk

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"loadedmile/costs/calc"
	"loadedmile/costs/scratch"
)

var (
	ctx  = context.Background()
	boss = &Who{ID: "m1", Name: "Mia Manager", Agencies: []string{"BAY"}}
)

type clock struct{ now time.Time }

func open(t *testing.T) (*Service, *clock) {
	t.Helper()
	dsn, c := scratch.DB(t), &clock{time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)}
	if err := Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, dsn, func() time.Time { return c.now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.DB.Close)
	for _, a := range []Agency{{ID: "BAY", Name: "Bayline EMS", Owner: "nonprofit"}, {ID: "OAK", Name: "Oakfield EMS"}} {
		if err := s.PutAgency(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	return s, c
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func code(err error) string {
	var p *Problem
	if errors.As(err, &p) {
		return p.Code
	}
	return fmt.Sprint(err)
}

// fill gives an agency a plain month: 20 rides for H1, 20 without a contract, 4 calls for nothing.
func fill(t *testing.T, s *Service, agency, month string) {
	t.Helper()
	var trips []Trip
	for i := range 44 {
		x := Trip{ID: fmt.Sprintf("%s-%02d", month, i), Version: 1, Day: fmt.Sprintf("%s-%02d", month, 1+i%28), Pool: "planned", Level: "A0428", Minutes: 90, Miles: 100, Empty: 50, Payer: "Medicare", Charge: 80000, Paid: 40000}
		if i < 20 {
			x.Contract, x.Paid = "H1", 9000
		} else if i >= 40 {
			x.Level, x.Miles, x.Charge, x.Paid = "", 0, 0, 0
		}
		trips = append(trips, x)
	}
	_, err := s.TakeTrips(ctx, agency, trips)
	must(t, err)
	_, err = s.TakeDuties(ctx, agency, []Duty{{ID: month + "-a", Version: 1, Day: month + "-01", Pool: "planned", Minutes: 7920}})
	must(t, err)
	w := &Who{ID: "x", Name: "X", Agencies: []string{"*"}}
	must(t, s.AddLines(ctx, w, agency, "typed", "", []Line{{Kind: "crew_pay", Cents: 800000, First: month}, {Kind: "crew_benefits", Cents: 200000, First: month}, {Kind: "ambulance", Cents: 100000, First: month}, {Kind: "fuel", Cents: 44000, First: month}, {Kind: "medical_supplies", Cents: 40000, First: month}, {Kind: "software", Cents: 100000, First: month}}))
}

// A month from its first cost to the price list, with every number worked out by hand.
func TestMonth(t *testing.T) {
	s, c := open(t)
	fill(t, s, "BAY", "2026-11")
	m, _, err := s.Of(ctx, boss, "BAY", "2026-11")
	must(t, err)
	// 40 rides and 4 calls of 90 minutes are 3,960 of 7,920 minutes: half the $11,000 is for calls, half for waiting.
	if m.State != Ready || m.Done.Total != 1284000 || m.PerRide() != 32100 || len(m.Questions) != 0 {
		t.Fatalf("%s %d %d %+v", m.State, m.Done.Total, m.PerRide(), m.Questions)
	}
	x := m.Done.Of["2026-11-05"]
	// $125 busy and $125 ready each, $10 supplies, and fuel by miles: 40 rides of 15 miles and 4 calls of 5.
	if x.Part[calc.Busy] != 12500 || x.Part[calc.Ready] != 12500 || x.Part[calc.Things] != 1000 || x.Part[calc.Driving] != 1065 && x.Part[calc.Driving] != 1064 || x.Part[calc.Overhead] != 2500 || x.All != 32100 {
		t.Fatalf("%+v", x)
	}
	if _, err := s.Prices(ctx, "BAY"); code(err) != "not_approved" {
		t.Fatal(err)
	}
	if err := s.Approve(ctx, boss, "BAY", "2026-11", "old"); code(err) != "changed" {
		t.Fatal(err)
	}
	must(t, s.Approve(ctx, boss, "BAY", "2026-11", m.Hash()))
	must(t, s.Approve(ctx, boss, "BAY", "2026-11", m.Hash())) // twice is harmless
	p, err := s.Prices(ctx, "BAY")
	must(t, err)
	if p.Mile != 107 && p.Mile != 110 || p.Cost["A0428"]+10*p.Mile < 32100 || p.Cost["A0428"]+10*p.Mile > 32101 {
		t.Fatalf("%+v", p)
	}
	y, err := s.Year(ctx, boss, "BAY", "")
	must(t, err)
	// H1 pays $90 a ride. That covers what a ride adds, about $21, and not its share.
	if len(y.Contracts) != 1 || y.Contracts[0].Verdict != calc.Helps || y.Contracts[0].Rides != 20 || y.All.Got != 20*9000+20*40000 || !y.Sure {
		t.Fatalf("%+v %+v", y.Contracts[0], y.All)
	}
	// More money later changes no cost.
	_, err = s.TakeTrips(ctx, "BAY", []Trip{{ID: "2026-11-05", Version: 2, Day: "2026-11-06", Pool: "planned", Level: "A0428", Minutes: 90, Miles: 100, Empty: 50, Payer: "Medicare", Contract: "H1", Charge: 80000, Paid: 9500}})
	must(t, err)
	if m, _, _ = s.Of(ctx, boss, "BAY", "2026-11"); m.State != Good {
		t.Fatal(m.State)
	}
	// A corrected time, or fewer miles, does.
	for _, f := range []func(*Trip){func(x *Trip) { x.Minutes = 95 }, func(x *Trip) { x.Miles = 90 }, func(x *Trip) { x.Pool = "other" }, func(x *Trip) { x.Gone = true }} {
		for v, state := range []string{Changed, Good} {
			x := Trip{ID: "2026-11-05", Day: "2026-11-06", Pool: "planned", Level: "A0428", Minutes: 90, Miles: 100, Empty: 50, Payer: "Medicare", Contract: "H1", Charge: 80000, Paid: 9500}
			if v == 0 {
				f(&x)
			}
			x.Version = time.Now().UnixNano()
			_, err = s.TakeTrips(ctx, "BAY", []Trip{x})
			must(t, err)
			if m, _, _ = s.Of(ctx, boss, "BAY", "2026-11"); m.State != state {
				t.Fatalf("%+v: %s, should be %s", x, m.State, state)
			}
		}
	}
	// A late bill does, too, and a person approves again.
	must(t, s.AddLines(ctx, boss, "BAY", "typed", "", []Line{{Kind: "repairs", Cents: 30000, First: "2026-11", Note: "Brakes"}}))
	if m, _, _ = s.Of(ctx, boss, "BAY", "2026-11"); m.State != Changed || m.Done.Total != 1314000 {
		t.Fatal(m.State)
	}
	if _, err := s.Prices(ctx, "BAY"); code(err) != "not_approved" {
		t.Fatal("prices rest on a month that changed")
	}
	i := slices.IndexFunc(m.Lines, func(l Line) bool { return l.Kind == "repairs" })
	if err := s.Undo(ctx, boss, "BAY", m.Lines[i].ID, ""); code(err) != "no_reason" {
		t.Fatal(err)
	}
	must(t, s.Undo(ctx, boss, "BAY", m.Lines[i].ID, "It was for December"))
	if err := s.Undo(ctx, boss, "BAY", m.Lines[i].ID, "Again please"); code(err) != "undone" {
		t.Fatal(err)
	}
	id := m.Lines[i].ID
	must(t, s.Restore(ctx, boss, "BAY", id))
	if err := s.Restore(ctx, boss, "BAY", id); code(err) != "not_undone" {
		t.Fatal(err)
	}
	if m, _, _ = s.Of(ctx, boss, "BAY", "2026-11"); m.State != Changed || m.Done.Total != 1314000 {
		t.Fatal(m.State, m.Done.Total)
	}
	must(t, s.Undo(ctx, boss, "BAY", id, "It was for December after all"))
	if m, _, _ = s.Of(ctx, boss, "BAY", "2026-11"); m.State != Good || m.Done.Total != 1284000 || len(m.Lines) != 7 {
		t.Fatal(m.State, m.Done.Total)
	}
	// The same form twice is one cost.
	form := Once()
	for range 2 {
		must(t, s.AddLines(ctx, boss, "BAY", "typed", form, []Line{{Kind: "in_grants", Cents: 5000, First: "2026-11"}}))
	}
	if m, _, _ = s.Of(ctx, boss, "BAY", "2026-11"); m.Income != 5000 || m.State != Changed {
		t.Fatal(m.Income, m.State)
	}
	must(t, s.Approve(ctx, boss, "BAY", "2026-11", m.Hash()))
	// The month that runs cannot be approved.
	fill(t, s, "BAY", "2026-12")
	m, _, _ = s.Of(ctx, boss, "BAY", "2026-12")
	if err := s.Approve(ctx, boss, "BAY", "2026-12", m.Hash()); code(err) != "running" {
		t.Fatal(err)
	}
	c.now = c.now.AddDate(0, 1, 0)
	must(t, s.Approve(ctx, boss, "BAY", "2026-12", m.Hash()))
	l, err := s.Log(ctx, boss, "BAY")
	must(t, err)
	if len(l) != 10 || l[0].What != "Approved the month" {
		t.Fatalf("%d entries: %+v", len(l), l)
	}
	if _, err := s.DB.Exec(ctx, "SELECT set_config('costs.agency_id','BAY',false); "); err != nil {
		t.Fatal(err)
	}
	must(t, s.In(ctx, "BAY", func(t *Tx) error {
		if _, err := t.Exec(ctx, "SAVEPOINT a"); err != nil {
			return err
		}
		if _, err := t.Exec(ctx, "DELETE FROM log"); err == nil {
			return errors.New("the log can be emptied")
		}
		_, err := t.Exec(ctx, "ROLLBACK TO a")
		return err
	}))
}

func TestQuestions(t *testing.T) {
	s, _ := open(t)
	for _, m := range []string{"2026-06", "2026-07", "2026-08", "2026-09"} {
		fill(t, s, "BAY", m)
		must(t, s.AddLines(ctx, boss, "BAY", "typed", "", []Line{{Kind: "liability", Cents: 90000, First: m}}))
	}
	ask := func(month string) string {
		m, _, err := s.Of(ctx, boss, "BAY", month)
		must(t, err)
		var l []string
		for _, q := range m.Questions {
			l = append(l, q.Key)
		}
		return strings.Join(l, ",")
	}
	if got := ask("2026-09"); got != "" {
		t.Fatal(got)
	}
	// Three times as much as usual is asked about, and so is a third of it.
	for _, cents := range []int64{180000, -270000} {
		must(t, s.AddLines(ctx, boss, "BAY", "typed", "", []Line{{Kind: "liability", Cents: cents, First: "2026-09"}}))
		if got := ask("2026-09"); cents > 0 && got != "amount liability" {
			t.Fatal(got)
		}
	}
	if got := ask("2026-09"); got != "amount liability" { // nothing is left of it
		t.Fatal(got)
	}
	if got := ask("2026-10"); got != "nothing" {
		t.Fatal(got)
	}
	trip := func(id string, f func(*Trip)) {
		x := Trip{ID: id, Version: time.Now().UnixNano(), Day: "2026-10-02", Pool: "planned", Level: "A0428", Minutes: 90, Miles: 100}
		f(&x)
		_, err := s.TakeTrips(ctx, "BAY", []Trip{x})
		must(t, err)
	}
	trip("a", func(x *Trip) { x.Minutes, x.Miles = 0, 0 })
	trip("b", func(x *Trip) { x.Pool = "emergency" })
	_, err := s.TakeDuties(ctx, "BAY", []Duty{{ID: "d", Version: 1, Day: "2026-10-01", Pool: "emergency", Minutes: 60}})
	must(t, err)
	must(t, s.AddLines(ctx, boss, "BAY", "typed", "", []Line{{Kind: "crew_pay", Cents: 300000, First: "2026-10"}, {Kind: "drugs", Pool: "boat", Cents: 100, First: "2026-10"}}))
	want := "amount crew_pay,missing crew_benefits,missing ambulance,missing fuel,missing medical_supplies,missing liability,missing software,overrun emergency,no duty planned,no_time,no_miles,pool boat"
	got := strings.Split(ask("2026-10"), ",")
	w := strings.Split(want, ",")
	slices.Sort(got)
	slices.Sort(w)
	if !slices.Equal(got, w) {
		t.Fatalf("%v\n%v", got, w)
	}
	if err := s.Answer(ctx, boss, "BAY", "2026-10", "missing nothing", "It is so"); code(err) != "settled" {
		t.Fatal(err)
	}
	for i, k := range w {
		m, _, _ := s.Of(ctx, boss, "BAY", "2026-10")
		if m.State != Asking || m.Open() != len(w)-i {
			t.Fatal(m.State, m.Open())
		}
		if err := s.Approve(ctx, boss, "BAY", "2026-10", m.Hash()); code(err) != "questions" {
			t.Fatal(err)
		}
		must(t, s.Answer(ctx, boss, "BAY", "2026-10", k, "We looked, and it is so"))
	}
	m, _, _ := s.Of(ctx, boss, "BAY", "2026-10")
	must(t, s.Approve(ctx, boss, "BAY", "2026-10", m.Hash()))
	// A month without a patient cannot be explained away.
	_, err = s.TakeTrips(ctx, "OAK", []Trip{{ID: "z", Version: 1, Day: "2026-10-02", Pool: "p", Minutes: 5}})
	must(t, err)
	all := &Who{ID: "c", Name: "C", Agencies: []string{"*"}}
	if err := s.Answer(ctx, all, "OAK", "2026-10", "no_rides", "It is so"); code(err) != "must_fix" {
		t.Fatal(err)
	}
}

// A cost for many months, partly for ambulances, adds up to its share to the cent.
func TestLongCosts(t *testing.T) {
	s, _ := open(t)
	share := 3333
	must(t, s.AddLines(ctx, boss, "BAY", "typed", "", []Line{{Kind: "station", Cents: 10000001, First: "2025-03", Months: 17, ShareBps: &share, Note: "Shared with the fire department"}, {Kind: "in_city", Cents: 1200000, First: "2026-01", Months: 12}}))
	var sum, income int64
	for m := "2025-01"; m < "2027-02"; m = Months(m, 1) {
		x, _, err := s.Of(ctx, boss, "BAY", m)
		must(t, err)
		if in := m >= "2025-03" && m < "2026-08"; in != (x.Done.Total > 0) {
			t.Fatal(m, x.Done.Total)
		}
		sum += x.Done.Total
		income += x.Income
	}
	if sum != 3333000 || income != 1200000 {
		t.Fatal(sum, income)
	}
}

// Whatever order and however often the newest version comes, it wins, and nothing else.
func TestVersions(t *testing.T) {
	s, _ := open(t)
	r := rand.New(rand.NewPCG(1, 1))
	all := func(v int64) (Trip, Duty, Line) {
		return Trip{ID: "t", Version: v, Day: "2026-11-01", Pool: "p", Level: "A0428", Minutes: v, Miles: v}, Duty{ID: "d", Version: v, Day: "2026-11-01", Pool: "p", Minutes: v * 2}, Line{ID: "l", Version: v, Kind: "fuel", Cents: v * 100, First: "2026-11", Gone: v == 3}
	}
	for range 40 {
		must(t, s.In(ctx, "BAY", func(t *Tx) error {
			return errors.Join(t.exec("UPDATE trips SET version=0"), t.exec("UPDATE duties SET version=0"), t.exec("UPDATE lines SET version=0, undone_by=NULL"))
		}))
		l := []int64{1, 2, 3, 4, 4, 2}
		r.Shuffle(len(l), func(i, j int) { l[i], l[j] = l[j], l[i] })
		for _, v := range l {
			a, b, c := all(v)
			_, e1 := s.TakeTrips(ctx, "BAY", []Trip{a})
			_, e2 := s.TakeDuties(ctx, "BAY", []Duty{b})
			_, e3 := s.TakeLines(ctx, "BAY", "books", []Line{c})
			must(t, errors.Join(e1, e2, e3))
		}
		m, _, err := s.Of(ctx, boss, "BAY", "2026-11")
		must(t, err)
		if m.In.Calls[0].Minutes != 4 || m.In.Duty["p"] != 8 || m.Done.Total != 400 {
			t.Fatalf("%v: %+v", l, m.In)
		}
	}
	// A person's word stands: what they took back does not come back by itself.
	must(t, s.Undo(ctx, boss, "BAY", "l", "It is in the crews' pay"))
	_, _, c := all(9)
	if n, err := s.TakeLines(ctx, "BAY", "books", []Line{c}); err != nil || n.Taken != 0 {
		t.Fatal(n, err)
	}
	c.ID = "hand-1"
	if _, err := s.TakeLines(ctx, "BAY", "books", []Line{c}); code(err) != "bad_cost" {
		t.Fatal(err)
	}
}

func TestApart(t *testing.T) {
	s, _ := open(t)
	fill(t, s, "OAK", "2026-11")
	if _, err := s.Year(ctx, boss, "OAK", ""); err != ErrNotFound {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"month":   second(s.Of(ctx, boss, "OAK", "2026-11")),
		"ride":    second(s.Ride(ctx, boss, "OAK", "2026-11-05")),
		"add":     s.AddLines(ctx, boss, "OAK", "typed", "", []Line{{Kind: "fuel", Cents: 1, First: "2026-11"}}),
		"undo":    s.Undo(ctx, boss, "OAK", "x", "Because I can"),
		"restore": s.Restore(ctx, boss, "OAK", "x"),
		"answer":  s.Answer(ctx, boss, "OAK", "2026-11", "x", "Because I can"),
		"approve": s.Approve(ctx, boss, "OAK", "2026-11", "x"),
		"nobody":  s.Approve(ctx, nil, "BAY", "2026-11", "x"),
	} {
		if err != ErrNotFound {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The database itself keeps them apart, too.
	must(t, s.In(ctx, "BAY", func(t *Tx) error {
		for _, table := range []string{"trips", "duties", "lines", "log"} {
			var n int
			if err := t.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil || n > 0 {
				return fmt.Errorf("%s shows %d rows of another agency: %v", table, n, err)
			}
		}
		return nil
	}))
}

func second(_, _ any, err error) error { return err }

func TestReadFile(t *testing.T) {
	l, err := ReadFile(strings.NewReader("\ufeffMonth,Kind,Amount,Ambulances,Months,Share,Note\n2026-11,Fuel,\"$1,250.50\",,,,\n11/2026,crew_pay,(300),planned,,,Correction\n\n2026-01,Stations: rent or what they lose in value,120000,,12,33.33%,Shared\n"))
	if err != nil || len(l) != 3 || l[0].Cents != 125050 || l[1].Cents != -30000 || l[1].First != "2026-11" || l[2].Kind != "station" || *l[2].ShareBps != 3333 || l[2].Months != 12 {
		t.Fatal(err, l)
	}
	for in, want := range map[string]string{"": "no costs", "month,kind\n1,2": "no column called amount", "month,kind,amount\n2026-13,fuel,1\n2026-11,beer,1\n2026-11,fuel,one": "Row 2: month must be written YYYY-MM. Row 3: we do not know the kind \"beer\". Row 4: \"one\" is not an amount", "month,kind,amount\n\"": "cannot be read", "month,kind,amount,share\n2026-11,fuel,1,101": "0 to 100 percent", "month,kind,amount\n,,\n": "no costs"} {
		if _, err := ReadFile(strings.NewReader(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", in, err)
		}
	}
	for in, want := range map[string]int64{"5": 500, "$1,234.5": 123450, "-0.07": -7, "(12.00)": -1200, ".5": 50, "5.": 500} {
		if got, err := Cents(in); err != nil || got != want {
			t.Errorf("%q is %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "-", "1.234", "1e5", "0x5", "12a", "9999999999999", "$", "."} {
		if got, err := Cents(in); err == nil {
			t.Errorf("%q is %d", in, got)
		}
	}
}

// The prices are sent until the other part takes them, and again after the next approval.
func TestSend(t *testing.T) {
	s, c := open(t)
	fill(t, s, "BAY", "2026-11")
	fail, got := true, 0
	s.Send = func(_ context.Context, b []byte, agency string) error {
		if agency != "BAY" || !strings.Contains(string(b), `"cost_mile_cents"`) {
			t.Fatal(string(b))
		}
		if fail {
			return errors.New("it does not answer\x00")
		}
		got++
		return nil
	}
	round := func(want int) {
		t.Helper()
		if n, err := s.Round(ctx); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	round(0)
	m, _, _ := s.Of(ctx, boss, "BAY", "2026-11")
	must(t, s.Approve(ctx, boss, "BAY", "2026-11", m.Hash()))
	round(0)
	if say, err := s.Sent(ctx, "BAY"); err != nil || !strings.Contains(say, "does not answer") {
		t.Fatal(say, err)
	}
	fail = false
	round(0) // it waits a minute first
	c.now = c.now.Add(2 * time.Minute)
	round(1)
	round(0)
	if got != 1 {
		t.Fatal(got)
	}
}
