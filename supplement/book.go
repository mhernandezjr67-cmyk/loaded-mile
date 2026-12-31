// Package supplement prepares the yearly cost report a public ambulance service files
// with Texas to be paid for care it gave free to uninsured patients. It works out the
// numbers, checks them, and says what is missing. It never files or certifies anything.
package supplement

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// Book is everything one report is made from.
type Book struct {
	MadeUp     bool        `json:"made_up_data"`
	AsOf       string      `json:"as_of"`
	Agency     Agency      `json:"agency"`
	Period     Period      `json:"period"`
	Policies   []Policy    `json:"charity_policies"`
	Trips      []Trip      `json:"trips"`
	Staff      []Staff     `json:"staff"`
	Assets     []Asset     `json:"assets"`
	Costs      []Cost      `json:"costs"`
	Reductions []Reduction `json:"reductions"`
	Direct     *Direct     `json:"direct_medical"`
	Indirect   Indirect    `json:"indirect"`
	Rates      Rates       `json:"rates"`
	Preparer   Person      `json:"preparer"`
	Certifier  Person      `json:"certifier"`
	Reported   []string    `json:"trips_reported_in_earlier_years"`
	Answers    []Answer    `json:"answers"`
}

// Agency is the ambulance service.
type Agency struct {
	AgencyID     string `json:"agency_id"`
	Name         string `json:"name"`
	Governmental bool   `json:"run_by_a_government"`       // a city, county, district or the state
	OwnEmployees bool   `json:"uses_government_employees"` // a private company under contract does not count
	EligibleFrom string `json:"eligible_from"`             // first day the state approved; empty if not approved
}

// Period is the federal fiscal year, or the part of it a new provider reports.
type Period struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Policy is one version of the charity care policy.
type Policy struct {
	PolicyID string `json:"policy_id"`
	From     string `json:"in_force_from"`
	To       string `json:"in_force_to"` // empty while it is still in force
	Document string `json:"document"`
}

// Who pays, in the groups the report asks for.
const (
	MedicaidFFS = "medicaid_ffs"
	MedicaidMCO = "medicaid_mco"
	Medicare    = "medicare"
	OtherPayer  = "other_third_party"
	SelfPay     = "self_pay"
	Indigent    = "county_city_indigent"
	OtherClaims = "other"
)

var groups = []string{MedicaidFFS, MedicaidMCO, Medicare, OtherPayer, SelfPay, Indigent, OtherClaims}

// Trip is one billed ambulance trip.
type Trip struct {
	TripID       string    `json:"trip_id"`
	RunNumber    string    `json:"run_number"`
	PatientRef   string    `json:"patient_ref"` // a number, never a name
	ServiceDate  string    `json:"date_of_service"`
	Payer        string    `json:"payer_group"`
	PrimaryPlan  string    `json:"primary_insurance"`
	SecondPlan   string    `json:"secondary_insurance"`
	Lines        []Line    `json:"lines"`
	Payments     []Payment `json:"payments"`
	Coverage     *Coverage `json:"coverage_check"`
	Charity      *Charity  `json:"charity"`
	BadDebtCents int64     `json:"bad_debt_cents"`
	BadDebtOn    string    `json:"bad_debt_on"`
}

// Line is one charge.
type Line struct {
	Code        string `json:"procedure_code"`
	Description string `json:"description"`
	ChargeCents int64  `json:"charge_cents"`
}

// Payment is money received for a trip. Refunds are negative.
type Payment struct {
	PaidOn string `json:"paid_on"`
	Cents  int64  `json:"cents"`
	From   string `json:"from"` // patient, or insurer
}

// Coverage is the last search for insurance.
type Coverage struct {
	CheckedOn string `json:"checked_on"`
	Result    string `json:"result"` // none, active, unclear
}

// Charity is the agency's decision to give the care free, in full or in part.
type Charity struct {
	PolicyID     string `json:"policy_id"`
	ApprovedOn   string `json:"approved_on"`
	ApprovedBy   string `json:"approved_by"`
	Cents        int64  `json:"charity_cents"`
	WrittenOffOn string `json:"written_off_on"`
	Document     string `json:"document"`
}

// Staff is one employee's year.
type Staff struct {
	StaffID        string `json:"staff_id"` // a number, never a name
	Title          string `json:"title"`
	CostCenter     string `json:"cost_center"`
	Role           string `json:"role"`
	HoursTenths    int64  `json:"hours_tenths"`
	AmbulanceShare *int64 `json:"ambulance_share_bps"` // 10000 is all of the time
	ShareFrom      string `json:"share_from"`          // time_sheets, or empty
	WagesCents     int64  `json:"wages_cents"`
	BenefitsCents  int64  `json:"benefits_cents"`
	RetireCents    int64  `json:"retirement_cents"`
	TaxCents       int64  `json:"employer_payroll_tax_cents"`
	FederalCents   int64  `json:"paid_by_federal_funds_cents"`
	Document       string `json:"document"`
}

// Asset is something that wears out over years.
type Asset struct {
	AssetID        string `json:"asset_id"`
	What           string `json:"what"`
	Kind           string `json:"kind"` // building, automobile, light_truck, ambulance, equipment, land
	UsedFor        string `json:"used_for"`
	CostCents      int64  `json:"cost_cents"`
	SalvageCents   int64  `json:"salvage_cents"`
	FederalCents   int64  `json:"bought_with_federal_funds_cents"`
	LifeYears      int    `json:"life_years"`
	InService      string `json:"in_service"`
	Removed        string `json:"removed"`
	AmbulanceShare *int64 `json:"ambulance_share_bps"`
	ShareFrom      string `json:"share_from"`
	Indirect       bool   `json:"indirect"`
	Document       string `json:"document"`
}

// Cost is any other expense of the year.
type Cost struct {
	CostID         string `json:"cost_id"`
	What           string `json:"what"`
	Kind           string `json:"kind"`
	CostCenter     string `json:"cost_center"`
	Cents          int64  `json:"cents"`
	AmbulanceShare *int64 `json:"ambulance_share_bps"`
	ShareFrom      string `json:"share_from"`
	Indirect       bool   `json:"indirect"`
	Document       string `json:"document"`
}

var costKinds = []string{"medical_supplies", "non_medical_supplies", "medical_equipment", "non_medical_equipment", "support_services", "other"}

// Reduction is a grant or other federal money that already paid for some of these costs.
type Reduction struct {
	ReductionID string `json:"reduction_id"`
	What        string `json:"what"`
	Cents       int64  `json:"cents"`
	Document    string `json:"document"`
}

// Direct is the share of ambulance time spent on direct medical care.
type Direct struct {
	Method        string `json:"method"` // cad or time_study
	DirectMinutes int64  `json:"direct_medical_minutes"`
	TotalMinutes  int64  `json:"total_ambulance_minutes"`
	Definition    string `json:"what_was_counted"`
	EnteredBy     string `json:"entered_by"`
	Document      string `json:"document"`
}

// Indirect says how costs that serve the whole agency are counted.
type Indirect struct {
	Method   string `json:"method"` // actual, approved_rate or de_minimis
	RateBps  int64  `json:"rate_bps"`
	Document string `json:"document"`
}

// Rates come from the state for the year. Nothing is assumed when they are missing.
type Rates struct {
	FMAPBps    *int64 `json:"fmap_bps"`
	FMAPSource string `json:"fmap_source"`
	PoolBps    *int64 `json:"pool_share_bps"` // what the pool could pay of each dollar, once known
}

// Person is someone the state needs to have trained: who fills in the report, and who swears to it.
type Person struct {
	Name     string `json:"name"`
	Trained  []int  `json:"training_for_report_years"`
	Employee bool   `json:"works_for_the_agency"`
}

// Answer is a person's decision about something the checks stopped.
type Answer struct {
	About  string `json:"about"` // the ID of the trip, staff member, asset or cost
	Check  string `json:"check"`
	Accept bool   `json:"accept"`
	Why    string `json:"why"`
	By     string `json:"by"`
	On     string `json:"on"`
}

func validDate(s string) bool { _, err := time.Parse(time.DateOnly, s); return err == nil }

func toTime(s string) time.Time { t, _ := time.Parse(time.DateOnly, s); return t }

// AddDays moves a date.
func AddDays(s string, n int) string { return addDays(s, n) }

func addDays(s string, n int) string { return toTime(s).AddDate(0, 0, n).Format(time.DateOnly) }

func days(a, b string) int64 { return int64(toTime(b).Sub(toTime(a)).Hours() / 24) }

func in(v string, l ...string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// Read reads and checks a book.
func Read(r io.Reader) (*Book, error) {
	b := &Book{}
	if err := json.NewDecoder(r).Decode(b); err != nil {
		return nil, fmt.Errorf("the input is not valid JSON: %w", err)
	}
	return b, b.Check()
}

// ReadFile reads a book from a file.
func ReadFile(path string) (*Book, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Read(f)
}

// Check refuses input that cannot be worked with. Doubts about the content are not
// refused here: the report lists them for a person.
func (b *Book) Check() error {
	if !b.MadeUp {
		return errors.New(`the input must say "made_up_data": true. This version is for made-up data only`)
	}
	var bad []string
	no := func(f string, a ...any) { bad = append(bad, fmt.Sprintf(f, a...)) }
	day := func(what, v string, empty bool) {
		if v == "" && empty {
			return
		}
		if !validDate(v) {
			no("%s: %q is not a YYYY-MM-DD date", what, v)
		}
	}
	seen := map[string]bool{}
	id := func(kind, v string) string {
		if v == "" {
			no("a %s has no ID", kind)
		} else if seen[v] {
			no("%s %s: the ID is used twice", kind, v)
		}
		seen[v] = true
		return kind + " " + v
	}
	money := func(what string, l ...int64) {
		for _, v := range l {
			if v < 0 || v > 1e13 {
				no("%s: %d cents is not a possible amount", what, v)
			}
		}
	}
	share := func(what string, s *int64) {
		if s != nil && (*s < 0 || *s > 10000) {
			no("%s: a share runs from 0 to 10000", what)
		}
	}
	day("as_of", b.AsOf, false)
	day("period from", b.Period.From, false)
	day("period to", b.Period.To, false)
	day("eligible_from", b.Agency.EligibleFrom, true)
	if b.Agency.AgencyID == "" {
		no("the agency has no agency_id")
	}
	if len(bad) == 0 {
		if f, t := toTime(b.Period.From), toTime(b.Period.To); !t.After(f) || t.Month() != 9 || t.Day() != 30 || f.Before(t.AddDate(-1, 0, 1)) {
			no("the period must end on September 30 and be at most one year: %s to %s", b.Period.From, b.Period.To)
		}
	}
	for _, p := range b.Policies {
		what := id("policy", p.PolicyID)
		day(what, p.From, false)
		day(what, p.To, true)
	}
	for i := range b.Trips {
		t := &b.Trips[i]
		what := id("trip", t.TripID)
		day(what, t.ServiceDate, false)
		day(what, t.BadDebtOn, true)
		if !in(t.Payer, groups...) {
			no("%s: payer_group %q is not one of %s", what, t.Payer, strings.Join(groups, ", "))
		}
		for _, l := range t.Lines {
			money(what, l.ChargeCents)
		}
		money(what, t.BadDebtCents)
		for _, p := range t.Payments {
			day(what, p.PaidOn, false)
			if !in(p.From, "patient", "insurer") {
				no("%s: a payment is from %q, not patient or insurer", what, p.From)
			}
		}
		if c := t.Coverage; c != nil {
			day(what, c.CheckedOn, false)
			if !in(c.Result, "none", "active", "unclear") {
				no("%s: coverage result %q", what, c.Result)
			}
		}
		if c := t.Charity; c != nil {
			day(what, c.ApprovedOn, true)
			day(what, c.WrittenOffOn, true)
			money(what, c.Cents)
		}
	}
	for _, s := range b.Staff {
		what := id("staff", s.StaffID)
		money(what, s.WagesCents, s.BenefitsCents, s.RetireCents, s.TaxCents, s.FederalCents, s.HoursTenths)
		share(what, s.AmbulanceShare)
	}
	for _, a := range b.Assets {
		what := id("asset", a.AssetID)
		day(what, a.InService, false)
		day(what, a.Removed, true)
		money(what, a.CostCents, a.SalvageCents, a.FederalCents)
		share(what, a.AmbulanceShare)
		if a.LifeYears < 0 || a.LifeYears > 100 {
			no("%s: a life of %d years", what, a.LifeYears)
		}
		if !in(a.Kind, "building", "automobile", "light_truck", "ambulance", "equipment", "land") {
			no("%s: kind %q is not known", what, a.Kind)
		}
	}
	for _, c := range b.Costs {
		what := id("cost", c.CostID)
		money(what, c.Cents)
		share(what, c.AmbulanceShare)
		if !in(c.Kind, costKinds...) {
			no("%s: kind %q is not one of %s", what, c.Kind, strings.Join(costKinds, ", "))
		}
	}
	for _, r := range b.Reductions {
		money(id("reduction", r.ReductionID), r.Cents)
	}
	if d := b.Direct; d != nil {
		if d.TotalMinutes <= 0 || d.DirectMinutes < 0 || d.DirectMinutes > d.TotalMinutes {
			no("direct_medical: %d of %d minutes", d.DirectMinutes, d.TotalMinutes)
		}
		if !in(d.Method, "cad", "time_study") {
			no("direct_medical: method %q is not cad or time_study", d.Method)
		}
	}
	if !in(b.Indirect.Method, "actual", "approved_rate", "de_minimis") {
		no("indirect: method %q is not actual, approved_rate or de_minimis", b.Indirect.Method)
	}
	if b.Indirect.RateBps < 0 || b.Indirect.RateBps > 10000 {
		no("indirect: a rate runs from 0 to 10000")
	}
	share("fmap_bps", b.Rates.FMAPBps)
	share("pool_share_bps", b.Rates.PoolBps)
	for _, a := range b.Answers {
		day("answer about "+a.About, a.On, false)
		if a.About == "" || a.Check == "" || strings.TrimSpace(a.By) == "" || strings.TrimSpace(a.Why) == "" {
			no("an answer needs about, check, by and why")
		}
		if !seen[a.About] {
			no("an answer is about %q, which is not in the input", a.About)
		}
	}
	if len(bad) > 0 {
		n := len(bad)
		if n > 20 {
			bad = append(bad[:20], fmt.Sprintf("and %d more", n-20))
		}
		return fmt.Errorf("the input has %d problems:\n  %s", n, strings.Join(bad, "\n  "))
	}
	return nil
}
