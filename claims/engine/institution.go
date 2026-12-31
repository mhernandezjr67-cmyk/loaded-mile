package engine

import (
	"regexp"
	"slices"
	"strings"
)

// A hospital or nursing facility that owns an ambulance bills Medicare on the
// institutional claim, the 837I, with its own number.

// Hospital is what an institutional claim says besides the rest.
type Hospital struct {
	BillType      string     `json:"bill_type"`
	VisitType     string     `json:"visit_type"`
	PointOfOrigin string     `json:"point_of_origin"`
	PatientStatus string     `json:"patient_status"`
	Attending     *Attending `json:"attending_physician,omitempty"`

	// Mostly for a claim to Medicare after another insurer.
	Conditions  []string     `json:"condition_codes,omitempty"`
	Occurrences []CodeDate   `json:"occurrence_codes,omitempty"`
	Values      []CodeAmount `json:"value_codes,omitempty"`
	Remarks     string       `json:"remarks,omitempty"`
}

const (
	Professional  = "professional"
	Institutional = "institutional"
)

// NoPayment is the condition code of a claim that only asks for Medicare's refusal.
const NoPayment = "21"

// Asks says whether Medicare is asked to pay, and not only to refuse.
func (h *Hospital) Asks() bool { return !slices.Contains(h.Conditions, NoPayment) }

// Refused is what a line asks Medicare to refuse, in cents.
func (h *Hospital) Refused(l ClaimLine) int64 {
	if !h.Asks() || slices.Contains(l.Modifiers, "GY") {
		return l.ChargeCents
	}
	return 0
}

// BillFrequency is the last digit of a hospital's type of bill.
func (c *Claim) BillFrequency() string {
	switch f := c.Frequency; {
	case f == "" || f == "1":
		if !c.Institutional.Asks() {
			return "0" // a claim that only asks for a refusal
		}
		return "1"
	default:
		return f
	}
}

// Happened lists the occurrence codes of a hospital's claim.
func (c *Claim) Happened() []CodeDate {
	h, out := c.Institutional, []CodeDate{}
	if c.Accident != nil && !slices.ContainsFunc(h.Occurrences, func(o CodeDate) bool { return o.Code <= "04" }) {
		out = append(out, CodeDate{"05", c.Accident.Date}) // an accident no other insurance covers
	}
	out = append(out, h.Occurrences...)
	if h.PatientStatus == "20" {
		out = append(out, CodeDate{"55", c.Patient.DeathDate})
	}
	return out
}

var (
	oneCode = regexp.MustCompile(`^[0-9A-Z]$`)
	twoCode = regexp.MustCompile(`^\d{2}$`)
)

// form decides which kind of claim this payer wants from an ambulance that
// belongs to an institution.
func (x *run) form() {
	const rule = "record"
	if x.payer == nil || !yes(x.a.InstitutionBased) {
		return
	}
	switch {
	case x.medicare():
	case x.texas():
		x.note(rule, "The ambulance belongs to a hospital. Texas Medicaid still wants the professional claim, with the ambulance's own NPI and taxonomy code.", "tx-form")
		return
	default:
		form := ""
		if c := x.contract(); c != nil {
			form = c.ClaimForm
		}
		switch form {
		case Professional:
			return
		case Institutional:
		default:
			x.askPlan(AskForm, rule, "The ambulance belongs to a hospital. Whether "+x.payer.Name+" wants its trips on the professional claim or on the hospital's is not on file.", x.planSource())
			return
		}
	}
	if x.at > 1 || x.at == 1 && !(x.medicare() && has([]string{Commercial, AutoNoFault, WorkersComp, Liability}, x.ordered[0].Kind)) {
		x.hold(rule, "An earlier payer has answered. A hospital's claim to the next one needs codes that this engine works out only for Medicare after one insurer, so a person must write it.", "U33")
		return
	}
	i := x.a.Institution
	if i == nil {
		x.hold(rule, "The ambulance belongs to an institution, and "+x.payer.Name+" wants the institution's claim. Add its own name, numbers and codes to the agency record, under institution.", "institutional")
		return
	}
	missing := []string{}
	for _, f := range []struct {
		name string
		ok   bool
	}{
		{"name", !blank(i.Name)}, {"NPI", NPIValid(i.NPI)}, {"tax ID", taxID.MatchString(i.TaxID)}, {"nine-digit ZIP code and address", !blank(i.Address.Street) && !blank(i.Address.City) && stateCode.MatchString(i.Address.State) && len(onlyDigits(i.Address.Zip)) == 9},
		{"bill_type (13, 22, 23, 83 or 85)", has([]string{"13", "22", "23", "83", "85"}, i.BillType)}, {"arrangement (own or arranged)", i.Arrangement == "own" || i.Arrangement == "arranged"},
		{"visit types", oneCode.MatchString(i.VisitUrgent) && oneCode.MatchString(i.VisitPlanned)}, {"point_of_origin", oneCode.MatchString(i.PointOfOrigin)}, {"patient_status", twoCode.MatchString(i.PatientStatus)},
	} {
		if !f.ok {
			missing = append(missing, f.name)
		}
	}
	if len(missing) > 0 {
		x.hold(rule, "The institution's record lacks a usable "+strings.Join(missing, ", ")+". Its billing office has them.", "institutional-codes")
		return
	}
	if c := i.NPI[0]; c != '1' && c != '2' && !x.b.TestData {
		x.hold(rule, "The institution's NPI "+i.NPI+" is a made-up test number, and this batch is not marked as test data.", "npi")
		return
	}
	x.inst = i
}

// hospital turns the claim into an institutional one.
func (x *run) hospital(c *Claim) {
	const rule = "claim_data"
	i, t := x.inst, x.t
	c.Agency = ClaimAgency{i.Name, i.NPI, strings.ReplaceAll(i.TaxID, "-", ""), i.Taxonomy, i.Address}
	h := &Hospital{BillType: i.BillType, VisitType: i.VisitPlanned, PointOfOrigin: i.PointOfOrigin, PatientStatus: i.PatientStatus}
	if x.emerg {
		h.VisitType = i.VisitUrgent
	}
	if t.Patient.DeathDate == t.DateOfService && t.Patient.DeathDate != "" {
		h.PatientStatus = "20"
	}
	// Medicare refuses an emergency claim that names the attending physician, and a
	// planned one that does not.
	if x.nonEmergency() && !x.neverLoaded() {
		if a := t.Attending; a == nil || blank(a.LastName) || blank(a.FirstName) || !NPIValid(a.NPI) {
			x.hold(rule, "A hospital's claim for a planned trip has to name the attending physician with an NPI. Add attending_physician to the trip.", "institutional-attending")
		} else {
			h.Attending = a
		}
	}
	if t.Accident != nil && t.Accident.Kind == "work" && !(x.at > 0 && x.ordered[0].Kind == WorkersComp) {
		x.hold(rule, "The trip came from a work accident. A hospital's claim says that with an occurrence code this engine does not choose, so a person must write it.", "U33")
	}
	if x.denial {
		h.Conditions = append(h.Conditions, NoPayment)
	}
	const only = "Medicare pays a critical access hospital 101% of its cost, and not the fee schedule, when no other ambulance is within a 35-mile drive."
	switch critical := i.BillType == "85"; {
	case !x.medicare():
	case yes(i.OnlyAmbulance) && !critical:
		x.hold(rule, "The institution's record says that no other ambulance is within 35 miles. Only a critical access hospital, with bill type 85, may say that on a claim.", "cah-ambulance")
	case yes(i.OnlyAmbulance):
		h.Conditions = append(h.Conditions, "B2")
		x.note(rule, only+" The claim says that this is so (condition code B2).", "cah-ambulance")
	case critical && i.OnlyAmbulance == nil:
		x.note(rule, only+" If that is so here, add only_ambulance_within_35_miles to the institution. This claim does not say it.", "cah-ambulance")
	}
	x.note(rule, "If the same hospital also treated the patient that day, ask its billing office whether this trip belongs on the claim for the visit.", "U33")
	c.Institutional = h
}
