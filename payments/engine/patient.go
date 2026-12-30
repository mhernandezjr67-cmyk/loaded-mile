package engine

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The gate starts from "no". A patient is billed only when every check says the
// patient legally owes the money. A check answers in one of three ways.
const (
	checkOK    = "ok"
	checkHold  = "hold"  // not yet known, or a person has to look
	checkNever = "never" // the law or the plan says the patient does not owe it
)

// Check is one question the gate asked, and its answer.
type Check struct {
	Rule   string `json:"rule"`
	Answer string `json:"answer"`
	Why    string `json:"why"`
	Source string `json:"source,omitempty"`
}

// Owed is one part of a patient's share and the payer's reason for it.
type Owed struct {
	LineID string `json:"line_id"`
	TripID string `json:"trip_id"`
	Code   string `json:"code"` // PR-1, or self-pay
	Words  string `json:"words"`
	Amount Cents  `json:"amount_cents"`
}

// TripAmount is a trip's part of a total.
type TripAmount struct {
	TripID string `json:"trip_id"`
	Amount Cents  `json:"amount_cents"`
}

// PatientBill is a bill that passed every check.
type PatientBill struct {
	BillID   string       `json:"bill_id"`
	ClaimID  string       `json:"claim_id"`
	AgencyID string       `json:"agency_id"`
	BillTo   string       `json:"bill_to"`
	Address  Address      `json:"address"`
	Share    Cents        `json:"patient_share_cents"`
	Paid     Cents        `json:"already_paid_cents"`
	Amount   Cents        `json:"amount_cents"`
	Items    []Owed       `json:"items"`
	Trips    []TripAmount `json:"trips"`
	Checks   []Check      `json:"checks"`
	Status   string       `json:"status"`
}

// PatientHold is a bill the engine refused to send.
type PatientHold struct {
	ClaimID    string  `json:"claim_id"`
	AgencyID   string  `json:"agency_id"`
	Amount     Cents   `json:"amount_cents"`
	Answer     string  `json:"answer"` // hold or never
	Why        string  `json:"why"`
	Items      []Owed  `json:"items"`
	Checks     []Check `json:"checks"`
	ApprovalID string  `json:"approval_id,omitempty"`
}

var shareWords = map[string]string{
	"1": "Deductible", "2": "Coinsurance", "3": "Copay", "96": "Not covered by the plan", "204": "Not covered by the plan", "119": "Plan maximum reached",
	"50": "Not medically necessary", "26": "Before coverage began", "27": "After coverage ended", "200": "During a lapse in coverage", "45": "Above the plan's price", "242": "Out of network",
}

const (
	srcQMB        = "42 U.S.C. 1396a(n)(3)(B); CMS MLN7936176"
	srcMedicaid   = "1 Tex. Admin. Code 354.1131; 42 CFR 447.15"
	srcAssignment = "42 CFR 414.610(b)"
	srcABN        = "42 U.S.C. 1395pp; 42 CFR 411.404"
	srcTexas      = "Tex. Ins. Code 1271.159, 1301.166; S.B. 916 (2025)"
	srcLateBill   = "Tex. Civ. Prac. & Rem. Code 146.002, 146.003"
	srcStay       = "11 U.S.C. 362"
	srcAir        = "42 U.S.C. 300gg-135 (No Surprises Act)"
	// Texas's ground ambulance ban on billing above cost sharing.
	texasFrom, texasTo = "2024-01-01", "2027-08-31"
)

// gate decides whether a patient legally owes these amounts.
func (e *engine) gate(c *claim, last *Payer, selfPay bool) []Check {
	var out []Check
	say := func(rule, answer, why, source string) { out = append(out, Check{rule, answer, why, source}) }
	f, day := c.PatientFacts, c.serviceDate()

	// 2. Programs that forbid billing the patient.
	medicare := slices.ContainsFunc(c.Coverages, func(v Coverage) bool { return isMedicareKind(e.payer[v.PayerID].Kind) })
	switch {
	case !medicare:
	case f.QMB == "yes" || c.remitQMB:
		say("QMB", checkNever, "The patient is a Qualified Medicare Beneficiary. Nobody may bill them for Medicare cost sharing.", srcQMB)
	case f.QMB != "no":
		say("QMB", checkHold, "Nobody has checked whether the patient is a Qualified Medicare Beneficiary.", srcQMB)
	default:
		say("QMB", checkOK, "Checked. The patient is not a Qualified Medicare Beneficiary.", "")
	}
	onMedicaid := f.Medicaid == "yes" || slices.ContainsFunc(c.Coverages, func(v Coverage) bool { return e.payer[v.PayerID].Kind == Medicaid })
	switch {
	case onMedicaid:
		say("Medicaid", checkNever, "The patient had Medicaid that day. Its payment, even of nothing, is payment in full.", srcMedicaid)
	case f.Medicaid != "no":
		say("Medicaid", checkHold, "Nobody has checked whether the patient had Medicaid that day.", srcMedicaid)
	default:
		say("Medicaid", checkOK, "Checked. No Medicaid that day.", "")
	}

	// 3. Someone else may owe it.
	if f.WorkRelated {
		say("work injury", checkHold, "The trip may be a work injury. The employer's insurer comes first.", "")
	}
	if f.OtherPartyClaimOpen {
		say("other party", checkHold, "An accident claim is open. Another party may owe this.", "")
	}
	if f.InCustody {
		say("custody", checkHold, "The patient was in custody. The agency holding them may owe this.", "")
	}
	if selfPay {
		if f.CoverageCheckedOn == "" {
			say("coverage search", checkHold, "No coverage is on the claim, and nobody has searched for any.", "")
		} else {
			say("coverage search", checkOK, "Searched on "+f.CoverageCheckedOn+". Nothing found.", "")
		}
		if age := ageOn(c.Patient.BirthDate, day); age >= 65 {
			say("age", checkHold, fmt.Sprintf("The patient was %d. Most people that age have Medicare, so check again.", age), "")
		}
	}

	// 4. The patient's own situation.
	switch f.FinancialHelp {
	case "approved":
		say("financial help", checkNever, "The agency approved financial help for this patient.", "")
	case "pending":
		say("financial help", checkHold, "The patient asked for financial help and has no answer yet.", "")
	case "none":
		say("financial help", checkOK, "None asked for.", "")
	default:
		say("financial help", checkHold, "Nobody has recorded whether the patient asked for financial help.", "")
	}
	if f.MembershipPlan {
		say("membership", checkNever, "The patient's ambulance membership covers the patient share.", "")
	}
	if f.BankruptcyFiledOn != "" && f.BankruptcyFiledOn >= day {
		say("bankruptcy", checkHold, "The patient filed for bankruptcy after the trip. Collecting now may break the automatic stay.", srcStay)
	}
	if f.DiedOn != "" {
		say("death", checkHold, "The patient has died. Only the estate may owe this, and a person must handle it.", "")
	}
	if age := ageOn(c.Patient.BirthDate, day); age < 0 {
		say("age", checkHold, "The patient's birth date is missing or wrong.", "")
	} else if age < 18 && f.Guarantor == "" {
		say("child", checkHold, "The patient was a child, and no responsible adult is on file.", "")
	}

	// 5. Was the first bill on time? Texas bars late ones.
	if c.State == "TX" {
		first, by := e.in.AsOf, texasBillBy(day)
		if !selfPay {
			first = c.Coverages[0].SubmittedOn
		}
		switch {
		case first == "":
			say("first bill on time", checkHold, "The date of the first bill is not on file.", srcLateBill)
		case first > by:
			say("first bill on time", checkNever, fmt.Sprintf("The first bill had to go out by %s. After that the patient cannot be charged.", by), srcLateBill)
		default:
			say("first bill on time", checkOK, "The first bill went out by "+by+".", srcLateBill)
		}
	}

	// 6. Can it reach them?
	if a := c.Patient.Address; a.Line1 == "" || a.Zip == "" {
		say("address", checkHold, "The address is incomplete.", "")
	} else if f.MailReturned {
		say("address", checkHold, "Mail to this address came back.", "")
	}
	return out
}

// mayPassOn judges one patient-responsibility code.
func (e *engine) mayPassOn(c *claim, o Owed, last *Payer) (answer, why, source string) {
	day := c.serviceDate()
	if last == nil {
		return checkOK, "The patient has no coverage, so the charge is theirs unless another check stops it.", ""
	}
	inNetwork := slices.Contains(last.NetworkAgencies, c.AgencyID)
	reason := strings.TrimPrefix(o.Code, "PR-")
	switch reason {
	case "1", "2", "3":
		return checkOK, shareWords[reason] + " under the patient's plan.", ""
	case "96", "204", "119":
		return checkOK, last.Name + " says the plan does not cover this and the patient is responsible.", ""
	case "50":
		if !isMedicareKind(last.Kind) {
			return checkHold, "A person must read the plan's rule on medical necessity.", ""
		}
		if c.Emergency {
			return checkNever, "A notice cannot move the cost of an emergency trip to the patient.", srcABN
		}
		for _, t := range c.Trips {
			if t.TripID != o.TripID {
				continue
			}
			if d := e.signed(t.TripID, DocABN); d != nil && d.SignedOn <= t.ServiceDate {
				return checkOK, "The patient signed notice " + d.DocID + " before the trip.", srcABN
			}
		}
		return checkNever, "No notice signed before the trip is on file, so Medicare does not let the patient be charged.", srcABN
	case "26", "27", "200":
		for _, t := range c.Trips {
			if ev, ok, _ := e.proof(t.TripID, DocEligibility, "no_other_coverage"); ok {
				return checkOK, "The plan was not active, and a search found no other (" + ev.DocID + ").", ""
			}
		}
		return checkHold, "The plan was not active that day. Search for other coverage first.", ""
	case "45", "242", "131", "59":
		// Charging the patient the difference is balance billing.
		switch plan := c.coverage(last.PayerID); {
		case isMedicareKind(last.Kind):
			return checkNever, "Ambulance services must take Medicare's price as payment in full.", srcAssignment
		case last.Kind == Medicaid:
			return checkNever, "Medicaid's price is payment in full.", srcMedicaid
		case inNetwork:
			return checkNever, "The agency's contract with " + last.Name + " sets the price.", ""
		case c.Air:
			return checkNever, "Federal law bars balance billing for air ambulance trips.", srcAir
		case c.State == "TX" && plan.PlanRules == "state" && day >= texasFrom && day <= texasTo:
			return checkNever, "Texas bars ground ambulances from billing this plan's members above their cost sharing.", srcTexas
		}
		return checkHold, "This would be balance billing. A person must check the plan type and the state's law.", ""
	case "29", "197", "198", "16", "252", "31", "18", "4", "11", "97":
		if last.Kind == Commercial && !inNetwork {
			return checkHold, "The payer blames missing paperwork. A person must check before a patient pays for that.", ""
		}
		return checkNever, "This is a filing or paperwork problem. It is the agency's cost, not the patient's.", ""
	}
	return checkHold, "The engine does not know this reason well enough to charge a patient for it.", ""
}

// texasBillBy is the first day of the 11th month after the trip.
func texasBillBy(day string) string {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return ""
	}
	return time.Date(t.Year(), t.Month()+11, 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}

// ageOn is a person's age on a date, or -1 when it makes no sense.
func ageOn(birth, day string) int {
	b, e1 := time.Parse(time.DateOnly, birth)
	d, e2 := time.Parse(time.DateOnly, day)
	if e1 != nil || e2 != nil || d.Before(b) {
		return -1
	}
	n := d.Year() - b.Year()
	if d.Month() < b.Month() || d.Month() == b.Month() && d.Day() < b.Day() {
		n--
	}
	return n
}

// billPatient runs the gate and files either a bill or the reason there is none.
func (e *engine) billPatient(c *claim, all []Owed, last *Payer, selfPay bool) {
	// 1. Is each amount one the payer may pass to a patient at all? The ones that
	// are not come off the bill here. The rest go on to the other checks.
	var owed, barred []Owed
	var checks, barredChecks []Check
	for _, o := range all {
		answer, why, source := e.mayPassOn(c, o, last)
		k := Check{"reason " + o.Code, answer, why, source}
		if answer == checkNever {
			barred = append(barred, o)
			if !slices.Contains(barredChecks, k) {
				barredChecks = append(barredChecks, k)
			}
			continue
		}
		owed = append(owed, o)
		if !slices.Contains(checks, k) {
			checks = append(checks, k)
		}
	}
	if len(barred) > 0 {
		c.state(StateNotPatient, barredChecks[0].Why)
		e.barred(c, barred, barredChecks, barredChecks[0].Why)
	}
	part, paid := total(owed), c.patientPaid-c.patientBack
	if part == 0 {
		if len(barred) == 0 {
			c.state(StateDone, "Every payer has answered and the patient owes nothing.")
		}
		e.patientCredit(c, 0, "patient_overpaid", "The patient owes nothing on this claim, but has paid.")
		return
	}
	checks = append(checks, e.gate(c, last, selfPay)...)
	worst := Check{Answer: checkOK}
	for _, k := range checks {
		if k.Answer == checkNever && worst.Answer != checkNever || k.Answer == checkHold && worst.Answer == checkOK {
			worst = k
		}
	}
	switch {
	case worst.Answer == checkNever:
		c.state(StateNotPatient, worst.Why)
		e.barred(c, owed, checks, worst.Why)
		e.patientCredit(c, 0, "patient_should_not_have_paid", "The patient paid money they did not owe. "+worst.Why)
	case part <= paid:
		c.state(StateDone, "The patient has paid their share.")
		if worst.Answer == checkOK {
			e.patientCredit(c, part, "patient_overpaid", "The patient paid more than their share.")
		}
	case worst.Answer == checkHold:
		c.state(StateHold, worst.Why)
		e.out.PatientHolds = append(e.out.PatientHolds, &PatientHold{ClaimID: c.ClaimID, AgencyID: c.AgencyID, Amount: part - paid, Answer: checkHold, Why: worst.Why, Items: owed, Checks: checks})
	default:
		b := &PatientBill{ClaimID: c.ClaimID, AgencyID: c.AgencyID, BillTo: cmp.Or(guarantorOf(c), c.Patient.FirstName+" "+c.Patient.LastName), Address: c.Patient.Address,
			Share: part, Paid: paid, Amount: part - paid, Items: owed, Checks: checks, Status: "ready_to_send"}
		weights := make([]Cents, len(c.Trips))
		for i, t := range c.Trips {
			for _, o := range owed {
				if o.TripID == t.TripID {
					weights[i] += o.Amount
				}
			}
		}
		for i, v := range share(b.Amount, weights) {
			b.Trips = append(b.Trips, TripAmount{c.Trips[i].TripID, v})
		}
		b.BillID = e.hash("bl", c.ClaimID, b.Amount)
		c.state(StateBill, "Every payer has answered, and every check says the patient owes this.")
		e.out.PatientBills = append(e.out.PatientBills, b)
	}
}

func total(list []Owed) (n Cents) {
	for _, o := range list {
		n += o.Amount
	}
	return n
}

// barred files an amount the patient can never be billed, and asks a person to
// write it off.
func (e *engine) barred(c *claim, owed []Owed, checks []Check, why string) {
	by := map[string]Cents{}
	for _, o := range owed {
		by[o.LineID] += o.Amount
	}
	h := &PatientHold{ClaimID: c.ClaimID, AgencyID: c.AgencyID, Amount: total(owed), Answer: checkNever, Why: why, Items: owed, Checks: checks}
	if a := e.askWriteOff(c, c.lines, func(l *line) Cents { return by[l.LineID] }, "The patient does not owe this. "+why, ""); a != nil {
		h.ApprovalID = a.ApprovalID
	}
	e.out.PatientHolds = append(e.out.PatientHolds, h)
}

func guarantorOf(c *claim) string {
	if ageOn(c.Patient.BirthDate, c.serviceDate()) < 18 {
		return c.PatientFacts.Guarantor
	}
	return ""
}

func (e *engine) patientCredit(c *claim, owes Cents, kind, why string) {
	over := c.patientPaid - c.patientBack - owes
	if over <= 0 {
		return
	}
	since := ""
	for _, p := range e.in.PatientPayments {
		if p.ClaimID == c.ClaimID {
			since = max(since, p.Date)
		}
	}
	e.credit(c, "patient", kind, why, since, over, nil)
}
