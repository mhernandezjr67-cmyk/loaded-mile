package rulebook

import (
	"fmt"
	"strings"
)

// Every ALS2 procedure any version of the rule has listed. A name outside this
// list is not matched by guesswork.
var als2Names = []string{"manual_defibrillation_cardioversion", "endotracheal_intubation", "central_venous_line", "cardiac_pacing",
	"chest_decompression", "surgical_airway", "intraosseous_line", "prehospital_blood_transfusion"}

const (
	diedBeforeDispatch = "before_dispatch"
	diedBeforeLoading  = "after_dispatch_before_loading"
	diedAfterLoading   = "after_loading"
)

func (x *asker) checkWords() {
	if v := x.t.Vehicle; v != "" && !has([]string{"ground", "fixed_wing", "rotary_wing"}, v) {
		x.refuse(fmt.Sprintf("vehicle is %q. It must be ground, fixed_wing or rotary_wing.", v))
	}
	if v := x.t.PatientDied; v != "" && !has([]string{diedBeforeDispatch, diedBeforeLoading, diedAfterLoading}, v) {
		x.refuse(fmt.Sprintf("patient_died is %q. It must be %s, %s or %s.", v, diedBeforeDispatch, diedBeforeLoading, diedAfterLoading))
	}
}

func (x *asker) neverLoaded() bool { return x.t.PatientDied == diedBeforeLoading }

// ground works out the code for a ground trip. The two payers share the shape
// of the rule but not its details.
func (x *asker) ground(payer string, emergency *bool, emergencyField string) string {
	t := x.t
	x.need(t.SpecialtyCare != nil, "specialty_care")
	x.need(emergency != nil, emergencyField)
	x.need(t.ALSIntervention != nil, "als_intervention")
	x.need(t.IVMedicationDoses != nil, "iv_medication_doses")
	x.need(t.ALS2Procedures != nil, "als2_procedures")
	if yes(emergency) && no(t.ALSIntervention) {
		x.need(t.ALSAssessment != nil, "als_assessment")
	}
	x.halt()
	if yes(t.SpecialtyCare) {
		r := x.use(payer + ".level.specialty_care")
		x.need(t.Origin != "", "origin")
		x.need(t.Destination != "", "destination")
		x.halt()
		if fac := param[[]string](r, "facility_codes"); !has(fac, t.Origin) || !has(fac, t.Destination) {
			x.person("Specialty care transport runs between facilities. A person must confirm that both ends of this trip count.")
			panic(stop{})
		}
		x.say("Care beyond a paramedic's scope between two facilities is specialty care transport.")
		return param[string](r, "code")
	}
	r := x.use(payer + ".level.ground")
	codes := param[map[string]string](r, "codes")
	for _, name := range *t.ALS2Procedures {
		if !has(als2Names, name) {
			x.person(fmt.Sprintf("%q is not a procedure name this rulebook knows. Known names: %s.", name, strings.Join(als2Names, ", ")))
			panic(stop{})
		}
	}
	list := param[[]string](r, "als2_procedures")
	for _, name := range *t.ALS2Procedures {
		if has(list, name) {
			x.say("The procedure " + name + " makes this ALS level 2.")
			return codes["als2"]
		}
	}
	if n := param[int](r, "als2_min_iv_doses"); *t.IVMedicationDoses >= n {
		x.say(fmt.Sprintf("%d separate IV medication doses, and %d make ALS level 2.", *t.IVMedicationDoses, n))
		return codes["als2"]
	}
	level := "bls"
	switch {
	case yes(t.ALSIntervention):
		level = "als1"
		x.say("An ALS intervention was done.")
	case yes(emergency) && yes(t.ALSAssessment):
		level = "als1"
		x.say("An ALS assessment was done on an emergency call.")
	case yes(t.ALSAssessment) && payer == TexasMedicaid:
		x.person("The handbook counts an ALS assessment as ALS level 1 but does not say so for a nonemergency trip.")
		panic(stop{})
	default:
		x.say("No ALS intervention, and no ALS assessment on an emergency call, so this is BLS.")
	}
	if yes(emergency) {
		level += "_emergency"
	}
	return codes[level]
}

func (x *asker) medicareLevel() string {
	t := x.t
	x.checkWords()
	x.need(t.Vehicle != "", "vehicle")
	x.halt()
	code := ""
	switch {
	case t.PatientDied == diedBeforeDispatch:
		x.use("medicare.level.death")
		x.say("The patient was pronounced dead before dispatch, so Medicare pays nothing.")
		x.a.Result["billable"] = false
		return ""
	case x.neverLoaded():
		r := x.use("medicare.level.death")
		if t.Vehicle != "ground" {
			code = param[map[string]string](x.use("medicare.level.air"), "codes")[t.Vehicle]
		} else {
			x.need(t.EmergencyResponse != nil, "emergency_response")
			x.halt()
			code = param[string](r, "other_code")
			if yes(t.EmergencyResponse) {
				code = param[string](r, "emergency_code")
			}
		}
		x.say("The patient died after dispatch and before loading. Medicare pays the base rate with no mileage.")
	case t.Vehicle != "ground":
		code = param[map[string]string](x.use("medicare.level.air"), "codes")[t.Vehicle]
	default:
		code = x.ground(Medicare, t.EmergencyResponse, "emergency_response")
	}
	x.a.Result["billable"], x.a.Result["hcpcs"] = true, code
	return code
}

// covered limits the miles to the nearest appropriate facility.
func (x *asker) covered(rule string) Miles {
	t := x.t
	x.need(t.LoadedMiles != nil, "loaded_miles")
	x.need(t.NearestAppropriate != nil, "nearest_appropriate")
	if no(t.NearestAppropriate) {
		x.need(t.MilesToNearest != nil, "miles_to_nearest")
	}
	x.halt()
	if *t.LoadedMiles == 0 {
		x.person("Loaded miles are zero. A person must check the record.")
		panic(stop{})
	}
	m := *t.LoadedMiles
	if no(t.NearestAppropriate) {
		x.use(rule)
		if *t.MilesToNearest < m {
			x.a.Result["miles_not_covered"] = (m - *t.MilesToNearest).String()
			m = *t.MilesToNearest
			x.person("The trip went past the nearest appropriate facility. Only the miles to that facility are covered. A person must decide how to bill the rest.")
		}
	}
	return m
}

func (x *asker) medicareMileage() (code string, units Miles) {
	x.checkWords()
	x.need(x.t.Vehicle != "", "vehicle")
	x.halt()
	if x.neverLoaded() || x.t.PatientDied == diedBeforeDispatch {
		x.use("medicare.level.death")
		x.say("The patient was never loaded, so there are no miles to bill.")
		x.a.Result["units"] = "0"
		return "", 0
	}
	r := x.use("medicare.mileage.rounding")
	m := x.covered("medicare.mileage.nearest")
	if m < Miles(param[int64](r, "whole_miles_from")*1000) {
		units = (m + 99) / 100 * 100
	} else {
		units = (m + 999) / 1000 * 1000
	}
	code = param[map[string]string](r, "codes")[x.t.Vehicle]
	x.a.Result["hcpcs"], x.a.Result["units"], x.a.Result["covered_miles"] = code, units.String(), m.String()
	return code, units
}

func (x *asker) route(r *Rule) string {
	t := x.t
	x.need(t.Origin != "", "origin")
	x.need(t.Destination != "", "destination")
	x.halt()
	if !has(param[[]string](r, "origins"), t.Origin) {
		x.refuse(fmt.Sprintf("%q is not an origin letter this payer lists.", t.Origin))
	}
	return t.Origin + t.Destination
}

func (x *asker) medicareModifiers() {
	t := x.t
	x.checkWords()
	var mods []string
	if x.neverLoaded() {
		mods = append(mods, param[string](x.use("medicare.level.death"), "modifier"))
	} else {
		r := x.use("medicare.modifiers.route")
		route := x.route(r)
		if !has(param[[]string](r, "destinations"), t.Destination) {
			x.refuse(fmt.Sprintf("%q is not a destination letter Medicare lists for this date.", t.Destination))
		}
		mods = append(mods, route)
	}
	x.need(t.PatientsOnBoard > 0, "patients_on_board")
	x.need(t.InstitutionBased != nil, "institution_based")
	if yes(t.InstitutionBased) {
		x.need(t.UnderArrangement != nil, "under_arrangement")
	}
	x.halt()
	if yes(t.InstitutionBased) {
		r := x.use("medicare.modifiers.institution")
		if yes(t.UnderArrangement) {
			mods = append(mods, param[string](r, "arranged"))
		} else {
			mods = append(mods, param[string](r, "direct"))
		}
	}
	if t.PatientsOnBoard > 1 {
		mods = append(mods, param[string](x.use("medicare.modifiers.multiple"), "modifier"))
		x.say("Send the number of patients and each Medicare patient's identifier with the claim.")
	}
	x.a.Result["modifiers"] = mods
}

func (x *asker) medicareDestination() {
	t := x.t
	r := x.use("medicare.destination.covered")
	x.need(t.Origin != "", "origin")
	x.need(t.Destination != "", "destination")
	x.need(t.HospitalInpatient != nil, "hospital_inpatient")
	x.halt()
	covered := func(yes bool, why string) {
		x.a.Result["covered"] = yes
		x.say(why)
	}
	if yes(t.HospitalInpatient) {
		x.use("medicare.destination.inpatient")
		covered(false, "The patient was a hospital inpatient. The hospital pays for this trip, unless it was the day of admission or discharge.")
		return
	}
	if t.Origin == "N" || t.Destination == "N" {
		x.need(t.SNFPartAStay != nil, "snf_part_a_stay")
		x.halt()
		if yes(t.SNFPartAStay) {
			x.person("The patient is in a Medicare Part A nursing facility stay. Who pays depends on consolidated billing rules that are not in this rulebook.")
			panic(stop{})
		}
	}
	facility, home := param[[]string](r, "facilities"), param[[]string](r, "home")
	dialysis, diagnostic := param[[]string](r, "dialysis"), param[[]string](r, "diagnostic")
	o, d := t.Origin, t.Destination
	atHome := func(l string) bool {
		if !has(home, l) {
			return false
		}
		x.need(t.PatientsHome != nil, "home_is_patients")
		x.halt()
		return yes(t.PatientsHome)
	}
	switch {
	case has(facility, d):
		x.need(t.NearestAppropriate != nil, "nearest_appropriate")
		x.halt()
		if yes(t.NearestAppropriate) {
			covered(true, "It went to the nearest facility able to give the care.")
		} else {
			covered(true, "Covered only for the miles to the nearest facility able to give the care.")
		}
	case d == "I" || o == "I":
		x.person("This trip starts or ends at a transfer point. Coverage depends on the whole journey, so a person must look at both parts.")
	case has(dialysis, d) || has(dialysis, o):
		x.need(t.ESRD != nil, "esrd")
		x.halt()
		other := o
		if has(dialysis, o) {
			other = d
		}
		switch {
		case no(t.ESRD):
			covered(false, "Trips to and from dialysis are covered only for end-stage kidney disease.")
		case has(facility, other) || atHome(other):
			covered(true, "End-stage kidney disease patient going to or from dialysis.")
		default:
			covered(false, "Dialysis trips are covered to and from the patient's home or facility.")
		}
	case has(facility, o) && has(home, d):
		if atHome(d) {
			covered(true, "From a hospital or nursing facility to the patient's home.")
		} else {
			covered(false, "The destination is not the patient's home.")
		}
	case o == "N" && has(diagnostic, d) || d == "N" && has(diagnostic, o):
		x.need(t.NotAvailableAtSNF != nil, "service_not_available_at_snf")
		x.halt()
		if yes(t.NotAvailableAtSNF) {
			covered(true, "A nursing facility resident going to the nearest place for a service the facility does not have, or coming back.")
		} else {
			covered(false, "The nursing facility could have given the service.")
		}
	case has(param[[]string](r, "not_covered"), d):
		covered(false, "Medicare does not cover a trip that ends there.")
	default:
		x.person("No confirmed rule settles whether " + o + " to " + d + " is covered. A person must decide.")
	}
}

func (x *asker) medicarePCS() {
	t := x.t
	x.need(t.EmergencyResponse != nil, "emergency_response")
	x.halt()
	set := func(required, met bool, why string) {
		x.a.Result["required"], x.a.Result["met"] = required, met
		x.say(why)
	}
	if yes(t.EmergencyResponse) {
		x.use("medicare.pcs.nonrepetitive")
		set(false, true, "Only nonemergency trips need a physician certification statement.")
		return
	}
	x.need(t.Repetitive != nil, "repetitive")
	x.halt()
	if yes(t.Repetitive) {
		r := x.use("medicare.pcs.repetitive")
		days := param[int](r, "days_before")
		switch {
		case t.PCS == nil || t.PCS.SignedDate == "":
			set(true, false, "A repetitive scheduled trip needs the statement before the trip.")
		case !has(param[[]string](r, "signers"), t.PCS.SignerRole):
			set(true, false, "For repetitive trips the patient's attending physician must sign.")
		case t.PCS.SignedDate > x.q.TripDate:
			set(true, false, "It was signed after the trip.")
		case t.PCS.SignedDate.daysUntil(x.q.TripDate) > days:
			set(true, false, fmt.Sprintf("It was signed more than %d days before the trip.", days))
		default:
			set(true, true, fmt.Sprintf("Signed by the attending physician within the %d days before the trip.", days))
		}
		if !x.a.Result["met"].(bool) {
			x.person("The claim must wait or a person must review it.")
		}
		return
	}
	r := x.use("medicare.pcs.nonrepetitive")
	x.need(t.UnderPhysicianCare != nil, "under_physician_care")
	x.halt()
	if no(t.UnderPhysicianCare) {
		set(false, true, "The patient is not under the direct care of a physician, so no statement is required.")
		return
	}
	x.need(t.FacilityResident != nil, "facility_resident")
	x.halt()
	if no(t.FacilityResident) {
		x.person("The regulation is not clear for a patient who lives at home and is under a physician's care. A person must decide.")
		return
	}
	hours, wait := param[int](r, "hours"), param[int](r, "wait_days")
	canFile := x.q.TripDate.AddDays(wait + 1)
	if t.PCS != nil && t.PCS.SignedDate != "" {
		role := t.PCS.SignerRole
		switch {
		case !has(param[[]string](r, "physician"), role) && !has(param[[]string](r, "others"), role):
			set(true, false, "The signer's role is not one the regulation accepts.")
		case t.PCS.SignedDate <= x.q.TripDate.AddDays(hours/24):
			set(true, true, fmt.Sprintf("Signed within %d hours after the trip.", hours))
			if !has(param[[]string](r, "physician"), role) {
				x.say("Someone other than the attending physician signed. Keep a note of why the physician's signature could not be had.")
			}
			return
		default:
			set(true, false, fmt.Sprintf("It was signed more than %d hours after the trip.", hours))
		}
		x.person("A person must review the statement.")
		return
	}
	x.a.Result["may_file_without_it_from"] = canFile
	switch {
	case t.SubmitDate >= canFile && yes(t.PCSAttempts):
		set(true, true, fmt.Sprintf("More than %d days have passed and the attempts to get it are documented, so the claim may be filed.", wait))
	default:
		set(true, false, fmt.Sprintf("There is no statement. After %d days the claim may be filed if the attempts to get one are documented.", wait))
		x.person("The claim must wait for the statement or for " + string(canFile) + ".")
	}
}

func (x *asker) medicareSignature() {
	s := x.t.Signature
	r := x.use("medicare.signature.who")
	x.need(s != nil && s.Signer != "", "signature")
	x.halt()
	ok := func(met bool, why string) {
		x.a.Result["met"] = met
		if met {
			x.say(why)
		} else {
			x.person(why)
		}
	}
	switch {
	case s.Signer == "patient":
		ok(true, "The patient signed.")
	case s.Signer == "patient_refused":
		ok(false, "The patient refused to sign. Medicare cannot be billed. The patient may be billed instead.")
	case s.Signer == "none":
		ok(false, "Nobody has signed. The signature may be collected any time before the claim is filed.")
	case has(param[[]string](r, "others"), s.Signer), s.Signer == "ambulance_crew":
		x.need(s.PatientCannotSign != nil, "signature.patient_cannot_sign")
		if s.Signer == "ambulance_crew" {
			crew := x.use("medicare.signature.crew")
			x.need(s.NobodyElseCouldSign != nil, "signature.nobody_else_could_sign")
			x.need(s.CrewStatement != nil, "signature.crew_statement")
			x.need(s.TripDetailsKept != nil, "signature.trip_details_kept")
			x.need(s.FacilityProof != "", "signature.facility_proof")
			x.halt()
			proof := param[[]string](crew, "facility_proof")
			switch {
			case no(s.PatientCannotSign), no(s.NobodyElseCouldSign), no(s.CrewStatement), no(s.TripDetailsKept):
				ok(false, "The crew may sign only when the patient could not, nobody else could, and the crew's statement and trip details are on file.")
			case !has(proof, s.FacilityProof):
				ok(false, "The receiving facility's proof must be one of: "+strings.Join(proof, ", ")+".")
			default:
				ok(true, fmt.Sprintf("The crew signed and the paperwork is there. Keep it at least %d years.", param[int](crew, "keep_years")))
			}
			return
		}
		x.halt()
		if yes(s.PatientCannotSign) {
			ok(true, "An accepted person signed because the patient could not.")
		} else {
			ok(false, "Someone else signed, but the record does not show that the patient could not.")
		}
	default:
		ok(false, fmt.Sprintf("%q is not a signer the regulation lists.", s.Signer))
	}
}

func (x *asker) medicarePriorAuth() {
	t := x.t
	r := x.use("medicare.prior_auth.rsnat")
	set := func(needed string, met bool, why string) {
		x.a.Result["needed"], x.a.Result["met"] = needed, met
		x.say(why)
	}
	if t.HCPCS == "" {
		x.need(t.EmergencyResponse != nil, "emergency_response")
		x.halt()
		if no(t.EmergencyResponse) {
			x.need(false, "hcpcs")
			x.halt()
		}
	}
	if !has(param[[]string](r, "codes"), t.HCPCS) {
		set("no", true, "Prior authorization covers only repetitive scheduled nonemergency trips.")
		return
	}
	x.need(t.Repetitive != nil, "repetitive")
	x.need(t.InstitutionBased != nil, "institution_based")
	x.halt()
	free := param[int](r, "free_round_trips")
	switch {
	case yes(t.InstitutionBased):
		set("no", true, "Ambulance services run by an institution are not in this program.")
		return
	case no(t.Repetitive):
		set("no", true, "The trip is not repetitive.")
		return
	}
	if a := t.Authorization; a != nil && a.RequestedDate != "" {
		rt := x.useOn("medicare.prior_auth.review_time", a.RequestedDate)
		n := param[int](rt, "days")
		if param[string](rt, "day_type") == "calendar" {
			x.a.Result["decision_due"] = a.RequestedDate.AddDays(n)
		} else {
			x.a.Result["decision_due"] = x.addWorkdays(a.RequestedDate, n)
		}
	}
	x.need(t.RoundTripNumber > 0, "round_trip_number")
	x.halt()
	a := t.Authorization
	switch {
	case a != nil && a.Number != "" && a.Decision == "affirmed":
		set("voluntary", true, "The request was affirmed. Put its tracking number on the claim.")
	case a != nil && a.Decision == "not_affirmed":
		set("voluntary", false, "The request was not affirmed, so Medicare will deny the claim.")
		x.person("Send a better request or bill for the denial. A person must choose.")
	case t.RoundTripNumber <= free:
		set("voluntary", true, fmt.Sprintf("The first %d round trips may be billed without it.", free))
	default:
		set("voluntary", false, "There is no affirmed request. Medicare will review the claim before paying.")
		x.person("A person must choose between asking for authorization and accepting the review.")
	}
}
