package engine

import (
	"cmp"
	"fmt"
	"slices"

	"loadedmile/demo/payments/x12"
)

// remit is one payment on its way through the engine.
type remit struct {
	x12.Remit
	id       string
	file     string
	payer    *Payer
	agency   *Agency
	funded   bool
	why      string // why it is not funded
	deposits []*Deposit
	bank     Cents
	postDate string
	status   string
	copyOf   *remit
	posted   Cents
	heldCash Cents
	provider Cents
	notes    []string
}

// Balance proves one payment to the penny:
// posted + held + provider_level + unexplained = remit, and remit + bank_difference = bank.
type Balance struct {
	RemitID        string   `json:"remit_id"`
	File           string   `json:"file"`
	AgencyID       string   `json:"agency_id,omitempty"`
	PayerID        string   `json:"payer_id,omitempty"`
	PayerName      string   `json:"payer_name,omitempty"`
	Trace          string   `json:"trace,omitempty"`
	PaymentDate    string   `json:"payment_date,omitempty"`
	DepositIDs     []string `json:"deposit_ids"`
	Bank           Cents    `json:"bank_cents"`
	Remit          Cents    `json:"remit_cents"`
	Posted         Cents    `json:"posted_cents"`
	Held           Cents    `json:"held_cents"`
	Provider       Cents    `json:"provider_level_cents"`
	Unexplained    Cents    `json:"unexplained_cents"`
	BankDifference Cents    `json:"bank_difference_cents"`
	Status         string   `json:"status"`
	CopyOf         string   `json:"copy_of,omitempty"`
	Problems       []string `json:"problems"`
}

// FileResult says what became of one file.
type FileResult struct {
	File     string   `json:"file"`
	Status   string   `json:"status"` // read, read_with_problems, unreadable
	Payments int      `json:"payments"`
	Problems []string `json:"problems"`
}

// Balance statuses.
const (
	StatusBalanced    = "balanced"
	StatusHeldLines   = "balanced_with_held_lines"
	StatusUnexplained = "does_not_add_up"
	StatusBankDiffers = "bank_differs"
	StatusNoDeposit   = "waiting_for_deposit"
	StatusNoMoney     = "no_money_due"
	StatusCopy        = "copy_ignored"
	StatusTest        = "test_file_ignored"
	StatusDebit       = "payer_wants_money"
)

func (e *engine) readFiles() {
	files := slices.Clone(e.in.Files)
	slices.SortFunc(files, func(a, b File) int { return cmp.Compare(a.Name, b.Name) })
	groups := map[string][]*remit{}
	var order []string
	for _, f := range files {
		x := x12.Parse(f.Data)
		fr := FileResult{File: f.Name, Status: "read", Payments: len(x.Remits), Problems: append([]string{}, x.Problems...)}
		if x.Err != nil {
			fr.Status, fr.Problems = "unreadable", append(fr.Problems, x.Err.Error())
		}
		for _, r := range x.Remits {
			rs := &remit{Remit: r, file: f.Name}
			rs.payer, rs.agency = e.whoPays(r), e.whoIsPaid(r)
			for _, p := range r.Problems {
				rs.notes = append(rs.notes, p)
				fr.Problems = append(fr.Problems, p)
			}
			e.remits = append(e.remits, rs)
			key := fmt.Sprint(r.Test, idOr(rs.payer), "\x00", r.Trace, "\x00", r.Amount, "\x00", r.PayeeIDs)
			if r.Trace == "" {
				key += "\x00" + signature(r)
			}
			if groups[key] == nil {
				order = append(order, key)
			}
			groups[key] = append(groups[key], rs)
		}
		if fr.Status == "read" && len(fr.Problems) > 0 {
			fr.Status = "read_with_problems"
		}
		e.out.Files = append(e.out.Files, fr)
	}
	// The same payment often arrives twice. Keep the best copy, use it once.
	for _, key := range order {
		g := groups[key]
		best := slices.MinFunc(g, func(a, b *remit) int { return cmp.Compare(damage(a.Remit), damage(b.Remit)) })
		for _, rs := range g {
			rs.id = "rm-" + digest(key)
			if rs == best {
				continue
			}
			rs.copyOf, rs.status = best, StatusCopy
			if damage(rs.Remit) == 0 && signature(rs.Remit) != signature(best.Remit) {
				rs.notes = append(rs.notes, "this copy has the same trace and total as "+best.file+" but different claims; ask the payer which one is right")
				best.notes = append(best.notes, rs.file+" has the same trace and total but different claims; ask the payer which one is right")
			}
		}
	}
}

func idOr(p *Payer) string {
	if p == nil {
		return ""
	}
	return p.PayerID
}

func damage(r x12.Remit) int {
	n := len(r.Problems)
	if !r.Complete {
		n += 1000
	}
	for _, c := range r.Claims {
		n += len(c.Problems)
		for _, l := range c.Lines {
			n += len(l.Problems)
		}
	}
	return n
}

// signature is the money content of a payment, for telling true copies apart.
func signature(r x12.Remit) string {
	s := r.Control + r.Date
	for _, c := range r.Claims {
		s += fmt.Sprint("|", c.ClaimNo, c.Status, c.Charge, c.Paid)
		for _, l := range c.Lines {
			s += fmt.Sprint(",", l.Code, l.Charge, l.Paid)
		}
	}
	return s + fmt.Sprint(r.ProviderAdjs)
}

func (e *engine) whoPays(r x12.Remit) *Payer {
	for i := range e.in.Payers {
		p := &e.in.Payers[i]
		if slices.ContainsFunc(p.RemitIDs, func(id string) bool { return id != "" && slices.Contains(r.PayerIDs, id) }) {
			return p
		}
	}
	for i := range e.in.Payers {
		if p := &e.in.Payers[i]; loose(p.Name) != "" && loose(p.Name) == loose(r.PayerName) {
			return p
		}
	}
	return nil
}

func (e *engine) whoIsPaid(r x12.Remit) *Agency {
	for i := range e.in.Agencies {
		a := &e.in.Agencies[i]
		if a.NPI != "" && slices.Contains(r.PayeeIDs, a.NPI) {
			return a
		}
	}
	for i := range e.in.Agencies {
		a := &e.in.Agencies[i]
		if a.TaxID != "" && slices.Contains(r.PayeeIDs, a.TaxID) {
			return a
		}
	}
	return nil
}

// matchDeposits decides which payments have really reached the bank. A payment
// is funded only when the bank shows exactly its amount.
func (e *engine) matchDeposits() {
	used := map[string]bool{}
	take := func(rs *remit, ds ...*Deposit) {
		rs.funded, rs.deposits, rs.postDate = true, ds, rs.Date
		for _, d := range ds {
			used[d.DepositID] = true
			rs.postDate = max(rs.postDate, d.Date)
		}
		rs.bank = rs.Amount
	}
	var open []*remit
	for _, rs := range e.remits {
		switch {
		case rs.status != "":
		case rs.Test:
			rs.status = StatusTest
		case rs.Debit && rs.Amount != 0:
			rs.status, rs.why = StatusDebit, "the payer marked this as money it wants from the agency"
		case rs.Amount < 0:
			rs.why = "the payment total is below zero"
		case rs.AmountMissing:
			rs.why = "the payment has no total to compare with the bank"
		case rs.Amount == 0:
			rs.funded, rs.postDate = true, rs.Date
		case rs.agency == nil:
			rs.why = "the payment is made out to an agency that is not on file"
		default:
			open = append(open, rs)
		}
	}
	mine := func(rs *remit, d *Deposit) bool {
		return !used[d.DepositID] && d.AgencyID == rs.agency.AgencyID && rs.Trace != "" && slices.Contains(d.Traces, rs.Trace)
	}
	each := func(rs *remit, yes func(*Deposit) bool) (ds []*Deposit) {
		for i := range e.in.Deposits {
			if yes(&e.in.Deposits[i]) {
				ds = append(ds, &e.in.Deposits[i])
			}
		}
		return ds
	}
	// One payment, one deposit.
	for _, rs := range open {
		for _, d := range each(rs, func(d *Deposit) bool { return mine(rs, d) && len(d.Traces) == 1 && d.Amount == rs.Amount }) {
			take(rs, d)
			break
		}
	}
	// One payment that arrived as several deposits.
	for _, rs := range open {
		if rs.funded {
			continue
		}
		var sum Cents
		ds := each(rs, func(d *Deposit) bool { return mine(rs, d) && len(d.Traces) == 1 })
		for _, d := range ds {
			sum += d.Amount
		}
		if len(ds) > 1 && sum == rs.Amount {
			take(rs, ds...)
		}
	}
	// One deposit that holds several payments, such as a stack of checks.
	for i := range e.in.Deposits {
		d := &e.in.Deposits[i]
		var sum Cents
		var group []*remit
		for _, rs := range open {
			if !rs.funded && mine(rs, d) {
				group, sum = append(group, rs), sum+rs.Amount
			}
		}
		if len(d.Traces) > 1 && len(group) > 0 && sum == d.Amount {
			for _, rs := range group {
				take(rs, d)
			}
		}
	}
	// A bank line with no trace: take it only when one payment and one deposit fit.
	fits := func(rs *remit, d *Deposit) bool {
		return !used[d.DepositID] && len(d.Traces) == 0 && d.AgencyID == rs.agency.AgencyID && d.Amount == rs.Amount &&
			loose(d.PayerName) != "" && rs.payer != nil && loose(d.PayerName) == loose(rs.payer.Name) && daysBetween(rs.Date, d.Date) >= 0 && daysBetween(rs.Date, d.Date) <= 5
	}
	for _, rs := range open {
		if rs.funded {
			continue
		}
		ds := each(rs, func(d *Deposit) bool { return fits(rs, d) })
		if len(ds) != 1 || slices.ContainsFunc(open, func(o *remit) bool { return o != rs && !o.funded && fits(o, ds[0]) }) {
			continue
		}
		take(rs, ds[0])
		rs.notes = append(rs.notes, "the bank line had no trace; matched by payer, amount and date")
	}
	for _, rs := range open {
		if rs.funded {
			continue
		}
		rs.status, rs.why = StatusNoDeposit, "the bank does not show this payment yet"
		if ds := each(rs, func(d *Deposit) bool { return mine(rs, d) }); len(ds) > 0 {
			rs.status = StatusBankDiffers
			for _, d := range ds {
				rs.deposits, rs.bank = append(rs.deposits, d), rs.bank+d.Amount
				used[d.DepositID] = true
			}
			rs.why = fmt.Sprintf("the payment says %s but the bank shows %s", rs.Amount, rs.bank)
		} else if ds := each(rs, func(d *Deposit) bool {
			return !used[d.DepositID] && slices.Contains(d.Traces, rs.Trace) && rs.Trace != ""
		}); len(ds) > 0 {
			rs.why = "the money went into the bank account of agency " + ds[0].AgencyID
		}
	}
	for i := range e.in.Deposits {
		if d := &e.in.Deposits[i]; !used[d.DepositID] {
			e.out.Missing = append(e.out.Missing, Missing{Kind: MissingRemit, AgencyID: d.AgencyID, DepositID: d.DepositID, Amount: d.Amount, Since: d.Date, Days: daysBetween(d.Date, e.in.AsOf),
				Why: "The bank shows this money, but no payment file explains it. Ask the payer for the 835."})
		}
	}
}

// settle writes the penny proof for every payment.
func (e *engine) settle() {
	for _, rs := range e.remits {
		b := Balance{RemitID: rs.id, File: rs.file, PayerID: idOr(rs.payer), PayerName: rs.PayerName, Trace: rs.Trace, PaymentDate: rs.Date, DepositIDs: []string{}, Bank: rs.bank, Remit: rs.Amount, Problems: append([]string{}, rs.notes...)}
		if rs.agency != nil {
			b.AgencyID = rs.agency.AgencyID
		}
		for _, d := range rs.deposits {
			b.DepositIDs = append(b.DepositIDs, d.DepositID)
		}
		if rs.copyOf != nil || rs.status == StatusTest {
			b.Status, b.Bank = rs.status, 0
			if rs.copyOf != nil {
				b.CopyOf = rs.copyOf.file
			}
			e.out.Balances = append(e.out.Balances, b)
			continue
		}
		b.Posted, b.Held, b.Provider = rs.posted, rs.heldCash, rs.provider
		b.Unexplained = b.Remit - b.Posted - b.Held - b.Provider
		b.BankDifference = b.Bank - b.Remit
		switch {
		case rs.status != "":
			b.Status = rs.status
		case b.Unexplained != 0 || !rs.funded:
			b.Status = StatusUnexplained
		case slices.ContainsFunc(e.held, func(h *Held) bool { return h.RemitID == rs.id }):
			b.Status = StatusHeldLines
		case rs.Amount == 0:
			b.Status = StatusNoMoney
		default:
			b.Status = StatusBalanced
		}
		if rs.why != "" {
			b.Problems = append(b.Problems, rs.why)
		}
		if b.Unexplained != 0 {
			b.Problems = append(b.Problems, fmt.Sprintf("the claims and adjustments do not add up to the payment; %s is unexplained", b.Unexplained))
			if rs.funded && rs.Amount != 0 && rs.agency != nil {
				e.post(Entry{Date: rs.postDate, Kind: KindUnexplained, AgencyID: rs.agency.AgencyID, PayerID: idOr(rs.payer), RemitID: rs.id, Cash: b.Unexplained, Note: "kept apart until the payer explains it"})
			}
		}
		e.out.Balances = append(e.out.Balances, b)
	}
}
