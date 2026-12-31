// Package tax knows how Texas taxes a billing company's fees: which work is taxed, which
// customers do not pay, what a single price for mixed work does, and when to file.
package tax

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Day is how a date is written.
const Day = "2006-01-02"

// Refused is a request that can not be done as it is, and why.
type Refused string

func (r Refused) Error() string { return string(r) }

func refuse(f string, a ...any) error { return Refused(fmt.Sprintf(f, a...)) }

// How a kind of work is taxed.
const (
	Free     = "free"    // no sales tax
	Full     = "taxed"   // tax on the whole price
	Data     = "data"    // data processing: tax on 80 percent of the price
	Unsettle = "unclear" // no rule, ruling or law says it
)

// Work is one kind of work a billing company does.
type Work struct {
	ID     string `json:"work_id"`
	Name   string `json:"name"`
	How    string `json:"how"`     // free, taxed, data or unclear
	Until  string `json:"careful"` // for unclear work: what is done until the company decides
	Why    string `json:"why"`
	Source string `json:"source"`
}

const (
	law0039  = "https://statutes.capitol.texas.gov/Docs/TX/htm/TX.151.htm#151.0039"
	ruling18 = "https://ezel.ai/tax-rulings/tx/201807025l-taxable-and-nontaxable-services-lump-sum-charge-5-rule-allocation"
	news26   = "https://comptroller.texas.gov/taxes/tax-policy-news/2026-october.php"
	rule354  = "https://www.law.cornell.edu/regulations/texas/34-Tex-Admin-Code-SS-3-354"
	rule355  = "https://www.law.cornell.edu/regulations/texas/34-Tex-Admin-Code-SS-3-355"
	law351   = "https://statutes.capitol.texas.gov/Docs/TX/htm/TX.151.htm#151.351"
)

// Works is every kind of work, in the order a trip goes through them.
var Works = []Work{
	{"coding", "Coding a trip", Free, "", "Coding before the first claim is left out of taxable insurance services.", law0039},
	{"eligibility", "Checking insurance", Free, "", "Checking coverage before the first claim is left out of taxable insurance services.", law0039},
	{"claim_filing", "Preparing and sending the first claim", Free, "", "Preparing and filing the first claim is left out of taxable insurance services.", law0039},
	{"prior_approval", "Asking for approval before a ride", Unsettle, Full, "It comes before the claim, but the law's list of billing work does not name it.", law0039},
	{"status_checks", "Asking what became of a claim", Free, "", "A 2018 ruling: free as a small part of sending the first claim.", ruling18},
	{"resubmission", "Correcting and resending a claim", Full, "", "Work on a claim after it was first sent is claims processing.", rule355},
	{"appeals", "Appealing a denied claim", Full, "", "A 2018 ruling about a medical billing company: appeals are a taxable insurance service.", ruling18},
	{"payer_disputes", "Disputes over what a plan owes", Full, "", "A 2026 ruling: sending in and managing a dispute for a provider is a taxable insurance service.", news26},
	{"payment_posting", "Posting payments", Unsettle, Full, "It comes after the first claim, and no ruling we found names it.", rule355},
	{"patient_bills", "Billing patients who are not late", Free, "", "Collecting current accounts is not debt collection.", rule354},
	{"collections", "Collecting late debts", Full, "", "Debt collection is taxed. For a share of what comes in, the tax is on the share kept.", rule354},
	{"software", "Use of software, stored data", Data, "", "Data processing is taxed on 80 percent of the price.", law351},
	{"reports", "Reports sold on their own", Unsettle, Data, "Making reports from data may be data processing.", law351},
	{"enrollment", "Signing an agency up with payers", Free, "", "Not on the state's list of taxable services.", rule355},
	{"advice", "Advice and training", Free, "", "Advice and training sold on their own are not taxable services.", rule354},
}

// Find gives a kind of work, or nil.
func Find(id string) *Work {
	if i := slices.IndexFunc(Works, func(w Work) bool { return w.ID == id }); i >= 0 {
		return &Works[i]
	}
	return nil
}

// Choice is what the company decided about unclear work, with its accountant.
type Choice struct {
	WorkID string `json:"work_id"`
	How    string `json:"how"`
	By     string `json:"by"`
	On     string `json:"on"`
	Why    string `json:"why"`
}

// Place is one of the areas that add a local tax where the company works.
type Place struct {
	Code string `json:"code"` // the Comptroller's number for it, seven digits
	Name string `json:"name"`
	Rate int64  `json:"rate_hundredths"` // 100 is one percent
}

// Local is the local tax from a day on.
type Local struct {
	From   string  `json:"from"`
	Places []Place `json:"places"`
}

// StateRate is 6.25 percent, in hundredths of a percent.
const StateRate, MostLocal = 625, 200

// Company is the billing company.
type Company struct {
	Name     string   `json:"name"`
	Permit   string   `json:"permit"`   // Texas sales tax permit
	Accounts string   `json:"accounts"` // accrual: tax is owed when billed. cash: when paid
	Files    string   `json:"files"`    // monthly, quarterly or yearly, as the Comptroller said
	Prepays  bool     `json:"prepays"`
	Local    []Local  `json:"local"`
	Choices  []Choice `json:"choices"`
}

func day(s string) (time.Time, error) {
	t, err := time.Parse(Day, s)
	if err != nil || t.Year() < 2000 || t.Year() > 2200 {
		return t, refuse("%q is not a date like 2027-01-31.", s)
	}
	return t, nil
}

// Check looks a company over.
func (c *Company) Check() error {
	if strings.TrimSpace(c.Name) == "" {
		return refuse("The company needs a name.")
	}
	if c.Permit != "" && (len(c.Permit) != 11 || strings.Trim(c.Permit, "0123456789") != "") {
		return refuse("A Texas taxpayer number has 11 digits.")
	}
	if c.Accounts != "accrual" && c.Accounts != "cash" {
		return refuse("accounts has to be accrual (tax is owed when billed) or cash (when paid).")
	}
	if !slices.Contains([]string{"monthly", "quarterly", "yearly"}, c.Files) {
		return refuse("files has to be monthly, quarterly or yearly.")
	}
	if c.Prepays && c.Files == "yearly" {
		return refuse("Only monthly and quarterly filers can prepay.")
	}
	seen := map[string]bool{}
	for _, l := range c.Local {
		if _, err := day(l.From); err != nil {
			return err
		}
		if seen[l.From] {
			return refuse("Two lists of local taxes begin on %s.", l.From)
		}
		seen[l.From] = true
		sum := int64(0)
		codes := map[string]bool{}
		for _, p := range l.Places {
			if strings.TrimSpace(p.Name) == "" || len(p.Code) != 7 || strings.Trim(p.Code, "0123456789") != "" {
				return refuse("Each local area needs a name and its number of seven digits from the Comptroller's list.")
			}
			if codes[p.Code] {
				return refuse("%s is there twice.", p.Code)
			}
			codes[p.Code] = true
			if p.Rate < 1 || p.Rate > MostLocal {
				return refuse("The rate of %s has to be between 0.01 and 2 percent.", p.Name)
			}
			sum += p.Rate
		}
		if sum > MostLocal {
			return refuse("Local taxes may not add up to more than 2 percent. From %s they are %s.", l.From, Percent(sum))
		}
	}
	slices.SortFunc(c.Local, func(a, b Local) int { return cmp.Compare(a.From, b.From) })
	had := map[string]bool{}
	for _, x := range c.Choices {
		w := Find(x.WorkID)
		if w == nil || w.How != Unsettle {
			return refuse("%q is not work that is unclear.", x.WorkID)
		}
		if had[x.WorkID] {
			return refuse("There are two choices for %s.", w.Name)
		}
		had[x.WorkID] = true
		if x.How != Free && x.How != Full && x.How != Data {
			return refuse("A choice has to be free, taxed or data.")
		}
		if _, err := day(x.On); err != nil {
			return err
		}
		if strings.TrimSpace(x.By) == "" || strings.TrimSpace(x.Why) == "" {
			return refuse("Write down who decided about %s, and why. An auditor will ask.", w.Name)
		}
	}
	return nil
}

// Rates gives the local areas on a day.
func (c *Company) Rates(on string) ([]Place, error) {
	var out []Place
	found := false
	for _, l := range c.Local {
		if l.From <= on {
			out, found = l.Places, true
		}
	}
	if !found {
		return nil, refuse("There are no local tax rates for %s. Add them, or an empty list if the office lies where nothing is added.", on)
	}
	return out, nil
}

// Treat says how work is taxed at this company, and whether that is settled.
func (c *Company) Treat(w *Work) (how string, open bool, why string) {
	if w.How != Unsettle {
		return w.How, false, w.Why
	}
	for _, x := range c.Choices {
		if x.WorkID == w.ID {
			return x.How, false, fmt.Sprintf("Decided by %s on %s: %s", x.By, x.On, x.Why)
		}
	}
	return w.Until, true, w.Why + " Taxed to be careful until the company decides."
}

// Percent writes hundredths of a percent.
func Percent(n int64) string {
	s := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%d.%02d", n/100, n%100), "0"), ".")
	return s + " percent"
}

// Dollars writes cents.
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
