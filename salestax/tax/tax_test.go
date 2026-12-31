package tax

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func firm() *Company {
	return &Company{Name: "Example Billing", Accounts: "accrual", Files: "monthly", Local: []Local{{From: "2026-01-01", Places: []Place{{"2101017", "Houston", 100}, {"3101990", "Houston MTA", 100}}}}}
}

func bay(kind string) *Customer {
	return &Customer{AgencyID: "BAY", Name: "Bayline EMS", Kind: kind}
}

func inv(lines ...Line) *Invoice {
	for i := range lines {
		lines[i].LineID = string(rune('1' + i))
	}
	return &Invoice{InvoiceID: "I1", AgencyID: "BAY", On: "2027-01-31", Lines: lines}
}

func deal(support string, shares ...Share) []Deal {
	return []Deal{{From: "2027-01-01", Basis: "cost", Support: support, Shares: shares}}
}

func bill(t *testing.T, c *Company, u *Customer, v *Invoice) *Bill {
	t.Helper()
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	if err := u.Check(); err != nil {
		t.Fatal(err)
	}
	b, err := c.Bill(u, v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLines(t *testing.T) {
	b := bill(t, firm(), bay("private"), inv(Line{Cents: 500000, WorkID: "claim_filing"}, Line{Cents: 100000, WorkID: "appeals"}, Line{Cents: 10000, WorkID: "software"}))
	// Appeals in full and software at 80 percent: $1,080.00 at 8.25 percent.
	if b.Taxed != 108000 || b.Tax != 8910 || b.State != 6750 || b.Local[0].Cents != 1080 || b.Due != 618910 || len(b.Ask) != 0 {
		t.Fatalf("%+v", b)
	}
	b = bill(t, firm(), bay("private"), inv(Line{Cents: 10000, WorkID: "payment_posting"}))
	if b.Taxed != 10000 || len(b.Ask) != 1 {
		t.Fatalf("unclear work is taxed and asked about: %+v", b)
	}
	c := firm()
	c.Choices = []Choice{{"payment_posting", Free, "A. Accountant", "2027-01-05", "letter of advice 12"}}
	if b = bill(t, c, bay("private"), inv(Line{Cents: 10000, WorkID: "payment_posting"})); b.Taxed != 0 || len(b.Ask) != 0 || !strings.Contains(b.Parts[0].Why, "A. Accountant") {
		t.Fatalf("%+v", b)
	}
}

func TestOnePrice(t *testing.T) {
	v := inv(Line{Cents: 1000000})
	if b := bill(t, firm(), bay("private"), v); b.Taxed != 1000000 || len(b.Ask) != 1 {
		t.Fatalf("no deal: %+v", b)
	}
	u := bay("private")
	u.Deals = deal("cost study 2027", Share{"claim_filing", 7000}, Share{"appeals", 3000})
	if b := bill(t, firm(), u, v); b.Taxed != 300000 || len(b.Parts) != 2 || len(b.Ask) != 0 {
		t.Fatalf("shown in the books: %+v", b)
	}
	u.Deals[0].Support = ""
	if b := bill(t, firm(), u, v); b.Taxed != 1000000 || len(b.Ask) != 1 {
		t.Fatalf("not shown: %+v", b)
	}
	u.Deals = deal("", Share{"claim_filing", 9500}, Share{"appeals", 500})
	if b := bill(t, firm(), u, v); b.Taxed != 0 || len(b.Ask) != 0 {
		t.Fatalf("5 percent: %+v", b)
	}
	u.Deals = deal("", Share{"claim_filing", 9499}, Share{"appeals", 501})
	if b := bill(t, firm(), u, v); b.Taxed != 1000000 {
		t.Fatalf("a hair more than 5 percent: %+v", b)
	}
	u.Deals = append(u.Deals, Deal{From: "2027-02-01", Basis: "price", Shares: []Share{{"coding", 10000}}})
	v.On = "2027-02-28"
	if b := bill(t, firm(), u, v); b.Taxed != 0 {
		t.Fatalf("the newer deal: %+v", b)
	}
}

func TestWhoPays(t *testing.T) {
	l := Line{Cents: 100000, WorkID: "appeals"}
	paper := &Proof{What: "certificate", On: "2026-05-01", DocumentID: "D1", Until: "2027-01-31"}
	for _, x := range []struct {
		kind  string
		proof *Proof
		taxed int64
		asks  int
	}{{"private", nil, 100000, 0}, {"private", paper, 100000, 0}, {"government", nil, 0, 1}, {"government", paper, 0, 0}, {"nonprofit", nil, 100000, 1}, {"nonprofit", paper, 0, 0}, {"volunteer_fire", nil, 100000, 1}, {"volunteer_fire", paper, 0, 0}, {"outside", nil, 0, 0}} {
		u := bay(x.kind)
		u.Proof = x.proof
		b := bill(t, firm(), u, inv(l))
		if b.Taxed != x.taxed || len(b.Ask) != x.asks || (b.Exempt != "") != (x.taxed == 0) {
			t.Errorf("%s %v: taxed %d, ask %v", x.kind, x.proof != nil, b.Taxed, b.Ask)
		}
	}
	u := bay("nonprofit")
	u.Proof = paper
	v := inv(l)
	v.On = "2027-02-01"
	if b := bill(t, firm(), u, v); b.Taxed != 100000 {
		t.Error("the certificate had ended")
	}
	u = bay("private")
	u.Outside = 2500
	if b := bill(t, firm(), u, inv(l)); b.Taxed != 75000 || len(b.Ask) != 1 {
		t.Errorf("a quarter outside Texas: %+v", b)
	}
}

func TestCreditsAndPayments(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 3))
	for range 3000 {
		u := bay("private")
		u.Deals = deal("study", Share{"claim_filing", 6100}, Share{"appeals", 2600}, Share{"software", 1300})
		n := 1 + r.Int64N(900000)
		b := bill(t, firm(), u, inv(Line{Cents: n}, Line{Cents: 1 + r.Int64N(5000), WorkID: "appeals"}))
		var state, local int64
		for _, l := range b.Local {
			local += l.Cents
		}
		if state = b.State; state+local != b.Tax || b.Due != b.Total+b.Tax {
			t.Fatalf("%+v", b)
		}
		// Given back in small pieces, everything comes back to the cent before tax.
		gone := map[string]int64{}
		var total, taxed int64
		for left := n; left > 0; {
			k := min(left, 1+r.Int64N(n))
			left -= k
			c, err := b.Credit(&Invoice{InvoiceID: "C", AgencyID: "BAY", On: "2027-02-01", Credits: "I1", Lines: []Line{{LineID: "1", Cents: -k}}}, gone)
			if err != nil {
				t.Fatal(err)
			}
			gone["1"] -= k
			total += c.Total
			taxed += c.Taxed
		}
		var was int64
		for _, p := range b.Parts {
			if p.LineID == "1" {
				was += p.Taxed
			}
		}
		if total != -n || taxed != -was {
			t.Fatalf("%d of %d, taxed %d of %d", total, n, taxed, was)
		}
		if _, err := b.Credit(&Invoice{InvoiceID: "C", AgencyID: "BAY", On: "2027-02-01", Lines: []Line{{LineID: "1", Cents: -1}}}, gone); err == nil {
			t.Fatal("more given back than was billed")
		}
		// Paid in pieces, the pieces add up to the bill.
		var sum Entry
		for at := int64(0); at < b.Due; {
			to := min(b.Due, at+1+r.Int64N(b.Due))
			e := b.Slice(at, to)
			sum.Tax += e.Tax
			sum.Total += e.Total
			sum.Taxed += e.Taxed
			sum.State += e.State
			at = to
		}
		if sum.Tax != b.Tax || sum.Total != b.Total || sum.Taxed != b.Taxed || sum.State != b.State {
			t.Fatalf("%+v, %+v", sum, b)
		}
	}
}

func TestPeriods(t *testing.T) {
	for _, x := range [][6]string{
		{"monthly", "2027-01-31", "2027-01", "2027-01-31", "2027-02-22", "2027-01-15"}, // the 20th is a Saturday
		{"monthly", "2027-12-05", "2027-12", "2027-12-31", "2028-01-20", "2027-12-15"},
		{"monthly", "2030-12-05", "2030-12", "2030-12-31", "2031-01-21", "2030-12-16"}, // Martin Luther King Day
		{"quarterly", "2027-05-11", "2027-Q2", "2027-06-30", "2027-07-20", "2027-05-17"},
		{"yearly", "2027-05-11", "2027", "2027-12-31", "2028-01-20", ""},
	} {
		p, err := PeriodOf(x[0], x[1])
		if err != nil || p.ID != x[2] || p.To != x[3] || p.Due != x[4] || p.PrepayBy != x[5] {
			t.Errorf("%v: %+v %v", x, p, err)
		}
		if q, err := ParsePeriod(p.ID); err != nil || q != p {
			t.Errorf("%+v %+v %v", q, p, err)
		}
	}
	for _, s := range []string{"", "2027-13", "2027-Q5", "27-01", "2027-1", "2027-01-01", "x"} {
		if _, err := ParsePeriod(s); err == nil {
			t.Errorf("%q was read", s)
		}
	}
}

func TestReturn(t *testing.T) {
	c := firm()
	b := bill(t, c, bay("private"), inv(Line{Cents: 1000050, WorkID: "appeals"}))
	p, _ := PeriodOf("monthly", "2027-01-31")
	e := Entry{Total: b.Total, Taxed: b.Taxed, State: b.State, Tax: b.Tax, Local: b.Local}
	r := c.MakeReturn(p, []Entry{e, e}, "2027-02-10")
	if r.Sales != 20001 || r.Tax != 165008 || r.Discount != 825 || r.Pay != 164183 || len(r.Local) != 2 || r.Late != "" {
		t.Fatalf("%+v", r)
	}
	c.Prepays = true
	if r = c.MakeReturn(p, []Entry{e, e}, "2027-02-10"); r.Prepaid != 2063 {
		t.Fatalf("%+v", r)
	}
	if r = c.MakeReturn(p, []Entry{e, e}, "2027-05-10"); r.Discount != 0 || r.Pay != r.Tax || !strings.Contains(r.Late, "10 percent") || !strings.Contains(r.Late, "interest") {
		t.Fatalf("%+v", r)
	}
	c.Files, c.Prepays = "quarterly", false
	q, _ := PeriodOf("quarterly", "2027-01-31")
	if r = c.MakeReturn(q, slices.Repeat([]Entry{e}, 3), "2027-04-10"); len(r.Notes) != 1 {
		t.Fatalf("%v", r.Notes)
	}
}

func TestChecks(t *testing.T) {
	for name, f := range map[string]func(*Company){
		"no name": func(c *Company) { c.Name = " " }, "permit": func(c *Company) { c.Permit = "123" }, "basis": func(c *Company) { c.Accounts = "" }, "files": func(c *Company) { c.Files = "weekly" },
		"too much local tax":        func(c *Company) { c.Local[0].Places = append(c.Local[0].Places, Place{"4101999", "County", 50}) },
		"a choice on settled work":  func(c *Company) { c.Choices = []Choice{{"appeals", Free, "me", "2027-01-01", "x"}} },
		"a choice without a reason": func(c *Company) { c.Choices = []Choice{{"reports", Free, "me", "2027-01-01", ""}} },
	} {
		c := firm()
		f(c)
		if c.Check() == nil {
			t.Error(name)
		}
	}
	u := bay("private")
	u.Deals = deal("", Share{"coding", 9000})
	if u.Check() == nil {
		t.Error("shares of 90 percent")
	}
	if _, err := firm().Bill(bay("private"), &Invoice{InvoiceID: "I", AgencyID: "BAY", On: "2025-01-01", Lines: []Line{{LineID: "1", Cents: 1}}}); err == nil {
		t.Error("no rates for that day")
	}
	for _, w := range Works {
		if w.How == Unsettle && w.Until == "" || w.Source == "" || w.Why == "" {
			t.Error(w)
		}
	}
}
