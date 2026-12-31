// Package store keeps the company, its customers, invoices with their tax, and returns.
package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"loadedmile/salestax/tax"
)

//go:embed schema.sql
var schema string

// Store is the database.
type Store struct {
	DB   *pgxpool.Pool
	Now  func() time.Time
	Zone *time.Location
}

// Problem is an answer to a request that can not be done, and why.
type Problem struct {
	Status     int
	Code, Text string
}

func (p Problem) Error() string { return p.Text }

var (
	errNoCompany  = Problem{404, "no_company", "The billing company is not set up here yet."}
	errNoCustomer = Problem{404, "no_customer", "There is no such agency here."}
	errNoInvoice  = Problem{404, "no_invoice", "There is no such invoice here."}
)

// Open connects and makes the tables.
func Open(ctx context.Context, dsn string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = max(cfg.MaxConns, 6)
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, "BEGIN; SELECT pg_advisory_xact_lock(7203190);\n"+schema+"\nCOMMIT;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("making the tables: %w", err)
	}
	zone, err := time.LoadLocation("America/Chicago")
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{DB: db, Now: time.Now, Zone: zone}, nil
}

func (s *Store) Close() { s.DB.Close() }

// Today is the day it is in Texas.
func (s *Store) Today() string { return s.Now().In(s.Zone).Format(tax.Day) }

type reader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// change is one change, alone. There is one set of books, and few people write in it.
func (s *Store) change(ctx context.Context, do func(pgx.Tx) error) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // after a commit this does nothing
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(7203191)"); err != nil {
		return err
	}
	if err := do(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) log(ctx context.Context, tx pgx.Tx, about, what, by string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO salestax.log (about, what, detail, by, at) VALUES ($1, $2, $3, $4, $5)", about, what, b, by, s.Now())
	return err
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	var p, q any
	return json.Unmarshal(x, &p) == nil && json.Unmarshal(y, &q) == nil && reflect.DeepEqual(p, q)
}

func get(ctx context.Context, db reader, none error, into any, query string, args ...any) (version int, err error) {
	var b []byte
	err = db.QueryRow(ctx, query, args...).Scan(&version, &b)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, none
	}
	if err != nil {
		return 0, err
	}
	return version, json.Unmarshal(b, into)
}

func company(ctx context.Context, db reader) (*tax.Company, int, error) {
	c := &tax.Company{}
	v, err := get(ctx, db, errNoCompany, c, "SELECT version, body FROM salestax.company")
	return c, v, err
}

func customer(ctx context.Context, db reader, id string) (*tax.Customer, int, error) {
	c := &tax.Customer{}
	v, err := get(ctx, db, errNoCustomer, c, "SELECT version, body FROM salestax.customer WHERE agency_id = $1", id)
	return c, v, err
}

// Company gives the company and its version.
func (s *Store) Company(ctx context.Context) (*tax.Company, int, error) { return company(ctx, s.DB) }

var meanwhile = Problem{409, "changed_meanwhile", "Somebody changed this meanwhile. Look at it again."}

// SaveCompany keeps the company. version is the one the change was made from.
func (s *Store) SaveCompany(ctx context.Context, c *tax.Company, version int, by string) error {
	if err := c.Check(); err != nil {
		return err
	}
	return s.change(ctx, func(tx pgx.Tx) error {
		was, have, err := company(ctx, tx)
		if err != nil && !errors.Is(err, errNoCompany) {
			return err
		}
		if have != version {
			return meanwhile
		}
		if have > 0 && was.Accounts != c.Accounts {
			var n int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM salestax.filed").Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return Problem{409, "returns_filed", "Returns were filed on the books as they are. Changing between billed and paid would count some invoices twice or never. Ask an accountant first."}
			}
		}
		b, _ := json.Marshal(c)
		if _, err := tx.Exec(ctx, "INSERT INTO salestax.company (version, body) VALUES ($1, $2) ON CONFLICT (one) DO UPDATE SET version = $1, body = $2", version+1, b); err != nil {
			return err
		}
		return s.log(ctx, tx, "company", "company_saved", by, c)
	})
}

// SaveCustomer keeps an agency.
func (s *Store) SaveCustomer(ctx context.Context, c *tax.Customer, version int, by string) error {
	if err := c.Check(); err != nil {
		return err
	}
	return s.change(ctx, func(tx pgx.Tx) error {
		_, have, err := customer(ctx, tx, c.AgencyID)
		if err != nil && !errors.Is(err, errNoCustomer) {
			return err
		}
		if have != version {
			return meanwhile
		}
		b, _ := json.Marshal(c)
		if _, err := tx.Exec(ctx, "INSERT INTO salestax.customer VALUES ($1, $2, $3) ON CONFLICT (agency_id) DO UPDATE SET version = $2, body = $3", c.AgencyID, version+1, b); err != nil {
			return err
		}
		return s.log(ctx, tx, c.AgencyID, "customer_saved", by, c)
	})
}

// Listed is a customer on the screen.
type Listed struct {
	Customer tax.Customer `json:"customer"`
	Version  int          `json:"version"`
	Ask      []string     `json:"ask"` // what an invoice today would ask for
	Taxed    string       `json:"taxed"`
}

// Customers gives every agency, with what is missing.
func (s *Store) Customers(ctx context.Context) ([]Listed, error) {
	c, _, err := company(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, "SELECT version, body FROM salestax.customer ORDER BY body->>'name', agency_id")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (l Listed, err error) {
		var b []byte
		if err = r.Scan(&l.Version, &b); err != nil {
			return
		}
		if err = json.Unmarshal(b, &l.Customer); err != nil {
			return
		}
		l.Ask = []string{}
		// An invoice of $10,000 for the single price tells what would happen today.
		x, err := c.Bill(&l.Customer, &tax.Invoice{InvoiceID: "try", AgencyID: l.Customer.AgencyID, On: s.Today(), Lines: []tax.Line{{LineID: "1", Cents: 1000000}}})
		var no tax.Refused
		if errors.As(err, &no) {
			l.Ask = append(l.Ask, err.Error())
			return l, nil
		}
		if err != nil {
			return l, err
		}
		l.Ask = append(l.Ask, x.Ask...)
		switch {
		case x.Exempt != "":
			l.Taxed = "No tax"
		case x.Taxed == 0:
			l.Taxed = "Nothing in its price is taxed"
		case x.Taxed == x.Total:
			l.Taxed = "All of its price is taxed"
		default:
			l.Taxed = tax.Percent(x.Taxed/100) + " of its price is taxed"
		}
		return l, nil
	})
}

func bill(ctx context.Context, db reader, id string) (*tax.Bill, error) {
	b := &tax.Bill{}
	_, err := get(ctx, db, errNoInvoice, b, "SELECT 0, body FROM salestax.bill WHERE invoice_id = $1", id)
	return b, err
}

// credited is what earlier credits took of each line of an invoice.
func credited(ctx context.Context, db reader, id string) (map[string]int64, []tax.Bill, error) {
	rows, err := db.Query(ctx, "SELECT body FROM salestax.bill WHERE credits = $1 ORDER BY at, invoice_id", id)
	if err != nil {
		return nil, nil, err
	}
	gone := map[string]int64{}
	l, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (b tax.Bill, err error) {
		var x []byte
		if err = r.Scan(&x); err == nil {
			err = json.Unmarshal(x, &b)
		}
		for _, l := range b.Invoice.Lines {
			gone[l.LineID] += l.Cents
		}
		return b, err
	})
	return gone, l, err
}

func (s *Store) work(ctx context.Context, db reader, v *tax.Invoice) (*tax.Bill, error) {
	v.InvoiceID, v.AgencyID = strings.TrimSpace(v.InvoiceID), strings.TrimSpace(v.AgencyID)
	if v.Credits != "" {
		b, err := bill(ctx, db, v.Credits)
		if err != nil {
			return nil, err
		}
		if b.Invoice.Credits != "" {
			return nil, tax.Refused("A credit can not be credited. Send a new invoice.")
		}
		gone, _, err := credited(ctx, db, v.Credits)
		if err != nil {
			return nil, err
		}
		return b.Credit(v, gone)
	}
	c, _, err := company(ctx, db)
	if err != nil {
		return nil, err
	}
	u, _, err := customer(ctx, db, v.AgencyID)
	if err != nil {
		return nil, err
	}
	return c.Bill(u, v)
}

// Try works out the tax and keeps nothing.
func (s *Store) Try(ctx context.Context, v *tax.Invoice) (*tax.Bill, error) {
	return s.work(ctx, s.DB, v)
}

// Keep works out the tax and puts the invoice in the books. The same one sent twice is
// kept once, and answers with the tax of the first time.
func (s *Store) Keep(ctx context.Context, v *tax.Invoice, by string) (b *tax.Bill, err error) {
	err = s.change(ctx, func(tx pgx.Tx) error {
		was, err := bill(ctx, tx, strings.TrimSpace(v.InvoiceID))
		if err == nil {
			if !same(was.Invoice, v) {
				return Problem{409, "invoice_exists", "Invoice " + v.InvoiceID + " is in the books and says something else. An invoice that went out is changed by a credit."}
			}
			b = was
			return nil
		}
		if !errors.Is(err, errNoInvoice) {
			return err
		}
		if b, err = s.work(ctx, tx, v); err != nil {
			return err
		}
		body, _ := json.Marshal(b)
		var credits *string
		if v.Credits != "" {
			credits = &v.Credits
		}
		if _, err := tx.Exec(ctx, "INSERT INTO salestax.bill VALUES ($1, $2, $3, $4, $5, $6, $7)", v.InvoiceID, v.AgencyID, v.On, credits, body, by, s.Now()); err != nil {
			return err
		}
		return s.log(ctx, tx, v.InvoiceID, map[bool]string{true: "credited", false: "billed"}[v.Credits != ""], by, map[string]any{"due_cents": b.Due, "tax_cents": b.Tax})
	})
	return b, err
}

// Payment is money on an invoice, or money given up.
type Payment struct {
	PaymentID string `json:"payment_id"`
	What      string `json:"what"` // paid, refunded or bad_debt
	On        string `json:"on"`
	Cents     int64  `json:"cents"`
}

func (p Payment) signed() int64 {
	if p.What == "refunded" {
		return -p.Cents
	}
	return p.Cents
}

func payments(ctx context.Context, db reader, id string) ([]Payment, error) {
	rows, err := db.Query(ctx, "SELECT payment_id, what, to_char(on_day, 'YYYY-MM-DD'), cents FROM salestax.payment WHERE invoice_id = $1 ORDER BY seq", id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Payment])
}

// Pay writes a payment or a bad debt down.
func (s *Store) Pay(ctx context.Context, id string, p *Payment, by string) (*Kept, error) {
	if p.What != "paid" && p.What != "bad_debt" && p.What != "refunded" {
		return nil, tax.Refused("what has to be paid, refunded or bad_debt.")
	}
	if _, err := time.Parse(tax.Day, p.On); err != nil || p.On > s.Today() {
		return nil, tax.Refused("The day of a payment has to be a date like 2027-01-31, and not in the future.")
	}
	if strings.TrimSpace(p.PaymentID) == "" || p.Cents <= 0 {
		return nil, tax.Refused("A payment needs a payment_id and an amount above 0.")
	}
	err := s.change(ctx, func(tx pgx.Tx) error {
		b, err := bill(ctx, tx, id)
		if err != nil {
			return err
		}
		l, err := payments(ctx, tx, id)
		if err != nil {
			return err
		}
		_, credits, err := credited(ctx, tx, id)
		if err != nil {
			return err
		}
		open := b.Due
		for _, c := range credits {
			open += c.Due
		}
		for _, x := range l {
			if x.PaymentID == p.PaymentID {
				if x != *p {
					return Problem{409, "payment_exists", "There is another payment with this payment_id."}
				}
				return nil
			}
			open -= x.signed()
			if x.On > p.On {
				return Problem{409, "older_payment", "A later payment is in the books already. Use its day or a later one."}
			}
		}
		if p.On < b.Invoice.On {
			return tax.Refused("The payment is older than the invoice.")
		}
		if p.What == "refunded" {
			if p.Cents > -open {
				return Problem{409, "too_much", "Nothing more was paid than is owed, or less than this. " + tax.Dollars(max(0, -open)) + " can go back."}
			}
		} else if p.Cents > open {
			return Problem{409, "too_much", "Only " + tax.Dollars(open) + " of this invoice is open."}
		}
		if _, err := tx.Exec(ctx, "INSERT INTO salestax.payment (invoice_id, payment_id, what, on_day, cents, by, at) VALUES ($1, $2, $3, $4, $5, $6, $7)", id, p.PaymentID, p.What, p.On, p.Cents, by, s.Now()); err != nil {
			return err
		}
		return s.log(ctx, tx, id, p.What, by, p)
	})
	if err != nil {
		return nil, err
	}
	return s.Invoice(ctx, id)
}

// Kept is an invoice with all that happened to it.
type Kept struct {
	Bill     tax.Bill   `json:"bill"`
	Name     string     `json:"name"`
	Credits  []tax.Bill `json:"credits"`
	Payments []Payment  `json:"payments"`
	Open     int64      `json:"open_cents"`
}

// Invoice gives one.
func (s *Store) Invoice(ctx context.Context, id string) (*Kept, error) {
	b, err := bill(ctx, s.DB, id)
	if err != nil {
		return nil, err
	}
	k := &Kept{Bill: *b, Open: b.Due}
	if u, _, err := customer(ctx, s.DB, b.Invoice.AgencyID); err == nil {
		k.Name = u.Name
	}
	if _, k.Credits, err = credited(ctx, s.DB, id); err != nil {
		return nil, err
	}
	if k.Payments, err = payments(ctx, s.DB, id); err != nil {
		return nil, err
	}
	for _, c := range k.Credits {
		k.Open += c.Due
	}
	for _, p := range k.Payments {
		k.Open -= p.signed()
	}
	return k, nil
}

// Invoices lists the newest.
func (s *Store) Invoices(ctx context.Context, agency string, limit int) ([]Kept, error) {
	rows, err := s.DB.Query(ctx, "SELECT invoice_id FROM salestax.bill WHERE credits IS NULL AND ($1 = '' OR agency_id = $1) ORDER BY on_day DESC, invoice_id DESC LIMIT $2", agency, limit)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := []Kept{}
	for _, id := range ids {
		k, err := s.Invoice(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, *k)
	}
	return out, nil
}

// Filing is a return that was sent in.
type Filing struct {
	Period       string     `json:"period"`
	Nth          int        `json:"nth"` // 1 is the first, more are corrections
	On           string     `json:"on"`
	Confirmation string     `json:"confirmation"`
	Return       tax.Return `json:"return"`
	By           string     `json:"by"`
}

func filings(ctx context.Context, db reader, period string) ([]Filing, error) {
	rows, err := db.Query(ctx, "SELECT period, nth, to_char(on_day, 'YYYY-MM-DD'), confirmation, body, by FROM salestax.filed WHERE $1 = '' OR period = $1 ORDER BY period, nth", period)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (f Filing, err error) {
		var b []byte
		if err = r.Scan(&f.Period, &f.Nth, &f.On, &f.Confirmation, &b, &f.By); err == nil {
			err = json.Unmarshal(b, &f.Return)
		}
		return f, err
	})
}

// Sheet is the return of one period, as it stands and as it was filed.
type Sheet struct {
	Return tax.Return `json:"return"`
	Filed  []Filing   `json:"filed"`
	State  string     `json:"state"`         // open, due, late, filed or changed
	Differ int64      `json:"differs_cents"` // tax now less tax as filed
}

// entries collects what counts in a period.
func (s *Store) entries(ctx context.Context, db reader, c *tax.Company, p tax.Period) ([]tax.Entry, error) {
	names := map[string]string{}
	rows, err := db.Query(ctx, "SELECT agency_id, body->>'name' FROM salestax.customer")
	if err != nil {
		return nil, err
	}
	var id, name string
	if _, err := pgx.ForEachRow(rows, []any{&id, &name}, func() error { names[id] = name; return nil }); err != nil {
		return nil, err
	}
	out := []tax.Entry{}
	whole := func(b *tax.Bill) tax.Entry {
		e := tax.Entry{InvoiceID: b.Invoice.InvoiceID, AgencyID: b.Invoice.AgencyID, What: "billed", On: b.Invoice.On, Total: b.Total, Taxed: b.Taxed, State: b.State, Local: b.Local, Tax: b.Tax}
		if b.Invoice.Credits != "" {
			e.What = "credited"
		}
		return e
	}
	if c.Accounts == "accrual" {
		rows, err := db.Query(ctx, "SELECT body FROM salestax.bill WHERE on_day BETWEEN $1 AND $2 ORDER BY on_day, invoice_id", p.From, p.To)
		if err != nil {
			return nil, err
		}
		bs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (b tax.Bill, err error) {
			var x []byte
			if err = r.Scan(&x); err == nil {
				err = json.Unmarshal(x, &b)
			}
			return b, err
		})
		if err != nil {
			return nil, err
		}
		for i := range bs {
			out = append(out, whole(&bs[i]))
		}
	}
	// Payments count when the books go by money, and debts given up when they go by bills.
	what := map[string]string{"cash": "paid", "accrual": "bad_debt"}[c.Accounts]
	rows, err = db.Query(ctx, "SELECT DISTINCT invoice_id FROM salestax.payment WHERE what = $1 AND on_day BETWEEN $2 AND $3 ORDER BY 1", what, p.From, p.To)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		b, err := bill(ctx, db, id)
		if err != nil {
			return nil, err
		}
		_, credits, err := credited(ctx, db, id)
		if err != nil {
			return nil, err
		}
		l, err := payments(ctx, db, id)
		if err != nil {
			return nil, err
		}
		// After each payment the tax on all money so far is worked out on the invoice as its
		// credits had left it by then. The difference is this payment's, and later credits
		// never change a month that is over.
		at, was := int64(0), tax.Entry{}
		for _, x := range l {
			if x.What == "refunded" {
				at -= x.Cents
			} else {
				at += x.Cents
			}
			now := net(b, credits, x.On).Slice(0, at)
			e := now.Less(was)
			was = now
			if x.What != what && !(what == "paid" && x.What == "refunded") || x.On < p.From || x.On > p.To {
				continue
			}
			e.What, e.On = x.What, x.On
			if what == "bad_debt" {
				e = tax.Entry{InvoiceID: e.InvoiceID, AgencyID: e.AgencyID, What: e.What, On: e.On}.Less(e)
			}
			out = append(out, e)
		}
	}
	for i := range out {
		out[i].Name = names[out[i].AgencyID]
	}
	return out, nil
}

// net is what is left of an invoice after the credits up to a day.
func net(b *tax.Bill, credits []tax.Bill, on string) *tax.Bill {
	n := *b
	n.Local = slices.Clone(b.Local)
	for _, k := range credits {
		if k.Invoice.On > on {
			continue
		}
		n.Total, n.Taxed, n.Tax, n.State, n.Due = n.Total+k.Total, n.Taxed+k.Taxed, n.Tax+k.Tax, n.State+k.State, n.Due+k.Due
		for i := range k.Local {
			n.Local[i].Cents += k.Local[i].Cents
		}
	}
	return &n
}

func (s *Store) sheet(ctx context.Context, db reader, c *tax.Company, p tax.Period) (*Sheet, error) {
	es, err := s.entries(ctx, db, c, p)
	if err != nil {
		return nil, err
	}
	x := &Sheet{}
	if x.Filed, err = filings(ctx, db, p.ID); err != nil {
		return nil, err
	}
	today := s.Today()
	x.Return = *c.MakeReturn(p, es, today)
	switch n := len(x.Filed); {
	case n > 0:
		last := x.Filed[n-1].Return
		x.State, x.Differ = "filed", x.Return.Tax-last.Tax
		if x.Differ != 0 || x.Return.Taxed != last.Taxed || x.Return.Sales != last.Sales {
			x.State = "changed"
			x.Return.Notes = append(x.Return.Notes, "The books changed after this return was filed. File a corrected one.")
		} else {
			x.Return = last
		}
	case today <= p.To:
		x.State = "open"
	case today <= p.Due:
		x.State = "due"
	default:
		x.State = "late"
	}
	return x, nil
}

// Sheet gives one period.
func (s *Store) Sheet(ctx context.Context, period string) (*Sheet, error) {
	c, _, err := company(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	p, err := tax.ParsePeriod(period)
	if err != nil {
		return nil, err
	}
	return s.sheet(ctx, s.DB, c, p)
}

// Sheets gives every period since the first invoice, the newest first.
func (s *Store) Sheets(ctx context.Context) ([]Sheet, error) {
	c, _, err := company(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	var first *string
	if err := s.DB.QueryRow(ctx, "SELECT to_char(min(on_day), 'YYYY-MM-DD') FROM salestax.bill").Scan(&first); err != nil {
		return nil, err
	}
	out := []Sheet{}
	if first == nil {
		return out, nil
	}
	p, err := tax.PeriodOf(c.Files, *first)
	for err == nil && p.From <= s.Today() && len(out) < 120 {
		x, err := s.sheet(ctx, s.DB, c, p)
		if err != nil {
			return nil, err
		}
		x.Return.Entries = nil
		out = append(out, *x)
		d, _ := time.Parse(tax.Day, p.To)
		if p, err = tax.PeriodOf(c.Files, d.AddDate(0, 0, 1).Format(tax.Day)); err != nil {
			return nil, err
		}
	}
	slices.Reverse(out)
	return out, err
}

// File writes down that a return was sent in, with the figures it had. tax is what the
// person saw, so that a bill that came in between is noticed.
func (s *Store) File(ctx context.Context, period, on, confirmation string, saw int64, by string) (*Sheet, error) {
	p, err := tax.ParsePeriod(period)
	if err != nil {
		return nil, err
	}
	if _, err := time.Parse(tax.Day, on); err != nil || on > s.Today() || on <= p.To {
		return nil, tax.Refused("A return is filed after its period is over, and not in the future.")
	}
	if strings.TrimSpace(confirmation) == "" {
		return nil, tax.Refused("Write down the confirmation number the Comptroller gave.")
	}
	err = s.change(ctx, func(tx pgx.Tx) error {
		c, _, err := company(ctx, tx)
		if err != nil {
			return err
		}
		x, err := s.sheet(ctx, tx, c, p)
		if err != nil {
			return err
		}
		if x.State == "filed" {
			return Problem{409, "filed", "This return is filed, and nothing changed since."}
		}
		if x.Return.Tax != saw {
			return Problem{409, "changed_meanwhile", "The tax is " + tax.Dollars(x.Return.Tax) + " now. Look at the return again."}
		}
		r := c.MakeReturn(p, x.Return.Entries, on)
		b, _ := json.Marshal(r)
		if _, err := tx.Exec(ctx, "INSERT INTO salestax.filed VALUES ($1, $2, $3, $4, $5, $6, $7)", p.ID, len(x.Filed)+1, on, strings.TrimSpace(confirmation), b, by, s.Now()); err != nil {
			return err
		}
		return s.log(ctx, tx, p.ID, "filed", by, map[string]any{"confirmation": confirmation, "tax_cents": r.Tax})
	})
	if err != nil {
		return nil, err
	}
	return s.Sheet(ctx, period)
}
