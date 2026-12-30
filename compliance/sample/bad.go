package sample

import (
	"loadedmile/compliance/engine"
)

// BadCase is one thing wrong with one claim, and what the check must say.
type BadCase struct {
	Name   string
	Check  string // the check that must catch it
	Result string // stop or review
	Make   func(id string) Item
}

func on(base func(string) Item, change func(i *Item)) func(string) Item {
	return func(id string) Item {
		i := base(id)
		change(&i)
		return i
	}
}

// recode bills the trip again under another code, keeping the total right.
func recode(i *Item, code string) {
	i.Claim.TotalCents += Agency().PricesCents[code] - i.Claim.Lines[0].ChargeCents
	i.Claim.Lines[0].HCPCS, i.Claim.Lines[0].ChargeCents = code, Agency().PricesCents[code]
}

func billMiles(i *Item, tenths int64) {
	q := engine.Quantity(tenths * 100)
	cents := 2200 * int64(q) / 1000
	i.Claim.TotalCents += cents - i.Claim.Lines[1].ChargeCents
	i.Claim.Lines[1].Units, i.Claim.Lines[1].ChargeCents, i.Claim.Ambulance.Miles = q, cents, q
}

func reroute(i *Item, from, to engine.Place, letters string) {
	i.Trip.Origin, i.Trip.Destination, i.Claim.Ambulance.Origin, i.Claim.Ambulance.Destination = from, to, from, to
	for n := range i.Claim.Lines {
		i.Claim.Lines[n].Modifiers = []string{letters}
	}
}

func basicCare(i *Item) {
	i.Trip.Care = engine.Care{Procedures: []engine.Procedure{{Name: "vital_signs", DoneBy: "T. Lindqvist"}}, Medications: []engine.Medication{}}
}

func dose(name string, n int, by string) engine.Medication {
	return engine.Medication{Name: name, Route: "iv_push", Administrations: n, FullProtocolDose: Yes(), DoneBy: by}
}

const (
	stop   = "stop"
	review = "review"
)

// Bad has at least one wrong claim for every check.
func Bad() []BadCase {
	nursing := engine.Place{Kind: "skilled_nursing", Name: "Palmetto Nursing", Address: address("7 Fern Ln", "77061")}
	office := engine.Place{Kind: "physician_office", Name: "Dr. Quist", Address: address("40 Elm St", "77002")}
	return []BadCase{
		// The claim belongs to this chart and this patient.
		{"no chart at all", "right_chart", stop, on(Emergency, func(i *Item) { i.Trip = engine.Trip{} })},
		{"claim dated another day", "right_chart", stop, on(Emergency, func(i *Item) { i.Claim.DateOfService = Day.Add(1) })},
		{"another agency's NPI", "right_chart", stop, on(Emergency, func(i *Item) { i.Claim.Agency.NPI = "9000000099" })},
		{"trip in the future", "right_chart", stop, on(Emergency, func(i *Item) { i.Trip.DateOfService, i.Claim.DateOfService = "2027-01-04", "2027-01-04" })},
		{"wrong patient name", "right_patient", stop, on(Emergency, func(i *Item) { i.Claim.Patient.LastName = "Pickerell" })},
		{"wrong birth date", "right_patient", stop, on(Emergency, func(i *Item) { i.Claim.Patient.BirthDate = "1944-07-16" })},
		{"someone else's member number", "right_patient", stop, on(Emergency, func(i *Item) { i.Claim.Payer.MemberID = "0X00-XX0-XX00" })},
		{"coverage not active", "right_patient", stop, on(Emergency, func(i *Item) { i.Trip.Payers[0].Active = No() })},
		{"coverage never checked", "right_patient", review, on(Emergency, func(i *Item) { i.Trip.Payers[0].Active = nil })},
		{"payer's record shows someone else", "right_patient", stop, on(Emergency, func(i *Item) {
			i.Trip.Payers[0].Eligibility = &engine.Eligibility{CheckedDate: Day, MemberID: i.Claim.Payer.MemberID, LastName: "Someone", FirstName: "Else", BirthDate: "1944-07-15", Sex: "F"}
		})},

		// A trip really happened, and the lines add up.
		{"nobody was carried", "transport_happened", stop, on(Emergency, func(i *Item) { i.Trip.Outcome = "no_transport" })},
		{"died before the call", "transport_happened", stop, on(Emergency, func(i *Item) { i.Trip.Outcome = "died_before_dispatch" })},
		{"one patient billed as alone when two rode", "transport_happened", stop, on(Emergency, func(i *Item) { i.Trip.PatientsOnBoard = 2 })},
		{"not a ground ambulance", "transport_happened", review, on(Emergency, func(i *Item) { i.Trip.Vehicle = "helicopter" })},
		{"trip billed as two units", "claim_lines", stop, on(Emergency, func(i *Item) { i.Claim.Lines[0].Units = 2000 })},
		{"total does not add up", "claim_lines", stop, on(Emergency, func(i *Item) { i.Claim.TotalCents += 100 })},
		{"mileage line twice", "claim_lines", stop, on(Emergency, func(i *Item) {
			i.Claim.Lines = append(i.Claim.Lines, i.Claim.Lines[1])
			i.Claim.TotalCents += i.Claim.Lines[1].ChargeCents
		})},
		{"diagnosis not in the chart", "claim_lines", stop, on(Emergency, func(i *Item) { i.Claim.Diagnoses = []string{"I21.9"} })},
		{"authorization number not in the chart", "claim_lines", stop, on(Emergency, func(i *Item) { i.Claim.Authorization = "MADE-UP-1" })},
		{"a code outside these checks", "claim_lines", review, on(Emergency, func(i *Item) { i.Claim.Lines[0].HCPCS = "A0432" })},

		// Upcoding.
		{"BLS care billed as ALS", "level_of_service", stop, on(Emergency, basicCare)},
		{"scheduled trip billed as an emergency", "level_of_service", stop, on(Dialysis, func(i *Item) { recode(i, "A0429") })},
		{"ALS 1 care billed as ALS 2", "level_of_service", stop, on(Emergency, func(i *Item) { recode(i, "A0433") })},
		{"three bags of saline billed as ALS 2", "level_of_service", stop, on(Emergency, func(i *Item) {
			i.Trip.Care.Medications = []engine.Medication{dose("Normal Saline", 3, "J. Okafor")}
			recode(i, "A0433")
		})},
		{"two doses billed as ALS 2", "level_of_service", stop, on(Emergency, func(i *Item) {
			i.Trip.Care.Medications = []engine.Medication{dose("Epinephrine", 2, "J. Okafor")}
			recode(i, "A0433")
		})},
		{"ALS procedure charted to the EMT", "level_of_service", stop, on(Emergency, func(i *Item) {
			i.Trip.Care = engine.Care{Procedures: []engine.Procedure{{Name: "iv_access", DoneBy: "T. Lindqvist"}}, Medications: []engine.Medication{}}
		})},
		{"ALS assessment the call did not need", "level_of_service", stop, on(Emergency, func(i *Item) {
			basicCare(i)
			i.Trip.Care.ALSAssessmentBy, i.Trip.Call.ALSAssessmentNeededByCall = "J. Okafor", No()
		})},
		{"specialty care from a home", "level_of_service", stop, on(Emergency, func(i *Item) {
			i.Trip.Care.SpecialtyCare = &engine.SpecialtyCare{BeyondParamedicScope: Yes(), Provider: "A. Nurse", Care: "ventilator"}
			recode(i, "A0434")
		})},
		{"full doses not recorded", "level_of_service", review, on(Emergency, func(i *Item) {
			m := dose("Epinephrine", 3, "J. Okafor")
			m.FullProtocolDose = nil
			i.Trip.Care.Medications = []engine.Medication{m}
			recode(i, "A0433")
		})},
		{"direct call answered at once", "level_of_service", review, on(Emergency, func(i *Item) { i.Trip.Call.EmergencyLine = No() })},

		// The crew.
		{"only one crew member", "crew_certified", stop, on(Emergency, func(i *Item) { i.Trip.Crew = i.Trip.Crew[:1] })},
		{"ALS billed with an all-EMT crew", "crew_certified", stop, on(Emergency, func(i *Item) {
			i.Trip.Crew = []engine.CrewMember{{Name: "R. Marchetti", Level: "emt"}, {Name: "T. Lindqvist", Level: "emt"}}
		})},
		{"EMT charted as a paramedic", "crew_certified", stop, on(Emergency, func(i *Item) { i.Trip.Crew[1].Level = "paramedic" })},
		{"certificate not valid that day", "crew_certified", stop, on(Emergency, func(i *Item) { shift(i, "2023-12-14") })},
		{"crew member not on the staff list", "crew_certified", review, on(Emergency, func(i *Item) { i.Trip.Crew[1].Name = "Z. Unknown" })},
		{"crew member never screened", "crew_not_excluded", review, on(Emergency, func(i *Item) { i.Trip.Crew[1].Name = "Z. Unknown" })},

		// Medical necessity.
		{"no reason in the chart", "medical_necessity", stop, on(Discharge, func(i *Item) { i.Trip.Necessity.Reason = "" })},
		{"reason says nothing", "medical_necessity", review, on(Discharge, func(i *Item) { i.Trip.Necessity.Reason = "patient needs stretcher transport per facility" })},
		{"no other ride", "medical_necessity", review, on(Discharge, func(i *Item) { i.Note.Narrative = "Wheelchair van not available today." })},
		{"walked to the stretcher", "medical_necessity", review, on(Discharge, func(i *Item) { i.Note.Narrative = "Patient walked to the stretcher with a steady gait." })},
		{"sat in a chair", "medical_necessity", review, on(Dialysis, func(i *Item) { i.Note.Narrative = "Patient sitting in wheelchair on arrival." })},
		{"could walk, sit and stand", "medical_necessity", review, on(Discharge, func(i *Item) {
			n := &i.Trip.Necessity
			n.CannotGetUpAlone, n.CannotWalk, n.CannotSit = No(), No(), No()
		})},
		{"claim says bed-confined, chart does not", "medical_necessity", stop, on(Dialysis, func(i *Item) { i.Trip.Necessity.CannotWalk = No() })},
		{"claim says restrained, chart does not", "medical_necessity", stop, on(Emergency, func(i *Item) { i.Claim.Ambulance.ConditionCodes = []string{"07"} })},

		// Physician certification.
		{"no certification for a repeating trip", "physician_certification", stop, on(Dialysis, func(i *Item) { i.Trip.PCS, i.Claim.PCSNote = nil, "" })},
		{"claim says there is one, and there is not", "physician_certification", stop, on(Dialysis, func(i *Item) { i.Trip.PCS = nil })},
		{"certification 61 days old", "physician_certification", stop, on(Dialysis, func(i *Item) { i.Trip.PCS.SignedDate = Day.Add(-61) })},
		{"certification after a repeating trip", "physician_certification", stop, on(Dialysis, func(i *Item) { i.Trip.PCS.SignedDate, i.Trip.PCS.ObtainedDate = Day.Add(1), Day.Add(1) })},
		{"nurse signed for a repeating trip", "physician_certification", stop, on(Dialysis, func(i *Item) { i.Trip.PCS.SignerRole = "registered_nurse" })},
		{"the EMT signed it", "physician_certification", stop, on(Discharge, func(i *Item) { i.Trip.PCS.SignerName = "T. Lindqvist" })},
		{"a receptionist signed it", "physician_certification", stop, on(Discharge, func(i *Item) { i.Trip.PCS.SignerRole = "receptionist" })},
		{"signer never saw the patient", "physician_certification", stop, on(Discharge, func(i *Item) { i.Trip.PCS.KnowsPatient = No() })},
		{"physician signed after 48 hours", "physician_certification", stop, on(Discharge, func(i *Item) {
			i.Trip.PCS = &engine.PCS{SignerName: "Dr. Vance", SignerRole: "attending_physician", SignerEmployer: "attending_physician", SignedDate: Day.Add(2), SignedTime: "14:33", CertifiesNecessity: Yes()}
		})},
		{"it does not say why", "physician_certification", stop, on(Discharge, func(i *Item) { i.Trip.PCS.CertifiesNecessity = nil })},
		{"signed two days later, no times", "physician_certification", review, on(Discharge, func(i *Item) {
			i.Trip.PCS = &engine.PCS{SignerName: "Dr. Vance", SignerRole: "attending_physician", SignerEmployer: "attending_physician", SignedDate: Day.Add(2), CertifiesNecessity: Yes()}
		})},

		// Prior authorization.
		{"Texas Medicaid trip without approval", "prior_authorization", stop, on(Medicaid, func(i *Item) { i.Trip.Authorizations, i.Claim.Authorization = nil, "" })},
		{"approval for another day", "prior_authorization", stop, on(Medicaid, func(i *Item) {
			i.Trip.Authorizations[0].ValidTo = Day.Add(-1)
			i.Trip.Authorizations[0].ValidFrom = Day.Add(-9)
		})},
		{"repeating trip not approved", "prior_authorization", review, on(Dialysis, func(i *Item) { i.Trip.Authorizations, i.Claim.Authorization = nil, "" })},

		// Where it went.
		{"claim shows another route", "origin_destination", stop, on(Emergency, func(i *Item) { i.Claim.Lines[0].Modifiers = []string{"SH"} })},
		{"claim shows another address", "origin_destination", stop, on(Emergency, func(i *Item) { i.Claim.Ambulance.Destination.Address.Street = "1 Other Rd" })},
		{"doctor's office is not covered", "origin_destination", stop, on(Discharge, func(i *Item) { reroute(i, home("2716 Juniper Pass"), office, "RP") })},
		{"a nearer hospital could have done it", "origin_destination", stop, on(Emergency, func(i *Item) { i.Trip.NearestAppropriate = No() })},
		{"nearest was not recorded", "origin_destination", review, on(Emergency, func(i *Item) { i.Trip.NearestAppropriate = nil })},
		{"dialysis without kidney disease", "origin_destination", stop, on(Dialysis, func(i *Item) { i.Trip.Patient.ESRD = No() })},

		// Miles.
		{"extra miles", "mileage", stop, on(Emergency, func(i *Item) { billMiles(i, 140) })},
		{"rounded up to a whole mile", "mileage", stop, on(Emergency, func(i *Item) { billMiles(i, 100) })},
		{"no miles in the chart", "mileage", stop, on(Emergency, func(i *Item) { i.Trip.Mileage = engine.Mileage{} })},
		{"odometer ran backwards", "mileage", stop, on(Emergency, func(i *Item) { i.Trip.Mileage.OdometerAtDestination = miles(482000) })},
		{"odometer and chart disagree", "mileage", stop, on(Emergency, func(i *Item) { i.Trip.Mileage.Charted = miles(150) })},
		{"far over the map", "mileage", review, on(Emergency, func(i *Item) { i.Trip.Mileage.Mapped = miles(50) })},

		// Signatures.
		{"no signature", "signature", stop, on(Emergency, func(i *Item) { i.Trip.Signature, i.Claim.AssignsBenefit = nil, false })},
		{"claim says benefits were assigned", "signature", stop, on(Emergency, func(i *Item) { i.Trip.Signature.AssignsBenefits = nil })},
		{"no date on it", "signature", stop, on(Emergency, func(i *Item) { i.Trip.Signature.SignedDate = "" })},
		{"unconscious patient signed", "signature", stop, on(Emergency, func(i *Item) { i.Trip.Necessity.Unconscious = Yes() })},
		{"signed after death", "signature", stop, on(Emergency, func(i *Item) { i.Trip.Patient.DeathDate, i.Trip.Signature.SignedDate = Day.Add(1), Day.Add(3) })},
		{"crew signed without the hospital's proof", "signature", stop, on(CrewSigned, func(i *Item) { i.Trip.Signature.FacilityProof = "" })},
		{"crew statement written a week later", "signature", stop, on(CrewSigned, func(i *Item) { i.Trip.Signature.CrewStatementDate = Day.Add(7) })},
		{"crew signed because the patient refused", "signature", review, on(CrewSigned, func(i *Item) { i.Trip.Signature.WhyPatientCouldNot = "patient refused" })},
		{"a neighbor signed", "signature", stop, on(Emergency, func(i *Item) {
			i.Trip.Signature.Kind, i.Trip.Signature.SignerName, i.Trip.Signature.Relationship, i.Trip.Signature.WhyPatientCouldNot = "representative", "Pat Doe", "neighbor", "sedated"
		})},
		{"signed before this trip", "signature", review, on(Emergency, func(i *Item) { i.Trip.Signature.SignedDate = Day.Add(-30) })},
		{"private plan, no signature", "signature", review, on(Commercial, func(i *Item) { i.Trip.Signature, i.Claim.AssignsBenefit = nil, false })},

		// Changes to the chart.
		{"unlabelled change", "chart_changes", stop, on(Emergency, func(i *Item) {
			i.Note.Changes = []engine.ChartChange{{Field: "necessity", Author: "J. Okafor", Date: Day.Add(4)}}
		})},
		{"late entry", "chart_changes", review, on(Emergency, func(i *Item) {
			i.Note.Changes = []engine.ChartChange{{Field: "necessity", Author: "J. Okafor", Date: Day.Add(4), Labelled: Yes(), Reason: "Left out the pain score."}}
		})},

		// Stays and death.
		{"trip after the patient died", "patient_status", stop, on(Emergency, func(i *Item) { i.Trip.Patient.DeathDate = Day.Add(-2) })},
		{"hospital inpatient that day", "patient_status", stop, on(Emergency, func(i *Item) {
			i.Trip.InpatientStay = &engine.InpatientStay{Admitted: Day.Add(-3), Discharged: Day.Add(2)}
		})},
		{"nursing home stay paid by Part A", "patient_status", stop, on(Discharge, func(i *Item) {
			reroute(i, nursing, office, "NP")
			i.Trip.SNFStay = &engine.SNFStay{PartA: Yes()}
		})},
	}
}

func shift(i *Item, to engine.Date) {
	i.Trip.DateOfService, i.Claim.DateOfService, i.Trip.Signature.SignedDate = to, to, to
}
