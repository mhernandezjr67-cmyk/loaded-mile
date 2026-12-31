// Package owes decides who pays for one ambulance trip when a hospital, a nursing
// home or a hospice may owe for it instead of the patient's insurance. It is plain
// code without a database. Where a fact is missing it asks, and never guesses.
package owes

import (
	"slices"
	"time"
)

// Facts are what is known about one trip.
type Facts struct {
	ServiceDate string `json:"service_date"`
	Emergency   bool   `json:"emergency"`
	PayerKind   string `json:"payer_kind"` // see PayerKinds
	Purpose     string `json:"purpose"`    // see Purposes; empty when nobody knows
	ReturnLeg   bool   `json:"return_leg"` // the ride back from that purpose
	From        Place  `json:"from"`
	To          Place  `json:"to"`
	Stays       []Stay `json:"stays"` // stays and hospice care around the trip date

	BackByMidnight     *bool      `json:"back_by_midnight"`    // the patient was in this or another nursing home again before the next midnight
	MedicallyNecessary *bool      `json:"medically_necessary"` // other transport could have harmed the patient
	SeverelyDisabled   *bool      `json:"severely_disabled"`   // Texas Medicaid's words: bed-confined, cannot sit unassisted, or on life support
	RequestedBy        string     `json:"requested_by"`        // facility_id of who ordered the trip
	Agreement          *Agreement `json:"agreement"`           // a facility's signed promise to pay
	Payer              Payer      `json:"payer"`
	Documents          []Document `json:"documents"`
}

// Place is one end of the trip.
type Place struct {
	Kind       string `json:"kind"` // see PlaceKinds
	FacilityID string `json:"facility_id"`
}

// Stay is a time in a facility's care. To is empty while it lasts.
type Stay struct {
	Kind       string `json:"kind"` // hospital_inpatient, snf_part_a, nursing_home or hospice
	FacilityID string `json:"facility_id"`
	From       string `json:"from"`
	To         string `json:"to"`
	Related    *bool  `json:"related"` // hospice only: the trip was for the terminal illness
}

// Agreement is a signed promise to pay for this trip or for trips like it.
type Agreement struct {
	FacilityID string `json:"facility_id"`
	SignedBy   string `json:"signed_by"`
	SignedOn   string `json:"signed_on"`
}

// Payer is how the insurance claim stands.
type Payer struct {
	Status    string `json:"status"` // not_billed, sent, paid or denied
	PaidCents int64  `json:"paid_cents"`
	Denial    string `json:"denial"` // no_authorization, bundled or other
	BillCents int64  `json:"bill_cents"`
}

// Document is a paper on file.
type Document struct {
	DocumentID string `json:"document_id"`
	Kind       string `json:"kind"` // see DocumentKinds
}

// The words each field knows.
var (
	PayerKinds = []string{"medicare", "medicare_advantage", "medicaid", "medicare_and_medicaid", "commercial", "other", "none"}
	Purposes   = []string{"admission", "transfer", "going_home", "dialysis", "emergency_care", "excluded_hospital_service", "hospital_outpatient", "doctor_visit", "outside_site", "test_during_stay", "other"}
	PlaceKinds = []string{"hospital", "nursing_home", "hospice", "dialysis_center", "doctor_office", "outside_site", "home", "scene", "other"}
	StayKinds  = []string{"hospital_inpatient", "snf_part_a", "nursing_home", "hospice"}
	// DocumentKinds that can prove something here.
	DocumentKinds = []string{"stay_record", "eligibility", "payer_denial", "denied_bill", "agreement", "other"}
)

// Who pays.
const (
	Facility = "facility" // bill the facility, never the patient or the insurance
	Insurer  = "insurer"  // the ordinary claim is right
	Person   = "person"   // a fact is missing, or the law leaves it open
)

// Law is one source of a verdict.
type Law struct {
	Cite string `json:"cite"`
	Link string `json:"link"`
}

// Question asks a person for one missing fact.
type Question struct {
	Field string `json:"field"` // the field of Facts it would fill; empty when only judgment helps
	Text  string `json:"text"`
}

// Verdict is the answer for one trip.
type Verdict struct {
	Who        string     `json:"who"`
	FacilityID string     `json:"facility_id"`
	Rule       string     `json:"rule"`
	Say        string     `json:"say"`
	Laws       []Law      `json:"laws"`
	Questions  []Question `json:"questions"`
	Proof      []string   `json:"proof"`        // any one of these document kinds must be on file before an invoice
	SendCopy   string     `json:"send_copy"`    // the law wants the facility to get this paper with the bill
	PayBack    bool       `json:"pay_back"`     // the insurance paid by mistake, and must be paid back first
	FullCharge bool       `json:"full_charge"`  // without a contract, ask the amount of the denied bill
	BillPerson bool       `json:"bill_patient"` // always false when a facility owes
}

var (
	lawInpatient = Law{"42 CFR 411.15(m)", "https://www.law.cornell.edu/cfr/text/42/411.15"}
	lawManual10  = Law{"Medicare Benefit Policy Manual, chapter 10, section 10.3.3", "https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/bp102c10.pdf"}
	lawSNF       = Law{"42 CFR 411.15(p)", "https://www.law.cornell.edu/cfr/text/42/411.15"}
	lawManual6   = Law{"Medicare Claims Processing Manual, chapter 6, sections 20.1.2 to 20.3.1", "https://www.cms.gov/Regulations-and-guidance/Guidance/Manuals/Downloads/clm104c06.pdf"}
	lawHospice   = Law{"Medicare Benefit Policy Manual, chapter 9, section 40.1.9", "https://www.cms.gov/Regulations-and-guidance/Guidance/Manuals/Downloads/bp102c09.pdf"}
	lawNoAuth    = Law{"Texas Human Resources Code 32.024(t)(4)", "https://texas.public.law/statutes/tex._human_resources_code_section_32.024"}
	lawTexasNF   = Law{"26 TAC 554.2320", "https://regulations.justia.com/states/texas/title-26/part-1/chapter-554/subchapter-x/section-554-2320"}
)

var stayProof = []string{"stay_record", "eligibility", "payer_denial"}

// covers says whether a stay includes a day.
func (s Stay) covers(day string) bool { return s.From <= day && (s.To == "" || day <= s.To) }

func (f *Facts) stay(kind string) *Stay {
	for i, s := range f.Stays {
		if s.Kind == kind && s.covers(f.ServiceDate) {
			return &f.Stays[i]
		}
	}
	return nil
}

// Decide says who pays.
func Decide(f *Facts) *Verdict {
	v := f.decide()
	if v.Laws == nil {
		v.Laws = []Law{}
	}
	if v.Questions == nil {
		v.Questions = []Question{}
	}
	if v.Proof == nil {
		v.Proof = []string{}
	}
	if v.Who == Facility && f.Payer.PaidCents > 0 {
		v.PayBack = true
	}
	return v
}

func (f *Facts) decide() *Verdict {
	medicare := f.PayerKind == "medicare" || f.PayerKind == "medicare_and_medicaid"
	hospital, hospice, snf := f.stay("hospital_inpatient"), f.stay("hospice"), f.stay("snf_part_a")
	switch {
	case hospital != nil && medicare:
		if v := f.inpatient(hospital); v != nil {
			return v
		}
	case hospital != nil && f.PayerKind != "none":
		if f.arrives(hospital) || f.leaves(hospital) {
			break
		}
		return ask("inpatient_other_plan", "The patient was a hospital inpatient. Whether the plan or the hospital pays is in the plan's contract.", Question{"", "Read the plan's contract, or call the plan: does it pay for an ambulance during an inpatient stay?"})
	}
	// A hospice patient's own Medicare Advantage plan steps back, so this holds for both.
	if hospice != nil && (medicare || f.PayerKind == "medicare_advantage") {
		if v := f.inHospice(hospice); v != nil {
			return v
		}
	}
	if snf != nil {
		switch {
		case medicare:
			if v := f.partA(snf); v != nil {
				return v
			}
		case f.PayerKind == "medicare_advantage" && !f.arrives(snf):
			return ask("part_a_plan", "The patient's Medicare Advantage plan was paying for the nursing home. The plan's contract says who pays for the ride, not Medicare's own rule.", Question{"", "Read the plan's contract, or call the plan: does the nursing home pay for this ride?"})
		}
	}
	if f.PayerKind == "medicaid" || f.PayerKind == "medicare_and_medicaid" {
		if v := f.texas(); v != nil {
			return v
		}
	}
	if a := f.Agreement; a != nil && a.FacilityID != "" {
		switch {
		case !f.agreed():
			return ask("agreement_unclear", "A facility agreed to pay, and the agreement does not show who signed it on or before the trip date.", Question{"agreement", "Who signed the agreement, and on what day?"})
		case f.Payer.Status == "denied" || f.PayerKind == "none":
			return owed(a.FacilityID, "agreement", "The facility signed an agreement to pay for this trip, and no insurance covers it.", []string{"agreement"})
		}
		return &Verdict{Who: Insurer, Rule: "agreement_waits", Say: "The facility agreed to pay if insurance does not. The insurance has not refused yet."}
	}
	if f.Payer.Denial == "bundled" {
		return ask("payer_says_bundled", "The payer says a facility owes for this trip, and no stay is on file.", Question{"stays", "Where was the patient staying that day, and from which day to which? A coverage check or the facility's face sheet shows it."})
	}
	return &Verdict{Who: Insurer, Rule: "ordinary", Say: "Nothing on file makes a facility owe for this trip."}
}

// agreed: a facility promised in writing, on or before the trip date, to pay.
func (f *Facts) agreed() bool {
	a := f.Agreement
	return a != nil && a.FacilityID != "" && a.SignedBy != "" && a.SignedOn != "" && a.SignedOn <= f.ServiceDate
}

func owed(facility, rule, say string, proof []string, laws ...Law) *Verdict {
	if facility == "" {
		return ask(rule, say, Question{"stays", "Which facility was it?"})
	}
	return &Verdict{Who: Facility, FacilityID: facility, Rule: rule, Say: say, Proof: proof, Laws: laws}
}

func insurer(rule, say string, laws ...Law) *Verdict {
	return &Verdict{Who: Insurer, Rule: rule, Say: say, Laws: laws}
}

func ask(rule, say string, q ...Question) *Verdict {
	return &Verdict{Who: Person, Rule: rule, Say: say, Questions: q}
}

// arrives: this trip brought the patient in to start the stay.
func (f *Facts) arrives(s *Stay) bool {
	return s.From == f.ServiceDate && f.To.FacilityID == s.FacilityID && !f.ReturnLeg && f.Purpose != "test_during_stay"
}

// leaves: this trip took the patient away for good at the end of the stay.
func (f *Facts) leaves(s *Stay) bool {
	return s.To == f.ServiceDate && f.From.FacilityID == s.FacilityID && !f.ReturnLeg && f.Purpose != "test_during_stay"
}

func (f *Facts) inpatient(s *Stay) *Verdict {
	switch {
	case f.arrives(s):
		return insurer("inpatient_arrival", "The trip brought the patient in to be admitted. The patient was not an inpatient yet.", lawManual10)
	case f.leaves(s):
		return nil // discharged: whoever takes the patient next may matter
	case s.From == f.ServiceDate || s.To == f.ServiceDate:
		return ask("inpatient_edge", "The patient was admitted or discharged on the day of the trip, and it is not clear which came first.", Question{"purpose", "Was the patient an inpatient at the moment of the trip? The hospital's face sheet shows the times."})
	}
	return owed(s.FacilityID, "inpatient", "The patient was a hospital inpatient, so the hospital pays for rides during the stay.", stayProof, lawInpatient, lawManual10)
}

func (f *Facts) inHospice(s *Stay) *Verdict {
	switch {
	case s.From == f.ServiceDate:
		if f.To.Kind == "home" || f.To.Kind == "nursing_home" {
			return insurer("hospice_first_day", "The ride home on the day hospice care began is paid by Medicare, not by the hospice.", lawHospice)
		}
		return ask("hospice_first_day", "Hospice care began on the day of the trip, and the trip did not go home.", Question{"", "Did the hospice arrange this ride? If so it pays. If not, bill Medicare."})
	case s.Related == nil:
		return ask("hospice_related", "The patient was in hospice care.", Question{"stays", "Was the trip for the terminal illness or something related to it? Ask the hospice, and keep its answer."})
	case *s.Related:
		return owed(s.FacilityID, "hospice", "The patient was in hospice care and the trip was for the terminal illness, so the hospice pays.", stayProof, lawHospice)
	}
	return nil // unrelated: the other rules go on
}

// partA is Medicare's rule that a nursing home pays for most rides while Medicare Part A pays for the stay.
func (f *Facts) partA(s *Stay) *Verdict {
	out := func(why string) *Verdict { return insurer("part_a_excluded", why, lawSNF, lawManual6) }
	if f.arrives(s) {
		if from := f.otherPartA(s); from != nil {
			s = from // moved from one nursing home to another: the first one pays, as below
		} else {
			return out("The trip brought the patient to the nursing home to be admitted. The stay had not begun.")
		}
	}
	switch f.Purpose {
	case "":
		return ask("part_a_purpose", "Medicare Part A was paying for the patient's nursing home stay. The nursing home pays for some rides and not others.", Question{"purpose", "What was the ride for?"})
	case "dialysis":
		return out("Rides to and from dialysis are left out of what the nursing home pays.")
	case "emergency_care", "excluded_hospital_service":
		return out("The hospital service was one Medicare leaves out of nursing home care, so the ride there and back is too.")
	case "admission":
		if f.To.Kind == "hospital" {
			return out("The patient went to a hospital to be admitted, which ends the nursing home's part.")
		}
	case "going_home":
		switch {
		case f.BackByMidnight == nil:
			return ask("part_a_back", "The patient left the nursing home.", Question{"back_by_midnight", "Was the patient back in this nursing home, or in another one, before the next midnight?"})
		case !*f.BackByMidnight:
			return out("The patient left the nursing home for good that day.")
		}
	}
	switch {
	case f.MedicallyNecessary == nil:
		return ask("part_a_necessary", "The nursing home pays for this ride if the patient needed an ambulance.", Question{"medically_necessary", "Could the patient have gone safely by wheelchair van or car?"})
	case !*f.MedicallyNecessary && f.agreed():
		return owed(f.Agreement.FacilityID, "agreement", "The patient did not need an ambulance, so no insurance pays. The facility signed an agreement to pay.", []string{"agreement"})
	case !*f.MedicallyNecessary:
		return ask("part_a_not_necessary", "The patient did not need an ambulance. Medicare does not cover the ride, and it is not part of what the nursing home must pay.", Question{"agreement", "Did the nursing home agree in writing to pay for rides like this?"})
	}
	say := "Medicare Part A was paying for the nursing home stay, and that payment includes this ride. The nursing home pays."
	if f.Purpose == "transfer" || f.Purpose == "admission" {
		say = "The patient moved to another nursing home before the next midnight, so the first nursing home pays for the ride."
	}
	return owed(s.FacilityID, "part_a", say, stayProof, lawSNF, lawManual6)
}

// otherPartA finds a Part A stay in the nursing home the patient came from.
func (f *Facts) otherPartA(not *Stay) *Stay {
	for i, s := range f.Stays {
		if s.Kind == "snf_part_a" && s.FacilityID != not.FacilityID && s.FacilityID == f.From.FacilityID && s.covers(f.ServiceDate) {
			return &f.Stays[i]
		}
	}
	return nil
}

func (f *Facts) texas() *Verdict {
	if f.Emergency {
		return nil
	}
	if f.Payer.Denial == "no_authorization" {
		if f.RequestedBy == "" {
			return ask("no_authorization_who", "Texas Medicaid refused the claim because nobody got authorization. By law, whoever asked for the ride owes for it.", Question{"requested_by", "Which nursing home, hospital or doctor asked for the ride?"})
		}
		v := owed(f.RequestedBy, "no_authorization", "Texas Medicaid refused the claim because nobody got authorization. By law, whoever asked for the ride owes for it, once it has a copy of the refused bill.", []string{"denied_bill"}, lawNoAuth)
		v.SendCopy, v.FullCharge = "denied_bill", true
		return v
	}
	home := f.stay("nursing_home")
	if home == nil || f.PayerKind != "medicaid" || f.arrives(home) || f.leaves(home) || f.Purpose == "dialysis" || f.Purpose == "emergency_care" || f.Purpose == "admission" {
		return nil
	}
	if f.RequestedBy != home.FacilityID {
		return nil
	}
	switch {
	case f.SeverelyDisabled == nil:
		return ask("texas_ride", "The patient lives in a nursing home and has Medicaid. The nursing home pays for ordinary rides, and Medicaid pays only when the patient is severely disabled.", Question{"severely_disabled", "Was the patient bed-confined, unable to sit without help, or on life support?"})
	case *f.SeverelyDisabled:
		return nil
	}
	return owed(home.FacilityID, "texas_ordinary_ride", "The nursing home ordered an ordinary ride for a Medicaid resident. Its monthly Medicaid rate already includes that, so it pays.", []string{"stay_record", "eligibility", "agreement"}, lawTexasNF)
}

// HasProof says whether a paper on file proves the verdict.
func (v *Verdict) HasProof(docs []Document) bool {
	return len(v.Proof) == 0 || slices.ContainsFunc(docs, func(d Document) bool { return slices.Contains(v.Proof, d.Kind) })
}

// BillInsurerBy is the last day to send the claim to the insurance if a facility turns out not to owe.
// Medicare: one calendar year after the trip. For February 29 that is February 28 (Claims Processing Manual, chapter 1, section 70). Texas Medicaid: 95 days, without counting its holidays.
func BillInsurerBy(f *Facts) string {
	d, err := time.Parse(time.DateOnly, f.ServiceDate)
	if err != nil {
		return ""
	}
	switch f.PayerKind {
	case "medicare", "medicare_and_medicaid":
		if d.Month() == time.February && d.Day() == 29 {
			d = d.AddDate(0, 0, -1)
		}
		return d.AddDate(1, 0, 0).Format(time.DateOnly)
	case "medicaid":
		return d.AddDate(0, 0, 95).Format(time.DateOnly)
	}
	return ""
}
