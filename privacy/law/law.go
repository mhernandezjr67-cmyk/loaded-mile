// Package law holds the days and lists the privacy rules set, each with where it is
// written and whether it was read there. Nothing in it touches a database or a clock.
package law

import (
	"fmt"
	"time"
)

// Source is one rule in the words a person can check.
type Source struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
	Says  string `json:"says"`
	Read  string `json:"read"` // where it was read, or that it was not
}

const (
	cfr   = "https://www.ecfr.gov/current/title-45/section-"
	there = "The rule's text at law.cornell.edu, December 2026"
	other = "Not in the rule itself: postedfees.com, which quotes the Federal Register page by page, December 2026. Have a lawyer hold it against the Federal Register"
	never = "Not read. From general knowledge, on the careful side"
)

// Sources lists every rule this program uses.
var Sources = []Source{
	{"access-30", "45 CFR 164.524(b)(2), until July 18, 2027", cfr + "164.524", "Answer a request for a copy within 30 days. Once, up to 30 days more, if the person is told why and until when within the first 30.", there},
	{"access-15", "45 CFR 164.524(b)(2) as changed by 91 FR 74965", "https://www.federalregister.gov/documents/2026/11/19/2026-23429/hipaa-privacy-rule-changes-to-support-coordinated-care-and-individual-engagement-and-reduce", "From July 19, 2027: as soon as practicable, and within 15 calendar days. Once, up to 30 days more. Checking who someone is does not stop the clock. A shorter state deadline counts.", other},
	{"access-texas", "Texas Health and Safety Code 181.102", "https://statutes.capitol.texas.gov/Docs/HS/htm/HS.181.htm", "A provider whose system can do it gives the electronic record by the 15th business day after a written request.", "The sentence, as quoted in Texas bills of 2025 at capitol.texas.gov. The chapter itself did not open"},
	{"access-deny", "45 CFR 164.524(a)(2), (a)(3), (d)", cfr + "164.524", "The few reasons a copy may be refused, which of them another professional has to review, and what the letter has to say.", there},
	{"access-fee", "45 CFR 164.524(c)(4)", cfr + "164.524", "Only copying labor, supplies, postage, and a summary the person agreed to. Never searching or retrieving.", there},
	{"access-free", "45 CFR 164.524(c)(4)(ii) as changed by 91 FR 74966", "https://www.federalregister.gov/documents/2026/11/19/2026-23429/hipaa-privacy-rule-changes-to-support-coordinated-care-and-individual-engagement-and-reduce", "From July 19, 2027: looking at the record, and getting it through a portal or an app, is free. Fees are posted (164.525).", other},
	{"direct", "45 CFR 164.524(c)(3)(ii), and (d) as changed", cfr + "164.524", "A patient may have a copy sent to someone else: in writing, signed, naming who and where. From July 19, 2027, for electronic copies from an electronic record; anything else needs an authorization.", there + ". The change: " + other},
	{"amend-60", "45 CFR 164.526(b)(2)", cfr + "164.526", "Answer a request to correct a record within 60 days. Once, up to 30 days more, if told why and until when within the first 60.", there},
	{"amend-deny", "45 CFR 164.526(a)(2), (d)", cfr + "164.526", "A correction may be refused for four reasons. The person may disagree in writing, and that goes out with the record from then on.", there},
	{"amend-tell", "45 CFR 164.526(c)(3)", cfr + "164.526", "A correction that was made is given to those the person names, and those who rely on the old one.", there},
	{"list-60", "45 CFR 164.528(c)(1)", cfr + "164.528", "Give the list of who got the record within 60 days. Once, up to 30 days more, if told why and until when within the first 60.", "The rule's text at ecfr.io, December 2026"},
	{"list-what", "45 CFR 164.528(a), (b)", cfr + "164.528", "Six years back, without treatment, payment, operations and a few others. Each line: the day, to whom, what, and why.", "The rule's text at ecfr.io, December 2026"},
	{"list-free", "45 CFR 164.528(c)(2)", cfr + "164.528", "The first list in 12 months is free. A fee for another only if the person was told first and could change their mind.", "The rule's text at ecfr.io, December 2026"},
	{"list-pause", "45 CFR 164.528(a)(2)", cfr + "164.528", "Police or an oversight agency may ask that a line be left out for a time: in writing for as long as they say, by word for 30 days.", "The rule's text at ecfr.io, December 2026"},
	{"limit", "45 CFR 164.522(a)", cfr + "164.522", "Limits may be asked for. One must be agreed to: not telling a health plan about something paid in full by someone else. That one ends only when the patient says so.", there},
	{"reach", "45 CFR 164.522(b)", cfr + "164.522", "A reasonable request to be reached another way or at another address is granted, and nobody may ask why.", there},
	{"breach-people", "45 CFR 164.404", cfr + "164.404", "Tell each person without unreasonable delay, and within 60 calendar days after it was found. Five things have to be in the letter.", there},
	{"breach-agency", "45 CFR 164.410", cfr + "164.410", "A billing company tells the agency without unreasonable delay, and within 60 calendar days. The contract may say sooner.", there},
	{"breach-hhs", "45 CFR 164.408", cfr + "164.408", "500 people or more: tell the Secretary at the same time as the people. Fewer: within 60 days after the end of the calendar year.", there},
	{"breach-media", "45 CFR 164.406", cfr + "164.406", "More than 500 people of one state: tell that state's prominent media, within the same 60 days.", never},
	{"breach-what", "45 CFR 164.402", cfr + "164.402", "Any use or sending that is not allowed counts as a breach, unless one of three exceptions fits or a written look at four things shows a low chance that the information was compromised.", never},
	{"breach-wait", "45 CFR 164.412", cfr + "164.412", "Police may ask to wait: in writing for as long as they say, by word for 30 days.", never},
	{"breach-proof", "45 CFR 164.414(b)", cfr + "164.414", "Whoever decides that nobody has to be told must be able to prove why.", never},
	{"texas-people", "Texas Business and Commerce Code 521.053(b)", "https://statutes.capitol.texas.gov/Docs/BC/htm/BC.521.htm", "Computerized records: tell each person without unreasonable delay, and within 60 days after deciding that it was a breach.", "The section's text at texas.public.law, December 2026"},
	{"texas-owner", "Texas Business and Commerce Code 521.053(c)", "https://statutes.capitol.texas.gov/Docs/BC/htm/BC.521.htm", "Whoever holds computerized records for someone else tells the owner immediately.", "The section's text at texas.public.law, December 2026"},
	{"texas-ag", "Texas Business and Commerce Code 521.053(i)", "https://statutes.capitol.texas.gov/Docs/BC/htm/BC.521.htm", "250 Texans or more: tell the attorney general on the form on their site, as soon as practicable and within 30 days after deciding.", "The section's text at texas.public.law, December 2026"},
	{"texas-bureaus", "Texas Business and Commerce Code 521.053(h)", "https://statutes.capitol.texas.gov/Docs/BC/htm/BC.521.htm", "More than 10,000 people at once: also tell the nationwide credit bureaus, without unreasonable delay.", "The section's text at texas.public.law, December 2026"},
	{"keep-6", "45 CFR 164.530(j)", cfr + "164.530", "Privacy papers, such as requests, answers and breach decisions, are kept six years.", "Named in 164.524(e), 164.526(f), 164.528(d). The six years themselves: " + never},
	{"keep-7", "42 CFR 424.516(f)(1)", "https://www.ecfr.gov/current/title-42/section-424.516", "Medicare orders and certifications are kept 7 years from the date of service.", "Quoted from the rule by the compliance part of this program"},
	{"keep-back", "42 CFR 401.305(f)", "https://www.ecfr.gov/current/title-42/section-401.305", "An overpayment has to be returned when found within 6 years after it was received, so the papers are needed that long.", "Quoted from the rule by the compliance part of this program"},
	{"keep-suit", "31 U.S.C. 3731(b)", "https://www.law.cornell.edu/uscode/text/31/3731", "A false claims case can be brought up to 10 years after the claim. No duty to keep papers, but a reason to.", never},
	{"keep-plan", "42 CFR 422.504(d)", "https://www.ecfr.gov/current/title-42/section-422.504", "Medicare Advantage plans keep records 10 years, and pass that on in their contracts.", never},
}

// Rule finds a source.
func Rule(id string) Source {
	for _, s := range Sources {
		if s.ID == id {
			return s
		}
	}
	return Source{ID: id}
}

// NewAccess is the first day the changed rule on copies counts (45 CFR 160.105, 91 FR 74848).
const NewAccess = "2027-07-19"

const form = "2006-01-02"

// Parse checks a day. A day no calendar has, or far outside anyone's life, is a mistake.
func Parse(day string) (time.Time, error) {
	t, err := time.Parse(form, day)
	if err != nil || t.Year() < 1880 || t.Year() > 2200 {
		return t, fmt.Errorf("%q is not a day like 2026-12-31", day)
	}
	return t, nil
}

// Add counts calendar days. The day itself is day zero.
func Add(day string, n int) string {
	t, err := time.Parse(form, day)
	if err != nil {
		panic("law.Add: " + err.Error()) // days are checked at the door
	}
	return t.AddDate(0, 0, n).Format(form)
}

// AddYears counts years. February 29 becomes March 1, so nothing ends a day early.
func AddYears(day string, n int) string {
	t, err := time.Parse(form, day)
	if err != nil {
		panic("law.AddYears: " + err.Error())
	}
	return t.AddDate(n, 0, 0).Format(form)
}

// AddWork counts Mondays to Fridays. Holidays are not left out, because the law does not
// say which ones count. That makes the day early, never late.
func AddWork(day string, n int) string {
	t, err := time.Parse(form, day)
	if err != nil {
		panic("law.AddWork: " + err.Error())
	}
	for n > 0 {
		t = t.AddDate(0, 0, 1)
		if d := t.Weekday(); d != time.Saturday && d != time.Sunday {
			n--
		}
	}
	return t.Format(form)
}

// Between counts the days from a to b.
func Between(a, b string) int {
	x, _ := time.Parse(form, a)
	y, _ := time.Parse(form, b)
	return int(y.Sub(x).Hours() / 24)
}

// Clock is one deadline for an answer.
type Clock struct {
	On     string // the last day
	More   string // the last day if more time is taken, or empty when that is not possible
	Source string
	Work   bool // counted in business days
}

// Access gives every deadline for a copy of the record. The earliest one counts.
func Access(received, state string, written, electronic bool) []Clock {
	c := Clock{On: Add(received, 30), More: Add(received, 60), Source: "access-30"}
	if received >= NewAccess {
		c = Clock{On: Add(received, 15), More: Add(received, 45), Source: "access-15"}
	}
	out := []Clock{c}
	if state == "TX" && written && electronic {
		out = append(out, Clock{On: AddWork(received, 15), Source: "access-texas", Work: true})
	}
	return out
}

// Amend is the deadline for a correction, List for the list of who got the record.
func Amend(received string) []Clock {
	return []Clock{{On: Add(received, 60), More: Add(received, 90), Source: "amend-60"}}
}

func List(received string) []Clock {
	return []Clock{{On: Add(received, 60), More: Add(received, 90), Source: "list-60"}}
}

// AfterYear is the last day to tell the Secretary about a small breach found on a day:
// 60 days after that calendar year ends.
func AfterYear(found string) string { return Add(found[:4]+"-12-31", 60) }

// Ground is one reason to refuse.
type Ground struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Review bool   `json:"review"` // another professional has to look when the person asks
	Clinic bool   `json:"clinic"` // a licensed professional has to decide it
}

// NoCopy lists the reasons a copy may be refused (45 CFR 164.524(a)(2) and (a)(3)).
var NoCopy = []Ground{
	{"therapy_notes", "They are psychotherapy notes, kept apart from the record.", false, false},
	{"for_a_case", "The papers were made for a court case or in expectation of one.", false, false},
	{"jail", "The person is in custody, and a copy would put health, safety or order there at risk.", false, false},
	{"research", "The person agreed to wait while a study they are in goes on.", false, false},
	{"privacy_act", "A federal agency holds the record, and the Privacy Act allows the refusal.", false, false},
	{"promised", "Someone who is not a provider told it in confidence, and the copy would show who.", false, false},
	{"danger", "A licensed professional judges that it could endanger someone's life or physical safety.", true, true},
	{"other_person", "It names another person, and a licensed professional judges that it could seriously harm them.", true, true},
	{"representative", "A representative asks, and a licensed professional judges that it could seriously harm the patient or someone else.", true, true},
	{"not_held", "We do not hold it.", false, false},
}

// NoAmend lists the reasons a correction may be refused (45 CFR 164.526(a)(2)).
var NoAmend = []Ground{
	{"not_ours", "We did not write it, and whoever did can still be asked.", false, false},
	{"not_in_record", "It is not part of the record kept about the patient.", false, false},
	{"not_open", "It is something the patient may not get a copy of either.", false, false},
	{"right", "It is accurate and complete as it stands.", false, false},
}

// Basis is why a record was allowed to go out, and whether the patient's list shows it.
type Basis struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Shown bool   `json:"on_the_list"`
}

// Bases follows 45 CFR 164.528(a)(1): what it names is left out, all else is shown.
var Bases = []Basis{
	{"care_pay_run", "Treatment, payment or running the business", false},
	{"to_patient", "To the patient or their representative", false},
	{"signed", "The patient signed an authorization", false},
	{"family", "To family or others involved in the care", false},
	{"by_the_way", "Overheard or seen in passing during something allowed", false},
	{"custody", "To a jail or police holding the person, for their care or safety", false},
	{"security", "National security", false},
	{"limited", "A limited data set, under an agreement", false},
	{"law", "Another law requires it", true},
	{"public_health", "Public health", true},
	{"abuse", "Report of abuse, neglect or violence", true},
	{"oversight", "An agency that oversees health care, such as in an audit", true},
	{"court", "A court order, a subpoena or a lawsuit", true},
	{"police", "Police", true},
	{"death", "Coroner, medical examiner or funeral director", true},
	{"organs", "Organ or tissue donation", true},
	{"study", "Research without an authorization", true},
	{"threat", "To stop a serious threat", true},
	{"military", "Military, veterans or other government duties", true},
	{"work_injury", "Workers' compensation", true},
	{"mistake", "By mistake, such as to the wrong person", true},
	{"unknown", "Another part sent it and did not say why", true},
}

// Find looks something up by its ID.
func Find[T Ground | Basis](list []T, id string) (T, bool) {
	for _, x := range list {
		switch v := any(x).(type) {
		case Ground:
			if v.ID == id {
				return x, true
			}
		case Basis:
			if v.ID == id {
				return x, true
			}
		}
	}
	var none T
	return none, false
}

// Exceptions are the three things that are no breach (45 CFR 164.402).
var Exceptions = map[string]string{
	"own_staff": "Someone on our own staff opened it by mistake, in good faith and as part of their job, and it went no further.",
	"inside":    "One person allowed to see such records gave it by mistake to another who is, in the same organization, and it went no further.",
	"unread":    "Whoever got it could not reasonably have kept it, such as a letter that came back unopened.",
}

// Factors are the four things a decision that it is not a breach has to look at.
var Factors = [][2]string{
	{"what", "What kind of information it was, and how easily someone could tell whose it is"},
	{"who", "Who used it or got it"},
	{"seen", "Whether it was really taken or seen"},
	{"undone", "How far the risk was undone, such as a signed promise that it was destroyed"},
}
