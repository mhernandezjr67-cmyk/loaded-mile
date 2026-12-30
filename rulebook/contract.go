package rulebook

import (
	"fmt"
	"slices"
	"strings"
)

// Contract is one agency's own agreement with one payer. An agency can only
// ever be answered from its own contracts.
type Contract struct {
	ContractID string `json:"contract_id"`
	AgencyID   string `json:"agency_id"`
	PayerID    string `json:"payer_id"`
	PayerName  string `json:"payer_name"`
	StartDate  Date   `json:"start_date"`
	EndDate    Date   `json:"end_date"`
	// Document says where the signed contract is, so a person can check it.
	Document  string `json:"document"`
	EnteredBy string `json:"entered_by"`
	// FollowsRulesOf is medicare, texas_medicaid or empty. When it is empty,
	// questions the contract does not settle are refused.
	FollowsRulesOf string `json:"follows_rules_of,omitempty"`
	Rates          Rates  `json:"rates"`
	FilingDays     int    `json:"filing_days,omitempty"`
	AppealDays     int    `json:"appeal_days,omitempty"`
	// PriorAuthCodes lists codes that need authorization. An empty list means
	// none do. Leaving it out means nobody has said.
	PriorAuthCodes *[]string `json:"prior_auth_codes,omitempty"`

	Status      string `json:"status"`
	ConfirmedBy string `json:"confirmed_by,omitempty"`
	ConfirmedAt string `json:"confirmed_at,omitempty"`
}

// Rates says how the payer pays. Method is fees, percent_of_medicare,
// percent_of_texas_medicaid or percent_of_charge.
type Rates struct {
	Method string `json:"method"`
	// HundredthsPercent is 12500 for 125 percent.
	HundredthsPercent int64            `json:"hundredths_percent,omitempty"`
	FeesCents         map[string]int64 `json:"fees_cents,omitempty"`
	MileCodes         []string         `json:"mile_codes,omitempty"`
	NeverAboveCharge  *bool            `json:"never_above_charge"`
}

type UsedContract struct {
	ContractID string `json:"contract_id"`
	PayerName  string `json:"payer_name"`
	StartDate  Date   `json:"start_date"`
	EndDate    Date   `json:"end_date"`
	Status     string `json:"status"`
	Document   string `json:"document"`
}

func (c *Contract) check() error {
	for name, v := range map[string]string{"agency_id": c.AgencyID, "payer_id": c.PayerID, "payer_name": c.PayerName, "document": c.Document, "entered_by": c.EnteredBy} {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("%s is required", name)
		}
	}
	if c.PayerID == Medicare || c.PayerID == TexasMedicaid {
		return fmt.Errorf("payer_id %s is reserved for the official rules", c.PayerID)
	}
	if c.StartDate == "" || c.EndDate == "" || c.EndDate < c.StartDate {
		return fmt.Errorf("start_date and end_date are required, in order")
	}
	if c.FollowsRulesOf != "" && c.FollowsRulesOf != Medicare && c.FollowsRulesOf != TexasMedicaid {
		return fmt.Errorf("follows_rules_of must be medicare, texas_medicaid or empty")
	}
	if c.FilingDays < 0 || c.AppealDays < 0 {
		return fmt.Errorf("days cannot be negative")
	}
	r := c.Rates
	if r.NeverAboveCharge == nil {
		return fmt.Errorf("rates.never_above_charge must say true or false")
	}
	switch r.Method {
	case "fees":
		if len(r.FeesCents) == 0 || r.HundredthsPercent != 0 {
			return fmt.Errorf("the fees method needs fees_cents and no percent")
		}
		for code, v := range r.FeesCents {
			if v <= 0 {
				return fmt.Errorf("the fee for %s must be more than zero", code)
			}
		}
		for _, code := range r.MileCodes {
			if r.FeesCents[code] == 0 {
				return fmt.Errorf("mile code %s has no fee", code)
			}
		}
	case "percent_of_medicare", "percent_of_texas_medicaid", "percent_of_charge":
		if r.HundredthsPercent < 1 || r.HundredthsPercent > 100000 || len(r.FeesCents) > 0 {
			return fmt.Errorf("a percent method needs hundredths_percent from 1 to 100000 and no fees")
		}
	default:
		return fmt.Errorf("rates.method must be fees, percent_of_medicare, percent_of_texas_medicaid or percent_of_charge")
	}
	return nil
}

func (x *asker) contract() {
	if x.q.AgencyID == "" {
		x.need(false, "agency_id")
		x.halt()
	}
	i := slices.IndexFunc(x.b.contracts, func(c Contract) bool {
		return c.AgencyID == x.q.AgencyID && c.PayerID == x.q.Payer && x.q.TripDate >= c.StartDate && x.q.TripDate <= c.EndDate
	})
	if i < 0 {
		x.refuse(fmt.Sprintf("This agency has no contract with payer %q for %s.", x.q.Payer, x.q.TripDate))
	}
	c := x.b.contracts[i]
	x.a.Contract = &UsedContract{c.ContractID, c.PayerName, c.StartDate, c.EndDate, c.Status, c.Document}
	if c.Status != Verified {
		x.refuse("Nobody has confirmed this contract against the signed document yet.")
	}
	switch x.q.Question {
	case "price":
		x.contractPrice(c)
	case "filing_deadline":
		if c.FilingDays == 0 {
			x.refuse("The contract entry does not say how long the agency has to file.")
		}
		due := x.q.TripDate.AddDays(c.FilingDays)
		x.due(due, due, "trip_date")
	case "appeal_deadline":
		if c.AppealDays == 0 {
			x.refuse("The contract entry does not say how long the agency has to appeal.")
		}
		x.need(x.t.NoticeDate != "", "notice_date")
		x.halt()
		due := x.t.NoticeDate.AddDays(c.AppealDays)
		x.due(due, due, "notice_date")
	case "prior_auth":
		if c.PriorAuthCodes == nil {
			x.refuse("The contract entry does not say which codes need prior authorization.")
		}
		x.need(x.t.HCPCS != "", "hcpcs")
		x.halt()
		a := x.t.Authorization
		needed := has(*c.PriorAuthCodes, x.t.HCPCS)
		met := !needed || a != nil && a.Number != "" && a.Decision == "approved"
		x.a.Result["needed"], x.a.Result["met"] = map[bool]string{true: "yes", false: "no"}[needed], met
		if !met {
			x.person("The contract needs an approved authorization for " + x.t.HCPCS + ".")
		}
	default:
		if c.FollowsRulesOf == "" {
			x.refuse("The contract entry does not say whose rules this payer follows.")
		}
		x.borrow(c.FollowsRulesOf, x.q.Question)
	}
}

// borrow answers with another payer's rules because the contract says to.
func (x *asker) borrow(payer, question string) *Answer {
	q := x.q
	q.Payer, q.Question = payer, question
	a := x.b.Ask(q)
	x.a.Status, x.a.Result, x.a.Why, x.a.Missing = a.Status, a.Result, append(x.a.Why, a.Why...), a.Missing
	x.a.Rules = append(x.a.Rules, a.Rules...)
	return a
}

func (x *asker) contractPrice(c Contract) {
	r := c.Rates
	pr := &pricer{x: x}
	charge := func(code string) (int64, bool) {
		v, ok := x.t.ChargesCents[code]
		if ok && v <= 0 {
			x.refuse(fmt.Sprintf("The charge for %s is %d cents. It must be more than zero.", code, v))
		}
		return v, ok
	}
	add := func(code, units string, fee amount) {
		if *r.NeverAboveCharge {
			pr.add(code, units, fee)
			return
		}
		l := Line{HCPCS: code, Units: units, FeeScheduleCents: fee.whole()}
		if v, ok := charge(code); ok {
			l.ChargeCents = &v
		}
		allowed := l.FeeScheduleCents
		l.AllowedCents = &allowed
		pr.total += allowed
		pr.lines = append(pr.lines, l)
	}
	switch r.Method {
	case "percent_of_charge":
		if len(x.t.ChargesCents) == 0 {
			x.need(false, "charges_cents")
			x.halt()
		}
		for _, code := range sortedKeys(x.t.ChargesCents) {
			v, _ := charge(code)
			add(code, "", cents(v).times(r.HundredthsPercent, 10000))
		}
	case "fees":
		if c.FollowsRulesOf == "" {
			x.need(x.t.HCPCS != "", "hcpcs")
			x.halt()
			for _, code := range r.MileCodes {
				if code == x.t.HCPCS {
					x.refuse(code + " is a mileage code, not a level of service.")
				}
			}
			x.refuse("The contract entry does not say whose rules set the billed miles.")
		}
		code := x.t.HCPCS
		if code == "" {
			a := x.borrow(c.FollowsRulesOf, "level")
			if a.Status != Answered {
				panic(stop{})
			}
			code, _ = a.Result["hcpcs"].(string)
		}
		x.need(x.t.Vehicle != "", "vehicle")
		x.halt()
		x.checkCode(code)
		if r.FeesCents[code] == 0 {
			x.refuse("The contract has no fee for " + code + ".")
		}
		x.a.Result = map[string]any{}
		a := x.borrow(c.FollowsRulesOf, "mileage")
		if a.Status != Answered {
			panic(stop{})
		}
		mileCode, _ := a.Result["hcpcs"].(string)
		units, _ := ParseMiles(a.Result["units"].(string))
		x.a.Result = map[string]any{}
		if x.t.PatientsOnBoard != 1 {
			x.need(x.t.PatientsOnBoard > 0, "patients_on_board")
			x.halt()
			x.person("The contract entry does not say how to pay for more than one patient on board.")
			panic(stop{})
		}
		add(code, "1", cents(r.FeesCents[code]))
		if units > 0 {
			if r.FeesCents[mileCode] == 0 {
				x.refuse("The contract has no fee for " + mileCode + ".")
			}
			add(mileCode, units.String(), milesTimes(r.FeesCents[mileCode], units))
		}
	default:
		payer := strings.TrimPrefix(r.Method, "percent_of_")
		// The percent applies to the fee schedule, not to the lesser of the
		// charge and the fee, so the charges are compared afterwards.
		q := x.q
		q.Payer = payer
		a := x.b.Ask(q)
		x.a.Rules = a.Rules
		lines, _ := a.Result["lines"].([]Line)
		waiting := a.Status == NeedsPerson && len(a.Missing) > 0 && allCharges(a.Missing)
		if a.Status != Answered && !waiting || len(lines) == 0 {
			x.a.Status, x.a.Why, x.a.Missing = a.Status, a.Why, a.Missing
			panic(stop{})
		}
		for _, l := range lines {
			add(l.HCPCS, l.Units, cents(l.FeeScheduleCents).times(r.HundredthsPercent, 10000))
		}
	}
	pr.finish()
}

func allCharges(missing []string) bool {
	for _, m := range missing {
		if !strings.HasPrefix(m, "charges_cents") {
			return false
		}
	}
	return true
}

func decodeContract(raw []byte) (Contract, error) {
	var c Contract
	if err := strict(raw, &c); err != nil {
		return c, err
	}
	if c.Status != "" || c.ConfirmedBy != "" || c.ConfirmedAt != "" || c.ContractID != "" {
		return c, fmt.Errorf("contract_id, status and confirmation are set by the rulebook, not by the person entering the contract")
	}
	c.Status = Unverified
	return c, c.check()
}
