// Package profile is what the billing company knows about one ambulance agency, and the
// checks that find a mistake before it reaches a claim.
package profile

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Address is a place that mail can reach.
type Address struct {
	Street string `json:"street"`
	City   string `json:"city"`
	State  string `json:"state"`
	Zip    string `json:"zip"`
}

// Line writes the address on one line.
func (a Address) Line() string {
	if a == (Address{}) {
		return ""
	}
	return a.Street + ", " + a.City + ", " + a.State + " " + a.Zip
}

// Contact is the person at the agency we talk to.
type Contact struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Phone string `json:"phone"`
}

// Payer is one insurer the agency bills, and the terms it pays by.
type Payer struct {
	PayerID            string   `json:"payer_id"`
	Name               string   `json:"name"`
	Kind               string   `json:"kind"`
	OfficeAllyID       string   `json:"office_ally_payer_id"`
	RemitIDs           []string `json:"remit_ids"` // how it names itself on its payment files
	FilingCode         string   `json:"claim_filing_code,omitempty"`
	FilingDays         int      `json:"filing_days"`
	AppealDays         int      `json:"appeal_days"`
	PayDays            int      `json:"pay_days"`
	CorrectionDays     int      `json:"correction_days,omitempty"`
	DisputeDays        int      `json:"takeback_dispute_days"`
	AcceptsReplacement bool     `json:"accepts_replacement"`
	InNetwork          *bool    `json:"in_network,omitempty"`
	AuthNonEmergency   *bool    `json:"authorization_for_non_emergency,omitempty"`
	PCSNonEmergency    *bool    `json:"pcs_for_non_emergency,omitempty"`
	// A contract pays one way: a part of the charge, a price for each code, or a share of Medicare's price.
	ContractID  string           `json:"contract_id,omitempty"`
	PercentBps  int64            `json:"percent_bps,omitempty"`
	RatesCents  map[string]int64 `json:"rates_cents,omitempty"`
	MedicareBps int64            `json:"medicare_share_bps,omitempty"`
	Fax         string           `json:"fax,omitempty"` // where appeals go
	Mail        []string         `json:"mail,omitempty"`
}

// Person is one crew member.
type Person struct {
	UserID     string `json:"user_id"`
	Name       string `json:"name"`
	Level      string `json:"level"` // emr, emt, aemt, paramedic, nurse or driver
	BirthDate  string `json:"birth_date,omitempty"`
	CertNumber string `json:"certificate_number,omitempty"`
	CertFrom   string `json:"certificate_from,omitempty"`
	CertTo     string `json:"certificate_to,omitempty"`
}

// Place is a hospital or another building the agency often drives to.
type Place struct {
	PlaceID string  `json:"place_id"`
	Kind    string  `json:"kind"`
	Name    string  `json:"name"`
	Address Address `json:"address"`
}

// Fee is what the billing company takes.
type Fee struct {
	PercentBps   int64 `json:"percent_bps"` // of the money that came in. 700 is 7 percent
	PerTripCents int64 `json:"per_trip_cents"`
	MinimumCents int64 `json:"minimum_cents"` // for a month
}

// Profile is everything about one agency.
type Profile struct {
	AgencyID          string           `json:"agency_id"`
	Name              string           `json:"name"`
	NPI               string           `json:"npi"`
	TaxID             string           `json:"tax_id"`
	Taxonomy          string           `json:"taxonomy,omitempty"`
	TimeZone          string           `json:"time_zone"`
	Phone             string           `json:"phone"`
	Address           Address          `json:"address"`
	MailTo            Address          `json:"mail_to"` // where payments go; empty means the same address
	Contact           Contact          `json:"contact"`
	License           string           `json:"state_license,omitempty"`   // the state's number for the agency
	StateNumbers      []string         `json:"state_numbers,omitempty"`   // how its charting files name it
	MedicareNumber    string           `json:"medicare_number,omitempty"` // PTAN
	MedicaidNumber    string           `json:"medicaid_number,omitempty"` // TPI
	MedicaidSince     string           `json:"medicaid_since,omitempty"`  // the day Texas Medicaid finished the enrollment
	FirstDay          string           `json:"first_day"`                 // the first day of service we bill
	AcceptsAssignment bool             `json:"accepts_assignment"`        // takes Medicare's price as the full price
	ALSProcedures     []string         `json:"als_procedures"`            // only a paramedic may do these, by the state's rules
	BLSProcedures     []string         `json:"bls_procedures"`            //
	ALSCalls          []string         `json:"als_calls,omitempty"`       // dispatch reasons that send a paramedic to assess
	PricesCents       map[string]int64 `json:"prices_cents"`              // by billing code; A0425 is a mile
	Payers            []Payer          `json:"payers"`                    //
	FormAssigns       bool             `json:"form_assigns_benefits"`     // what the paper that patients sign says
	FormReleases      bool             `json:"form_releases_information"` //
	FormLien          bool             `json:"form_has_lien_paragraph"`   //
	BillsNoTransport  bool             `json:"bills_no_transport"`        //
	HomeReason        string           `json:"reason_for_rides_home,omitempty"`
	KeepsDrugs        bool             `json:"keeps_controlled_drugs"`
	Crew              []Person         `json:"crew,omitempty"`
	Places            []Place          `json:"places,omitempty"`
	Fee               Fee              `json:"our_fee"`
}

// Remit is where payments go.
func (p *Profile) Remit() Address {
	if p.MailTo == (Address{}) {
		return p.Address
	}
	return p.MailTo
}

// Finding is something wrong, or something to look at.
type Finding struct {
	Field string `json:"field"`
	Level string `json:"level"` // stop: it cannot be approved. look: a person should look twice
	Text  string `json:"text"`
}

// Words the fields may hold.
var (
	PayerKinds   = []string{"medicare", "medicare_advantage", "medicare_supplement", "texas_medicaid", "other_medicaid", "commercial", "auto_no_fault", "liability", "workers_comp", "va", "tricare"}
	Levels       = []string{"emr", "emt", "aemt", "paramedic", "nurse", "driver"}
	PlaceKinds   = []string{"hospital", "skilled_nursing", "custodial_facility", "dialysis_center", "hospital_dialysis", "physician_office", "diagnostic_site", "residence"}
	HomeReasons  = []string{"nearest_facility", "preferred_physician", "near_family", "specialized_care", "rehabilitation"}
	Codes        = []string{"A0425", "A0426", "A0427", "A0428", "A0429", "A0433", "A0434", "A0998", "A0888", "A0398", "A0382", "A0422", "A0420", "A0424", "A0999"}
	CodeWords    = map[string]string{"A0425": "One mile", "A0426": "Advanced life support, planned", "A0427": "Advanced life support, emergency", "A0428": "Basic life support, planned", "A0429": "Basic life support, emergency", "A0433": "Advanced life support, level 2", "A0434": "Specialty care transport", "A0998": "Care without a transport", "A0888": "A mile past the nearest place", "A0398": "Supplies, advanced", "A0382": "Supplies, basic", "A0422": "Oxygen", "A0420": "Waiting time", "A0424": "Extra attendant", "A0999": "Other"}
	stateNames   = strings.Fields("AL AK AZ AR CA CO CT DE DC FL GA HI ID IL IN IA KS KY LA ME MD MA MI MN MS MO MT NE NV NH NJ NM NY NC ND OH OK OR PA RI SC SD TN TX UT VT VA WA WV WI WY PR VI GU AS MP")
	idShape      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	agencyShape  = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,11}$`)
	zipShape     = regexp.MustCompile(`^\d{5}(-\d{4})?$`)
	phoneShape   = regexp.MustCompile(`^\(?\d{3}\)?[- .]?\d{3}[- .]?\d{4}$`)
	taxShape     = regexp.MustCompile(`^\d{2}-\d{7}$`)
	mailShape    = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[A-Za-z]{2,}$`)
	callShape    = regexp.MustCompile(`^2301\d{3}$`)
	taxonomyForm = regexp.MustCompile(`^[0-9A-Z]{9}X$`)
)

// GoodNPI checks the last digit of an NPI, which is worked out from the others (ISO 7812 with 80840 in front).
func GoodNPI(s string) bool {
	if len(s) != 10 || strings.Trim(s, "0123456789") != "" {
		return false
	}
	sum := 24
	for i := range 10 {
		d := int(s[9-i] - '0')
		if i%2 == 1 {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return sum%10 == 0
}

func goodDay(s string) bool { _, err := time.Parse(time.DateOnly, s); return err == nil }

func short(max int, list ...string) bool {
	for _, s := range list {
		if len(s) > max || strings.ContainsAny(s, "\x00\r\n\t") || strings.TrimSpace(s) != s {
			return false
		}
	}
	return true
}

func dollars(c int64) string { return fmt.Sprintf("$%d.%02d", c/100, c%100) }

// Check looks for mistakes. today is the day it is read.
func (p *Profile) Check(today string) []Finding {
	out := []Finding{}
	stop := func(field, text string, a ...any) { out = append(out, Finding{field, "stop", fmt.Sprintf(text, a...)}) }
	look := func(field, text string, a ...any) { out = append(out, Finding{field, "look", fmt.Sprintf(text, a...)}) }
	if !agencyShape.MatchString(p.AgencyID) {
		stop("agency_id", "The short name is 2 to 12 capital letters and digits, and starts with a letter. It can never change.")
	}
	if p.Name == "" || !short(200, p.Name) {
		stop("name", "Give the name as Medicare knows it, on one line.")
	}
	switch {
	case !GoodNPI(p.NPI):
		stop("npi", "This is not an NPI. It has 10 digits, and the last one does not fit the others.")
	case p.NPI[0] != '9':
		look("npi", "This number may belong to a real provider. A made-up agency gets one that starts with 9.")
	}
	switch {
	case !taxShape.MatchString(p.TaxID):
		stop("tax_id", "The tax ID is written 12-3456789.")
	case p.TaxID[:2] != "00":
		look("tax_id", "This number may belong to a real business. A made-up agency gets one that starts with 00.")
	}
	if p.Taxonomy != "" && !taxonomyForm.MatchString(p.Taxonomy) {
		stop("taxonomy", "A taxonomy code has 10 signs and ends in X, such as 3416L0300X.")
	}
	if !phoneShape.MatchString(p.Phone) {
		stop("phone", "Give a phone number with its area code. It is printed on every bill.")
	}
	p.address("address", p.Address, stop)
	if p.MailTo != (Address{}) {
		p.address("mail_to", p.MailTo, stop)
	}
	if _, err := time.LoadLocation(p.TimeZone); err != nil || !strings.Contains(p.TimeZone, "/") {
		stop("time_zone", "Pick a time zone, such as America/Chicago.")
	} else if p.Address.State == "TX" && zipShape.MatchString(p.Address.Zip) {
		want := "America/Chicago"
		if z := p.Address.Zip[:3]; z == "798" || z == "799" || z == "885" {
			want = "America/Denver"
		}
		if p.TimeZone != want {
			look("time_zone", "In ZIP code %s the clock follows %s. The time zone decides on which day a trip happened.", p.Address.Zip, want)
		}
	}
	if c := p.Contact; c.Name == "" || !mailShape.MatchString(c.Email) || !short(200, c.Name, c.Email, c.Phone) {
		stop("contact", "Give a person at the agency, with an email address.")
	}
	if !goodDay(p.FirstDay) {
		stop("first_day", "Give the first day of service that we bill.")
	} else if p.FirstDay < addDays(today, -365) {
		look("first_day", "That is more than a year ago. Medicare no longer pays for trips that old.")
	}
	if p.MedicaidSince != "" && !goodDay(p.MedicaidSince) {
		stop("medicaid_since", "Give the day as a date.")
	}
	if len(p.ALSProcedures) == 0 {
		stop("als_procedures", "Name at least one thing only a paramedic may do. It decides between the basic and the advanced price.")
	}
	for _, x := range p.ALSProcedures {
		if slices.Contains(p.BLSProcedures, x) {
			stop("als_procedures", "%s is on both lists.", x)
		}
	}
	for _, x := range p.ALSCalls {
		if !callShape.MatchString(x) {
			stop("als_calls", "%q is not a dispatch reason. They are NEMSIS codes such as 2301021.", x)
		}
	}
	if !short(200, append(append(append([]string{p.License, p.MedicareNumber, p.MedicaidNumber}, p.StateNumbers...), p.ALSProcedures...), p.BLSProcedures...)...) {
		stop("als_procedures", "A text is too long, or has a line break or a space at its end.")
	}
	if p.HomeReason != "" && !slices.Contains(HomeReasons, p.HomeReason) {
		stop("reason_for_rides_home", "Pick one of the reasons.")
	}
	if !p.FormAssigns {
		look("form_assigns_benefits", "Without this on the paper that patients sign, insurers may pay the patient instead of the agency.")
	}
	p.prices(stop, look)
	p.payers(stop, look)
	p.lists(today, stop, look)
	f := p.Fee
	switch {
	case f.PercentBps < 0 || f.PerTripCents < 0 || f.MinimumCents < 0 || f.PercentBps > 3000 || f.PerTripCents > 20000 || f.MinimumCents > 10_000_000:
		stop("our_fee", "Our fee is at most 30 percent, $200 a trip and $100,000 a month.")
	case f == (Fee{}):
		look("our_fee", "Our fee is zero.")
	}
	return out
}

func addDays(d string, n int) string {
	t, _ := time.Parse(time.DateOnly, d)
	return t.AddDate(0, 0, n).Format(time.DateOnly)
}

func (p *Profile) address(field string, a Address, stop func(string, string, ...any)) {
	switch {
	case a.Street == "" || a.City == "" || !short(100, a.Street, a.City):
		stop(field, "Give the street and the city.")
	case !slices.Contains(stateNames, a.State):
		stop(field, "Give the state with its two letters.")
	case !zipShape.MatchString(a.Zip):
		stop(field, "Give the ZIP code with 5 digits, or 9 as 75701-1234.")
	case a.State == "TX" && !(a.Zip[:2] >= "75" && a.Zip[:2] <= "79" || a.Zip[:3] == "885" || a.Zip[:3] == "733"):
		stop(field, "ZIP code %s is not in Texas.", a.Zip)
	case field == "address" && strings.HasPrefix(strings.ToUpper(strings.ReplaceAll(a.Street, ".", "")), "PO BOX"):
		stop(field, "Insurers refuse claims whose billing address is a PO box. Put the box under the mailing address.")
	}
}

func (p *Profile) prices(stop, look func(string, string, ...any)) {
	for _, c := range slices.Sorted(maps.Keys(p.PricesCents)) {
		n := p.PricesCents[c]
		switch {
		case !slices.Contains(Codes, c):
			stop("prices_cents", "%s is not a code this program knows.", c)
		case n <= 0:
			stop("prices_cents", "The price of %s is not above zero.", c)
		case c == "A0425" && (n < 300 || n > 15000):
			look("prices_cents", "%s for a mile is unusual. Is it in dollars and cents?", dollars(n))
		case c >= "A0426" && c <= "A0434" && (n < 15000 || n > 2_000_000):
			look("prices_cents", "%s for %s is unusual. Is it in dollars and cents?", dollars(n), c)
		}
	}
	for _, c := range []string{"A0425", "A0427", "A0428", "A0429"} {
		if p.PricesCents[c] == 0 {
			stop("prices_cents", "There is no price for %s, %s. Trips like that could not be billed.", c, strings.ToLower(CodeWords[c]))
		}
	}
	for _, c := range []string{"A0426", "A0433", "A0434"} {
		if p.PricesCents[c] == 0 {
			look("prices_cents", "There is no price for %s, %s. Such a trip would wait for a person.", c, strings.ToLower(CodeWords[c]))
		}
	}
	for _, x := range [][2]string{{"A0428", "A0429"}, {"A0426", "A0427"}, {"A0429", "A0427"}, {"A0428", "A0426"}, {"A0427", "A0433"}, {"A0433", "A0434"}} {
		if a, b := p.PricesCents[x[0]], p.PricesCents[x[1]]; a > 0 && b > 0 && a > b {
			look("prices_cents", "%s costs more than %s, and it is the smaller service. Were they swapped?", x[0], x[1])
		}
	}
}

func (p *Profile) payers(stop, look func(string, string, ...any)) {
	ids, allies, remits, kinds := map[string]bool{}, map[string]string{}, map[string]string{}, map[string]int{}
	for i, x := range p.Payers {
		at := fmt.Sprintf("payers[%d]", i)
		name := x.Name
		if name == "" {
			name = "Insurer " + fmt.Sprint(i+1)
		}
		kinds[x.Kind]++
		if !idShape.MatchString(x.PayerID) || ids[x.PayerID] || x.Name == "" || !short(200, x.Name, x.Fax, x.ContractID, x.FilingCode, x.OfficeAllyID) || !short(100, x.Mail...) || !short(60, x.RemitIDs...) {
			stop(at, "%s needs a name, and a short ID nobody else on the list has.", name)
		}
		ids[x.PayerID] = true
		if !slices.Contains(PayerKinds, x.Kind) {
			stop(at, "%s: pick what kind of insurer it is.", name)
			continue
		}
		if x.OfficeAllyID == "" {
			look(at, "%s has no Office Ally payer ID, so its claims cannot be sent by computer.", name)
		} else if other := allies[x.OfficeAllyID]; other != "" {
			stop(at, "%s and %s have the same Office Ally payer ID.", name, other)
		}
		allies[x.OfficeAllyID] = name
		if len(x.RemitIDs) == 0 {
			look(at, "%s: add the ID it uses on its payment files, or its payments will wait for a person.", name)
		}
		for _, r := range x.RemitIDs {
			if other := remits[r]; other != "" || r == "" {
				stop(at, "%s and %s have the same ID for payment files.", name, other)
			}
			remits[r] = name
		}
		for _, d := range []struct {
			n    int
			what string
			min  int
		}{{x.FilingDays, "to send a claim", 1}, {x.AppealDays, "to appeal", 1}, {x.PayDays, "to wait for its payment", 1}, {x.CorrectionDays, "to correct a claim", 0}, {x.DisputeDays, "to dispute money it takes back", 0}} {
			if d.n < d.min || d.n > 1100 {
				stop(at, "%s: %d days %s cannot be right.", name, d.n, d.what)
			}
		}
		switch {
		case x.Kind == "medicare" && x.FilingDays != 365:
			stop(at, "Medicare takes claims for one year, 365 days.")
		case x.Kind == "texas_medicaid" && x.FilingDays != 95:
			stop(at, "Texas Medicaid takes claims for 95 days.")
		case x.Kind == "workers_comp" && x.FilingDays > 95 && p.Address.State == "TX":
			stop(at, "Workers' compensation in Texas takes bills for 95 days.")
		case x.Kind == "commercial" && x.FilingDays > 365:
			look(at, "%s takes claims for %d days? Read the contract again.", name, x.FilingDays)
		}
		ways := 0
		for _, has := range []bool{x.PercentBps != 0, len(x.RatesCents) > 0, x.MedicareBps != 0} {
			if has {
				ways++
			}
		}
		public := x.Kind == "medicare" || x.Kind == "texas_medicaid"
		switch {
		case ways > 1:
			stop(at, "%s: a contract pays one way. Pick one.", name)
		case ways > 0 && public:
			stop(at, "%s pays by law and not by contract.", name)
		case ways > 0 && x.ContractID == "":
			stop(at, "%s: give the contract a name, such as the year it began.", name)
		case ways == 0 && x.InNetwork != nil && *x.InNetwork && !public && x.Kind != "medicare_supplement":
			look(at, "%s is in network, and nothing says what it pays. A payment that is too small would not show.", name)
		}
		if x.PercentBps < 0 || x.PercentBps > 10000 || x.MedicareBps < 0 || x.MedicareBps > 50000 {
			stop(at, "%s: the share cannot be right.", name)
		} else if x.MedicareBps > 0 && x.MedicareBps < 5000 {
			look(at, "%s pays less than half of Medicare's price?", name)
		}
		for _, c := range slices.Sorted(maps.Keys(x.RatesCents)) {
			if n := x.RatesCents[c]; !slices.Contains(Codes, c) || n <= 0 {
				stop(at, "%s: the price of %s cannot be right.", name, c)
			} else if own := p.PricesCents[c]; own > 0 && own < n {
				look(at, "%s would pay %s for %s, and the agency charges only %s. Insurers pay the smaller one.", name, dollars(n), c, dollars(own))
			}
		}
	}
	for _, k := range []struct{ kind, name string }{{"medicare", "Medicare"}, {"texas_medicaid", "Texas Medicaid"}} {
		switch n := kinds[k.kind]; {
		case n == 0 && (k.kind == "medicare" || p.Address.State == "TX"):
			look("payers", "%s is not on the list.", k.name)
		case n > 1:
			stop("payers", "%s is on the list twice.", k.name)
		}
	}
}

func (p *Profile) lists(today string, stop, look func(string, string, ...any)) {
	seen := map[string]bool{}
	for i, x := range p.Crew {
		at := fmt.Sprintf("crew[%d]", i)
		if !idShape.MatchString(x.UserID) || seen[x.UserID] || x.Name == "" || !short(100, x.Name, x.CertNumber) || !slices.Contains(Levels, x.Level) {
			stop(at, "Crew member %d needs a number of their own, a name and a level.", i+1)
		}
		seen[x.UserID] = true
		for _, d := range []string{x.BirthDate, x.CertFrom, x.CertTo} {
			if d != "" && !goodDay(d) {
				stop(at, "%s: %q is not a date.", x.Name, d)
			}
		}
		if x.CertTo != "" && x.CertTo < today {
			look(at, "The certificate of %s ended on %s.", x.Name, x.CertTo)
		}
	}
	if len(p.Crew) == 0 {
		look("crew", "There is no crew yet. Claims wait until the crew's certificates are known.")
	}
	seen = map[string]bool{}
	for i, x := range p.Places {
		at := fmt.Sprintf("places[%d]", i)
		if !idShape.MatchString(x.PlaceID) || seen[x.PlaceID] || x.Name == "" || !short(150, x.Name) || !slices.Contains(PlaceKinds, x.Kind) {
			stop(at, "Place %d needs a number of its own, a name and a kind.", i+1)
		}
		seen[x.PlaceID] = true
		p.address(at, x.Address, stop)
	}
}

// Stops says whether a finding keeps the profile from being approved.
func Stops(l []Finding) bool {
	return slices.ContainsFunc(l, func(f Finding) bool { return f.Level == "stop" })
}
