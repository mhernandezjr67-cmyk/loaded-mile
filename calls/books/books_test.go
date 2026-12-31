package books_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"loadedmile/calls/books"
	"loadedmile/calls/books/bookstest"
)

func collect(t *testing.T, j *books.Joined, agency string, since time.Time) map[string]books.Entry {
	t.Helper()
	out := map[string]books.Entry{}
	if _, err := j.Changed(context.Background(), agency, since, func(l []books.Entry) error {
		for _, e := range l {
			out[e.TripID] = e
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWhoCanBeFound(t *testing.T) {
	j := bookstest.Open(t)
	all := collect(t, j, "A", time.Time{})
	if n, err := j.Count(t.Context(), "A"); n != 5 || err != nil {
		t.Error(n, err)
	}
	if len(all) != 5 || all["T4"].Last != "" { // T4 has no patient yet
		t.Fatal(all)
	}
	e := all["T1"]
	slices.Sort(e.Numbers)
	slices.Sort(e.Phones)
	if e.Last != "Madeup" || e.First != "Ana María" || e.Born != "1950-01-02" || e.Person != "ana" || e.Day != "2026-03-02" || !slices.Equal(e.Phones, []string{"5550100190", "5550100199"}) || !slices.Equal(e.Numbers, []string{"F0", "F1", "F2", "M1", "XU6LY2DM7C"}) {
		t.Errorf("the bill knows the name better than the chart: %+v", e)
	}
	if some := collect(t, j, "A", time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)); len(some) != 1 || some["T3"].Last != "Fict" {
		t.Error("only what changed since:", some)
	}
	if b := collect(t, j, "B", time.Time{}); len(b) != 1 || b["T1"].First != "Flo" {
		t.Error("each agency only sees its own:", b)
	}
	broken := errors.New("stop")
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if next, err := j.Changed(t.Context(), "A", since, func([]books.Entry) error { return broken }); !errors.Is(err, broken) || !next.Equal(since) {
		t.Error("what was not taken has to come again:", next, err)
	}
}

func TestPerson(t *testing.T) {
	j := bookstest.Open(t)
	p, err := j.Person(t.Context(), "A", []string{"T1", "T2", "T5"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Last != "Madeup" || p.First != "Ana María" || p.Street != "10 New St" || p.Zip != "77002" || p.Language != "es" || p.Died || p.Guardian != "Gus Madeup" || p.Estate != "Eve Madeup" || len(p.Trips) != 3 || p.Key != "ana" {
		t.Errorf("%+v", p)
	}
	if !slices.Equal(p.Phones, []string{"5550100190", "5550100199"}) || !slices.Equal(slices.Sorted(slices.Values(p.Members)), []string{"M1", "S1"}) {
		t.Error(p.Phones, p.Members)
	}
	x := p.Trips[0]
	if x.TripID != "T1" || !x.Emergency || x.From != "Residence" || x.To != "Mercy" || len(x.Lines) != 2 || x.Lines[1] != (books.Line{Code: "A0425", Tenths: 47, Cents: 10340}) {
		t.Errorf("%+v", x)
	}
	if want := (books.Money{Charged: 110340, Insurers: 29900, Patient: 2000, Contract: 70940, WrittenOff: 500, Open: 7000}); x.Money != want {
		t.Errorf("%+v, want %+v", x.Money, want)
	}
	want := []books.Move{{Payer: "MCR", On: "2026-03-16", Cents: 31000, Coins: 9000, Deductible: 500, Copay: 40, NotCovered: 7, Number: "N1", Check: "111"}, {Payer: "SUP", On: "2026-03-25", Deductible: 9500, Check: "222"}, {Payer: "MCR", On: "2026-04-08", Cents: 31000, Check: "333"}, {Payer: "MCR", On: "2026-04-09", Cents: -31000, GivenBack: true}, {Payer: "MCR", On: "2026-04-10", Cents: -1100, GivenBack: true}}
	if !slices.Equal(x.Moves, want) {
		t.Errorf("got  %+v\nwant %+v", x.Moves, want)
	}
	if len(x.Claims) != 2 || x.Claims[0].FilingID != "F1" || x.Claims[0].Result != "paid" || x.Claims[1].Payer != "Pelican" || x.Claims[1].PayerKey != "T6" || x.Claims[1].AcceptedOn != "2026-03-18" {
		t.Errorf("a claim that was replaced is not told: %+v", x.Claims)
	}
	if len(x.Asks) != 1 || x.Asks[0] != (books.Ask{Code: "insurance_unknown", Why: "Which one?", Since: "2026-03-05"}) {
		t.Errorf("%+v", x.Asks)
	}
	b, _ := json.Marshal(x.Bill)
	if s := `{"status":"open","bill_to":"patient","open_cents":7500,"paid_cents":2000,"forgiven_cents":500,"first_statement_on":"2026-04-01","last_statement_on":"2026-05-01","due_on":"2026-05-31","statements_sent":2,"pauses":[{"reason":"dispute","since":"2026-05-02"}],"plan_months":3,"plan_next_on":"2026-06-15","plan_next_cents":2400,"requests":[{"kind":"help","on":"2026-05-01"}]}`; string(b) != s || x.Bill.Code != "XU6LY2DM7C" {
		t.Errorf("got  %s\nwant %s", b, s)
	}
	if y := p.Trips[1]; y.TripID != "T2" || y.From != "Clinic" || y.Bill == nil || y.Bill.Status != "paid" || y.Bill.PlanMonths != 0 {
		t.Errorf("%+v", y)
	}
	if _, err := j.Person(t.Context(), "A", []string{"T9"}); !errors.Is(err, books.ErrGone) {
		t.Error(err)
	}
	if p, err := j.Person(t.Context(), "B", []string{"T1", "T2"}); err != nil || p.First != "Flo" || len(p.Trips) != 1 {
		t.Error("another agency's trips with the same numbers:", p, err)
	}
	if _, err := j.Person(t.Context(), "C", []string{"T1"}); !errors.Is(err, books.ErrGone) {
		t.Error(err)
	}
}

func TestQuietClaims(t *testing.T) {
	j := bookstest.Open(t)
	ids := func(day string) (out []string) {
		l, err := j.Quiet(t.Context(), "A", day)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range l {
			out = append(out, q.FilingID)
		}
		return
	}
	// F3 left on March 20 and nobody has it. F2 was accepted, and Pelican takes 30 days and gets 7 more.
	for day, want := range map[string][]string{"2026-03-20": nil, "2026-03-31": nil, "2026-04-01": {"F3"}, "2026-04-22": {"F3"}, "2026-04-23": {"F2", "F3"}} {
		if got := ids(day); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", day, got, want)
		}
	}
	l, _ := j.Quiet(t.Context(), "A", "2026-04-23")
	q := l[0]
	q.Lines, q.Diagnoses = nil, nil
	if q.Member != "S1" || q.Approval != "AUTH1" || q.Accepted != "Accepted (A2:20)" || q.FileBy != "2027-03-02" || q.From != "Residence" || q.Born != "1950-01-02" || q.Payer.Name != "Pelican" || q.Day != "2026-03-02" || q.ClaimID != "C1" || l[0].Lines[0].Tenths != 47 || l[0].Diagnoses[0] != "R55" {
		t.Errorf("%+v", l[0])
	}
	if l[1].Replaces != "OLD9" || l[1].Why == l[0].Why || l[1].Payer.Key() != "gulf-health" {
		t.Errorf("%+v", l[1])
	}
	m, err := j.Answered(t.Context(), "A", []string{"F0", "F1", "F2", "F3", "nothing"})
	if err != nil || len(m) != 2 || !m["F0"] || !m["F1"] {
		t.Error(m, err)
	}
}

func TestSetup(t *testing.T) {
	j := bookstest.Open(t)
	a := j.Agencies()
	if len(a) != 2 || a[0].NPI != "9000000001" || a[0].Address != "1 Test St, Houston, TX 77002" || a[1].Address != "" || len(a[0].Payers) != 3 {
		t.Errorf("%+v", a)
	}
	if (&books.Joined{File: "nothing"}).Agencies() != nil {
		t.Error("no file, no agencies")
	}
	if books.Digits("+1 (713) 555-0111 ") != "7135550111" || books.Digits("x") != "" || books.Digits("555") != "555" {
		t.Error("digits")
	}
}
