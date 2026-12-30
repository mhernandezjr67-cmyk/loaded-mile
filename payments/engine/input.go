package engine

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"loadedmile/demo/payments/x12"
)

// Cents is money in whole cents.
type Cents = x12.Cents

// Input is everything the engine is told. It keeps nothing between runs: the
// same input always gives the same output, so a file can never post twice.
type Input struct {
	AsOf            string // the date the work is done, YYYY-MM-DD
	Agencies        []Agency
	Payers          []Payer
	Rates           []Rate
	Claims          []Claim
	Documents       []Document
	Deposits        []Deposit
	PatientPayments []PatientPayment
	Staff           []Person
	Decisions       []Decision
	Files           []File
}

type File struct {
	Name string
	Data []byte
}

type Agency struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
	NPI      string `json:"npi"`
	TaxID    string `json:"tax_id"`
}

// Kinds of payer.
const (
	Medicare          = "medicare"
	MedicareAdvantage = "medicare_advantage"
	Medicaid          = "medicaid"
	Commercial        = "commercial"
	Supplement        = "medicare_supplement"
	Auto              = "auto"
	WorkersComp       = "workers_comp"
)

type Payer struct {
	PayerID string `json:"payer_id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	// RemitIDs are the numbers this payer uses for itself inside 835 files.
	RemitIDs []string `json:"remit_ids"`
	// NetworkAgencies are the agencies under contract with this payer.
	NetworkAgencies []string `json:"network_agencies,omitempty"`
	AnswerDays      int      `json:"answer_days"`
	FilingDays      int      `json:"filing_days"`
	AppealDays      int      `json:"appeal_days"`
	CorrectionDays  int      `json:"correction_days"`
	TakebackDays    int      `json:"takeback_days,omitempty"`
	// Basis points: 200 is 2 percent.
	SequesterBP   int `json:"sequester_bp,omitempty"`
	DialysisCutBP int `json:"dialysis_cut_bp,omitempty"`
}

// Rate is what a payer agreed, or is required, to allow.
type Rate struct {
	PayerID  string `json:"payer_id"`
	AgencyID string `json:"agency_id,omitempty"` // empty means every agency
	Code     string `json:"code"`
	From     string `json:"from"`
	To       string `json:"to,omitempty"`
	// Exactly one of these. AllowedCents is per trip, or per mile for mileage.
	AllowedCents    Cents `json:"allowed_cents,omitempty"`
	PercentOfCharge int   `json:"percent_of_charge_bp,omitempty"`
}

type Address struct {
	Line1 string `json:"line1"`
	City  string `json:"city"`
	State string `json:"state"`
	Zip   string `json:"zip"`
}

type Patient struct {
	LastName  string  `json:"last_name"`
	FirstName string  `json:"first_name"`
	BirthDate string  `json:"birth_date"`
	Address   Address `json:"address"`
}

type Coverage struct {
	Rank     int    `json:"rank"` // 1 pays first
	PayerID  string `json:"payer_id"`
	MemberID string `json:"member_id"`
	// PlanRules says whose law governs the plan: state, self_funded or unknown.
	PlanRules   string `json:"plan_rules,omitempty"`
	SubmittedOn string `json:"submitted_on,omitempty"`
}

type Trip struct {
	TripID      string `json:"trip_id"`
	ServiceDate string `json:"service_date"`
	Origin      string `json:"origin_type"` // one-letter place codes
	Destination string `json:"destination_type"`
}

type ClaimLine struct {
	LineID      string   `json:"line_id"`
	TripID      string   `json:"trip_id"`
	Code        string   `json:"code"`
	Modifiers   []string `json:"modifiers"`
	UnitsTenths int64    `json:"units_tenths"` // 123 is 12.3 miles, 10 is one trip
	Charge      Cents    `json:"charge_cents"`
}

// PatientFacts are the things that decide whether a patient can legally be
// billed. An empty value means nobody has checked, and the engine then holds
// the bill instead of guessing.
type PatientFacts struct {
	QMB                 string `json:"qmb"`      // yes, no
	Medicaid            string `json:"medicaid"` // yes, no
	CoverageCheckedOn   string `json:"coverage_checked_on,omitempty"`
	FinancialHelp       string `json:"financial_help,omitempty"` // none, pending, approved
	BankruptcyFiledOn   string `json:"bankruptcy_filed_on,omitempty"`
	DiedOn              string `json:"died_on,omitempty"`
	InCustody           bool   `json:"in_custody,omitempty"`
	WorkRelated         bool   `json:"work_related,omitempty"`
	OtherPartyClaimOpen bool   `json:"other_party_claim_open,omitempty"`
	MembershipPlan      bool   `json:"membership_plan,omitempty"`
	Guarantor           string `json:"guarantor,omitempty"`
	MailReturned        bool   `json:"mail_returned,omitempty"`
}

type Claim struct {
	ClaimID             string       `json:"claim_id"`
	AgencyID            string       `json:"agency_id"`
	Patient             Patient      `json:"patient"`
	State               string       `json:"state"` // where the patient was picked up
	Emergency           bool         `json:"emergency"`
	Air                 bool         `json:"air,omitempty"`
	Coverages           []Coverage   `json:"coverages"`
	Trips               []Trip       `json:"trips"`
	Lines               []ClaimLine  `json:"lines"`
	Diagnoses           []string     `json:"diagnosis_codes,omitempty"`
	AuthorizationNumber string       `json:"authorization_number,omitempty"`
	PatientFacts        PatientFacts `json:"patient_facts"`
}

// Fact is one thing a document proves, with the exact words that prove it.
type Fact struct {
	Field string `json:"field"`
	Value string `json:"value"`
	Quote string `json:"quote"`
}

type Document struct {
	DocID    string `json:"doc_id"`
	TripID   string `json:"trip_id"`
	Kind     string `json:"kind"`
	Date     string `json:"date"`
	SignedOn string `json:"signed_on,omitempty"`
	Text     string `json:"text"`
	Facts    []Fact `json:"facts"`
}

type Deposit struct {
	DepositID string   `json:"deposit_id"`
	AgencyID  string   `json:"agency_id"`
	Date      string   `json:"date"`
	Amount    Cents    `json:"amount_cents"`
	Traces    []string `json:"traces"`
	PayerName string   `json:"payer_name,omitempty"`
}

type PatientPayment struct {
	PaymentID string `json:"payment_id"`
	ClaimID   string `json:"claim_id"`
	Date      string `json:"date"`
	Amount    Cents  `json:"amount_cents"`
}

type Person struct {
	PersonID   string   `json:"person_id"`
	Name       string   `json:"name"`
	CanApprove []string `json:"can_approve"`
}

// Decision is a person's answer to one approval request.
type Decision struct {
	ApprovalID string `json:"approval_id"`
	Decision   string `json:"decision"` // approve or reject
	By         string `json:"by"`       // person_id from the staff list
	On         string `json:"on"`
	Note       string `json:"note,omitempty"`
	// Request is the exact request the person saw, copied from approvals.json.
	Request Request `json:"request"`
}

// InputProblem is a record the engine refused to use, and why.
type InputProblem struct {
	Record string `json:"record"`
	Why    string `json:"why"`
}

func validDate(s string) bool {
	t, err := time.Parse(time.DateOnly, s)
	return err == nil && t.Format(time.DateOnly) == s
}

func addDays(d string, n int) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return ""
	}
	return t.AddDate(0, 0, n).Format(time.DateOnly)
}

func daysBetween(a, b string) int {
	x, e1 := time.Parse(time.DateOnly, a)
	y, e2 := time.Parse(time.DateOnly, b)
	if e1 != nil || e2 != nil {
		return 0
	}
	return int(y.Sub(x).Hours() / 24)
}

// check drops records that cannot be trusted and says so. One bad record never
// stops the others.
func (in *Input) check() []InputProblem {
	var out []InputProblem
	bad := func(rec, format string, a ...any) { out = append(out, InputProblem{rec, fmt.Sprintf(format, a...)}) }
	seen := map[string]bool{}
	fresh := func(kind, id string) bool {
		if strings.TrimSpace(id) == "" {
			bad(kind, "it has no ID")
			return false
		}
		if seen[kind+"\x00"+id] {
			bad(kind+" "+id, "the same ID is used twice; only the first is kept")
			return false
		}
		seen[kind+"\x00"+id] = true
		return true
	}
	in.Agencies = slices.DeleteFunc(slices.Clone(in.Agencies), func(a Agency) bool { return !fresh("agency", a.AgencyID) })
	in.Payers = slices.DeleteFunc(slices.Clone(in.Payers), func(p Payer) bool { return !fresh("payer", p.PayerID) })
	agency, payer := map[string]bool{}, map[string]bool{}
	for _, a := range in.Agencies {
		agency[a.AgencyID] = true
	}
	for _, p := range in.Payers {
		payer[p.PayerID] = true
	}
	in.Rates = slices.DeleteFunc(slices.Clone(in.Rates), func(r Rate) bool {
		why := ""
		switch {
		case !payer[r.PayerID]:
			why = "its payer is not on file"
		case !validDate(r.From) || r.To != "" && !validDate(r.To):
			why = "its dates are not YYYY-MM-DD"
		case (r.AllowedCents > 0) == (r.PercentOfCharge > 0) || r.AllowedCents < 0 || r.PercentOfCharge < 0:
			why = "it needs exactly one of allowed_cents and percent_of_charge_bp"
		default:
			return false
		}
		bad("rate "+r.PayerID+" "+r.Code, "%s", why)
		return true
	})
	in.Claims = slices.DeleteFunc(slices.Clone(in.Claims), func(c Claim) bool {
		if !fresh("claim", c.ClaimID) {
			return true
		}
		if why := claimTrouble(c, agency, payer); why != "" {
			bad("claim "+c.ClaimID, "%s", why)
			return true
		}
		return false
	})
	for i := range in.Claims {
		cov := slices.Clone(in.Claims[i].Coverages)
		slices.SortStableFunc(cov, func(a, b Coverage) int { return cmp.Compare(a.Rank, b.Rank) })
		in.Claims[i].Coverages = cov
	}
	in.Documents = slices.DeleteFunc(slices.Clone(in.Documents), func(d Document) bool {
		if !fresh("document", d.DocID) {
			return true
		}
		if d.SignedOn != "" && !validDate(d.SignedOn) || d.Date != "" && !validDate(d.Date) {
			bad("document "+d.DocID, "its dates are not YYYY-MM-DD")
			return true
		}
		return false
	})
	in.Deposits = slices.DeleteFunc(slices.Clone(in.Deposits), func(d Deposit) bool {
		if !fresh("deposit", d.DepositID) {
			return true
		}
		if !validDate(d.Date) || d.Amount <= 0 {
			bad("deposit "+d.DepositID, "it needs a YYYY-MM-DD date and an amount above zero")
			return true
		}
		return false
	})
	claims := map[string]bool{}
	for _, c := range in.Claims {
		claims[c.ClaimID] = true
	}
	in.PatientPayments = slices.DeleteFunc(slices.Clone(in.PatientPayments), func(p PatientPayment) bool {
		if !fresh("patient payment", p.PaymentID) {
			return true
		}
		if !claims[p.ClaimID] || !validDate(p.Date) || p.Amount <= 0 {
			bad("patient payment "+p.PaymentID, "it needs a known claim_id, a YYYY-MM-DD date and an amount above zero")
			return true
		}
		return false
	})
	return out
}

func claimTrouble(c Claim, agency, payer map[string]bool) string {
	switch {
	case !agency[c.AgencyID]:
		return "its agency_id is not on file"
	case len(c.Trips) == 0 || len(c.Lines) == 0:
		return "it needs at least one trip and one line"
	}
	trips := map[string]bool{}
	for _, t := range c.Trips {
		if t.TripID == "" || !validDate(t.ServiceDate) {
			return "a trip needs a trip_id and a YYYY-MM-DD service_date"
		}
		trips[t.TripID] = true
	}
	lines := map[string]bool{}
	for _, l := range c.Lines {
		if l.LineID == "" || lines[l.LineID] {
			return "every line needs its own line_id"
		}
		lines[l.LineID] = true
		if !trips[l.TripID] {
			return "line " + l.LineID + " names a trip that is not on the claim"
		}
		if l.Charge <= 0 || l.UnitsTenths <= 0 || l.Charge > 1e10 || l.UnitsTenths > 1e6 {
			return "line " + l.LineID + " needs a believable charge and units above zero"
		}
	}
	ranks := map[int]bool{}
	for _, v := range c.Coverages {
		if !payer[v.PayerID] {
			return "payer " + v.PayerID + " is not on file"
		}
		if v.Rank < 1 || ranks[v.Rank] {
			return "each coverage needs its own rank, starting at 1"
		}
		if v.SubmittedOn != "" && !validDate(v.SubmittedOn) {
			return "a submitted_on date is not YYYY-MM-DD"
		}
		ranks[v.Rank] = true
	}
	return ""
}
