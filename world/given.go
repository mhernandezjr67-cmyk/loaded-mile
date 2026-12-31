package world

import (
	"encoding/json"
	"fmt"
	"sort"
)

// M is a JSON object. Go writes its keys in order, so files never differ.
type M = map[string]any

// miles writes tenths of a mile as a plain JSON number.
func miles(tenths int64) json.RawMessage {
	return json.RawMessage(fmt.Sprintf("%d.%d", tenths/10, tenths%10))
}

func clock(minute int) string { minute %= 1440; return fmt.Sprintf("%02d:%02d", minute/60, minute%60) }

func address(street string, t town, zip4 string) M {
	return M{"street": street, "city": t.city, "state": "TX", "zip": t.zip + zip4}
}

// GivenAgency is an agency as the claims part reads it.
func (w *World) GivenAgency(a *Agency) M {
	als, bls := []string{}, []string{}
	for _, k := range sorted(procedures) {
		p := procedures[k]
		if p.als {
			als = append(als, p.name)
		} else {
			bls = append(bls, p.name)
		}
	}
	return M{"agency_id": a.AgencyID, "name": a.Name, "npi": a.NPI, "tax_id": a.TaxID, "taxonomy": taxonomy,
		"address": address(a.Street, a.Town, "0001"), "institution_based": false, "accepts_assignment": true,
		"als_procedures": als, "bls_procedures": bls, "prices_cents": a.Prices}
}

// Answered is an earlier payer's answer, given back to bill the next one.
type Answered struct {
	Date  string
	Lines []M // hcpcs, paid_cents, adjustments
}

// Given is one trip the way the billing office sees it: the truth with every
// flaw that nobody has put right yet. settled says which flaws are.
func (w *World) Given(t *Trip, settled func(kind string) bool, before []Answered) M {
	open := func(kind string) bool { return t.Has(kind) && !settled(kind) }
	p, a := t.Patient, t.Agency
	outcome := "transported"
	switch {
	case !t.transported():
		outcome = "no_transport"
	case t.DiedBeforeLoading:
		outcome = "died_before_loading"
	case t.DiedAfterLoading:
		outcome = "died_after_loading"
	}
	patient := M{"last_name": p.Last, "first_name": p.First, "middle_name": p.Middle, "birth_date": p.Birth, "sex": p.Sex, "address": address(p.Street, p.Town, p.Zip4),
		"weight_lb": p.WeightLb, "esrd": p.ESRD, "facility_resident": p.Home != nil, "under_physician_care": true}
	if p.Home != nil {
		patient["address"] = address(p.Home.Street, p.Home.Town, p.Home.Zip4)
	}
	if p.Basis != "" {
		patient["medicare_basis"] = p.Basis
		if p.Basis == "esrd" {
			patient["esrd_medicare_start"] = fmt.Sprintf("%d-01-01", w.Year-5)
		}
	}
	if t.DiedBeforeLoading || t.DiedAfterLoading {
		patient["death_date"] = t.Date
	}
	g := M{"agency_id": a.AgencyID, "trip_id": t.TripID, "date_of_service": t.Date, "vehicle": "ground", "outcome": outcome, "patient": patient, "patients_on_board": t.onBoard(),
		"origin": placeOf(t.Origin, p), "destination": placeOf(t.Dest, p), "diagnoses": []string{t.Problem.dx}}
	if o := t.With; o != nil {
		x := M{"name": o.Patient.First + " " + o.Patient.Last}
		for _, c := range o.Patient.Covers {
			if c.Payer.Texas() {
				x["medicaid_number"] = c.Member
			}
		}
		if x["medicaid_number"] == nil {
			x["not_a_medicaid_client"] = true
		}
		g["other_patients"] = []M{x}
	}
	scene, leave, arrive := t.times()
	_ = scene
	g["pickup_time"], g["dropoff_time"] = clock(leave), clock(arrive)
	if open("no_pickup_zip") {
		g["origin"].(M)["address"].(M)["zip"] = ""
	}
	call := M{"emergency_line": t.Kind == Emergency || t.Kind == Refusal || t.Kind == Cancelled, "immediate_response": t.Kind == Emergency || t.Kind == Refusal || t.Kind == Cancelled,
		"als_assessment_needed_by_call": t.Problem.als > 40, "scheduled": t.Kind == Dialysis || t.Kind == Discharge, "repetitive": t.Kind == Dialysis}
	if t.AssessedOnly {
		call["als_assessment_needed_by_call"] = true
	}
	if open("dispatch_unknown") {
		call["immediate_response"] = nil
	}
	g["call"] = call

	crew := []M{}
	for i, c := range t.Crew {
		level := c.Level
		if i == 0 && open("crew_level_missing") {
			level = ""
		}
		crew = append(crew, M{"name": c.name(), "level": level})
	}
	g["crew"] = crew
	medic := t.Crew[0].name()
	procs, meds := []M{}, []M{}
	for _, k := range t.Procs {
		procs = append(procs, M{"name": procedures[k].name, "done_by": medic})
	}
	for _, k := range t.Meds {
		m := medicines[k]
		meds = append(meds, M{"name": m.name, "route": m.route, "administrations": 1, "full_protocol_dose": true, "done_by": medic})
	}
	care := M{"procedures": procs, "medications": meds}
	if t.AssessedOnly {
		care["als_assessment_by"] = medic
	}
	if t.Specialty {
		care["specialty_care"] = M{"beyond_paramedic_scope": true, "provider": "Critical care nurse from the hospital", "care": "ventilator and two running heart drugs"}
	}
	g["care"] = care

	g["nearest_appropriate"] = t.NearerMiles == 0
	g["transport_reason"] = "nearest_facility"
	if t.NearerMiles > 0 { // the patient's own doctor works at the farther one
		g["transport_reason"] = "preferred_physician"
	}
	if t.Kind == Transfer {
		g["transport_reason"] = "specialized_care"
	}
	if !t.DiedBeforeLoading && t.transported() {
		m := M{"odometer_at_pickup": miles(t.Odometer), "odometer_at_destination": miles(t.Odometer + t.Miles), "charted_miles": miles(t.Miles)}
		if open("miles_disagree") {
			var n int64
			fmt.Sscan(t.flawAt["miles_disagree"].Note, &n)
			m["charted_miles"] = miles(n)
		}
		if open("no_miles") {
			m = M{}
		}
		g["mileage"] = m
	} else {
		g["mileage"] = M{}
	}
	stuck := !t.emergency() && !t.Has("not_needed") // cannot get up, walk or sit
	need := M{"cannot_get_up_without_help": stuck, "cannot_walk": stuck, "cannot_sit_in_chair": stuck, "moved_by_stretcher": true, "why_other_transport_unsafe": t.Problem.why,
		"unconscious_or_in_shock": t.Problem.dx == "I46.9"}
	if open("no_reason") || t.Has("not_needed") {
		delete(need, "why_other_transport_unsafe")
	}
	g["necessity"] = need
	if t.Origin.Kind == "skilled_nursing" || t.Dest.Kind == "skilled_nursing" {
		stay := M{"part_a_covered": t.FacilityOwes}
		if open("stay_unknown") {
			stay["part_a_covered"] = nil
		}
		g["snf_stay"] = stay
	}
	if t.Problem.crash {
		g["accident"] = M{"kind": "auto", "date": t.Date, "state": "TX"}
	} else if t.Problem.work && len(t.Covers) > 0 && t.Covers[0].Payer.Kind == "workers_comp" {
		g["accident"] = M{"kind": "work", "date": t.Date, "state": "TX"}
	}

	if s := t.PCS; s != nil && !(open("no_pcs")) {
		c := M{"signer_name": s.Signer, "signer_role": s.Role, "signer_employer": "treating_facility", "signer_knows_patient": true, "signed_date": s.Signed, "signed_time": "09:30", "obtained_date": s.Signed, "certifies_necessity": true}
		if s.Role == "attending_physician" {
			c["signer_employer"] = "attending_physician"
		}
		if s.Unavailable {
			c["attending_physician_could_not_sign"] = true
		}
		if open("wrong_pcs_signer") {
			c["signer_name"], c["signer_role"], c["signer_employer"] = t.Crew[1].name(), "social_worker", "ambulance_company"
		}
		g["pcs"] = c
	}
	if f := t.flawAt["no_pcs"]; f != nil && f.Note == "asked" {
		g["pcs_attempts"] = []M{{"date": AddDays(t.Date, 3), "to": p.Doctor, "proof": "signed_return_receipt"}}
	}
	if !open("no_signature") && t.transported() {
		g["signature"] = t.signature()
	}
	kind := "plan"
	if len(t.Covers) > 0 {
		kind = map[string]string{"medicare": "medicare_rsnat", "texas_medicaid": "texas_medicaid"}[t.Covers[0].Payer.Kind]
		if kind == "" {
			kind = "plan"
		}
	}
	if t.Auth != nil && !open("no_authorization") {
		g["authorizations"] = []M{{"kind": kind, "number": t.Auth.Number, "decision": "approved", "valid_from": t.Auth.From, "valid_to": t.Auth.To, "requested_by": "physician"}}
	}
	if t.Kind == Dialysis {
		g["repetitive_one_way_trips_before"] = t.RidesBefore
	}

	payers, order := []M{}, []string{}
	covers := t.Covers
	if !settled("late_medicaid") {
		covers = t.Shown()
	}
	for i, c := range covers {
		x := w.givenPayer(t, i, c, open)
		if t.Added != "" && c.Payer.Kind == "texas_medicaid" {
			x["eligibility_added_date"] = t.Added
		}
		if last, ok := x["_patient_last"]; ok {
			patient["last_name"], patient["birth_date"] = last, x["_patient_birth"]
			delete(x, "_patient_last")
			delete(x, "_patient_birth")
		}
		if i < len(before) {
			lines := []M{}
			lines = append(lines, before[i].Lines...)
			x["adjudication"] = M{"date": before[i].Date, "lines": lines}
		}
		payers = append(payers, x)
		order = append(order, x["name"].(string))
	}
	g["payers"] = payers
	if !t.transported() || len(covers) == 0 {
		return g
	}
	// What the crew or a biller had already coded.
	texas := t.Covers[min(len(before), len(t.Covers)-1)].Payer.Texas()
	lines := t.billed(texas)
	draft := M{"hcpcs": t.Code, "modifiers": lines[0].Mods, "payer_order": order}
	if len(lines) > 1 {
		draft["mileage_units"] = miles(t.Miles)
	}
	if f := t.flawAt["draft_code"]; f != nil {
		draft["hcpcs"] = f.Note
	}
	if f := t.flawAt["draft_miles"]; f != nil && len(lines) > 1 {
		var n int64
		fmt.Sscan(f.Note, &n)
		draft["mileage_units"] = miles(n)
	}
	if t.Has("draft_order") {
		back := []string{}
		for i := len(order) - 1; i >= 0; i-- {
			back = append(back, order[i])
		}
		draft["payer_order"] = back
	}
	g["draft"] = draft
	return g
}

func placeOf(p *Place, who *Patient) M {
	m := M{"kind": p.Kind, "name": p.Name, "address": address(p.Street, p.Town, p.Zip4)}
	if p.Kind == "residence" {
		m["is_patients_home"] = true
	}
	if p.Kind == "hospital" {
		m["npi"] = npi(Roll(1, "hospital", p.Name))
	}
	return m
}

func (t *Trip) signature() M {
	p := t.Patient
	switch t.Sign {
	case "crew":
		_, _, arrive := t.times()
		return M{"kind": "crew", "crew_member": t.Crew[0].name(), "crew_statement_date": t.Date, "why_patient_could_not_sign": "Not awake enough to sign", "nobody_else_could_sign": true,
			"receiving_facility": t.Dest.Name, "received_date": t.Date, "received_time": clock(arrive), "facility_proof": "admission_sheet", "facility_proof_date": t.Date, "assigns_benefits": true, "releases_information": true}
	case "representative":
		who, why := "Sample Guardian "+p.Last, "Too confused to understand the form"
		if p.Guardian != "" {
			who, why = p.adult(), "The patient is a child"
		}
		return M{"kind": "representative", "signer_name": who, "relationship": "arranges_care", "signed_date": t.Date, "authorizes_billing": true, "why_patient_could_not_sign": why, "assigns_benefits": true, "releases_information": true}
	}
	return M{"kind": "patient", "signer_name": p.First + " " + p.Last, "signed_date": t.Date, "authorizes_billing": true, "assigns_benefits": true, "releases_information": true}
}

// Lapsed is the plan shown when old_coverage says the wrong one is on file.
func (w *World) Lapsed(t *Trip) *Payer {
	for _, id := range []string{"LONEPRAIRIE", "GULFMERIDIAN", "CAPROCK"} {
		if id != t.Covers[0].Payer.PayerID {
			return w.payer[id]
		}
	}
	return nil
}

func (w *World) givenPayer(t *Trip, i int, c Cover, open func(string) bool) M {
	p, who, member := c.Payer, t.holderOf(i), c.Member
	right := M{"checked_date": t.Date, "member_id": c.Member, "last_name": who.Last, "first_name": who.First, "birth_date": who.Birth, "sex": who.Sex}
	x := M{"active_on_date_of_service": true}
	if i == 0 {
		typo := false
		for _, k := range []string{"member_id_typo", "two_details_wrong", "unchecked_typo"} {
			if open(k) {
				member, typo = t.flawAt[k].Note, true
			}
		}
		if open("two_details_wrong") {
			who.Birth = AddDays(who.Birth, 1)
		}
		if open("name_typo") {
			who.Last = t.flawAt["name_typo"].Note
		}
		if open("birth_date_typo") {
			who.Birth = t.flawAt["birth_date_typo"].Note
		}
		if open("unchecked_typo") && typo {
			right = nil
		}
		if open("old_coverage") {
			p, member = w.Lapsed(t), "0Z"+c.Member[2:]
			right["member_id"] = member
		}
		if open("coverage_unknown") {
			x["active_on_date_of_service"] = nil
		}
	}
	x["kind"], x["name"], x["office_ally_payer_id"], x["member_id"], x["claim_filing_code"] = p.OutKind(), p.Name, p.ClearingID, member, p.FilingCode
	if right != nil {
		x["eligibility"] = right
	}
	if c.Group != "" {
		x["group_number"] = c.Group
	}
	if t.Patient.Guardian != "" && p.Kind == "commercial" {
		x["subscriber"] = M{"patient_relationship_code": "19", "last_name": who.Last, "first_name": who.First, "birth_date": who.Birth, "sex": who.Sex, "address": address(t.Patient.Street, t.Patient.Town, t.Patient.Zip4)}
	} else if i == 0 && (who.Last != t.Patient.Last || who.Birth != t.Patient.Birth) {
		// A typing mistake sits in the patient's own record, so it shows there.
		x["_patient_last"], x["_patient_birth"] = who.Last, who.Birth
	}
	switch p.Kind {
	case "commercial":
		x["group_plan"] = M{"from_current_employment": true, "employer_size": 400, "multi_employer": false}
		if open("job_unknown") {
			x["group_plan"] = M{"from_current_employment": true, "employer_size": nil, "multi_employer": nil}
		}
		x["texas_regulated_plan"] = true
	case "texas_medicaid":
		x["qmb_only"] = t.Patient.QMBOnly
	case "medicaid_plan":
		x["texas_medicaid_plan"] = true
	case "auto_no_fault", "workers_comp":
		x["covers_this_injury"] = true
	}
	if p.Kind != "medicare" && !p.Texas() { // the state sets the terms of its plans
		x["contract"] = M{"source": "Sample contract " + p.PayerID + "-" + fmt.Sprint(w.Year), "filing_limit_days": p.FilingDays, "authorization_for_non_emergency": p.AuthNeeded, "pcs_for_non_emergency": p.PCSNeeded}
	}
	return x
}

// times gives the minutes when the crew reached the patient, left and arrived.
func (t *Trip) times() (scene, leave, arrive int) {
	scene = t.Minute + 6 + int(t.Miles%17)
	leave = scene + 14 + int(t.Odometer%13)
	arrive = leave + 3 + int(t.Miles)*60/420
	return
}

func sorted[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
