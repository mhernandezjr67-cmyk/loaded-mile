package tax

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Period is what one return covers.
type Period struct {
	ID       string `json:"period"` // 2027-01, 2027-Q1 or 2027
	From     string `json:"from"`
	To       string `json:"to"`
	Due      string `json:"due"`
	PrepayBy string `json:"prepay_by"`
}

// holiday says whether offices are closed on a day.
func holiday(d time.Time) bool {
	m, n, w := d.Month(), d.Day(), d.Weekday()
	week := (n-1)/7 + 1
	fixed := func(month time.Month, day int) bool {
		h := time.Date(d.Year(), month, day, 0, 0, 0, 0, time.UTC)
		switch h.Weekday() {
		case time.Saturday:
			h = h.AddDate(0, 0, -1)
		case time.Sunday:
			h = h.AddDate(0, 0, 1)
		}
		return d.Equal(h)
	}
	switch {
	case fixed(1, 1), fixed(6, 19), fixed(7, 4), fixed(11, 11), fixed(12, 25):
		return true
	case w == time.Monday && (m == 1 && week == 3 || m == 2 && week == 3 || m == 5 && n > 24 || m == 9 && week == 1 || m == 10 && week == 2):
		return true
	}
	return m == 11 && w == time.Thursday && week == 4
}

func open(d time.Time) time.Time {
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday || holiday(d) {
		d = d.AddDate(0, 0, 1)
	}
	return d
}

// PeriodOf gives the period a day falls in.
func PeriodOf(files, on string) (Period, error) {
	d, err := day(on)
	if err != nil {
		return Period{}, err
	}
	first := time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC)
	var p Period
	var months int
	prepay := time.Time{}
	switch files {
	case "monthly":
		p.ID, months = first.Format("2006-01"), 1
		prepay = first.AddDate(0, 0, 14)
	case "quarterly":
		first = first.AddDate(0, -(int(d.Month())-1)%3, 0)
		p.ID, months = fmt.Sprintf("%d-Q%d", d.Year(), (int(d.Month())+2)/3), 3
		prepay = first.AddDate(0, 1, 14)
	default:
		first = time.Date(d.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
		p.ID, months = strconv.Itoa(d.Year()), 12
	}
	next := first.AddDate(0, months, 0)
	p.From, p.To = first.Format(Day), next.AddDate(0, 0, -1).Format(Day)
	p.Due = open(next.AddDate(0, 0, 19)).Format(Day)
	if !prepay.IsZero() {
		p.PrepayBy = open(prepay).Format(Day)
	}
	return p, nil
}

// ParsePeriod reads the name of one.
func ParsePeriod(id string) (Period, error) {
	bad := refuse("%q is not a period like 2027-01, 2027-Q1 or 2027.", id)
	y, rest, _ := strings.Cut(id, "-")
	if len(y) != 4 {
		return Period{}, bad
	}
	var p Period
	var err error
	switch {
	case rest == "":
		p, err = PeriodOf("yearly", y+"-01-01")
	case len(rest) == 2 && rest[0] == 'Q' && rest[1] >= '1' && rest[1] <= '4':
		p, err = PeriodOf("quarterly", fmt.Sprintf("%s-%02d-01", y, int(rest[1]-'1')*3+1))
	default:
		p, err = PeriodOf("monthly", id+"-01")
	}
	if err != nil || p.ID != id {
		return Period{}, bad
	}
	return p, nil
}

// Entry is something that counts in a return: a bill, a payment, or a debt nobody will pay.
type Entry struct {
	InvoiceID string `json:"invoice_id"`
	AgencyID  string `json:"agency_id"`
	Name      string `json:"name"`
	What      string `json:"what"` // billed, credited, paid or bad_debt
	On        string `json:"on"`
	Total     int64  `json:"total_cents"` // before tax
	Taxed     int64  `json:"taxed_cents"`
	State     int64  `json:"state_tax_cents"`
	Local     []Levy `json:"local_tax"`
	Tax       int64  `json:"tax_cents"`
}

// Slice takes the part of a bill that a payment brings, or a bad debt takes away. from and
// to are how much of the amount due was settled before and after.
func (b *Bill) Slice(from, to int64) Entry {
	if b.Due <= 0 {
		return Entry{InvoiceID: b.Invoice.InvoiceID, AgencyID: b.Invoice.AgencyID, Local: []Levy{}}
	}
	to = min(to, b.Due) // money beyond the invoice is owed back. It is no sale
	cut := func(n int64) int64 {
		neg := n < 0
		if neg {
			n = -n
		}
		x := share(to, n, b.Due) - share(from, n, b.Due)
		if neg {
			return -x
		}
		return x
	}
	e := Entry{InvoiceID: b.Invoice.InvoiceID, AgencyID: b.Invoice.AgencyID, Taxed: cut(b.Taxed), Local: []Levy{}}
	e.Tax = cut(b.Tax)
	e.Total = to - from - e.Tax
	e.State = e.Tax
	for _, l := range b.Local {
		l.Cents = cut(l.Cents)
		e.State -= l.Cents
		e.Local = append(e.Local, l)
	}
	return e
}

// Less takes another entry of the same invoice away.
func (e Entry) Less(o Entry) Entry {
	e.Total, e.Taxed, e.State, e.Tax = e.Total-o.Total, e.Taxed-o.Taxed, e.State-o.State, e.Tax-o.Tax
	l := []Levy{}
	for _, x := range e.Local {
		l = append(l, x)
	}
	for _, x := range o.Local {
		if i := slices.IndexFunc(l, func(y Levy) bool { return y.Code == x.Code && y.Rate == x.Rate }); i >= 0 {
			l[i].Cents -= x.Cents
		} else {
			x.Cents = -x.Cents
			l = append(l, x)
		}
	}
	e.Local = l
	return e
}

// Return is what goes to the Comptroller.
type Return struct {
	Period
	Sales    int64    `json:"total_sales_dollars"`   // whole dollars, as the form wants
	Taxed    int64    `json:"taxable_sales_dollars"` //
	State    int64    `json:"state_tax_cents"`
	Local    []Levy   `json:"local_tax"`
	Tax      int64    `json:"tax_cents"`              // what customers were charged; all of it goes to the state
	Discount int64    `json:"discount_cents"`         // for filing and paying on time
	Prepaid  int64    `json:"prepaid_discount_cents"` // on top, when the tax was paid ahead
	Pay      int64    `json:"pay_cents"`
	Late     string   `json:"late,omitempty"` // what being late costs today
	Entries  []Entry  `json:"entries"`
	Notes    []string `json:"notes"`
}

func dollars(c int64) int64 {
	if c < 0 {
		return -((-c + 50) / 100)
	}
	return (c + 50) / 100
}

// MakeReturn adds a period up.
func (c *Company) MakeReturn(p Period, es []Entry, today string) *Return {
	r := &Return{Period: p, Local: []Levy{}, Entries: es, Notes: []string{}}
	var sales, taxed int64
	for _, e := range es {
		sales += e.Total
		taxed += e.Taxed
		r.State += e.State
		r.Tax += e.Tax
		for _, l := range e.Local {
			i := slices.IndexFunc(r.Local, func(x Levy) bool { return x.Code == l.Code && x.Rate == l.Rate })
			if i < 0 {
				r.Local = append(r.Local, Levy{Code: l.Code, Name: l.Name, Rate: l.Rate})
				i = len(r.Local) - 1
			}
			r.Local[i].Cents += l.Cents
		}
	}
	slices.SortFunc(r.Local, func(a, b Levy) int { return strings.Compare(a.Code, b.Code) })
	r.Sales, r.Taxed = dollars(sales), dollars(taxed)
	if r.Tax > 0 && today <= p.Due {
		r.Discount = times(r.Tax, 50)
		if c.Prepays {
			r.Prepaid = times(r.Tax, 125)
		}
	}
	r.Pay = r.Tax - r.Discount - r.Prepaid
	if today > p.Due {
		a, _ := day(p.Due)
		b, _ := day(today)
		n := int(b.Sub(a).Hours() / 24)
		rate := int64(500)
		if n > 30 {
			rate = 1000
		}
		r.Late = fmt.Sprintf("%d days late. The state adds $50 for the late report and %s of the tax", n, Percent(rate))
		if r.Tax > 0 {
			r.Late += " (" + Dollars(times(r.Tax, rate)) + ")"
		}
		if n > 60 {
			r.Late += ", and interest since day 61, which this program does not work out"
		}
		r.Late += "."
	}
	if r.Tax == 0 {
		r.Notes = append(r.Notes, "A return is due even when there is no tax.")
	}
	if r.Tax < 0 {
		r.Notes = append(r.Notes, "Credits are larger than the tax. Ask an accountant whether to carry it forward or ask for it back.")
	}
	if c.Files == "quarterly" && r.State >= 150000 {
		r.Notes = append(r.Notes, "State tax of $1,500 or more in a quarter means monthly returns. Ask the Comptroller to change how you file.")
	}
	if c.Files == "yearly" && r.State >= 100000 {
		r.Notes = append(r.Notes, "Yearly returns are for less than $1,000 of state tax a year. Ask the Comptroller to change how you file.")
	}
	return r
}
