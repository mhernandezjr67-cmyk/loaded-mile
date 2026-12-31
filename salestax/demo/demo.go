// Package demo fills an empty database with a made-up billing company.
package demo

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"loadedmile/salestax/store"
	"loadedmile/salestax/tax"
)

// Fill makes up a company in Houston, six agencies and half a year of invoices.
func Fill(ctx context.Context, s *store.Store) error {
	const by = "the demo"
	today := s.Now().In(s.Zone)
	year := today.AddDate(-1, 0, 0).Format("2006") + "-01-01"
	if err := s.SaveCompany(ctx, &tax.Company{Name: "Example Ambulance Billing", Permit: "", Accounts: "accrual", Files: "monthly",
		Local: []tax.Local{{From: year, Places: []tax.Place{{Code: "2101017", Name: "Houston", Rate: 100}, {Code: "3101990", Name: "Houston MTA", Rate: 100}}}}}, 0, by); err != nil {
		return err
	}
	part := func(l ...any) (out []tax.Share) {
		for i := 0; i < len(l); i += 2 {
			out = append(out, tax.Share{WorkID: l[i].(string), Part: int64(l[i+1].(int))})
		}
		return
	}
	all := part("coding", 2500, "eligibility", 1000, "claim_filing", 2500, "status_checks", 500, "appeals", 1500, "payment_posting", 1000, "patient_bills", 1000)
	for _, c := range []tax.Customer{
		{AgencyID: "BAY", Name: "Bayline EMS", Kind: "private", Deals: []tax.Deal{{From: year, Basis: "cost", Support: "Cost study, March", Shares: all}}},
		{AgencyID: "NLM", Name: "Northline Medical Transport", Kind: "private", Deals: []tax.Deal{{From: year, Basis: "cost", Shares: all}}},
		{AgencyID: "CFA", Name: "Cedar Fork Fire & EMS", Kind: "government", Proof: &tax.Proof{What: "certificate", On: year, DocumentID: "D-14"}},
		{AgencyID: "PCN", Name: "Pecan County EMS District", Kind: "government"},
		{AgencyID: "LVC", Name: "Lavaca Community Ambulance", Kind: "nonprofit"},
		{AgencyID: "MSQ", Name: "Mesquite Ambulance", Kind: "private", Deals: []tax.Deal{{From: year, Basis: "price", Shares: part("coding", 5000, "claim_filing", 4600, "appeals", 400)}}},
	} {
		if err := s.SaveCustomer(ctx, &c, 0, by); err != nil {
			return err
		}
	}
	r := rand.New(rand.NewPCG(8, 8))
	n := 0
	for back := 6; back >= 1; back-- {
		on := time.Date(today.Year(), today.Month()-time.Month(back)+1, 0, 0, 0, 0, 0, time.UTC).Format(tax.Day)
		for _, a := range []string{"BAY", "NLM", "CFA", "PCN", "LVC", "MSQ"} {
			n++
			v := &tax.Invoice{InvoiceID: fmt.Sprintf("INV-%04d", 1000+n), AgencyID: a, On: on, Lines: []tax.Line{{LineID: "1", Text: "Billing, share of collections", Cents: 400000 + r.Int64N(1800000)}}}
			if r.IntN(4) == 0 {
				v.Lines = append(v.Lines, tax.Line{LineID: "2", Text: "Late accounts, share kept", Cents: 5000 + r.Int64N(60000), WorkID: "collections"})
			}
			b, err := s.Keep(ctx, v, by)
			if err != nil {
				return err
			}
			if back > 1 {
				if _, err := s.Pay(ctx, v.InvoiceID, &store.Payment{PaymentID: "P1", What: "paid", On: on, Cents: b.Due}, by); err != nil {
					return err
				}
			}
		}
	}
	l, err := s.Sheets(ctx)
	if err != nil {
		return err
	}
	for i := len(l) - 1; i >= 0; i-- {
		p := l[i].Return
		d, _ := time.Parse(tax.Day, p.To)
		if on := d.AddDate(0, 0, 12).Format(tax.Day); on < s.Today() && i > 1 {
			if _, err := s.File(ctx, p.ID, on, fmt.Sprintf("0%08d", r.IntN(99999999)), p.Tax, by); err != nil {
				return err
			}
		}
	}
	fmt.Printf("A made-up billing company with 6 agencies and %d invoices.\n", n)
	return nil
}
