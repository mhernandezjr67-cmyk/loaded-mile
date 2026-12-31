package engine_test

import (
	"slices"
	"strings"
	"testing"

	"loadedmile/compliance/engine"
	"loadedmile/compliance/sample"
)

func q(tenths int64) *engine.Quantity { v := engine.Quantity(tenths * 100); return &v }

// drive sets the odometer and the billed miles, keeping the charges right.
func drive(i *sample.Item, loaded, billed int64) {
	i.Trip.Mileage = engine.Mileage{OdometerAtPickup: q(1000), OdometerAtDestination: q(1000 + loaded), Charted: q(loaded)}
	m := *q(billed)
	i.Claim.Ambulance.Miles, i.Claim.Lines[1].Units = m, m
}

func codes(c ...string) func(*sample.Item) {
	return func(i *sample.Item) { i.Claim.Ambulance.ConditionCodes = c }
}

// diedFirst is a patient who died after dispatch and before loading.
func diedFirst(i *sample.Item) {
	i.Trip.Outcome, i.Trip.Patient.DeathDate, i.Trip.Signature, i.Claim.AssignsBenefit = "died_before_loading", sample.Day, nil, false
	i.Trip.Mileage = engine.Mileage{}
	i.Claim.Lines = []engine.ClaimLine{{HCPCS: "A0429", Modifiers: []string{"QL"}, Units: 1000, ChargeCents: 115000}}
	i.Claim.TotalCents, i.Claim.Ambulance.Miles, i.Claim.Ambulance.Transported = 115000, 0, false
}

// diedInTexas is the same for Texas Medicaid, which pays the miles to the pickup.
func diedInTexas(there, billed int64) func(*sample.Item) {
	return func(i *sample.Item) {
		diedFirst(i)
		i.Trip.Mileage.ToPickup, i.Claim.AssignsBenefit = q(there), true
		i.Trip.Call.EmergencyLine, i.Trip.Call.ImmediateResponse = sample.Yes(), sample.Yes()
		i.Claim.Lines = append(i.Claim.Lines, engine.ClaimLine{HCPCS: "A0425", Modifiers: []string{"QL"}, Units: *q(billed), ChargeCents: 11000})
		i.Claim.TotalCents, i.Claim.Ambulance.Miles = 126000, *q(billed)
	}
}

func nursingHome(i *sample.Item, partA *bool, exception string) {
	home := engine.Place{Kind: "skilled_nursing", Name: "Palmetto Nursing", Address: i.Trip.Destination.Address}
	i.Trip.Destination, i.Claim.Ambulance.Destination = home, home
	i.Claim.Lines[0].Modifiers, i.Claim.Lines[1].Modifiers = []string{"HN"}, []string{"HN"}
	i.Trip.SNFStay = &engine.SNFStay{PartA: partA, Exclusion: exception}
}

func physician(signed engine.Date, at string) func(*sample.Item) {
	return func(i *sample.Item) {
		i.Trip.PCS = &engine.PCS{SignerName: "Dr. Vance", SignerRole: "attending_physician", SignerEmployer: "attending_physician", SignedDate: signed, SignedTime: at, CertifiesNecessity: sample.Yes()}
	}
}

func askedOn(on engine.Date, proof string) func(*sample.Item) {
	return func(i *sample.Item) {
		i.Trip.PCS, i.Trip.PCSAttempts = nil, []engine.PCSAttempt{{Date: on, To: "Dr. Vance", Proof: proof}}
		i.Trip.DateOfService, i.Claim.DateOfService, i.Trip.Signature.SignedDate = "2026-12-01", "2026-12-01", "2026-12-01"
	}
}

func contract(pcs, auth *bool) func(*sample.Item) {
	return func(i *sample.Item) {
		i.Trip.Payers[0].Kind, i.Claim.Payer.Kind, i.Trip.PCS = "commercial", "commercial", nil
		if pcs != nil || auth != nil {
			i.Trip.Payers[0].Contract = &engine.Contract{Source: "contract 7, page 3", PCSForNonEmergency: pcs, AuthForNonEmergency: auth}
		}
	}
}

// The line between right and wrong, from both sides. want is "clear", or the
// check, the result, and words from the reason.
func TestEdges(t *testing.T) {
	yes, no := sample.Yes(), sample.No()
	med := func(name, route string, n int, full *bool, by string) engine.Medication {
		return engine.Medication{Name: name, Route: route, Administrations: n, FullProtocolDose: full, DoneBy: by}
	}
	als2 := func(m ...engine.Medication) func(*sample.Item) {
		return func(i *sample.Item) {
			i.Trip.Care.Medications = m
			i.Claim.TotalCents += 195000 - i.Claim.Lines[0].ChargeCents
			i.Claim.Lines[0].HCPCS, i.Claim.Lines[0].ChargeCents = "A0433", 195000
		}
	}
	for _, c := range []struct {
		name, want string
		base       func(string) sample.Item
		change     func(*sample.Item)
	}{
		// Level.
		{"three full doses", "clear", sample.Emergency, als2(med("Epinephrine", "iv_push", 3, yes, "J. Okafor"))},
		{"two doses and an infusion", "clear", sample.Emergency, als2(med("Epinephrine", "iv_push", 2, yes, "J. Okafor"), med("Amiodarone", "iv_infusion", 9, yes, "J. Okafor"))},
		{"one infusion counted nine times", "level_of_service|stop|needs three", sample.Emergency, als2(med("Amiodarone", "iv_infusion", 9, yes, "J. Okafor"))},
		{"three doses, one of them partial", "level_of_service|stop|needs three", sample.Emergency, als2(med("Epinephrine", "iv_push", 2, yes, "J. Okafor"), med("Epinephrine", "iv_push", 1, no, "J. Okafor"))},
		{"three pills", "level_of_service|stop|ALS 2", sample.Emergency, als2(med("Aspirin", "oral", 3, yes, "J. Okafor"))},
		{"doses given by the EMT", "level_of_service|stop|not ALS staff", sample.Emergency, als2(med("Epinephrine", "iv_push", 3, yes, "T. Lindqvist"))},
		{"a procedure on the ALS 2 list", "clear", sample.Emergency, func(i *sample.Item) {
			als2()(i)
			i.Trip.Care.Procedures = append(i.Trip.Care.Procedures, engine.Procedure{Name: "endotracheal_intubation", DoneBy: "J. Okafor"})
		}},
		{"assessment alone, on an emergency", "clear", sample.Emergency, func(i *sample.Item) { i.Trip.Care.Procedures = nil }},
		{"assessment, and nobody recorded the need", "level_of_service|review|needed an ALS crew", sample.Emergency, func(i *sample.Item) {
			i.Trip.Care.Procedures, i.Trip.Call.ALSAssessmentNeededByCall = nil, nil
		}},
		{"assessment on a slow response", "level_of_service|stop|only on an emergency", sample.Emergency, func(i *sample.Item) {
			i.Trip.Care.Procedures, i.Trip.Call.ImmediateResponse = nil, no
		}},
		{"a procedure on neither list", "level_of_service|review|do not settle", sample.Emergency, func(i *sample.Item) {
			i.Trip.Care = engine.Care{Procedures: []engine.Procedure{{Name: "new_gadget", DoneBy: "J. Okafor"}}}
		}},
		{"billed low", "level_of_service|note|may support a higher level", sample.Emergency, func(i *sample.Item) { i.Claim.Lines[0].HCPCS = "A0429" }},
		{"emergency billed as routine", "level_of_service|note|may support a higher level", sample.Emergency, func(i *sample.Item) {
			i.Claim.Lines[0].HCPCS, i.Trip.Call.Repetitive, i.Trip.Patient.UnderPhysicianCare = "A0426", no, no
		}},
		{"specialty care between hospitals", "clear", sample.Emergency, func(i *sample.Item) {
			other := engine.Place{Kind: "hospital", Name: "Second Hospital", Address: i.Trip.Origin.Address}
			i.Trip.Origin, i.Claim.Ambulance.Origin = other, other
			i.Claim.Lines[0].HCPCS, i.Claim.Lines[0].Modifiers, i.Claim.Lines[1].Modifiers = "A0434", []string{"HH"}, []string{"HH"}
			i.Trip.Care.SpecialtyCare = &engine.SpecialtyCare{BeyondParamedicScope: yes, Provider: "A. Nurse", Care: "ventilator"}
		}},

		// The patient died.
		{"died before loading", "clear", sample.Emergency, diedFirst},
		{"died before loading, billed as ALS", "level_of_service|stop|basic rate only", sample.Emergency, func(i *sample.Item) { diedFirst(i); i.Claim.Lines[0].HCPCS = "A0427" }},
		{"died before loading, with a route", "origin_destination|stop|must carry QL", sample.Emergency, func(i *sample.Item) { diedFirst(i); i.Claim.Lines[0].Modifiers = []string{"RH"} }},
		{"died before loading, with miles", "mileage|stop|no miles to bill", sample.Emergency, func(i *sample.Item) { diedFirst(i); i.Claim.Ambulance.Miles = 1000 }},
		{"died before loading, billed as carried", "transport_happened|stop|died before loading", sample.Emergency, func(i *sample.Item) { diedFirst(i); i.Claim.Ambulance.Transported = true }},
		{"died before loading, private plan", "transport_happened|review|not confirmed", sample.Commercial, diedFirst},
		{"died before loading, assigned to Medicare", "signature|note|nobody had to sign", sample.Emergency, func(i *sample.Item) { diedFirst(i); i.Claim.AssignsBenefit = true }},
		{"died on the way, assigned to a private plan", "signature|review|could sign", sample.Commercial, func(i *sample.Item) {
			i.Trip.Outcome, i.Trip.Patient.DeathDate, i.Trip.Signature, i.Claim.AssignsBenefit = "died_after_loading", sample.Day, nil, true
		}},
		{"alive, assigned and nothing signed", "signature|stop|no signed form", sample.Emergency, func(i *sample.Item) { i.Trip.Signature = nil }},
		{"died before loading, Texas Medicaid", "clear", sample.Medicaid, diedInTexas(42, 50)},
		{"died before loading, Texas Medicaid, too many miles", "mileage|stop|supports 4.2 to the pickup", sample.Medicaid, diedInTexas(42, 60)},
		{"died before loading, Texas Medicaid, miles nobody charted", "mileage|stop|how far the ambulance drove", sample.Medicaid, func(i *sample.Item) {
			diedInTexas(42, 50)(i)
			i.Trip.Mileage.ToPickup = nil
		}},
		{"died on the way", "clear", sample.Emergency, func(i *sample.Item) {
			i.Trip.Outcome, i.Trip.Patient.DeathDate, i.Trip.Signature, i.Claim.AssignsBenefit = "died_after_loading", sample.Day, nil, false
		}},
		{"died the day the claim went", "clear", sample.Emergency, func(i *sample.Item) {
			i.Trip.Patient.DeathDate, i.Trip.Signature, i.Claim.AssignsBenefit = sample.AsOf, nil, false
		}},
		{"nobody recorded how the call ended", "transport_happened|stop|how the call ended", sample.Emergency, func(i *sample.Item) { i.Trip.Outcome = "" }},

		// The patient and the payer's record.
		{"eligibility matches", "clear", sample.Emergency, func(i *sample.Item) {
			i.Trip.Payers[0].Eligibility = &engine.Eligibility{CheckedDate: sample.Day, MemberID: "0F62HN3DA80", LastName: "PICKERING", FirstName: "Dale", BirthDate: "1944-07-15", Sex: "F"}
		}},
		{"eligibility has another birth date", "right_patient|stop|eligibility record", sample.Emergency, func(i *sample.Item) {
			i.Trip.Payers[0].Eligibility = &engine.Eligibility{CheckedDate: sample.Day, MemberID: "0F62-HN3-DA80", LastName: "Pickering", FirstName: "Dale", BirthDate: "1944-07-16", Sex: "F"}
		}},
		{"no eligibility record", "right_patient|note|not on file", sample.Emergency, nil},
		{"she married, and only this payer knows", "right_patient|note|as this payer spells it", sample.Emergency, func(i *sample.Item) {
			i.Claim.Patient.LastName, i.Claim.Payer.Subscriber.LastName = "Pickering-Hale", "Pickering-Hale"
			i.Trip.Payers[0].Eligibility = &engine.Eligibility{CheckedDate: sample.Day, MemberID: "0F62HN3DA80", LastName: "PICKERING HALE", FirstName: "Dale", BirthDate: "1944-07-15", Sex: "F"}
		}},
		{"the payer's name and nobody else's", "right_patient|stop|not the one in the chart", sample.Emergency, func(i *sample.Item) {
			i.Claim.Patient.LastName, i.Claim.Patient.FirstName = "Hale", "Robin"
			i.Trip.Payers[0].Eligibility = &engine.Eligibility{CheckedDate: sample.Day, MemberID: "0F62HN3DA80", LastName: "Hale", FirstName: "Robin", BirthDate: "1944-07-15", Sex: "F"}
		}},
		{"a name neither the chart nor the payer has", "right_patient|stop|not the one in the chart", sample.Emergency, func(i *sample.Item) {
			i.Claim.Patient.LastName = "Pickering-Hale"
			i.Trip.Payers[0].Eligibility = &engine.Eligibility{CheckedDate: sample.Day, MemberID: "0F62HN3DA80", LastName: "Pickering", FirstName: "Dale", BirthDate: "1944-07-15", Sex: "F"}
		}},
		{"a payer with this name for another birth date", "right_patient|stop|not the one in the chart", sample.Emergency, func(i *sample.Item) {
			i.Claim.Patient.LastName = "Pickering-Hale"
			i.Trip.Payers[0].Eligibility = &engine.Eligibility{CheckedDate: sample.Day, MemberID: "0F62HN3DA80", LastName: "Pickering-Hale", FirstName: "Dale", BirthDate: "1949-07-15", Sex: "F"}
		}},

		// Necessity.
		{"walked in, then collapsed", "clear", sample.Emergency, func(i *sample.Item) { i.Note.Narrative = "She walked to the door and collapsed." }},
		{"walked, with cannot-walk ticked", "medical_necessity|review|walked", sample.Emergency, func(i *sample.Item) {
			i.Note.Narrative, i.Trip.Necessity.CannotWalk = "She walked to the door.", yes
		}},
		{"in a chair during an emergency", "clear", sample.Emergency, func(i *sample.Item) { i.Note.Narrative = "Found sitting in a chair, gray and sweating." }},
		{"in a chair, with cannot-sit ticked", "medical_necessity|review|sitting in a chair", sample.Emergency, func(i *sample.Item) {
			i.Note.Narrative, i.Trip.Necessity.CannotSit = "Found sitting in a chair.", yes
		}},
		{"unable to walk", "clear", sample.Discharge, func(i *sample.Item) {
			i.Note.Narrative = "Patient is non-ambulatory, unable to stand on her own. Not walking to the bathroom. Usually walks with a cane."
		}},
		{"alert, with unconscious ticked", "medical_necessity|review|unconscious box", sample.CrewSigned, func(i *sample.Item) { i.Note.Narrative = "Alert and oriented on arrival." }},
		{"could get up, but was bleeding", "clear", sample.Discharge, func(i *sample.Item) {
			n := &i.Trip.Necessity
			n.CannotGetUpAlone, n.CannotWalk, n.CannotSit, n.Bleeding = no, no, no, yes
		}},
		{"could get up, but was restrained", "clear", sample.Discharge, func(i *sample.Item) {
			n := &i.Trip.Necessity
			n.CannotGetUpAlone, n.CannotWalk, n.CannotSit, n.Restrained = no, no, no, yes
		}},
		{"could sit, but not get up or walk", "clear", sample.Discharge, func(i *sample.Item) { i.Trip.Necessity.CannotSit = no }},
		{"bleeding on the claim and in the chart", "clear", sample.Emergency, func(i *sample.Item) { codes("08", "04")(i); i.Trip.Necessity.Bleeding = yes }},
		{"bleeding on the claim only", "medical_necessity|stop|visible bleeding", sample.Emergency, codes("08")},
		{"restraint on the claim and in the chart", "clear", sample.Emergency, func(i *sample.Item) { codes("07")(i); i.Trip.Necessity.Restrained = yes }},
		{"stretcher on the claim only", "medical_necessity|stop|by stretcher", sample.Emergency, func(i *sample.Item) { codes("04")(i); i.Trip.Necessity.Stretcher = nil }},
		{"confined to a chair", "clear", sample.Dialysis, func(i *sample.Item) { i.Trip.Necessity.CannotSit = no }},
		{"a short code filled up", "claim_lines|note|placeholders", sample.Emergency, func(i *sample.Item) {
			i.Trip.Diagnoses, i.Claim.Diagnoses = []string{"T07"}, []string{"T07XXXA"}
		}},
		{"a short code with only its last letter missing", "claim_lines|note|placeholders", sample.Emergency, func(i *sample.Item) {
			i.Trip.Diagnoses, i.Claim.Diagnoses = []string{"S79.912"}, []string{"S79912A"}
		}},
		{"a short code given a side", "claim_lines|review|says more than", sample.Emergency, func(i *sample.Item) {
			i.Trip.Diagnoses, i.Claim.Diagnoses = []string{"S79.91"}, []string{"S79912A"}
		}},
		{"a short code for a late effect", "claim_lines|review|says more than", sample.Emergency, func(i *sample.Item) {
			i.Trip.Diagnoses, i.Claim.Diagnoses = []string{"T07"}, []string{"T07XXXS"}
		}},
		{"no diagnosis", "medical_necessity|review|no diagnosis", sample.Emergency, func(i *sample.Item) { i.Claim.Diagnoses = nil }},
		{"a symptom the crew charted", "clear", sample.Emergency, func(i *sample.Item) {
			i.Claim.Diagnoses, i.Trip.Symptoms = append([]string{}, append(i.Claim.Diagnoses, "R0602")...), []string{"R06.02"}
		}},
		{"a code a person chose from the state's list", "clear", sample.Emergency, func(i *sample.Item) {
			i.Claim.Diagnoses, i.Trip.EmergencyCode = append([]string{}, append(i.Claim.Diagnoses, "R0602")...), "R06.02"
		}},
		{"a symptom nobody charted", "claim_lines|stop|not in the chart", sample.Emergency, func(i *sample.Item) {
			i.Claim.Diagnoses, i.Trip.Symptoms = append([]string{}, append(i.Claim.Diagnoses, "R0602")...), []string{"R50.9"}
		}},

		// Certification.
		{"signed 60 days before", "clear", sample.Dialysis, func(i *sample.Item) { i.Trip.PCS.SignedDate, i.Trip.PCS.ObtainedDate = sample.Day.Add(-60), sample.Day }},
		{"signed at the 48th hour", "clear", sample.Discharge, physician(sample.Day.Add(2), "14:32")},
		{"signed one minute later", "physician_certification|stop|more than 48 hours", sample.Discharge, physician(sample.Day.Add(2), "14:33")},
		{"signed four days later, no time", "physician_certification|stop|more than 48 hours", sample.Discharge, physician(sample.Day.Add(4), "")},
		{"signed the week before", "clear", sample.Discharge, physician(sample.Day.Add(-7), "")},
		{"nurse signed on day 16", "clear", sample.Discharge, func(i *sample.Item) { i.Trip.PCS.SignedDate = sample.AsOf }},
		{"nurse signed after day 21", "physician_certification|stop|limit is 21", sample.Discharge, func(i *sample.Item) {
			i.Trip.DateOfService, i.Claim.DateOfService, i.Trip.Signature.SignedDate, i.Trip.PCS.SignedDate = "2026-12-01", "2026-12-01", "2026-12-01", "2026-12-23"
		}},
		{"nurse signed on day 21", "clear", sample.Discharge, func(i *sample.Item) {
			i.Trip.DateOfService, i.Claim.DateOfService, i.Trip.Signature.SignedDate, i.Trip.PCS.SignedDate = "2026-12-01", "2026-12-01", "2026-12-01", "2026-12-22"
		}},
		{"asked on day 21, with a receipt", "clear", sample.Discharge, askedOn("2026-12-22", "signed_return_receipt")},
		{"asked on day 22", "physician_certification|stop|no signed receipt", sample.Discharge, askedOn("2026-12-23", "signed_return_receipt")},
		{"asked by phone", "physician_certification|stop|no signed receipt", sample.Discharge, askedOn("2026-12-03", "phone_call")},
		{"still inside the 21 days", "physician_certification|stop|Keep asking until 2027-01-04", sample.Discharge, func(i *sample.Item) { i.Trip.PCS = nil }},
		{"not under a physician's care", "clear", sample.Discharge, func(i *sample.Item) { i.Trip.PCS, i.Trip.Patient.UnderPhysicianCare = nil, no }},
		{"dated in the future", "physician_certification|stop|in the future", sample.Discharge, func(i *sample.Item) { i.Trip.PCS.SignedDate = sample.AsOf.Add(1) }},
		{"nurse signed, and the physician could have", "physician_certification|stop|could not be had", sample.Discharge, func(i *sample.Item) { i.Trip.PCS.PhysicianUnavailable = nil }},
		{"signed before a repeating trip, but came in after", "physician_certification|stop|came after", sample.Dialysis, func(i *sample.Item) { i.Trip.PCS.ObtainedDate = sample.Day.Add(1) }},
		{"asked on the day itself", "clear", sample.Discharge, askedOn("2026-12-01", "delivery_service_receipt")},
		{"nobody recorded if it repeats", "physician_certification|review|repeating", sample.Discharge, func(i *sample.Item) { i.Trip.Call.Repetitive = nil }},

		// Plans.
		{"plan with no contract on file", "physician_certification|note|not on file", sample.Discharge, contract(nil, nil)},
		{"plan that asks for neither", "clear", sample.Discharge, contract(no, no)},
		{"plan that wants a certification", "physician_certification|stop|No certification", sample.Discharge, contract(yes, no)},
		{"plan that wants approval", "prior_authorization|stop|contract asks", sample.Discharge, contract(no, yes)},
		{"first six repeating trips", "clear", sample.Dialysis, func(i *sample.Item) {
			n := 5
			i.Trip.RepetitiveBefore, i.Trip.Authorizations, i.Claim.Authorization = &n, nil, ""
		}},
		{"seventh repeating trip", "prior_authorization|review|no approved number", sample.Dialysis, func(i *sample.Item) {
			n := 6
			i.Trip.RepetitiveBefore, i.Trip.Authorizations, i.Claim.Authorization = &n, nil, ""
		}},
		{"Texas Medicaid after Medicare paid", "prior_authorization|note|in case Medicare denies", sample.Discharge, medicaidSecond("medicare", 8000, "CO", "45")},
		{"Texas Medicaid after a deductible", "prior_authorization|note|in case Medicare denies", sample.Discharge, medicaidSecond("medicare_advantage", 0, "PR", "1")},
		{"Texas Medicaid after Medicare refused", "prior_authorization|stop|no approved number", sample.Discharge, medicaidSecond("medicare", 0, "CO", "50")},
		{"Texas Medicaid after another plan paid", "prior_authorization|stop|no approved number", sample.Discharge, medicaidSecond("commercial", 8000, "CO", "45")},

		// Where it went.
		{"unknown kind of place", "origin_destination|stop|what kind of place", sample.Emergency, func(i *sample.Item) { i.Trip.Destination.Kind = "mall" }},
		{"kidney disease not recorded", "origin_destination|stop|end-stage", sample.Dialysis, func(i *sample.Item) { i.Trip.Patient.ESRD = nil }},
		{"home not recorded", "origin_destination|stop|patient's home", sample.Dialysis, func(i *sample.Item) {
			i.Trip.Origin.IsPatientsHome, i.Claim.Ambulance.Origin.IsPatientsHome = nil, nil
		}},
		{"to a helicopter pad", "origin_destination|review|transfer point", sample.Emergency, func(i *sample.Item) {
			pad := engine.Place{Kind: "transfer_point", Name: "Pad", Address: i.Trip.Destination.Address}
			i.Trip.Destination, i.Claim.Ambulance.Destination = pad, pad
			i.Claim.Lines[0].Modifiers, i.Claim.Lines[1].Modifiers = []string{"RI"}, []string{"RI"}
		}},

		// Miles.
		{"rounded up to the next tenth", "clear", sample.Emergency, func(i *sample.Item) {
			drive(i, 94, 95)
			v := engine.Quantity(109_410) // 9.41 loaded miles
			i.Trip.Mileage.OdometerAtDestination, i.Trip.Mileage.Charted = &v, nil
		}},
		{"100 miles or more goes to a whole mile", "clear", sample.Emergency, func(i *sample.Item) { drive(i, 1001, 1010) }},
		{"but not two", "mileage|stop|supports 101 at most", sample.Emergency, func(i *sample.Item) { drive(i, 1001, 1020) }},
		{"99.9 miles is not 100", "mileage|stop|supports 99.9 at most", sample.Emergency, func(i *sample.Item) { drive(i, 999, 1000) }},
		{"only one odometer reading", "clear", sample.Emergency, func(i *sample.Item) { i.Trip.Mileage.OdometerAtDestination = nil }},
		{"the two mileage figures differ", "mileage|stop|ambulance details say", sample.Emergency, func(i *sample.Item) { i.Claim.Ambulance.Miles = *q(93) }},
		{"billed fewer miles", "mileage|note|supports 9.4", sample.Emergency, func(i *sample.Item) { drive(i, 94, 90) }},
		{"just under 3 miles over the map", "clear", sample.Emergency, func(i *sample.Item) { drive(i, 94, 94); i.Trip.Mileage.Mapped = q(65) }},
		{"3 miles over a short map", "mileage|review|the map shows 6.4", sample.Emergency, func(i *sample.Item) { drive(i, 94, 94); i.Trip.Mileage.Mapped = q(64) }},
		{"3 miles over a long map", "clear", sample.Emergency, func(i *sample.Item) { drive(i, 530, 530); i.Trip.Mileage.Mapped = q(500) }},
		{"a plan billed a whole mile", "mileage|review|rounding up", sample.Commercial, func(i *sample.Item) { drive(i, 94, 100) }},
		{"a plan billed two more miles", "mileage|stop|at most", sample.Commercial, func(i *sample.Item) { drive(i, 94, 110) }},

		// Signatures.
		{"a guardian signed", "clear", sample.Emergency, func(i *sample.Item) {
			s := i.Trip.Signature
			s.Kind, s.SignerName, s.Relationship, s.WhyPatientCouldNot = "representative", "Pat Doe", "legal_guardian", "sedated"
		}},
		{"a guardian signed, no reason", "signature|stop|why the patient could not", sample.Emergency, func(i *sample.Item) {
			s := i.Trip.Signature
			s.Kind, s.SignerName, s.Relationship = "representative", "Pat Doe", "legal_guardian"
		}},
		{"the medic signed as a representative", "signature|stop|crew has its own rule", sample.Emergency, func(i *sample.Item) {
			s := i.Trip.Signature
			s.Kind, s.SignerName, s.Relationship, s.WhyPatientCouldNot = "representative", "J. Okafor", "arranges_care", "sedated"
		}},
		{"the hospital's own statement", "clear", sample.CrewSigned, func(i *sample.Item) {
			i.Trip.Signature.FacilityProof, i.Trip.Signature.FacilityProofDate = "facility_statement", sample.Day
		}},
		{"the hospital's statement came a day late", "signature|stop|when the patient arrived", sample.CrewSigned, func(i *sample.Item) {
			i.Trip.Signature.FacilityProof, i.Trip.Signature.FacilityProofDate = "facility_statement", sample.Day.Add(1)
		}},
		{"no date on the hospital's record", "signature|stop|date the facility's record", sample.CrewSigned, func(i *sample.Item) { i.Trip.Signature.FacilityProofDate = "" }},
		{"signed the day the claim goes", "clear", sample.Emergency, func(i *sample.Item) { i.Trip.Signature.SignedDate = sample.AsOf }},
		{"signature dated tomorrow", "signature|stop|in the future", sample.Emergency, func(i *sample.Item) { i.Trip.Signature.SignedDate = sample.AsOf.Add(1) }},
		{"no arrival time", "signature|stop|date and time", sample.CrewSigned, func(i *sample.Item) { i.Trip.Signature.ReceivedTime = "" }},
		{"no receiving hospital", "signature|stop|receiving facility", sample.CrewSigned, func(i *sample.Item) { i.Trip.Signature.ReceivingFacility = "" }},
		{"someone else could have signed", "signature|stop|nobody else", sample.CrewSigned, func(i *sample.Item) { i.Trip.Signature.NobodyElseCouldSign = no }},
		{"Medicaid with no signature", "clear", sample.Medicaid, func(i *sample.Item) { i.Trip.Signature, i.Claim.AssignsBenefit = nil, false }},

		// Late entries.
		{"a correction made that same day", "clear", sample.Emergency, func(i *sample.Item) {
			i.Note.Changes = []engine.ChartChange{{Field: "crew", Author: "J. Okafor", Date: sample.Day, Labelled: yes, Reason: "Fixed a name."}}
		}},

		// Stays.
		{"admitted that same day", "clear", sample.Emergency, func(i *sample.Item) { i.Trip.InpatientStay = &engine.InpatientStay{Admitted: sample.Day} }},
		{"discharged that same day", "clear", sample.Discharge, func(i *sample.Item) {
			i.Trip.InpatientStay = &engine.InpatientStay{Admitted: sample.Day.Add(-4), Discharged: sample.Day}
		}},
		{"still an inpatient", "patient_status|stop|inpatient", sample.Emergency, func(i *sample.Item) { i.Trip.InpatientStay = &engine.InpatientStay{Admitted: sample.Day.Add(-1)} }},
		{"to a nursing home, stay not recorded", "patient_status|stop|does not say whether Medicare Part A", sample.Discharge, func(i *sample.Item) { nursingHome(i, nil, "") }},
		{"to a nursing home, not a Part A stay", "clear", sample.Discharge, func(i *sample.Item) { nursingHome(i, no, "") }},
		{"to a nursing home, on admission day", "clear", sample.Discharge, func(i *sample.Item) { nursingHome(i, yes, "admission_day") }},
		{"no pickup time", "overlapping_trips|note|time is missing", sample.Emergency, func(i *sample.Item) { i.Trip.PickupTime = "" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			i := c.base("1")
			if c.change != nil {
				c.change(&i)
			}
			i.Claim.TotalCents = 0
			for _, l := range i.Claim.Lines {
				i.Claim.TotalCents += l.ChargeCents
			}
			r := check(t, ready(t), i)["C-1"]
			if c.want == "clear" {
				if r.Decision != "clear" {
					t.Errorf("it should pass: %v", bad(r.Findings))
				}
				return
			}
			w := strings.Split(c.want, "|")
			finding(t, r, w[0], w[1], w[2])
			if others := slices.DeleteFunc(bad(r.Findings), func(s string) bool { return strings.Contains(s, " "+w[0]+": ") }); len(others) > 0 {
				t.Errorf("other checks spoke up too: %v", others)
			}
			if want := map[string]string{"note": "clear"}[w[1]]; want == "" && r.Decision != w[1] || want != "" && r.Decision != want {
				t.Errorf("the claim is %s", r.Decision)
			}
		})
	}
}

// medicaidSecond makes the claim one to Texas Medicaid, after another payer
// answered each line the same way.
func medicaidSecond(first string, paid int64, group, reason string) func(*sample.Item) {
	return func(i *sample.Item) {
		p := i.Claim.Payer
		p.Kind, p.Position, p.Adjudication = first, "P", &engine.Adjudication{Date: sample.Day}
		for _, l := range i.Claim.Lines {
			p.Adjudication.Lines = append(p.Adjudication.Lines, engine.AdjudicatedLine{HCPCS: l.HCPCS, PaidCents: paid, Adjustments: []engine.Adjustment{{Group: group, Reason: reason, AmountCents: l.ChargeCents - paid}}})
		}
		i.Claim.OtherPayers, i.Claim.Payer.Kind, i.Claim.Payer.Position = []engine.ClaimPayer{p}, "texas_medicaid", "S"
		i.Trip.Payers[0].Kind = "texas_medicaid"
		i.Trip.Authorizations, i.Claim.Authorization = nil, ""
	}
}
