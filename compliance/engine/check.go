package engine

import (
	"fmt"
	"slices"
	"strings"
)

// The results a check can give.
const (
	pass      = "pass"
	stop      = "stop"       // only fixing the claim or the chart clears it
	review    = "review"     // a person may release it, with a reason
	note      = "note"       // worth knowing; does not hold the claim
	notNeeded = "not_needed" // the rule does not apply to this claim
	clear     = "clear"      // decision only: nothing stands in the way
)

// The payer kinds, as the claims engine names them.
const (
	medicare      = "medicare"
	medAdvantage  = "medicare_advantage"
	medSupplement = "medicare_supplement"
	texasMedicaid = "texas_medicaid"
	otherMedicaid = "other_medicaid"
	commercial    = "commercial"
	autoNoFault   = "auto_no_fault"
	liability     = "liability"
	workersComp   = "workers_comp"
)

var payerKinds = []string{medicare, medAdvantage, medSupplement, texasMedicaid, otherMedicaid, commercial, autoNoFault, liability, workersComp}

const (
	transported       = "transported"
	diedBeforeLoading = "died_before_loading"
	diedAfterLoading  = "died_after_loading"
	diedBeforeCall    = "died_before_dispatch"
	noTransport       = "no_transport"
)

type Finding struct {
	Check      string   `json:"check"`
	Result     string   `json:"result"`
	Why        string   `json:"why"`
	Sources    []string `json:"sources"`
	Unverified []string `json:"unverified,omitempty"`
}

// exam compares one claim with its chart. It reads and never writes, so the same
// claim, chart and records always give the same answer.
type exam struct {
	asOf      Date
	agency    Agency
	t         Trip
	c         Claim
	n         ChartNote
	replaces  string
	facts     Facts
	staff     map[string]*Staff // by scrambled name; nil when no list was loaded
	screen    func(staffID string) *Screen
	others    []other
	history   []PriorClaim
	changed   []string // chart fields that differ from the last check
	lastCheck Date
	openAudit string
	out       []Finding
}

// other is another claim on file that might be the same trip, patient or crew.
type other struct {
	*ClaimState
	live bool // sent, or checked earlier and not stopped
}

func (x *exam) say(check, result, why string, ids ...string) {
	official, open := split(ids)
	x.out = append(x.out, Finding{check, result, why, official, open})
}

// settled adds the pass line when nothing was found against the claim.
func (x *exam) settled(check, why string, ids ...string) {
	if !slices.ContainsFunc(x.out, func(f Finding) bool {
		return f.Check == check && (f.Result == stop || f.Result == review || f.Result == notNeeded)
	}) {
		x.say(check, pass, why, ids...)
	}
}

func (x *exam) medicare() bool { return x.c.Payer.Kind == medicare }
func (x *exam) texas() bool    { return x.c.Payer.Kind == texasMedicaid }

// lie is the law that makes a false claim a crime or a debt for this payer.
func (x *exam) lie() string {
	if x.federal() {
		return "false-claim"
	}
	return "false-any-plan"
}

// federal says whether Federal health program money pays this claim.
func (x *exam) federal() bool {
	return has([]string{medicare, medAdvantage, texasMedicaid, otherMedicaid}, x.c.Payer.Kind)
}

func (x *exam) neverLoaded() bool { return x.t.Outcome == diedBeforeLoading }

func (x *exam) run() []Finding {
	x.rightChart()
	x.rightPatient()
	x.happened()
	x.lines()
	x.level()
	x.crew()
	x.exclusions()
	x.necessity()
	x.certification()
	x.priorApproval()
	x.route()
	x.mileage()
	x.signature()
	x.chartChanges()
	x.duplicate()
	x.overlap()
	x.stays()
	return x.out
}

func decide(fs []Finding) string {
	d := clear
	for _, f := range fs {
		if f.Result == stop {
			return stop
		}
		if f.Result == review {
			d = review
		}
	}
	return d
}

var levelCodes = map[string]struct {
	care      string
	emergency bool
	either    bool // the code does not say emergency or not
}{
	"A0428": {"bls", false, false}, "A0429": {"bls", true, false}, "A0426": {"als1", false, false}, "A0427": {"als1", true, false},
	"A0433": {"als2", false, true}, "A0434": {"sct", false, true},
}

func baseLine(c Claim) (ClaimLine, bool) {
	for _, l := range c.Lines {
		if _, ok := levelCodes[l.HCPCS]; ok {
			return l, true
		}
	}
	for _, l := range c.Lines {
		if l.HCPCS != "A0425" {
			return l, true
		}
	}
	return ClaimLine{}, false
}

func (x *exam) rightChart() {
	const k = "right_chart"
	if x.c.DateOfService != x.t.DateOfService {
		x.say(k, stop, fmt.Sprintf("The claim is dated %s and the chart is dated %s.", x.c.DateOfService, x.t.DateOfService), "not-as-claimed", x.lie())
	}
	if x.t.DateOfService.time().After(x.asOf.time()) {
		x.say(k, stop, "The trip is dated in the future.", "not-as-claimed", x.lie())
	}
	if x.c.Agency.NPI != x.agency.NPI {
		x.say(k, stop, "The claim carries another agency's NPI.", x.lie())
	}
	x.settled(k, "The claim, the chart and the agency match.", "keep-records")
}

func (x *exam) rightPatient() {
	const k = "right_patient"
	p, q := x.t.Patient, x.c.Patient
	var on *Payer
	for i := range x.t.Payers {
		if y := &x.t.Payers[i]; y.Kind == x.c.Payer.Kind && plain(y.MemberID) == plain(x.c.Payer.MemberID) {
			on = y
		}
	}
	ids := []string{"name-on-card"}
	if !x.medicare() {
		ids = append(ids, "U-plan-rules")
	}
	for _, f := range []struct{ name, chart, claim string }{
		{"last name", p.LastName, q.LastName}, {"first name", p.FirstName, q.FirstName},
		{"birth date", string(p.BirthDate), string(q.BirthDate)}, {"sex", p.Sex, q.Sex},
	} {
		switch {
		case plain(f.chart) == plain(f.claim):
		case strings.HasSuffix(f.name, " name") && x.onCard(on):
			x.say(k, note, "The claim has the patient's "+f.name+" as this payer spells it, "+f.claim+". The chart has "+f.chart+".", ids...)
		default:
			x.say(k, stop, "The patient's "+f.name+" on the claim is not the one in the chart.", "not-as-claimed", x.lie())
		}
	}
	switch {
	case on == nil:
		x.say(k, stop, "The chart does not list this payer with this member number.", "not-as-claimed", x.lie())
	case no(on.Active):
		x.say(k, stop, "The payer says this coverage was not active that day.", "not-as-claimed")
	case on.Active == nil:
		x.say(k, review, "Nobody recorded whether this coverage was active that day.", "before-billing")
	}
	if on != nil && on.Eligibility != nil {
		e := on.Eligibility
		who := x.c.Payer.Subscriber // the plan's record is of the person who holds the policy
		if who.LastName == "" {
			who = q
		}
		if plain(e.LastName) != plain(who.LastName) || e.BirthDate != who.BirthDate || plain(e.MemberID) != plain(x.c.Payer.MemberID) {
			x.say(k, stop, "The payer's own eligibility record shows a different name, birth date or member number.", "not-as-claimed", x.lie())
		}
	}
	if on != nil && on.Eligibility == nil {
		x.say(k, note, "The payer's own eligibility record is not on file, so a typing mistake shared by the chart and the claim would not show.", "before-billing")
	}
	x.settled(k, "The name, birth date, sex and member number match the chart.", "not-as-claimed")
}

// onCard says that the claim has the patient's name as the payer itself wrote it in
// its answer about this member number. One of the two names, the birth date and the
// sex must still be the chart's, or it could be another person.
func (x *exam) onCard(on *Payer) bool {
	if on == nil || on.Eligibility == nil {
		return false
	}
	p, q, e := x.t.Patient, x.c.Patient, on.Eligibility
	if x.c.Payer.Relationship != "" && x.c.Payer.Relationship != "18" {
		return false // the payer's record is of the person who holds the policy
	}
	return plain(e.LastName) == plain(q.LastName) && plain(e.FirstName) == plain(q.FirstName) && plain(e.MemberID) == plain(on.MemberID) &&
		(plain(p.LastName) == plain(q.LastName) || plain(p.FirstName) == plain(q.FirstName)) &&
		p.BirthDate == q.BirthDate && e.BirthDate == p.BirthDate && plain(p.Sex) == plain(q.Sex)
}

func (x *exam) happened() {
	const k = "transport_happened"
	if x.t.Vehicle != "ground" {
		x.say(k, review, "This was not a ground ambulance. These checks were written for ground trips only.", "U-codes")
	}
	switch x.t.Outcome {
	case transported, diedAfterLoading:
		if !x.c.Ambulance.Transported {
			x.say(k, stop, "The chart shows a transport, but the claim says there was none.", "not-as-claimed")
		}
	case diedBeforeLoading:
		if x.c.Ambulance.Transported {
			x.say(k, stop, "The claim says the patient was carried, but the chart says the patient died before loading.", "no-transport", x.lie())
		}
		if x.texas() {
			x.settled(k, "The patient died after the call and before loading. Texas Medicaid pays the base rate and the miles to the pickup.", "tx-death")
		} else if !x.medicare() {
			x.say(k, review, "The patient died before loading. How this payer wants that billed is not confirmed.", "U-plan-rules")
		}
	case noTransport, diedBeforeCall:
		x.say(k, stop, "The chart says nobody was carried ("+words(x.t.Outcome)+").", "no-transport", x.lie())
	default:
		x.say(k, stop, fmt.Sprintf("The chart does not say how the call ended. It says %q.", x.t.Outcome), "before-billing")
	}
	if x.t.PatientsOnBoard != x.c.Ambulance.PatientsOnBoard {
		x.say(k, stop, fmt.Sprintf("The chart shows %d on board and the claim shows %d.", x.t.PatientsOnBoard, x.c.Ambulance.PatientsOnBoard), "not-as-claimed")
	}
	x.settled(k, "The chart shows that the patient was carried.", "no-transport")
}

func (x *exam) lines() {
	const k = "claim_lines"
	base, miles, total := 0, 0, int64(0)
	for _, l := range x.c.Lines {
		total += l.ChargeCents
		_, ok := levelCodes[l.HCPCS]
		switch {
		case ok:
			base++
			if l.Units != 1000 {
				x.say(k, stop, fmt.Sprintf("%s is billed as %s units. A trip is always one.", l.HCPCS, l.Units), "one-unit")
			}
		case l.HCPCS == "A0425":
			miles++
		default:
			x.say(k, review, l.HCPCS+" is not a code this program knows how to check.", "U-codes")
		}
		if l.ChargeCents <= 0 {
			x.say(k, stop, l.HCPCS+" has no charge.", "not-as-claimed")
		}
	}
	if base > 1 || miles > 1 {
		x.say(k, stop, "The claim bills the same trip or the same miles twice.", "one-unit", "duplicates")
	}
	if len(x.c.Lines) == 0 {
		x.say(k, stop, "The claim has no lines.", "not-as-claimed")
	}
	if total != x.c.TotalCents {
		x.say(k, stop, fmt.Sprintf("The lines add up to %s, but the total says %s.", dollars(total), dollars(x.c.TotalCents)), x.lie())
	}
	charted := append(append(slices.Clone(x.t.Diagnoses), x.t.Symptoms...), x.t.EmergencyCode)
	for _, d := range x.c.Diagnoses {
		i := slices.IndexFunc(charted, func(e string) bool { return plain(e) == plain(d) })
		j := slices.IndexFunc(charted, func(e string) bool { return len(plain(e)) >= 3 && strings.HasPrefix(plain(d), plain(e)) })
		switch {
		case i >= 0:
		case j >= 0 && firstCare(plain(charted[j]), plain(d)):
			x.say(k, note, "Diagnosis "+d+" is the chart's "+charted[j]+", filled up with placeholders and the letter for a first treatment.", "code-placeholder")
		case j >= 0:
			x.say(k, review, "Diagnosis "+d+" on the claim says more than the chart's "+charted[j]+". Confirm that the crew's own words say so too.", "false-statement-any-plan", x.lie())
		default:
			x.say(k, stop, "Diagnosis "+d+" is on the claim but not in the chart.", "false-statement-any-plan", x.lie())
		}
	}
	if x.c.Authorization != "" && !slices.ContainsFunc(x.t.Authorizations, func(a Authorization) bool { return a.Number == x.c.Authorization }) {
		x.say(k, stop, "The claim carries an authorization number that is not in the chart.", "false-statement-any-plan", x.lie())
	}
	x.settled(k, "One trip, one unit, and the lines add up to the total.", "one-unit")
}

// firstCare says that a full diagnosis code is the short one with nothing added but
// placeholders and the last letter, which says that this was the first treatment.
func firstCare(short, full string) bool {
	return len(full) == 7 && len(short) < 7 && full == short+strings.Repeat("x", 6-len(short))+"a"
}

func (x *exam) rankOf(name string) string {
	for _, m := range x.t.Crew {
		if m.Name != "" && plain(m.Name) == plain(name) {
			return m.Level
		}
	}
	return ""
}

func (x *exam) isALS(name string) bool {
	l := x.rankOf(name)
	return l == "aemt" || l == "paramedic"
}

var als2List = []string{"manual_defibrillation_cardioversion", "endotracheal_intubation", "central_venous_line", "cardiac_pacing", "chest_decompression", "surgical_airway", "intraosseous_line", "prehospital_blood_transfusion"}

// fluids are left out of the ALS 2 count by the definition itself.
func fluid(name string) bool {
	n := strings.ToLower(name)
	for _, w := range []string{"saline", "ringer", "lactated", "dextrose", "crystalloid", "sodium chloride", "plasma-lyte", "plasmalyte"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return has([]string{"ns", "lr", "d5", "d5w", "d10", "d10w", "d25", "d50", "d50w"}, plain(name))
}

// support is what the chart proves about the care given.
type support struct {
	als1, als2, sct bool
	why             []string // what proves it
	doubt           []string // what might, if a person can settle it
	against         []string // what was charted but does not count
}

func (x *exam) care() support {
	var s support
	doses, maybe := 0, 0
	for _, p := range x.t.Care.Procedures {
		als, bls := has(x.agency.ALSProcedures, p.Name), has(x.agency.BLSProcedures, p.Name)
		switch {
		case has(als2List, p.Name) && x.isALS(p.DoneBy):
			s.als2 = true
			s.why = append(s.why, p.DoneBy+" did "+words(p.Name)+", which is on the ALS 2 list")
		case (als && !bls || has(als2List, p.Name)) && !x.isALS(p.DoneBy):
			s.against = append(s.against, fmt.Sprintf("%s is charted as done by %q, who is not ALS staff on this crew", words(p.Name), p.DoneBy))
		case als && !bls:
			s.als1 = true
			s.why = append(s.why, p.DoneBy+" did an ALS procedure, "+words(p.Name))
		case als == bls:
			s.doubt = append(s.doubt, "the agency's lists do not settle whether "+words(p.Name)+" is an ALS procedure")
		}
	}
	for _, m := range x.t.Care.Medications {
		if m.Route != "iv_push" && m.Route != "iv_infusion" {
			continue
		}
		if fluid(m.Name) {
			s.against = append(s.against, m.Name+" is a fluid, and fluids do not count toward ALS 2")
			continue
		}
		n := max(m.Administrations, 0)
		if m.Route == "iv_infusion" {
			n = min(n, 1) // one continuous infusion is one administration
		}
		switch {
		case !x.isALS(m.DoneBy):
			s.against = append(s.against, fmt.Sprintf("%s by IV is charted as given by %q, who is not ALS staff on this crew", m.Name, m.DoneBy))
		case yes(m.FullProtocolDose):
			doses += n
		case m.FullProtocolDose == nil:
			maybe += n
		}
		if x.isALS(m.DoneBy) && n > 0 {
			s.doubt = append(s.doubt, m.Name+" was given by IV, which State law usually keeps for ALS staff")
		}
	}
	if doses >= 3 {
		s.als2 = true
		s.why = append(s.why, count(doses, "full IV dose")+" are charted, and three make ALS 2")
	} else if doses+maybe >= 3 {
		s.doubt = append(s.doubt, "there may be three IV doses, but the chart does not say each was a full dose")
	} else if doses+maybe > 0 {
		s.against = append(s.against, count(doses+maybe, "IV dose")+" charted, and ALS 2 needs three")
	}
	if a := x.t.Care.ALSAssessmentBy; !blank(a) {
		switch {
		case !x.isALS(a):
			s.against = append(s.against, fmt.Sprintf("the ALS assessment is charted as done by %q, who is not ALS staff on this crew", a))
		case !yes(x.t.Call.EmergencyLine) || !yes(x.t.Call.ImmediateResponse):
			s.against = append(s.against, "an ALS assessment counts only on an emergency response")
		case no(x.t.Call.ALSAssessmentNeededByCall):
			s.against = append(s.against, "the problem reported by the caller did not need an ALS crew to assess it")
		case x.t.Call.ALSAssessmentNeededByCall == nil:
			s.doubt = append(s.doubt, "nobody recorded whether the problem reported by the caller needed an ALS crew to assess it")
		default:
			s.als1 = true
			s.why = append(s.why, "the reported problem needed an ALS assessment, and "+a+" did it")
		}
	}
	if c := x.t.Care.SpecialtyCare; c != nil {
		between := has([]string{"hospital", "hospital_dialysis", "skilled_nursing"}, x.t.Origin.Kind) && has([]string{"hospital", "hospital_dialysis", "skilled_nursing"}, x.t.Destination.Kind)
		switch {
		case blank(c.Provider) || blank(c.Care):
			s.against = append(s.against, "specialty care is charted without who gave it or what it was")
		case !between:
			s.against = append(s.against, "specialty care must run between two facilities, and this trip did not")
		case no(c.BeyondParamedicScope):
			s.against = append(s.against, "the chart says the care was within what a paramedic may do")
		case c.BeyondParamedicScope == nil:
			s.doubt = append(s.doubt, "nobody recorded whether the specialty care was beyond what a paramedic may do")
		default:
			s.sct = true
			s.why = append(s.why, c.Provider+" gave "+c.Care+", beyond what a paramedic may do, between two facilities")
		}
	}
	s.als1 = s.als1 || s.als2
	return s
}

func (x *exam) level() {
	const k = "level_of_service"
	base, ok := baseLine(x.c)
	code, known := levelCodes[base.HCPCS]
	if !ok || !known {
		return // claim_lines already says why
	}
	call := x.t.Call
	if x.neverLoaded() {
		if code.care != "bls" && x.medicare() {
			x.say(k, stop, "The patient died before loading. Medicare pays the basic rate only, not "+base.HCPCS+".", "death", "not-as-claimed")
		}
		x.settled(k, base.HCPCS+" is the basic rate, which is right when the patient dies before loading.", "death")
		return
	}
	if code.emergency {
		switch {
		case yes(call.EmergencyLine) && yes(call.ImmediateResponse):
		case no(call.EmergencyLine) && yes(call.ImmediateResponse):
			x.say(k, review, base.HCPCS+" bills an emergency. The crew left at once, but the call did not come through 911.", "emergency", "U-emergency-equivalent")
		default:
			x.say(k, stop, base.HCPCS+" bills an emergency, but the dispatch record does not show a 911 call answered at once.", "emergency", "not-as-claimed", x.lie())
		}
	}
	s := x.care()
	have := map[string]bool{"bls": true, "als1": s.als1, "als2": s.als2, "sct": s.sct}
	names := map[string]string{"bls": "BLS", "als1": "ALS 1", "als2": "ALS 2", "sct": "specialty care"}
	rule := map[string]string{"bls": "necessity-level", "als1": "als1", "als2": "als2", "sct": "sct"}
	if !have[code.care] {
		why := base.HCPCS + " bills " + names[code.care] + ", and the chart does not support it"
		// A doubt about ALS 1 cannot rescue a claim for ALS 2 or specialty care.
		doubt := s.doubt
		if code.care != "als1" {
			doubt = slices.DeleteFunc(slices.Clone(doubt), func(d string) bool {
				return !strings.Contains(d, map[string]string{"als2": "three IV doses", "sct": "specialty care"}[code.care])
			})
		}
		if len(doubt) > 0 {
			x.say(k, review, why+" yet: "+strings.Join(doubt, "; ")+".", rule[code.care], "necessity-level", "U-scope")
		} else {
			if len(s.against) > 0 {
				why += ": " + strings.Join(s.against, "; ")
			} else {
				why += ": no care at that level is charted"
			}
			x.say(k, stop, why+". This is upcoding.", rule[code.care], "not-as-claimed", x.lie())
		}
	}
	emergency := yes(call.EmergencyLine) && yes(call.ImmediateResponse)
	if low := code.care == "bls" && s.als1 || code.care == "als1" && s.als2 || !code.either && !code.emergency && emergency; low {
		x.say(k, note, "The chart may support a higher level than "+base.HCPCS+". Billing low is not fraud, but check it.", "necessity-level")
	}
	why := "The chart supports " + base.HCPCS + "."
	if len(s.why) > 0 && code.care != "bls" {
		why = "The chart supports " + base.HCPCS + ": " + strings.Join(s.why, "; ") + "."
	}
	x.settled(k, why, rule[code.care], "necessity-level")
}

var crewRank = map[string]int{"emt": 1, "aemt": 2, "paramedic": 3}

func (x *exam) crew() {
	const k = "crew_certified"
	medics, als := 0, 0
	for _, m := range x.t.Crew {
		if crewRank[m.Level] > 0 {
			medics++
		}
		if crewRank[m.Level] > 1 {
			als++
		}
	}
	if len(x.t.Crew) < 2 || medics == 0 {
		x.say(k, stop, "An ambulance needs at least two crew members, and at least one must be an EMT or higher. The chart does not show that.", "crew")
	}
	if b, _ := baseLine(x.c); has([]string{"als1", "als2"}, levelCodes[b.HCPCS].care) && als == 0 {
		x.say(k, stop, b.HCPCS+" bills ALS, but nobody on this crew is ALS staff.", "crew", "not-as-claimed")
	}
	if x.staff == nil {
		x.say(k, review, "No staff list is loaded for this agency, so the crew's certificates could not be checked.", "crew-papers")
		return
	}
	for _, m := range x.t.Crew {
		s := x.staff[key(m.Name)]
		if s == nil {
			x.say(k, review, m.Name+" is not on the agency's staff list.", "crew-papers")
			continue
		}
		if crewRank[m.Level] == 0 {
			continue // a driver or observer needs no medical certificate
		}
		held, lapsed := 0, false
		for _, c := range s.Certificates {
			if crewRank[c.Level] < crewRank[m.Level] {
				continue
			}
			if c.From != "" && c.From > x.t.DateOfService || c.To == "" || c.To < x.t.DateOfService {
				lapsed = true
				continue
			}
			held = max(held, crewRank[c.Level])
		}
		switch {
		case held > 0:
		case lapsed:
			x.say(k, stop, m.Name+"'s "+m.Level+" certificate was not valid on the day of the trip, or has no end date on file.", "crew", "crew-papers")
		default:
			x.say(k, stop, m.Name+" is charted as "+m.Level+", but the staff list has no such certificate.", "crew", "crew-papers", "not-as-claimed")
		}
	}
	x.settled(k, "Two or more crew members, with certificates valid that day.", "crew")
}

func (x *exam) exclusions() {
	const k = "crew_not_excluded"
	if x.staff == nil {
		x.say(k, review, "No staff list is loaded for this agency, so nobody was checked against the exclusion list.", "excluded", "screen-monthly")
		return
	}
	for _, m := range x.t.Crew {
		s := x.staff[key(m.Name)]
		if s == nil {
			x.say(k, review, m.Name+" is not on the staff list, so was never checked against the exclusion list.", "excluded", "screen-monthly")
			continue
		}
		r := x.screen(s.StaffID)
		switch {
		case r == nil || r.ListDate == "" && r.Result == notListed:
			x.say(k, review, m.Name+" was never checked against OIG's exclusion list.", "excluded", "screen-monthly")
		case r.Result == excludedNow && (r.ExcludedOn == "" || r.ExcludedOn <= x.t.DateOfService):
			result := stop
			if !x.federal() {
				result = review // the ban covers Federal program money
			}
			x.say(k, result, m.Name+" was excluded from Federal health programs when this trip ran.", "excluded", "not-as-claimed")
		case r.Result == possible:
			x.say(k, stop, m.Name+" may be on the exclusion list. A person must settle that first.", "excluded", "screen-verify")
		case r.ListDate < x.t.DateOfService.Add(-31):
			x.say(k, review, fmt.Sprintf("The last list %s was checked against is from %s, more than a month before the trip.", m.Name, r.ListDate), "excluded", "screen-monthly")
		}
	}
	x.settled(k, "Every crew member was checked, and none was excluded on the day of the trip.", "excluded", "screen-monthly")
}
