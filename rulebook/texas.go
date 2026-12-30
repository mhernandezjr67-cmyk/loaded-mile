package rulebook

import (
	"fmt"
	"strings"
)

// alternative reports a trip that ends somewhere other than an emergency
// department after an emergency call, or treatment at the scene.
func (x *asker) alternative() bool {
	r := x.use("texas_medicaid.modifiers.route")
	return x.t.Destination != "" && has(param[[]string](r, "alternative"), x.t.Destination)
}

func (x *asker) inPlace() bool {
	r := x.use("texas_medicaid.level.treatment_in_place")
	return x.t.Destination == param[string](r, "destination")
}

func (x *asker) texasDied() {
	switch {
	case x.t.PatientDied == diedBeforeDispatch:
		x.use("texas_medicaid.level.death")
		x.person("Texas Medicaid covers the trip if the death was pronounced after the ambulance was called, and not if before. The record says only that it was before dispatch.")
		panic(stop{})
	case x.neverLoaded():
		x.use("texas_medicaid.level.death")
		x.person("The patient died after the call and before loading. The handbook covers the base rate and the miles to the pickup, but does not name the code. A person must bill this one.")
		panic(stop{})
	}
}

func (x *asker) texasLevel() string {
	t := x.t
	x.checkWords()
	x.need(t.Vehicle != "", "vehicle")
	x.halt()
	x.texasDied()
	code := ""
	switch {
	case t.Vehicle != "ground":
		code = param[map[string]string](x.use("texas_medicaid.level.air"), "codes")[t.Vehicle]
	case t.Destination != "" && x.alternative():
		r := x.use("texas_medicaid.level.treatment_in_place")
		x.need(t.EmergencyResponse != nil, "emergency_response")
		x.need(t.ALSIntervention != nil, "als_intervention")
		if no(t.ALSIntervention) {
			x.need(t.ALSAssessment != nil, "als_assessment")
		}
		x.halt()
		if no(t.EmergencyResponse) {
			x.person("Treatment at the scene and other destinations are only for trips that began with a 9-1-1 or similar call.")
			panic(stop{})
		}
		codes := param[map[string]string](x.use("texas_medicaid.level.ground"), "codes")
		code = codes["bls_emergency"]
		if yes(t.ALSIntervention) || yes(t.ALSAssessment) {
			code = codes["als1_emergency"]
		}
		if !has(param[[]string](r, "codes"), code) {
			x.refuse("The handbook does not list " + code + " for this kind of trip.")
		}
		x.say("Trips to another destination and treatment at the scene use an emergency code.")
	default:
		code = x.ground(TexasMedicaid, t.EmergencyCondition, "emergency_condition")
	}
	x.a.Result["billable"], x.a.Result["hcpcs"] = true, code
	return code
}

func (x *asker) texasMileage() (code string, units Miles) {
	x.checkWords()
	x.need(x.t.Vehicle != "", "vehicle")
	x.halt()
	x.texasDied()
	r := x.use("texas_medicaid.mileage.actual")
	if x.inPlace() {
		x.say("The patient was treated at the scene. Mileage is not payable.")
		x.a.Result["units"] = "0"
		return "", 0
	}
	m := x.covered("texas_medicaid.destination.emergency")
	if m%1000 != 0 {
		x.use("texas_medicaid.mileage.part_miles")
	}
	code = param[map[string]string](r, "codes")[x.t.Vehicle]
	x.a.Result["hcpcs"], x.a.Result["units"], x.a.Result["covered_miles"] = code, m.String(), m.String()
	return code, m
}

// texasEmergency reports whether the claim is billed as an emergency.
func (x *asker) texasEmergency() bool {
	if x.t.Destination != "" && x.alternative() {
		return true
	}
	x.need(x.t.EmergencyCondition != nil, "emergency_condition")
	x.halt()
	return yes(x.t.EmergencyCondition)
}

func (x *asker) texasModifiers() {
	t := x.t
	x.checkWords()
	x.texasDied()
	r := x.use("texas_medicaid.modifiers.route")
	route := x.route(r)
	if !has(param[[]string](r, "destinations"), t.Destination) && !has(param[[]string](r, "alternative"), t.Destination) {
		x.refuse(fmt.Sprintf("%q is not a destination letter Texas Medicaid lists for this date.", t.Destination))
	}
	x.need(t.PatientsOnBoard > 0, "patients_on_board")
	x.halt()
	if x.inPlace() {
		if o := param[[]string](x.use("texas_medicaid.level.treatment_in_place"), "origins"); !has(o, t.Origin) {
			x.refuse(route + " is not a treatment in place pair the handbook lists.")
		}
	}
	mods := []string{route}
	if x.texasEmergency() {
		mods = append(mods, param[string](x.use("texas_medicaid.modifiers.emergency"), "modifier"))
		x.say("ET goes on every line of the claim.")
	}
	if t.PatientsOnBoard > 1 {
		mods = append(mods, param[string](x.use("texas_medicaid.modifiers.multiple"), "modifier"))
		x.say("List the other clients' names and Medicaid numbers, or \"Not a Medicaid client\".")
	}
	x.a.Result["modifiers"] = mods
}

func (x *asker) texasDestination() {
	t := x.t
	x.texasDied()
	x.need(t.Origin != "", "origin")
	x.need(t.Destination != "", "destination")
	x.need(t.HospitalInpatient != nil, "hospital_inpatient")
	x.halt()
	covered := func(yes bool, why string) {
		x.a.Result["covered"] = yes
		x.say(why)
	}
	if yes(t.HospitalInpatient) {
		x.use("texas_medicaid.destination.inpatient")
		covered(false, "The client was a hospital inpatient. The hospital stay already pays for this trip.")
		return
	}
	if x.alternative() {
		covered(true, "Treatment at the scene or another suitable destination is covered after a 9-1-1 or similar call.")
		return
	}
	if !x.texasEmergency() {
		x.use("texas_medicaid.destination.nonemergency")
		covered(true, "Nonemergency trips are covered when prior authorization shows that no other transport is safe.")
		return
	}
	r := x.use("texas_medicaid.destination.emergency")
	x.need(t.NearestAppropriate != nil, "nearest_appropriate")
	x.halt()
	if t.Origin == "H" && t.Destination != "H" && t.Destination != "I" {
		x.person("An emergency trip from a hospital must go to another hospital or a transfer point (" + strings.Join(param[[]string](r, "hospital_transfers"), ", ") + ").")
		return
	}
	if t.Destination != "H" && t.Destination != "I" {
		x.person("Emergency trips go to a medical facility equipped for the patient. A person must confirm that this destination is one.")
		return
	}
	if yes(t.NearestAppropriate) {
		covered(true, "An emergency trip to the nearest facility equipped for the patient.")
	} else {
		covered(true, "Covered, but mileage is limited to the nearest facility equipped for the patient.")
	}
}

func (x *asker) texasPCS() {
	t := x.t
	r := x.use("texas_medicaid.pcs.request_form")
	set := func(required, met bool, why string) {
		x.a.Result["required"], x.a.Result["met"] = required, met
		x.say(why)
		if !met {
			x.person("The claim must wait or a person must review it.")
		}
	}
	if x.texasEmergency() {
		set(false, true, "Emergency trips need no signed form.")
		return
	}
	x.need(t.QMBOnly != nil, "qmb_only")
	x.halt()
	if yes(t.QMBOnly) {
		x.use("texas_medicaid.prior_auth.qmb")
		set(false, true, "Clients who have only Qualified Medicare Beneficiary coverage do not need Medicaid authorization.")
		return
	}
	a := t.Authorization
	x.need(a != nil && a.Kind != "", "authorization.kind")
	x.need(a != nil && a.SignerRole != "", "authorization.signer_role")
	x.need(a != nil && a.SignedDate != "", "authorization.signed_date")
	x.halt()
	if !has([]string{"one_time", "recurring", "exception"}, a.Kind) {
		x.refuse(fmt.Sprintf("authorization.kind is %q. It must be one_time, recurring or exception.", a.Kind))
	}
	switch {
	case !has(param[[]string](r, a.Kind), a.SignerRole):
		set(true, false, "The authorization form was signed by someone the handbook does not accept for this kind of request.")
	case a.SignedDate > x.q.TripDate:
		set(true, false, "The form was signed after the trip. TMHP denies those, and will not accept the form on appeal.")
	default:
		set(true, true, "Texas Medicaid uses the signed Nonemergency Ambulance Prior Authorization Request form. It was signed in time by an accepted person.")
	}
}

func (x *asker) texasSignature() {
	x.use("texas_medicaid.signature.patient")
	x.need(x.t.PaperClaim != nil, "paper_claim")
	x.halt()
	x.a.Result["patient_signature_required"], x.a.Result["met"] = false, true
	x.say("TMHP processes the claim without the patient's signature.")
	if yes(x.t.PaperClaim) {
		x.use("texas_medicaid.signature.provider")
		x.need(x.t.Signature != nil && x.t.Signature.ProviderSigned != nil, "signature.provider_signed")
		x.halt()
		if no(x.t.Signature.ProviderSigned) {
			x.a.Result["met"] = false
			x.person("A paper claim must carry the provider's signature.")
		}
	}
}

func (x *asker) texasPriorAuth() {
	t := x.t
	set := func(needed string, met bool, why string) {
		x.a.Result["needed"], x.a.Result["met"] = needed, met
		x.say(why)
		if !met {
			x.person("The claim must wait or a person must review it.")
		}
	}
	a := t.Authorization
	approved := a != nil && a.Number != "" && a.Decision == "approved"
	if x.texasEmergency() {
		x.need(t.OutOfStateTrip != nil, "out_of_state_trip")
		x.halt()
		r := x.use("texas_medicaid.prior_auth.out_of_state")
		if yes(t.OutOfStateTrip) {
			x.need(t.ProviderNearTexas != nil, "provider_near_texas_border")
			x.halt()
			if no(t.ProviderNearTexas) {
				set("yes", approved, fmt.Sprintf("Emergency trips out of state need authorization unless the provider is within %d miles of the Texas border.", param[int](r, "border_miles")))
				return
			}
			x.person("The handbook says every emergency trip out of state needs authorization and also excuses providers near the border. A person must check with TMHP.")
			return
		}
		set("no", true, "Emergency trips billed with ET need no prior authorization.")
		return
	}
	x.need(t.QMBOnly != nil, "qmb_only")
	x.halt()
	if yes(t.QMBOnly) {
		x.use("texas_medicaid.prior_auth.qmb")
		set("no", true, "Clients who have only Qualified Medicare Beneficiary coverage do not need Medicaid authorization.")
		return
	}
	r := x.use("texas_medicaid.prior_auth.nonemergency")
	if !approved {
		set("yes", false, "Every nonemergency trip needs an approved authorization number. There is none.")
		return
	}
	x.need(a.Kind != "", "authorization.kind")
	x.need(a.RequestedDate != "", "authorization.requested_date")
	x.need(a.ValidFrom != "", "authorization.valid_from")
	x.need(a.ValidTo != "", "authorization.valid_to")
	x.halt()
	days, late := param[int](r, "recurring_days"), param[int](r, "late_business_days")
	last := x.q.TripDate
	for i := 0; i < late; i++ {
		last = x.texasNextBusinessDay(last.AddDays(1))
	}
	switch {
	case x.q.TripDate < a.ValidFrom || x.q.TripDate > a.ValidTo:
		set("yes", false, "The authorization does not cover the trip date.")
	case a.Kind == "one_time" && a.RequestedDate > last:
		set("yes", false, "A one-time request must reach TMHP by the next business day after the trip.")
	case a.Kind != "one_time" && a.RequestedDate > x.q.TripDate:
		set("yes", false, "A recurring request must be sent before the trip.")
	case a.Kind == "recurring" && a.ValidFrom.daysUntil(a.ValidTo) > days:
		set("yes", false, fmt.Sprintf("A recurring authorization lasts at most %d days without an exception.", days))
	default:
		set("yes", true, "The authorization is approved and covers the trip date.")
	}
}
