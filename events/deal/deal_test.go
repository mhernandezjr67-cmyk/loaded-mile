package deal

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

var t0 = time.Date(2026, 7, 10, 18, 0, 0, 0, time.UTC)

func h(n float64) time.Time { return t0.Add(time.Duration(n * float64(time.Hour))) }

func list() []Price {
	low := int64(10000)
	return []Price{{PriceID: "ALS", Name: "Ambulance", Per: "hour", Cents: 18500, Nonprofit: &low, Least: 180, Ambulance: true}, {PriceID: "EMT", Name: "EMT", Per: "hour", Cents: 5555, Least: 0}, {PriceID: "TENT", Name: "Tent", Per: "day", Cents: 22500}}
}

func terms() Terms {
	return Terms{Step: 15, FreeCancel: 24, Cancel: "least", PayDays: 30, Deposit: 25, Valid: 30}
}

func facts(posts ...Post) *Facts {
	if posts == nil {
		posts = []Post{{"A", "ALS", 1, h(0), h(4)}}
	}
	return &Facts{Name: "Game", Where: "Field", People: 3000, Host: Host{Name: "Boosters", Phone: "1", Address: "1 Road"}, Posts: posts}
}

func code(err error) string {
	var n *No
	if errors.As(err, &n) {
		return n.Code
	}
	return fmt.Sprint(err)
}

type event struct {
	State
	t *testing.T
}

func (e *event) do(a Act) {
	e.t.Helper()
	s, err := e.Do(a)
	if err != nil {
		e.t.Fatalf("%s: %v", a.Kind, err)
	}
	e.State = s
}

func (e *event) no(want string, a Act) {
	e.t.Helper()
	before := fmt.Sprintf("%+v", e.State)
	if _, err := e.Do(a); code(err) != want {
		e.t.Fatalf("%s: %v, want %s", a.Kind, err, want)
	}
	if fmt.Sprintf("%+v", e.State) != before {
		e.t.Fatalf("%s: a refused act changed something", a.Kind)
	}
}

func agreed(t *testing.T, f *Facts, tm Terms) *event {
	e := &event{t: t}
	if err := f.Check(list()); err != nil {
		t.Fatal(err)
	}
	e.do(Act{Kind: "ask", Facts: f})
	e.do(Act{Kind: "quote", Paper: Quote(f, 1, list(), tm, "Q1", "2026-06-01", "2026-07-01")})
	e.do(Act{Kind: "agree", Agreed: &Agreed{"Q1", "Sam", "2026-06-02", "Binder"}})
	return e
}

func (e *event) work(unit string, from, to float64, away ...Away) {
	e.t.Helper()
	e.do(Act{Kind: "worked", Unit: unit, Worked: &Worked{Arrived: h(from), Released: h(to), Away: away}})
}

func (e *event) bill() int64 {
	e.t.Helper()
	p, err := e.Invoice("INV", "2026-07-12", "2026-08-11", "")
	if err != nil {
		e.t.Fatal(err)
	}
	return p.Cents
}

func TestWhatItCosts(t *testing.T) {
	good := facts()
	good.Host.Nonprofit = true
	emt := facts(Post{"A", "EMT", 1, h(0), h(4)})
	for _, x := range []struct {
		what     string
		f        *Facts
		from, to float64
		away     []Away
		cents    int64
	}{
		{"four hours", facts(), 0, 4, nil, 4 * 18500},
		{"a begun quarter counts", facts(), 0, 4 + 1.0/60, nil, 4*18500 + 4625},
		{"three hours at least", facts(), 0, 1, nil, 3 * 18500},
		{"a nonprofit", good, 0, 4, nil, 4 * 10000},
		{"no least hours", emt, 0, 0.5, nil, 2778}, // half of 55.55 is 27.775
		{"away for an hour", facts(), 0, 4, []Away{{h(1), h(2), "Emergency"}}, 3 * 18500},
		{"away most of the least hours", facts(), 0, 3, []Away{{h(0.5), h(3), "Emergency"}}, 9250},
		{"twice away", facts(), -0.5, 5, []Away{{h(3), h(3.5), "Emergency"}, {h(1), h(1.5), "Emergency"}}, 9 * 9250},
	} {
		e := agreed(t, x.f, terms())
		e.work("A/1", x.from, x.to, x.away...)
		if got := e.bill(); got != x.cents {
			t.Errorf("%s: %d, want %d", x.what, got, x.cents)
		}
	}
	e := agreed(t, facts(Post{"A", "ALS", 2, h(0), h(4)}, Post{"B", "TENT", 1, h(0), h(8)}), terms())
	if q := e.Quoted(); q.Cents != 8*18500+22500 || q.Deposit != 42625 || len(q.Lines) != 3 {
		t.Errorf("%+v", q)
	}
	e.work("A/1", 0, 4)
	if _, err := e.Invoice("", "", "", ""); code(err) != "hours_missing" || err.Error() != "Nobody wrote down the hours of A/2, B/1." {
		t.Error(err)
	}
	if q := Quote(facts(), 1, list(), Terms{Step: 1, Deposit: 33}, "", "", ""); q.Deposit != 24420 {
		t.Error(q.Deposit)
	}
	if q := Quote(emt, 1, list(), Terms{Step: 1, Deposit: 33}, "", "", ""); q.Deposit != 7333 { // 7332.6
		t.Error(q.Deposit)
	}
}

func TestCancelling(t *testing.T) {
	all := terms()
	all.Cancel = "all"
	none := terms()
	none.Cancel = "none"
	two := facts(Post{"A", "ALS", 2, h(0), h(5)}, Post{"B", "ALS", 1, h(48), h(53)}, Post{"C", "TENT", 1, h(0), h(5)})
	for _, x := range []struct {
		what  string
		tm    Terms
		by    string
		at    float64
		cents int64 // -1: nothing to charge
	}{
		{"early", terms(), "host", -25, -1},
		{"exactly in time", terms(), "host", -24, -1},
		{"a minute late", terms(), "host", -24 + 1.0/60, 2 * 3 * 18500}, // the second day is still free
		{"all of it", all, "host", -1, 2*5*18500 + 22500},
		{"never charged", none, "host", -1, -1},
		{"the agency cancelled", all, "agency", -1, -1},
		{"after the first day began", terms(), "host", 30, 3 * 3 * 18500},
	} {
		e := agreed(t, two, x.tm)
		e.do(Act{Kind: "cancel", Cancelled: &Cancelled{x.by, h(x.at), "Rain"}})
		p, err := e.Invoice("", "", "", "")
		if x.cents < 0 && code(err) != "nothing_to_charge" || x.cents >= 0 && (err != nil || p.Cents != x.cents) {
			t.Errorf("%s: %+v %v", x.what, p, err)
		}
	}
	// They ask for much more, nobody signs that, and then they cancel: what they signed counts.
	e := agreed(t, facts(Post{"A", "ALS", 1, h(0), h(5)}), all)
	e.do(Act{Kind: "change", Why: "A larger crowd", Facts: facts(Post{"A", "ALS", 4, h(0), h(9)})})
	e.do(Act{Kind: "cancel", Cancelled: &Cancelled{"host", h(-1), "Rain"}})
	if p, err := e.Invoice("", "", "", ""); err != nil || p.Cents != 5*18500 || len(p.Lines) != 1 {
		t.Errorf("%+v %v", p, err)
	}
	e = &event{t: t}
	e.do(Act{Kind: "ask", Facts: facts()})
	e.do(Act{Kind: "cancel", Cancelled: &Cancelled{"host", h(-1), "Rain"}})
	if _, err := e.Invoice("", "", "", ""); code(err) != "not_agreed" {
		t.Error("something is charged that nobody agreed to", err)
	}
	e = agreed(t, facts(), terms())
	e.work("A/1", 0, 4)
	e.no("too_late", Act{Kind: "cancel", Cancelled: &Cancelled{"host", h(1), "Rain"}})
}

func TestTheOrderOfThings(t *testing.T) {
	e := &event{t: t}
	e.no("not_found", Act{Kind: "quote"})
	e.do(Act{Kind: "ask", Facts: facts()})
	e.no("already_there", Act{Kind: "ask", Facts: facts()})
	yes := func(q, on string) Act { return Act{Kind: "agree", Agreed: &Agreed{q, "Sam", on, "Binder"}} }
	e.no("not_quoted", yes("Q1", "2026-06-02"))
	e.do(Act{Kind: "quote", Paper: Quote(&e.Facts, 1, list(), terms(), "Q1", "2026-06-01", "2026-07-01")})
	e.no("bad_date", yes("Q1", "2026-05-31"))
	e.no("why", yes("Q1", "2026-07-02"))
	e.no("missing", Act{Kind: "agree", Agreed: &Agreed{"Q1", " ", "2026-06-02", "Binder"}})
	e.no("missing", Act{Kind: "agree", Agreed: &Agreed{"Q1", "Sam", "2026-06-02", ""}})
	e.do(yes("Q1", "2026-07-01"))
	e.no("too_late", Act{Kind: "decline", Why: "x"})
	hold := Act{Kind: "hold", Unit: "A/1", Hold: &Hold{ShiftID: "S", Vehicle: "Medic 1"}}
	e.no("not_found", Act{Kind: "hold", Unit: "A/2", Hold: hold.Hold})
	e.do(hold)
	e.no("already_there", hold)
	other := facts(Post{"B", "ALS", 1, h(0), h(4)})
	e.no("held", Act{Kind: "change", Facts: other})
	e.do(Act{Kind: "let_go", Unit: "A/1"})
	e.no("not_found", Act{Kind: "let_go", Unit: "A/1"})
	e.do(Act{Kind: "change", Facts: other})
	if e.Firm() || e.Offer() != nil {
		t.Fatal("an old quote still counts after the request changed")
	}
	e.no("not_quoted", yes("Q1", "2026-06-02"))
	e.work("B/1", 0, 4)
	if _, err := e.Invoice("", "", "", ""); code(err) != "not_agreed" {
		t.Fatal("a price nobody agreed to is charged", err)
	}
	// The new price list does not change what was agreed.
	dear := list()
	dear[0].Cents = 99999
	e.do(Act{Kind: "quote", Paper: Quote(&e.Facts, 2, list(), terms(), "Q2", "2026-06-05", "2026-07-05")})
	e.do(yes("Q2", "2026-06-06"))
	e.do(Act{Kind: "quote", Paper: Quote(&e.Facts, 2, dear, terms(), "Q3", "2026-06-07", "2026-07-07")})
	inv, err := e.Invoice("INV1", "2026-07-12", "2026-08-11", "")
	if err != nil || inv.Cents != 74000 {
		t.Fatal(inv, err)
	}
	e.do(Act{Kind: "invoice", Paper: inv})
	e.no("already_there", Act{Kind: "invoice", Paper: inv})
	e.no("too_late", Act{Kind: "worked", Unit: "B/1", Worked: &Worked{Arrived: h(0), Released: h(5)}})
	e.no("too_late", Act{Kind: "change", Facts: facts()})
	pay := func(c int64) Act { return Act{Kind: "pay", Payment: &Payment{c, "2026-07-20", "Check 1"}} }
	e.no("missing", pay(0))
	e.no("bad_value", pay(-1))
	e.do(pay(80000))
	if e.Owed() != -6000 {
		t.Fatal(e.Owed())
	}
	e.no("bad_value", pay(-80001))
	e.do(pay(-6000))
	e.no("not_found", Act{Kind: "credit", Paper: &Paper{Kind: "credit", Of: "INV9"}})
	e.do(Act{Kind: "credit", Paper: &Paper{Number: "CR1", Kind: "credit", Of: "INV1", Cents: 74000}})
	if e.Owed() != -74000 || e.Billed() != nil {
		t.Fatal(e.Owed())
	}
	e.work("B/1", 0, 5)
	inv, _ = e.Invoice("INV2", "", "", "")
	e.do(Act{Kind: "invoice", Paper: inv})
	if e.Owed() != 18500 {
		t.Fatal(e.Owed())
	}
	e.no("bad_kind", Act{Kind: "sing"})
}

func TestHoursThatCannotBe(t *testing.T) {
	e := agreed(t, facts(), terms())
	w := func(w Worked) Act { return Act{Kind: "worked", Unit: "A/1", Worked: &w} }
	e.no("bad_time", w(Worked{Arrived: h(4), Released: h(0)}))
	e.no("why", w(Worked{Arrived: h(0), Released: h(10.1)}))
	e.do(w(Worked{Arrived: h(0), Released: h(10.1), Note: "The game went on"}))
	for _, a := range [][]Away{{{h(-1), h(1), "x"}}, {{h(1), h(5), "x"}}, {{h(2), h(1), "x"}}, {{h(1), h(2), " "}}, {{h(1), h(2), "x"}, {h(1.5), h(3), "x"}}} {
		e.no("bad_time", w(Worked{Arrived: h(0), Released: h(4), Away: a}))
	}
}

func TestRequests(t *testing.T) {
	for want, change := range map[string]func(f *Facts){"missing": func(f *Facts) { f.Host.Address = " " }, "bad_value": func(f *Facts) { f.Posts[0].PriceID = "X" }, "bad_time": func(f *Facts) { f.Posts[0].End = h(25) }} {
		f := facts()
		change(f)
		if err := f.Check(list()); code(err) != want {
			t.Errorf("%s: %v", want, err)
		}
	}
	for _, f := range []*Facts{facts(Post{"A", "ALS", 0, h(0), h(4)}), facts(Post{"A", "ALS", 1, h(0), h(4)}, Post{"A", "ALS", 1, h(0), h(4)}), facts(Post{"A/B", "ALS", 1, h(0), h(4)})} {
		if err := f.Check(list()); code(err) != "bad_value" {
			t.Errorf("%+v: %v", f.Posts, err)
		}
	}
	g := Guide{Each: 5000, From: 1000}
	for people, n := range map[int]int{0: 0, 999: 0, 1000: 1, 5000: 1, 5001: 2, 12000: 3} {
		if g.Needs(people) != n {
			t.Error(people, g.Needs(people))
		}
	}
	for n, f := range map[int]*Facts{
		2: facts(Post{"A", "ALS", 2, h(0), h(4)}, Post{"B", "ALS", 1, h(1), h(2)}),
		1: facts(Post{"A", "ALS", 2, h(0), h(4)}, Post{"B", "ALS", 1, h(3), h(6)}),
		0: facts(Post{"A", "EMT", 2, h(0), h(4)}, Post{"B", "ALS", 1, h(1), h(4)}),
		3: facts(Post{"A", "ALS", 3, h(0), h(4)}, Post{"B", "ALS", 4, h(24), h(28)}),  // nobody is there in the night
		4: facts(Post{"A", "ALS", 4, h(0), h(4)}, Post{"B", "TENT", 1, h(-20), h(4)}), // only a tent stands there before
	} {
		if got := f.Least(list()); got != n {
			t.Errorf("%d at least, not %d: %+v", n, got, f.Posts)
		}
	}
}

// Ten thousand invoices are worked out again minute by minute: each minute present is counted, then rounded and priced.
func TestInvoicesAgainMinuteByMinute(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 10000 {
		step, least, cents := []int{1, 6, 15, 30, 60}[r.IntN(5)], r.IntN(5)*30, int64(1000+r.IntN(30000))
		prices := []Price{{PriceID: "ALS", Name: "A", Per: "hour", Cents: cents, Least: least, Ambulance: true}}
		f := facts()
		e := &event{t: t}
		e.do(Act{Kind: "ask", Facts: f})
		e.do(Act{Kind: "quote", Paper: Quote(f, 1, prices, Terms{Step: step}, "Q1", "2026-06-01", "2026-07-01")})
		e.do(Act{Kind: "agree", Agreed: &Agreed{"Q1", "Sam", "2026-06-02", "Binder"}})
		from, long := r.IntN(120)-60, r.IntN(480)
		m := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
		var away []Away
		here := make([]bool, max(long, least))
		for i := range here {
			here[i] = true
		}
		for at := r.IntN(200); at < long && r.IntN(3) > 0; {
			end := min(at+r.IntN(100), long)
			away = append(away, Away{m(from + at), m(from + end), "Emergency"})
			for i := at; i < end; i++ {
				here[i] = false
			}
			at = end + r.IntN(60)
		}
		e.do(Act{Kind: "worked", Unit: "A/1", Worked: &Worked{Arrived: m(from), Released: m(from + long), Away: away}})
		n := 0
		for _, x := range here {
			if x {
				n++
			}
		}
		for n%step != 0 {
			n++
		}
		want := int64(math.Floor(float64(n)/60*float64(cents) + 0.5 + 1e-9))
		p, err := e.Invoice("", "", "", "")
		if want == 0 && code(err) == "nothing_to_charge" {
			continue
		}
		if err != nil || p.Cents != want {
			t.Fatalf("step %d, least %d, %d cents, %d minutes, away %v: %v %v, want %d", step, least, cents, long, away, p, err, want)
		}
	}
}
