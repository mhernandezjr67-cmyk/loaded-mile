// Package enroll says whether an ambulance agency may bill a payer for a trip on
// a given day, and which licenses and enrollments run out next. See README.md.
package enroll

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Record is everything known about one agency's right to bill.
type Record struct {
	AgencyID string    `json:"agency_id"`
	Version  int       `json:"version"`
	TimeZone string    `json:"time_zone"`
	SavedBy  string    `json:"saved_by"`
	Why      string    `json:"why"`
	Payers   []Payer   `json:"payers"`
	Licenses []License `json:"licenses"`
	Changes  []Change  `json:"changes"`
}

// Payer is the agency's standing with one payer.
type Payer struct {
	PayerID            string   `json:"payer_id"`
	Name               string   `json:"name"`
	Kind               string   `json:"kind"`
	Enrollment         string   `json:"enrollment"`
	FiledDate          string   `json:"filed_date,omitempty"`
	ApprovedDate       string   `json:"approved_date,omitempty"`
	BillFromDate       string   `json:"bill_from_date,omitempty"`
	NumberIssuedDate   string   `json:"number_issued_date,omitempty"`
	RevalidationDue    string   `json:"revalidation_due,omitempty"`
	RevalidationFiled  string   `json:"revalidation_filed,omitempty"`
	Gaps               []Gap    `json:"gaps,omitempty"`
	AlsoNeeds          []string `json:"also_needs,omitempty"`
	FilingLimitDays    int      `json:"filing_limit_days,omitempty"`
	DirectDeposit      string   `json:"direct_deposit"`
	ElectronicPayments string   `json:"electronic_payment_files"`
}

// Gap is a time the payer shut the agency out.
type Gap struct {
	Kind     string `json:"kind"`
	From     string `json:"from"`
	To       string `json:"to,omitempty"` // last day shut out; empty while it lasts
	Restored bool   `json:"restored,omitempty"`
}

// License is one license for one span of days. A renewal is a new one.
type License struct {
	LicenseID    string `json:"license_id"`
	Kind         string `json:"kind"`
	State        string `json:"state"`
	VehicleID    string `json:"vehicle_id,omitempty"`
	From         string `json:"from"`
	To           string `json:"to"`
	RenewalFiled string `json:"renewal_filed,omitempty"`
	Suspended    []Span `json:"suspended,omitempty"`
}

// Span is a run of days, both ends counted. An empty To means it still lasts.
type Span struct {
	From string `json:"from"`
	To   string `json:"to,omitempty"`
}

// Change is something Medicare must be told about.
type Change struct {
	ChangeID string `json:"change_id"`
	PayerID  string `json:"payer_id"`
	Kind     string `json:"kind"`
	Date     string `json:"date"`
	Reported string `json:"reported_date,omitempty"`
}

var (
	payerKinds   = []string{"medicare", "medicare_advantage", "medicare_supplement", "texas_medicaid", "other_medicaid", "commercial", "auto_no_fault", "liability", "workers_comp", "va"}
	gapKinds     = []string{"deactivated", "stayed", "revoked", "ended"}
	licenseKinds = []string{"ems_provider", "agreement", "vehicle", "lab_waiver", "other"}
	changeKinds  = map[string]int{"ownership": 30, "authorized_official": 30, "adverse_legal_action": 30, "practice_location": 30, "other": 90}
	signups      = []string{"on", "waiting", "off", "not_offered"}
)

func day(s string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, s)
	return t, err == nil && t.Year() >= 1990 && t.Year() < 2100
}

func plus(s string, days int) string {
	t, _ := day(s)
	return t.AddDate(0, 0, days).Format(time.DateOnly)
}

func between(from, to string) int {
	a, _ := day(from)
	b, _ := day(to)
	return int(b.Sub(a).Hours() / 24)
}

func inside(d, from, to string) bool { return d >= from && (to == "" || d <= to) }

// Validate names every mistake in a record at once.
func (r *Record) Validate() error {
	var bad []error
	say := func(f string, a ...any) { bad = append(bad, fmt.Errorf(f, a...)) }
	date := func(where, s string, must bool) bool {
		if s == "" && !must {
			return false
		}
		_, ok := day(s)
		if !ok {
			say("%s: %q is not a date like 2026-12-30", where, s)
		}
		return ok
	}
	span := func(where, from, to string) {
		if date(where+" from", from, true) && date(where+" to", to, false) && to < from {
			say("%s: ends before it starts", where)
		}
	}
	word := func(where, s string, list []string) {
		if !slices.Contains(list, s) {
			say("%s: %q must be one of %s", where, s, strings.Join(list, ", "))
		}
	}
	if strings.TrimSpace(r.AgencyID) == "" {
		say("agency_id is empty")
	}
	if strings.TrimSpace(r.SavedBy) == "" {
		say("saved_by is empty: a person must stand behind the record")
	}
	if _, err := time.LoadLocation(r.TimeZone); err != nil || r.TimeZone == "" || r.TimeZone == "Local" {
		say("time_zone: %q is not a time zone like America/Chicago", r.TimeZone)
	}
	names := map[string]bool{}
	for _, p := range r.Payers {
		if p.PayerID == "" || names[p.PayerID] {
			say("payer %q: the payer_id is empty or used twice", p.PayerID)
		}
		names[p.PayerID] = true
	}
	for _, p := range r.Payers {
		at := "payer " + p.PayerID
		word(at+" kind", p.Kind, payerKinds)
		word(at+" enrollment", p.Enrollment, []string{"required", "not_required"})
		if p.Enrollment == "not_required" && slices.Contains([]string{"medicare", "texas_medicaid", "other_medicaid"}, p.Kind) {
			say("%s: Medicare and Medicaid always need an enrollment", at)
		}
		word(at+" direct_deposit", p.DirectDeposit, signups)
		word(at+" electronic_payment_files", p.ElectronicPayments, signups)
		date(at+" filed_date", p.FiledDate, false)
		if approved := date(at+" approved_date", p.ApprovedDate, false); approved != date(at+" bill_from_date", p.BillFromDate, false) {
			say("%s: approved_date and bill_from_date go together; the approval letter has both", at)
		}
		if p.FiledDate != "" && p.ApprovedDate != "" && p.ApprovedDate < p.FiledDate {
			say("%s: approved before it was filed", at)
		}
		date(at+" number_issued_date", p.NumberIssuedDate, false)
		date(at+" revalidation_due", p.RevalidationDue, false)
		date(at+" revalidation_filed", p.RevalidationFiled, false)
		if p.RevalidationFiled != "" && p.RevalidationDue == "" {
			say("%s: revalidation_filed needs revalidation_due", at)
		}
		if p.FilingLimitDays < 0 || p.FilingLimitDays > 3650 {
			say("%s: filing_limit_days must be 0 to 3650", at)
		}
		for i, g := range p.Gaps {
			w := fmt.Sprintf("%s gap %d", at, i+1)
			word(w+" kind", g.Kind, gapKinds)
			span(w, g.From, g.To)
			if g.Restored && (g.Kind != "stayed" || g.To == "") {
				say("%s: restored is only for a stay that is over", w)
			}
			for _, o := range p.Gaps[:i] {
				if (g.To == "" || o.From <= g.To) && (o.To == "" || g.From <= o.To) {
					say("%s: shares days with another gap", w)
				}
			}
		}
		for _, n := range p.AlsoNeeds {
			if !names[n] || n == p.PayerID {
				say("%s: also_needs %q is not another payer in this record", at, n)
			}
		}
	}
	ids := map[string]bool{}
	for _, l := range r.Licenses {
		at := "license " + l.LicenseID
		if l.LicenseID == "" || ids[l.LicenseID] {
			say("license %q: the license_id is empty or used twice", l.LicenseID)
		}
		ids[l.LicenseID] = true
		word(at+" kind", l.Kind, licenseKinds)
		if !state(l.State) {
			say("%s: state %q must be two capital letters", at, l.State)
		}
		if (l.Kind == "vehicle") != (l.VehicleID != "") {
			say("%s: vehicle_id goes with the kind vehicle, and only with it", at)
		}
		date(at+" to", l.To, true)
		span(at, l.From, l.To)
		date(at+" renewal_filed", l.RenewalFiled, false)
		for i, s := range l.Suspended {
			span(fmt.Sprintf("%s suspension %d", at, i+1), s.From, s.To)
		}
	}
	ids = map[string]bool{}
	for _, c := range r.Changes {
		at := "change " + c.ChangeID
		if c.ChangeID == "" || ids[c.ChangeID] {
			say("change %q: the change_id is empty or used twice", c.ChangeID)
		}
		ids[c.ChangeID] = true
		if _, ok := changeKinds[c.Kind]; !ok {
			say("%s: kind %q must be ownership, authorized_official, adverse_legal_action, practice_location or other", at, c.Kind)
		}
		if p := r.payer(c.PayerID); p == nil || p.Kind != "medicare" {
			say("%s: payer_id must be a Medicare payer in this record", at)
		}
		date(at+" date", c.Date, true)
		if date(at+" reported_date", c.Reported, false) && c.Reported < c.Date && c.Kind == "adverse_legal_action" {
			say("%s: reported before it happened", at)
		}
	}
	return errors.Join(bad...)
}

func state(s string) bool {
	return len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z'
}

func (r *Record) payer(id string) *Payer {
	for i := range r.Payers {
		if r.Payers[i].PayerID == id {
			return &r.Payers[i]
		}
	}
	return nil
}
