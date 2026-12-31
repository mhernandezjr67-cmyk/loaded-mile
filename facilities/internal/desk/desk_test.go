package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"loadedmile/facilities/internal/owes"
	"loadedmile/facilities/internal/scratch"
)

type bench struct {
	*testing.T
	ctx      context.Context
	s        *Service
	mu       sync.Mutex
	now      time.Time
	one, two *Who
	biller   *Who
	n        int
}

func (b *bench) at(s string) {
	b.Helper()
	loc, _ := time.LoadLocation("America/Chicago")
	n, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	b.ok(err)
	b.mu.Lock()
	b.now = n
	b.mu.Unlock()
}

func (b *bench) ok(err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}

func (b *bench) no(err error, code string) {
	b.Helper()
	var p *Problem
	if !errors.As(err, &p) || p.Code != code {
		b.Fatalf("got %v, wanted the refusal %q", err, code)
	}
}

func start(t *testing.T) *bench {
	b := &bench{T: t, ctx: context.Background()}
	dsn := scratch.DB(t)
	for range 2 {
		b.ok(Migrate(b.ctx, dsn))
	}
	b.at("2026-03-10 09:00")
	var err error
	b.s, err = Open(b.ctx, dsn, func() time.Time { b.mu.Lock(); defer b.mu.Unlock(); return b.now })
	b.ok(err)
	t.Cleanup(b.s.DB.Close)
	for _, id := range []string{"AAA", "BBB"} {
		b.ok(b.s.AddAgency(b.ctx, Agency{ID: id, Name: id + " EMS", BilledThrough: "2026-02-28"}))
	}
	all := map[string][]string{"*": {Look, Work, Approve}}
	b.one, b.two = &Who{"u1", "One", all}, &Who{"u2", "Two", all}
	b.biller = &Who{"u3", "Bill", map[string][]string{"AAA": {Look, Work}}}
	b.take(Feed{Facilities: []Facility{{FacilityID: "N1", Version: 1, Name: "Oak Home", Kind: "nursing_home"}, {FacilityID: "N2", Version: 1, Name: "Elm Home", Kind: "nursing_home"},
		{FacilityID: "H1", Version: 1, Name: "County Hospital", Kind: "hospital", PublicEntity: true}, {FacilityID: "H2", Version: 1, Name: "Monthly Hospital", Kind: "hospital", PublicEntity: true, MonthlyBoard: true}}})
	return b
}

func (b *bench) take(f Feed) *Taken {
	b.Helper()
	b.n++
	if f.MessageID == "" {
		f.MessageID = fmt.Sprintf("m%d", b.n)
	}
	if f.AgencyID == "" {
		f.AgencyID = "AAA"
	}
	r, err := b.s.Take(b.ctx, &f)
	b.ok(err)
	return r
}

func (b *bench) contract(facility string, t Terms) {
	b.Helper()
	id, err := b.s.Propose(b.ctx, b.one, "AAA", Contract{FacilityID: facility, StartsOn: "2026-01-01", Terms: t})
	b.ok(err)
	b.no(b.s.DecideContract(b.ctx, b.one, "AAA", id, true), "second_person")
	b.no(b.s.DecideContract(b.ctx, b.biller, "AAA", id, true), "not_allowed")
	b.ok(b.s.DecideContract(b.ctx, b.two, "AAA", id, true))
}

func yes() *bool { v := true; return &v }

// visit is a doctor visit during a Part A stay: the nursing home owes for it.
func visit(id string, version int64, facility string, papers ...string) Trip {
	t := Trip{TripID: id, Version: version, Patient: "Test Person", Level: "A0428", MilesTenths: 105, Facts: owes.Facts{ServiceDate: "2026-03-05", PayerKind: "medicare", Purpose: "doctor_visit", MedicallyNecessary: yes(),
		From: owes.Place{Kind: "nursing_home", FacilityID: facility}, To: owes.Place{Kind: "doctor_office"}, Stays: []owes.Stay{{Kind: "snf_part_a", FacilityID: facility, From: "2026-03-01"}}}}
	for _, p := range papers {
		t.Facts.Documents = append(t.Facts.Documents, owes.Document{DocumentID: "doc-" + id + "-" + p, Kind: p})
	}
	return t
}

func inpatient(id, hospital string) Trip {
	t := visit(id, 1, hospital, "stay_record")
	t.Facts.Purpose, t.Facts.From.Kind = "test_during_stay", "hospital"
	t.Facts.Stays[0].Kind = "hospital_inpatient"
	return t
}

var list = Terms{LevelCents: map[string]int64{"A0428": 90000}, MileCents: 2000, DueDays: 30, CostCents: map[string]int64{"A0428": 40000}, CostMileCents: 700}

func (b *bench) state(id string) string {
	b.Helper()
	var s string
	b.ok(b.s.In(b.ctx, "AAA", func(t *Tx) error {
		_, err := t.one("SELECT state FROM trips WHERE agency_id='AAA' AND trip_id=$1", []any{id}, &s)
		return err
	}))
	return s
}

func (b *bench) events(typ string) (out []map[string]any) {
	b.Helper()
	l, err := b.s.Events(b.ctx, "AAA", 1000)
	b.ok(err)
	for _, e := range l {
		if e.Type == typ {
			var m map[string]any
			b.ok(json.Unmarshal(e.Body, &m))
			out = append(out, m)
		}
	}
	return
}

func (b *bench) invoice(facility string) *Invoice {
	b.Helper()
	p, err := b.s.Account(b.ctx, b.one, "AAA", facility)
	b.ok(err)
	if len(p.Invoices) == 0 {
		b.Fatalf("%s has no invoice", facility)
	}
	return &p.Invoices[0]
}

// send bills everything ready for a facility on April 1.
func (b *bench) send(facility string) *Invoice {
	b.Helper()
	b.at("2026-04-01 06:00")
	_, err := b.s.DraftDue(b.ctx, "AAA")
	b.ok(err)
	_, err = b.s.Send(b.ctx, b.one, "AAA", b.invoice(facility).ID)
	b.ok(err)
	return b.invoice(facility)
}

func TestTripToInvoice(t *testing.T) {
	b := start(t)
	if r := b.take(Feed{MessageID: "x", Trips: []Trip{visit("t1", 1, "N1")}}); r.States["proof"] != 1 {
		t.Fatalf("%+v", r)
	}
	if r := b.take(Feed{MessageID: "x", Trips: []Trip{visit("t1", 1, "N1")}}); r.Trips != 1 { // the same answer again
		t.Fatalf("%+v", r)
	}
	_, err := b.s.Take(b.ctx, &Feed{MessageID: "x", AgencyID: "AAA"})
	b.no(err, "message_changed")
	if len(b.events("facility.owes")) != 1 {
		t.Fatal("nobody was told that the nursing home owes")
	}
	_, err = b.s.AnswerTrip(b.ctx, b.biller, "AAA", "t1", Answer{Field: "documents", Value: json.RawMessage(`[{"document_id":"face-1","kind":"stay_record"}]`), Why: "Fax from Oak Home"})
	b.ok(err)
	if s := b.state("t1"); s != "price" {
		t.Fatalf("without a price the trip is %s", s)
	}
	b.contract("", list)
	if s := b.state("t1"); s != "ready" {
		t.Fatalf("with a price the trip is %s", s)
	}
	b.contract("N1", Terms{LevelCents: map[string]int64{"A0428": 50000}, MileCents: 1001, DueDays: 45, InterestBps: 1000})
	// $500 and 10.5 miles at $10.01: $105.105, rounded up.
	b.at("2026-04-01 05:59")
	n, err := b.s.DraftDue(b.ctx, "AAA")
	b.ok(err)
	if n != 0 {
		t.Fatal("March was billed before it was over")
	}
	inv := b.send("N1")
	if inv.Total != 60511 || inv.Number != 1001 || inv.DueOn != "2026-05-16" || inv.InterestOn != "2026-05-17" || b.state("t1") != "billed" {
		t.Fatalf("%+v", inv)
	}
	_, err = b.s.Send(b.ctx, b.one, "AAA", inv.ID)
	b.no(err, "already_sent")
	if e := b.events("invoice.issued"); len(e) != 1 {
		t.Fatalf("%v", e)
	}
	// Newer facts say the insurance pays after all. The bill is out, so a person decides.
	x := visit("t1", 2, "N1")
	x.Facts.Purpose = "dialysis"
	b.take(Feed{Trips: []Trip{x}})
	if s := b.state("t1"); s != "changed" {
		t.Fatalf("the trip is %s", s)
	}
	b.ok(b.s.Credit(b.ctx, b.biller, "AAA", inv.Charges[0].ID, Replace, 0, "It was a dialysis ride"))
	h, err := b.s.Home(b.ctx, b.two, "AAA")
	b.ok(err)
	b.ok(b.s.DecideCredit(b.ctx, b.two, "AAA", h.Credits[0].ID, true))
	if s := b.state("t1"); s != "insurer" {
		t.Fatalf("the trip is %s", s)
	}
	e := b.events("trip.back_to_insurance")
	if len(e) != 1 || e[0]["bill_by"] != "2027-03-05" {
		t.Fatalf("%v", e)
	}
}

func TestPayBackFirst(t *testing.T) {
	b := start(t)
	b.contract("", list)
	x := visit("t1", 1, "N1", "payer_denial")
	x.Facts.Payer = owes.Payer{Status: "paid", PaidCents: 32000}
	b.take(Feed{Trips: []Trip{x}})
	if s := b.state("t1"); s != "pay_back" {
		t.Fatalf("Medicare paid, and the trip is %s", s)
	}
	if e := b.events("facility.owes"); len(e) != 1 || e[0]["pay_back_cents"] != 32000.0 {
		t.Fatalf("%v", e)
	}
	x.Version, x.Facts.Payer.PaidCents = 2, 0
	b.take(Feed{Trips: []Trip{x}})
	if s := b.state("t1"); s != "ready" {
		t.Fatalf("after paying back the trip is %s", s)
	}
}

func TestTexasNoAuthorization(t *testing.T) {
	b := start(t)
	x := visit("t1", 1, "N1")
	x.Facts.PayerKind, x.Facts.Stays, x.Facts.RequestedBy = "medicaid", nil, "N1"
	x.Facts.Payer = owes.Payer{Status: "denied", Denial: "no_authorization", BillCents: 71234}
	b.take(Feed{Trips: []Trip{x}})
	if s := b.state("t1"); s != "proof" {
		t.Fatalf("without the refused bill the trip is %s", s)
	}
	x.Version, x.Facts.Documents = 2, []owes.Document{{DocumentID: "bill-9", Kind: "denied_bill"}}
	b.take(Feed{Trips: []Trip{x}})
	inv := b.send("N1") // no price list is needed: the law gives the amount of the refused bill
	if inv.Total != 71234 || inv.Charges[0].Enclose != "bill-9" {
		t.Fatalf("%+v", inv)
	}
	if e := b.events("invoice.issued"); fmt.Sprint(e[0]["enclose"]) != "[bill-9]" {
		t.Fatalf("the refused bill is not sent along: %v", e[0]["enclose"])
	}
}

func TestBelowCost(t *testing.T) {
	b := start(t)
	low := Contract{FacilityID: "N1", StartsOn: "2026-01-01", Terms: Terms{LevelCents: map[string]int64{"A0428": 39999}, MileCents: 700, DueDays: 30}}
	_, err := b.s.Propose(b.ctx, b.one, "AAA", low)
	b.no(err, "no_price_list")
	b.contract("", list)
	_, err = b.s.Propose(b.ctx, b.one, "AAA", low)
	b.no(err, "below_cost")
	if !strings.Contains(err.Error(), "$399.99") || !strings.Contains(err.Error(), "$400.00") {
		t.Fatal(err)
	}
	low.Terms.LevelCents["A0428"] = 40000
	low.Terms.MileCents = 699
	_, err = b.s.Propose(b.ctx, b.one, "AAA", low)
	b.no(err, "below_cost")
	low.Terms.Review = &Review{By: "J. Counsel", On: "2026-01-05", Note: "Reviewed, costs differ for this route"}
	_, err = b.s.Propose(b.ctx, b.one, "AAA", low)
	b.ok(err)
	low.Terms.InterestBps = 1001
	_, err = b.s.Propose(b.ctx, b.one, "AAA", low)
	b.no(err, "bad_terms")
}

// What the books say counts when it is higher than somebody's guess on the price list, and rests on enough trips.
func TestMeasuredCost(t *testing.T) {
	guess := Terms{LevelCents: map[string]int64{"A0428": 50000}, CostCents: map[string]int64{"A0428": 30000, "A0429": 40000}, CostMileCents: 500}
	m := &Measured{CostCents: map[string]int64{"A0428": 34000, "A0429": 1000, "A0427": 70000}, MileCents: 450}
	got := m.Against(guess)
	if got.CostCents["A0428"] != 34000 || got.CostCents["A0429"] != 40000 || got.CostCents["A0427"] != 70000 || got.CostMileCents != 500 || guess.CostCents["A0428"] != 30000 {
		t.Fatalf("%+v, and the price list %+v", got, guess)
	}
	if l := m.Higher(&guess); len(l) != 1 || l[0] != "Basic life support, planned: the books say $340.00, the price list says $300.00." {
		t.Fatal(l)
	}
	var none *Measured
	if x := none.Against(guess); x.CostCents["A0428"] != 30000 || none.Higher(&guess) != nil {
		t.Fatal(x)
	}
}

func TestAccrue(t *testing.T) {
	for _, c := range []struct {
		name          string
		base          int64
		paid          []DayCents
		from, through string
		bps           int
		want          int64
	}{
		{"one day at 10% of $3,650", 365000, nil, "2026-05-01", "2026-05-01", 1000, 100},
		{"thirty days", 365000, nil, "2026-05-01", "2026-05-30", 1000, 3000},
		{"not begun", 365000, nil, "2026-05-02", "2026-05-01", 1000, 0},
		{"paid on the tenth day: nine days count", 365000, []DayCents{{"2026-05-10", 365000}}, "2026-05-01", "2026-05-30", 1000, 900},
		{"half paid before it began", 365000, []DayCents{{"2026-04-20", 182500}}, "2026-05-01", "2026-05-10", 1000, 500},
		{"paid later than today", 365000, []DayCents{{"2026-06-01", 365000}}, "2026-05-01", "2026-05-10", 1000, 1000},
		{"a check that came back counts as never paid", 365000, []DayCents{{"2026-05-03", 365000}, {"2026-05-03", -365000}}, "2026-05-01", "2026-05-10", 1000, 1000},
		{"no rate", 365000, nil, "2026-05-01", "2026-05-10", 0, 0},
	} {
		if got := Accrue(c.base, c.paid, c.from, c.through, c.bps); got != c.want {
			t.Errorf("%s: %d, should be %d", c.name, got, c.want)
		}
	}
	for day, want := range map[string]int{"2026-08-31": 2026, "2026-09-01": 2027} {
		if fiscalYear(day) != want {
			t.Errorf("%s is in fiscal year %d", day, fiscalYear(day))
		}
	}
	for _, c := range [][3]string{{"2026-02-28", "month", "2026-03-31"}, {"2026-03-15", "month", "2026-03-31"}, {"2026-12-31", "month", "2027-01-31"}, {"2026-03-01", "week", "2026-03-08"}, {"2026-03-04", "week", "2026-03-08"}, {"2026-01-31", "month", "2026-02-28"}} {
		if got := nextCut(c[0], c[1]); got != c[2] {
			t.Errorf("after %s by the %s: %s", c[0], c[1], got)
		}
	}
}

func TestPublicHospital(t *testing.T) {
	b := start(t)
	b.contract("", list)
	b.take(Feed{Trips: []Trip{inpatient("t1", "H1"), inpatient("t2", "H2")}})
	one, two := b.send("H1"), b.send("H2")
	if one.DueOn != "2026-05-06" || two.DueOn != "2026-05-21" { // 5 days in the mail, then 30 or 45
		t.Fatalf("due %s and %s", one.DueOn, two.DueOn)
	}
	b.at("2026-04-10 10:00")
	b.ok(b.s.Received(b.ctx, b.one, "AAA", one.ID, "2026-04-02"))
	if one = b.invoice("H1"); one.DueOn != "2026-05-02" || one.InterestOn != "2026-05-03" {
		t.Fatalf("%+v", one)
	}
	b.at("2026-05-22 10:00")
	p, err := b.s.Invoice(b.ctx, b.one, "AAA", one.ID)
	b.ok(err)
	if !p.Interest.NoRate || p.Interest.Earned != 0 {
		t.Fatalf("without a rate: %+v", p.Interest)
	}
	b.ok(b.s.SetPrime(b.ctx, 2026, 650, "Made up for this test"))
	// $1,110 for 20 days at 7.5%: $4.56.
	n, err := b.s.BookInterest(b.ctx, b.one, "AAA", one.ID)
	b.ok(err)
	if one.Total != 111000 || n != 456 {
		t.Fatalf("total %d, interest %d", one.Total, n)
	}
	_, err = b.s.BookInterest(b.ctx, b.one, "AAA", one.ID)
	b.no(err, "no_interest")
	b.no(b.s.Received(b.ctx, b.one, "AAA", one.ID, "2026-04-03"), "interest_booked")
	b.at("2026-06-11 10:00") // 20 days more
	if n, err = b.s.BookInterest(b.ctx, b.one, "AAA", one.ID); err != nil || n != 456 {
		t.Fatalf("%d %v", n, err)
	}
}

func TestPayments(t *testing.T) {
	b := start(t)
	b.contract("", list)
	b.contract("N1", Terms{LevelCents: map[string]int64{"A0428": 50000}, MileCents: 1000, DueDays: 10, InterestBps: 1000})
	b.take(Feed{Trips: []Trip{visit("t1", 1, "N1", "stay_record"), visit("t2", 1, "N1", "stay_record"), visit("t3", 1, "N1", "stay_record")}})
	inv := b.send("N1") // three trips of $605.00
	if inv.Total != 181500 {
		t.Fatal(inv.Total)
	}
	pay := func(cents int64, ref string, picks ...Pick) (string, int64) {
		t.Helper()
		id, left, err := b.s.Pay(b.ctx, b.biller, "AAA", "N1", "2026-04-01", cents, ref, picks)
		b.ok(err)
		return id, left
	}
	id, left := pay(60500, "CHK 1")
	if left != 60500 {
		t.Fatal("a payment that fits nothing was put somewhere without asking")
	}
	b.ok(b.s.Match(b.ctx, b.biller, "AAA", id, []Pick{{ChargeID: inv.Charges[1].ID}}))
	b.no(b.s.Match(b.ctx, b.biller, "AAA", id, []Pick{{Invoice: 1001}}), "nothing_left")
	_, _, err := b.s.Pay(b.ctx, b.biller, "AAA", "N1", "2026-04-01", 60500, "CHK 1", nil)
	b.no(err, "already_recorded")
	_, _, err = b.s.Pay(b.ctx, b.biller, "AAA", "N1", "2026-04-02", 100, "CHK 9", nil)
	b.no(err, "bad_date")
	second, left := pay(121000, "CHK 2") // exactly the rest
	if inv = b.invoice("N1"); left != 0 || inv.Open != 0 {
		t.Fatalf("left %d, open %d", left, inv.Open)
	}
	// The bank returns the second check: both its trips are open again, from the start.
	b.ok(b.s.Return(b.ctx, b.biller, "AAA", second, "No funds"))
	b.no(b.s.Return(b.ctx, b.biller, "AAA", second, "No funds"), "already_returned")
	if inv = b.invoice("N1"); inv.Open != 121000 || inv.Charges[1].Open() != 0 {
		t.Fatalf("%+v", inv)
	}
	// Too much money: the rest waits, and only a manager sends it back.
	third, left := pay(125000, "CHK 3", Pick{Invoice: 1001})
	if left != 4000 {
		t.Fatal(left)
	}
	b.no(b.s.Refund(b.ctx, b.biller, "AAA", third, 4000, "R1"), "not_allowed")
	b.no(b.s.Refund(b.ctx, b.one, "AAA", third, 4001, "R1"), "bad_amount")
	b.ok(b.s.Refund(b.ctx, b.one, "AAA", third, 4000, "R1"))
	p, err := b.s.Account(b.ctx, b.one, "AAA", "N1")
	b.ok(err)
	if p.Account.Unmatched != 0 || p.Account.Open != 0 {
		t.Fatalf("%+v", p.Account)
	}
}

// Forty people record payments, returns and credits on one account at once. Nothing is paid twice, and it adds up.
func TestCrowd(t *testing.T) {
	b := start(t)
	b.contract("", list)
	var trips []Trip
	for i := range 20 {
		trips = append(trips, visit(fmt.Sprintf("t%02d", i), 1, "N1", "stay_record"))
	}
	b.take(Feed{Trips: trips})
	inv := b.send("N1")
	var g sync.WaitGroup
	for i := range 40 {
		g.Go(func() {
			id, _, err := b.s.Pay(b.ctx, b.one, "AAA", "N1", "2026-04-01", 100000, fmt.Sprint("CHK", i%30), []Pick{{Invoice: 1001}})
			var p *Problem
			if err != nil && !errors.As(err, &p) {
				t.Error(err)
			}
			if err == nil && i%3 == 0 {
				if err := b.s.Return(b.ctx, b.two, "AAA", id, "No funds"); err != nil {
					t.Error(err)
				}
			}
			if i < 10 {
				if err := b.s.Credit(b.ctx, b.one, "AAA", inv.Charges[i].ID, Release, 0, "Never owed it"); err != nil {
					t.Error(err)
				}
			}
		})
	}
	g.Wait()
	h, err := b.s.Home(b.ctx, b.two, "AAA")
	b.ok(err)
	for _, c := range h.Credits {
		g.Go(func() {
			if err := b.s.DecideCredit(b.ctx, b.two, "AAA", c.ID, true); err != nil {
				t.Error(err)
			}
		})
	}
	g.Wait()
	b.ok(b.s.In(b.ctx, "AAA", func(x *Tx) error {
		var over, money, applied, number, credits int64
		_, err := x.one(`SELECT (SELECT count(*) FROM (`+chargeSQL+`) c WHERE c.paid < 0 OR c.paid + c.credited > c.cents),
			(SELECT sum(cents) FROM payments)::bigint, (SELECT sum(cents) FROM applied)::bigint, (SELECT max(number) FROM credits), (SELECT count(*) FROM credits WHERE number IS NOT NULL)`, []any{"AAA"}, &over, &money, &applied, &number, &credits)
		if err != nil {
			return err
		}
		a, err := x.accounts("N1")
		if err != nil {
			return err
		}
		if over != 0 || credits != 10 || number != 1011 || a[0].Open != 10*111000-applied || a[0].Unmatched != money-applied {
			t.Errorf("%d lines are wrong; %d credits up to number %d; money %d, applied %d, open %d, not matched %d", over, credits, number, money, applied, a[0].Open, a[0].Unmatched)
		}
		return nil
	}))
}

func TestDisputes(t *testing.T) {
	b := start(t)
	b.contract("", list)
	b.contract("N1", Terms{LevelCents: map[string]int64{"A0428": 50000}, MileCents: 0, DueDays: 10, InterestBps: 1000, Review: &Review{"J. Counsel", "2026-01-01", "Flat price by route"}})
	b.take(Feed{Trips: []Trip{visit("t1", 1, "N1", "stay_record"), visit("t2", 1, "N1", "stay_record")}})
	inv := b.send("N1") // two of $500, due April 11
	one, two := inv.Charges[0].ID, inv.Charges[1].ID
	b.ok(b.s.Dispute(b.ctx, b.biller, "AAA", one, "stay_not_covered", "Part A ended on March 3", "2026-04-01"))
	b.no(b.s.Dispute(b.ctx, b.biller, "AAA", one, "other", "Once more", "2026-04-01"), "already_open")
	b.at("2026-04-18 09:00")
	b.ok(b.s.Remind(b.ctx, "AAA"))
	b.ok(b.s.Remind(b.ctx, "AAA"))
	if e := b.events("reminder"); len(e) != 1 || e[0]["open_cents"] != 50000.0 || e[0]["disputed_cents"] != 50000.0 {
		t.Fatalf("%v", e)
	}
	interest := func() int64 {
		p, err := b.s.Invoice(b.ctx, b.one, "AAA", inv.ID)
		b.ok(err)
		return p.Interest.Earned
	}
	if n := interest(); n != 96 { // 7 days on the undisputed line: $0.96
		t.Fatalf("interest is %d", n)
	}
	b.ok(b.s.Stand(b.ctx, b.biller, "AAA", one, "The coverage check shows Part A through March 9"))
	if n := interest(); n != 192 {
		t.Fatalf("after the dispute interest is %d", n)
	}
	// The second one was wrong. The facility had paid it, so the money is free again.
	id, _, err := b.s.Pay(b.ctx, b.one, "AAA", "N1", "2026-04-18", 50000, "CHK 5", []Pick{{ChargeID: two}})
	b.ok(err)
	b.ok(b.s.Dispute(b.ctx, b.biller, "AAA", two, "insurance_pays", "It was an emergency", "2026-04-18"))
	b.ok(b.s.Credit(b.ctx, b.biller, "AAA", two, Release, 0, "The chart shows an emergency"))
	b.no(b.s.Stand(b.ctx, b.biller, "AAA", two, "No, it stands"), "credit_waits")
	h, err := b.s.Home(b.ctx, b.one, "AAA")
	b.ok(err)
	b.no(b.s.DecideCredit(b.ctx, b.biller, "AAA", h.Credits[0].ID, true), "not_allowed")
	b.ok(b.s.DecideCredit(b.ctx, b.one, "AAA", h.Credits[0].ID, true))
	b.no(b.s.DecideCredit(b.ctx, b.one, "AAA", h.Credits[0].ID, true), "already_decided")
	if s := b.state("t2"); s != "insurer" {
		t.Fatalf("the trip is %s", s)
	}
	if e := b.events("trip.back_to_insurance"); len(e) != 1 {
		t.Fatalf("%v", e)
	}
	p, err := b.s.Account(b.ctx, b.one, "AAA", "N1")
	b.ok(err)
	if p.Account.Open != 50000 || p.Account.Unmatched != 50000 || len(p.Disputes) != 0 || p.Payments[0].ID != id || p.Payments[0].Left != 50000 {
		t.Fatalf("%+v", p.Account)
	}
	// Newer facts that still name this nursing home do not bill it again.
	b.take(Feed{Trips: []Trip{visit("t2", 2, "N1", "stay_record")}})
	if s := b.state("t2"); s != "insurer" {
		t.Fatalf("a bill that was taken back came again: %s", s)
	}
	// Another one gets a bill.
	b.take(Feed{Trips: []Trip{visit("t2", 3, "N2", "stay_record")}})
	if s := b.state("t2"); s != "ready" {
		t.Fatalf("the right nursing home is not billed: %s", s)
	}
}

func TestReminders(t *testing.T) {
	b := start(t)
	b.contract("", list)
	b.take(Feed{Trips: []Trip{visit("t1", 1, "N1", "stay_record")}})
	b.send("N1") // due May 1
	for _, c := range []struct {
		on      string
		letters int
		late    int
	}{{"2026-05-07", 0, 0}, {"2026-05-08", 1, 0}, {"2026-05-30", 1, 0}, {"2026-05-31", 2, 0}, {"2026-06-30", 3, 0}, {"2026-07-30", 3, 1}, {"2026-12-01", 3, 1}} {
		b.at(c.on + " 09:00")
		b.ok(b.s.Remind(b.ctx, "AAA"))
		h, err := b.s.Home(b.ctx, b.one, "AAA")
		b.ok(err)
		if n := len(b.events("reminder")); n != c.letters || len(h.Late) != c.late {
			t.Errorf("on %s: %d letters and %d for a person", c.on, n, len(h.Late))
		}
	}
}

func TestDecisionsAndRoles(t *testing.T) {
	b := start(t)
	b.contract("", list)
	x := visit("t1", 1, "N1", "stay_record")
	x.Facts.PayerKind = "medicare_advantage"
	b.take(Feed{Trips: []Trip{x}})
	say := func(w *Who, field, value string) (string, error) {
		return b.s.AnswerTrip(b.ctx, w, "AAA", "t1", Answer{field, json.RawMessage(value), "The plan told me on the phone"})
	}
	_, err := say(b.biller, "decision", `{"who":"facility","facility_id":""}`)
	b.no(err, "bad_answer")
	_, err = say(b.biller, "purpose", `"moon"`)
	b.no(err, "bad_answer")
	_, err = say(b.biller, "patient", `"x"`)
	b.no(err, "bad_answer")
	reader := &Who{"u9", "Reader", map[string][]string{"AAA": {Look}}}
	_, err = say(reader, "purpose", `"dialysis"`)
	b.no(err, "not_allowed")
	outsider := &Who{"u8", "Other", map[string][]string{"BBB": {Look, Work, Approve}}}
	for name, f := range map[string]func() error{
		"trip":     func() error { _, err := b.s.Trip(b.ctx, outsider, "AAA", "t1"); return err },
		"home":     func() error { _, err := b.s.Home(b.ctx, outsider, "AAA"); return err },
		"account":  func() error { _, err := b.s.Account(b.ctx, outsider, "AAA", "N1"); return err },
		"star":     func() error { _, err := b.s.Home(b.ctx, outsider, "*"); return err },
		"nobody":   func() error { _, err := b.s.Home(b.ctx, nil, "AAA"); return err },
		"own trip": func() error { _, err := b.s.Trip(b.ctx, outsider, "BBB", "t1"); return err },
	} {
		b.no(f(), "not_found")
		_ = name
	}
	s, err := say(b.biller, "decision", `{"who":"facility","facility_id":"N1"}`)
	b.ok(err)
	if s != "ready" {
		t.Fatal(s)
	}
	// A decision holds only where the rules leave it open: for Medicare they do not.
	x.Version, x.Facts.PayerKind, x.Facts.Purpose = 2, "medicare", "dialysis"
	b.take(Feed{Trips: []Trip{x}})
	if s := b.state("t1"); s != "insurer" {
		t.Fatalf("a person's old decision beat the law: %s", s)
	}
	_, err = say(b.biller, "decision", `{"who":"facility","facility_id":"N1"}`)
	b.no(err, "not_open")
}

func TestRowRules(t *testing.T) {
	b := start(t)
	b.contract("", list)
	b.contract("N1", Terms{LevelCents: map[string]int64{"A0428": 50000}, MileCents: 1000, DueDays: 1, InterestBps: 1000})
	b.take(Feed{Trips: []Trip{visit("t1", 1, "N1"), visit("t2", 1, "N1", "stay_record")}})
	_, err := b.s.AnswerTrip(b.ctx, b.one, "AAA", "t1", Answer{"documents", json.RawMessage(`[{"document_id":"d","kind":"stay_record"}]`), "By fax"})
	b.ok(err)
	inv := b.send("N1")
	b.at("2026-06-01 09:00")
	b.ok(b.s.Remind(b.ctx, "AAA"))
	_, err = b.s.BookInterest(b.ctx, b.one, "AAA", inv.ID)
	b.ok(err)
	_, _, err = b.s.Pay(b.ctx, b.one, "AAA", "N1", "2026-06-01", 100, "C", []Pick{{Invoice: 1001}})
	b.ok(err)
	b.ok(b.s.Dispute(b.ctx, b.one, "AAA", inv.Charges[0].ID, "other", "They say so", "2026-06-01"))
	b.ok(b.s.Credit(b.ctx, b.one, "AAA", inv.Charges[0].ID, Reduce, 5, "Goodwill"))
	// $1 was paid and 5 cents were credited, once two people agree.
	l, err := b.s.Rides(b.ctx, "AAA", "2026-01-01", "2026-12-31")
	b.ok(err)
	if len(l) != 2 || l[0].TripID != "t1" || l[1].Paid != 0 || l[1].Open != l[1].Cents || l[0].Paid != 100 || l[0].Cents != inv.Charges[0].Cents || l[0].Open != l[0].Cents-100 || l[0].Facility == "" {
		t.Fatalf("%+v", l)
	}
	if l, err = b.s.Rides(b.ctx, "AAA", "2025-01-01", "2025-12-31"); err != nil || len(l) != 0 {
		t.Fatal(l, err)
	}
	_, err = b.s.Rides(b.ctx, "AAA", "2026-13-01", "2026-12-31")
	b.no(err, "bad_range")
	b.ok(b.s.PutMeasured(b.ctx, Measured{AgencyID: "AAA", CostCents: map[string]int64{"A0428": 1}, Rides: map[string]int{"A0428": 10}, Months: []string{"2026-05"}}))
	rows, err := b.s.DB.Query(b.ctx, "SELECT table_name::text FROM information_schema.columns WHERE table_schema='facilities' AND column_name='agency_id' AND table_name NOT IN ('agencies','api_keys')")
	b.ok(err)
	var tables []string
	for rows.Next() {
		var n string
		b.ok(rows.Scan(&n))
		tables = append(tables, n)
	}
	if len(tables) != 16 {
		t.Fatalf("%v", tables)
	}
	for _, name := range tables {
		count := func(agency string) (n int) {
			b.ok(b.s.In(b.ctx, agency, func(x *Tx) error {
				_, err := x.one("SELECT count(*) FROM "+name+" WHERE agency_id='AAA'", nil, &n)
				return err
			}))
			return
		}
		if count("AAA") == 0 {
			t.Errorf("%s is empty, so this proves nothing about it", name)
		}
		if n := count("BBB"); n != 0 {
			t.Errorf("BBB sees %d rows of AAA in %s", n, name)
		}
	}
	for _, sql := range []string{"UPDATE payments SET cents=1", "DELETE FROM applied", "UPDATE charges SET cents=1", "UPDATE charges SET invoice_id=NULL", "DELETE FROM charges", "UPDATE invoices SET number=5", "DELETE FROM invoices", "DELETE FROM log", "UPDATE contracts SET terms='{}'", "UPDATE contracts SET approved_by=NULL, approved_at=NULL", "TRUNCATE payments"} {
		if b.s.In(b.ctx, "AAA", func(x *Tx) error { return x.exec(sql) }) == nil {
			t.Errorf("the database allowed %s", sql)
		}
	}
}
