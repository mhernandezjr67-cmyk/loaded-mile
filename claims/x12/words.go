package x12

import "strings"

// What a refusal means and what to do about it, in plain words. The meanings follow
// X12's public list of claim status codes (list 508), reworded. {whose} becomes the
// person or place the payer names beside the code.
type word struct{ said, next string }

const (
	askCoverage = "Ask the payer for the patient's coverage and correct the trip record from its answer."
	askPayer    = "Call the payer with the claim's number."
	fixRecord   = "Correct it in the trip record."
	enrollment  = "Check the agency's enrollment with this payer and with Office Ally."
	otherAnswer = "Compare the claim with the first payer's statement, and enter its answer again."
	coding      = "Look at the chart and correct the code."
)

var words = map[string]word{
	"1": {"the payment statement tells more", ""}, "3": {"it was decided and waits for the next payment run", ""}, "19": {"it was received", ""}, "20": {"it was accepted for processing", ""},
	"21": {"something is missing or not valid", ""}, "24": {"{who} is not approved to send claims electronically", enrollment}, "25": {"{who} is not approved", enrollment}, "26": {"{who} was not found", askCoverage},
	"27": {"the policy was cancelled", askCoverage}, "29": {"the policy holder and the policy number do not belong together", askCoverage}, "30": {"the policy holder and the member number do not belong together", askCoverage},
	"31": {"the name is not the one on the policy", askCoverage}, "32": {"the policy was not found", askCoverage}, "33": {"the member was not found", askCoverage}, "34": {"nobody of that name has a policy", askCoverage},
	"35": {"the claim was not found", ""}, "41": {"the payer handles it by hand", ""}, "42": {"it waits for other charges", ""}, "46": {"it is under review", ""}, "51": {"the payer looks into an accident at work", askPayer},
	"52": {"the payer looks for other insurance", askPayer}, "53": {"the payer looks for the right member or group number", askCoverage}, "54": {"it repeats a claim already processed", "Look for the first claim's payment before sending anything again."},
	"65": {"it was paid", ""}, "78": {"it repeats a claim that is still waiting", "Wait for the first one's answer."}, "84": {"the ride was not authorized", "Get the authorization, or show that none is needed."}, "85": {"{who} does not pay first", askCoverage},
	"88": {"{who} had no coverage on that day", askCoverage}, "90": {"{who} had no medical coverage on that day", askCoverage}, "91": {"{who} was not covered or not approved on that day", askCoverage}, "95": {"the payer asked for more and got nothing", askPayer},
	"96": {"there is no agreement with {who}", enrollment}, "97": {"the patient's coverage was not found", askCoverage}, "107": {"the contract decided it", ""}, "109": {"{who} is not eligible", askCoverage}, "114": {"another payer should have it", askCoverage},
	"116": {"it went to the wrong payer", askCoverage}, "117": {"it lacks the mark that a signature is on file", fixRecord}, "121": {"it has more lines than the payer takes", ""}, "123": {"the payer wants more information", askPayer},
	"124": {"{whose} name, address, phone or number is missing", fixRecord}, "125": {"{whose} name is wrong", ""}, "126": {"{whose} address is wrong", fixRecord}, "127": {"{whose} phone number is wrong", fixRecord}, "128": {"{whose} tax number is wrong", enrollment},
	"132": {"{whose} Medicaid number is wrong", enrollment}, "135": {"{whose} number with this payer is wrong", enrollment}, "145": {"{whose} specialty (taxonomy) code is wrong", "Use the code the agency is enrolled with."}, "153": {"{whose} number is wrong", ""},
	"156": {"the relation of the patient to the policy holder is wrong", askCoverage}, "157": {"{whose} sex does not match", askCoverage}, "158": {"{whose} birth date does not match", askCoverage}, "159": {"{whose} date of death is wrong", fixRecord},
	"163": {"{whose} policy or group number is wrong", askCoverage}, "164": {"{whose} member number is wrong", askCoverage}, "166": {"{whose} employer is wrong or missing", fixRecord}, "171": {"it lacks what other insurance the patient has", askCoverage},
	"178": {"the total charge is wrong", ""}, "183": {"the amount another payer paid is wrong", otherAnswer}, "187": {"the date of the ride is wrong", fixRecord}, "188": {"the dates of the statement are wrong", ""},
	"228": {"the type of bill is wrong", ""}, "229": {"where the patient came from (point of origin) is wrong", ""}, "231": {"the type of the visit is wrong", ""}, "234": {"the patient's status at the end is wrong", ""},
	"247": {"something on a line is wrong", ""}, "249": {"the place of service is wrong", ""}, "252": {"the authorization number is wrong", "Compare it with the payer's approval letter."}, "254": {"the main diagnosis code is wrong", coding}, "255": {"a diagnosis code is wrong", coding},
	"258": {"the days or units are wrong", ""}, "266": {"where the ride began or ended is wrong", fixRecord}, "273": {"the patient's weight is wrong", fixRecord}, "286": {"another payer's statement is missing or does not fit", otherAnswer}, "287": {"the payer wants to know why the ride was needed", "Send the run report."},
	"294": {"the payer wants papers with it", "Send the run report."}, "297": {"the payer wants the run report", "Send it."}, "337": {"what the claim says about the ambulance ride is missing or wrong", "Check the miles, the reason for the ride and the patient's condition."},
	"400": {"the amounts do not add up", otherAnswer}, "402": {"an amount must be more than zero", ""}, "453": {"a modifier is wrong", "Check where the ride began and ended."}, "454": {"the service code is wrong", "Check the level of care."}, "455": {"the revenue code is wrong", ""},
	"460": {"a condition code is wrong", ""}, "464": {"the payer's number for the claim is wrong", "Take it from the newest payment statement."}, "476": {"the units are wrong", "Check the miles."}, "480": {"the kind of insurance (claim filing code) is wrong", "Ask Office Ally or the plan for the right code."},
	"481": {"the format is wrong", ""}, "484": {"the payer's system was down", "Send it again tomorrow."}, "487": {"the claim was not found", ""}, "488": {"the diagnosis does not support the service", coding}, "496": {"the sender is not approved for {who}", "Finish the payer's electronic claims enrollment with Office Ally."},
	"500": {"{whose} ZIP code is wrong", fixRecord}, "501": {"{whose} state is wrong", fixRecord}, "502": {"{whose} city is wrong", fixRecord}, "503": {"{whose} street address is wrong", fixRecord}, "504": {"{whose} last name does not match", askCoverage}, "505": {"{whose} first name does not match", askCoverage},
	"507": {"the service code is wrong", "Check the level of care."}, "509": {"the code for how the injury happened is wrong", coding}, "510": {"a date lies in the future", fixRecord}, "511": {"it has a character the payer cannot read", ""}, "512": {"something is too long or too short", ""},
	"516": {"the date of another payer's answer is wrong", otherAnswer}, "519": {"an adjustment amount of another payer is wrong", otherAnswer}, "521": {"a reason code of another payer is wrong", otherAnswer}, "535": {"the claim frequency code is wrong", ""},
	"562": {"{whose} NPI is wrong", enrollment}, "578": {"the reason why Medicare pays second is wrong", askCoverage}, "583": {"the charge on a line is wrong", ""}, "643": {"what another payer paid on a line is wrong", otherAnswer}, "672": {"another payer's amounts do not add up", otherAnswer},
	"684": {"the file has a mistake in its form", ""}, "693": {"an amount is below zero", ""}, "694": {"an amount may not be zero", ""}, "697": {"an amount has too many decimals", ""}, "704": {"the claim note is wrong", ""},
	"718": {"it came after the filing deadline", "Look for proof that it was filed in time."}, "719": {"an occurrence code is wrong", ""}, "725": {"a value code is wrong", ""}, "727": {"the date of the accident is wrong", fixRecord}, "732": {"it goes against the payer's billing rules", askPayer},
	"740": {"the drop-off place is wrong", fixRecord}, "743": {"{whose} enrollment is missing or has ended", enrollment}, "746": {"the same file came twice", "Look for the first one's answer."}, "750": {"the state of the car accident is wrong", fixRecord}, "751": {"the state of the pickup is wrong", fixRecord}, "752": {"the state of the drop-off is wrong", fixRecord},
	"766": {"the patient is behind with the premium", askPayer}, "768": {"the ride lies outside the days the accident insurance covers", askPayer}, "770": {"the payer already has it from Medicare", "Wait for its answer. Do not send it again."}, "771": {"it came too early, because Medicare passes it on by itself", "Wait for the answer to the one Medicare passed on."},
	"772": {"the diagnosis code is not exact enough", coding}, "786": {"car insurance has to pay first", askCoverage},
}

// who is meant, and whose detail, by the code beside the status code.
var parties = map[string][2]string{
	"IL": {"the policy holder", "the policy holder's"}, "QC": {"the patient", "the patient's"}, "PR": {"the payer", "the payer's"}, "85": {"the agency", "the agency's"}, "87": {"the pay-to address", "the pay-to address's"},
	"41": {"the sender", "the sender's"}, "40": {"the receiver", "the receiver's"}, "AY": {"the clearinghouse", "the clearinghouse's"}, "77": {"the hospital", "the hospital's"}, "71": {"the attending physician", "the attending physician's"},
	"PW": {"the pickup", "the pickup's"}, "45": {"the drop-off", "the drop-off's"}, "GB": {"the other policy holder", "the other policy holder's"},
}

// plain puts the codes of a reply into a sentence, and says what to do next.
func plain(cs []StatusCode) string {
	said, next := []string{}, ""
	for _, c := range cs {
		m, known := words[c.Code]
		if !known {
			continue
		}
		who := parties[c.Entity]
		if who[0] == "" {
			who = [2]string{"somebody", "a"}
		}
		s := strings.NewReplacer("{whose}", who[1], "{who}", who[0]).Replace(m.said)
		if !strings.Contains(strings.Join(said, "|")+"|", s+"|") {
			said = append(said, s)
		}
		if next == "" && refusal(c.Category) {
			next = m.next
			switch {
			case c.Entity == "71" && next != "":
				next = "Check the physician's name and NPI."
			case c.Entity == "85" && next == fixRecord:
				next = "Correct it in the agency's record."
			case c.Entity == "85" && next == askCoverage:
				next = enrollment
			}
		}
	}
	if len(said) == 0 {
		return "Status " + codeList(cs) + "."
	}
	out := "The reply says " + strings.Join(said, " and ") + " (" + codeList(cs) + ")."
	if next != "" {
		out += " " + next
	}
	return out
}

func refusal(category string) bool { return categoryStatus[category] == Rejected }
