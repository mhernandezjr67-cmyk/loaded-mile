package engine

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Payer kinds.
const (
	Medicare          = "medicare"
	MedicareAdvantage = "medicare_advantage"
	MedicareSupp      = "medicare_supplement"
	TexasMedicaid     = "texas_medicaid"
	OtherMedicaid     = "other_medicaid"
	Commercial        = "commercial"
	AutoNoFault       = "auto_no_fault"
	Liability         = "liability"
	WorkersComp       = "workers_comp"
	VA                = "va"
	Tricare           = "tricare"
)

// Trip outcomes.
const (
	Transported       = "transported"
	DiedBeforeCall    = "died_before_dispatch"
	DiedBeforeLoading = "died_before_loading"
	DiedAfterLoading  = "died_after_loading"
	NoTransport       = "no_transport"
)

type run struct {
	b *Batch
	h *history
	t *Trip
	a *Agency
	r *Result

	ordered []Payer // proven order, first pays first
	at      int     // which of them is billed now
	payer   *Payer  // the same, nil until it is known

	code  string
	emerg bool // proven emergency response
	mods  []string
	route string
	miles Quantity
	auth  string
	pcs   string
	extra string // the claim note
	repet bool
	near  bool         // only the miles to a nearer facility are billed
	whole Quantity     // every loaded mile of the trip, whoever pays for it
	past  Quantity     // the miles past that facility, as billed to Medicare
	inst  *Institution // set when this payer wants the institutional claim
	paper string       // why this payer takes the claim only on paper

	denial  bool // Medicare is billed only so that it refuses
	tip     bool // Texas Medicaid's treatment in place
	noClaim bool // a person said Medicare is not billed for this trip
}

// history finds a patient's earlier claims without reading them all for every trip.
type history struct {
	list     []PriorClaim
	byMember map[string][]int
	byClaim  map[string][]int
	ids      map[string]int     // how often the batch has each trip
	rides    map[string][]*Trip // rides of this batch that were no emergency, by member number
}

func (b *Batch) history() *history {
	h := &history{b.History, map[string][]int{}, map[string][]int{}, map[string]int{}, map[string][]*Trip{}}
	for i := range h.list {
		c := &h.list[i]
		key := MemberKey(c.MemberID)
		h.byMember[key] = append(h.byMember[key], i)
		h.byClaim[c.ClaimID] = append(h.byClaim[c.ClaimID], i)
	}
	for i := range b.Trips {
		t := &b.Trips[i]
		h.ids[t.AgencyID+"\x00"+t.TripID]++
		if t.Outcome != Transported && t.Outcome != DiedAfterLoading || yes(t.Call.EmergencyLine) && yes(t.Call.ImmediateResponse) || t.answered(CopyOf, "", b.AsOf) != nil {
			continue
		}
		for j := range t.Payers {
			if key := MemberKey(t.Payers[j].MemberID); key != "" && !slices.Contains(h.rides[key], t) {
				h.rides[key] = append(h.rides[key], t)
			}
		}
	}
	return h
}

// earlier gives the claims under this payer's member number, and any with this
// trip's own claim number, in the order of the list.
func (x *run) earlier() []*PriorClaim {
	member, claim := x.h.byMember[MemberKey(x.payer.MemberID)], x.h.byClaim[x.r.ClaimID]
	out := make([]*PriorClaim, 0, len(member)+len(claim))
	for len(member) > 0 || len(claim) > 0 {
		i := -1
		if len(claim) == 0 || len(member) > 0 && member[0] <= claim[0] {
			i = member[0]
		} else {
			i = claim[0]
		}
		if len(member) > 0 && member[0] == i {
			member = member[1:]
		}
		if len(claim) > 0 && claim[0] == i {
			claim = claim[1:]
		}
		out = append(out, &x.h.list[i])
	}
	return out
}

// PayerID is Office Ally's number for a payer as the claim file writes it. The same
// number typed in small letters, or with a space, is the same payer.
func PayerID(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

// Check runs every rule on every trip. It does not change the batch.
func (b *Batch) Check() *Report {
	rep := &Report{AsOf: b.AsOf, Results: []Result{}}
	if b.AsOf.Valid() {
		rep.Notices = Ending(b.AsOf)
	}
	agency := map[string]*Agency{}
	for i := range b.Agencies {
		agency[b.Agencies[i].AgencyID] = &b.Agencies[i]
	}
	past := b.history()
	for i := range b.Trips {
		t := b.Trips[i] // a copy, so the caller's records stay as they were
		t.Payers = append([]Payer(nil), t.Payers...)
		for j := range t.Payers {
			t.Payers[j].OfficeAllyID = PayerID(t.Payers[j].OfficeAllyID)
		}
		rep.Results = append(rep.Results, *checkTrip(b, past, &t, agency[t.AgencyID]))
	}
	holdTwins(b, rep)
	for _, r := range rep.Results {
		switch r.Status {
		case Ready:
			rep.Counts.Ready++
		case Held:
			rep.Counts.Held++
		default:
			rep.Counts.NotBillable++
		}
	}
	return rep
}

func checkTrip(b *Batch, h *history, t *Trip, a *Agency) *Result {
	x := &run{b: b, h: h, t: t, a: a, r: &Result{AgencyID: t.AgencyID, TripID: t.TripID, Checks: []Check{}, Fixes: []Fix{}, Holds: []Hold{}, Notes: []Note{}}}
	// ReadBatch refuses such a file. A program that builds its batch in memory comes
	// here, and one bad record must not stop everybody's claims.
	wrong := ""
	switch {
	case a == nil:
		wrong = "The batch has no record of the agency \"" + t.AgencyID + "\"."
	case b.AsOf == "":
		wrong = "The batch does not say what day it is (as_of), so no deadline can be counted."
	case blank(t.TripID):
		wrong = "The trip has no number (trip_id). The claim's own number is made from it."
	case h.ids[t.AgencyID+"\x00"+t.TripID] > 1:
		wrong = "Two trips in this batch have the number " + t.TripID + ". Their claims could not be told apart."
	}
	if wrong != "" {
		x.hold("record", wrong, "edits")
		x.finishChecks()
		x.r.Status = Held
		return x.r
	}
	if a := t.answered(CopyOf, "", b.AsOf); a != nil && len(a.TripIDs) == 1 && a.TripIDs[0] != t.TripID {
		why := a.AnsweredBy + " found on " + string(a.AnsweredOn) + " that this is a second entry of trip " + a.TripIDs[0] + " (" + a.Basis + "). It is billed only there."
		x.r.Status = NotBillable
		x.add("duplicate", "not_needed", why)
		x.note("duplicate", why, "duplicates")
		return x.r
	}
	if t.Outcome == NoTransport && t.InPlace != nil && x.treatedInPlace() {
		return x.r
	}
	if t.Outcome == NoTransport || t.Outcome == DiedBeforeCall {
		x.nothingToBill()
		if x.r.Status == "" {
			x.nobodyRode()
		}
		return x.r
	}
	x.basics()
	x.payerOrder()
	x.texasLater()
	if x.payer != nil {
		x.r.ClaimID = ClaimID(t.AgencyID, t.TripID, x.payerKey())
		x.identity()
	}
	x.form()
	x.level()
	x.places()
	if x.refusal(); x.noClaim {
		return x.r
	}
	x.modifiers()
	x.mileage()
	x.necessity()
	x.isRepetitive()
	x.certification()
	x.signature()
	x.authorization()
	x.duplicates()
	x.deadline()
	x.afterMedicare()
	x.beforeMedicare()
	x.afterSilence()
	claim := x.claim()
	if x.paper != "" && !b.OnPaper {
		if x.r.PaperOnly = len(x.r.Holds) == 0; x.r.PaperOnly {
			x.hold("claim_data", x.paper+" Print it (claims print).", x.paperSource())
		} else {
			x.note("claim_data", x.paper, x.paperSource())
		}
	}
	x.finishChecks()
	if len(x.r.Holds) > 0 || claim == nil {
		x.r.Status = Held
		return x.r
	}
	x.r.Status, x.r.Claim = Ready, claim
	return x.r
}

// ---- recording what happened ----

func (x *run) pass(rule, why string)      { x.add(rule, "pass", why) }
func (x *run) notNeeded(rule, why string) { x.add(rule, "not_needed", why) }
func (x *run) add(rule, status, why string) {
	x.r.Checks = append(x.r.Checks, Check{rule, status, why})
}
func (x *run) hold(rule, why string, src ...string) {
	x.r.Holds = append(x.r.Holds, Hold{rule, why, Src(src...), nil})
}

// ask is a hold the billing office can settle.
func (x *run) ask(a Ask, rule, why string, src ...string) {
	if !a.Answerable() {
		why += " Put in the plan's Office Ally payer ID first: the answer is kept under it."
	}
	x.hold(rule, why, src...)
	x.r.Holds[len(x.r.Holds)-1].Ask = &a
}
func (x *run) askPlan(what, rule, why string, src ...string) {
	x.ask(Ask{What: what, PayerID: x.payer.OfficeAllyID, PayerName: x.payer.Name}, rule, why, src...)
}
func (x *run) askTrip(what, rule, why string, src ...string) {
	x.ask(Ask{What: what, TripIDs: []string{x.t.TripID}}, rule, why, src...)
}
func (x *run) fix(rule, field, before, after, why string, src ...string) {
	x.r.Fixes = append(x.r.Fixes, Fix{rule, field, before, after, why, Src(src...)})
}
func (x *run) note(rule, text string, src ...string) {
	x.r.Notes = append(x.r.Notes, Note{rule, text, Src(src...)})
}
func (x *run) heldOn(rule string) bool {
	for _, h := range x.r.Holds {
		if h.Rule == rule {
			return true
		}
	}
	return false
}

// AllRules is every check, in the order a biller would read them.
var AllRules = []string{"record", "payer_order", "patient_identity", "level_of_service", "origin_destination", "modifiers", "mileage", "medical_necessity", "pcs", "signature", "authorization", "duplicate", "filing_deadline", "claim_data"}

// finishChecks folds holds and fixes into the one-line-per-rule list.
func (x *run) finishChecks() {
	got := map[string]Check{}
	for _, c := range x.r.Checks {
		got[c.Rule] = c
	}
	for _, f := range x.r.Fixes {
		got[f.Rule] = Check{f.Rule, "fixed", f.Reason}
	}
	for i := len(x.r.Holds) - 1; i >= 0; i-- {
		got[x.r.Holds[i].Rule] = Check{x.r.Holds[i].Rule, "held", x.r.Holds[i].Reason}
	}
	out := []Check{}
	for _, rule := range AllRules {
		if c, ok := got[rule]; ok {
			out = append(out, c)
		}
	}
	x.r.Checks = out
}

// ---- small questions the rules ask ----

// payerKey names the payer being billed. The count keeps two policies with the
// same company apart.
func (x *run) payerKey() string {
	n := 0
	for i := 0; i < x.at; i++ {
		if x.ordered[i].Kind == x.payer.Kind && x.ordered[i].OfficeAllyID == x.payer.OfficeAllyID {
			n++
		}
	}
	return fmt.Sprintf("%s/%s/%d", x.payer.Kind, x.payer.OfficeAllyID, n)
}

func (x *run) kind() string {
	if x.payer == nil {
		return ""
	}
	return x.payer.Kind
}
func (x *run) medicare() bool { return x.kind() == Medicare }
func (x *run) texas() bool    { return x.kind() == TexasMedicaid }

// outside is a Medicare Advantage plan that the agency has no contract with. It
// pays what Medicare would, on Medicare's terms.
func (x *run) outside() bool { return x.kind() == MedicareAdvantage && yes(x.payer.NoContract) }

// texasComp is an insurer under Texas workers' compensation. The state sets its terms.
func (x *run) texasComp() bool { return x.kind() == WorkersComp && yes(x.payer.TexasRegulated) }

func (x *run) paperSource() string {
	if x.medicare() {
		return "msp-chart"
	}
	if x.kind() == WorkersComp {
		return "comp-form"
	}
	if x.at > 0 && x.silent(&x.ordered[x.at-1]) != "" {
		return "tx-110-days"
	}
	return "tx-crossover"
}

// texasPlan is a health plan that runs a patient's Texas Medicaid or CHIP. The
// state sets most of its claim terms.
func (x *run) texasPlan() bool { return x.kind() == OtherMedicaid && yes(x.payer.TexasPlan) }

func (x *run) contract() *Contract {
	if x.payer == nil {
		return nil
	}
	return x.payer.Contract.sourced()
}
func (x *run) planSource() string {
	if x.texasPlan() {
		return "U34"
	}
	return x.planSourceOf(x.kind())
}
func (x *run) planSourceOf(kind string) string {
	if kind == MedicareAdvantage {
		return "U02"
	}
	return "U03"
}

// answered finds a person's answer. One without a name, a day or a reason is
// not an answer.
func (t *Trip) answered(question, tripID string, asOf Date) *Answer {
	for i := range t.Answers {
		a := &t.Answers[i]
		if a.Question == question && (tripID == "" || has(a.TripIDs, tripID)) && signed(a.AnsweredBy, a.Basis, a.AnsweredOn, asOf) {
			return a
		}
	}
	return nil
}

func signed(by, basis string, on, asOf Date) bool {
	return !blank(by) && !blank(basis) && on != "" && !on.After(asOf)
}

// before says whether a payer of this kind has already answered the trip.
func (x *run) before(kind string) bool {
	for i := 0; i < x.at && i < len(x.ordered); i++ {
		if x.ordered[i].Kind == kind {
			return true
		}
	}
	return false
}

func (x *run) crewLevel(name string) string {
	for _, c := range x.t.Crew {
		if !blank(name) && strings.EqualFold(strings.TrimSpace(c.Name), strings.TrimSpace(name)) {
			return c.Level
		}
	}
	return ""
}
func (x *run) isALS(name string) bool {
	l := x.crewLevel(name)
	return l == "aemt" || l == "paramedic"
}

// ---- rules ----

func (x *run) nothingToBill() {
	t := x.t
	if len(t.Payers) == 0 || len(x.mayPayNoTransport()) > 0 {
		return
	}
	names, src, others := []string{}, []string{}, false
	for _, p := range t.Payers {
		id := "transport-only"
		switch p.Kind {
		case Medicare, MedicareSupp:
		case TexasMedicaid:
			id, others = "tx-no-transport", true
		case VA:
			id, others = "va-emergency", true
		case Tricare:
			id, others = "tricare-release", true
		default:
			id, others = x.planSourceOf(p.Kind), true
		}
		names = append(names, p.Name)
		if !has(src, id) {
			src = append(src, id)
		}
	}
	why := "Nobody was transported. Medicare pays for a transport, so there is no claim to send."
	if t.Outcome == DiedBeforeCall {
		why = "The patient was pronounced dead before the ambulance was called. Medicare does not pay for this trip."
	}
	if others {
		why = "Nobody was transported, and " + strings.Join(names, " and ") + " does not pay for that. There is no claim to send."
		if len(names) > 1 {
			why = strings.Replace(why, " does not pay", " do not pay", 1)
		}
		if t.Outcome == DiedBeforeCall {
			why = strings.Replace(why, "Nobody was transported,", "The patient was pronounced dead before the ambulance was called,", 1)
		}
	}
	x.r.Status = NotBillable
	x.add("level_of_service", "not_needed", why)
	x.note("level_of_service", why, src...)
	if has(src, "tx-no-transport") && t.Outcome == NoTransport {
		x.note("level_of_service", "Texas Medicaid lets the agency bill the patient for a call without a transport, and wants the patient's signed acknowledgment. It pays for care given at the scene only when a clinician directed it. If one did, put treatment_in_place on the trip.", "tx-no-transport", "tx-in-place")
	}
}

// mayPayNoTransport lists the payers whose terms for a call without a transport
// are not settled. One answer on the plan's contract settles every later trip.
func (x *run) mayPayNoTransport() (open []*Payer) {
	for i := range x.t.Payers {
		p := &x.t.Payers[i]
		switch {
		case no(p.Active), no(p.CoversThisInjury): // not a payer of this call
		case p.Kind == Medicare || p.Kind == MedicareSupp || p.Kind == TexasMedicaid || p.Kind == VA:
		case p.Kind == Tricare && (x.t.Outcome == DiedBeforeCall || !x.t.Care.given()):
		case p.Contract != nil && no(p.Contract.sourced().PaysNoTransport):
		case p.Contract != nil && yes(p.Contract.sourced().PaysNoTransport) && !x.t.Care.given(): // it pays for care, and there was none
		default:
			open = append(open, p)
		}
	}
	return
}

func (x *run) basics() {
	t, a := x.t, x.a
	const rule = "record"
	if t.DateOfService == "" {
		x.hold(rule, "The trip has no date of service.", "edits")
	} else if t.DateOfService.After(x.b.AsOf) {
		x.hold(rule, "The date of service is in the future.", "edits")
	}
	if t.Vehicle != "ground" {
		x.hold(rule, "This engine bills ground ambulances only. The record says the vehicle was \""+t.Vehicle+"\".", "level-definitions")
	}
	switch t.Outcome {
	case Transported, DiedBeforeLoading, DiedAfterLoading, NoTransport:
	default:
		x.hold(rule, "The record does not say how the trip ended.", "loaded-mileage")
	}
	if a.InstitutionBased == nil {
		x.hold(rule, "The agency record does not say whether a hospital or other institution owns the ambulance. That decides which claim form is used.", "institutional")
	}
	if !NPIValid(a.NPI) {
		x.hold(rule, "The agency's NPI "+a.NPI+" fails its check digit.", "npi")
	} else if c := a.NPI[0]; c != '1' && c != '2' && !x.b.TestData {
		x.hold(rule, "The agency's NPI "+a.NPI+" is a made-up test number, and this batch is not marked as test data.", "npi")
	}
	if !taxID.MatchString(a.TaxID) {
		x.hold(rule, "The agency's tax ID must have nine digits.", "edits")
	}
	own := 0
	for _, c := range t.Crew {
		if blank(c.FromAgency) {
			own++
		}
	}
	if own < 2 {
		x.hold(rule, "The record names fewer than two crew members. An ambulance needs at least two.", "level-definitions")
	}
	for _, c := range t.Crew {
		if !has([]string{"emt", "aemt", "paramedic", "other"}, c.Level) {
			x.hold(rule, "The record does not give a usable certification level for "+c.Name+".", "level-definitions")
		}
	}
	x.pass(rule, "The trip and agency records are complete.")
}

func (x *run) payerOrder() {
	const rule = "payer_order"
	t := x.t
	live := []Payer{}
	for _, p := range t.Payers {
		switch {
		case unknown(p.Active):
			x.hold(rule, "Nobody has confirmed that "+p.Name+" was active on the trip date.", "payer-order")
			return
		case no(p.Active):
			x.fix(rule, "payers", p.Name, "removed", p.Name+" was not active on the trip date.", "payer-order")
			continue
		}
		if p.Kind == AutoNoFault || p.Kind == Liability || p.Kind == WorkersComp {
			if unknown(p.CoversThisInjury) {
				x.hold(rule, "Nobody has recorded whether "+p.Name+" covers this injury. If it does, it pays before Medicare.", "payer-order")
				return
			}
			if no(p.CoversThisInjury) {
				x.fix(rule, "payers", p.Name, "removed", p.Name+" does not cover this injury.", "payer-order")
				continue
			}
		}
		live = append(live, p)
	}
	live = x.once(live)
	if len(live) == 0 {
		x.hold(rule, "No active coverage is on file, so there is no payer to send a claim to.", "payer-order")
		return
	}
	live, vaFirst, ok := x.orderVA(x.noTricareAtWork(live))
	if !ok {
		return
	}
	rank := make(map[int]int, len(live))
	why := []string{}
	src := map[string]bool{}
	count := map[string]int{}
	for _, p := range live {
		count[p.Kind]++
	}
	if count[Medicare] > 0 && count[MedicareAdvantage] > 0 {
		x.hold(rule, "Both Medicare and a Medicare Advantage plan show as active. The patient can be billed to only one of them, so check eligibility again.", "U02")
		return
	}
	for _, k := range []string{Medicare, TexasMedicaid} { // nobody has either one twice
		if count[k] > 1 {
			numbers := []string{}
			for _, p := range live {
				if p.Kind == k {
					numbers = append(numbers, or(strings.TrimSpace(p.MemberID), "no number"))
				}
			}
			x.hold(rule, map[string]string{Medicare: "Medicare", TexasMedicaid: "Texas Medicaid"}[k]+" is on this trip "+fmt.Sprint(count[k])+" times ("+strings.Join(numbers, ", ")+"). A patient has it once. Check which number is right, and take the other off.", "payer-order")
			return
		}
	}
	if i := slices.IndexFunc(live, func(p Payer) bool { return p.Kind == OtherMedicaid && yes(p.TexasPlan) }); i >= 0 && count[TexasMedicaid] > 0 {
		x.hold(rule, "Both Texas Medicaid and "+live[i].Name+", a plan that runs it, show as active. On one day only one of them pays, so check eligibility for that day again, and take the other off.", "payer-order")
		return
	}
	hasMedicare := count[Medicare]+count[MedicareAdvantage] > 0
	for i, p := range live {
		switch p.Kind {
		case AutoNoFault, Liability, WorkersComp:
			rank[i] = 10
			if hasMedicare {
				why, src["payer-order"] = append(why, p.Name+" pays before Medicare for this injury."), true
			}
		case Medicare, MedicareAdvantage:
			rank[i] = 30
		case MedicareSupp:
			if !hasMedicare {
				x.hold(rule, p.Name+" is a Medicare supplement, but no active Medicare coverage is on file.", "medigap")
				return
			}
			rank[i] = 40
			why, src["medigap"] = append(why, p.Name+" only covers what Medicare leaves."), true
		case TexasMedicaid, OtherMedicaid:
			rank[i] = 90
			if len(live) > 1 {
				why, src["medicaid-last"] = append(why, "Medicaid pays after every other payer."), true
			}
		case VA:
			rank[i] = 85 // the law makes VA the second payer
			if vaFirst {
				rank[i] = 5
			}
		case Tricare:
			rank[i] = 80
			if len(live) > 1 {
				why, src["tricare-last"] = append(why, "TRICARE pays after every other payer but Medicaid."), true
			}
		case Commercial:
			rank[i] = 20
			if hasMedicare {
				first, reason, id, ok := x.groupPlanFirst(p)
				ids := []string{id}
				if count[MedicareAdvantage] > 0 {
					ids = append(ids, "payer-order-advantage")
				}
				if !ok {
					x.hold(rule, reason, ids...)
					return
				}
				if count[MedicareAdvantage] > 0 {
					src["payer-order-advantage"] = true
					reason += " A Medicare Advantage plan stands where Medicare would."
				}
				if !first {
					rank[i] = 40
				}
				why, src[id] = append(why, reason), true
			}
		default:
			x.hold(rule, "The payer kind \""+p.Kind+"\" is not one this engine knows.", "U03")
			return
		}
	}
	idx := make([]int, len(live))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool { return rank[idx[i]] < rank[idx[j]] })
	for i := 1; i < len(idx); i++ {
		if rank[idx[i]] == rank[idx[i-1]] && blank(t.PayerOrderProof) {
			if p, o := live[idx[i-1]], live[idx[i]]; p.Kind == Commercial && o.Kind == Commercial && count[Commercial] == 2 {
				turned, said, settled := twoPlans(p, o)
				if !settled {
					x.hold(rule, "The records do not show which pays first, "+p.Name+" or "+o.Name+"."+said, "U13", "plan-order")
					return
				}
				if turned {
					idx[i-1], idx[i] = idx[i], idx[i-1]
				}
				why, src["plan-order"] = append(why, said), true
				continue
			}
			id := "U13"
			if rank[idx[i]] == 10 {
				id = "U23"
			}
			x.hold(rule, "The records do not show which pays first, "+live[idx[i-1]].Name+" or "+live[idx[i]].Name+".", id)
			return
		}
	}
	for _, i := range idx {
		x.ordered = append(x.ordered, live[i])
	}
	if len(x.ordered) > 3 {
		x.hold(rule, "More than three payers are active. Check the list by hand.", "edits")
		x.ordered = nil
		return
	}
	x.at = -1
	for i := range x.ordered {
		if x.ordered[i].Adjudication == nil && !x.goesOnWithout(i) {
			x.at = i
			break
		}
	}
	if x.at < 0 {
		x.hold(rule, "Every payer has already answered this trip. There is nothing left to bill.", "duplicates")
		return
	}
	for i := x.at + 1; i < len(x.ordered); i++ {
		if x.ordered[i].Adjudication != nil {
			x.hold(rule, x.ordered[i].Name+" has already answered, but "+x.ordered[x.at].Name+" should have been billed first.", "payer-order")
			return
		}
	}
	x.payer = &x.ordered[x.at]
	if d := x.payer.PhoneDenial; d != nil && x.at+1 < len(x.ordered) && x.ordered[x.at+1].Kind == TexasMedicaid && x.payer.Kind != Medicare && x.payer.Kind != MedicareAdvantage {
		x.note(rule, x.payer.Name+"'s no by phone does not count yet, so "+x.payer.Name+" is billed first. Texas Medicaid wants to know who said it, on which day (from the trip to today) and why.", "tx-file")
	}
	if x.texasPlan() && hasMedicare {
		x.hold(rule, "The patient also has Medicare. Then Texas Medicaid itself pays the ambulance share, and not "+x.payer.Name+". Put texas_medicaid on the trip in place of the plan, and mark star_plus on it.", "tx-dual", "plan-dual")
		x.payer = nil
		return
	}

	names := func(l []Payer) (s []string) {
		for _, p := range l {
			s = append(s, p.Name)
		}
		return
	}
	before := names(live)
	if t.Draft != nil && len(t.Draft.PayerOrder) > 0 {
		before = t.Draft.PayerOrder
	}
	after := names(x.ordered)
	if len(why) == 0 {
		why = []string{x.payer.Name + " is the only active coverage."}
		if len(live) > 1 {
			why = []string{"The order follows the proof on file: " + t.PayerOrderProof + "."}
		}
	}
	reason := strings.Join(why, " ")
	if !same(before, after) {
		ids := []string{}
		for id := range src {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		if len(ids) == 0 {
			ids = []string{"payer-order"}
		}
		x.fix(rule, "payer_order", strings.Join(before, ", "), strings.Join(after, ", "), reason, ids...)
	}
	x.pass(rule, reason)
}

// twoPlans puts two commercial plans in the order of the insurance department's rules,
// which nearly every plan follows. turned says that the second pays first. When the
// rules need a fact the record lacks, said names it.
func twoPlans(p, o Payer) (turned bool, said string, settled bool) {
	own := func(p Payer) bool { return p.Subscriber == nil || p.Subscriber.Relationship == "18" }
	if a, b := own(p), own(o); a != b {
		if b {
			p, o = o, p
		}
		return b, p.Name + " pays first, because it is the patient's own plan. " + o.Name + " covers the patient through somebody else.", true
	}
	if own(p) {
		works := func(p Payer) *bool {
			if p.GroupPlan == nil {
				return nil
			}
			return p.GroupPlan.CurrentEmployment
		}
		a, b := works(p), works(o)
		if yes(a) && no(b) || no(a) && yes(b) {
			if yes(b) {
				p, o = o, p
			}
			return yes(b), p.Name + " pays first, because it comes from a current job, and " + o.Name + " does not.", true
		}
		return false, "", false
	}
	if a, b := p.Subscriber, o.Subscriber; a.Relationship == "19" && b.Relationship == "19" && len(a.BirthDate) == 10 && len(b.BirthDate) == 10 && a.BirthDate[5:] != b.BirthDate[5:] {
		if b.BirthDate[5:] < a.BirthDate[5:] {
			p = o
		}
		return false, " Both cover a child. If the parents are married or live together, and no court order says otherwise, " + p.Name + " does, because that parent's birthday comes first in the year. Confirm that, list it first, and write in payer_order_proof how you know.", false
	}
	return false, "", false
}

// once drops a policy that is on the trip twice. The copy that the payer has answered
// stays.
func (x *run) once(live []Payer) []Payer {
	out := []Payer{}
	for _, p := range live {
		i := slices.IndexFunc(out, func(o Payer) bool {
			return o.Kind == p.Kind && o.OfficeAllyID == p.OfficeAllyID && MemberKey(o.MemberID) != "" && MemberKey(o.MemberID) == MemberKey(p.MemberID) && strings.EqualFold(strings.TrimSpace(o.GroupNumber), strings.TrimSpace(p.GroupNumber)) && (o.Adjudication == nil || p.Adjudication == nil)
		})
		if i < 0 {
			out = append(out, p)
			continue
		}
		if p.Adjudication != nil {
			out[i] = p
		}
		x.fix("payer_order", "payers", p.Name, "removed", p.Name+" is on this trip twice with the same number, and counts once.", "payer-order")
	}
	return out
}

// groupPlanFirst says whether an employer plan pays before Medicare, or before the
// Medicare Advantage plan that stands in its place.
func (x *run) groupPlanFirst(p Payer) (first bool, reason, source string, ok bool) {
	g, basis := p.GroupPlan, x.t.Patient.MedicareBasis
	if g == nil {
		return false, "The record does not say whether " + p.Name + " comes from a job. That decides whether it pays before Medicare.", "payer-order", false
	}
	if basis == "esrd" {
		start := x.t.Patient.ESRDMedicareStart
		if start == "" {
			return false, "The patient has Medicare for kidney failure, but the start month is missing. The employer plan pays first for the first 30 months.", "payer-order-esrd", false
		}
		s, d := start.Time(), x.t.DateOfService.Time()
		month := (d.Year()-s.Year())*12 + int(d.Month()) - int(s.Month()) + 1
		if month < 1 {
			return false, "The trip came before the Medicare start month on file.", "payer-order-esrd", false
		}
		if month <= 30 {
			return true, fmt.Sprintf("%s pays first. This is month %d of the 30 months when an employer plan pays before Medicare for kidney failure.", p.Name, month), "payer-order-esrd", true
		}
		return false, fmt.Sprintf("Medicare pays first. The 30 months for kidney failure have ended, and this is month %d.", month), "payer-order-esrd", true
	}
	need, id := 20, "payer-order-age"
	if basis == "disability" {
		need, id = 100, "payer-order-disabled"
	} else if basis != "age" {
		return false, "The record does not say why the patient has Medicare: age, disability or kidney failure. The payer order depends on it.", "payer-order", false
	}
	if unknown(g.CurrentEmployment) {
		return false, "The record does not say whether " + p.Name + " comes from someone's current job.", id, false
	}
	if no(g.CurrentEmployment) {
		return false, "Medicare pays first. " + p.Name + " does not come from a current job.", id, true
	}
	if g.EmployerSize == nil || unknown(g.MultiEmployer) {
		return false, "The record does not give the employer's size, or say whether several employers share the plan.", id, false
	}
	if *g.EmployerSize >= need {
		return true, fmt.Sprintf("%s pays first. It comes from a current job at an employer with at least %d employees.", p.Name, need), id, true
	}
	if yes(g.MultiEmployer) {
		return false, "Several employers share this plan. Medicare pays second if any of them is large enough, so confirm it with the plan.", id, false
	}
	return false, fmt.Sprintf("Medicare pays first. The employer has fewer than %d employees.", need), id, true
}

// identity compares the claim with what the payer has on file. One different
// field is corrected to the payer's own answer. More than one could be another person.
func (x *run) identity() {
	const rule = "patient_identity"
	defer x.slips()
	p, pt := x.payer, &x.t.Patient
	who := ClaimPerson{LastName: pt.LastName, FirstName: pt.FirstName, BirthDate: pt.BirthDate, Sex: pt.Sex}
	if s := p.Subscriber; s != nil {
		who = ClaimPerson{LastName: s.LastName, FirstName: s.FirstName, BirthDate: s.BirthDate, Sex: s.Sex}
	}
	if e := p.Eligibility; e != nil {
		type field struct{ name, ours, theirs string }
		diff, blankAnswer := []field{}, false
		for _, f := range []field{
			{"member_id", p.MemberID, e.MemberID}, {"last_name", who.LastName, e.LastName}, {"first_name", who.FirstName, e.FirstName},
			{"birth_date", string(who.BirthDate), string(e.BirthDate)}, {"sex", who.Sex, e.Sex},
		} {
			if blank(f.theirs) {
				blankAnswer = true
			} else if !strings.EqualFold(strings.ReplaceAll(f.ours, "-", ""), strings.ReplaceAll(f.theirs, "-", "")) {
				diff = append(diff, f)
			}
		}
		switch {
		case len(diff) > 1 || (len(diff) == 1 && blankAnswer):
			names := []string{}
			for _, f := range diff {
				names = append(names, strings.ReplaceAll(f.name, "_", " "))
			}
			x.hold(rule, p.Name+"'s answer differs from the trip record on "+strings.Join(names, " and ")+". The rest of the answer is not enough to prove it is the same person.", "edits")
		case len(diff) == 1:
			f := diff[0]
			x.fix(rule, f.name, f.ours, f.theirs, "The other four details match, so the claim uses "+p.Name+"'s own record from "+string(e.CheckedDate)+".", "edits")
			set := func(last, first *string, birth *Date, sex *string) {
				switch f.name {
				case "last_name":
					*last = e.LastName
				case "first_name":
					*first = e.FirstName
				case "birth_date":
					*birth = e.BirthDate
				case "sex":
					*sex = e.Sex
				}
			}
			if f.name == "member_id" {
				p.MemberID = e.MemberID
			} else if p.Subscriber != nil {
				s := *p.Subscriber
				set(&s.LastName, &s.FirstName, &s.BirthDate, &s.Sex)
				p.Subscriber = &s
			} else {
				set(&pt.LastName, &pt.FirstName, &pt.BirthDate, &pt.Sex)
			}
		}
	}
	if blank(p.MemberID) {
		switch {
		case x.texasComp(): // which wants the Social Security number, or nothing
		case p.Kind == TexasMedicaid && pt.BirthDate != "" && Days(pt.BirthDate, x.t.DateOfService) <= 90:
			x.hold(rule, "The baby has no Medicaid number on file. Until it has one, the claim may go under the mother's number, with \"Boy\" or \"Girl\" and the mother's first name as the first name, and the mother's last name.", "tx-newborn")
		default:
			x.hold(rule, "The member ID for "+p.Name+" is missing.", "edits")
		}
	} else if p.Kind == TexasMedicaid {
		if id := MemberKey(p.MemberID); len(id) != 9 || len(onlyDigits(id)) != 9 {
			x.hold(rule, "The Medicaid number "+p.MemberID+" does not have nine digits.", "tx-comments")
		} else if !strings.Contains("1234567", id[:1]) && !x.b.TestData {
			x.hold(rule, "The Medicaid number "+p.MemberID+" starts with "+id[:1]+". Texas Medicaid's numbers start with 1 to 7.", "tx-comments")
		}
	} else if p.Kind == Medicare {
		id := strings.ToUpper(strings.ReplaceAll(p.MemberID, "-", ""))
		if !mbiFormat.MatchString(id) {
			x.hold(rule, "The Medicare number "+p.MemberID+" does not have the right pattern of letters and digits.", "edits")
		} else if id[0] == '0' && !x.b.TestData {
			x.hold(rule, "The Medicare number starts with 0, which only made-up test numbers do.", "edits")
		}
	}
	if blank(pt.LastName) || blank(pt.FirstName) || pt.BirthDate == "" || !has([]string{"M", "F", "U"}, pt.Sex) {
		x.hold(rule, "The patient's name, birth date or sex is missing.", "edits")
	} else if pt.BirthDate.After(x.t.DateOfService) {
		x.hold(rule, "The patient's birth date is after the trip.", "edits")
	}
	x.pass(rule, "The patient's details match what the payer needs.")
}

var als2Procedures = map[string]string{
	"manual_defibrillation_cardioversion": "manual defibrillation or cardioversion", "endotracheal_intubation": "endotracheal intubation",
	"central_venous_line": "a central venous line", "cardiac_pacing": "cardiac pacing", "chest_decompression": "chest decompression",
	"surgical_airway": "a surgical airway", "intraosseous_line": "an intraosseous line", "prehospital_blood_transfusion": "a blood transfusion before the hospital",
}

func crystalloid(name string) bool {
	n := strings.ToLower(name)
	for _, w := range []string{"dextrose", "d5w", "d10", "d50", "saline", "ringer"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

func (x *run) level() {
	const rule = "level_of_service"
	t := x.t
	if t.Outcome != Transported && t.Outcome != DiedBeforeLoading && t.Outcome != DiedAfterLoading && t.InPlace == nil {
		return
	}
	if unknown(t.Call.EmergencyLine) || (yes(t.Call.EmergencyLine) && unknown(t.Call.ImmediateResponse)) {
		x.hold(rule, "The dispatch record does not say whether this was a 911 call answered at once. That decides emergency or non-emergency.", "level-definitions")
		return
	}
	x.emerg = yes(t.Call.EmergencyLine) && yes(t.Call.ImmediateResponse)
	x.jointResponse(rule)
	pick := func(e, n string) string {
		if x.emerg {
			return e
		}
		return n
	}
	how := pick("It was a 911 call answered at once.", "It was not an immediate response to a 911 call.")
	why, source := "", "level-definitions"

	if t.Outcome == DiedBeforeLoading {
		switch {
		case x.payer == nil:
			return
		case x.medicare() || x.kind() == Tricare:
			x.code, why, source = pick("A0429", "A0428"), "The patient died after dispatch and before loading, so "+x.payer.Name+" pays the basic rate only.", "death"
			if !x.medicare() {
				source = "tricare-pay"
			}
		case x.texas():
			if !x.diedForTexas(rule) {
				return
			}
			why, source = "The patient died after dispatch and before loading. Texas Medicaid pays the base rate and the miles to the pickup.", "tx-death"
		default:
			x.hold(rule, "The patient died before loading. How this payer wants that billed was not confirmed.", "U03")
			return
		}
	} else if s := t.Care.SpecialtyCare; s != nil {
		if unknown(s.BeyondParamedicScope) || blank(s.Provider) || blank(s.Care) {
			x.hold(rule, "Specialty care is charted, but not who gave it, what it was, or whether it was beyond what a paramedic may do.", "level-definitions")
			return
		}
		if yes(s.BeyondParamedicScope) {
			facility := func(k string) bool { return IsHospital(k) || k == "skilled_nursing" || k == "hospital_dialysis" }
			if !facility(t.Origin.Kind) || !facility(t.Destination.Kind) {
				x.hold(rule, "Specialty care transport must run between hospitals or skilled nursing facilities. This trip did not.", "level-manual")
				return
			}
			x.code, why = "A0434", s.Provider+" gave "+s.Care+" on a trip between facilities, beyond what a paramedic may do."
		}
	}
	if x.code == "" {
		x.als(&why, pick)
		if x.heldOn(rule) {
			return
		}
	}
	if x.code == "" {
		x.code, why = pick("A0429", "A0428"), "No care reserved for ALS staff is charted."
	}
	why += " " + how
	if d := t.Draft; d != nil && d.HCPCS != "" && d.HCPCS != x.code {
		x.fix(rule, "hcpcs", d.HCPCS, x.code, why, source, "level-manual")
	}
	if x.payer != nil && !x.medicare() {
		x.note(rule, "The level was judged by Medicare's definitions. This payer's own definitions were not confirmed.", x.planSource())
	}
	x.pass(rule, x.code+". "+why)
}

// als works out ALS2 and ALS1. It holds when a fact that would change the answer is missing.
func (x *run) als(why *string, pick func(e, n string) string) {
	const rule = "level_of_service"
	t := x.t
	for _, p := range t.Care.Procedures {
		if name, ok := als2Procedures[p.Name]; ok {
			if !x.isALS(p.DoneBy) {
				x.hold(rule, "The chart shows "+name+", but not that a paramedic or advanced EMT on this crew did it.", "level-definitions")
				return
			}
			x.code, *why = "A0433", p.DoneBy+" did "+name+", which is on the ALS level 2 list."
			return
		}
	}
	sure, maybe := 0, 0
	for _, m := range t.Care.Medications {
		if m.Route != "iv_push" && m.Route != "iv_infusion" || crystalloid(m.Name) {
			continue
		}
		n := m.Administrations
		if m.Route == "iv_infusion" && n > 1 {
			n = 1 // one continuous infusion is one administration
		}
		if !x.isALS(m.DoneBy) || unknown(m.FullProtocolDose) {
			maybe += n
		} else if yes(m.FullProtocolDose) {
			sure += n
		}
	}
	if sure >= 3 {
		x.code, *why = "A0433", fmt.Sprintf("The chart shows %d separate full IV doses, and three make ALS level 2.", sure)
		return
	}
	if sure+maybe >= 3 {
		x.hold(rule, "There may be three IV doses, which would make ALS level 2. The chart does not show that each was a full protocol dose given by ALS staff.", "level-manual")
		return
	}
	for _, p := range t.Care.Procedures {
		if has(x.a.ALSProcedures, p.Name) && !has(x.a.BLSProcedures, p.Name) && x.isALS(p.DoneBy) {
			x.code, *why = pick("A0427", "A0426"), p.DoneBy+" did an ALS procedure: "+p.Name+"."
			return
		}
	}
	for _, p := range t.Care.Procedures {
		als, bls := has(x.a.ALSProcedures, p.Name), has(x.a.BLSProcedures, p.Name)
		if als == bls {
			x.hold(rule, "The agency's lists do not settle whether \""+p.Name+"\" is reserved for ALS staff in its State.", "level-definitions", "U04")
			return
		}
		if als {
			x.hold(rule, "\""+p.Name+"\" is reserved for ALS staff, but the chart does not show that a paramedic or advanced EMT on this crew did it.", "level-definitions")
			return
		}
	}
	for _, m := range t.Care.Medications {
		if m.Route == "iv_push" || m.Route == "iv_infusion" {
			x.hold(rule, "An IV drug is charted, but no procedure on the agency's ALS list covers it.", "level-definitions", "U04")
			return
		}
	}
	if !blank(t.Care.ALSAssessmentBy) && x.emerg {
		if !x.isALS(t.Care.ALSAssessmentBy) {
			x.hold(rule, "An ALS assessment is charted, but not that a paramedic or advanced EMT on this crew did it.", "level-definitions")
			return
		}
		if unknown(t.Call.ALSAssessmentNeededByCall) {
			x.hold(rule, "A paramedic assessed the patient. The dispatch record does not say whether the reported problem needed an ALS crew to assess it.", "level-definitions")
			return
		}
		if yes(t.Call.ALSAssessmentNeededByCall) {
			x.code, *why = "A0427", "The reported problem needed an ALS crew to assess it, and "+t.Care.ALSAssessmentBy+" did."
		}
	}
}
