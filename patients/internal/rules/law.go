// Package rules decides who may be billed for an ambulance trip, how much, and
// why. It does no input or output, so every decision can be tested alone.
//
// This is software, not legal advice. A lawyer should review it before real use.
package rules

// Law is one legal source a decision can rest on.
type Law struct {
	Key  string `json:"key"`
	Cite string `json:"cite"`
	URL  string `json:"url"`
	Says string `json:"says"`
}

// Laws lists every source the engine cites. The README repeats this list.
var Laws = map[string]Law{
	"medicaid_full": {"medicaid_full", "42 CFR 447.15; 1 TAC 354.1131",
		"https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-C/part-447/subpart-A/section-447.15",
		"A Medicaid provider accepts the program's payment as payment in full."},
	"qmb": {"qmb", "Social Security Act 1902(n)(3)(B); 42 U.S.C. 1396a(n)(3)(B)",
		"https://www.cms.gov/files/document/mln7936176-prohibition-billing-qualified-medicare-beneficiaries.pdf",
		"People in the Qualified Medicare Beneficiary group may not be billed Medicare cost sharing."},
	"medicare_assignment": {"medicare_assignment", "42 CFR 414.610(b)",
		"https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-B/part-414/subpart-H/section-414.610",
		"Ambulance suppliers take Medicare's amount as full payment. The patient owes only unmet deductible and coinsurance."},
	"medicare_advantage": {"medicare_advantage", "42 CFR 422.214",
		"https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-B/part-422/subpart-E/section-422.214",
		"An out-of-network provider takes what Original Medicare would allow as payment in full."},
	"medicare_notice": {"medicare_notice", "42 CFR 411.404; Medicare Claims Processing Manual, chapter 30",
		"https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c30.pdf",
		"For a trip Medicare finds not medically necessary, the patient owes only if told in writing beforehand."},
	"workers_comp": {"workers_comp", "Texas Labor Code 413.042",
		"https://statutes.capitol.texas.gov/Docs/LA/htm/LA.413.htm",
		"An injured worker may not be billed unless the injury is finally found not to be covered."},
	"va_full": {"va_full", "38 CFR 17.1008",
		"https://www.ecfr.gov/current/title-38/chapter-I/part-17/subject-group-ECFR8aa781583c86421/section-17.1008",
		"A VA payment for emergency care ends the veteran's liability unless it is refunded within 30 days."},
	"nsa_air": {"nsa_air", "45 CFR 149.440",
		"https://www.ecfr.gov/current/title-45/subtitle-A/subchapter-B/part-149/subpart-E/section-149.440",
		"An out-of-network air ambulance may bill an insured patient only the in-network cost share."},
	"tx_ground": {"tx_ground", "Texas Insurance Code 1271.159, 1275.054, 1301.166, 1551.231, 1575.174, 1579.112 (S.B. 2476, S.B. 916)",
		"https://capitol.texas.gov/tlodocs/88R/billtext/html/SB02476F.htm",
		"For state-regulated plans, an out-of-network ground ambulance may bill only copay, coinsurance and deductible. Covers trips from 2024-01-01 until 2027-09-01."},
	"tx_timely": {"tx_timely", "Texas Civil Practice and Remedies Code 146.002, 146.003",
		"https://statutes.capitol.texas.gov/Docs/CP/htm/CP.146.htm",
		"A bill must go out by the first day of the 11th month after the trip, or some amounts can no longer be collected."},
	"child": {"child", "Texas Family Code 151.001",
		"https://statutes.capitol.texas.gov/Docs/FA/htm/FA.151.htm",
		"A parent has the duty to support a child, including medical care."},
	"estate": {"estate", "CFPB and FTC guidance on debts of a person who has died",
		"https://www.consumerfinance.gov/ask-cfpb/am-i-responsible-for-debts-of-a-deceased-relative-en-1467/",
		"Debts are paid from the estate. Relatives usually do not owe them."},
	"bankruptcy": {"bankruptcy", "11 U.S.C. 362(a), 524(a)",
		"https://www.wawb.uscourts.gov/node/722",
		"A bankruptcy filing stops collection. A discharge ends it for that debt."},
	"hardship": {"hardship", "42 U.S.C. 1320a-7a(i)(6); OIG Advisory Opinion 12-16",
		"https://www.oig.hhs.gov/documents/advisory-opinions/652/AO-12-16.pdf",
		"Medicare cost sharing may be waived after a good-faith look at that person's finances, not as a routine."},
	"dispute": {"dispute", "Texas Finance Code 392.202; 15 U.S.C. 1692g",
		"https://statutes.capitol.texas.gov/docs/FI/htm/FI.392.htm",
		"A debt collector must look into a dispute. We apply the same pause to our own bills."},
	"refund": {"refund", "42 CFR 489.41",
		"https://www.ecfr.gov/current/title-42/chapter-IV/subchapter-G/part-489/subpart-D/section-489.41",
		"Money wrongly collected from a Medicare patient is refunded promptly, within 60 days."},
	"texts": {"texts", "47 CFR 64.1200(a)(10), (c)(1)",
		"https://www.federalregister.gov/documents/2026/10/26/2026-21821/enhancing-the-ability-of-consumers-to-control-the-robocalls",
		"A person can stop texts. Texts go out only between 8 a.m. and 9 p.m. local time."},
	"plan_terms": {"plan_terms", "12 CFR 1026.2(a)(17), 1026.18",
		"https://www.ecfr.gov/current/title-12/chapter-X/part-1026",
		"A written plan of more than four payments can call for loan-style disclosures, even with no interest."},
}
