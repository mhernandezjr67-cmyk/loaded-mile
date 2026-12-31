package books

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// InvoiceLine is one line of our bill.
type InvoiceLine struct {
	What  string `json:"what"`
	How   string `json:"how"` // how the amount was worked out
	Cents int64  `json:"amount_cents"`
}

// Invoice is our bill to an agency for one month, or a credit note against one.
type Invoice struct {
	ID         string        `json:"invoice_id"`
	Number     int64         `json:"number"` // 0 until a person approves it
	Kind       string        `json:"kind"`
	Credits    string        `json:"credits"` // the invoice a credit note belongs to
	Why        string        `json:"why"`
	Month      string        `json:"month"`
	Lines      []InvoiceLine `json:"lines"`
	Total      int64         `json:"total_cents"`
	Carried    int64         `json:"carried_cents"` // credit that moves to the next month, zero or less
	ContractID string        `json:"contract_id"`
	MadeBy     string        `json:"made_by"`
	ApprovedBy string        `json:"approved_by"`
	IssuedOn   string        `json:"issued_on"`
	DueOn      string        `json:"due_on"`
	Paid       int64         `json:"paid_cents"`
	Credited   int64         `json:"credited_cents"`
	Late       bool          `json:"late"`
}

// Balance is what the agency still owes on an invoice.
func (i *Invoice) Balance() int64 {
	if i.Kind == "credit" || i.Number == 0 {
		return 0
	}
	return i.Total - i.Paid - i.Credited
}

// Price works out a month's bill. carried is a credit from the month before, zero or less.
func Price(c *Terms, st *Statement, carried int64) (lines []InvoiceLine, total, carry int64) {
	lines = []InvoiceLine{}
	var sum int64
	if carried != 0 {
		lines = append(lines, InvoiceLine{"Credit from the month before", "Takebacks were larger than the money collected", carried})
		sum = carried
	}
	for _, f := range c.Fees {
		var got int64
		trips := 0
		for _, p := range st.ByPayer {
			if slices.Contains(f.PayerKinds, p.PayerKind) {
				got += p.CollectedCents
				trips += p.TripsBilled
			}
		}
		switch {
		case f.Type == "percent" && got != 0:
			n := got * f.Bps
			half := int64(5000)
			if n < 0 {
				half = -half
			}
			fee := (n + half) / 10000
			lines, sum = append(lines, InvoiceLine{"Billing service: " + f.For(), f.Words() + ", on " + Dollars(got), fee}), sum+fee
		case f.Type == "per_trip" && trips != 0:
			fee := int64(trips) * f.Cents
			s := "s"
			if trips == 1 {
				s = ""
			}
			lines, sum = append(lines, InvoiceLine{"Billing service: " + f.For(), fmt.Sprintf("%s, %d trip%s", f.Words(), trips, s), fee}), sum+fee
		}
	}
	if sum < 0 {
		carry = sum
		lines = append(lines, InvoiceLine{"Credit moved to next month", "", -sum})
		sum = 0
	}
	if sum < c.MinimumCents {
		lines = append(lines, InvoiceLine{"Monthly minimum", "The minimum is " + Dollars(c.MinimumCents), c.MinimumCents - sum})
		sum = c.MinimumCents
	}
	return lines, sum, carry
}

// draftInvoices makes the bill for every closed month that has a contract and no bill yet.
func (t *Tx) draftInvoices() error {
	months, err := rowsOf[struct {
		Month string
		Body  []byte
	}](t, `SELECT to_char(s.period,'YYYY-MM'), s.body FROM statements s WHERE s.agency_id=$1
		AND NOT EXISTS (SELECT 1 FROM invoices i WHERE i.agency_id=s.agency_id AND i.period=s.period AND i.kind='invoice')
		AND EXISTS (SELECT 1 FROM contracts c WHERE c.agency_id=s.agency_id AND c.approved_at IS NOT NULL AND c.starts_on <= s.period) ORDER BY s.period`, t.Agency.ID)
	if err != nil {
		return err
	}
	for _, m := range months {
		st := &Statement{}
		if err := json.Unmarshal(m.Body, st); err != nil {
			return err
		}
		c, err := t.contractFor(m.Month)
		if err != nil {
			return err
		}
		var carried int64
		if _, err := t.one("SELECT carried_cents FROM invoices WHERE agency_id=$1 AND kind='invoice' AND period < $2 ORDER BY period DESC LIMIT 1", []any{t.Agency.ID, m.Month + "-01"}, &carried); err != nil {
			return err
		}
		lines, total, carry := Price(&c.Terms, st, carried)
		id := "inv-" + m.Month
		if err := t.exec("INSERT INTO invoices (agency_id, invoice_id, period, kind, lines, total_cents, carried_cents, contract_id, made_by, made_at) VALUES ($1,$2,$3,'invoice',$4,$5,$6,$7,'the program',$8)",
			t.Agency.ID, id, m.Month+"-01", mustJSON(lines), total, carry, c.ID, t.Now); err != nil {
			return err
		}
		if err := t.log("the program", "invoice.drafted", id, map[string]int64{"total_cents": total}); err != nil {
			return err
		}
	}
	return nil
}

const invoiceSQL = `SELECT i.invoice_id, coalesce(i.number,0), i.kind, i.credits, i.why, to_char(i.period,'YYYY-MM'), i.lines, i.total_cents, i.carried_cents, i.contract_id, i.made_by,
	coalesce(p.name, n.name, ''), coalesce(i.issued_on::text,''), coalesce(i.due_on::text,''),
	(SELECT coalesce(sum(cents),0) FROM receipts r WHERE r.agency_id=i.agency_id AND r.invoice_id=i.invoice_id)::bigint,
	(SELECT coalesce(sum(total_cents),0) FROM invoices c WHERE c.agency_id=i.agency_id AND c.credits=i.invoice_id AND c.number IS NOT NULL)::bigint, coalesce(i.due_on < $2::date, false)
	FROM invoices i LEFT JOIN people p ON p.person_id=i.approved_by LEFT JOIN names n ON n.person_id=i.approved_by WHERE i.agency_id=$1 AND i.dropped_at IS NULL `

func (t *Tx) invoices(where string, a ...any) ([]Invoice, error) {
	l, err := rowsOf[Invoice](t, invoiceSQL+where, append([]any{t.Agency.ID, t.Today}, a...)...)
	for i := range l {
		l[i].Late = l[i].Late && l[i].Balance() > 0
	}
	return l, err
}

// Invoices lists an agency's bills. The agency sees them only after a person approved them.
func (s *Service) Invoices(ctx context.Context, v *Viewer, agency string) (out []Invoice, err error) {
	if err = v.can(agency, "invoice"); err != nil {
		return
	}
	err = s.In(ctx, agency, func(t *Tx) (err error) {
		out, err = t.invoices(v.onlyIssued() + "ORDER BY i.period DESC, i.kind DESC, i.number")
		return
	})
	return
}

func (v *Viewer) onlyIssued() string {
	if v.Side == "agency" {
		return "AND i.number IS NOT NULL "
	}
	return ""
}

// Receipt is money an agency paid us.
type Receipt struct {
	ID        string `json:"receipt_id"`
	Date      string `json:"date"`
	Cents     int64  `json:"amount_cents"`
	Reference string `json:"reference"`
	By        string `json:"recorded_by"`
}

// Invoice reads one bill with its payments and credit notes.
func (s *Service) Invoice(ctx context.Context, v *Viewer, agency, id string) (inv *Invoice, paid []Receipt, credits []Invoice, err error) {
	if err = v.can(agency, "invoice"); err != nil {
		return
	}
	err = s.In(ctx, agency, func(t *Tx) error {
		l, err := t.invoices(v.onlyIssued()+"AND i.invoice_id=$3", id)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return ErrNotFound
		}
		inv = &l[0]
		if paid, err = rowsOf[Receipt](t, "SELECT receipt_id, on_date::text, cents, reference, by_whom FROM receipts WHERE agency_id=$1 AND invoice_id=$2 ORDER BY on_date, at", agency, id); err != nil {
			return err
		}
		credits, err = t.invoices(v.onlyIssued()+"AND i.credits=$3 ORDER BY i.made_at", id)
		return err
	})
	return
}

// held locks one invoice and reads it, so two people cannot act on it at once.
func (t *Tx) held(id string) (*Invoice, error) {
	if err := t.exec("SELECT 1 FROM invoices WHERE agency_id=$1 AND (invoice_id=$2 OR invoice_id=(SELECT credits FROM invoices WHERE agency_id=$1 AND invoice_id=$2)) ORDER BY invoice_id FOR UPDATE", t.Agency.ID, id); err != nil {
		return nil, err
	}
	l, err := t.invoices("AND i.invoice_id=$3", id)
	if err == nil && len(l) == 0 {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &l[0], nil
}

// Approve gives an invoice or credit note its number. After that it is final.
func (s *Service) Approve(ctx context.Context, v *Viewer, agency, id string) (number int64, err error) {
	if err := v.can(agency, "money"); err != nil {
		return 0, err
	}
	return number, s.In(ctx, agency, func(t *Tx) error {
		inv, err := t.held(id)
		if err != nil {
			return err
		}
		if inv.Number != 0 {
			return clash("already_decided", "This one is already approved.")
		}
		if inv.MadeBy == v.ID {
			return clash("second_person", "Someone else has to approve a credit you wrote.")
		}
		due := t.Today
		if inv.Kind == "invoice" {
			var days int
			if _, err := t.one("SELECT (terms->>'due_days')::int FROM contracts WHERE agency_id=$1 AND contract_id=$2", []any{agency, inv.ContractID}, &days); err != nil {
				return err
			}
			due = addDays(t.Today, days)
		}
		// The counter is locked until this commits, so numbers have no gaps.
		if _, err := t.one("UPDATE counters SET value=value+1 WHERE name='invoice' RETURNING value", nil, &number); err != nil {
			return err
		}
		if err := t.exec("UPDATE invoices SET number=$3, approved_by=$4, issued_on=$5, due_on=$6 WHERE agency_id=$1 AND invoice_id=$2", agency, id, number, v.ID, t.Today, due); err != nil {
			return err
		}
		if err := t.tell(inv.Kind+"-"+id, inv.Kind+".issued", map[string]any{"invoice_id": id, "number": number, "month": inv.Month, "total_cents": inv.Total, "due_on": due}); err != nil {
			return err
		}
		return t.log(v.Name, inv.Kind+".approved", id, map[string]int64{"number": number})
	})
}

// Credit drafts a credit note. Someone else approves it.
func (s *Service) Credit(ctx context.Context, v *Viewer, agency, id string, cents int64, why string) error {
	if err := v.can(agency, "money"); err != nil {
		return err
	}
	if len(why) < 5 || len(why) > 300 {
		return bad("reason_missing", "Say what the credit is for. The agency will read it.")
	}
	return s.In(ctx, agency, func(t *Tx) error {
		inv, err := t.held(id)
		if err != nil {
			return err
		}
		if inv.Kind != "invoice" || inv.Number == 0 {
			return clash("not_issued", "Only an approved invoice can be credited.")
		}
		var drafts int64
		if _, err := t.one("SELECT coalesce(sum(total_cents),0)::bigint FROM invoices WHERE agency_id=$1 AND credits=$2 AND number IS NULL AND dropped_at IS NULL", []any{agency, id}, &drafts); err != nil {
			return err
		}
		if left := inv.Total - inv.Credited - drafts; cents < 1 || cents > left {
			return bad("bad_amount", "The credit must be more than $0 and no more than %s.", Dollars(left))
		}
		n := newID("crd")
		if err := t.exec("INSERT INTO invoices (agency_id, invoice_id, period, kind, credits, why, lines, total_cents, made_by, made_at) VALUES ($1,$2,$3,'credit',$4,$5,$6,$7,$8,$9)",
			agency, n, inv.Month+"-01", id, why, mustJSON([]InvoiceLine{{"Credit", why, cents}}), cents, v.ID, t.Now); err != nil {
			return err
		}
		return t.log(v.Name, "credit.drafted", n, map[string]any{"invoice_id": id, "amount_cents": cents})
	})
}

// DropCredit throws away a credit note nobody approved.
func (s *Service) DropCredit(ctx context.Context, v *Viewer, agency, id string) error {
	if err := v.can(agency, "money"); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		tag, err := t.Exec(ctx, "UPDATE invoices SET dropped_at=$3 WHERE agency_id=$1 AND invoice_id=$2 AND kind='credit' AND number IS NULL AND dropped_at IS NULL", agency, id, t.Now)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return t.log(v.Name, "credit.dropped", id, nil)
	})
}

// Receive writes down money an agency paid us. The same reference counts once.
func (s *Service) Receive(ctx context.Context, v *Viewer, agency, id, date string, cents int64, reference string) error {
	if err := v.can(agency, "money"); err != nil {
		return err
	}
	if reference == "" || len(reference) > 80 {
		return bad("reference_missing", "Add the check number or transfer reference.")
	}
	return s.In(ctx, agency, func(t *Tx) error {
		inv, err := t.held(id)
		if err != nil {
			return err
		}
		switch {
		case inv.Kind != "invoice" || inv.Number == 0:
			return clash("not_issued", "Only an approved invoice can be paid.")
		case !goodDay(date) || date > t.Today || date < inv.IssuedOn:
			return bad("bad_date", "The date must be between %s and today.", inv.IssuedOn)
		}
		var twice bool
		if _, err := t.one("SELECT EXISTS (SELECT 1 FROM receipts WHERE agency_id=$1 AND invoice_id=$2 AND reference=$3)", []any{agency, id, reference}, &twice); err != nil {
			return err
		}
		if twice {
			return clash("already_recorded", "A payment with that reference is already on this invoice.")
		}
		if cents < 1 || cents > inv.Balance() {
			return bad("bad_amount", "The payment must be more than $0 and no more than the %s still owed.", Dollars(inv.Balance()))
		}
		rid := newID("rec")
		if err := t.exec("INSERT INTO receipts (agency_id, receipt_id, invoice_id, on_date, cents, reference, by_whom, at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)", agency, rid, id, date, cents, reference, v.Name, t.Now); err != nil {
			return err
		}
		return t.log(v.Name, "payment.recorded", id, map[string]any{"amount_cents": cents, "reference": reference})
	})
}
