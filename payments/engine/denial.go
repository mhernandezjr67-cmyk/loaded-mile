package engine

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Denial is one refusal, sorted by cause, with what happens next.
type Denial struct {
	DenialID     string   `json:"denial_id"`
	ClaimID      string   `json:"claim_id"`
	AgencyID     string   `json:"agency_id"`
	PayerID      string   `json:"payer_id"`
	TripIDs      []string `json:"trip_ids"`
	LineIDs      []string `json:"line_ids"`
	RemitID      string   `json:"remit_id"`
	DeniedOn     string   `json:"denied_on"`
	Cause        string   `json:"cause"`
	CauseWords   string   `json:"cause_words"`
	Codes        []string `json:"codes"`
	Remarks      []string `json:"remark_codes"`
	Charge       Cents    `json:"denied_charge_cents"`
	Expected     Cents    `json:"expected_cents"`
	NextStep     string   `json:"next_step"`
	Why          string   `json:"why"`
	Deadline     string   `json:"deadline,omitempty"`
	SubmissionID string   `json:"submission_id,omitempty"`
	ApprovalID   string   `json:"approval_id,omitempty"`
	Needed       []string `json:"records_needed"`

	c       *claim
	payer   *Payer
	lines   []*line
	answers []*answer
}

// Next steps for a denial.
const (
	StepCorrect  = "send_corrected_claim"
	StepAppeal   = "appeal"
	StepRecords  = "send_records"
	StepNeed     = "get_records_first"
	StepPerson   = "person_review"
	StepWriteOff = "ask_to_write_off"
	StepPassOn   = "bill_next_payer_or_patient"
	StepWaiting  = "waiting_on_payer"
	StepClosed   = "closed"
)

// Change is one edit to a claim, with the record that supports it.
type Change struct {
	LineID   string   `json:"line_id,omitempty"`
	Field    string   `json:"field"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	Evidence Evidence `json:"evidence"`
}

// Submission is a claim ready to go out: a correction or a second payer's claim.
type Submission struct {
	SubmissionID string       `json:"submission_id"`
	Kind         string       `json:"kind"` // new_claim, replacement_claim, reopening, next_payer, records
	ClaimID      string       `json:"claim_id"`
	AgencyID     string       `json:"agency_id"`
	PayerID      string       `json:"payer_id"`
	PayerClaimNo string       `json:"payer_claim_number,omitempty"`
	SendBy       string       `json:"send_by,omitempty"`
	Status       string       `json:"status"`
	Changes      []Change     `json:"changes,omitempty"`
	Attachments  []string     `json:"attachments,omitempty"`
	Claim        Claim        `json:"claim"`
	PriorPayers  []PriorPayer `json:"prior_payers,omitempty"`
	AskCents     Cents        `json:"ask_cents,omitempty"`
}

func (e *engine) findDenials() {
	for _, c := range e.claims {
		groups := map[string]*Denial{}
		for _, l := range c.lines {
			for _, a := range l.answers {
				if !a.standing() || a.sum(adjDenial) == 0 || l.paidByOther(a) {
					continue
				}
				cause := causeOf(a.adjs, a.remarks)
				key := a.payer.PayerID + "\x00" + cause + "\x00" + a.rs.id
				d := groups[key]
				if d == nil {
					d = &Denial{ClaimID: c.ClaimID, AgencyID: c.AgencyID, PayerID: a.payer.PayerID, RemitID: a.rs.id, DeniedOn: a.date, Cause: cause, CauseWords: causeWords[cause],
						Codes: []string{}, Remarks: []string{}, Needed: []string{}, c: c, payer: a.payer}
					groups[key] = d
					e.out.Denials = append(e.out.Denials, d)
				}
				d.lines, d.answers = append(d.lines, l), append(d.answers, a)
				d.LineIDs = append(d.LineIDs, l.LineID)
				for _, x := range a.adjs {
					if sortOf(x) == adjDenial {
						d.Charge += x.Amount
						if !slices.Contains(d.Codes, x.Tag()) {
							d.Codes = append(d.Codes, x.Tag())
						}
					}
				}
				for _, r := range a.remarks {
					if !slices.Contains(d.Remarks, r) {
						d.Remarks = append(d.Remarks, r)
					}
				}
				if a.rated && a.expected > a.paid+a.sum(adjCostShare) {
					d.Expected += a.expected - a.paid - a.sum(adjCostShare)
				}
			}
		}
	}
	for _, d := range e.out.Denials {
		d.TripIDs = tripsOf(d.lines)
		d.DenialID = e.hash("dn", d.ClaimID, d.PayerID, d.Cause, d.RemitID)
		e.work(d)
	}
}

// paidByOther is true when a denial no longer matters because a payer that
// comes later in line has settled the charge.
func (l *line) paidByOther(a *answer) bool {
	return slices.ContainsFunc(l.answers, func(o *answer) bool {
		return o.payer != a.payer && o.standing() && o.paid > 0 && o.sum(adjDenial) == 0 && o.sum(adjPriorPayer) == 0
	})
}

// clerical says how this payer takes a fix. Medicare will not accept a
// replacement claim: a rejected claim is sent new, a processed one is reopened.
func (d *Denial) clerical() (kind, by string) {
	filed := addDays(d.c.serviceDate(), d.payer.FilingDays)
	if slices.Contains(d.Remarks, "MA130") {
		return "new_claim", filed
	}
	fix := addDays(d.DeniedOn, d.payer.CorrectionDays)
	if d.payer.Kind == Medicare {
		return "reopening", fix
	}
	return "replacement_claim", fix
}

func (e *engine) work(d *Denial) {
	var open Cents
	for i, l := range d.lines {
		open += max(0, min(l.owed, d.answers[i].sum(adjDenial)))
	}
	if open == 0 {
		d.NextStep, d.Why = StepClosed, "Nothing is open on these lines any more."
		return
	}
	if v := d.c.coverage(d.PayerID); v != nil && v.SubmittedOn > d.DeniedOn {
		d.NextStep, d.Why = StepWaiting, "A newer claim went to this payer on "+v.SubmittedOn+". It has not answered that one yet."
		return
	}
	switch d.Cause {
	case CauseDuplicate:
		e.workDuplicate(d)
	case CauseLate:
		e.workLate(d)
	case CauseEligibility, CauseOtherPayer, CauseMemberID:
		e.workCoverage(d)
	case CauseAuthorization:
		e.workAuthorization(d)
	case CauseNeed:
		e.workNeed(d)
	case CauseModifier:
		e.workModifier(d)
	case CausePickup:
		e.workAddress(d)
	case CauseDiagnosis:
		e.workDiagnosis(d)
	case CauseRecords:
		e.workRecords(d)
	case CauseLevel:
		e.workLevel(d)
	case CauseFacility:
		e.workFacility(d)
	case CauseNotCovered:
		if !slices.ContainsFunc(d.Codes, func(s string) bool { return !strings.HasPrefix(s, "PR-") }) {
			d.NextStep, d.Why = StepPassOn, "The payer says the patient's plan does not cover this. It moves on to the next payer, and then to the legal check for the patient."
			return
		}
		d.person("The payer holds the agency responsible, not the patient. A person should read the plan's rule before anyone writes this off.")
	case CauseOtherParty:
		d.person("Find the auto, liability or work-injury insurer. The patient is not billed while another party may owe this.")
	case CauseProvider:
		d.person("Check the agency's enrollment and NPI with this payer. The claim itself may be fine.")
	default:
		d.person("The codes do not say enough to fix this safely. Call the payer.")
	}
}

// because explains a correction. A write-off that replaced it keeps its own words.
func (d *Denial) because(why string) {
	if d.NextStep == StepCorrect {
		d.Why = why
	}
}

func (d *Denial) person(why string) { d.NextStep, d.Why = StepPerson, why }

func (d *Denial) need(what ...string) {
	d.NextStep, d.Why = StepNeed, "The records on file do not support a fix or an appeal yet."
	d.Needed = append(d.Needed, what...)
	d.Deadline = addDays(d.DeniedOn, d.payer.AppealDays)
}

func (e *engine) workDuplicate(d *Denial) {
	// The other leg of a round trip looks like a duplicate to a payer.
	c := d.c
	mine := tripsOf(d.lines)
	var others []string
	for _, x := range append([]*claim{c}, c.siblings...) {
		for _, t := range x.Trips {
			if !slices.Contains(mine, t.TripID) && t.ServiceDate == c.trip(mine[0]).ServiceDate {
				others = append(others, t.TripID)
			}
		}
	}
	if len(others) == 0 {
		d.person("No payment for this claim is on the books, and no other trip explains the duplicate. Ask the payer which claim it already has.")
		return
	}
	a, okA, bad := e.proof(mine[0], DocRunReport, "pickup_time")
	if !okA {
		d.need(cmp.Or(bad, "a run report for trip "+mine[0]+" that shows the pick-up time"))
		return
	}
	for _, id := range others {
		if b, ok, _ := e.proof(id, DocRunReport, "pickup_time"); ok && b.Value != a.Value {
			e.appeal(d, []Evidence{a, b}, fmt.Sprintf("These are two separate trips on the same day, not one trip billed twice. The run reports show pick-up times of %s and %s.", a.Value, b.Value))
			return
		}
	}
	d.need("a run report for trip " + others[0] + " that shows a different pick-up time")
}

func (e *engine) workLate(d *Denial) {
	last := addDays(d.c.serviceDate(), d.payer.FilingDays)
	for _, id := range d.TripIDs {
		ev, ok, bad := e.proof(id, DocAcceptance, "accepted_on")
		if bad != "" && !ok {
			d.need(bad)
			return
		}
		if who, named, _ := e.proof(id, DocAcceptance, "accepted_by"); ok && validDate(ev.Value) && ev.Value <= last && named && who.Value == d.PayerID {
			e.appeal(d, []Evidence{ev, who}, fmt.Sprintf("The claim was on time. %s accepted it on %s. The filing limit of %d days ended on %s.", d.payer.Name, ev.Value, d.payer.FilingDays, last))
			return
		}
	}
	e.writeOff(d, "The claim was filed late, and nothing on file shows an earlier filing the payer accepted. The patient cannot be billed for the agency's delay.")
}

func (e *engine) workCoverage(d *Denial) {
	id := d.TripIDs[0]
	get := func(field string) (Evidence, bool) {
		ev, ok, _ := e.proof(id, DocEligibility, field)
		return ev, ok
	}
	if slices.Contains(d.Remarks, "N4") || slices.Contains(d.Remarks, "MA04") {
		if prior := e.priorPayers(d.c, d.c.coverage(d.PayerID).Rank); len(prior) > 0 {
			s := e.submission(d, d.c.copy(), nil)
			s.PriorPayers = prior
			d.because("The payer wanted the first payer's answer. It is on the books, so the claim goes back with it.")
			return
		}
	}
	member, hasMember := get("member_id")
	payer, hasPayer := get("active_payer_id")
	switch {
	case hasPayer && payer.Value != d.PayerID && e.payer[payer.Value] != nil && hasMember:
		e.moveToPayer(d, payer, member, get)
	case hasMember && loose(member.Value) != loose(d.c.coverage(d.PayerID).MemberID) && (!hasPayer || payer.Value == d.PayerID):
		c := d.c.copy()
		v := c.coverageIn(d.PayerID)
		from := v.MemberID
		v.MemberID = member.Value
		e.submission(d, c, []Change{{Field: "member_id", From: from, To: member.Value, Evidence: member}})
		d.because("The eligibility answer shows a different member ID.")
	case hasPayer && payer.Value == d.PayerID && d.Cause == CauseEligibility:
		e.appeal(d, []Evidence{payer}, fmt.Sprintf("Your own eligibility answer shows the patient was covered on %s.", d.c.serviceDate()))
	default:
		if none, ok := get("no_other_coverage"); ok && d.Cause == CauseEligibility {
			d.NextStep, d.Why = StepPassOn, "A coverage search found nothing else active ("+none.DocID+"). It moves on to the legal check for the patient."
			return
		}
		d.need("an eligibility answer for " + d.c.serviceDate() + " that names the active payer and member ID")
	}
}

// moveToPayer prepares a claim for the payer that really comes first.
func (e *engine) moveToPayer(d *Denial, payer, member Evidence, get func(string) (Evidence, bool)) {
	right, wrong := e.payer[payer.Value], d.c.coverage(d.PayerID)
	if v := d.c.coverage(right.PayerID); v != nil && v.Rank < wrong.Rank {
		d.person("The right first payer is already on the claim. Check why this payer was billed out of turn.")
		return
	}
	by := addDays(d.c.serviceDate(), right.FilingDays)
	if by < e.in.AsOf {
		d.person(fmt.Sprintf("%s covers the patient, but its %d days from the trip ended on %s. Ask whether it counts from this denial instead.", right.Name, right.FilingDays, by))
		return
	}
	rules, _ := get("plan_rules")
	list := []Coverage{{Rank: 1, PayerID: right.PayerID, MemberID: member.Value, PlanRules: cmp.Or(rules.Value, "unknown")}}
	replaces, _ := get("replaces_payer")
	c := d.c.copy()
	for _, v := range c.Coverages {
		// A plan that was not active that day does not stay on as second payer.
		if v.PayerID == right.PayerID || v.PayerID == d.PayerID && (d.Cause != CauseOtherPayer || replaces.Value == "yes") {
			continue
		}
		v.Rank, v.SubmittedOn = len(list)+1, ""
		list = append(list, v)
	}
	c.Coverages = list
	e.submitAs(d, c, []Change{
		{Field: "first payer", From: d.PayerID, To: right.PayerID, Evidence: payer},
		{Field: "member_id", From: wrong.MemberID, To: member.Value, Evidence: member},
	}, "new_claim", right.PayerID, by)
	d.because(fmt.Sprintf("The eligibility answer shows %s covers the patient on that date.", right.Name))
}

func (e *engine) workAuthorization(d *Denial) {
	id := d.TripIDs[0]
	day := d.c.trip(id).ServiceDate
	if n, ok, bad := e.proof(id, DocAuthorization, "authorization_number"); ok {
		from, okF, _ := e.proof(id, DocAuthorization, "valid_from")
		to, okT, _ := e.proof(id, DocAuthorization, "valid_to")
		switch {
		case !okF || !okT || from.Value > day || to.Value < day:
			d.need("an authorization that covers " + day)
		case n.Value != d.c.AuthorizationNumber:
			c := d.c.copy()
			c.AuthorizationNumber = n.Value
			e.submission(d, c, []Change{{Field: "authorization_number", From: d.c.AuthorizationNumber, To: n.Value, Evidence: n}})
			d.because("An authorization that covers the trip is on file, and its number was not on the claim.")
		default:
			e.appeal(d, []Evidence{n, from, to}, fmt.Sprintf("Authorization %s was on the claim and covers %s to %s.", n.Value, from.Value, to.Value))
		}
		return
	} else if bad != "" {
		d.need(bad)
		return
	}
	if d.c.Emergency {
		if ev, ok, _ := e.proof(id, DocDispatch, "emergency"); ok {
			list := []Evidence{ev}
			if r, ok, _ := e.proof(id, DocRunReport, "medical_need"); ok {
				list = append(list, r)
			}
			e.appeal(d, list, "This was an emergency response. An emergency cannot wait for prior authorization.")
			return
		}
		d.need("the dispatch record that shows the emergency call")
		return
	}
	d.need("an authorization that covers " + day + ", or the payer's rule for approving a trip afterwards")
}

func (e *engine) workNeed(d *Denial) {
	// An emergency trip with a signed notice, or any trip without one, is the
	// agency's to prove. The patient gate looks at this again on its own.
	var list []Evidence
	for _, id := range d.TripIDs {
		t := d.c.trip(id)
		run, ok, bad := e.proof(id, DocRunReport, "medical_need")
		if !ok {
			d.need(cmp.Or(bad, "a run report for trip "+id+" that says why an ambulance was needed"))
			continue
		}
		list = append(list, run)
		if d.c.Emergency {
			ev, ok, _ := e.proof(id, DocDispatch, "emergency")
			if !ok {
				d.need("the dispatch record for trip " + id)
				continue
			}
			list = append(list, ev)
		} else if isMedicareKind(d.payer.Kind) || d.payer.Kind == Medicaid {
			ev, ok, missing := e.certified(t)
			if !ok {
				d.need(missing)
				continue
			}
			list = append(list, ev)
		}
	}
	if len(d.Needed) > 0 {
		return
	}
	e.appeal(d, list, "The records show the patient could not safely travel any other way.")
}

func (e *engine) workModifier(d *Denial) {
	c := d.c.copy()
	var changes []Change
	var same []Evidence
	for _, l := range d.lines {
		from, okA, badA := e.proof(l.TripID, DocRunReport, "origin_type")
		to, okB, badB := e.proof(l.TripID, DocRunReport, "destination_type")
		if !okA || !okB {
			d.need(cmp.Or(badA, badB, "a run report for trip "+l.TripID+" that names the pick-up and drop-off places"))
			return
		}
		want, have := from.Value+to.Value, place(l.Modifiers)
		if place([]string{want}) == "" {
			d.need("a valid pick-up and drop-off place for trip " + l.TripID)
			return
		}
		if want == have {
			same = append(same, from, to)
			continue
		}
		n := c.lineIn(l.LineID)
		n.Modifiers = append([]string{want}, slices.DeleteFunc(slices.Clone(n.Modifiers), func(m string) bool { return m == have })...)
		ev := from
		ev.Field, ev.Value = "origin_type and destination_type", want
		if to.Quote != from.Quote {
			ev.Quote = from.Quote + " / " + to.Quote
		}
		changes = append(changes, Change{l.LineID, "modifier", have, want, ev})
		if t := c.tripIn(l.TripID); t != nil {
			t.Origin, t.Destination = from.Value, to.Value
		}
	}
	if len(changes) > 0 {
		e.submission(d, c, changes)
		d.because("The run report names the places, and the modifier on the claim does not match them.")
		return
	}
	if slices.Contains(d.Remarks, "MA130") {
		d.person("The claim already matches the run report, and this payer takes no appeal on a rejected claim. Ask what it read.")
		return
	}
	e.appeal(d, same, "The modifier on the claim is the one the run report supports.")
}

func (e *engine) workAddress(d *Denial) {
	var changes []Change
	for _, id := range d.TripIDs {
		up, okA, badA := e.proof(id, DocRunReport, "pickup_address")
		off, okB, badB := e.proof(id, DocRunReport, "dropoff_address")
		if !okA || !okB {
			d.need(cmp.Or(badA, badB, "a run report for trip "+id+" with the full pick-up and drop-off addresses"))
			return
		}
		changes = append(changes, Change{Field: "pickup_address, trip " + id, To: up.Value, Evidence: up}, Change{Field: "dropoff_address, trip " + id, To: off.Value, Evidence: off})
	}
	e.submission(d, d.c.copy(), changes)
	d.because("The run report has both addresses.")
}

func (e *engine) workDiagnosis(d *Denial) {
	ev, ok, bad := e.proof(d.TripIDs[0], DocRunReport, "diagnosis_codes")
	if !ok {
		d.need(cmp.Or(bad, "a run report whose findings support a diagnosis code"))
		return
	}
	want := strings.Split(ev.Value, ",")
	if slices.Equal(want, d.c.Diagnoses) {
		d.person("The claim already carries the diagnosis the run report supports. A coder should look at it.")
		return
	}
	c := d.c.copy()
	c.Diagnoses = want
	e.submission(d, c, []Change{{Field: "diagnosis_codes", From: strings.Join(d.c.Diagnoses, ","), To: ev.Value, Evidence: ev}})
	d.because("The run report supports a different diagnosis than the claim carried.")
}

func (e *engine) workRecords(d *Denial) {
	var ids []string
	for _, id := range d.TripIDs {
		var run bool
		for _, doc := range e.docs[id] {
			if slices.Contains([]string{DocRunReport, DocDispatch, DocPCS, DocAuthorization}, doc.Kind) {
				ids = append(ids, doc.DocID)
				run = run || doc.Kind == DocRunReport
			}
		}
		if !run {
			d.need("the run report for trip " + id)
		}
		if !d.c.Emergency && (isMedicareKind(d.payer.Kind) || d.payer.Kind == Medicaid) {
			if _, ok, missing := e.certified(d.c.trip(id)); !ok {
				d.need(missing)
			}
		}
	}
	if len(d.Needed) > 0 {
		return
	}
	s := e.submission(d, d.c.copy(), nil)
	s.Kind, s.Attachments = "records", ids
	if d.NextStep == StepCorrect {
		d.NextStep, d.Why = StepRecords, "Everything the payer asked for is on file."
	}
}

func (e *engine) workLevel(d *Denial) {
	var changes []Change
	var same []Evidence
	c := d.c.copy()
	for _, l := range d.lines {
		if isMileage(l.Code) {
			ev, ok, bad := e.proof(l.TripID, DocRunReport, "loaded_miles_tenths")
			n, err := strconv.ParseInt(ev.Value, 10, 64)
			if !ok || err != nil || n <= 0 {
				d.need(cmp.Or(bad, "a run report for trip "+l.TripID+" with the loaded miles"))
				return
			}
			if n == l.UnitsTenths {
				same = append(same, ev)
				continue
			}
			x := c.lineIn(l.LineID)
			x.UnitsTenths, x.Charge = n, roundDiv(int64(l.Charge)*n, l.UnitsTenths)
			changes = append(changes, Change{l.LineID, "units_tenths", fmt.Sprint(l.UnitsTenths), fmt.Sprint(n), ev},
				Change{l.LineID, "charge_cents", fmt.Sprint(int64(l.Charge)), fmt.Sprint(int64(x.Charge)), ev})
			continue
		}
		ev, ok, bad := e.proof(l.TripID, DocRunReport, "level_supported")
		if !ok {
			d.need(cmp.Or(bad, "a run report for trip "+l.TripID+" that shows the care given"))
			return
		}
		if ev.Value == l.Code {
			same = append(same, ev)
			continue
		}
		// The records support a different level. A person decides, because changing
		// it changes what the agency says it did.
		d.person(fmt.Sprintf("The run report supports %s, not the %s that was billed. A coder should confirm it before the claim changes.", ev.Value, l.Code))
		return
	}
	if len(changes) > 0 {
		e.submission(d, c, changes)
		d.because("The run report shows different loaded miles than the claim.")
		return
	}
	e.appeal(d, same, "The run report supports the level and the miles that were billed.")
}

func (e *engine) workFacility(d *Denial) {
	id := d.TripIDs[0]
	if ev, ok, _ := e.proof(id, DocAdmission, "not_inpatient"); ok && ev.Value == "yes" {
		e.appeal(d, []Evidence{ev}, "The patient was not an inpatient at the time of the trip, so no facility stay covers it.")
		return
	}
	if ev, ok, _ := e.proof(id, DocAdmission, "inpatient_at"); ok {
		d.person("The admission record shows an inpatient stay at " + ev.Value + ". Bill the facility, not the patient.")
		return
	}
	d.need("the hospital or nursing facility's record of whether the patient was admitted at the time of the trip")
}

// submission prepares a corrected claim for the payer that denied it.
func (e *engine) submission(d *Denial, c Claim, changes []Change) *Submission {
	kind, by := d.clerical()
	return e.submitAs(d, c, changes, kind, d.PayerID, by)
}

// submitAs files the submission, unless the deadline has passed.
func (e *engine) submitAs(d *Denial, c Claim, changes []Change, kind, payerID, by string) *Submission {
	s := &Submission{Kind: kind, ClaimID: d.ClaimID, AgencyID: d.AgencyID, PayerID: payerID, SendBy: by, Status: "ready_to_send", Changes: changes, Claim: c}
	if v := c.coverageIn(payerID); v != nil {
		v.SubmittedOn = ""
	}
	if payerID == d.PayerID {
		for _, a := range d.answers {
			s.PayerClaimNo = cmp.Or(s.PayerClaimNo, a.payerClaimNo)
		}
	}
	s.SubmissionID = e.hash("sb", d.DenialID, kind, payerID)
	if by < e.in.AsOf {
		e.writeOff(d, "The records support a fix, but the payer's deadline of "+by+" has passed.")
		return s
	}
	d.NextStep, d.Deadline, d.SubmissionID = StepCorrect, by, s.SubmissionID
	e.out.Corrected = append(e.out.Corrected, s)
	return s
}

func (c *claim) copy() Claim {
	b, _ := json.Marshal(c.Claim)
	var out Claim
	_ = json.Unmarshal(b, &out)
	return out
}

func (c *Claim) coverageIn(id string) *Coverage {
	for i := range c.Coverages {
		if c.Coverages[i].PayerID == id {
			return &c.Coverages[i]
		}
	}
	return nil
}

func (c *Claim) lineIn(id string) *ClaimLine {
	for i := range c.Lines {
		if c.Lines[i].LineID == id {
			return &c.Lines[i]
		}
	}
	return &ClaimLine{}
}

func (c *Claim) tripIn(id string) *Trip {
	for i := range c.Trips {
		if c.Trips[i].TripID == id {
			return &c.Trips[i]
		}
	}
	return nil
}
