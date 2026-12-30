package rules

import (
	"sort"
	"time"
)

// Coverage types a balance can name.
const (
	CovNone       = "none"
	CovMedicare   = "medicare"
	CovAdvantage  = "medicare_advantage"
	CovMedicaid   = "medicaid"
	CovCommercial = "commercial"
	CovWorkers    = "workers_comp"
	CovVA         = "va"
	CovOther      = "other"
)

// Claim statuses.
const (
	ClaimNone    = "none" // no payer, so no claim
	ClaimPending = "pending"
	ClaimPaid    = "paid"
	ClaimDenied  = "denied"
)

// Denial reasons.
const (
	DenyNotCovered   = "not_covered" // the plan never covers it
	DenyNotNecessary = "not_medically_necessary"
	DenyProvider     = "provider_error"    // late or incomplete claim: our mistake
	DenyInactive     = "coverage_inactive" // no coverage on the trip date
	DenyOther        = "other"
)

// What to do with the balance.
const (
	Bill      = "bill"        // the patient may be billed BillableCents
	Hold      = "hold"        // a payer has not answered yet
	DoNotBill = "do_not_bill" // the law says the patient owes nothing
	Review    = "review"      // a person must look before anyone is billed
)

// Facts is all the engine needs to know about a trip.
type Facts struct {
	Today, DateOfService, DateOfBirth, FirstBilledOn time.Time
	ServiceState                                     string // two letters
	Air                                              bool
	Emergency                                        bool

	Coverage        string
	ClaimStatus     string
	DenialReason    string
	QMB             bool  // Qualified Medicare Beneficiary
	AlsoMedicaid    bool  // has Medicaid behind another payer
	StateRegulated  *bool // nil means nobody knows
	InNetwork       *bool
	NoticeSigned    bool // Medicare's advance notice (ABN) or Medicaid's acknowledgment
	CompFinalDenial bool // finally adjudicated not a work injury

	ChargeCents, InsurancePaidCents, AdjustmentCents int64
	DeductibleCents, CoinsuranceCents, CopayCents    int64
	PatientResponsibilityCents                       int64

	HasGuardian bool // a parent or legal guardian is named
}

// Decision is the engine's answer. Why holds keys into Laws; Notes are plain words for staff.
type Decision struct {
	Action        string   `json:"action"`
	BillableCents int64    `json:"billable_cents"`
	BillTo        string   `json:"bill_to"` // patient or guardian
	Why           []string `json:"why"`
	Notes         []string `json:"notes"`
}

// TimelyDeadline is the first day of the 11th month after the trip.
func TimelyDeadline(dos time.Time) time.Time {
	return time.Date(dos.Year(), dos.Month()+11, 1, 0, 0, 0, 0, time.UTC)
}

// AgeOn gives whole years.
func AgeOn(dob, on time.Time) int {
	a := on.Year() - dob.Year()
	if on.Month() < dob.Month() || on.Month() == dob.Month() && on.Day() < dob.Day() {
		a--
	}
	return a
}

var (
	txGroundFrom = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	txGroundEnd  = time.Date(2027, 9, 1, 0, 0, 0, 0, time.UTC)
)

func yes(b *bool) bool { return b != nil && *b }
func no(b *bool) bool  { return b != nil && !*b }

// Decide applies the law to one trip. When facts are missing it takes the
// reading that protects the patient, or asks for a person.
func Decide(f Facts) Decision {
	d := Decision{Action: Bill, BillTo: "patient"}
	why := func(k string) { d.Why = append(d.Why, k) }
	note := func(s string) { d.Notes = append(d.Notes, s) }
	stop := func(action, law, n string) Decision {
		d.Action, d.BillableCents = action, 0
		if law != "" {
			why(law)
		}
		note(n)
		return finish(d)
	}

	share := f.DeductibleCents + f.CoinsuranceCents + f.CopayCents
	open := max(0, f.ChargeCents-f.InsurancePaidCents-f.AdjustmentCents)
	owed := min(f.PatientResponsibilityCents, open)
	capTo := func(law string) {
		why(law)
		if owed > share {
			note("Lowered to the patient's cost share. The rest may not be billed.")
			owed = share
		}
	}

	// Medicaid protects the patient whatever the claim status is.
	if f.Coverage == CovMedicaid || f.AlsoMedicaid {
		if f.ClaimStatus == ClaimPending {
			return stop(Hold, "medicaid_full", "Medicaid has not answered yet.")
		}
		if f.ClaimStatus == ClaimDenied && f.DenialReason == DenyInactive && f.Coverage == CovMedicaid {
			// Fall through: the person had no Medicaid that day.
		} else if f.ClaimStatus == ClaimDenied && f.DenialReason == DenyNotCovered && f.NoticeSigned {
			return stop(Review, "medicaid_full", "Medicaid does not cover this trip and the patient signed for it. Check the form before billing.")
		} else {
			return stop(DoNotBill, "medicaid_full", "The patient has Medicaid.")
		}
	}

	if f.Coverage != CovNone && f.ClaimStatus == ClaimPending {
		return stop(Hold, "", "The payer has not answered yet.")
	}
	if f.Coverage != CovNone && f.ClaimStatus == ClaimNone {
		return stop(Hold, "", "The patient has coverage but no claim answer is on file.")
	}

	switch f.Coverage {
	case CovMedicare, CovAdvantage:
		if f.QMB && !(f.ClaimStatus == ClaimDenied && f.DenialReason == DenyInactive) {
			return stop(DoNotBill, "qmb", "The patient is in the Qualified Medicare Beneficiary group.")
		}
		law := "medicare_assignment"
		if f.Coverage == CovAdvantage {
			law = "medicare_advantage"
		}
		switch {
		case f.ClaimStatus == ClaimPaid:
			capTo(law)
		case f.DenialReason == DenyNotNecessary && !f.NoticeSigned:
			return stop(DoNotBill, "medicare_notice", "Medicare found the trip not necessary and the patient got no written notice first.")
		case f.DenialReason == DenyNotNecessary:
			return stop(Review, "medicare_notice", "There is a signed notice. Check that it is valid; one signed in an emergency usually is not.")
		case f.DenialReason == DenyInactive, f.DenialReason == DenyNotCovered:
			owed = open
			note("Medicare does not cover this trip, so the patient may be billed.")
		default:
			return stop(Review, law, "Medicare denied the claim. Fix or appeal it before billing the patient.")
		}
	case CovWorkers:
		if !f.CompFinalDenial {
			return stop(DoNotBill, "workers_comp", "This is a work injury claim with no final ruling against it.")
		}
		why("workers_comp")
		owed = open
	case CovVA:
		if f.ClaimStatus == ClaimPaid {
			return stop(DoNotBill, "va_full", "The VA paid, which settles the bill.")
		}
		return stop(Review, "va_full", "The VA denied the claim. Check for other coverage and appeal rights first.")
	case CovCommercial, CovOther:
		if f.ClaimStatus == ClaimDenied {
			switch f.DenialReason {
			case DenyInactive, DenyNotCovered:
				owed = open
			default:
				return stop(Review, "", "The plan denied the claim. Fix or appeal it before billing the patient.")
			}
			break
		}
		switch {
		case yes(f.InNetwork):
			if owed > share {
				owed = share
				note("In network: lowered to the patient's cost share.")
			}
		case f.Air:
			capTo("nsa_air")
		case no(f.StateRegulated) && no(f.InNetwork):
			note("Out of network, and the plan is not regulated by the state. No cap applies to a ground trip.")
		case f.ServiceState != "TX" && f.ServiceState != "":
			return stop(Review, "", "Out of network in "+f.ServiceState+". Only Texas ground ambulance rules are built in.")
		case !f.DateOfService.Before(txGroundEnd):
			return stop(Review, "tx_ground", "The Texas cap was set to end 2027-09-01. Check whether it was renewed.")
		case f.DateOfService.Before(txGroundFrom):
			return stop(Review, "tx_ground", "The trip is older than the Texas cap.")
		default:
			// Unknown network or plan type lands here on purpose: cap it.
			capTo("tx_ground")
		}
	case CovMedicaid, CovNone: // no coverage that day
		owed = open
	}

	if owed <= 0 {
		return stop(DoNotBill, "", "Nothing is left for the patient to pay.")
	}

	// Texas timely billing.
	if f.ServiceState == "TX" {
		first := f.FirstBilledOn
		if first.IsZero() {
			first = f.Today
		}
		if first.After(TimelyDeadline(f.DateOfService)) {
			return stop(Review, "tx_timely", "The first bill was due by "+TimelyDeadline(f.DateOfService).Format(time.DateOnly)+". Some or all of this may no longer be owed.")
		}
	}

	// Never bill a child.
	if AgeOn(f.DateOfBirth, f.DateOfService) < 18 {
		if !f.HasGuardian {
			return stop(Review, "child", "The patient was under 18 and no parent or guardian is named.")
		}
		d.BillTo = "guardian"
		why("child")
	}
	d.BillableCents = owed
	return finish(d)
}

func finish(d Decision) Decision {
	sort.Strings(d.Why)
	if d.Why == nil {
		d.Why = []string{}
	}
	if d.Notes == nil {
		d.Notes = []string{}
	}
	return d
}

// Federal poverty guideline for the 48 states, 2026, in cents.
// https://aspe.hhs.gov/topics/poverty-economic-mobility/poverty-guidelines
const (
	PovertyYear       = 2026
	povertyFirstCents = 15_960_00
	povertyEachCents  = 5_680_00
)

// PovertyPercent compares a household's yearly income with the guideline.
func PovertyPercent(household int, yearlyIncomeCents int64) int64 {
	line := int64(povertyFirstCents) + int64(max(household, 1)-1)*povertyEachCents
	return yearlyIncomeCents * 100 / line
}

// SuggestDiscount is only a suggestion. A person makes the decision.
func SuggestDiscount(household int, yearlyIncomeCents int64) int {
	switch p := PovertyPercent(household, yearlyIncomeCents); {
	case p <= 200:
		return 100
	case p <= 300:
		return 50
	}
	return 0
}
