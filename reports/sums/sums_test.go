package sums

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"

	"loadedmile/reports/facts"
)

func d(s string) Day {
	x, err := facts.Date(s)
	if err != nil {
		panic(err)
	}
	return x
}

// The leukemia trial that textbooks use for this estimate (Freireich and others, 1963): weeks in remission, + means still
// in remission when last seen. Known medians: 23 weeks with the drug, 8 without.
func TestSpreadAgainstTheTextbook(t *testing.T) {
	read := func(s string) (out []wait) {
		for _, x := range strings.Fields(s) {
			var n int
			fmt.Sscanf(x, "%d", &n)
			out = append(out, wait{n, !strings.HasSuffix(x, "+")})
		}
		rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
		return
	}
	drug := spread(read("6 6 6 6+ 7 9+ 10 10+ 11+ 13 16 17+ 19+ 20+ 22 23 25+ 32+ 32+ 34+ 35+"))
	if drug.Median == nil || *drug.Median != 23 || drug.Most != nil || drug.Done != 9 || drug.Trips != 21 {
		t.Errorf("%+v", drug)
	}
	none := spread(read("1 1 2 2 3 4 4 5 5 8 8 8 8 11 11 12 12 15 17 22 23"))
	if none.Median == nil || *none.Median != 8 || *none.Most != 17 {
		t.Errorf("%+v", none)
	}
	if x := spread(nil); x.Median != nil || x.Trips != 0 {
		t.Errorf("%+v", x)
	}
}

// Wilson's range: 10 of 100 is 5.5 to 17.4, and 0 of 10 is 0 to 27.8 (Agresti and Coull's tables). Fisher's tea: 3 of 4
// against 1 of 4 happens by chance with probability 17/70.
func TestChance(t *testing.T) {
	if r := rate(10, 100); r.Pct != 10 || r.Low != 5.5 || r.High != 17.4 {
		t.Errorf("%+v", r)
	}
	if r := rate(0, 10); r.Low != 0 || r.High != 27.8 {
		t.Errorf("%+v", r)
	}
	if rate(0, 0) != nil {
		t.Error("a share of nothing")
	}
	if unlikely(3, 4, 1, 4, 1) { // 0.243
		t.Error("chance was taken for a pattern")
	}
	if !unlikely(4, 4, 0, 4, 1) { // 1/70 = 0.014
		t.Error("a pattern was taken for chance")
	}
	if unlikely(4, 4, 0, 4, 10) { // 0.014 is not enough when ten people are compared
		t.Error("ten people were compared as if they were one")
	}
}

func hand() *facts.Agency {
	pay := func(day string, kind, payer string, cents int64) facts.Money {
		return facts.Money{Day: d(day), Kind: kind, Payer: payer, Cents: cents}
	}
	a := &facts.Agency{AgencyID: "A", Name: "A EMS", Payers: []facts.PayerInfo{{PayerID: "MCR", Name: "Medicare"}, {PayerID: "ADV", Name: "Plan"}}, Crew: map[string]string{}, Read: d("2026-06-30")}
	a.Trips = []facts.Trip{
		{TripID: "1", Service: d("2026-01-10"), Level: "A0429", Payers: []string{"MCR"}, Chart: d("2026-01-10"), Charged: d("2026-01-11"), Closed: d("2026-03-01"), Outcome: "paid", Crew: []string{"x"},
			Claims:  []facts.Claim{{ClaimID: "c1", Payer: "MCR", Attempt: 1, Sent: d("2026-01-12"), Accepted: d("2026-01-13")}},
			Answers: []facts.Answer{{Day: d("2026-01-26"), Payer: "MCR", Paid: 40000, Banked: d("2026-01-28")}},
			Money:   []facts.Money{pay("2026-01-11", facts.Charge, "", 100000), pay("2026-01-26", facts.Payer, "MCR", -40000), pay("2026-01-26", facts.Contractual, "", -50000), pay("2026-02-20", facts.Patient, "", -10000)}, Billed: d("2026-01-28")},
		{TripID: "2", Service: d("2026-01-20"), Level: "A0428", Payers: []string{"ADV"}, Chart: d("2026-01-20"), Charged: d("2026-01-21"), Crew: []string{"x", "y"}, Papers: []facts.Asked{{Day: d("2026-01-21"), What: "signature"}},
			Claims:  []facts.Claim{{ClaimID: "c2", Payer: "ADV", Attempt: 1, Sent: d("2026-01-25"), Accepted: d("2026-01-26")}},
			Answers: []facts.Answer{{Day: d("2026-02-24"), Payer: "ADV", Denied: true, Reasons: []string{"50"}}, {Day: d("2026-04-10"), Payer: "ADV", Paid: 30000, Banked: d("2026-04-12")}},
			Money:   []facts.Money{pay("2026-01-21", facts.Charge, "", 80000), pay("2026-04-10", facts.Payer, "ADV", -30000), pay("2026-04-10", facts.Contractual, "", -45000)}},
		{TripID: "3", Service: d("2026-02-05"), Level: "A0429", Payers: []string{"MCR"}, Chart: d("2026-02-05"), Charged: d("2026-02-06"), Closed: d("2026-05-01"), Outcome: "written_off",
			Claims: []facts.Claim{{ClaimID: "c3", Payer: "MCR", Attempt: 1, Sent: d("2026-02-07"), Refused: d("2026-02-08"), Withdrawn: d("2026-02-10")}, {ClaimID: "c4", Payer: "MCR", Attempt: 2, Sent: d("2026-02-10")}},
			Money:  []facts.Money{pay("2026-02-06", facts.Charge, "", 90000), pay("2026-04-30", facts.WrittenOff, "", -90000)}},
		{TripID: "4", Service: d("2026-02-07"), NoRide: true, Closed: d("2026-02-09"), Outcome: "cancelled", Payers: []string{}},
	}
	return a
}

func TestByHand(t *testing.T) {
	a := hand()
	f := Filter{AsOf: d("2026-06-30"), From: d("2026-01-01"), To: d("2026-06-30")}
	r := Make(a, f)
	eq := func(what string, got, want any) {
		t.Helper()
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
	}
	eq("rides", r.Rides, 3)
	eq("charged", r.Charged.Cents, 270000)
	eq("collected", r.Collected, 80000)
	eq("open", r.Open, Num{"open", 1, 5000}) // trip 2: 800 - 300 - 450
	eq("decided", *r.Decided, Share{80000, 170000, 47.1})
	eq("first time", *r.FirstTime, *rate(1, 3)) // 1 yes, 2 was denied, 3 was sent back
	eq("denied", *r.Denied, *rate(1, 2))
	eq("after denial", r.After, []Num{{"denied_then/paid", 1, 30000}, {"denied_then/open", 0, 0}, {"denied_then/lost", 0, 0}})
	eq("reasons", r.Reasons, []Reason{{"50", "Not seen as medically necessary", Num{"denied_for/50", 1, 80000}}})
	eq("who has it", len(r.Ages), 1)
	eq("us", r.Ages[0].All, Num{"open/us", 1, 5000})
	eq("papers", *r.Papers, *rate(1, 3))
	eq("claim", *r.Speed.ToClaim.Median, 2) // 2, 5 and 2 days
	// 16 and 80 days, and the third was closed after 85 days without money.
	eq("money", []int{*r.Speed.ToMoney.Median, r.Speed.ToMoney.Done}, []int{80, 2})
	// January brought 500 dollars within 60 days with two trips, February nothing with one.
	c := r.Changed
	eq("change", []int64{c.Was.Cents, c.Is.Cents, c.Volume, c.Mix, c.Rate}, []int64{50000, 0, -25000, 25000, -50000})

	// The same books, looked at on an earlier day.
	f.AsOf = d("2026-02-25")
	r = Make(a, f)
	eq("then: open", r.Open.Cents, 80000+90000) // trip 1 was paid up on February 20
	eq("then: denied", r.After[1], Num{"denied_then/open", 1, 80000})
	who := map[string]int64{}
	for _, x := range r.Ages {
		who[x.Who] = x.All.Cents
	}
	eq("then: who has it", who, map[string]int64{"payer:MCR": 90000, "us": 80000})
	eq("then: decided", r.Decided.Pct, 100.0)
	f.AsOf = d("2026-02-08") // trip 4 is not known to be cancelled yet
	eq("then: rides", Make(a, f).Rides, 4)
}

// random makes trips with everything that can happen, in any order.
func random(seed uint64, n int) *facts.Agency {
	r := rand.New(rand.NewPCG(seed, 3))
	a := &facts.Agency{AgencyID: "A", Read: 20800, Crew: map[string]string{}}
	some := func(after Day, days int) Day {
		if r.IntN(5) == 0 {
			return facts.None
		}
		return after + Day(r.IntN(days))
	}
	for i := range n {
		t := facts.Trip{TripID: fmt.Sprint(i), Service: 20454 + Day(r.IntN(330)), Level: []string{"", "A0428", "A0429", "A0427"}[r.IntN(4)], NoRide: r.IntN(12) == 0, Crew: []string{fmt.Sprint("m", r.IntN(6))}}
		t.Payers = [][]string{{}, {"MCR"}, {"MCR", "MCD"}, {"ADV"}}[r.IntN(4)]
		t.Chart, t.Charged, t.Billed, t.Closed = some(t.Service, 5), some(t.Service, 9), some(t.Service, 90), some(t.Service+30, 200)
		for k, p := range t.Payers {
			t.Claims = append(t.Claims, facts.Claim{ClaimID: "c", Payer: p, Cover: k, Attempt: 1, Sent: some(t.Service, 20), Refused: some(t.Service, 900), Withdrawn: some(t.Service+40, 900), Accepted: some(t.Service, 900), Crossed: k == 1 && r.IntN(2) == 0})
			for range r.IntN(3) {
				t.Answers = append(t.Answers, facts.Answer{Day: t.Service + Day(r.IntN(120)), Payer: p, Denied: r.IntN(3) == 0, Undone: r.IntN(9) == 0, Paid: r.Int64N(50000), Banked: some(t.Service, 200), Reasons: []string{"50", "197"}[:1+r.IntN(2)]})
				if r.IntN(3) == 0 {
					t.Appeals = append(t.Appeals, facts.Appeal{Day: t.Service + Day(r.IntN(200)), Payer: p})
				}
			}
		}
		if t.Charged != facts.None {
			t.Money = append(t.Money, facts.Money{Day: t.Charged, Kind: facts.Charge, Cents: 1 + r.Int64N(200000)})
			for range r.IntN(6) {
				t.Money = append(t.Money, facts.Money{Day: t.Charged + Day(r.IntN(200)), Kind: []string{facts.Payer, facts.Patient, facts.Contractual, facts.WrittenOff, facts.Collections}[r.IntN(5)], Payer: "MCR", Cents: r.Int64N(90000) - 80000})
			}
		}
		if r.IntN(4) == 0 {
			t.Questions = append(t.Questions, facts.Question{Code: "approve_appeal", Opened: t.Service + 3, Closed: some(t.Service+4, 60)})
		}
		if r.IntN(5) == 0 {
			t.Papers = append(t.Papers, facts.Asked{Day: t.Service + 2, What: "signature"})
		}
		a.Trips = append(a.Trips, t)
	}
	a.Clean()
	return a
}

func nums(v reflect.Value, see func(Num)) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			nums(v.Elem(), see)
		}
	case reflect.Struct:
		if x, ok := v.Interface().(Num); ok {
			see(x)
			return
		}
		for i := range v.NumField() {
			nums(v.Field(i), see)
		}
	case reflect.Slice:
		for i := range v.Len() {
			nums(v.Index(i), see)
		}
	}
}

// Every number on a report opens to a list of trips that adds up to it, and the big ones agree with each other.
func TestEverythingAddsUp(t *testing.T) {
	seen := 0
	for seed := range uint64(30) {
		a := random(seed, 400)
		r := rand.New(rand.NewPCG(seed, 4))
		f := Filter{AsOf: 20454 + Day(60+r.IntN(400)), From: 20454, To: 20454 + 330}
		if seed%3 == 1 {
			f.Payer, f.From = []string{"MCR", NoPayer}[r.IntN(2)], 20500
		}
		rep := Make(a, f)
		nums(reflect.ValueOf(*rep), func(n Num) {
			seen++
			list := Trips(a, f, n.Cell)
			var sum int64
			for _, x := range list {
				sum += x.Cents
			}
			if len(list) != n.Trips || sum != n.Cents && sum != -n.Cents {
				t.Fatalf("seed %d, %s: %d trips with %d cents behind %+v", seed, n.Cell, len(list), sum, n)
			}
		})
		if got := rep.Charged.Cents - rep.Taken.Cents - rep.Collected - rep.WrittenOff.Cents - rep.Agencies.Cents; got != rep.Open.Cents-rep.Credits.Cents {
			t.Fatalf("charged less everything is %d, open less credits is %d", got, rep.Open.Cents-rep.Credits.Cents)
		}
		var months, ages, booked int64
		for _, m := range rep.Months {
			months += m.Open.Cents
		}
		for _, x := range rep.Ages {
			var row int64
			for _, g := range x.ByAge {
				row += g.Cents
			}
			if row != x.All.Cents {
				t.Fatal("a row of ages does not add up")
			}
			ages += row
		}
		if len(rep.Booked) > 0 {
			booked = rep.Booked[len(rep.Booked)-1].OpenAfter + rep.Credits.Cents
		}
		if months != rep.Open.Cents || ages != rep.Open.Cents || booked != rep.Open.Cents {
			t.Fatalf("open: %d by month, %d by age, %d by bookings, %d in all", months, ages, booked, rep.Open.Cents)
		}
		if c := rep.Changed; c != nil && c.Volume+c.Mix+c.Rate != c.Is.Cents-c.Was.Cents {
			t.Fatalf("%+v", c)
		}
	}
	if seen < 2000 {
		t.Fatal(seen)
	}
}

// What happens after the day of the report must not change it.
func TestThePastStaysTheSame(t *testing.T) {
	for seed := range uint64(20) {
		a := random(seed, 300)
		day := Day(20454 + 200)
		f := Filter{AsOf: day, From: 20454, To: 20454 + 330}
		cut := func(x Day) Day {
			if x > day {
				return facts.None
			}
			return x
		}
		b := random(seed, 300)
		b.Trips = b.Trips[:0]
		for _, t := range a.Trips { // the same books as they stood that day
			if t.Service > day {
				continue
			}
			t.Chart, t.Charged, t.Billed = cut(t.Chart), cut(t.Charged), cut(t.Billed)
			if t.Closed > day {
				t.Closed, t.NoRide = facts.None, false
			}
			t.Claims, t.Answers, t.Money, t.Questions, t.Papers = append([]facts.Claim{}, t.Claims...), nil, nil, append([]facts.Question{}, t.Questions...), nil
			for i := range t.Claims {
				c := &t.Claims[i]
				c.Sent, c.Refused, c.Withdrawn, c.Accepted = cut(c.Sent), cut(c.Refused), cut(c.Withdrawn), cut(c.Accepted)
			}
			for i := range t.Questions {
				t.Questions[i].Closed = cut(t.Questions[i].Closed)
			}
			orig := a.Trips[0]
			for _, x := range a.Trips {
				if x.TripID == t.TripID {
					orig = x
				}
			}
			t.Appeals = nil
			for _, x := range orig.Appeals {
				if x.Day <= day {
					t.Appeals = append(t.Appeals, x)
				}
			}
			for _, x := range orig.Answers {
				if x.Banked = cut(x.Banked); x.Day <= day {
					t.Answers = append(t.Answers, x)
				}
			}
			for _, x := range orig.Money {
				if x.Day <= day {
					t.Money = append(t.Money, x)
				}
			}
			for _, x := range orig.Papers {
				if x.Day <= day {
					t.Papers = append(t.Papers, x)
				}
			}
			b.Trips = append(b.Trips, t)
		}
		x, y := Count(a, f), Count(b, f)
		for k := range x {
			if x[k] != y[k] {
				t.Fatalf("seed %d, %s: %v now, %v then", seed, k, x[k], y[k])
			}
		}
		if len(x) != len(y) || !reflect.DeepEqual(speed(a, f), speed(b, f)) {
			t.Fatal("the past has changed")
		}
	}
}
