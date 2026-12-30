package engine

import (
	"slices"
	"strings"

	"loadedmile/demo/payments/x12"
)

// Causes a denial is sorted into. Each one has a different next step.
const (
	CauseDuplicate     = "duplicate"
	CauseLate          = "filed_late"
	CauseEligibility   = "not_covered_on_date"
	CauseOtherPayer    = "another_payer_first"
	CauseMemberID      = "patient_not_identified"
	CauseAuthorization = "authorization"
	CauseNeed          = "medical_necessity"
	CauseModifier      = "modifier"
	CausePickup        = "pickup_or_dropoff_address"
	CauseDiagnosis     = "diagnosis"
	CauseRecords       = "records_requested"
	CauseLevel         = "level_or_units"
	CauseFacility      = "facility_should_pay"
	CauseNotCovered    = "service_not_covered"
	CauseOtherParty    = "accident_or_work_injury"
	CauseProvider      = "agency_enrollment"
	CauseMissingInfo   = "missing_information"
	CauseUnknown       = "needs_a_person_to_read"
)

var causeWords = map[string]string{
	CauseDuplicate:     "The payer thinks it already has this claim",
	CauseLate:          "The payer says the claim came too late",
	CauseEligibility:   "The payer says the patient was not covered that day",
	CauseOtherPayer:    "The payer says someone else pays first",
	CauseMemberID:      "The payer cannot tell who the patient is",
	CauseAuthorization: "Authorization is missing or does not match",
	CauseNeed:          "The payer questions whether an ambulance was needed",
	CauseModifier:      "The origin and destination modifier is missing or wrong",
	CausePickup:        "The pick-up or drop-off address is missing or wrong",
	CauseDiagnosis:     "The diagnosis is missing or does not fit",
	CauseRecords:       "The payer wants records",
	CauseLevel:         "The payer questions the level of service or the units",
	CauseFacility:      "The payer says a hospital or nursing facility should pay",
	CauseNotCovered:    "The plan does not cover this service",
	CauseOtherParty:    "The payer blames an accident or a work injury",
	CauseProvider:      "The agency's enrollment with this payer has a problem",
	CauseMissingInfo:   "Something on the claim is missing or wrong",
	CauseUnknown:       "The reason code is not one the engine knows",
}

// Claim adjustment reason codes, from the X12 list as reviewed 2026-12-01.
var reasonCause = map[string]string{
	"18": CauseDuplicate, "B13": CauseDuplicate,
	"29": CauseLate, "B4": CauseLate,
	"26": CauseEligibility, "27": CauseEligibility, "200": CauseEligibility,
	"22": CauseOtherPayer, "109": CauseOtherPayer, "24": CauseOtherPayer, "B11": CauseOtherPayer, "136": CauseOtherPayer,
	"31": CauseMemberID, "140": CauseMemberID,
	"197": CauseAuthorization, "198": CauseAuthorization, "39": CauseAuthorization, "243": CauseAuthorization, "288": CauseAuthorization, "296": CauseAuthorization, "15": CauseAuthorization,
	"50": CauseNeed, "272": CauseNeed, "B8": CauseNeed,
	"4": CauseModifier, "182": CauseModifier, "236": CauseModifier,
	"11": CauseDiagnosis, "146": CauseDiagnosis, "B22": CauseDiagnosis,
	"163": CauseRecords, "226": CauseRecords, "227": CauseMissingInfo, "250": CauseRecords, "251": CauseRecords, "252": CauseRecords,
	"150": CauseLevel, "151": CauseLevel, "222": CauseLevel,
	"97": CauseFacility, "190": CauseFacility, "B9": CauseFacility,
	"96": CauseNotCovered, "204": CauseNotCovered, "119": CauseNotCovered, "256": CauseNotCovered, "258": CauseNotCovered, "242": CauseNotCovered,
	"19": CauseOtherParty, "20": CauseOtherParty, "21": CauseOtherParty, "P2": CauseOtherParty, "P4": CauseOtherParty, "P8": CauseOtherParty,
	"B7": CauseProvider, "170": CauseProvider, "185": CauseProvider, "206": CauseProvider, "207": CauseProvider, "208": CauseProvider,
	"16": CauseMissingInfo, "125": CauseMissingInfo, "129": CauseMissingInfo, "181": CauseMissingInfo,
}

// Remark codes say more than a vague reason code does, so they win over 16, 96,
// 125 and the other catch-alls.
var remarkCause = map[string]string{
	"N53": CausePickup, "N756": CausePickup,
	"N822": CauseModifier, "N823": CauseModifier, "N519": CauseModifier,
	"M76":  CauseDiagnosis,
	"N382": CauseMemberID, "MA27": CauseMemberID, "MA61": CauseMemberID,
	"M127": CauseRecords, "N706": CauseRecords, "N745": CauseRecords, "N746": CauseRecords,
	"M53": CauseLevel, "N362": CauseLevel, "M22": CauseLevel,
	"MA04": CauseOtherPayer, "N4": CauseOtherPayer,
	"N157": CauseNotCovered, "N425": CauseNotCovered,
	"N30": CauseEligibility,
}

var vague = []string{"16", "96", "125", "129", "227", "A1", "252", "226"}

// contractual codes are the payer's normal price cut. Nobody owes that money.
// Everything the engine does not know stays a denial, so it cannot be written
// off quietly.
var contractual = []string{"45", "59", "144", "237", "P5", "P12", "P23", "P29"}

// Sorts of adjustment.
const (
	adjContract = iota
	adjSequester
	adjPriorPayer
	adjCostShare
	adjOverPrice // above the plan's price, and pushed onto the patient
	adjDenial
)

func sortOf(a x12.Adj) int {
	switch {
	case a.Reason == "253" && a.Group != "PR":
		return adjSequester
	case a.Reason == "23":
		return adjPriorPayer
	case a.Group == "PR" && slices.Contains([]string{"1", "2", "3"}, a.Reason):
		return adjCostShare
	case slices.Contains(contractual, a.Reason):
		if a.Group == "PR" {
			return adjOverPrice
		}
		return adjContract
	}
	return adjDenial
}

// causeOf sorts one denial by the most telling code it carries.
func causeOf(adjs []x12.Adj, remarks []string) string {
	var reason string
	var most Cents = -1
	for _, a := range adjs {
		if sortOf(a) == adjDenial && a.Amount > most {
			reason, most = a.Reason, a.Amount
		}
	}
	cause, known := reasonCause[reason]
	if !known || slices.Contains(vague, reason) {
		for _, r := range remarks {
			if c := remarkCause[r]; c != "" {
				return c
			}
		}
	}
	if !known {
		return CauseUnknown
	}
	return cause
}

// forwardedRemarks mean the payer already passed the claim to the next one.
var forwardedRemarks = []string{"MA07", "MA18", "N89"}

// qmbRemarks mean the patient may not be billed for Medicare cost sharing.
var qmbRemarks = []string{"N781", "N782", "N783"}

func hasAny(list []string, of []string) bool {
	return slices.ContainsFunc(list, func(s string) bool { return slices.Contains(of, s) })
}

func isMileage(code string) bool { return code == "A0425" || code == "A0435" || code == "A0436" }

func isMedicareKind(k string) bool { return k == Medicare || k == MedicareAdvantage }

// place reads the two-letter origin and destination modifier, such as RJ.
func place(mods []string) string {
	for _, m := range mods {
		if len(m) == 2 && strings.ContainsRune("DEGHIJNPRS", rune(m[0])) && strings.ContainsRune("DEGHIJNPRSX", rune(m[1])) {
			return m
		}
	}
	return ""
}

var placeWords = map[byte]string{
	'D': "diagnostic site", 'E': "assisted living", 'G': "hospital dialysis", 'H': "hospital", 'I': "transfer point",
	'J': "dialysis center", 'N': "nursing facility", 'P': "doctor's office", 'R': "home", 'S': "scene",
}

func placeName(code string) string {
	if len(code) == 1 && placeWords[code[0]] != "" {
		return placeWords[code[0]]
	}
	return "place " + code
}
