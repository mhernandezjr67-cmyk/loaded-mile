// Package month turns one agency's billing books into journal entries an accountant can
// post. It works with totals only: no trip, patient or claim is ever in what it makes.
package month

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Accounts of the joined program's books, and what they are to an accountant.
var Accounts = []struct{ Key, Words string }{
	{"owed", "What payers and patients owe (accounts receivable)"},
	{"bank", "Money in the bank from payers"},
	{"card_payments", "Card payments from patients, on their way to the bank"},
	{"payer_cash_due", "Payments payers announced that are not in the bank yet"},
	{"collections", "Balances placed with a collection agency"},
	{"charges", "Charges for trips (revenue)"},
	{"contractual", "Discounts agreed with payers or set by law"},
	{"written_off", "Balances written off"},
	{"payer_adjustments", "Interest and lump sums payers add or take"},
}

// CashRevenue is the other side of every entry when the books are kept on cash.
const CashRevenue = "cash_revenue"

// Account is one account in the accountant's own books.
type Account struct {
	Name   string `json:"name"`               // as it is spelled there. A subaccount is Parent:Child
	Entity string `json:"customer,omitempty"` // QuickBooks wants a customer on a receivable line
}

// Map says which of our accounts goes to which of theirs. A key is one of Accounts, or
// account/kind to send one kind of event elsewhere, such as written_off/write_off_patient.
type Map struct {
	Basis    string             `json:"basis"` // accrual or cash
	Accounts map[string]Account `json:"accounts"`
}

// Check refuses a map that would lose money.
func (m *Map) Check() error {
	var bad []string
	if m.Basis != "accrual" && m.Basis != "cash" {
		return fmt.Errorf("basis %q is not accrual or cash", m.Basis)
	}
	need := []string{"bank", "card_payments", CashRevenue}
	if m.Basis == "accrual" {
		need = nil
		for _, a := range Accounts {
			need = append(need, a.Key)
		}
	}
	for _, k := range need {
		if strings.TrimSpace(m.Accounts[k].Name) == "" {
			bad = append(bad, k)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("the account map has no name for: %s", strings.Join(bad, ", "))
	}
	known := map[string]bool{CashRevenue: true}
	for _, a := range Accounts {
		known[a.Key] = true
	}
	for k, a := range m.Accounts {
		base, _, _ := strings.Cut(k, "/")
		if !known[base] {
			bad = append(bad, k)
		}
		if strings.TrimSpace(a.Name) != a.Name || strings.ContainsAny(a.Name, "\r\n\t") {
			bad = append(bad, k+" (stray space)")
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return fmt.Errorf("the account map has keys this program does not know: %s", strings.Join(bad, ", "))
	}
	return nil
}

func (m *Map) to(account, kind string) Account {
	if a, ok := m.Accounts[account+"/"+kind]; ok {
		return a
	}
	return m.Accounts[account]
}

// Sum is money of one kind on one account and day, added up. Above zero is a debit.
type Sum struct {
	Date    string
	Kind    string
	Account string
	Cents   int64
	Entries int
}

// Line is one line of a journal entry.
type Line struct {
	Journal string `json:"journal_no"`
	Date    string `json:"date"`
	Account string `json:"account"`
	Entity  string `json:"customer,omitempty"`
	Debit   int64  `json:"debit_cents"`
	Credit  int64  `json:"credit_cents"`
	Words   string `json:"description"`
}

// Balance is one account over the month, in their names.
type Balance struct {
	Account string `json:"account"`
	Opening int64  `json:"opening_cents"` // above zero is a debit balance
	Debit   int64  `json:"debit_cents"`
	Credit  int64  `json:"credit_cents"`
	Closing int64  `json:"closing_cents"`
}

// Close is a month that was handed to the accountant. It is written once and never changed.
type Close struct {
	AgencyID  string    `json:"agency_id"`
	Month     string    `json:"month"`
	Basis     string    `json:"basis"`
	ClosedAt  string    `json:"closed_at"`
	Through   int64     `json:"through_entry"` // the last event of the books this close knew about
	Known     int64     `json:"events_known"`  // how many events it and the months before took
	Lines     []Line    `json:"lines"`
	Balances  []Balance `json:"balances"`
	LateCents int64     `json:"late_debit_cents"` // events dated in months that were already closed
	LateCount int       `json:"late_events"`
	Deposits  int64     `json:"bank_deposits_cents"`
	Before    string    `json:"month_before_sha256"`
	SHA256    string    `json:"sha256"`
}

func (c *Close) sum() string {
	x := *c
	x.SHA256 = ""
	raw, _ := json.Marshal(x)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

// End is the last day of a month.
func End(month string) string {
	t, err := time.Parse("2006-01", month)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 1, -1).Format(time.DateOnly)
}

// After is the month after a month.
func After(month string) string {
	t, _ := time.Parse("2006-01", month)
	return t.AddDate(0, 1, 0).Format("2006-01")
}

var kindWords = map[string]string{"charge": "Trips billed", "payer_payment": "Payments announced by payers", "deposit": "Bank deposits from payers", "patient_payment": "Card payments from patients", "patient_refund": "Refunds to patients", "refund_to_payer": "Refunds to payers", "refund_after_review": "Refunds to payers after a review",
	"terms": "Discounts under contracts and law", "write_off_patient": "Patient balances forgiven", "write_off_by_person": "Balances written off by a person", "collections": "Sent to collections", "collections_changed": "Collections corrected", "collections_recalled": "Taken back from collections", "payer_adjustment": "Interest and lump sums from payers"}

// Words describes a kind of event. An unknown one keeps its own name, so nothing is hidden.
func Words(kind string) string {
	if w := kindWords[kind]; w != "" {
		return w
	}
	return strings.ReplaceAll(kind, "_", " ")
}

// Build makes the month. sums hold only events no earlier close has taken. daily makes one
// journal for each day instead of one for the month.
func Build(agency, month string, m *Map, sums []Sum, before *Close, daily bool) (*Close, error) {
	if err := m.Check(); err != nil {
		return nil, err
	}
	end, first := End(month), month+"-01"
	if end == "" {
		return nil, fmt.Errorf("month %q should look like 2026-03", month)
	}
	c := &Close{AgencyID: agency, Month: month, Basis: m.Basis, Lines: []Line{}, Balances: []Balance{}}
	if before != nil {
		if After(before.Month) != month {
			return nil, fmt.Errorf("the last closed month is %s, so the next is %s, not %s", before.Month, After(before.Month), month)
		}
		if before.Basis != m.Basis {
			return nil, fmt.Errorf("%s was closed on %s and this map says %s. Changing the basis is a job for the accountant", before.Month, before.Basis, m.Basis)
		}
		c.Before = before.SHA256
	}
	type key struct {
		date, kind, account, entity string
		late                        bool
	}
	net := map[key]int64{}
	events := map[string]int64{}
	add := func(s Sum, a Account, cents int64) {
		k := key{s.Date, s.Kind, a.Name, a.Entity, s.Date < first && before != nil}
		if !daily || k.late {
			k.date = end
		}
		net[k] += cents
	}
	for _, s := range sums {
		if s.Date > end {
			return nil, fmt.Errorf("an event of %s does not belong in %s", s.Date, month)
		}
		if m.Basis == "cash" { // only money that moved, against one revenue account
			if s.Account != "bank" && s.Account != "card_payments" {
				continue
			}
			add(s, m.to(CashRevenue, s.Kind), -s.Cents)
		}
		a := m.to(s.Account, s.Kind)
		if a.Name == "" {
			return nil, fmt.Errorf("the account map has no name for %s", s.Account)
		}
		add(s, a, s.Cents)
		if s.Kind == "deposit" && s.Account == "bank" {
			c.Deposits += s.Cents
		}
		if s.Date < first && before != nil {
			c.LateCount += s.Entries
			if s.Cents > 0 {
				c.LateCents += s.Cents
			}
		}
		events[s.Kind] += s.Cents
	}
	if m.Basis == "accrual" {
		for k, v := range events {
			if v != 0 {
				return nil, fmt.Errorf("the books do not balance: %q is off by %s. Nothing was made", k, Dollars(v))
			}
		}
	}
	keys := make([]key, 0, len(net))
	for k, v := range net {
		if v != 0 {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		switch {
		case a.date != b.date:
			return a.date < b.date
		case a.late != b.late:
			return b.late
		case a.kind != b.kind:
			return a.kind < b.kind
		case (net[a] > 0) != (net[b] > 0): // debits first, as accountants write them
			return net[a] > 0
		case a.account != b.account:
			return a.account < b.account
		}
		return a.entity < b.entity
	})
	journal := func(k key) string {
		no := agency + "-" + month
		if daily && !k.late {
			no += k.date[7:]
		}
		if k.late {
			no += "-LATE"
		}
		return no
	}
	by := map[string]*Balance{}
	get := func(name string) *Balance {
		if by[name] == nil {
			by[name] = &Balance{Account: name}
		}
		return by[name]
	}
	if before != nil {
		for _, b := range before.Balances {
			get(b.Account).Opening = b.Closing
		}
	}
	for _, k := range keys {
		v, w := net[k], Words(k.kind)
		if k.late {
			w += ", from months already closed"
		}
		l := Line{Journal: journal(k), Date: k.date, Account: k.account, Entity: k.entity, Words: w}
		b := get(k.account)
		if v > 0 {
			l.Debit = v
			b.Debit += v
		} else {
			l.Credit = -v
			b.Credit -= v
		}
		c.Lines = append(c.Lines, l)
	}
	names := make([]string, 0, len(by))
	for n := range by {
		names = append(names, n)
	}
	sort.Strings(names)
	open, debit, credit := int64(0), int64(0), int64(0)
	for _, n := range names {
		b := by[n]
		b.Closing = b.Opening + b.Debit - b.Credit
		open, debit, credit = open+b.Opening, debit+b.Debit, credit+b.Credit
		c.Balances = append(c.Balances, *b)
	}
	if debit != credit || open != 0 {
		return nil, fmt.Errorf("the journal does not balance: %s of debits, %s of credits", Dollars(debit), Dollars(credit))
	}
	return c, nil
}

// Dollars writes cents with commas.
func Dollars(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	s := fmt.Sprint(c / 100)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, s, c%100)
}

func plain(c int64) string {
	if c == 0 {
		return ""
	}
	return fmt.Sprintf("%d.%02d", c/100, c%100)
}

// safe keeps a spreadsheet from running a cell as a formula.
func safe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// QuickBooks writes the lines with the columns QuickBooks Online asks for.
func (c *Close) QuickBooks(w io.Writer) error {
	out := csv.NewWriter(w)
	out.UseCRLF = true
	rows := [][]string{{"Journal No.", "Journal Date", "Account Name", "Debits", "Credits", "Description", "Name"}}
	for _, l := range c.Lines {
		d, err := time.Parse(time.DateOnly, l.Date)
		if err != nil {
			return err
		}
		rows = append(rows, []string{safe(l.Journal), d.Format("01/02/2006"), safe(l.Account), plain(l.Debit), plain(l.Credit), safe(l.Words), safe(l.Entity)})
	}
	return out.WriteAll(rows)
}

// Plain writes the lines for any other accounting program.
func (c *Close) Plain(w io.Writer) error {
	out := csv.NewWriter(w)
	rows := [][]string{{"journal_no", "date", "account", "customer", "debit", "credit", "description"}}
	for _, l := range c.Lines {
		rows = append(rows, []string{safe(l.Journal), l.Date, safe(l.Account), safe(l.Entity), plain(l.Debit), plain(l.Credit), safe(l.Words)})
	}
	return out.WriteAll(rows)
}

// Markdown is the month as a page to read.
func (c *Close) Markdown(name string) string {
	var s strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&s, f, a...) }
	t, _ := time.Parse("2006-01", c.Month)
	p("# %s, %s\n\nJournal for the accountant, on %s. Totals only: no trip or patient is in it. This month is closed and will not change.\n\n", name, t.Format("January 2006"), c.Basis)
	p("| Account | Opening | Debits | Credits | Closing |\n|---|---:|---:|---:|---:|\n")
	var d, r int64
	for _, b := range c.Balances {
		p("| %s | %s | %s | %s | %s |\n", b.Account, side(b.Opening), Dollars(b.Debit), Dollars(b.Credit), side(b.Closing))
		d, r = d+b.Debit, r+b.Credit
	}
	p("| **Total** | | **%s** | **%s** | |\n\nDr is a debit balance and Cr a credit balance.\n\n", Dollars(d), Dollars(r))
	p("Bank deposits from payers this month: %s. Compare this with the bank statement.\n", Dollars(c.Deposits))
	if c.LateCount > 0 {
		p("\n**%d events are dated in months that were already closed.** They are in this month under their own journal number, %s of debits.\n", c.LateCount, Dollars(c.LateCents))
	}
	return s.String()
}

func side(v int64) string {
	switch {
	case v > 0:
		return Dollars(v) + " Dr"
	case v < 0:
		return Dollars(-v) + " Cr"
	}
	return "$0.00"
}

// ErrClosed means the month was already closed.
var ErrClosed = errors.New("that month is already closed")

// Save writes a closed month. It refuses to write one twice.
func Save(dir string, c *Close) error {
	c.SHA256 = ""
	c.SHA256 = c.sum()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	// Written in full under another name first, so a crash cannot leave half a month. Link fails if the month is there.
	tmp, err := os.CreateTemp(dir, ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(raw, '\n'))
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), filepath.Join(dir, c.Month+".json")); errors.Is(err, os.ErrExist) {
		return ErrClosed
	} else if err != nil {
		return err
	}
	return nil
}

// Load reads every closed month in order and checks that nobody changed one.
func Load(dir, agency string) ([]*Close, error) {
	names, err := filepath.Glob(filepath.Join(dir, "????-??.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	var out []*Close
	for _, n := range names {
		raw, err := os.ReadFile(n)
		if err != nil {
			return nil, err
		}
		c := &Close{}
		if err := json.Unmarshal(raw, c); err != nil {
			return nil, fmt.Errorf("%s: %w", n, err)
		}
		if c.AgencyID != agency {
			return nil, fmt.Errorf("%s belongs to %s, not %s", n, c.AgencyID, agency)
		}
		prev, next := "", c.Month
		if len(out) > 0 {
			prev, next = out[len(out)-1].SHA256, After(out[len(out)-1].Month)
		}
		if c.sum() != c.SHA256 || c.Before != prev || c.Month != next || filepath.Base(n) != c.Month+".json" {
			return nil, fmt.Errorf("%s was changed after it was closed, or a month before it is missing", n)
		}
		out = append(out, c)
	}
	return out, nil
}

// Difference is one account whose balance is not what we say.
type Difference struct {
	Account string `json:"account"`
	Ours    int64  `json:"ours_cents"`
	Theirs  int64  `json:"theirs_cents"`
	Words   string `json:"words"`
}

// Compare holds the accountant's trial balance against a closed month. It needs the columns
// account, debit and credit, in any order, and looks only at accounts we post to.
func (c *Close) Compare(r io.Reader) ([]Difference, error) {
	in := csv.NewReader(r)
	in.FieldsPerRecord = -1
	rows, err := in.ReadAll()
	if err != nil {
		return nil, err
	}
	at := map[string]int{}
	start := -1
	for i, row := range rows {
		for j, h := range row {
			at[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = j
		}
		_, a := at["account"]
		_, d := at["debit"]
		_, k := at["credit"]
		if a && d && k {
			start = i + 1
			break
		}
		at = map[string]int{}
	}
	if start < 0 {
		return nil, errors.New("the trial balance needs a row with the headings Account, Debit and Credit")
	}
	theirs, seen := map[string]int64{}, map[string]bool{}
	for i, row := range rows[start:] {
		cell := func(h string) string {
			if j := at[h]; j < len(row) {
				return strings.TrimSpace(row[j])
			}
			return ""
		}
		name := cell("account")
		if name == "" {
			continue
		}
		d, err1 := Cents(cell("debit"))
		k, err2 := Cents(cell("credit"))
		if err := errors.Join(err1, err2); err != nil {
			return nil, fmt.Errorf("row %d, %s: %w", start+i+1, name, err)
		}
		theirs[name] += d - k
		seen[name] = true
	}
	out := []Difference{}
	for _, b := range c.Balances {
		switch v := theirs[b.Account]; {
		case !seen[b.Account] && b.Closing != 0:
			out = append(out, Difference{b.Account, b.Closing, 0, "The trial balance does not have this account."})
		case v == -b.Closing && v != 0:
			out = append(out, Difference{b.Account, b.Closing, v, "The amount is right and the side is wrong: debit and credit were swapped."})
		case v != b.Closing:
			w := fmt.Sprintf("Off by %s.", Dollars(v-b.Closing))
			if v == b.Opening {
				w += " This is the balance from before the month, so its journal was not posted."
			} else if v == b.Closing+b.Debit-b.Credit {
				w += " This month's journal seems to be posted twice."
			}
			out = append(out, Difference{b.Account, b.Closing, v, w})
		}
	}
	return out, nil
}

// Cents reads an amount as people write it. Nothing it is not sure of gets through.
func Cents(s string) (int64, error) {
	raw := s
	s = strings.NewReplacer("$", "", " ", "").Replace(s)
	if s == "" || s == "-" {
		return 0, nil
	}
	sign := int64(1)
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		sign, s = -1, s[1:len(s)-1]
	} else if strings.HasPrefix(s, "-") {
		sign, s = -1, s[1:]
	}
	whole, part, dot := strings.Cut(s, ".")
	if groups := strings.Split(whole, ","); len(groups) > 1 {
		for i, g := range groups {
			if i > 0 && len(g) != 3 || i == 0 && (len(g) == 0 || len(g) > 3) {
				return 0, fmt.Errorf("%q is not an amount", raw)
			}
		}
		whole = strings.Join(groups, "")
	}
	if len(part) == 1 {
		part += "0"
	}
	if whole == "" || len(whole) > 13 || dot && len(part) != 2 {
		return 0, fmt.Errorf("%q is not an amount", raw)
	}
	n := int64(0)
	for _, r := range whole + (part + "00")[:2] {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("%q is not an amount", raw)
		}
		n = n*10 + int64(r-'0')
	}
	return sign * n, nil
}
