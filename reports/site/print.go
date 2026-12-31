package site

import (
	"encoding/csv"
	"fmt"
	"io"
	"strings"
	"time"

	"loadedmile/packets/paper"
	"loadedmile/reports/sums"
)

func money(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	whole := fmt.Sprint(cents / 100)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, whole, cents%100)
}

func pct(r *sums.Rate) string {
	if r == nil {
		return "-"
	}
	return fmt.Sprintf("%.1f%% (%d of %d)", r.Pct, r.Part, r.Of)
}

func ofMoney(s *sums.Share) string {
	if s == nil {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", s.Pct)
}

func days(d *int) string {
	if d == nil {
		return "not yet"
	}
	if *d == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%d days", *d)
}

// Late says why a report for a past day need not be the one that was printed on that day.
func Late(r *sums.Report) string {
	if r.Filter.AsOf >= r.ReadOn {
		return "The books end on this day."
	}
	return "Made from the books up to " + r.ReadOn.String() + ". Charts and payers' files that came in after " + r.Filter.AsOf.String() + " with an earlier date are in it, so a report made on that day can differ."
}

// Paper prints a report for people who get it by mail or file it. It holds sums only, and no patient.
func Paper(r *sums.Report, made time.Time) ([]byte, error) {
	p := paper.New("Billing report", [2]string{r.Agency, "As of " + r.Filter.AsOf.String()}, "Made-up data", made)
	p.Facts([]paper.Fact{{Name: "Trips from", Value: r.Filter.From.String()}, {Name: "to", Value: min(r.Filter.To, r.Filter.AsOf).String()}, {Name: "Patients carried", Value: fmt.Sprint(r.Rides)}, {Name: "Charged", Value: money(r.Charged.Cents)},
		{Name: "Collected", Value: money(r.Collected)}, {Name: "Still open", Value: money(r.Open.Cents)}, {Name: "Open, in days of charging", Value: days(r.DaysOpen)}, {Name: "Collected, of what is decided", Value: ofMoney(r.Decided)},
		{Name: "Paid the first time", Value: pct(r.FirstTime)}, {Name: "Denied at first", Value: pct(r.Denied)}, {Name: "Half paid something within", Value: days(r.Speed.ToMoney.Median)}, {Name: "Nine in ten within", Value: days(r.Speed.ToMoney.Most)}})
	p.Text(Late(r))
	p.Right = 1
	p.Heading("By month of the trip")
	var rows [][]string
	for _, m := range r.Months {
		rows = append(rows, []string{m.Month, fmt.Sprint(m.Rides.Trips), money(m.Charged.Cents), money(m.Taken.Cents), money(m.Payers.Cents + m.Patients.Cents), money(m.WrittenOff.Cents + m.Agencies.Cents), money(m.Open.Cents - m.Credits.Cents), ofMoney(m.Decided), ofMoney(m.Settled)})
	}
	p.Table([]string{"Month", "Trips", "Charged", "Taken off by contract or law", "Collected", "Lost", "Open", "Collected of decided", "Decided so far"}, rows)
	p.Text("A month with little decided so far cannot be judged yet.")
	p.Heading("Who has to act on open money")
	rows = nil
	for _, a := range r.Ages {
		row := []string{a.Name, fmt.Sprint(a.All.Trips), money(a.All.Cents)}
		for _, g := range a.ByAge {
			row = append(row, money(g.Cents))
		}
		rows = append(rows, row)
	}
	p.Table(append([]string{"Who", "Trips", "All"}, ageWords()...), rows)
	if c := r.Changed; c != nil {
		p.Heading("Why " + c.After + " brought " + map[bool]string{true: "more", false: "less"}[c.Is.Cents >= c.Was.Cents] + " than " + c.Before)
		p.Text(fmt.Sprintf("Money that came within %d days of the trip: %s in %s, %s in %s.", c.Days, money(c.Was.Cents), c.Before, money(c.Is.Cents), c.After))
		p.Table([]string{"Because of", "Effect"}, [][]string{{"More or fewer trips", money(c.Volume)}, {"Other payers and levels of service", money(c.Mix)}, {"More or less paid for the same kind of trip", money(c.Rate)}, {"Together", money(c.Is.Cents - c.Was.Cents)}})
	}
	p.Heading("Payers")
	rows = nil
	for _, x := range r.Payers {
		half, most := "-", "-"
		if x.Answer != nil {
			half, most = days(x.Answer.Median), days(x.Answer.Most)
		}
		rows = append(rows, []string{x.Name, money(x.Paid.Cents), money(x.Open.Cents), half, most, pct(x.Denied), pct(x.FirstTime)})
	}
	p.Table([]string{"Payer", "Paid", "Open with it", "Half answered within", "Nine in ten within", "Denied at first", "Paid the first time"}, rows)
	if len(r.Reasons) > 0 {
		p.Heading("Why payers said no")
		rows = nil
		for _, x := range r.Reasons {
			rows = append(rows, []string{x.Name, x.Code, fmt.Sprint(x.Trips), money(x.Cents)})
		}
		p.Table([]string{"Reason", "Code", "Trips", "Owed then"}, rows)
		p.Text(fmt.Sprintf("After a no: %d were paid later (%s), %d are still open and %d were lost.", r.After[0].Trips, money(r.After[0].Cents), r.After[1].Trips, r.After[2].Trips))
	}
	if len(r.Waiting) > 0 {
		p.Heading("Waiting for the billing company")
		rows = nil
		for _, x := range r.Waiting {
			rows = append(rows, []string{x.Name, fmt.Sprint(x.Trips), days(&x.Oldest), money(x.Cents)})
		}
		p.Table([]string{"What", "Trips", "Oldest", "Open"}, rows)
	}
	p.Right = 0
	p.Heading("How to read this")
	for _, w := range Words {
		p.Small(w[0])
		p.Text(w[1])
	}
	if len(p.Unknown) > 0 {
		p.Text("These characters could not be printed: " + strings.Join(p.Unknown, " "))
	}
	raw, _, err := p.Done()
	return raw, err
}

func ageWords() []string {
	out := []string{}
	for _, a := range sums.Ages {
		out = append(out, a+" days")
	}
	return out
}

// Words explains every number, on the page and on paper.
var Words = [][2]string{
	{"Collected", "Paid by payers and patients, less what was given back."},
	{"Taken off by contract or law", "The part of a charge that nobody has to pay, because a contract or a legal price is lower. It was never money to collect."},
	{"Lost", "Written off or handed to a collection agency."},
	{"Collected, of what is decided", "Collected, divided by collected and lost together. Open money is left out, because nobody knows yet."},
	{"Open, in days of charging", "Open money, divided by what is charged on an average day of the last 90."},
	{"Half within, nine in ten within", "Trips that still wait are counted too. Leaving them out would make a slow payer look fast. \"Not yet\" means that so many have not got there."},
	{"Paid the first time", "The first claim was not sent back, and the payer's first answer was not a no."},
	{"Denied at first", "The payer's first answer was a no. Many are paid later."},
	{"The range beside a share", "What chance alone could make of it, 95 times in 100. With few trips the range is wide, and the share says little."},
	{"Why a month brought more or less", "Both months are given the same number of days for money to come in. The three causes add up to the difference, to the cent."},
}

// Months writes the months as a spreadsheet. Money is in dollars there.
func Months(w io.Writer, r *sums.Report) error {
	c := csv.NewWriter(w)
	d := func(x int64) string { return strings.NewReplacer("$", "", ",", "").Replace(money(x)) }
	c.Write([]string{"month", "trips", "charged", "taken_off", "paid_by_payers", "paid_by_patients", "written_off", "to_collections", "open", "credits"})
	for _, m := range r.Months {
		c.Write([]string{m.Month, fmt.Sprint(m.Rides.Trips), d(m.Charged.Cents), d(m.Taken.Cents), d(m.Payers.Cents), d(m.Patients.Cents), d(m.WrittenOff.Cents), d(m.Agencies.Cents), d(m.Open.Cents), d(m.Credits.Cents)})
	}
	c.Flush()
	return c.Error()
}

// List writes the trips behind a number as a spreadsheet.
func List(w io.Writer, list []sums.Behind) error {
	c := csv.NewWriter(w)
	d := func(x int64) string { return strings.NewReplacer("$", "", ",", "").Replace(money(x)) }
	c.Write([]string{"trip_id", "service_date", "first_payer", "level", "amount", "owed", "who_has_to_act"})
	for _, x := range list {
		c.Write([]string{safe(x.TripID), x.Service.String(), safe(x.Payer), sums.Level(x.Level), d(x.Cents), d(x.Owed), safe(x.Where)})
	}
	c.Flush()
	return c.Error()
}

// safe keeps a spreadsheet program from running text that begins like a formula.
func safe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}
