package look

import (
	"cmp"
	"time"
)

// Reason is one of the codes with which payers say no, in plain words.
type Reason struct {
	Why string // completes "The payer said: "
	Do  string
	Fix bool // the agency itself can put it right or argue it
}

// Reasons are the claim adjustment reason codes (CARC) that ambulance claims are refused
// with. A code that is not here is shown by its number.
var Reasons = map[string]Reason{
	"4":   {"The modifier does not fit", "Correct the modifier and send the claim again", true},
	"11":  {"The diagnosis does not fit the ride", "Have the diagnosis checked against the chart, and correct it", true},
	"15":  {"The approval number is missing or wrong", "Put the right approval number on the claim", true},
	"16":  {"Something is missing on the claim", "Add what the remark codes name, and send it again", true},
	"18":  {"It was sent twice", "Look for the answer to the first claim. Sending it again does not help", false},
	"22":  {"Another insurer has to pay first", "Bill the other insurer first, then this one with its answer", true},
	"26":  {"The insurance began after the ride", "Look for the insurance the patient had that day", true},
	"27":  {"The insurance had ended before the ride", "Look for the insurance the patient had that day", true},
	"29":  {"It was sent too late", "Nothing, unless there is proof that it was sent in time", false},
	"31":  {"The patient is not known there", "Check the name, birth date and member number, and send it again", true},
	"49":  {"It counts as a routine service", "Appeal with the patient report", true},
	"50":  {"It does not count as medically necessary", "Appeal with the patient report and the physician's certification", true},
	"96":  {"It is not covered", "Read the remark codes. The patient may owe it", true},
	"97":  {"It is part of another payment", "Check whether a hospital stay covers the ride. Then the hospital owes it", true},
	"109": {"Another insurer or contractor is responsible", "Send it to the one named, often a Medicare Advantage plan", true},
	"129": {"The first insurer's answer is missing or wrong", "Send it again with the first insurer's answer", true},
	"140": {"Name and member number do not belong together", "Correct them from the insurance card", true},
	"146": {"The diagnosis code was not valid", "Correct the diagnosis code", true},
	"150": {"The level of care is not supported", "Appeal with the patient report", true},
	"151": {"It was billed too often", "Appeal with the patient reports of that day", true},
	"177": {"The patient did not qualify that day", "Look for the insurance the patient had that day", true},
	"181": {"The procedure code was not valid that day", "Correct the code", true},
	"182": {"The modifier was not valid that day", "Correct the modifier", true},
	"197": {"No approval was asked for", "Appeal. Emergencies need none. For planned rides ask for one after the fact, where the plan allows it", true},
	"198": {"More was billed than approved", "Ask for the approval to be changed", true},
	"200": {"The insurance had a gap that day", "Look for the insurance the patient had that day", true},
	"204": {"The plan does not cover it", "The patient may owe it. Ask about another insurance", true},
	"206": {"The provider number is missing", "Correct the provider number", true},
	"208": {"The provider number does not match", "Correct the provider number, or the enrollment", true},
	"226": {"Papers the payer asked the agency for did not come", "Send the papers", true},
	"227": {"The patient did not answer the payer's questions", "Call the patient. Often it is about other insurance or an accident", true},
	"234": {"It is not paid by itself", "Read the remark codes", true},
	"252": {"The payer wants papers", "Send the patient report, and the certification if the ride was planned", true},
	"B7":  {"The agency was not enrolled that day", "Check the enrollment dates with the payer", true},
	"B9":  {"The patient was in hospice", "Bill the hospice, or appeal when the ride had nothing to do with the illness", true},
	"B15": {"Another service has to be paid first", "Read the remark codes", true},
}

// plain reductions are what a contract or a law takes off. They are no refusal.
var plain = map[string]bool{"45": true, "253": true, "131": true, "161": true, "237": true, "94": true, "24": true, "23": true, "223": true, "P12": true, "": true}

// share is what the insurance leaves to the patient or to a second insurer.
func share(code string) bool { return code == "1" || code == "2" || code == "3" || code == "66" }

func reason(code string) Reason {
	r, ok := Reasons[code]
	if !ok {
		return Reason{"Reason code " + cmp.Or(code, "none given"), "Look the code up on the payer's notice", true}
	}
	return r
}

func plus(day string, years, days int) string {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return ""
	}
	n := t.AddDate(years, 0, 0)
	if n.Day() != t.Day() { // a ride on February 29 is due by February 28
		n = n.AddDate(0, 0, -n.Day())
	}
	return n.AddDate(0, 0, days).Format(time.DateOnly)
}

// medicaidAfter is the last day to send Texas Medicaid a claim another insurer has answered.
func medicaidAfter(ride, answer string) string {
	a, b := plus(answer, 0, medicaidDays), plus(ride, 0, medicaidOuter)
	if b != "" && b < a {
		return b
	}
	return a
}

func between(a, b string) int {
	x, err1 := time.Parse(time.DateOnly, a)
	y, err2 := time.Parse(time.DateOnly, b)
	if err1 != nil || err2 != nil {
		return 0
	}
	return int(y.Sub(x).Hours() / 24)
}

// The last days that are the same for everybody. All others stand in a contract or in the
// plan's handbook, and are left open. A last day on a weekend may move to Monday; that is
// not used here, so a day is never shown too late.
const (
	medicareYears  = 1   // to send a claim: 42 CFR 424.44(a)
	medicareAppeal = 125 // 120 days, and 5 for the mail: 42 CFR 405.942(a)
	medicaidDays   = 95  // to send a claim, from the ride or from the other insurer's answer: TMPPM 6.1.4
	medicaidOuter  = 365 // from the ride, whoever answered before: 1 TAC 354.1003
	medicaidAppeal = 120 // from the notice: TMPPM 7.1
)
