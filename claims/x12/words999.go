package x12

import "strings"

// What a 999 finds wrong, in plain words. The codes are X12's own (IK304 and IK403).

var segmentFaults = map[string]string{
	"1": "is not known to this kind of file", "2": "does not belong here", "3": "is missing", "4": "comes up in too many groups", "5": "comes up too often", "6": "is not part of this kind of claim", "7": "stands in the wrong place", "8": "has a mistake in it",
	"I4": "may not be used", "I6": "is missing, and something else on the claim calls for it", "I7": "comes up too few times", "I8": "comes up too few times", "I9": "may not be there together with something else on the claim",
}

var elementFaults = map[string]string{
	"1": "is missing", "2": "is missing, and something beside it calls for it", "3": "has too many parts", "4": "is too short", "5": "is too long", "6": "has a character that is not allowed", "7": "has a code that is not allowed",
	"8": "has a date that is not valid", "9": "has a time that is not valid", "10": "may not be there together with something beside it", "12": "comes up too often", "13": "has too many parts",
	"I6": "has a value that this field may not have", "I9": "is missing, and something else on the claim calls for it", "I10": "may not be used", "I11": "comes up too few times", "I12": "does not follow the pattern for this field", "I13": "may not be there together with something else on the claim",
}

var loopOwner = map[string]string{
	"1000A": "the sender's", "1000B": "the receiver's", "2010AA": "the agency's", "2010AB": "the pay-to address's", "2010BA": "the policy holder's", "2010BB": "the payer's", "2010CA": "the patient's",
	"2310E": "the pickup's", "2310F": "the drop-off's", "2330A": "the other policy holder's", "2330B": "the other payer's",
}

var segmentHolds = map[string]string{
	"NM1": "name or number", "N3": "street address", "N4": "city, state or ZIP code", "PER": "contact", "DMG": "birth date or sex", "REF": "reference number", "SBR": "insurance", "PAT": "patient record", "PRV": "specialty code", "CLM": "claim's own line",
	"DTP": "date", "HI": "diagnosis or other code", "CR1": "ambulance record (miles, weight, reason)", "CRC": "patient's condition", "NTE": "note", "PWK": "paper record", "LX": "line number", "SV1": "service line", "SV2": "service line",
	"SVD": "other payer's payment", "CAS": "other payer's adjustment", "AMT": "amount", "OI": "other insurance record", "HL": "file's own order", "CL1": "visit record", "QTY": "count",
}

// Words says what is wrong with a field and where, for a person who does not read
// claim files. It leaves out the value, which may be a patient's.
func (e FieldError) Words() string {
	what := segmentHolds[e.Segment]
	switch owner := loopOwner[e.Loop]; {
	case what == "":
		what = "a part of the file"
	case owner != "":
		what = owner + " " + what
	default:
		what = "the " + what
	}
	fault := segmentFaults[e.Code]
	if e.Element != "" {
		fault = elementFaults[e.Code]
	}
	if fault == "" {
		fault = "was refused with code " + e.Code
	}
	place := e.Segment
	if e.Element != "" {
		place += " element " + strings.ReplaceAll(e.Element, ":", " part ")
	}
	if e.Loop != "" {
		place += " in loop " + e.Loop
	}
	return what + " " + fault + " (" + place + ")"
}

// faults puts the first few errors in one sentence.
func faults(list []FieldError) string {
	said := []string{}
	for _, e := range list {
		if e.Segment != "" && len(said) < 3 {
			said = append(said, e.Words())
		}
	}
	if len(said) == 0 {
		return ""
	}
	return ": " + strings.Join(said, "; ")
}
