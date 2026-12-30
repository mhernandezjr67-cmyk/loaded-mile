package payments

// Reason codes are the national claim adjustment reason codes (CARC). A code
// that is not listed goes to a person as "unrecognized", never to a guess.
var causeOf = map[string]string{
	"16": "missing_information", "125": "missing_information", "129": "missing_information", "206": "missing_information", "207": "missing_information", "208": "missing_information",
	"163": "records_requested", "164": "records_requested", "226": "records_requested", "227": "records_requested", "250": "records_requested", "251": "records_requested", "252": "records_requested",
	"26": "eligibility", "27": "eligibility", "31": "eligibility", "32": "eligibility", "33": "eligibility", "140": "eligibility", "177": "eligibility", "200": "eligibility",
	"22": "other_payer_first",
	"19": "wrong_payer", "20": "wrong_payer", "21": "wrong_payer", "24": "wrong_payer", "109": "wrong_payer", "B9": "wrong_payer",
	"15": "authorization", "197": "authorization", "198": "authorization", "39": "authorization", "284": "authorization", "296": "authorization",
	"50": "medical_necessity", "55": "medical_necessity", "56": "medical_necessity",
	"29": "timely_filing",
	"18": "duplicate",
	"97": "bundled", "60": "bundled", "190": "bundled", "231": "bundled", "234": "bundled", "236": "bundled",
	"4": "coding", "5": "coding", "11": "coding", "146": "coding", "181": "coding", "182": "coding", "199": "coding",
	"150": "level_of_service", "186": "level_of_service",
	"117": "closest_facility",
	"96":  "not_covered", "204": "not_covered", "B1": "not_covered",
	"119": "benefit_limit", "151": "benefit_limit", "35": "benefit_limit", "149": "benefit_limit",
}

// contractual reductions follow from the contract or the law. Nobody is billed for them.
var contractualCodes = map[string]bool{"45": true, "253": true, "237": true, "223": true, "144": true, "104": true, "131": true, "59": true, "94": true, "161": true, "172": true, "245": true, "44": true}

// shareCodes are the patient's part of an allowed amount.
var shareCodes = map[string]bool{"1": true, "2": true, "3": true, "66": true}

func kindOf(a Adjustment) string {
	switch {
	case a.Reason == "23":
		return "prior_payer"
	case a.Group == "PR" && shareCodes[a.Reason]:
		return "share"
	case a.Group != "PR" && contractualCodes[a.Reason]:
		return "contractual"
	}
	return "denied"
}

func cause(a Adjustment) string {
	if a.Group == "PR" && contractualCodes[a.Reason] {
		return "balance_billing" // the payer names the patient for a reduction
	}
	if c := causeOf[a.Reason]; c != "" {
		return c
	}
	return "unrecognized"
}

// placeWords turns modifier letters into words for letters to payers.
var placeWords = map[string]string{"D": "a diagnostic site", "E": "an assisted living facility", "G": "a hospital dialysis unit", "H": "a hospital", "I": "a transfer point", "J": "a dialysis center", "N": "a nursing facility", "P": "a physician's office", "R": "the patient's home", "S": "the scene", "X": "a stop at a physician's office"}
var levelWords = map[string]string{"A0426": "ALS, non-emergency", "A0427": "ALS, emergency", "A0428": "BLS, non-emergency", "A0429": "BLS, emergency", "A0433": "ALS level 2", "A0434": "specialty care transport", "A0425": "ground mileage", "A0888": "miles past the nearest facility"}
