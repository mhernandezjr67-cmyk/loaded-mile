package book

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"loadedmile/events/deal"
	"loadedmile/packets/paper"
)

func dollars(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	s := fmt.Sprint(cents / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, s, cents%100)
}

func hours(minutes int) string {
	if minutes == 0 {
		return ""
	}
	return fmt.Sprintf("%d:%02d", minutes/60, minutes%60)
}

// printed makes a quote, an invoice or a credit as a PDF. It leaves room for signatures and never fills one in.
func printed(a *Agency, s *deal.State, x *deal.Paper, now time.Time) ([]byte, error) {
	title := map[string]string{"quote": "Quote and agreement", "invoice": "Invoice", "credit": "Credit"}[x.Kind] + " " + x.Number
	p := paper.New(title, [2]string{a.Name, strings.Join(a.Address, ", ")}, "Made-up data", now.In(a.zone))
	f, h := s.Facts, s.Facts.Host
	facts := []paper.Fact{{Name: "For", Value: h.Name}, {Name: "Address", Value: h.Address}, {Name: "Event", Value: f.Name}, {Name: "Where", Value: f.Where}, {Name: "Date", Value: x.On}}
	switch x.Kind {
	case "quote":
		facts = append(facts, paper.Fact{Name: "Good until", Value: x.Until})
	case "invoice":
		facts = append(facts, paper.Fact{Name: "Please pay by", Value: x.Until}, paper.Fact{Name: "Agreement", Value: s.Quoted().Number + ", signed by " + s.Agreed.Who + " on " + s.Agreed.On})
	case "credit":
		facts = append(facts, paper.Fact{Name: "Takes back", Value: x.Of}, paper.Fact{Name: "Why", Value: x.Note})
	}
	if h.Contact != "" {
		facts = append(facts, paper.Fact{Name: "Contact", Value: h.Contact})
	}
	p.Facts(facts)
	local := func(t time.Time) string { return t.In(a.zone).Format("Mon 2006-01-02 15:04") }
	if x.Kind == "quote" {
		p.Heading("What stands by")
		var rows [][]string
		for _, o := range f.Posts {
			rows = append(rows, []string{o.PostID, fmt.Sprint(o.Count), deal.PriceOf(x.Prices, o.PriceID).Name, local(o.Start), local(o.End)})
		}
		p.Table([]string{"", "Number", "What", "From", "To"}, rows)
		if f.People > 0 {
			p.Text(fmt.Sprintf("Planned for about %d people.", f.People))
		}
	}
	p.Heading("Price")
	var rows [][]string
	for _, l := range x.Lines {
		each := dollars(l.Each)
		if l.Minutes > 0 {
			each += " an hour"
		}
		rows = append(rows, []string{l.Text, hours(l.Minutes), each, dollars(l.Cents)})
	}
	sum := "Total"
	if x.Kind == "credit" {
		sum = "Taken back"
	}
	p.Table([]string{"For", "Hours", "Price", "Amount"}, append(rows, []string{sum, "", "", dollars(x.Cents)}))
	switch x.Kind {
	case "quote":
		if x.Deposit > 0 {
			p.Text("To be paid before the event: " + dollars(x.Deposit) + ".")
		}
		p.Heading("Terms")
		t := x.Terms
		p.Text(fmt.Sprintf("Time is charged in steps of %d minutes. A begun step counts.", t.Step))
		for _, k := range x.Prices {
			if k.Per == "hour" && k.Least > 0 && used(&f, k.PriceID) {
				p.Text(fmt.Sprintf("%s: at least %s hours are charged.", k.Name, hours(k.Least)))
			}
		}
		if t.Cancel != "none" {
			what := "the hours that are charged at least"
			if t.Cancel == "all" {
				what = "the whole price"
			}
			p.Text(fmt.Sprintf("The host can cancel for free until %d hours before the start. After that %s must be paid.", t.FreeCancel, what))
		}
		p.Text(fmt.Sprintf("Invoices are to be paid within %d days.", t.PayDays))
		for _, w := range t.Words {
			p.Text(w)
		}
		p.Room(48)
		p.Heading("Agreed")
		p.Facts([]paper.Fact{{Name: "For the host: name", Value: " "}, {Name: "For the ambulance service: name", Value: " "}, {Name: "Signature", Value: " "}, {Name: "Signature", Value: " "}, {Name: "Date", Value: " "}, {Name: "Date", Value: " "}})
	case "invoice":
		if s.Paid() != 0 {
			p.Text("Paid already: " + dollars(s.Paid()) + ". Still to pay: " + dollars(max(x.Cents-s.Paid(), 0)) + ".")
		}
		if s.Cancelled == nil {
			p.Heading("Hours")
			var rows [][]string
			for _, u := range f.Units() {
				w, ok := s.Worked[u]
				if !ok {
					continue
				}
				away := ""
				for _, y := range w.Away {
					away += fmt.Sprintf("%s to %s: %s. ", y.From.In(a.zone).Format("15:04"), y.To.In(a.zone).Format("15:04"), y.Why)
				}
				rows = append(rows, []string{u, local(w.Arrived), local(w.Released), away})
			}
			p.Table([]string{"", "Arrived", "Released", "Away, not charged"}, rows)
		} else {
			p.Text("Cancelled by the host on " + local(s.Cancelled.At) + ": " + s.Cancelled.Why)
		}
		if x.Note != "" {
			p.Text(x.Note)
		}
	}
	p.Text("Questions: " + a.Contact)
	raw, _, err := p.Done()
	return raw, err
}

func used(f *deal.Facts, id string) bool {
	for _, p := range f.Posts {
		if p.PriceID == id {
			return true
		}
	}
	return false
}

// PDF gives a paper exactly as it was made.
func (b *Book) PDF(ctx context.Context, agency, number string) (raw []byte, err error) {
	err = b.DB.QueryRow(ctx, `SELECT pdf FROM papers WHERE agency_id=$1 AND number=$2`, agency, number).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, no(404, "not_found", "There is no such paper.")
	}
	return
}
