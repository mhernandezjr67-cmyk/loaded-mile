package engine

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// phrases finds words in the chart, skipping any that are denied just before:
// "unable to walk" is not "walk".
type phrases struct{ find, denied *regexp.Regexp }

func newPhrases(list string) phrases {
	return phrases{regexp.MustCompile(`(?i)\b(` + list + `)\b`), regexp.MustCompile(`(?i)(\b(not|non|no|never|un|cannot|can't|couldn't|unable|without|denies|didn't|isn't|wasn't|doesn't|refused|failed|before|usually|normally|baseline)\b\W*(\w+\W+){0,3}|non-?|un)$`)}
}

func (p phrases) in(text string) string {
	for _, m := range p.find.FindAllStringIndex(text, -1) {
		if !p.denied.MatchString(text[:m[0]]) {
			return text[m[0]:m[1]]
		}
	}
	return ""
}

var (
	walked      = newPhrases(`walked|ambulated|ambulates|ambulatory|walks|steady gait|walking (to|with|around|on)|stood (up )?(on|by|without)`)
	satUp       = newPhrases(`sat (up )?in (a |the |his |her )?(wheel)?chair|sitting (up )?in (a |the |his |her )?(wheel)?chair|(wheel)?chair to stretcher|up in (a |the )?chair`)
	convenience = newPhrases(`(no|lacks?|without) (a )?(ride|car|transportation)|(patient|family|facility|staff|nurse) (request(ed|s)?|prefer(red|s|ence)?|convenience)|convenience|(wheelchair )?(van|taxi|cab) (was |is )?(not|un)\s?available`)
	awake       = newPhrases(`alert and oriented|a&ox[34]|a&o x ?[34]|aox[34]|oriented x ?[34]|gcs (of )?15`)
	refusal     = newPhrases(`refus(ed|es|al)`)
	empty       = regexp.MustCompile(`(?i)^\W*((patient|pt|needs?|needed|requires?|required|medical(ly)?|necess(ary|ity)|ambulance|stretcher|transport(ation)?|transfer|per|protocol|order(s|ed)?|physician|doctor|facility|bed|bound|bedbound|confined|weak(ness)?|unsafe|other|means|by|for|to|is|was|a|the|of|and|due|non|emergency|appointment|dialysis|discharge|return|n/?a|none|unknown|see|chart|above|same)\W*)+$`)
)

func (x *exam) necessity() {
	const k = "medical_necessity"
	if x.neverLoaded() {
		x.say(k, notNeeded, "The patient died before loading.", "death")
		return
	}
	n := x.t.Necessity
	why := strings.TrimSpace(n.Reason)
	text := strings.Join([]string{n.Reason, x.t.TransportReason, x.n.Narrative}, ". ")
	base, _ := baseLine(x.c)
	emergency := levelCodes[base.HCPCS].emergency

	if why == "" {
		x.say(k, stop, "The chart does not say why other transport was unsafe.", "necessity", "before-billing")
	} else if empty.MatchString(why) {
		x.say(k, review, fmt.Sprintf("The reason in the chart is only %q. It does not describe the patient's condition.", why), "necessity", "U-words")
	}
	if w := convenience.in(text); w != "" {
		x.say(k, review, fmt.Sprintf("The chart says %q. Medicare does not pay because no other ride was available.", w), "necessity-manual", "U-words")
	}
	if w := walked.in(text); w != "" && (yes(n.CannotWalk) || !emergency) {
		x.say(k, review, fmt.Sprintf("The chart says %q, which argues against needing an ambulance.", w), "necessity", "U-words")
	}
	if w := satUp.in(text); w != "" && (yes(n.CannotSit) || !emergency) {
		x.say(k, review, fmt.Sprintf("The chart says %q, which argues against needing an ambulance.", w), "necessity", "U-words")
	}
	if w := awake.in(text); w != "" && yes(n.Unconscious) {
		x.say(k, review, fmt.Sprintf("The chart says %q, but the unconscious box is ticked.", w), "necessity", "U-words")
	}
	care := x.care()
	if !emergency && no(n.CannotGetUpAlone) && no(n.CannotWalk) && no(n.CannotSit) && !yes(n.Unconscious) && !yes(n.Restrained) && !yes(n.Bleeding) && !care.als1 && !care.sct {
		x.say(k, review, "The chart says the patient could get up, walk and sit, and no ALS care is charted. A person must confirm why an ambulance was needed.", "necessity")
	}
	for _, c := range []struct {
		code, what string
		shown      bool
	}{
		{"04", "was moved by stretcher", yes(n.Stretcher)}, {"05", "was unconscious or in shock", yes(n.Unconscious)},
		{"07", "had to be restrained", yes(n.Restrained)}, {"08", "had visible bleeding", yes(n.Bleeding)},
		{"12", "was confined to a bed or chair", x.facts.Bedbound || yes(n.CannotGetUpAlone) && yes(n.CannotWalk)},
	} {
		if has(x.c.Ambulance.ConditionCodes, c.code) && !c.shown {
			x.say(k, stop, "The claim says the patient "+c.what+" (code "+c.code+"), but the chart does not show it.", "false-statement-any-plan", x.lie())
		}
	}
	if len(x.c.Diagnoses) == 0 {
		x.say(k, review, "The claim has no diagnosis to show the patient's condition.", "necessity")
	}
	x.settled(k, "The chart says why other transport was unsafe, and nothing in it says otherwise.", "necessity", "necessity-level")
}

var nonPhysicians = []string{"physician_assistant", "nurse_practitioner", "clinical_nurse_specialist", "registered_nurse", "licensed_practical_nurse", "social_worker", "case_manager", "discharge_planner"}

func (x *exam) nonEmergency() bool {
	b, _ := baseLine(x.c)
	return b.HCPCS == "A0426" || b.HCPCS == "A0428"
}

func (x *exam) certification() {
	const k = "physician_certification"
	t, p := x.t, x.t.PCS
	if p == nil && x.c.PCSNote != "" {
		x.say(k, stop, "The claim says a certification is on file, but there is none in the chart.", "false-statement-any-plan", x.lie())
	}
	if !x.nonEmergency() || x.neverLoaded() {
		x.say(k, notNeeded, "Certification is for non-emergency trips.", "pcs-other")
		return
	}
	if !x.medicare() {
		switch ct := x.contract(); {
		case x.texas():
			x.say(k, notNeeded, "Texas Medicaid uses its own prior authorization.", "tx-prior-auth")
			return
		case ct != nil && no(ct.PCSForNonEmergency):
			x.say(k, notNeeded, "The plan does not ask for one, per "+ct.Source+".", "U-plan-rules")
			return
		case ct == nil || ct.PCSForNonEmergency == nil:
			x.say(k, note, "Whether this plan wants a physician certification is not on file.", "U-plan-rules")
			return
		}
	}
	if x.medicare() && t.Call.Repetitive == nil {
		x.say(k, review, "Nobody recorded whether this was a scheduled, repeating trip. Those have a stricter rule.", "pcs-repetitive", "pcs-other")
	}
	repeating := yes(t.Call.Repetitive)
	if !repeating && no(t.Patient.UnderPhysicianCare) {
		x.say(k, notNeeded, "The patient was not under a physician's care, so no certification is needed.", "pcs-other")
		return
	}
	if p == nil {
		x.noCertificate(k, repeating)
		return
	}
	if blank(p.SignerName) || p.SignedDate == "" {
		x.say(k, stop, "The certification is not signed, or not dated.", "pcs-who")
		return
	}
	if !yes(p.CertifiesNecessity) {
		x.say(k, stop, "The certification does not say that other transport was unsafe.", "pcs-who", "necessity")
	}
	if p.SignedDate > x.asOf {
		x.say(k, stop, "The certification is dated in the future.", "pcs-who", x.lie())
	}
	attending := p.SignerRole == "attending_physician"
	if x.rankOf(p.SignerName) != "" || p.SignerEmployer == "ambulance_company" {
		x.say(k, stop, "The certification was signed by the ambulance company's own staff.", "pcs-who")
	}
	age := Days(p.SignedDate, t.DateOfService)
	if repeating {
		if !attending {
			x.say(k, stop, "A repeating trip needs the attending physician's own signature. This one is from a "+words(p.SignerRole)+".", "pcs-repetitive")
		}
		if age < 0 || p.ObtainedDate > t.DateOfService {
			x.say(k, stop, "A repeating trip needs the certification before the trip. This one came after.", "pcs-repetitive")
		} else if age > 60 {
			x.say(k, stop, fmt.Sprintf("The certification was signed %d days before the trip. The limit is 60.", age), "pcs-repetitive")
		}
	} else {
		if !attending {
			switch {
			case !has(nonPhysicians, p.SignerRole):
				x.say(k, stop, "A "+words(p.SignerRole)+" may not sign the certification.", "pcs-who")
			case p.SignerEmployer != "attending_physician" && p.SignerEmployer != "treating_facility":
				x.say(k, stop, "The signer must work for the attending physician or the facility the patient left. The chart does not show that.", "pcs-who")
			case !yes(p.KnowsPatient):
				x.say(k, stop, "The chart does not show that the signer knew the patient's condition first hand.", "pcs-who")
			case !yes(p.PhysicianUnavailable):
				x.say(k, stop, "Someone other than the physician signed, and the chart does not say the physician's signature could not be had.", "pcs-late", "pcs-who")
			}
		} else if late, known := x.after48(p); late {
			x.say(k, stop, "The physician signed more than 48 hours after the trip.", "pcs-other")
		} else if !known {
			x.say(k, review, "The physician signed two days after the trip, and the times that would prove it was within 48 hours are missing.", "pcs-other")
		}
		if age < -21 {
			x.say(k, stop, fmt.Sprintf("The certification was signed %d days after the trip. The limit is 21.", -age), "pcs-late")
		}
	}
	x.settled(k, "A valid certification signed "+string(p.SignedDate)+" is on file. It does not prove necessity by itself.", "pcs-who", "pcs-not-proof")
}

// after48 says whether the physician signed more than 48 hours after drop-off.
func (x *exam) after48(p *PCS) (late, known bool) {
	d := Days(x.t.DateOfService, p.SignedDate)
	if d <= 1 {
		return false, true
	}
	end, okA := moment(x.t.DateOfService, x.t.DropoffTime)
	signed, okB := moment(p.SignedDate, p.SignedTime)
	if okA && okB {
		if start, ok := moment(x.t.DateOfService, x.t.PickupTime); ok && end.Before(start) {
			end = end.AddDate(0, 0, 1)
		}
		return signed.Sub(end) > 48*time.Hour, true
	}
	return d > 3, d > 3
}

func (x *exam) noCertificate(k string, repeating bool) {
	if repeating {
		x.say(k, stop, "A repeating trip needs the attending physician's certification before the trip. None is on file.", "pcs-repetitive")
		return
	}
	last := x.t.DateOfService.Add(21)
	if x.asOf <= last {
		x.say(k, stop, "No certification is on file. Keep asking until "+string(last)+".", "pcs-other", "pcs-late")
		return
	}
	for _, a := range x.t.PCSAttempts {
		if has([]string{"signed_return_receipt", "delivery_service_receipt"}, a.Proof) && a.Date >= x.t.DateOfService && a.Date <= last {
			x.say(k, pass, "No certification came in 21 days, and the file has a signed receipt from "+string(a.Date)+" to prove it was asked for.", "pcs-late")
			return
		}
	}
	x.say(k, stop, "No certification is on file after 21 days, and there is no signed receipt to prove it was asked for.", "pcs-late")
}

func (x *exam) contract() *Contract {
	for _, p := range x.t.Payers {
		if p.Kind == x.c.Payer.Kind && plain(p.MemberID) == plain(x.c.Payer.MemberID) {
			return p.Contract
		}
	}
	return nil
}

// medicareCovered names the Medicare payer that has already covered every line of
// this claim, or "" when none has.
func (x *exam) medicareCovered() string {
	for _, p := range x.c.OtherPayers {
		if p.Kind != medicare && p.Kind != medAdvantage || p.Adjudication == nil || len(p.Adjudication.Lines) == 0 {
			continue
		}
		all := true
		for _, l := range p.Adjudication.Lines {
			covered := l.PaidCents > 0
			for _, a := range l.Adjustments { // a deductible or coinsurance means the line was allowed
				covered = covered || a.Group == "PR" && has([]string{"1", "2", "3"}, a.Reason) && a.AmountCents > 0
			}
			all = all && covered
		}
		if all {
			return p.Name
		}
	}
	return ""
}

func (x *exam) priorApproval() {
	const k = "prior_authorization"
	kind, why, src := "", "", "tx-prior-auth"
	switch {
	case !x.nonEmergency() || x.neverLoaded():
		x.say(k, notNeeded, "Prior authorization is for non-emergency trips.", "rsnat")
		return
	case x.texas():
		if first := x.medicareCovered(); first != "" {
			x.say(k, note, first+" covered this trip, and Texas Medicaid is asked only for what "+first+" left. The handbook wants a Medicaid authorization in case Medicare denies, which it did not.", "U-tx-after-medicare")
			return
		}
		kind, why = "texas_medicaid", "Texas Medicaid pays for a non-emergency trip only with prior authorization."
	case x.medicare() && yes(x.t.Call.Repetitive):
		if n := x.t.RepetitiveBefore; n != nil && *n < 6 {
			x.say(k, pass, "This is one of the first three round trips, which need no authorization.", "rsnat")
			return
		}
		kind, why, src = "medicare_rsnat", "Without authorization, Medicare reviews a repeating trip before paying.", "rsnat"
	case x.medicare():
		x.say(k, notNeeded, "Medicare asks for this only on repeating trips.", "rsnat")
		return
	default:
		if c := x.contract(); c == nil || c.AuthForNonEmergency == nil {
			x.say(k, note, "Whether this plan needs prior approval is not on file.", "U-plan-rules")
			return
		} else if no(c.AuthForNonEmergency) {
			x.say(k, notNeeded, "The plan does not ask for it, per "+c.Source+".", "U-plan-rules")
			return
		}
		kind, why, src = "plan", "The plan's contract asks for prior approval.", "U-plan-rules"
	}
	for _, a := range x.t.Authorizations {
		if a.Kind == kind && a.Decision == "approved" && a.Number != "" && a.Number == x.c.Authorization && a.ValidFrom != "" && a.ValidFrom <= x.t.DateOfService && a.ValidTo >= x.t.DateOfService {
			x.say(k, pass, "Authorization "+a.Number+" was approved and covers this date.", src)
			return
		}
	}
	result := stop
	if kind == "medicare_rsnat" {
		result = review // Medicare may still pay, after it reads the records
	}
	x.say(k, result, why+" The claim has no approved number that covers this date.", src)
}

var placeLetter = map[string]string{
	"diagnostic_site": "D", "custodial_facility": "E", "hospital_dialysis": "G", "hospital": "H", "transfer_point": "I",
	"dialysis_center": "J", "skilled_nursing": "N", "physician_office": "P", "residence": "R", "scene": "S", "physician_stop": "X",
}

func (x *exam) route() {
	const k = "origin_destination"
	base, _ := baseLine(x.c)
	if x.neverLoaded() {
		if !has(base.Modifiers, "QL") && x.medicare() {
			x.say(k, stop, "The patient died before loading, so the claim must carry QL and no route.", "death")
		}
		x.settled(k, "QL says the patient died before loading.", "death")
		return
	}
	want := placeLetter[x.t.Origin.Kind] + placeLetter[x.t.Destination.Kind]
	if len(want) != 2 {
		x.say(k, stop, "The chart does not say what kind of place the trip started or ended at.", "route-letters")
		return
	}
	for _, l := range x.c.Lines {
		if len(l.Modifiers) == 0 || l.Modifiers[0] != want {
			x.say(k, stop, fmt.Sprintf("%s carries %q, but the chart shows %s.", l.HCPCS, strings.Join(l.Modifiers, " "), want), "route-letters", "not-as-claimed")
			break
		}
	}
	for _, e := range []struct {
		what         string
		chart, claim Place
	}{{"origin", x.t.Origin, x.c.Ambulance.Origin}, {"destination", x.t.Destination, x.c.Ambulance.Destination}} {
		if e.chart.Kind != e.claim.Kind || plain(e.chart.Address.Street+e.chart.Address.Zip) != plain(e.claim.Address.Street+e.claim.Address.Zip) {
			x.say(k, stop, "The "+e.what+" on the claim is not the one in the chart.", "not-as-claimed", x.lie())
		}
	}
	if !x.medicare() {
		if !x.texas() {
			x.say(k, note, "Which places this plan covers is not on file.", "U-plan-rules")
		}
		x.settled(k, want+" matches the chart.", "route-letters")
		return
	}
	switch covered, missing := x.covered(want); {
	case missing != "":
		x.say(k, stop, missing, "destinations")
	case want[0] == 'I' || want[1] == 'I':
		x.say(k, review, "The trip starts or ends at a transfer point, so whether it is covered depends on the other leg.", "destinations")
	case !covered:
		x.say(k, stop, "Medicare does not cover a trip from "+words(x.t.Origin.Kind)+" to "+words(x.t.Destination.Kind)+".", "destinations")
	}
	switch {
	case no(x.t.NearestAppropriate):
		x.say(k, stop, "A nearer place could have given the care. Medicare pays the miles only that far.", "destinations")
	case x.t.NearestAppropriate == nil:
		x.say(k, review, "Nobody recorded whether this was the nearest place able to give the care.", "destinations")
	}
	x.settled(k, want+" matches the chart, and Medicare covers that trip.", "route-letters", "destinations")
}

// covered applies 42 CFR 410.40(f). missing names a fact the chart must have first.
func (x *exam) covered(route string) (ok bool, missing string) {
	o, d := route[:1], route[1:]
	if d == "H" || d == "N" {
		return true, ""
	}
	in := func(l, set string) bool { return strings.Contains(set, l) }
	home := func(p Place, l string) *bool {
		if !in(l, "RE") {
			f := false
			return &f
		}
		return p.IsPatientsHome
	}
	if in(o, "GJ") || in(d, "GJ") {
		if x.t.Patient.ESRD == nil {
			return false, "Dialysis trips are covered only for end-stage kidney disease, and the chart does not say whether the patient has it."
		}
		end, letter := x.t.Origin, o
		if in(o, "GJ") {
			end, letter = x.t.Destination, d
		}
		h := home(end, letter)
		if h == nil {
			return false, "The chart does not say whether that address is the patient's home. Dialysis trips are covered to and from home."
		}
		return yes(x.t.Patient.ESRD) && (yes(h) || in(letter, "HN")), ""
	}
	if in(o, "HN") && in(d, "RE") {
		h := home(x.t.Destination, d)
		if h == nil {
			return false, "The chart does not say whether the destination is the patient's home."
		}
		return yes(h), ""
	}
	return o == "N" && in(d, "DP"), "" // the nearest supplier of care the nursing facility lacks
}

func roundUp(q, to Quantity) Quantity { return (q + to - 1) / to * to }

func (x *exam) mileage() {
	const k = "mileage"
	billed, line := x.c.Ambulance.Miles, Quantity(0)
	for _, l := range x.c.Lines {
		if l.HCPCS == "A0425" {
			line += l.Units
		}
	}
	if x.neverLoaded() && x.texas() {
		to := x.t.Mileage.ToPickup
		switch {
		case billed != line:
			x.say(k, stop, fmt.Sprintf("The claim says %s miles in one place and %s in another.", billed, line), "not-as-claimed")
		case to == nil && billed > 0:
			x.say(k, stop, "The claim bills miles, and the chart does not say how far the ambulance drove to the patient.", "tx-death", "before-billing")
		case to != nil && billed > roundUp(*to, 1000):
			x.say(k, stop, fmt.Sprintf("The claim bills %s miles. The chart supports %s to the pickup.", billed, *to), "tx-death", "not-as-claimed", x.lie())
		}
		x.settled(k, "The patient died before loading. Texas Medicaid pays the miles to the pickup, and the claim bills no more than those.", "tx-death")
		return
	}
	if x.neverLoaded() {
		if billed > 0 || line > 0 {
			x.say(k, stop, "The patient died before loading, so there are no miles to bill.", "death", "loaded-miles")
		}
		x.settled(k, "No miles are billed, because the patient was never loaded.", "death")
		return
	}
	if line != billed {
		x.say(k, stop, fmt.Sprintf("The mileage line says %s and the ambulance details say %s.", line, billed), "not-as-claimed")
	}
	m := x.t.Mileage
	var loaded Quantity
	from := ""
	switch {
	case m.OdometerAtPickup != nil && m.OdometerAtDestination != nil:
		loaded, from = *m.OdometerAtDestination-*m.OdometerAtPickup, "odometer"
		if loaded <= 0 {
			x.say(k, stop, "The odometer reading at the destination is not higher than the one at pickup.", "loaded-miles")
			return
		}
		if m.Charted != nil && roundUp(*m.Charted, 100) != roundUp(loaded, 100) {
			x.say(k, stop, fmt.Sprintf("The odometer shows %s loaded miles, but the crew charted %s.", loaded, m.Charted), "loaded-miles", "before-billing")
			loaded = min(loaded, *m.Charted)
		}
	case m.Charted != nil && *m.Charted > 0:
		loaded, from = *m.Charted, "chart"
	default:
		x.say(k, stop, "No loaded miles are in the chart.", "loaded-miles", "before-billing")
		return
	}
	most, rule := roundUp(loaded, 100), "miles-tenth"
	if loaded >= 100_000 {
		most, rule = roundUp(loaded, 1000), "miles-whole"
	}
	switch {
	case billed > most && !x.medicare() && !x.texas() && billed <= roundUp(loaded, 1000):
		x.say(k, review, fmt.Sprintf("The %s shows %s loaded miles and the claim bills %s. Whether this plan allows rounding up to a whole mile is not on file.", from, loaded, billed), "loaded-miles", "U-plan-rules")
	case billed > most:
		x.say(k, stop, fmt.Sprintf("The claim bills %s miles. The %s supports %s at most.", billed, from, most), rule, "loaded-miles", "not-as-claimed", x.lie())
	case billed < most:
		x.say(k, note, fmt.Sprintf("The claim bills %s miles, and the %s supports %s.", billed, from, most), rule)
	}
	limit := Quantity(15)
	if p := x.agency.MapTolerancePct; p != nil {
		limit = Quantity(*p)
	}
	if m.Mapped == nil || *m.Mapped <= 0 {
		x.say(k, note, "No map distance is on file to compare with.", "oig-miles", "U-map-limit")
	} else if over := loaded - *m.Mapped; over >= 3000 && over*100 > *m.Mapped*limit {
		x.say(k, review, fmt.Sprintf("The %s shows %s loaded miles, but the map shows %s.", from, loaded, m.Mapped), "oig-miles", "U-map-limit")
	}
	x.settled(k, fmt.Sprintf("The claim bills %s miles, and the %s shows %s.", billed, from, loaded), rule, "loaded-miles")
}

var (
	mayAlsoSign    = []string{"legal_guardian", "benefits_payee", "arranges_care", "care_agency"}
	facilityProofs = []string{"signed_trip_report", "admission_sheet", "medical_record", "facility_log", "other_internal_record"}
)

func (x *exam) signature() {
	const k = "signature"
	t, s := x.t, x.t.Signature
	died := t.Outcome == diedBeforeLoading || t.Outcome == diedAfterLoading || t.Patient.DeathDate != "" && t.Patient.DeathDate <= x.asOf
	if x.c.AssignsBenefit && (s == nil || !yes(s.AssignsBenefits)) {
		switch {
		case s == nil && died && x.medicare(): // nobody has to sign, and an ambulance claim to Medicare is always assigned
			x.say(k, note, "The claim is assigned, as the law wants for an ambulance. The patient has died, so nobody had to sign.", "assignment", "signature")
		case s == nil && died && x.texas():
			x.say(k, note, "The claim is assigned. The patient has died, and Texas Medicaid processes it without a signature.", "tx-no-signature")
		case s == nil && died:
			x.say(k, review, "The claim says benefits were assigned. The patient died before anyone could sign, and whether this payer takes that is not confirmed.", "U-plan-signature")
		default:
			x.say(k, stop, "The claim says the patient assigned benefits, but no signed form shows it.", "false-statement-any-plan", x.lie())
		}
	}
	if x.n.SignatureImage != "" {
		for _, o := range x.others {
			if o.Facts.SignImage == x.n.SignatureImage && o.TripID != t.TripID {
				x.say(k, stop, "The signature image is an exact copy of the one on trip "+o.TripID+".", "false-statement-any-plan", x.lie())
				break
			}
		}
	}
	if s != nil && s.Kind == "patient" {
		if t.Patient.DeathDate != "" && s.SignedDate > t.Patient.DeathDate {
			x.say(k, stop, "The patient's signature is dated after the patient died.", "false-statement-any-plan", x.lie())
		}
		if s.SignedDate == t.DateOfService && (yes(t.Necessity.Unconscious) || t.Outcome == diedBeforeLoading) {
			x.say(k, stop, "The chart says the patient was unconscious, in shock or dead, and also that the patient signed that day.", "signature-other", "false-statement-any-plan")
		}
	}
	switch {
	case x.medicare() && died:
		x.settled(k, "The patient has died, so Medicare does not need a signature.", "signature")
		return
	case died && s == nil:
		x.say(k, note, "The patient has died, so nobody could sign. Whether this payer wants anything instead is not confirmed.", "U-plan-signature")
		return
	case x.texas() && s == nil:
		x.settled(k, "Texas Medicaid processes the claim without the patient's signature.", "tx-no-signature")
		return
	case s == nil && !x.medicare():
		x.say(k, review, "No signature is on file. Whether this payer needs one is not confirmed.", "U-plan-signature")
		return
	case s == nil:
		x.say(k, stop, "No signature is on file.", "signature")
		return
	}
	if s.Kind != "crew" {
		switch {
		case s.SignedDate == "" || !yes(s.AuthorizesBilling):
			x.say(k, stop, "The signed form has no date, or does not let the agency bill.", "signature")
		case s.SignedDate > x.asOf:
			x.say(k, stop, "The signature is dated in the future.", "signature", x.lie())
		case s.SignedDate < t.DateOfService:
			x.say(k, review, "The form was signed before this trip.", "signature", "U-lifetime-signature")
		}
	}
	switch s.Kind {
	case "patient":
		x.settled(k, "The patient signed on "+string(s.SignedDate)+".", "signature")
	case "representative":
		if !has(mayAlsoSign, s.Relationship) || blank(s.SignerName) {
			x.say(k, stop, "The chart does not show that the signer is someone who may sign for the patient.", "signature-other")
		}
		if x.rankOf(s.SignerName) != "" {
			x.say(k, stop, "A crew member signed as the patient's representative. The crew has its own rule and must follow it.", "signature-crew")
		}
		x.couldNotSign(k, s)
		x.settled(k, "A person allowed to sign for the patient signed on "+string(s.SignedDate)+".", "signature-other")
	case "crew":
		x.crewSigned(k, s)
	default:
		x.say(k, stop, "The chart does not say who signed.", "signature")
	}
}

// couldNotSign checks the reason. Someone else may sign only when the patient is
// physically or mentally unable to.
func (x *exam) couldNotSign(k string, s *Signature) {
	if blank(s.WhyPatientCouldNot) {
		x.say(k, stop, "Someone signed for the patient, but the chart does not say why the patient could not.", "signature-other")
	} else if w := refusal.in(s.WhyPatientCouldNot); w != "" {
		x.say(k, review, fmt.Sprintf("The reason given is %q. The rule is for a patient who is unable to sign, not one who will not.", w), "signature-other", "U-words")
	}
}

func (x *exam) crewSigned(k string, s *Signature) {
	missing := []string{}
	need := func(ok bool, what string) {
		if !ok {
			missing = append(missing, what)
		}
	}
	next := x.t.DateOfService.Add(1)
	need(x.rankOf(s.CrewMember) != "", "a statement by a crew member who was on this trip")
	need(s.CrewStatementDate == x.t.DateOfService || s.CrewStatementDate == next, "a crew statement written at the time of the trip")
	need(yes(s.NobodyElseCouldSign), "that nobody else was available or willing to sign")
	need(!blank(s.ReceivingFacility) && s.ReceivedDate != "" && s.ReceivedTime != "", "the receiving facility, and the date and time the patient arrived")
	if s.FacilityProof == "facility_statement" {
		need(s.FacilityProofDate != "" && s.FacilityProofDate == s.ReceivedDate, "a facility statement signed when the patient arrived")
	} else {
		need(has(facilityProofs, s.FacilityProof), "the facility's signed statement or one of its own records")
		need(s.FacilityProofDate != "" && s.FacilityProofDate <= x.asOf, "the date the facility's record was obtained, before the claim is sent")
	}
	x.couldNotSign(k, s)
	if len(missing) > 0 {
		x.say(k, stop, "The crew signed for the patient. The file still needs "+strings.Join(missing, "; ")+".", "signature-crew", "signature-facility")
	}
	x.settled(k, "The patient could not sign. The crew's statement and the facility's proof are on file.", "signature-crew", "signature-facility")
}

func (x *exam) chartChanges() {
	const k = "chart_changes"
	labelled := map[string]bool{}
	for _, c := range x.n.Changes {
		if blank(c.Author) || c.Date == "" || !yes(c.Labelled) {
			x.say(k, stop, "A change to the chart ("+words(c.Field)+") has no author, no date or no label saying it is a late entry.", "late-entries")
			continue
		}
		if x.openAudit != "" {
			x.say(k, stop, "The chart was changed while "+x.openAudit+" is open. Do not change records under review. Call a lawyer.", "do-not-alter", "late-entries")
			continue
		}
		labelled[c.Field] = true
		if c.Date > x.t.DateOfService {
			x.say(k, review, fmt.Sprintf("%s changed the chart (%s) on %s, %s after the trip. Reason: %s", c.Author, words(c.Field), c.Date, count(Days(x.t.DateOfService, c.Date), "day"), strings.TrimSpace(c.Reason)), "late-entries", "U-chart-gap")
		}
	}
	if left := slices.DeleteFunc(slices.Clone(x.changed), func(f string) bool { return labelled[f] }); len(left) > 0 {
		for i := range left {
			left[i] = words(left[i])
		}
		what := "The chart is not the one checked on " + string(x.lastCheck) + ". No labelled change explains: " + strings.Join(left, ", ") + "."
		if x.openAudit != "" {
			x.say(k, stop, what+" "+x.openAudit+" is open, so do not change records. Call a lawyer.", "do-not-alter", "late-entries")
		} else {
			x.say(k, stop, what, "late-entries")
		}
	}
	x.settled(k, "Nothing in the chart was changed without a label.", "late-entries")
}

func (x *exam) duplicate() {
	const k = "duplicate"
	copyOf := func(id, trip string, f Facts, sent bool) {
		mine := x.c.TripID == trip
		if id == x.replaces && id != "" {
			x.say(k, review, "This claim replaces "+id+". Confirm the payer will treat it as a correction, not a second bill.", "duplicates", "U-corrected-claims")
			return
		}
		sentWord := "is waiting to go"
		if sent {
			sentWord = "was already sent"
		}
		switch {
		case id == x.c.ClaimID:
			if sent {
				x.say(k, stop, "Claim "+id+" "+sentWord+". Sending it again bills twice.", "duplicates", "duplicate-paid")
			}
		case mine && (f.Payer == x.facts.Payer || f.Member == x.facts.Member && f.Member != ""):
			x.say(k, stop, "Claim "+id+" for the same trip and payer "+sentWord+".", "duplicates", "duplicate-paid")
		case mine && f.Position == "P" && x.facts.Position == "P":
			x.say(k, stop, "Claim "+id+" already bills another payer as first for this trip.", "duplicates", x.lie())
		case !mine && f.samePatient(x.facts) && f.Date == x.facts.Date && f.HCPCS == x.facts.HCPCS && (f.Route == x.facts.Route || f.Route == "") && (f.Payer == x.facts.Payer || f.Payer == ""):
			if hit, known := f.meets(x.facts); known && !hit && f.Start != x.facts.Start {
				x.say(k, review, "Trip "+trip+" had the same patient, day, service and route. The times show two trips, but the payer may read them as copies.", "duplicates", "U-two-trips")
			} else {
				x.say(k, stop, "Trip "+trip+" has the same patient, day, service and route, and nothing shows they were two trips.", "duplicates", "duplicate-paid")
			}
		}
	}
	for _, o := range x.others {
		if o.live {
			copyOf(o.ClaimID, o.TripID, o.Facts, o.SentOn != "" || o.Loaded)
		}
	}
	for _, h := range x.history {
		if h.AgencyID == x.c.AgencyID && h.Status != "rejected" { // rejected never reached the payer
			copyOf(h.ClaimID, h.TripID, Facts{Member: key(h.MemberID), Date: h.DateOfService, HCPCS: h.HCPCS, Route: h.RouteModifier, TotalCents: h.TotalCents}, true)
		}
	}
	x.settled(k, "No other claim on file is for this trip and payer, or looks like a copy.", "duplicates")
}

func (x *exam) overlap() {
	const k = "overlapping_trips"
	if _, _, ok := x.facts.span(); !ok && !x.neverLoaded() {
		x.say(k, note, "The pickup or drop-off time is missing, so overlapping trips cannot be ruled out.", "not-as-claimed")
	}
	seen := map[string]bool{}
	for _, o := range x.others {
		if hit, _ := o.Facts.meets(x.facts); !hit || o.TripID == x.t.TripID || seen[o.TripID] {
			continue
		}
		seen[o.TripID] = true
		switch {
		case o.Facts.samePatient(x.facts):
			x.say(k, stop, "Trip "+o.TripID+" has the same patient on board at the same time.", "not-as-claimed", x.lie())
		case o.Facts.sharesCrew(x.facts) && (x.facts.Riders < 2 || o.Facts.Riders < 2):
			x.say(k, stop, "Trip "+o.TripID+" has the same crew member at the same time, and the charts do not show two patients on board.", "not-as-claimed", x.lie())
		}
	}
	x.settled(k, "No other trip has this patient or crew at the same time.", "not-as-claimed")
}

func (x *exam) stays() {
	const k = "patient_status"
	t := x.t
	if d := t.Patient.DeathDate; d != "" && d < t.DateOfService {
		x.say(k, stop, "The patient died on "+string(d)+", before this trip.", "not-as-claimed", x.lie())
	}
	if !x.medicare() {
		x.settled(k, "The patient was alive on the day of the trip.", "not-as-claimed")
		return
	}
	if s := t.InpatientStay; s != nil && s.Admitted != "" && t.DateOfService > s.Admitted && (s.Discharged == "" || t.DateOfService < s.Discharged) {
		x.say(k, stop, "The patient was a hospital inpatient that day, so the hospital pays for the trip.", "inpatient")
	}
	if !x.neverLoaded() && (t.Origin.Kind == "skilled_nursing" || t.Destination.Kind == "skilled_nursing") {
		dialysis := strings.Contains(t.Origin.Kind+t.Destination.Kind, "dialysis")
		switch s := t.SNFStay; {
		case s == nil || s.PartA == nil:
			x.say(k, stop, "The chart does not say whether Medicare Part A was paying for the nursing facility stay. If it was, the facility may owe for this trip.", "snf")
		case yes(s.PartA) && s.Exclusion == "" && !dialysis:
			x.say(k, stop, "Medicare Part A was paying for the nursing facility stay, and the chart names no exception that lets this trip be billed.", "snf")
		case yes(s.PartA) && !dialysis:
			x.say(k, note, "Billed apart from the Part A stay because of: "+words(s.Exclusion)+".", "snf", "U-snf")
		}
	}
	x.settled(k, "The patient was alive and not in a stay that pays for its own transport.", "inpatient", "snf")
}
