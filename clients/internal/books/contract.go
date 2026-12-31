package books

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Fee is what we charge for one kind of payer.
type Fee struct {
	PayerKinds []string `json:"payer_kinds"`
	Type       string   `json:"type"`                   // percent, per_trip or none
	Bps        int64    `json:"percent_bps,omitempty"`  // of money collected: 6% is 600
	Cents      int64    `json:"amount_cents,omitempty"` // for each trip billed
}

// Terms are the money side of a contract.
type Terms struct {
	MoneyGoesTo  string `json:"money_goes_to"` // agency, or billing_company when payers pay us on its behalf
	Fees         []Fee  `json:"fees"`
	MinimumCents int64  `json:"monthly_minimum_cents"`
	DueDays      int    `json:"due_days"`
}

// Contract is one agreement with an agency.
type Contract struct {
	ID         string `json:"contract_id"`
	StartsOn   string `json:"starts_on"` // YYYY-MM
	Terms      Terms  `json:"terms"`
	MadeBy     string `json:"made_by"`
	ApprovedBy string `json:"approved_by"` // empty while it waits
}

// PercentRule is why a percentage is refused when payers pay us.
const PercentRule = "When %s pays the billing company on the agency's behalf, the fee cannot depend on the amount billed or collected (%s). Charge a fixed amount for each trip, or have the payer pay the agency's own account."

var percentLaw = map[string]string{"medicare": "42 CFR 424.73 and 424.80", "medicaid": "42 CFR 447.10(f)"}

// Check refuses terms that leave a payer out, name one twice, or break the rule above.
func (c *Terms) Check() error {
	if !oneOf(c.MoneyGoesTo, "agency", "billing_company") {
		return bad("bad_terms", "Say who the payers pay: the agency or the billing company.")
	}
	if c.MinimumCents < 0 || c.MinimumCents > 1e9 || c.DueDays < 0 || c.DueDays > 120 {
		return bad("bad_terms", "The monthly minimum cannot be negative, and the time to pay is 0 to 120 days.")
	}
	seen := map[string]bool{}
	for _, f := range c.Fees {
		switch f.Type {
		case "percent":
			if f.Bps < 1 || f.Bps > 3000 || f.Cents != 0 {
				return bad("bad_terms", "A percentage fee must be more than 0%% and no more than 30%%.")
			}
		case "per_trip":
			if f.Cents < 1 || f.Cents > 100000 || f.Bps != 0 {
				return bad("bad_terms", "A fee for each trip must be more than $0 and no more than $1,000.")
			}
		case "none":
			if f.Bps != 0 || f.Cents != 0 {
				return bad("bad_terms", "A payer without a fee cannot have an amount.")
			}
		default:
			return bad("bad_terms", "A fee is a percentage, an amount for each trip, or none.")
		}
		for _, k := range f.PayerKinds {
			if PayerKinds[k] == "" {
				return bad("bad_terms", "The payer kind %q is not known.", k)
			}
			if seen[k] {
				return bad("bad_terms", "%s has two fees.", PayerKinds[k])
			}
			seen[k] = true
			if law := percentLaw[k]; law != "" && f.Type == "percent" && c.MoneyGoesTo == "billing_company" {
				return bad("percent_not_allowed", PercentRule, PayerKinds[k], law)
			}
		}
	}
	for _, k := range Kinds {
		if !seen[k] {
			return bad("bad_terms", "%s has no fee. Use \"none\" if you do not charge for it.", PayerKinds[k])
		}
	}
	return nil
}

// Words says a fee in plain language.
func (f Fee) Words() string {
	switch f.Type {
	case "percent":
		return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%d.%02d", f.Bps/100, f.Bps%100), "0"), ".") + "% of money collected"
	case "per_trip":
		return Dollars(f.Cents) + " for each trip billed"
	}
	return "no fee"
}

// For lists the payers of a fee in words.
func (f Fee) For() string {
	out := []string{}
	for _, k := range Kinds {
		if slices.Contains(f.PayerKinds, k) {
			out = append(out, PayerKinds[k])
		}
	}
	if len(out) == len(Kinds) {
		return "Everyone"
	}
	return strings.Join(out, ", ")
}

type contractRow struct {
	ID, StartsOn       string
	Terms              []byte
	MadeBy, ApprovedBy string
}

func (t *Tx) contracts(where string, a ...any) ([]Contract, error) {
	rows, err := rowsOf[contractRow](t, "SELECT contract_id, to_char(starts_on,'YYYY-MM'), terms, made_by, coalesce(approved_by,'') FROM contracts WHERE agency_id=$1 AND dropped_at IS NULL "+where, append([]any{t.Agency.ID}, a...)...)
	if err != nil {
		return nil, err
	}
	out := make([]Contract, len(rows))
	for i, r := range rows {
		out[i] = Contract{ID: r.ID, StartsOn: r.StartsOn, MadeBy: r.MadeBy, ApprovedBy: r.ApprovedBy}
		if err := json.Unmarshal(r.Terms, &out[i].Terms); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Contracts lists an agency's contracts, newest first.
func (s *Service) Contracts(ctx context.Context, agency string) (out []Contract, err error) {
	err = s.In(ctx, agency, func(t *Tx) (err error) {
		out, err = t.contracts("ORDER BY starts_on DESC, made_at DESC")
		return
	})
	return
}

// contractFor returns the approved contract of a month, or nil.
func (t *Tx) contractFor(month string) (*Contract, error) {
	l, err := t.contracts("AND approved_at IS NOT NULL AND starts_on <= $2 ORDER BY starts_on DESC LIMIT 1", month+"-01")
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return &l[0], nil
}

// ProposeContract writes a contract down. It has no effect until someone else approves it.
func (s *Service) ProposeContract(ctx context.Context, v *Viewer, agency, starts string, terms Terms) (id string, err error) {
	if err := v.can(agency, "money"); err != nil {
		return "", err
	}
	if err := terms.Check(); err != nil {
		return "", err
	}
	if !goodDay(starts + "-01") {
		return "", bad("bad_month", "The first month must be written YYYY-MM.")
	}
	id = newID("con")
	return id, s.In(ctx, agency, func(t *Tx) error {
		if err := t.notClosed(starts, false); err != nil {
			return err
		}
		if err := t.exec("INSERT INTO contracts (agency_id, contract_id, starts_on, terms, made_by, made_at) VALUES ($1,$2,$3,$4,$5,$6)", agency, id, starts+"-01", mustJSON(terms), v.ID, t.Now); err != nil {
			return err
		}
		return t.log(v.Name, "contract.proposed", id, terms)
	})
}

// notClosed refuses to change the price of a month we already billed.
func (t *Tx) notClosed(month string, alone bool) error {
	closed, err := t.lockMonth(alone)
	if err == nil && month <= closed {
		var billed bool // a month that closed without any contract still waits for its first one
		if _, err = t.one("SELECT EXISTS (SELECT 1 FROM invoices WHERE agency_id=$1 AND kind='invoice' AND period >= $2)", []any{t.Agency.ID, month + "-01"}, &billed); err == nil && billed {
			return clash("month_closed", "%s is already closed and billed. Start the contract in %s or later.", month, NextMonth(closed))
		}
	}
	return err
}

// DecideContract approves or drops a contract. The person who wrote it cannot approve it.
func (s *Service) DecideContract(ctx context.Context, v *Viewer, agency, id string, approve bool) error {
	if err := v.can(agency, "money"); err != nil {
		return err
	}
	return s.In(ctx, agency, func(t *Tx) error {
		closing, err := t.lockMonth(true) // before reading, so two approvals cannot cross
		if _ = closing; err != nil {
			return err
		}
		l, err := t.contracts("AND contract_id=$2", id)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return ErrNotFound
		}
		c := l[0]
		if c.ApprovedBy != "" {
			return clash("already_decided", "This contract is already approved.")
		}
		if !approve {
			if err := t.exec("UPDATE contracts SET dropped_at=$3 WHERE agency_id=$1 AND contract_id=$2", agency, id, t.Now); err != nil {
				return err
			}
			return t.log(v.Name, "contract.dropped", id, nil)
		}
		if c.MadeBy == v.ID {
			return clash("second_person", "Someone else has to approve a contract you wrote.")
		}
		if err := t.notClosed(c.StartsOn, true); err != nil {
			return err
		}
		var taken bool
		if _, err := t.one("SELECT EXISTS (SELECT 1 FROM contracts WHERE agency_id=$1 AND starts_on=$2 AND approved_at IS NOT NULL)", []any{agency, c.StartsOn + "-01"}, &taken); err != nil {
			return err
		}
		if taken {
			return clash("month_taken", "Another approved contract already starts in %s.", c.StartsOn)
		}
		if err := t.exec("UPDATE contracts SET approved_by=$3, approved_at=$4 WHERE agency_id=$1 AND contract_id=$2", agency, id, v.ID, t.Now); err != nil {
			return err
		}
		return t.log(v.Name, "contract.approved", id, nil)
	})
}
