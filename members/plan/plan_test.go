package plan

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func inOrder() *Program {
	return &Program{AgencyID: "BAY", Name: "P", Terms: Terms{Emergency: true, NonEmergency: true, UninsuredOff: 40, MostPeople: 4}, ApprovedOn: "2026-06-01", Contract: "2026-05-01", ReviewedOn: "2026-12-01",
		Areas:   []Area{{AreaID: "R", Name: "Ridge County", Kind: "county", PermittedBy: "Judge", PermittedOn: "2026-05-01", Primary: true}, {AreaID: "E", Name: "Elmer", Kind: "town", PermittedBy: "Mayor", PermittedOn: "2026-05-01", NoticeSentOn: "2026-10-01"}},
		Adverts: []Advert{{"Flyer", "2026-10-01"}}, Bonds: []Bond{{Number: "B1", Cents: 1_000_000, From: "2026-10-01", To: "2028-01-31"}},
		Periods: []Period{{PeriodID: "2027", EnrollFrom: "2026-11-15", EnrollTo: "2027-10-31", CoverFrom: "2027-01-01", CoverTo: "2027-12-31", Prices: map[string]int64{"household": 7300, "person": 5000}, DatesSentOn: "2026-10-01"}}}
}

func codes(l []Issue, weight string) string {
	var out []string
	for _, i := range l {
		if i.Weight == weight {
			c := i.Code
			if i.AreaID != "" {
				c += ":" + i.AreaID
			}
			out = append(out, c)
		}
	}
	return strings.Join(out, " ")
}

func TestIssues(t *testing.T) {
	const day = "2027-02-01"
	p := inOrder()
	if err := p.Check(); err != nil {
		t.Fatal(err)
	}
	if got := codes(p.Issues(&p.Periods[0], day, 0), "stop") + codes(p.Issues(&p.Periods[0], day, 0), "act"); got != "total_not_sent" {
		t.Fatalf("a program in order has %q", got)
	}
	for want, change := range map[string]func(*Program){
		"not_approved":        func(p *Program) { p.ApprovedOn = "" },
		"contract_not_sent":   func(p *Program) { p.Contract = "" },
		"no_area":             func(p *Program) { p.Areas = nil },
		"no_permission:R":     func(p *Program) { p.Areas[0].PermittedOn = "" },
		"primary_not_told:E":  func(p *Program) { p.Areas[1].NoticeSentOn = "" },
		"primary_told_late:E": func(p *Program) { p.Areas[1].NoticeSentOn = "2026-10-17" }, // 29 days before
		"advert_not_sent":     func(p *Program) { p.Adverts[0].SentOn = "" },
		"advert_sent_late":    func(p *Program) { p.Adverts[0].SentOn = "2026-11-01" },
		"no_bond":             func(p *Program) { p.Bonds[0].To = "2027-01-31" },
	} {
		p := inOrder()
		change(p)
		if got := codes(p.Issues(&p.Periods[0], day, 0), "stop"); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	later := inOrder()
	later.Areas[0].PermittedOn = "2026-12-20" // sold there from that day, not before (stress/FINDINGS.md 22)
	if got := codes(later.Issues(&later.Periods[0], "2026-12-19", 0), "stop"); got != "no_permission:R" {
		t.Errorf("the day before the permission: %q", got)
	}
	if got := codes(later.Issues(&later.Periods[0], "2026-12-20", 0), "stop"); got != "" {
		t.Errorf("on the day of the permission: %q", got)
	}
	p.Areas[1].NoticeSentOn = "2026-10-16" // exactly 30 days before
	if got := codes(p.Issues(&p.Periods[0], day, 0), "stop"); got != "" {
		t.Errorf("30 days before was refused: %q", got)
	}
	if got := codes(p.Issues(&p.Periods[0], day, 1_000_001), "stop"); got != "bond_too_small" {
		t.Errorf("money above the bond: %q", got)
	}
	p.Bonds = []Bond{{Cents: 5_000_000, From: "2026-01-01", To: "2028-01-01", SelfInsured: true}}
	if got := codes(p.Issues(&p.Periods[0], day, 0), "stop"); got != "no_bond" {
		t.Errorf("a private agency insured itself: %q", got)
	}
	p.Government = true
	if got := codes(p.Issues(&p.Periods[0], day, 0), "stop"); got != "" {
		t.Errorf("a government could not insure itself: %q", got)
	}
	if got := codes(inOrder().Issues(&p.Periods[0], "2027-11-01", 0), "act"); !strings.Contains(got, "list_not_sent") {
		t.Errorf("nobody asked for the list: %q", got)
	}
	p = inOrder()
	p.Periods[0].CoverTo = "2028-01-01"
	if p.Check() == nil {
		t.Error("a year and a day was taken")
	}
	p.Periods[0].CoverFrom, p.Periods[0].CoverTo = "2028-02-29", "2029-02-28"
	if err := p.Check(); err != nil {
		t.Errorf("a year from a leap day: %v", err)
	}
}

func TestFee(t *testing.T) {
	x := &inOrder().Periods[0]
	for from, want := range map[string]int64{"2026-11-20": 7300, "2027-01-01": 7300, "2027-01-02": 7280, "2027-07-02": 3660, "2027-12-31": 20} {
		if got := Fee(7300, x, from); got != want {
			t.Errorf("from %s: %d, want %d", from, got, want)
		}
	}
	// Never more than the fair share, on any day and at any price.
	for d, day := 0, x.CoverFrom; day <= x.CoverTo; d, day = d+1, Add(day, 1) {
		for _, price := range []int64{1, 99, 6500, 123457} {
			if f := Fee(price, x, day); f*365 > price*int64(365-d) || (f+1)*365 <= price*int64(365-d) {
				t.Fatalf("%s at %d: %d", day, price, f)
			}
		}
	}
}

func house(p *Program, t *testing.T) Held {
	t.Helper()
	m := Membership{AgencyID: "BAY", MembershipID: "M1", PeriodID: "2027", AreaID: "R", Kind: "household", Address: "1 Elm", NoMedicaid: true, EnrolledOn: "2027-01-10",
		People: []Person{{Name: "Stroud, Ada", DOB: "1950-03-04", Medicare: true}, {Name: "Stroud, Milo", DOB: "1985-06-07"}}}
	if err := p.Enroll(&m, "2027-02-01", 0); err != nil {
		t.Fatal(err)
	}
	return Held{Membership: m, Paid: []Paid{{"2027-01-10", m.FeeCents}}}
}

func TestEnroll(t *testing.T) {
	p := inOrder()
	h := house(p, t)
	if h.FeeCents != 7300*356/365 || h.CoverFrom != "2027-01-10" || h.CoverTo != "2027-12-31" {
		t.Errorf("%+v", h.Membership)
	}
	for what, change := range map[string]func(*Membership){
		"Medicaid":         func(m *Membership) { m.People[1].Medicaid = true },
		"nobody asked":     func(m *Membership) { m.NoMedicaid = false },
		"nobody":           func(m *Membership) { m.People = nil },
		"the same twice":   func(m *Membership) { m.People[1] = m.People[0] },
		"too many":         func(m *Membership) { m.Kind = "person" },
		"unborn":           func(m *Membership) { m.People[1].DOB = "2027-05-01" },
		"no such area":     func(m *Membership) { m.AreaID = "X" },
		"no such year":     func(m *Membership) { m.PeriodID = "2028" },
		"no such kind":     func(m *Membership) { m.Kind = "gold" },
		"before enrolling": func(m *Membership) { m.EnrolledOn = "2026-11-14" },
		"tomorrow":         func(m *Membership) { m.EnrolledOn = "2027-02-02" },
		"no address":       func(m *Membership) { m.Address = " " },
	} {
		m := h.Membership
		m.People = append([]Person{}, h.People...)
		change(&m)
		if err := p.Enroll(&m, "2027-02-01", 0); err == nil {
			t.Errorf("%s was taken", what)
		}
	}
	m := h.Membership
	if err := p.Enroll(&m, "2027-02-01", 1_000_000-m.FeeCents+1); err == nil {
		t.Error("the bond was passed")
	}
	if err := p.Enroll(&m, "2027-02-01", 1_000_000-m.FeeCents); err != nil {
		t.Error(err)
	}
}

func TestDecide(t *testing.T) {
	p := inOrder()
	h := house(p, t)
	ride := Trip{TripID: "T1", PatientName: "Ada Stroud", PatientDOB: "1950-03-04", TripDate: "2027-03-01", Emergency: true, Payer: "medicare", Decided: true, Need: "yes", CoinsuranceCents: 9000, NotCoveredCents: 1200, ChargeCents: 100000}
	for _, x := range []struct {
		what   string
		change func(*Trip, *Held, *Program)
		out    string
		waive  int64
	}{
		{"a member", func(*Trip, *Held, *Program) {}, "waive share", 9000},
		{"the first day", func(t *Trip, _ *Held, _ *Program) { t.TripDate = "2027-01-11" }, "waive share", 9000},
		{"the day it was paid", func(t *Trip, _ *Held, _ *Program) { t.TripDate = "2027-01-10" }, "bill fee_not_paid", 0},
		{"the day before", func(t *Trip, _ *Held, _ *Program) { t.TripDate = "2027-01-09" }, "bill not_that_day", 0},
		{"the last day", func(t *Trip, _ *Held, _ *Program) { t.TripDate = "2027-12-31" }, "waive share", 9000},
		{"a day too late", func(t *Trip, _ *Held, _ *Program) { t.TripDate = "2028-01-01" }, "bill not_that_day", 0},
		{"after it ended", func(_ *Trip, h *Held, _ *Program) { h.EndedOn = "2027-02-28" }, "bill not_that_day", 0},
		{"after she left", func(_ *Trip, h *Held, _ *Program) { h.People[0].LeftOn = "2027-02-28" }, "bill not_that_day", 0},
		{"part of the fee", func(_ *Trip, h *Held, _ *Program) { h.Paid[0].Cents-- }, "bill fee_not_paid", 0},
		{"the fee was given back", func(_ *Trip, h *Held, _ *Program) { h.Paid = append(h.Paid, Paid{"2027-02-01", -100}) }, "bill fee_not_paid", 0},
		{"another birth date", func(t *Trip, _ *Held, _ *Program) { t.PatientDOB = "1951-03-04" }, "person birth_date", 0},
		{"no birth date", func(t *Trip, _ *Held, _ *Program) { t.PatientDOB = "" }, "person birth_date", 0},
		{"a stranger", func(t *Trip, _ *Held, _ *Program) { t.PatientName = "Oakes, Percy" }, "bill not_a_member", 0},
		{"a middle name and a suffix", func(t *Trip, _ *Held, _ *Program) { t.PatientName = "STROUD Jr., ADA MARIE" }, "waive share", 9000},
		{"Medicaid", func(t *Trip, _ *Held, _ *Program) { t.Payer = "medicaid" }, "person medicaid", 0},
		{"the insurer has not answered", func(t *Trip, _ *Held, _ *Program) { t.Decided = false }, "wait insurance_first", 0},
		{"not needed", func(t *Trip, _ *Held, _ *Program) { t.Need = "no" }, "bill not_needed", 0},
		{"nobody said", func(t *Trip, _ *Held, _ *Program) { t.Need = "unknown" }, "person need_unknown", 0},
		{"planned rides are not covered", func(t *Trip, _ *Held, p *Program) { t.Emergency, p.Terms.NonEmergency = false, false }, "bill kind_not_covered", 0},
		{"nobody insures her", func(t *Trip, _ *Held, _ *Program) { t.Payer = "none" }, "waive uninsured", 40000},
		{"nobody insures her and nothing is off", func(t *Trip, _ *Held, p *Program) { t.Payer, p.Terms.UninsuredOff = "none", 0 }, "bill not_insured", 0},
		{"her rides are used", func(_ *Trip, _ *Held, p *Program) { p.Terms.TripsPerYear = 2 }, "bill trips_used", 0},
		{"one ride is left", func(_ *Trip, _ *Held, p *Program) { p.Terms.TripsPerYear = 3 }, "waive share", 9000},
	} {
		q, m, g := ride, h, inOrder()
		m.People, m.Paid = append([]Person{}, h.People...), append([]Paid{}, h.Paid...)
		x.change(&q, &m, g)
		all := q.CoinsuranceCents + q.NotCoveredCents
		if q.Payer == "none" {
			all = q.ChargeCents
		}
		a := g.Decide(&q, []Held{m}, func(string) int { return 2 })
		if a.Outcome+" "+a.Code != x.out || a.WaiveCents != x.waive || a.WaiveCents+a.OweCents != all {
			t.Errorf("%s: %+v, want %s and %d", x.what, a, x.out, x.waive)
		}
	}
	// Of two memberships, the paid one counts, whichever is read first.
	late := h
	late.MembershipID, late.Paid = "M2", nil
	for _, l := range [][]Held{{h, late}, {late, h}} {
		if a := p.Decide(&ride, l, func(string) int { return 0 }); a.MembershipID != "M1" || a.Outcome != "waive" {
			t.Errorf("%+v", a)
		}
	}
}

func TestKey(t *testing.T) {
	for a, b := range map[string]string{"Stroud, Ada": "Ada Marie Stroud", "O'Neil, Ann": "ONEIL, ANN B", "Núñez, José": "Jose Nunez", "Vance Jr, Bo": "Bo Vance Jr."} {
		if Key(a, "") != Key(b, "") {
			t.Errorf("%s is %s, %s is %s", a, Key(a, ""), b, Key(b, ""))
		}
	}
	if Key("Stroud, Ada", "") == Key("Stroud, Adam", "") {
		t.Error("Ada and Adam are the same")
	}
}

// Made-up members ride at a known rate. The test has to find it, and has to warn only
// when the fees are below it.
func TestFederal(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 9))
	x := &inOrder().Periods[0]
	for _, fee := range []int64{2000, 9000} {
		var held []Held
		var uses []Use
		for range 2000 {
			h := Held{Membership: Membership{CoverFrom: x.CoverFrom, CoverTo: x.CoverTo, People: []Person{{Medicare: r.IntN(2) == 0}, {}}}, Paid: []Paid{{"2027-01-01", fee}}}
			for k := range h.People {
				if r.Float64() < .25 { // $100 for one in four people a year is $50 for a household
					uses = append(uses, Use{Add(x.CoverFrom, r.IntN(365)), 10000, h.People[k].Medicare, true})
				}
			}
			held = append(held, h)
		}
		today, past := "2027-09-28", []Use{}
		for _, u := range uses {
			if u.TripDate <= today {
				past = append(past, u)
			}
		}
		for _, q := range Tests(x, held, past, today, 60) {
			per := q.ExpectCents / int64(q.Memberships)
			want := int64(5000)
			if q.Who == "medicare" {
				want = 2500 // one person in the household, with half of its fee
			}
			if per < want*88/100 || per > want*112/100 {
				t.Errorf("%s: %d expected for each membership, want about %d", q.Who, per, want)
			}
			if s := map[int64]string{2000: "below", 9000: "covered"}[fee]; q.State != s {
				t.Errorf("%s with a fee of %d: %s", q.Who, fee, q.State)
			}
		}
	}
	if q := Tests(x, []Held{{Membership: Membership{CoverFrom: x.CoverFrom, CoverTo: x.CoverTo, People: []Person{{}}}}}, nil, "2027-02-01", 60)[0]; q.State != "too_early" {
		t.Errorf("%+v", q)
	}
}
