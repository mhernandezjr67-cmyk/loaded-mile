package book

import (
	"strings"
	"testing"
)

func good() Request {
	return Request{MessageID: "m1", AgencyID: "AG1", TripID: "T1", ClaimID: "C1", AskedBy: "One", ApprovedBy: "Two", ApprovedOn: "2026-06-01", DateOfService: "2026-01-01", Action: "bill", BillTo: "patient", Paused: []Pause{},
		Debtor:     Debtor{FirstName: "Rosa", LastName: "Ejemplo", DateOfBirth: "1968-03-14", Address1: "10 Example Street", City: "Pecan", State: "TX", Zip: "75000"},
		Statements: []string{"2026-02-01", "2026-03-01", "2026-04-01", "2026-05-01"}, ItemizedOn: "2026-02-01", LastStatement: 50000, Amounts: Amounts{Charge: 150000, Insurance: 90000, Adjusted: 10000, Owed: 50000}}
}

func TestTheDaysOnTheEdge(t *testing.T) {
	a := &Agency{DaysFirst: 120, DaysLast: 30, Statements: 3, SmallestCents: 2500, YearsToSue: 4}
	for _, x := range []struct {
		name, today, want string
		change            func(*Request)
	}{
		{"all is right", "2026-06-01", "", nil},
		{"119 days after the first statement", "2026-05-31", "approved_later too_soon", nil},
		{"29 days after the last", "2026-06-01", "last_statement", func(q *Request) { q.Statements = append(q.Statements, "2026-05-03") }},
		{"30 days after the last", "2026-06-01", "", func(q *Request) { q.Statements = append(q.Statements, "2026-05-02") }},
		{"statements in any order", "2026-06-01", "", func(q *Request) { q.Statements = []string{"2026-05-01", "2026-02-01", "2026-03-01"} }},
		{"four years to the day", "2030-01-01", "old", nil},
		{"a day less", "2029-12-31", "", nil},
		{"first bill on the last good day", "2027-06-01", "", func(q *Request) {
			q.Statements = []string{"2026-12-01", "2026-12-20", "2027-01-20"}
			q.ItemizedOn = "2026-12-01"
		}},
		{"first bill a day late", "2027-06-01", "billed_late", func(q *Request) {
			q.Statements = []string{"2026-12-02", "2026-12-20", "2027-01-20"}
			q.ItemizedOn = "2026-12-02"
		}},
		{"18 on the day of the trip", "2026-06-01", "", func(q *Request) { q.Debtor.DateOfBirth = "2008-01-01" }},
		{"18 the day after", "2026-06-01", "child", func(q *Request) { q.Debtor.DateOfBirth = "2008-01-02" }},
		{"a child's guardian", "2026-06-01", "", func(q *Request) { q.Debtor.DateOfBirth = ""; q.BillTo = "guardian" }},
		{"exactly the smallest", "2026-06-01", "", func(q *Request) { q.LastStatement = 2500; q.Amounts = Amounts{Charge: 2500, Owed: 2500} }},
		{"a cent less", "2026-06-01", "small", func(q *Request) { q.LastStatement = 2499; q.Amounts = Amounts{Charge: 2499, Owed: 2499} }},
		{"a bankruptcy without an end", "2026-06-01", "bankruptcy", func(q *Request) { q.BankruptcyOn = "2026-05-01" }},
		{"a discharge without a date", "2026-06-01", "discharged", func(q *Request) { q.BankruptcyEnd = "discharged" }},
		{"dead, and the estate is billed", "2026-06-01", "", func(q *Request) { q.DiedOn = "2026-05-01"; q.BillTo = "estate" }},
		{"dead, and a guardian is billed", "2026-06-01", "died", func(q *Request) { q.DiedOn = "2026-05-01"; q.BillTo = "guardian" }},
		{"an unknown pause", "2026-06-01", "paused_needs_review", func(q *Request) { q.Paused = []Pause{{Reason: "needs_review"}} }},
		{"two pauses", "2026-06-01", "paused_dispute paused_help_request", func(q *Request) { q.Paused = []Pause{{Reason: "dispute"}, {Reason: "help_request"}} }},
		{"no action", "2026-06-01", "not_settled", func(q *Request) { q.Action = "" }},
		{"nobody named", "2026-06-01", "bill_to no_name", func(q *Request) { q.BillTo = ""; q.Debtor.FirstName, q.Debtor.LastName = " ", "" }},
		{"paid since, and it adds up", "2026-06-01", "", func(q *Request) {
			q.PaidSince, q.CreditsSince = 1000, 500
			q.Amounts = Amounts{Charge: 150000, Insurance: 90000, Adjusted: 10500, Paid: 1000, Owed: 48500}
		}},
		{"a credit below zero", "2026-06-01", "itemization", func(q *Request) { q.LastStatement, q.CreditsSince = 49000, -1000 }},
		{"no itemized bill", "2026-06-01", "itemized_bill", func(q *Request) { q.ItemizedOn = "" }},
		{"no statements", "2026-06-01", "statements itemized_bill", func(q *Request) { q.Statements, q.ItemizedOn = nil, "" }},
	} {
		q := good()
		if x.change != nil {
			x.change(&q)
		}
		if got := codes(Check(a, &q, x.today)); got != x.want {
			t.Errorf("%s: %q, want %q", x.name, got, x.want)
		}
	}
}

func TestOnlyFourReasonsMayBeAllowed(t *testing.T) {
	a := &Agency{DaysFirst: 120, DaysLast: 30, Statements: 3, SmallestCents: 2500, YearsToSue: 4}
	q := Request{BankruptcyEnd: "discharged", DateOfService: "2020-01-01", Statements: []string{"2026-01-01"}, DiedOn: "2026-01-01", Amounts: Amounts{Charge: 100, Owed: 100}, LastStatement: 100}
	var may []string
	for _, r := range Check(a, &q, "2026-06-01") {
		if r.Ask {
			may = append(may, r.Code)
		}
	}
	if strings.Join(may, " ") != "small billed_late old" {
		t.Fatal(may)
	}
}

func TestWhoGetsTheDebt(t *testing.T) {
	ok := Collector{BondUntil: "2027-01-01", PrivacyOn: "2026-01-01"}
	with := func(id string, f func(*Collector)) Collector {
		c := ok
		c.CollectorID, c.Name = id, id
		if f != nil {
			f(&c)
		}
		return c
	}
	for _, x := range []struct {
		name, want, got, law string
		cents                int64
		list                 []Collector
	}{
		{"the first", "", "A", "", 5000, []Collector{with("A", nil), with("B", nil)}},
		{"the first takes only big ones", "", "B", "", 5000, []Collector{with("A", func(c *Collector) { c.FromCents = 5001 }), with("B", nil)}},
		{"exactly big enough", "", "A", "", 5000, []Collector{with("A", func(c *Collector) { c.FromCents = 5000 }), with("B", nil)}},
		{"the bond ended yesterday", "", "B", "", 5000, []Collector{with("A", func(c *Collector) { c.BondUntil = "2026-05-31" }), with("B", nil)}},
		{"the bond ends today", "", "A", "", 5000, []Collector{with("A", func(c *Collector) { c.BondUntil = "2026-06-01" })}},
		{"no bond", "", "", lawBond, 5000, []Collector{with("A", func(c *Collector) { c.BondUntil = "" })}},
		{"no privacy agreement", "", "", lawPrivacy, 5000, []Collector{with("A", func(c *Collector) { c.PrivacyOn = "" })}},
		{"stopped", "A", "", lawUse, 5000, []Collector{with("A", func(c *Collector) { c.Stopped = "it broke the law twice" }), with("B", nil)}},
		{"the contract is over", "", "", "", 5000, []Collector{with("A", func(c *Collector) { c.ContractEnd = "2026-05-31" })}},
		{"named", "B", "B", "", 5000, []Collector{with("A", nil), with("B", nil)}},
		{"nobody knows it", "C", "", "", 5000, []Collector{with("A", nil)}},
		{"nobody at all", "", "", "", 5000, nil},
	} {
		c, why := pick(&Agency{Collectors: x.list}, x.want, x.cents, "2026-06-01")
		got := ""
		if c != nil {
			got = c.CollectorID
		}
		if got != x.got || (why == nil) != (c != nil) || why != nil && why.Law != x.law {
			t.Errorf("%s: %q %+v", x.name, got, why)
		}
	}
}

func TestTheirPart(t *testing.T) {
	for _, x := range [][3]int64{{1000, 2500, 250}, {1, 2500, 0}, {2, 2500, 1}, {333, 3333, 111}, {-1000, 2500, -250}, {-2, 2500, -1}, {99999, 0, 0}} {
		if got := Fee(x[0], x[1]); got != x[2] {
			t.Errorf("%d at %d: %d, want %d", x[0], x[1], got, x[2])
		}
	}
}

func TestSetupsThatAreRefused(t *testing.T) {
	one := func(collector string) string {
		return `{"made_up_data":true,"agencies":[{"agency_id":"A","name":"n","address":"a","phone":"p","collectors":[` + collector + `]}]}`
	}
	for name, raw := range map[string]string{
		"real data":         `{"made_up_data":false}`,
		"an outside bank":   `{"made_up_data":true,"bank_url":"https://bank.example.com"}`,
		"an unknown word":   `{"made_up_data":true,"hello":1}`,
		"no address":        `{"made_up_data":true,"agencies":[{"agency_id":"A","name":"n","phone":"p"}]}`,
		"a path as agency":  `{"made_up_data":true,"agencies":[{"agency_id":"../x","name":"n","address":"a","phone":"p"}]}`,
		"a path":            one(`{"collector_id":"..","name":"n"}`),
		"a part over 60%":   one(`{"collector_id":"C","name":"n","rate_basis_points":6001}`),
		"twice":             one(`{"collector_id":"C","name":"n"},{"collector_id":"C","name":"n"}`),
		"a bond of nothing": one(`{"collector_id":"C","name":"n","bond_until":"soon"}`),
		"odd money":         one(`{"collector_id":"C","name":"n","remits":"sometimes"}`),
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if _, err := Parse([]byte(one(`{"collector_id":"C","name":"n","rate_basis_points":6000}`))); err != nil {
		t.Error(err)
	}
}
