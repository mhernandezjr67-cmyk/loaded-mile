package tax

import (
	"fmt"
	"math/big"
	"strings"
)

// Customer is an agency that pays the billing company.
type Customer struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
	// private pays the tax. government (a city, county, hospital district or emergency
	// services district) never does. nonprofit and volunteer_fire do not once the
	// Comptroller has said so. outside is an agency that works in another state only.
	Kind    string `json:"kind"`
	Proof   *Proof `json:"proof"`              // what is on file
	Outside int64  `json:"outside_hundredths"` // the part of its work outside Texas, with a certificate; 2500 is a quarter
	Deals   []Deal `json:"deals"`
}

// Proof is the paper that lets the company leave the tax off.
type Proof struct {
	What       string `json:"what"` // certificate, purchase_order or comptroller_letter
	On         string `json:"on"`
	DocumentID string `json:"document_id"`
	Until      string `json:"until"` // empty when it does not end
}

// Deal says what one price pays for, from a day on.
type Deal struct {
	From    string  `json:"from"`
	Shares  []Share `json:"shares"`
	Basis   string  `json:"basis"`   // cost or price: how the shares were found
	Support string  `json:"support"` // the paper in the books that shows it
}

// Share is the part of a single price that pays for one kind of work.
type Share struct {
	WorkID string `json:"work_id"`
	Part   int64  `json:"hundredths"` // of a percent; all together 10000
}

// Kinds of customers.
var Kinds = []string{"private", "government", "nonprofit", "volunteer_fire", "outside"}

// Check looks a customer over.
func (c *Customer) Check() error {
	c.AgencyID, c.Name = strings.TrimSpace(c.AgencyID), strings.TrimSpace(c.Name)
	if c.AgencyID == "" || c.Name == "" {
		return refuse("A customer needs agency_id and a name.")
	}
	ok := false
	for _, k := range Kinds {
		ok = ok || k == c.Kind
	}
	if !ok {
		return refuse("kind has to be one of %s.", strings.Join(Kinds, ", "))
	}
	if c.Outside < 0 || c.Outside > 10000 {
		return refuse("outside_hundredths has to be between 0 and 10000.")
	}
	if p := c.Proof; p != nil {
		if p.What != "certificate" && p.What != "purchase_order" && p.What != "comptroller_letter" {
			return refuse("The proof has to be a certificate, a purchase_order or a comptroller_letter.")
		}
		if _, err := day(p.On); err != nil {
			return err
		}
		if p.Until != "" {
			if _, err := day(p.Until); err != nil {
				return err
			}
		}
		if strings.TrimSpace(p.DocumentID) == "" {
			return refuse("Say which document the proof is.")
		}
	}
	seen := map[string]bool{}
	for _, d := range c.Deals {
		if _, err := day(d.From); err != nil {
			return err
		}
		if seen[d.From] {
			return refuse("Two deals begin on %s.", d.From)
		}
		seen[d.From] = true
		sum := int64(0)
		had := map[string]bool{}
		for _, s := range d.Shares {
			if Find(s.WorkID) == nil {
				return refuse("There is no work called %q.", s.WorkID)
			}
			if had[s.WorkID] || s.Part < 1 {
				return refuse("Each kind of work needs one share above 0.")
			}
			had[s.WorkID] = true
			sum += s.Part
		}
		if sum != 10000 {
			return refuse("The shares of the deal from %s add up to %s, not to 100.", d.From, Percent(sum))
		}
		if d.Basis != "cost" && d.Basis != "price" {
			return refuse("The state takes shares by cost, or by the usual price of each service. basis has to be cost or price.")
		}
	}
	return nil
}

// exempt says whether the customer pays no tax on a day, and why, or what is missing.
func (c *Customer) exempt(on string) (free bool, why, ask string) {
	good := c.Proof != nil && c.Proof.On <= on && (c.Proof.Until == "" || c.Proof.Until >= on)
	switch c.Kind {
	case "government":
		if !good {
			ask = "Get an exemption certificate or a purchase order from " + c.Name + ". It owes no tax, and the books have to show why none was charged."
		}
		return true, "A city, county, district or other public body of Texas pays no sales tax.", ask
	case "outside":
		return true, "The work is for an agency outside Texas.", ""
	case "nonprofit":
		if good {
			return true, "A nonprofit the Comptroller has exempted, with its certificate on file.", ""
		}
		return false, "", c.Name + " is a nonprofit. It pays no tax only after the Comptroller has exempted it and gives you a certificate."
	case "volunteer_fire":
		if good {
			return true, "A volunteer fire department the Comptroller has exempted, with its certificate on file.", ""
		}
		return false, "", c.Name + " pays no tax only after the Comptroller has exempted it and gives you a certificate. A volunteer ambulance service that fights no fires does not count as a fire department."
	}
	return false, "", ""
}

// Line is one line of an invoice.
type Line struct {
	LineID string `json:"line_id"`
	Text   string `json:"text"`
	Cents  int64  `json:"cents"`
	WorkID string `json:"work_id"` // the work it pays for, or empty for the single price of the deal
}

// Invoice is what the billing company charges an agency, before tax. A credit has
// negative lines and names the invoice it changes.
type Invoice struct {
	InvoiceID string `json:"invoice_id"`
	AgencyID  string `json:"agency_id"`
	On        string `json:"on"`
	Credits   string `json:"credits_invoice_id,omitempty"`
	Lines     []Line `json:"lines"`
}

// Part is how one line, or one share of it, is taxed.
type Part struct {
	LineID string `json:"line_id"`
	WorkID string `json:"work_id"`
	Cents  int64  `json:"cents"`
	Taxed  int64  `json:"taxed_cents"`
	Why    string `json:"why"`
}

// Local tax of one area on an invoice.
type Levy struct {
	Code  string `json:"code"`
	Name  string `json:"name"`
	Rate  int64  `json:"rate_hundredths"`
	Cents int64  `json:"cents"`
}

// Bill is an invoice with its tax.
type Bill struct {
	Invoice   Invoice  `json:"invoice"`
	Parts     []Part   `json:"parts"`
	Total     int64    `json:"total_cents"` // before tax
	Taxed     int64    `json:"taxed_cents"`
	State     int64    `json:"state_tax_cents"`
	Local     []Levy   `json:"local_tax"`
	Tax       int64    `json:"tax_cents"`
	Due       int64    `json:"due_cents"`
	Rate      int64    `json:"rate_hundredths"`
	Exempt    string   `json:"exempt"`    // why nothing is taxed, when the customer is free
	Ask       []string `json:"ask"`       // what a person has to settle or fetch
	Statement string   `json:"statement"` // the words for the invoice
}

const most = 1_000_000_000_00 // no fee is larger, and nothing below overflows

// times takes hundredths of a percent of an amount, half a cent up, away from zero.
func times(cents, rate int64) int64 {
	n := cents * rate
	if n < 0 {
		return -((-n + 5000) / 10000)
	}
	return (n + 5000) / 10000
}

// Work out the tax on an invoice.
func (c *Company) Bill(u *Customer, v *Invoice) (*Bill, error) {
	if _, err := day(v.On); err != nil {
		return nil, err
	}
	if strings.TrimSpace(v.InvoiceID) == "" || v.AgencyID != u.AgencyID {
		return nil, refuse("The invoice needs an invoice_id and the agency_id of its customer.")
	}
	if len(v.Lines) == 0 {
		return nil, refuse("The invoice has no lines.")
	}
	places, err := c.Rates(v.On)
	if err != nil {
		return nil, err
	}
	b := &Bill{Invoice: *v, Parts: []Part{}, Local: []Levy{}, Ask: []string{}, Rate: StateRate}
	if v.Credits != "" {
		return nil, refuse("A credit is worked out from its invoice.")
	}
	asked := map[string]bool{}
	ask := func(s string) {
		if s != "" && !asked[s] {
			asked[s] = true
			b.Ask = append(b.Ask, s)
		}
	}
	free, why, missing := u.exempt(v.On)
	ask(missing)
	seen := map[string]bool{}
	for _, l := range v.Lines {
		if l.LineID == "" || seen[l.LineID] {
			return nil, refuse("Each line needs a line_id of its own.")
		}
		seen[l.LineID] = true
		if l.Cents > most || l.Cents < -most {
			return nil, refuse("The amount of line %s is too large.", l.LineID)
		}
		b.Total += l.Cents
		if l.WorkID != "" {
			w := Find(l.WorkID)
			if w == nil {
				return nil, refuse("There is no work called %q.", l.WorkID)
			}
			b.Parts = append(b.Parts, c.part(l, w, l.Cents, free, ask))
			continue
		}
		p, err := c.single(u, v.On, l, free, ask)
		if err != nil {
			return nil, err
		}
		b.Parts = append(b.Parts, p...)
	}
	if b.Total > most || b.Total < -most {
		return nil, refuse("The invoice is too large.")
	}
	for i := range b.Parts {
		p := &b.Parts[i]
		if u.Outside > 0 && p.Taxed != 0 {
			p.Taxed -= times(p.Taxed, u.Outside)
			p.Why += " " + Percent(u.Outside) + " of the customer's work is outside Texas."
			if u.Proof == nil || u.Proof.What != "certificate" {
				ask("Get the certificate in which " + u.Name + " says how much of its work is outside Texas.")
			}
		}
		b.Taxed += p.Taxed
	}
	if free {
		b.Exempt = why
	}
	b.finish(places)
	return b, nil
}

// Credit works out what a credit gives back: tax in the same measure as the invoice had it,
// whatever changed since. gone is what earlier credits took of each line.
func (b *Bill) Credit(v *Invoice, gone map[string]int64) (*Bill, error) {
	if _, err := day(v.On); err != nil {
		return nil, err
	}
	if strings.TrimSpace(v.InvoiceID) == "" || v.AgencyID != b.Invoice.AgencyID || v.On < b.Invoice.On {
		return nil, refuse("A credit needs an invoice_id of its own, the same agency, and a day after the invoice.")
	}
	if len(v.Lines) == 0 {
		return nil, refuse("The credit has no lines.")
	}
	c := &Bill{Invoice: *v, Parts: []Part{}, Local: []Levy{}, Ask: []string{}, Rate: StateRate, Exempt: b.Exempt}
	seen := map[string]bool{}
	for _, l := range v.Lines {
		var was, taxed int64
		for _, p := range b.Parts {
			if p.LineID == l.LineID {
				was += p.Cents
				taxed += p.Taxed
			}
		}
		if seen[l.LineID] || was == 0 {
			return nil, refuse("Each line of a credit names one line of the invoice. %q is not one.", l.LineID)
		}
		seen[l.LineID] = true
		if l.Cents >= 0 || was < 0 || -l.Cents-gone[l.LineID] > was {
			return nil, refuse("Line %s can give back at most %s.", l.LineID, Dollars(was+gone[l.LineID]))
		}
		// Worked out on everything given back so far, so that many small credits give back
		// the same as one large one.
		all := gone[l.LineID] + l.Cents
		part := func(n int64) int64 { return -share(-n, taxed, was) }
		c.Parts = append(c.Parts, Part{LineID: l.LineID, Cents: l.Cents, Taxed: part(all) - part(gone[l.LineID]), Why: "As on invoice " + b.Invoice.InvoiceID + "."})
		c.Total += l.Cents
	}
	for _, p := range c.Parts {
		c.Taxed += p.Taxed
	}
	places := []Place{}
	for _, l := range b.Local {
		places = append(places, Place{l.Code, l.Name, l.Rate})
	}
	c.finish(places)
	return c, nil
}

// share is n times a over b, half up, for amounts that are not negative.
func share(n, a, b int64) int64 {
	if b == 0 {
		return 0
	}
	x := new(big.Int).Mul(big.NewInt(n), big.NewInt(a))
	x.Add(x, big.NewInt(b/2))
	return x.Div(x, big.NewInt(b)).Int64()
}

func (b *Bill) finish(places []Place) {
	// The state's part and each area's part are cut from one tax on the whole, so that the
	// customer pays what the rate on the invoice says, to the cent.
	for _, p := range places {
		b.Rate += p.Rate
	}
	b.Tax = times(b.Taxed, b.Rate)
	left := b.Tax
	for _, p := range places {
		n := times(b.Taxed, p.Rate)
		left -= n
		b.Local = append(b.Local, Levy{p.Code, p.Name, p.Rate, n})
	}
	b.State = left
	b.Due = b.Total + b.Tax
	switch {
	case b.Exempt != "":
		b.Statement = "No Texas sales tax: " + b.Exempt
	case b.Taxed == 0:
		b.Statement = "No Texas sales tax on this work."
	default:
		b.Statement = fmt.Sprintf("Texas sales tax, %s of %s: %s", Percent(b.Rate), Dollars(b.Taxed), Dollars(b.Tax))
	}
}

func (c *Company) part(l Line, w *Work, cents int64, free bool, ask func(string)) Part {
	p := Part{LineID: l.LineID, WorkID: w.ID, Cents: cents}
	how, open, why := c.Treat(w)
	p.Why = why
	switch how {
	case Full:
		p.Taxed = cents
	case Data:
		p.Taxed = cents - times(cents, 2000)
	}
	if open && !free {
		ask(fmt.Sprintf("Settle with an accountant how %q is taxed. %s", w.Name, w.Why))
	}
	if free {
		p.Taxed = 0
	}
	return p
}

// single parts one price for mixed work. The state presumes all of it taxed when more than
// 5 percent of it pays for taxed work, unless the books show the parts.
func (c *Company) single(u *Customer, on string, l Line, free bool, ask func(string)) ([]Part, error) {
	var d *Deal
	for i := range u.Deals {
		if u.Deals[i].From <= on && (d == nil || u.Deals[i].From > d.From) {
			d = &u.Deals[i]
		}
	}
	whole := func(cents int64, why string) []Part {
		if free {
			cents = 0
		}
		return []Part{{LineID: l.LineID, Cents: l.Cents, Taxed: cents, Why: why}}
	}
	if d == nil {
		if !free {
			ask("Write down what the single price for " + u.Name + " pays for. Until then all of it is taxed.")
		}
		return whole(l.Cents, "Nobody has written down what this price pays for, so all of it is taxed."), nil
	}
	var parts []Part
	var taxed int64
	left := l.Cents
	for i, s := range d.Shares {
		w := Find(s.WorkID)
		n := times(l.Cents, s.Part)
		if i == len(d.Shares)-1 {
			n = left // the last one takes what rounding left
		}
		left -= n
		how, _, _ := c.Treat(w)
		if how != Free {
			taxed += s.Part
		}
		parts = append(parts, c.part(l, w, n, free, ask))
	}
	switch {
	case taxed == 0:
		return parts, nil
	case taxed <= 500:
		return whole(0, fmt.Sprintf("Only %s of this price pays for taxed work. Up to 5 percent the state presumes nothing.", Percent(taxed))), nil
	case strings.TrimSpace(d.Support) == "":
		if !free {
			ask(fmt.Sprintf("Put a paper in the books that shows how the price for %s is parted, by cost or by usual prices. Without it all of the price is taxed, not only %s of it.", u.Name, Percent(taxed)))
		}
		return whole(l.Cents, fmt.Sprintf("%s of this price pays for taxed work, and nothing in the books shows the parts. Then the state presumes that all of it is taxed.", Percent(taxed))), nil
	}
	return parts, nil
}
