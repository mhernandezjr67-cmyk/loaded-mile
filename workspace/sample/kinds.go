package sample

import (
	"fmt"
	"strings"

	"loadedmile/workspace/records"
)

// When in a trip's life a problem shows up.
const (
	beforeClaim = iota
	sentBack
	answered
	quiet
	withPatient
)

// kind is one sort of problem that needs a person.
type kind struct {
	id            string
	stage         int
	from, to      int // how many days old the trip can be
	weight        int
	calls, payers []string
	before        func(*build)              // changes the records before the claim is written
	do            func(b *build, on string) // tells the rest, and leaves the item
}

// back is how many days ago the payer's answer came.
func (k *kind) back(b *build) int { return 1 + b.n%min(20, max(1, b.age-12)) }

const (
	ch10 = "https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/bp102c10.pdf"
	ch15 = "https://www.cms.gov/regulations-and-guidance/guidance/manuals/downloads/clm104c15.pdf"
	ch1  = "https://www.cms.gov/Regulations-and-Guidance/Guidance/Manuals/Downloads/clm104c01.pdf"
	mln  = "https://www.cms.gov/files/document/mln6805343-repetitive-scheduled-non-emergent-ambulance-transport-prior-authorization-model.pdf"
	tac  = "https://www.law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-354-1115"
	tacT = "https://www.law.cornell.edu/regulations/texas/1-Tex-Admin-Code-SS-354-1003"
)

func cfr(s string) string { return "https://www.ecfr.gov/current/title-42/section-" + s }

func rule(text, title, url string) records.Rule {
	return records.Rule{Text: text, Title: title, URL: url}
}

var (
	ruleSigner  = rule("The attending physician signs. If that cannot be had, a nurse, social worker, case manager or discharge planner who works for the physician or the facility and knows the patient may sign. The ambulance company may not.", "42 CFR 410.40(a)", cfr("410.40"))
	ruleRepeat  = rule("For repeating rides the attending physician must sign before the ride, and no more than 60 days before it.", "42 CFR 410.40(e)(2)", cfr("410.40"))
	ruleRSNAT   = rule("The first three round trips can be billed without prior authorization. After that, a claim without one is held for review before Medicare pays.", "CMS MLN6805343, January 2026", mln)
	rulePAN     = rule("The physician or the facility has to ask for it. The ambulance company may not. For a one-day trip the request is due by the next business day.", "1 Tex. Admin. Code 354.1115", tac)
	ruleCrew    = rule("When nobody can sign for the patient, the crew's statement needs backing from the hospital: a signed statement, or a record such as the admission sheet, obtained before the claim goes.", "42 CFR 424.36(b)(6)", cfr("424.36"))
	ruleJob     = rule("A plan from a current job pays before Medicare when the patient is 65 or older and the employer has 20 or more employees.", "42 CFR 411.172", cfr("411.172"))
	ruleLook    = rule("Look again before billing a patient who may have coverage.", "House rule", "")
	ruleRetro   = rule("When Medicaid is added later, the claim is due within 95 days of the day it was added, and never more than 365 days after the trip.", "1 Tex. Admin. Code 354.1003", tacT)
	ruleAssess  = rule("An ALS assessment counts only when the problem reported to dispatch needed an ALS crew to assess it.", "42 CFR 414.605", cfr("414.605"))
	ruleMiles   = rule("Only miles with the patient on board can be billed.", "42 CFR 414.605", cfr("414.605"))
	ruleNeed    = rule("Any other way of travelling has to be unsafe for the patient. A certification by itself does not prove it.", "42 CFR 410.40(e)", cfr("410.40"))
	ruleNearest = rule("Medicare pays the miles to the nearest facility able to give the care.", "Medicare Benefit Policy Manual, chapter 10", ch10)
	ruleTwin    = rule("Only the unit that carried the patient bills the trip. Medicare denies exact copies.", "Medicare Claims Processing Manual, chapter 1, section 120", ch1)
	ruleID      = rule("The name, birth date and number have to match what the payer has on file.", "House rule", "")
	ruleAppeal  = rule("A request for redetermination is due within 120 days of getting the notice, and the notice is presumed to take 5 days to arrive.", "42 CFR 405.942", cfr("405.942"))
	rulePlan    = rule("Each plan sets how long you have to appeal.", "The plan's contract", "")
	ruleLate    = rule("Medicare allows one calendar year from the trip, counted to the day the claim was received.", "42 CFR 424.44", cfr("424.44"))
	ruleRefund  = rule("Money Medicare or Medicaid overpaid has to go back within 60 days of finding it.", "42 CFR 401.305", cfr("401.305"))
	ruleShare   = rule("The agency's own policy decides. Lowering what a patient owes needs a look at that person's finances.", "The agency's policy", "")
	ruleOff     = rule("Only the agency may write off its money.", "The agency's policy", "")
)

func say(id, label, says, next string, wait int) records.Answer {
	return records.Answer{AnswerID: id, Label: label, Says: says, Next: next, WaitDays: wait}
}

// meets marks an answer that itself meets the deadline.
func meets(a records.Answer) records.Answer { a.MeetsDue = true; return a }

func together(label string, a records.Answer) records.Answer { a.Together = label; return a }

func ask(a records.Answer, label, typ, hint string) records.Answer {
	a.Input = &records.Input{Label: label, Type: typ, Hint: hint}
	return a
}

// item leaves something for a person.
func (b *build) item(queue, title, why string, cents int64, since, due, dueWhy string, r records.Rule, proof []records.Proof, answers ...records.Answer) {
	if b.hold.stage == beforeClaim {
		b.check("hold", title, "stop", why)
	}
	owner := ""
	if i := strings.Index("BAYCFANLMGULPRXSALTWOHRNMESLANPINCOPBLURDGOAKTIDWILKESFENJUNLRKMAGCUTSTB", b.t.AgencyID) / 3; b.n%4 != 0 {
		owner = users[i%len(users)].UserID
	}
	b.t.Items = append(b.t.Items, records.Item{ItemID: b.t.AgencyID + "-" + b.t.TripID + "-" + b.hold.id, Queue: queue, Kind: b.hold.id, Title: title, Why: why, AmountCents: cents, Since: since, Due: due, DueWhy: dueWhy, Rule: r, Proof: proof, Answers: answers, OwnerID: owner})
}

// stopped is the software's own note that it stopped, with the same proof.
func (b *build) stopped(on, why string, proof ...records.Proof) []records.Proof {
	b.did(on, "stopped", "Stopped and asked a person", why, proof...)
	return proof
}

func (b *build) planShare() int64 { plan, _ := b.expect(); return plan }

func (b *build) appealDue(on string) (due, why string, r records.Rule) {
	r = rulePlan
	if b.pay.id == "medicare" {
		r = ruleAppeal
	}
	return after(on, b.pay.appeal), b.pay.appealWhy, r
}

var kinds = []*kind{
	{id: "pcs-signer", stage: beforeClaim, from: 1, to: 12, weight: 5, calls: []string{"discharge"}, payers: []string{"medicare"},
		before: func(b *build) {
			who := strings.TrimSuffix(b.t.Chart.Crew[1], ", EMT")
			b.dropPaper("pcs")
			b.paper("pcs", "Physician certification (PCS)", "problem", b.t.DateOfService, fmt.Sprintf("Signed by %s, EMT, on %s. Employer: %s.", who, b.t.DateOfService, b.agency()))
		},
		do: func(b *build, on string) {
			who := strings.TrimSuffix(b.t.Chart.Crew[1], ", EMT")
			why := fmt.Sprintf("%s signed the certification, and %s works for the ambulance company. Medicare does not accept that.", who, who)
			pr := b.stopped(on, why, p("paper-pcs", "The certification", "Signed by "+who+", EMT"), p("paper-pcs", "Who the signer works for", "Employer: "+b.agency()))
			b.item("papers", "Certification signed by the wrong person", why, b.planShare(), on, "", "", ruleSigner, pr,
				say("ask-hospital", "Ask the hospital's case manager to sign", "Sent a blank certification to the case manager at "+b.t.Chart.From, "The software sends it today and checks each day.", 3),
				say("have-one", "A valid one is on file", "Confirmed a valid certification is on file", "The claim goes with the next batch.", 0),
				say("not-medicare", "Do not bill Medicare", "Decided not to bill Medicare for this trip", "The balance goes to the agency to decide.", 0))
		}},
	{id: "pcs-old", stage: beforeClaim, from: 1, to: 12, weight: 4, calls: []string{"dialysis"}, payers: []string{"medicare"},
		before: func(b *build) {
			b.dropPaper("pcs")
			on := after(b.t.DateOfService, -(62 + b.n%20))
			b.paper("pcs", "Physician certification (PCS)", "problem", on, "Signed by the attending physician on "+on+". Says the patient is bed-confined and cannot travel any other way.")
		},
		do: func(b *build, on string) {
			d := 62 + b.n%20
			why := fmt.Sprintf("The certification was signed %d days before this ride. The limit for repeating rides is 60.", d)
			signed := after(b.t.DateOfService, -d)
			pr := b.stopped(on, why, p("paper-pcs", "The certification", "on "+signed), p("chart-dispatch", "Dispatch", "part of a standing order"))
			b.item("papers", "Certification is too old", why, b.planShare(), on, "", "", ruleRepeat, pr,
				say("newer", "A newer one was signed before the ride", "Confirmed a newer certification, signed before the ride, is on file", "The claim goes with the next batch.", 0),
				say("ask-doctor", "Ask the doctor's office for what they have", "Asked the attending physician's office for any certification signed before the ride", "The software checks each day.", 3),
				say("not-medicare", "Do not bill Medicare", "Decided not to bill Medicare for this trip", "The balance goes to the agency to decide.", 0))
		}},
	{id: "auth-none", stage: beforeClaim, from: 1, to: 14, weight: 6, calls: []string{"dialysis"}, payers: []string{"medicare"},
		before: func(b *build) {
			b.dropPaper("auth")
			start := after(b.t.DateOfService, -9)
			b.section("chart-dispatch").Text = "Scheduled dialysis ride, part of a standing order three days a week. The schedule started " + start + ", and this is the fourth round trip."
			b.paper("auth", "Prior authorization", "missing", "", "Nothing on file for this patient after "+start+".")
		},
		do: func(b *build, on string) {
			why := "This is the fourth round trip and Medicare has not approved the series. Only the first three can go without approval."
			pr := b.stopped(on, why, p("chart-dispatch", "Dispatch", "this is the fourth round trip"), p("paper-auth", "Prior authorization", "Nothing on file"))
			b.item("papers", "No prior authorization", why, b.planShare(), on, "", "", ruleRSNAT, pr,
				say("send-request", "Send the request to Medicare", "Sent the prior authorization request with the certification and chart", "Medicare answers within 7 days.", 7),
				ask(say("have-number", "I have the tracking number", "Entered the Medicare tracking number", "The claim goes with the next batch.", 0), "Tracking number", "text", "From Medicare's decision letter"))
		}},
	{id: "auth-pan", stage: beforeClaim, from: 0, to: 5, weight: 8, calls: []string{"discharge"}, payers: []string{"medicaid"},
		before: func(b *build) {
			b.dropPaper("auth")
			b.section("chart-story").Text += " The discharge planner said the authorization request was not sent yet."
			b.paper("auth", "Prior authorization", "missing", "", "Texas Medicaid has no authorization number for this ride.")
		},
		do: func(b *build, on string) {
			why := "Texas Medicaid has no authorization number for this ride. The hospital has to ask for it, and its planner said nobody had."
			pr := b.stopped(on, why, p("chart-story", "What the crew wrote", "the authorization request was not sent yet"), p("paper-auth", "Prior authorization", "no authorization number"))
			due := nextWorkday(b.t.DateOfService)
			if due < AsOf {
				due = AsOf
			}
			b.item("papers", "No Medicaid authorization number", why, b.planShare(), on, due, "The hospital's request is due by the next business day.", rulePAN, pr,
				say("called", "I called the hospital", "Called the discharge planner at "+b.t.Chart.From+" to send the request", "It comes back to you tomorrow if no number is in.", 1),
				ask(say("have-number", "I have the number", "Entered the Medicaid authorization number", "The claim goes with the next batch.", 0), "Authorization number", "text", "From the hospital or Texas Medicaid"),
				meets(say("bill-hospital", "Bill the hospital", "Decided to bill "+b.t.Chart.From+", which never asked for authorization", "The software makes the invoice for the agency.", 0)))
		}},
	{id: "signature", stage: beforeClaim, from: 1, to: 15, weight: 8, calls: []string{"ams", "faint"}, payers: []string{"medicare"},
		before: func(b *build) {
			b.section("chart-story").Text += " Patient could not sign because of altered mental status. No family on scene. The receiving nurse did not sign."
			b.dropPaper("signature")
			b.paper("signature", "Signature", "problem", b.t.DateOfService, "Crew statement by "+b.t.Chart.Crew[0]+": the patient could not sign and nobody else was available. Nothing from the hospital backs it up.")
		},
		do: func(b *build, on string) {
			why := "The patient could not sign and the crew wrote why. Nothing from the hospital backs it up yet."
			pr := b.stopped(on, why, p("chart-story", "What the crew wrote", "The receiving nurse did not sign"), p("paper-signature", "Crew statement", "Nothing from the hospital backs it up"))
			b.item("papers", "Crew signature needs backing", why, b.planShare(), on, "", "", ruleCrew, pr,
				say("ask-sheet", "Ask the hospital for the admission sheet", "Asked "+b.t.Chart.To+" for the admission sheet", "The software checks each day.", 3),
				say("have-sheet", "I have the admission sheet", "Confirmed the admission sheet is on file", "The claim goes with the next batch.", 0))
		}},
	{id: "two-plans", stage: beforeClaim, from: 1, to: 12, weight: 6, payers: []string{"medicare"}, calls: []string{"chest", "breath", "fall", "belly"},
		before: func(b *build) {
			b.dropPaper("eligibility")
			b.paper("eligibility", "Eligibility answer", "problem", b.t.DateOfService, fmt.Sprintf("Medicare says the patient was active on %s. Member %s. Meridian Health Plan also shows active coverage through a current job. Employer size is not given.", b.t.DateOfService, b.t.MemberID))
		},
		do: func(b *build, on string) {
			why := "The patient has Medicare and a plan from a current job. Which pays first depends on how many people the employer has, and nobody recorded that."
			pr := b.stopped(on, why, p("paper-eligibility", "Eligibility answer", "active coverage through a current job"), p("paper-eligibility", "What is missing", "Employer size is not given"))
			b.item("coverage", "Two plans, and the order is not known", why, b.planShare(), on, "", "", ruleJob, pr,
				say("job-first", "20 or more employees: Meridian pays first", "Recorded an employer with 20 or more employees. Meridian pays first", "The claim goes to Meridian with the next batch.", 0),
				say("medicare-first", "Fewer than 20: Medicare pays first", "Recorded an employer with fewer than 20 employees. Medicare pays first", "The claim goes to Medicare with the next batch.", 0),
				say("ask-patient", "Ask the patient", "Asked the patient how many people the employer has", "The software texts and mails the question.", 5))
		}},
	{id: "no-cover", stage: beforeClaim, from: 1, to: 14, weight: 7, payers: []string{"self"}, calls: []string{"chest", "faint", "belly", "ams"},
		before: func(b *build) {
			b.section("chart-story").Text += " Name and birth date came from a coworker who was not certain."
		},
		do: func(b *build, on string) {
			why := "Nobody by this name and birth date has coverage anywhere we looked. The chart says a coworker gave them and was not certain, so they may be wrong."
			pr := b.stopped(on, why, p("paper-eligibility", "Eligibility answer", "No active coverage found"), p("chart-story", "What the crew wrote", "a coworker who was not certain"))
			b.item("coverage", "No coverage found, and the name may be wrong", why, b.t.ChargeCents, on, "", "", ruleLook, pr,
				say("ask-sheet", "Ask the hospital for the admission sheet", "Asked "+b.t.Chart.To+" for the admission sheet", "The software looks for coverage again when it arrives.", 3),
				ask(say("fix-birth", "I have the right birth date", "Corrected the birth date", "The software looks for coverage again right away.", 0), "Birth date", "date", "From the hospital or the patient"),
				say("bill-patient", "Bill the patient", "Decided to bill the patient", "The first statement goes out tomorrow.", 0))
		}},
	{id: "retro", stage: withPatient, from: 30, to: 200, weight: 4, payers: []string{"self"}, calls: []string{"chest", "breath", "fall"},
		do: func(b *build, on string) {
			b.statement(after(on, 1), 1, b.t.ChargeCents)
			added := ago(2 + b.n%12)
			b.paper("retro", "New eligibility answer", "on_file", added, fmt.Sprintf("Texas Medicaid now shows the patient active on %s. Added on %s. Member 0%08d.", b.t.DateOfService, added, b.n*37%100000000))
			b.did(added, "coverage", "Looked for coverage again and found Texas Medicaid", "The weekly check found coverage that was added after the trip.", p("paper-retro", "New eligibility answer", "Texas Medicaid now shows the patient active"))
			why := "Texas Medicaid was approved after the trip and covers that day. The patient has been getting bills that Medicaid may owe."
			pr := b.stopped(added, why, p("paper-retro", "New eligibility answer", "Added on "+added), p("pay-1", "Bill sent to the patient", "mailed to the patient"))
			due := after(added, 95)
			if last := after(b.t.DateOfService, 365); last < due {
				due = last
			}
			b.item("coverage", "Medicaid was added after the trip", why, medicaidCents[b.code]+medicaidCents["A0425"]*b.miles/10, added, due, "95 days from the day Medicaid was added.", ruleRetro, pr,
				meets(say("bill-medicaid", "Bill Medicaid and stop the patient's bills", "Billed Texas Medicaid and stopped the patient's statements", "The claim goes with the next batch, and a letter tells the patient to ignore the bill.", 0)),
				say("check-again", "Check the answer again first", "Asked Texas Medicaid to confirm the coverage dates", "It comes back to you with the answer.", 2))
		}},
	{id: "birth", stage: beforeClaim, from: 0, to: 9, weight: 5, payers: []string{"medicare", "commercial", "medicaid"}, calls: []string{"chest", "fall", "belly", "breath"},
		before: func(b *build) {
			b.dropPaper("eligibility")
			y, m, d := b.t.BirthDate[:4], b.t.BirthDate[5:7], b.t.BirthDate[8:]
			other := fmt.Sprintf("%s-%02d-%s", y, (atoi(m)%12)+1, d)
			b.paper("eligibility", "Eligibility answer", "problem", b.t.DateOfService, fmt.Sprintf("%s has member %s with the same last name, but a different first name and a birth date of %s.", b.pay.name, b.t.MemberID, other))
			b.section("chart-story").Text += " Patient gave a birth date of " + b.t.BirthDate + "."
		},
		do: func(b *build, on string) {
			why := "The plan's record has a different first name and birth date under this number. It could be a typing mistake, or someone else's card."
			pr := b.stopped(on, why, p("paper-eligibility", "Eligibility answer", "a different first name and a birth date"), p("chart-story", "What the crew wrote", "Patient gave a birth date of "+b.t.BirthDate))
			b.item("details", "The plan has a different person", why, b.planShare(), on, "", "", ruleID, pr,
				say("ask-sheet", "Ask the hospital for the admission sheet", "Asked "+b.t.Chart.To+" for the admission sheet", "The software compares it when it arrives.", 3),
				ask(say("fix-birth", "I have the right birth date", "Corrected the birth date", "The software checks coverage again right away.", 0), "Birth date", "date", "From a record, not a guess"),
				say("not-covered", "The card is not the patient's", "Recorded that the card belongs to someone else", "The software looks for the patient's own coverage.", 0))
		}},
	{id: "address", stage: beforeClaim, from: 0, to: 9, weight: 5, payers: []string{"medicare", "advantage", "commercial"}, calls: []string{"chest", "ams", "faint"},
		before: func(b *build) {
			b.t.Patient.Address = ""
			b.section("chart-story").Text += " No identification with the patient."
			b.paper("address", "Address search", "missing", b.t.DateOfService, "No address on the chart, the hospital record or the plan's answer.")
		},
		do: func(b *build, on string) {
			why := "There is no home address anywhere in the records, and the claim cannot go without one."
			pr := b.stopped(on, why, p("paper-address", "Address search", "No address on the chart"), p("chart-story", "What the crew wrote", "No identification with the patient"))
			b.item("details", "No home address", why, b.planShare(), on, "", "", rule("An electronic claim needs the patient's street, city, state and ZIP code.", "CMS 837P edits", "https://www.cms.gov/regulations-and-guidance/guidance/transmittals/2017downloads/r1947otn.pdf"), pr,
				ask(say("fix-address", "I have the address", "Entered the home address", "The claim goes with the next batch.", 0), "Home address", "text", "Street, city, state and ZIP"),
				say("ask-hospital", "Ask the hospital", "Asked "+b.t.Chart.To+" for the patient's address", "The software checks each day.", 3))
		}},
	{id: "level", stage: beforeClaim, from: 1, to: 12, weight: 8, payers: []string{"medicare", "advantage"}, calls: []string{"belly", "fall"},
		before: func(b *build) {
			b.t.Chart.Crew[0] = pick(b, medics) + ", paramedic"
			b.section("chart-dispatch").Text = "Dispatched as a 911 call for a sick person, general weakness, no priority symptoms."
			b.section("chart-story").Text = "General weakness for two days. Nearly fainted on standing. Paramedic assessment completed. No ALS care was needed. Two-person lift to the stretcher."
			b.section("chart-care").Text = "Paramedic assessment. Blood glucose check. Vital signs every 5 minutes."
		},
		do: func(b *build, on string) {
			why := "A paramedic assessed the patient but gave no paramedic-level care. The call came in as general weakness, which a basic crew could answer."
			pr := b.stopped(on, why, p("chart-dispatch", "Dispatch", "general weakness, no priority symptoms"), p("chart-story", "What the crew wrote", "No ALS care was needed"))
			b.item("coding", "ALS or BLS?", why, b.planShare(), on, "", "", ruleAssess, pr,
				say("bls", "Bill A0429, what the chart supports", "Confirmed A0429. Dispatch did not call for a paramedic", "The claim goes with the next batch.", 0),
				say("als", "Bill A0427. Dispatch needed a paramedic", "Confirmed A0427. The reported problem needed an ALS assessment", "The claim goes with the next batch.", 0),
				say("ask-dispatch", "Get the dispatch record first", "Asked dispatch for the full call record", "The software checks each day.", 3))
		}},
	{id: "miles", stage: beforeClaim, from: 0, to: 12, weight: 7, payers: []string{"medicare", "medicaid", "commercial"},
		before: func(b *build) {
			wrong := b.miles + int64(40+b.n%60)
			s := b.section("chart-miles")
			s.Text = strings.Replace(s.Text, tenths(b.miles)+" loaded miles.", "the readings give "+tenths(b.miles)+". The crew charted "+tenths(wrong)+" loaded miles.", 1)
		},
		do: func(b *build, on string) {
			wrong := tenths(b.miles + int64(40+b.n%60))
			why := fmt.Sprintf("The odometer gives %s miles and the crew charted %s. Only one can be right.", tenths(b.miles), wrong)
			pr := b.stopped(on, why, p("chart-miles", "Odometer", "the readings give "+tenths(b.miles)), p("chart-miles", "What the crew charted", "The crew charted "+wrong+" loaded miles"))
			b.item("coding", "Two different mile counts", why, b.planShare(), on, "", "", ruleMiles, pr,
				together("Bill the odometer miles on each", say("odometer", "Bill "+tenths(b.miles)+", the odometer", "Confirmed "+tenths(b.miles)+" miles from the odometer", "The claim goes with the next batch.", 0)),
				together("Bill what each crew charted", say("charted", "Bill "+wrong+", what the crew charted", "Confirmed "+wrong+" miles from the crew's chart", "The claim goes with the next batch.", 0)),
				say("ask-crew", "Ask the crew", "Asked the crew which mile count is right", "The question goes to the crew's phones.", 2))
		}},
	{id: "walked", stage: beforeClaim, from: 1, to: 12, weight: 7, payers: []string{"medicare", "advantage"}, calls: []string{"discharge"},
		before: func(b *build) {
			b.section("chart-story").Text = "Patient found sitting on the edge of the bed eating lunch. Stood and walked four steps to the stretcher with one person beside her. No oxygen, no IV, no monitor."
			if b.t.Patient.Sex == "M" {
				b.section("chart-story").Text = strings.Replace(b.section("chart-story").Text, "beside her", "beside him", 1)
			}
		},
		do: func(b *build, on string) {
			why := "The certification says bed-confined. The crew wrote that the patient stood and walked to the stretcher. Both cannot be true."
			pr := b.stopped(on, why, p("paper-pcs", "The certification", "the patient is bed-confined"), p("chart-story", "What the crew wrote", "Stood and walked four steps to the stretcher"))
			b.item("coding", "Chart and certification disagree", why, b.planShare(), on, "", "", ruleNeed, pr,
				say("not-needed", "Do not bill. It was not medically necessary", "Decided the ride was not medically necessary. Nothing goes to the plan", "The balance goes to the agency to decide.", 0),
				say("ask-crew", "Ask the crew what they saw", "Asked the crew to explain the difference", "The question goes to the crew's phones.", 3),
				say("needed", "The chart supports it", "Judged the ride medically necessary from the chart", "The claim goes with the next batch.", 0))
		}},
	{id: "far", stage: beforeClaim, from: 1, to: 12, weight: 5, payers: []string{"medicare"}, calls: []string{"fall", "belly"},
		before: func(b *build) {
			b.section("chart-story").Text += " Lakeshore General was closer and open. The family asked for the other hospital because her doctor is there."
			if b.t.Patient.Sex == "M" {
				b.section("chart-story").Text = strings.Replace(b.section("chart-story").Text, "her doctor", "his doctor", 1)
			}
			b.t.Chart.To = "St. Brendan Medical Center"
		},
		do: func(b *build, on string) {
			why := "The crew drove past a hospital that could have treated the patient, because the family asked."
			pr := b.stopped(on, why, p("chart-story", "What the crew wrote", "Lakeshore General was closer and open"), p("chart-story", "Why they went farther", "The family asked for the other hospital"))
			b.item("coding", "Passed a closer hospital", why, b.planShare(), on, "", "", ruleNearest, pr,
				ask(say("nearest", "Bill only the miles to the closer one", "Billed the miles to Lakeshore General only", "The claim goes with the next batch.", 0), "Miles to Lakeshore General", "text", "Such as 6.4"),
				say("needed-far", "The farther one was needed", "Confirmed the farther hospital was needed for the care", "The claim goes with the next batch.", 0),
				say("ask-crew", "Ask the crew", "Asked the crew why they passed Lakeshore General", "The question goes to the crew's phones.", 3))
		}},
	{id: "twin", stage: beforeClaim, from: 0, to: 10, weight: 5, payers: []string{"medicare", "commercial"}, calls: []string{"chest", "breath"},
		before: func(b *build) {
			b.section("chart-story").Text = "On scene to help another unit. Our paramedic rode in with them. This unit did not carry the patient."
		},
		do: func(b *build, on string) {
			why := "The crew wrote that another unit carried this patient. If so, this chart is a second copy of the same trip."
			pr := b.stopped(on, why, p("chart-story", "What the crew wrote", "This unit did not carry the patient"))
			b.item("coding", "Maybe a copy of another trip", why, b.planShare(), on, "", "", ruleTwin, pr,
				say("close", "Close this one. The other unit bills", "Closed as a copy. The other unit carried the patient", "Nothing is billed for this chart.", 0),
				say("separate", "They are two separate trips", "Confirmed two separate trips", "The claim goes with the next batch.", 0))
		}},
	{id: "refused-id", stage: sentBack, from: 2, to: 16, weight: 7, payers: []string{"medicare", "advantage", "commercial", "medicaid"},
		do: func(b *build, on string) {
			id := b.reply(on, b.t.Payer, b.t.Payer+" refused the claim: the member number and the last name do not match (A7:164, A7:504).")
			why := "The payer says the number and the last name do not match. Two details are wrong at once, so the software cannot tell which record is the patient's."
			pr := b.stopped(on, why, p(id, "The refusal", "the member number and the last name do not match"), p("paper-eligibility", "Eligibility answer", "Member "+b.t.MemberID))
			b.item("sentback", "Refused: number and name do not match", why, b.planShare(), on, "", "", ruleID, pr,
				say("ask-sheet", "Ask the hospital for a copy of the card", "Asked "+b.t.Chart.To+" for a copy of the insurance card", "The software compares it when it arrives.", 3),
				ask(say("fix-number", "I have the right number", "Corrected the member number", "The software checks it with the payer, then sends the claim again.", 0), "Member number", "text", "From the card or the payer"),
				say("called", "Call the payer", "Called "+b.t.Payer+" about the member number", "It comes back to you tomorrow.", 1))
		}},
	{id: "refused-odd", stage: sentBack, from: 2, to: 16, weight: 4, payers: []string{"commercial", "advantage"},
		do: func(b *build, on string) {
			id := b.reply(on, "the clearinghouse", "The clearinghouse refused the claim: the payer needs more information. No standard code was given.")
			why := "The reply gives no standard code, so nothing can be corrected safely."
			pr := b.stopped(on, why, p(id, "The refusal", "No standard code was given"))
			b.item("sentback", "Refused without a clear reason", why, b.planShare(), on, "", "", rule("Correct a refused claim only when the records show what is right.", "House rule", ""), pr,
				say("ask-clearing", "Ask the clearinghouse what is missing", "Asked the clearinghouse what the payer needs", "It comes back to you with the answer.", 2),
				say("send-again", "Send it again as it is", "Sent the claim again without changes", "The software watches for the reply.", 0))
		}},
	{id: "denied-need", stage: answered, from: 24, to: 95, weight: 10, payers: []string{"medicare", "advantage"}, calls: []string{"discharge", "dialysis", "belly"},
		do: func(b *build, on string) {
			id := b.money(on, "denial", b.t.Payer, 0, "CO-50", b.t.Payer+" says the ride was not medically necessary.")
			best := "unable to walk and unable to sit in a chair"
			if b.call.key == "belly" {
				best = "Unable to walk because of the pain"
			}
			why := b.t.Payer + " says the ride was not medically necessary. The chart gives a reason other transport was unsafe, so an appeal has something to stand on."
			b.paper("appeal", "Appeal letter, ready to sign", "on_file", on, fmt.Sprintf("To %s. We ask you to look again at claim %s for %s. The crew charted: \"%s\". The run report is attached.", b.t.Payer, b.t.ClaimID, b.t.DateOfService, best))
			pr := b.stopped(on, why, p(id, "The denial", "not medically necessary"), p("chart-story", "What the crew wrote", best), p("paper-appeal", "The appeal letter", ""))
			due, dueWhy, r := b.appealDue(on)
			b.item("denials", "Denied: not medically necessary", why, b.planShare(), on, due, dueWhy, r, pr,
				meets(say("appeal", "Sign and send the appeal", "Signed the appeal and sent it with the run report", "The software watches for the decision.", 60)),
				say("ask-records", "Get the hospital's records first", "Asked the facility for the records behind the certification", "It comes back to you when they arrive.", 7),
				say("accept", "Accept the denial", "Accepted the denial", "The balance goes to the agency to decide.", 0))
		}},
	{id: "denied-auth", stage: answered, from: 30, to: 95, weight: 6, payers: []string{"advantage", "commercial"}, calls: []string{"chest", "breath", "fall", "ams"},
		do: func(b *build, on string) {
			id := b.money(on, "denial", b.t.Payer, 0, "CO-197", "No authorization on file.")
			q := firstWords(b.section("chart-dispatch").Text)
			why := b.t.Payer + " denied it for having no authorization. This was a 911 call, and nobody can ask first in an emergency."
			b.paper("appeal", "Appeal letter, ready to sign", "on_file", on, fmt.Sprintf("To %s. Claim %s was an emergency. The dispatch record says: \"%s\". The dispatch record and run report are attached.", b.t.Payer, b.t.ClaimID, q))
			pr := b.stopped(on, why, p(id, "The denial", "No authorization on file"), p("chart-dispatch", "Dispatch", q), p("paper-appeal", "The appeal letter", ""))
			due, dueWhy, r := b.appealDue(on)
			b.item("denials", "Denied: no authorization on a 911 call", why, b.planShare(), on, due, dueWhy, r, pr,
				meets(say("appeal", "Sign and send the appeal", "Signed the appeal and sent it with the dispatch record", "The software watches for the decision.", 45)),
				say("called", "Call the plan", "Called "+b.t.Payer+" about the emergency", "It comes back to you tomorrow.", 1),
				say("accept", "Accept the denial", "Accepted the denial", "The balance goes to the agency to decide.", 0))
		}},
	{id: "denied-late", stage: answered, from: 26, to: 95, weight: 5, payers: []string{"medicare", "medicaid", "commercial"},
		do: func(b *build, on string) {
			id := b.money(on, "denial", b.t.Payer, 0, "CO-29", "The time limit for filing has expired.")
			why := fmt.Sprintf("%s says the claim was late. It was sent on %s, and the clearinghouse's reply proves it.", b.t.Payer, pretty(b.t.Claim.SentOn))
			b.paper("appeal", "Appeal letter, ready to sign", "on_file", on, fmt.Sprintf("To %s. Claim %s was sent on %s. The acceptance report is attached.", b.t.Payer, b.t.ClaimID, b.t.Claim.SentOn))
			pr := b.stopped(on, why, p(id, "The denial", "time limit for filing has expired"), p("reply-1", "Proof it was sent", "accepted claim "+b.t.ClaimID), p("claim", "The claim", "Sent on "+b.t.Claim.SentOn))
			due, dueWhy, r := b.appealDue(on)
			if b.pay.id == "medicare" {
				r = ruleLate
			}
			b.item("denials", "Denied: filed too late", why, b.planShare(), on, due, dueWhy, r, pr,
				meets(say("appeal", "Sign and send the appeal", "Signed the appeal and sent it with the acceptance report", "The software watches for the decision.", 45)),
				say("called", "Call the payer", "Called "+b.t.Payer+" about the filing date", "It comes back to you tomorrow.", 1),
				say("accept", "Accept the denial", "Accepted the denial", "The patient may not be billed for a late claim. The balance goes to the agency.", 0))
		}},
	{id: "short", stage: answered, from: 24, to: 95, weight: 8, payers: []string{"commercial", "advantage", "medicaid"},
		do: func(b *build, on string) {
			plan, share := b.expect()
			gap := plan * int64(12+b.n%20) / 100
			got := plan - gap
			id := b.money(on, "payment", b.t.Payer, got, "", fmt.Sprintf("%s paid %s.", b.t.Payer, records.Money(got)))
			b.paper("contract", "What the payer should pay", "on_file", "", fmt.Sprintf("At the rates on file, %s should pay %s for %s and %s miles.", b.t.Payer, records.Money(plan), b.code, tenths(b.miles)))
			b.t.BalanceCents = gap + share
			why := fmt.Sprintf("%s paid %s. The rates on file say %s, so %s is missing.", b.t.Payer, records.Money(got), records.Money(plan), records.Money(gap))
			pr := b.stopped(on, why, p(id, "The payment", "paid "+records.Money(got)), p("paper-contract", "The rates on file", "should pay "+records.Money(plan)))
			due, dueWhy, r := b.appealDue(on)
			b.item("money", "Paid "+records.Money(gap)+" too little", why, gap, on, due, dueWhy, r, pr,
				meets(say("dispute", "Dispute the missing amount", "Asked "+b.t.Payer+" for the missing "+records.Money(gap), "The software sends the rate sheet and watches for the money.", 30)),
				say("accept", "Accept the payment", "Accepted the payment as it is", "The missing amount goes to the agency to write off.", 0),
				say("rate-wrong", "Our rate is out of date", "Marked the rate on file as out of date", "The rate goes to whoever keeps the contracts.", 0))
		}},
	{id: "takeback", stage: answered, from: 40, to: 180, weight: 4, payers: []string{"medicare"}, calls: []string{"discharge"},
		do: func(b *build, on string) {
			paid := after(b.t.DateOfService, 17)
			plan := b.planShare()
			first := b.money(paid, "payment", b.t.Payer, plan, "", fmt.Sprintf("%s paid %s.", b.t.Payer, records.Money(plan)))
			b.did(paid, "posted", "Posted "+records.Money(plan)+" from Medicare", "The payment matches what Medicare should pay, to the penny.", p(first, "Payment", "paid "+records.Money(plan)))
			id := b.money(on, "takeback", b.t.Payer, -plan, "CO-97", "Medicare took the payment back. It says the patient was still a hospital inpatient, so the hospital pays for the ride.")
			why := "Medicare paid, then took it back. It says the patient was still in the hospital's care that day. The chart says this was the discharge ride."
			pr := b.stopped(on, why, p(id, "The takeback", "still a hospital inpatient"), p("chart-dispatch", "Dispatch", "Scheduled discharge from the hospital"))
			due, dueWhy, r := b.appealDue(on)
			b.t.BalanceCents = b.t.ChargeCents
			b.item("money", "Medicare took its payment back", why, plan, on, due, dueWhy, r, pr,
				meets(say("dispute", "Dispute it. This was the discharge ride", "Disputed the takeback with the discharge record", "The software watches for the decision.", 60)),
				meets(say("bill-hospital", "Bill the hospital", "Billed "+b.t.Chart.From+" for the ride", "The software makes the invoice.", 30)),
				say("ask-hospital", "Ask the hospital for the discharge time", "Asked "+b.t.Chart.From+" for the discharge time", "It comes back to you when they answer.", 3))
		}},
	{id: "credit", stage: answered, from: 40, to: 200, weight: 4, payers: []string{"medicare", "medicaid"},
		do: func(b *build, on string) {
			plan := b.planShare()
			first := after(b.t.DateOfService, 20)
			a := b.money(first, "payment", b.t.Payer, plan, "", fmt.Sprintf("%s paid %s.", b.t.Payer, records.Money(plan)))
			b.did(first, "posted", "Posted "+records.Money(plan)+" from "+b.t.Payer, "The payment matches what "+b.t.Payer+" should pay, to the penny.", p(a, "Payment", "paid "+records.Money(plan)))
			id := b.money(on, "payment", b.t.Payer, plan, "", fmt.Sprintf("%s paid %s again for the same claim.", b.t.Payer, records.Money(plan)))
			b.t.BalanceCents = -plan
			why := fmt.Sprintf("%s paid the same claim twice. The second %s has to go back.", b.t.Payer, records.Money(plan))
			pr := b.stopped(on, why, p(a, "First payment", "paid "+records.Money(plan)), p(id, "Second payment", "again for the same claim"))
			b.item("money", "Paid twice", why, plan, on, after(on, 60), "60 days from the day it was found.", ruleRefund, pr,
				say("refund", "Approve the refund", "Approved a refund of "+records.Money(plan)+" to "+b.t.Payer, "The software prepares the refund for the agency to send.", 0),
				say("called", "Ask the payer first", "Asked "+b.t.Payer+" whether the second payment is a mistake", "It comes back to you in a week.", 7))
		}},
	{id: "hardship", stage: withPatient, from: 52, to: 160, weight: 7, payers: []string{"medicare", "advantage", "self", "commercial"},
		do: func(b *build, on string) {
			owes := b.owes
			b.statement(after(on, 2), 1, owes)
			day := ago(1 + b.n%9)
			b.paper("hardship", "Request for help", "on_file", day, fmt.Sprintf("The patient wrote on %s: \"I live on Social Security and cannot pay this. Is there any help?\" Income form attached, not reviewed yet.", day))
			why := fmt.Sprintf("The patient owes %s and asked for financial help. The income form is in, and a person has to read it.", records.Money(owes))
			pr := b.stopped(day, why, p("paper-hardship", "The patient's letter", "I live on Social Security and cannot pay this"), p("paper-hardship", "The income form", "Income form attached"))
			b.item("patients", "Asked for financial help", why, owes, day, "", "", ruleShare, pr,
				say("approve", "Approve the request", "Approved the hardship request after reading the income form", "The software writes to the patient and tells the agency.", 0),
				say("plan", "Offer 12 monthly payments", "Offered 12 payments of "+records.Money((owes+11)/12), "The software sends the offer.", 14),
				say("ask-more", "Ask for proof of income", "Asked the patient for proof of income", "The software sends the request.", 14))
		}},
	{id: "dispute", stage: withPatient, from: 52, to: 160, weight: 5, payers: []string{"medicare", "commercial", "self"}, calls: []string{"chest", "fall", "faint", "belly"},
		do: func(b *build, on string) {
			owes := b.owes
			b.statement(after(on, 2), 1, owes)
			day := ago(1 + b.n%9)
			b.paper("dispute", "Patient's message", "on_file", day, fmt.Sprintf("The patient wrote on %s: \"I did not ask for an ambulance. A stranger called. I should not have to pay.\"", day))
			why := "The patient says a stranger called and does not want to pay. Statements are stopped until someone answers."
			pr := b.stopped(day, why, p("paper-dispute", "The patient's message", "I did not ask for an ambulance"), p("chart-story", "What the crew wrote", firstWords(b.section("chart-story").Text)))
			b.item("patients", "Says they do not owe it", why, owes, day, "", "", ruleShare, pr,
				say("explain", "Explain the bill and start statements again", "Explained the bill and started statements again", "The software sends the letter with a copy of the chart.", 0),
				say("ask-agency", "Ask the agency", "Asked "+b.agency()+" what to do with the balance", "It comes back to you with the answer.", 7),
				say("plan", "Offer 12 monthly payments", "Offered 12 payments of "+records.Money((owes+11)/12), "The software sends the offer.", 14))
		}},
	{id: "no-answer", stage: quiet, from: 46, to: 110, weight: 9, payers: []string{"medicare", "advantage", "commercial", "medicaid"},
		do: func(b *build, on string) {
			asked := ago(3 + b.n%4)
			id := b.reply(asked, b.t.Payer, "Status request answered: the claim is in process. No date given.")
			b.did(asked, "chased", "Asked "+b.t.Payer+" for the status", fmt.Sprintf("The claim went out %d days ago and there is still no payment.", b.age-1), p("claim", "The claim", "Sent on "+b.t.Claim.SentOn), p(id, "The answer", "No date given"))
			why := fmt.Sprintf("%s took the claim %d days ago and has not paid. The software asked, and the answer says nothing useful.", b.t.Payer, b.age-2)
			pr := b.stopped(on, why, p("reply-2", "The payer took it", "accepted the claim for processing"), p(id, "Their answer", "No date given"))
			b.item("quiet", "No answer in "+fmt.Sprint(b.age-2)+" days", why, b.planShare(), asked, "", "", rule("Ask before the filing limit passes, in case the payer says it never had the claim.", "House rule", ""), pr,
				say("called", "I called them", "Called "+b.t.Payer+" about the claim", "It comes back to you in a week if nothing arrives.", 7),
				say("send-again", "Send it again with proof of the first filing", "Sent the claim again with the first acceptance report", "The software watches for the reply.", 14),
				say("wait", "Give it two more weeks", "Decided to wait two more weeks", "The software asks again before then.", 14))
		}},
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

func nextWorkday(d string) string {
	t := mustDay(d).AddDate(0, 0, 1)
	for t.Weekday() == 0 || t.Weekday() == 6 {
		t = t.AddDate(0, 0, 1)
	}
	return t.Format("2006-01-02")
}

func (b *build) agency() string {
	for _, a := range agencies {
		if a.AgencyID == b.t.AgencyID {
			return a.Name
		}
	}
	return b.t.AgencyID
}

// chooseKind decides whether this trip needs a person. Most never do.
func (b *build) chooseKind() *kind {
	odds := .012
	if b.age <= 12 {
		odds = .10
	} else if b.age > 110 {
		odds = .004
	}
	if !b.chance(odds) {
		return nil
	}
	total, fit := 0, []*kind{}
	for _, k := range kinds {
		if b.age >= k.from && b.age <= k.to {
			fit, total = append(fit, k), total+k.weight
		}
	}
	if total == 0 {
		return nil
	}
	at := b.r.IntN(total)
	for _, k := range fit {
		if at -= k.weight; at < 0 {
			return k
		}
	}
	return nil
}
