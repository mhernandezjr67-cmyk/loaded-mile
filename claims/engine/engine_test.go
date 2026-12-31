package engine

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func T() *bool { b := true; return &b }
func F() *bool { b := false; return &b }
func q(s string) *Quantity {
	v, err := ParseQuantity(s)
	if err != nil {
		panic(err)
	}
	return &v
}
func n(i int) *int { return &i }

var tx = Address{"100 Heron Bay Ln", "Houston", "TX", "77089"}

func sampleAgency() Agency {
	return Agency{AgencyID: "BAY", Name: "Bayline EMS", NPI: "9000000015", TaxID: "00-1234567", Address: Address{"12 Dock St", "Houston", "TX", "770890001"},
		InstitutionBased: F(), AcceptsAssignment: T(), ALSProcedures: []string{"IV access", "Cardiac monitor"}, BLSProcedures: []string{"Splinting", "Vital signs"},
		PricesCents: map[string]int64{"A0425": 2200, "A0426": 110000, "A0427": 165000, "A0428": 87500, "A0429": 115000, "A0433": 195000, "A0434": 230000}}
}

// emergency is a clean 911 BLS trip billed to Medicare.
func emergency() Trip {
	return Trip{AgencyID: "BAY", TripID: "1001", DateOfService: "2026-12-01", PickupTime: "09:00", DropoffTime: "09:40", Vehicle: "ground", Outcome: Transported,
		Patient:         Patient{LastName: "Calloway", FirstName: "Denise", BirthDate: "1948-03-09", Sex: "F", Address: tx, MedicareBasis: "age"},
		PatientsOnBoard: 1, Call: Call{EmergencyLine: T(), ImmediateResponse: T()},
		Crew:   []CrewMember{{"J. Okafor", "paramedic"}, {"T. Lindqvist", "emt"}},
		Care:   Care{Procedures: []Procedure{{"Splinting", "T. Lindqvist"}}},
		Origin: Place{Kind: "residence", Name: "Residence", Address: tx}, Destination: Place{Kind: "hospital", Name: "St. Brendan Medical Center", Address: Address{"4100 Heron Bay Ln", "Houston", "TX", "77030"}},
		NearestAppropriate: T(), Mileage: Mileage{Charted: q("9.31")}, Necessity: Necessity{Reason: "hip pain after a fall, unable to stand", Stretcher: T()}, Diagnoses: []string{"M25.551"},
		Signature: &Signature{Kind: "patient", SignedDate: "2026-12-01", AuthorizesBilling: T(), AssignsBenefits: T(), ReleasesInformation: T()},
		Payers:    []Payer{{Kind: Medicare, Name: "Medicare Part B", OfficeAllyID: "TESTMCR", MemberID: "0K41-RT7-WE29", Active: T()}}}
}

// discharge is a clean one-time non-emergency trip with a physician certification.
func discharge() Trip {
	t := emergency()
	t.TripID = "1002"
	t.Call = Call{EmergencyLine: F(), Scheduled: T(), Repetitive: F()}
	t.Origin, t.Destination = t.Destination, Place{Kind: "residence", Name: "Residence", Address: tx, IsPatientsHome: T()}
	t.TransportReason = "nearest_facility"
	t.Patient.UnderPhysicianCare, t.Patient.FacilityResident = T(), T()
	t.PCS = &PCS{SignerName: "A. Reyes", SignerRole: "attending_physician", SignerEmployer: "treating_facility", SignedDate: "2026-12-02", CertifiesNecessity: T()}
	return t
}

// dialysis is a clean repeating trip with prior authorization.
func dialysis() Trip {
	t := discharge()
	t.TripID = "1003"
	t.Origin, t.Destination = t.Destination, Place{Kind: "dialysis_center", Name: "Clearwater Dialysis Center", Address: Address{"88 Kestrel Way", "Houston", "TX", "77037"}}
	t.Patient.ESRD, t.Call.Repetitive = T(), T()
	t.PCS.SignedDate = "2026-11-10"
	t.Authorizations = []Authorization{{Kind: "medicare_rsnat", Number: "TESTUTN0001", Decision: "approved", ValidFrom: "2026-11-15", ValidTo: "2027-01-13"}}
	return t
}

func medicaid(t Trip) Trip {
	t.Payers = []Payer{{Kind: TexasMedicaid, Name: "Texas Medicaid", OfficeAllyID: "TESTTXM", MemberID: "012345678", Active: T()}}
	return t
}

func commercial(t Trip) Trip {
	t.Payers = []Payer{{Kind: Commercial, Name: "Meridian Health Plan", OfficeAllyID: "TESTMER", MemberID: "0RP51720486", Active: T(),
		Contract: &Contract{Source: "Meridian contract, section 4", FilingLimitDays: n(180), AuthForNonEmergency: F(), PCSForNonEmergency: F()}}}
	t.Mileage = Mileage{Charted: q("9.3")}
	return t
}

func check(t *testing.T, trip Trip, change ...func(*Batch)) Result {
	t.Helper()
	b := &Batch{AsOf: "2026-12-18", TestData: true, Agencies: []Agency{sampleAgency()}, Trips: []Trip{trip}}
	for _, f := range change {
		f(b)
	}
	r := b.Check().Results[0]
	for _, h := range r.Holds {
		if len(h.Sources) == 0 || h.Reason == "" {
			t.Errorf("hold without a reason or source: %+v", h)
		}
	}
	for _, f := range r.Fixes {
		if len(f.Sources) == 0 || f.Reason == "" {
			t.Errorf("fix without a reason or source: %+v", f)
		}
	}
	return r
}

func ready(t *testing.T, r Result) *Claim {
	t.Helper()
	if r.Status != Ready || r.Claim == nil {
		t.Fatalf("want ready, got %s: %+v", r.Status, r.Holds)
	}
	return r.Claim
}

func fixed(r Result, field string) *Fix {
	for i := range r.Fixes {
		if r.Fixes[i].Field == field {
			return &r.Fixes[i]
		}
	}
	return nil
}

func TestCleanTrips(t *testing.T) {
	for _, c := range []struct {
		name, code, mods, miles string
		cents                   int64
		trip                    Trip
	}{
		{"emergency", "A0429", "RH", "9.4", 115000 + 20680, emergency()},
		{"discharge", "A0428", "HR", "9.4", 87500 + 20680, discharge()},
		{"dialysis", "A0428", "RJ", "9.4", 87500 + 20680, dialysis()},
		{"Texas Medicaid emergency", "A0429", "RH ET", "9.3", 115000 + 20460, func() Trip { t := medicaid(emergency()); t.Mileage.Charted = q("9.3"); return t }()},
		{"commercial", "A0429", "RH", "9.3", 115000 + 20460, commercial(emergency())},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := check(t, c.trip)
			cl := ready(t, r)
			if l := cl.Lines[0]; l.HCPCS != c.code || strings.Join(l.Modifiers, " ") != c.mods {
				t.Errorf("got %s %v", l.HCPCS, l.Modifiers)
			}
			if cl.Lines[1].Units.String() != c.miles || cl.TotalCents != c.cents {
				t.Errorf("got %s miles, %d cents", cl.Lines[1].Units, cl.TotalCents)
			}
			if len(r.Fixes) != 0 {
				t.Errorf("a clean trip was changed: %+v", r.Fixes)
			}
			if len(cl.ClaimID) != 14 {
				t.Errorf("claim_id %q must be 14 characters", cl.ClaimID)
			}
			if len(r.Checks) < len(AllRules)-1 {
				t.Errorf("only %d checks were reported", len(r.Checks))
			}
		})
	}
}

// Every way a trip can be held. want is part of the plain reason.
func TestHolds(t *testing.T) {
	sct := func(s SpecialtyCare) func(*Trip) {
		return func(t *Trip) { t.Care.SpecialtyCare = &s }
	}
	iv := func(name string, count int, full *bool) Medication {
		return Medication{name, "iv_push", count, full, "J. Okafor"}
	}
	crewSig := func(t *Trip) {
		t.Signature = &Signature{Kind: "crew", CrewMember: "J. Okafor", CrewStatementDate: "2026-12-01", WhyPatientCouldNot: "altered mental status", NobodyElseCouldSign: T(), ReceivingFacility: "St. Brendan Medical Center, Houston", ReceivedDate: "2026-12-01", ReceivedTime: "09:40", FacilityProof: "admission_sheet", FacilityProofDate: "2026-12-03", AssignsBenefits: T(), ReleasesInformation: T()}
	}
	nurse := func(t *Trip) {
		t.PCS = &PCS{SignerName: "B. Cho", SignerRole: "registered_nurse", SignerEmployer: "treating_facility", KnowsPatient: T(), PhysicianUnavailable: T(), SignedDate: "2026-12-01", CertifiesNecessity: T()}
	}
	ghp := func(size int, multi *bool, job *bool) func(*Trip) {
		return func(t *Trip) {
			t.Payers = append(t.Payers, Payer{Kind: Commercial, Name: "Job Plan", OfficeAllyID: "TESTJOB", MemberID: "0JOB1", Active: T(), GroupPlan: &GroupPlan{job, &size, multi}})
		}
	}
	for _, c := range []struct {
		name, rule, want string
		trip             Trip
		change           func(*Trip)
	}{
		// record
		{"future trip", "record", "in the future", emergency(), func(t *Trip) { t.DateOfService = "2027-01-05" }},
		{"no date", "record", "no date of service", emergency(), func(t *Trip) { t.DateOfService = "" }},
		{"air", "record", "ground ambulances only", emergency(), func(t *Trip) { t.Vehicle = "helicopter" }},
		{"no outcome", "record", "how the trip ended", emergency(), func(t *Trip) { t.Outcome = "" }},
		{"no transport, plan", "record", "Nobody was transported", commercial(emergency()), func(t *Trip) { t.Outcome = NoTransport }},
		{"one crew", "record", "fewer than two crew", emergency(), func(t *Trip) { t.Crew = t.Crew[:1] }},
		{"crew level", "record", "certification level", emergency(), func(t *Trip) { t.Crew[1].Level = "" }},
		// payer order
		{"nobody checked coverage", "payer_order", "Nobody has confirmed", emergency(), func(t *Trip) { t.Payers[0].Active = nil }},
		{"no payer", "payer_order", "No active coverage", emergency(), func(t *Trip) { t.Payers = nil }},
		{"inactive only", "payer_order", "No active coverage", emergency(), func(t *Trip) { t.Payers[0].Active = F() }},
		{"injury cover unknown", "payer_order", "covers this injury", emergency(), func(t *Trip) {
			t.Payers = append(t.Payers, Payer{Kind: AutoNoFault, Name: "Pelican Auto", Active: T()})
		}},
		{"Medicare and Advantage", "payer_order", "only one of them", emergency(), func(t *Trip) {
			t.Payers = append(t.Payers, Payer{Kind: MedicareAdvantage, Name: "Gulfstar", Active: T()})
		}},
		{"supplement alone", "payer_order", "no active Medicare", emergency(), func(t *Trip) { t.Payers[0].Kind = MedicareSupp }},
		{"unknown kind", "payer_order", "not one this engine knows", emergency(), func(t *Trip) { t.Payers[0].Kind = "mystery" }},
		{"two plans", "payer_order", "which pays first", commercial(emergency()), func(t *Trip) { p := t.Payers[0]; p.Name = "Second Plan"; t.Payers = append(t.Payers, p) }},
		{"two injury payers", "payer_order", "which pays first", emergency(), func(t *Trip) {
			t.Payers = append(t.Payers, Payer{Kind: AutoNoFault, Name: "Pelican Auto", Active: T(), CoversThisInjury: T()}, Payer{Kind: Liability, Name: "Heron Liability", Active: T(), CoversThisInjury: T()})
		}},
		{"job plan unknown", "payer_order", "comes from a job", emergency(), func(t *Trip) { t.Payers = append(t.Payers, Payer{Kind: Commercial, Name: "Job Plan", Active: T()}) }},
		{"current job unknown", "payer_order", "someone's current job", emergency(), ghp(50, F(), nil)},
		{"employer size unknown", "payer_order", "employer's size", emergency(), func(t *Trip) { ghp(50, F(), T())(t); t.Payers[1].GroupPlan.EmployerSize = nil }},
		{"shared plan", "payer_order", "Several employers", emergency(), ghp(5, T(), T())},
		{"why Medicare", "payer_order", "why the patient has Medicare", emergency(), func(t *Trip) { ghp(50, F(), T())(t); t.Patient.MedicareBasis = "" }},
		{"kidney start", "payer_order", "start month is missing", emergency(), func(t *Trip) { ghp(50, F(), T())(t); t.Patient.MedicareBasis = "esrd" }},
		{"kidney start later", "payer_order", "before the Medicare start", emergency(), func(t *Trip) {
			ghp(50, F(), T())(t)
			t.Patient.MedicareBasis, t.Patient.ESRDMedicareStart = "esrd", "2027-01-01"
		}},
		{"Advantage and job plan", "payer_order", "rule for that pair", emergency(), func(t *Trip) { ghp(50, F(), T())(t); t.Payers[0].Kind = MedicareAdvantage }},
		{"all answered", "payer_order", "already answered", emergency(), func(t *Trip) { t.Payers[0].Adjudication = &Adjudication{Date: "2026-12-10"} }},
		{"wrong one answered", "payer_order", "should have been billed first", emergency(), func(t *Trip) { ghp(50, F(), T())(t); t.Payers[0].Adjudication = &Adjudication{Date: "2026-12-10"} }},
		{"four payers", "payer_order", "More than three", emergency(), func(t *Trip) {
			t.PayerOrderProof = "called all"
			for i := 0; i < 3; i++ {
				t.Payers = append(t.Payers, Payer{Kind: OtherMedicaid, Name: "M", Active: T()})
			}
		}},
		// identity
		{"two details differ", "patient_identity", "last name and birth date", emergency(), func(t *Trip) {
			t.Payers[0].Eligibility = &Eligibility{"2026-12-02", "0K41RT7WE29", "Callaway", "Denise", "1948-09-03", "F"}
		}},
		{"answer incomplete", "patient_identity", "not enough to prove", emergency(), func(t *Trip) {
			t.Payers[0].Eligibility = &Eligibility{"2026-12-02", "0K41RT7WE29", "Callaway", "Denise", "", "F"}
		}},
		{"no member ID", "patient_identity", "member ID", emergency(), func(t *Trip) { t.Payers[0].MemberID = "" }},
		{"bad Medicare number", "patient_identity", "right pattern", emergency(), func(t *Trip) { t.Payers[0].MemberID = "0S41RT7WE29" }},
		{"no birth date", "patient_identity", "birth date or sex", emergency(), func(t *Trip) { t.Patient.BirthDate = "" }},
		{"born after trip", "patient_identity", "after the trip", emergency(), func(t *Trip) { t.Patient.BirthDate = "2026-12-05" }},
		// level of service
		{"dispatch unknown", "level_of_service", "911 call answered at once", emergency(), func(t *Trip) { t.Call.EmergencyLine = nil }},
		{"response unknown", "level_of_service", "911 call answered at once", emergency(), func(t *Trip) { t.Call.ImmediateResponse = nil }},
		{"died, plan", "level_of_service", "died before loading", commercial(emergency()), func(t *Trip) { t.Outcome = DiedBeforeLoading }},
		{"died, Medicaid", "level_of_service", "died before loading", medicaid(emergency()), func(t *Trip) { t.Outcome = DiedBeforeLoading }},
		{"specialty facts missing", "level_of_service", "Specialty care is charted", emergency(), sct(SpecialtyCare{T(), "", "vent"})},
		{"specialty from home", "level_of_service", "between hospitals", emergency(), sct(SpecialtyCare{T(), "Nurse", "vent"})},
		{"ALS2 by an EMT", "level_of_service", "endotracheal intubation, but not", emergency(), func(t *Trip) { t.Care.Procedures = []Procedure{{"endotracheal_intubation", "T. Lindqvist"}} }},
		{"dose unknown", "level_of_service", "may be three IV doses", emergency(), func(t *Trip) {
			t.Care.Medications = []Medication{iv("epinephrine", 2, T()), iv("amiodarone", 1, nil)}
		}},
		{"unlisted procedure", "level_of_service", "do not settle", emergency(), func(t *Trip) { t.Care.Procedures = []Procedure{{"Capnography", "J. Okafor"}} }},
		{"ALS procedure by an EMT", "level_of_service", "reserved for ALS staff", emergency(), func(t *Trip) { t.Care.Procedures = []Procedure{{"IV access", "T. Lindqvist"}} }},
		{"IV drug alone", "level_of_service", "IV drug is charted", emergency(), func(t *Trip) { t.Care.Medications = []Medication{iv("ondansetron", 1, T())} }},
		{"assessment by an EMT", "level_of_service", "assessment is charted", emergency(), func(t *Trip) { t.Care.ALSAssessmentBy = "T. Lindqvist" }},
		{"assessment need unknown", "level_of_service", "needed an ALS crew", emergency(), func(t *Trip) { t.Care.ALSAssessmentBy = "J. Okafor" }},
		// origin and destination
		{"unknown place", "origin_destination", "No confirmed origin", emergency(), func(t *Trip) { t.Destination.Kind = "critical_access_hospital" }},
		{"stop as origin", "origin_destination", "No confirmed origin", emergency(), func(t *Trip) { t.Origin.Kind = "physician_stop" }},
		{"home to office", "origin_destination", "as a covered trip", emergency(), func(t *Trip) { t.Destination.Kind = "physician_office" }},
		{"helipad", "origin_destination", "transfer point", emergency(), func(t *Trip) { t.Destination.Kind = "transfer_point" }},
		{"kidney disease unknown", "origin_destination", "end-stage kidney", dialysis(), func(t *Trip) { t.Patient.ESRD = nil }},
		{"no kidney disease", "origin_destination", "as a covered trip", dialysis(), func(t *Trip) { t.Patient.ESRD = F() }},
		{"dialysis, home unknown", "origin_destination", "patient's home", dialysis(), func(t *Trip) { t.Origin.IsPatientsHome = nil }},
		{"discharge, home unknown", "origin_destination", "patient's home", discharge(), func(t *Trip) { t.Destination.IsPatientsHome = nil }},
		{"discharge, not home", "origin_destination", "as a covered trip", discharge(), func(t *Trip) { t.Destination.IsPatientsHome = F() }},
		{"nearest unknown", "origin_destination", "nearest facility", emergency(), func(t *Trip) { t.NearestAppropriate = nil }},
		{"not nearest", "origin_destination", "nearer facility", emergency(), func(t *Trip) { t.NearestAppropriate = F() }},
		{"inpatient", "origin_destination", "hospital inpatient", emergency(), func(t *Trip) { t.InpatientStay = &InpatientStay{"2026-11-29", "2026-12-04"} }},
		{"nursing stay unknown", "origin_destination", "Part A was covering", emergency(), func(t *Trip) { t.Origin.Kind = "skilled_nursing" }},
		{"nursing stay Part A", "origin_destination", "covered by Part A", emergency(), func(t *Trip) { t.Origin.Kind = "skilled_nursing"; t.SNFStay = &SNFStay{PartA: T()} }},
		{"wrong Part A exception", "origin_destination", "covered by Part A", emergency(), func(t *Trip) { t.Origin.Kind = "skilled_nursing"; t.SNFStay = &SNFStay{T(), "admission_day"} }},
		// modifiers
		{"patients unknown", "modifiers", "how many patients", emergency(), func(t *Trip) { t.PatientsOnBoard = 0 }},
		{"two patients, plan", "modifiers", "More than one patient", commercial(emergency()), func(t *Trip) { t.PatientsOnBoard = 2 }},
		{"two patients, Medicaid", "modifiers", "names and numbers", medicaid(emergency()), func(t *Trip) { t.PatientsOnBoard = 2 }},
		{"strange modifier", "modifiers", "added modifier GA", emergency(), func(t *Trip) { t.Draft = &Draft{Modifiers: []string{"RH", "GA"}} }},
		// mileage
		{"odometer backwards", "mileage", "not higher", emergency(), func(t *Trip) { t.Mileage = Mileage{OdometerAtPickup: q("20"), OdometerAtDestination: q("20")} }},
		{"odometer disagrees", "mileage", "Ask the crew", emergency(), func(t *Trip) { t.Mileage.OdometerAtPickup, t.Mileage.OdometerAtDestination = q("100"), q("112") }},
		{"no miles", "mileage", "No loaded miles", emergency(), func(t *Trip) { t.Mileage = Mileage{} }},
		{"zero miles", "mileage", "No loaded miles", emergency(), func(t *Trip) { t.Mileage.Charted = q("0") }},
		{"huge miles", "mileage", "too high", emergency(), func(t *Trip) { t.Mileage.Charted = q("10000") }},
		{"rounding unknown", "mileage", "rounded", medicaid(emergency()), nil},
		// necessity
		{"no reason", "medical_necessity", "does not say why", emergency(), func(t *Trip) { t.Necessity.Reason = " " }},
		// PCS
		{"repeating unknown", "pcs", "scheduled repeating trip", discharge(), func(t *Trip) { t.Call.Repetitive = nil }},
		{"unsigned", "pcs", "not signed or not dated", discharge(), func(t *Trip) { t.PCS.SignedDate = "" }},
		{"does not certify", "pcs", "other transport was unsafe", discharge(), func(t *Trip) { t.PCS.CertifiesNecessity = nil }},
		{"repeating, nurse signed", "pcs", "attending physician's own", dialysis(), func(t *Trip) { t.PCS.SignerRole = "registered_nurse" }},
		{"repeating, signed after", "pcs", "before the trip", dialysis(), func(t *Trip) { t.PCS.SignedDate = "2026-12-02" }},
		{"repeating, got it after", "pcs", "before the trip", dialysis(), func(t *Trip) { t.PCS.ObtainedDate = "2026-12-02" }},
		{"repeating, 61 days", "pcs", "61 days before", dialysis(), func(t *Trip) { t.PCS.SignedDate = "2026-10-01" }},
		{"repeating, none", "pcs", "none is on file", dialysis(), func(t *Trip) { t.PCS = nil }},
		{"crew signed", "pcs", "works for the ambulance company", discharge(), func(t *Trip) { nurse(t); t.PCS.SignerName = "T. Lindqvist" }},
		{"company signed", "pcs", "works for the ambulance company", discharge(), func(t *Trip) { nurse(t); t.PCS.SignerEmployer = "ambulance_company" }},
		{"aide signed", "pcs", "not on the list", discharge(), func(t *Trip) { nurse(t); t.PCS.SignerRole = "nurse_aide" }},
		{"outside nurse", "pcs", "must work for", discharge(), func(t *Trip) { nurse(t); t.PCS.SignerEmployer = "insurer" }},
		{"nurse did not know patient", "pcs", "first hand", discharge(), func(t *Trip) { nurse(t); t.PCS.KnowsPatient = nil }},
		{"why not the doctor", "pcs", "could not be had", discharge(), func(t *Trip) { nurse(t); t.PCS.PhysicianUnavailable = nil }},
		{"nurse, 22 days", "pcs", "21 days allowed", discharge(), func(t *Trip) { nurse(t); t.DateOfService = "2026-11-09" }},
		{"nurse, future", "pcs", "in the future", discharge(), func(t *Trip) { nurse(t); t.PCS.SignedDate = "2026-12-20" }},
		{"two days, no times", "pcs", "times are missing", discharge(), func(t *Trip) { t.PCS.SignedDate = "2026-12-03" }},
		{"49 hours", "pcs", "more than 48 hours", discharge(), func(t *Trip) { t.PCS.SignedDate, t.PCS.SignedTime = "2026-12-03", "10:40" }},
		{"three days", "pcs", "more than 48 hours", discharge(), func(t *Trip) { t.PCS.SignedDate = "2026-12-04" }},
		{"none, still asking", "pcs", "Keep asking until 2026-12-22", discharge(), func(t *Trip) { t.PCS = nil }},
		{"none, no proof", "pcs", "no signed receipt", discharge(), func(t *Trip) { t.PCS = nil; t.DateOfService = "2026-11-02" }},
		{"plan terms missing", "pcs", "wants a physician certification", commercial(discharge()), func(t *Trip) { t.Payers[0].Contract = nil }},
		// signature
		{"none", "signature", "No signature", emergency(), func(t *Trip) { t.Signature = nil }},
		{"kind missing", "signature", "who signed", emergency(), func(t *Trip) { t.Signature.Kind = "" }},
		{"no consent", "signature", "lets the agency bill", emergency(), func(t *Trip) { t.Signature.AuthorizesBilling = nil }},
		{"signed before", "signature", "before this trip", emergency(), func(t *Trip) { t.Signature.SignedDate = "2026-01-01" }},
		{"signed later than today", "signature", "in the future", emergency(), func(t *Trip) { t.Signature.SignedDate = "2026-12-30" }},
		{"stranger", "signature", "may sign for the patient", emergency(), func(t *Trip) { t.Signature = &Signature{Kind: "representative", SignerName: "P. Doe"} }},
		{"no reason for other", "signature", "why the patient could not", emergency(), func(t *Trip) { t.Signature.Kind, t.Signature.Relationship = "representative", "legal_guardian" }},
		{"representative undated", "signature", "no name or date", emergency(), func(t *Trip) {
			t.Signature = &Signature{Kind: "representative", Relationship: "legal_guardian", WhyPatientCouldNot: "asleep"}
		}},
		{"representative early", "signature", "before the trip or in the future", emergency(), func(t *Trip) {
			t.Signature = &Signature{Kind: "representative", SignerName: "P. Doe", SignedDate: "2026-11-01", AuthorizesBilling: T(), Relationship: "legal_guardian", WhyPatientCouldNot: "asleep"}
		}},
		{"crew, no statement", "signature", "dated statement", emergency(), func(t *Trip) { crewSig(t); t.Signature.CrewMember = "" }},
		{"crew, late statement", "signature", "at the time of the trip", emergency(), func(t *Trip) { crewSig(t); t.Signature.CrewStatementDate = "2026-12-05" }},
		{"crew, no reason", "signature", "why the patient could not sign", emergency(), func(t *Trip) { crewSig(t); t.Signature.WhyPatientCouldNot = "" }},
		{"crew, others", "signature", "nobody else", emergency(), func(t *Trip) { crewSig(t); t.Signature.NobodyElseCouldSign = nil }},
		{"crew, arrival", "signature", "when the patient arrived", emergency(), func(t *Trip) { crewSig(t); t.Signature.ReceivedTime = "" }},
		{"crew, no facility proof", "signature", "admission sheet", emergency(), func(t *Trip) { crewSig(t); t.Signature.FacilityProof = "" }},
		{"crew, facility late", "signature", "signed when the patient arrived", emergency(), func(t *Trip) { crewSig(t); t.Signature.FacilityProof = "facility_statement" }},
		{"crew, record undated", "signature", "record was obtained", emergency(), func(t *Trip) { crewSig(t); t.Signature.FacilityProofDate = "" }},
		// authorization
		{"repeating, none", "authorization", "first three round trips", dialysis(), func(t *Trip) { t.Authorizations = nil }},
		{"repeating, seventh", "authorization", "No approved authorization", dialysis(), func(t *Trip) { t.Authorizations = nil; t.RepetitiveBefore = n(6) }},
		{"not approved", "authorization", "marked denied", dialysis(), func(t *Trip) { t.Authorizations[0].Decision = "denied" }},
		{"no number", "authorization", "no number", dialysis(), func(t *Trip) { t.Authorizations[0].Number = "" }},
		{"no dates", "authorization", "no start or end", dialysis(), func(t *Trip) { t.Authorizations[0].ValidTo = "" }},
		{"outside dates", "authorization", "outside that", dialysis(), func(t *Trip) { t.Authorizations[0].ValidTo = "2026-11-30" }},
		{"Medicaid, none", "authorization", "prior authorization number", medicaid(discharge()), nil},
		{"Medicaid, asked by us", "authorization", "may not ask", medicaid(discharge()), func(t *Trip) {
			t.Authorizations = []Authorization{{"texas_medicaid", "TESTPAN1", "approved", "2026-12-01", "2026-12-01", "ambulance_company"}}
		}},
		{"plan terms missing", "authorization", "needs authorization for non-emergency", commercial(discharge()), func(t *Trip) { t.Payers[0].Contract = nil }},
		{"plan wants one", "authorization", "none is on file", commercial(discharge()), func(t *Trip) { t.Payers[0].Contract.AuthForNonEmergency = T() }},
		// deadline
		{"Medicare too late", "filing_deadline", "deadline was 2026-12-14", emergency(), func(t *Trip) { t.DateOfService = "2025-12-12" }},
		{"Medicaid too late", "filing_deadline", "95 days after the trip", medicaid(emergency()), func(t *Trip) { t.DateOfService = "2026-09-01" }},
		{"plan limit missing", "filing_deadline", "not on file", commercial(emergency()), func(t *Trip) { t.Payers[0].Contract = nil }},
		// claim data
		{"no diagnosis", "claim_data", "no diagnosis code", emergency(), func(t *Trip) { t.Diagnoses = nil }},
		{"bad diagnosis", "claim_data", "ICD-10", emergency(), func(t *Trip) { t.Diagnoses = []string{"hip"} }},
		{"13 diagnoses", "claim_data", "more than 12", emergency(), func(t *Trip) {
			t.Diagnoses = strings.Fields("R10 R11 R12 R13 R14 R15 R16 R17 R18 R19 R20 R21 R22")
		}},
		{"pickup ZIP", "claim_data", "pickup address", emergency(), func(t *Trip) { t.Origin.Address.Zip = "7708" }},
		{"drop-off city", "claim_data", "drop-off address", emergency(), func(t *Trip) { t.Destination.Address.City = "" }},
		{"patient state", "claim_data", "patient's address", emergency(), func(t *Trip) { t.Patient.Address.State = "Texas" }},
		{"assignment unknown", "claim_data", "assigned the payment", commercial(emergency()), func(t *Trip) { t.Signature.AssignsBenefits = nil }},
		{"release refused", "claim_data", "did not agree to release", emergency(), func(t *Trip) { t.Signature.ReleasesInformation = F() }},
		{"release unknown", "claim_data", "agreed to release", emergency(), func(t *Trip) { t.Signature.ReleasesInformation = nil }},
		{"accident facts", "claim_data", "accident record", emergency(), func(t *Trip) { t.Accident = &Accident{Kind: "auto", Date: "2026-12-01"} }},
		{"why this destination", "claim_data", "reason for this destination", discharge(), func(t *Trip) { t.TransportReason = "" }},
		{"payer ID", "claim_data", "Office Ally payer ID", emergency(), func(t *Trip) { t.Payers[0].OfficeAllyID = "" }},
		{"filing code", "claim_data", "claim filing code", commercial(emergency()), func(t *Trip) { t.Payers[0].Kind = MedicareAdvantage }},
		{"policy holder", "claim_data", "holds the Meridian", commercial(emergency()), func(t *Trip) { t.Payers[0].Subscriber = &Subscriber{Relationship: "01", LastName: "Calloway"} }},
	} {
		t.Run(c.rule+"/"+c.name, func(t *testing.T) {
			trip := c.trip
			if c.change != nil {
				c.change(&trip)
			}
			r := check(t, trip)
			if r.Status != Held || r.Claim != nil {
				t.Fatalf("want held, got %s", r.Status)
			}
			for _, h := range r.Holds {
				if h.Rule == c.rule && strings.Contains(h.Reason, c.want) {
					return
				}
			}
			t.Errorf("no %s hold mentions %q. Holds: %+v", c.rule, c.want, r.Holds)
		})
	}
}

func TestAgencyHolds(t *testing.T) {
	for _, c := range []struct {
		want   string
		change func(*Batch)
	}{
		{"check digit", func(b *Batch) { b.Agencies[0].NPI = "9000000018" }},
		{"made-up test number", func(b *Batch) { b.TestData = false }},
		{"only made-up test numbers", func(b *Batch) { b.TestData = false }},
		{"tax ID", func(b *Batch) { b.Agencies[0].TaxID = "12" }},
		{"whether a hospital", func(b *Batch) { b.Agencies[0].InstitutionBased = nil }},
		{"837I", func(b *Batch) { b.Agencies[0].InstitutionBased = T() }},
		{"no price for A0429", func(b *Batch) { delete(b.Agencies[0].PricesCents, "A0429") }},
		{"higher than Medicare", func(b *Batch) { b.Agencies[0].PricesCents["A0429"] = 10_000_000 }},
		{"nine digits", func(b *Batch) { b.Agencies[0].Address.Zip = "77089" }},
		{"PO box", func(b *Batch) { b.Agencies[0].Address.Street = "P.O. Box 9" }},
		{"agency's name", func(b *Batch) { b.Agencies[0].Name = "" }},
		{"agency's own limit", func(b *Batch) { b.Agencies[0].MapTolerancePct = n(15); b.Trips[0].Mileage.Mapped = q("6") }},
	} {
		r := check(t, emergency(), c.change)
		if r.Status != Held || !strings.Contains(holds(r), c.want) {
			t.Errorf("want a hold about %q, got %s", c.want, holds(r))
		}
	}
	r := check(t, commercial(emergency()), func(b *Batch) { b.Agencies[0].AcceptsAssignment = nil })
	if !strings.Contains(holds(r), "payment terms") {
		t.Error(holds(r))
	}
	r = check(t, medicaid(emergency()), func(b *Batch) { b.Agencies[0].Address.State = "LA" })
	if !strings.Contains(holds(r), "outside Texas") {
		t.Error(holds(r))
	}
}

func holds(r Result) string {
	s := ""
	for _, h := range r.Holds {
		s += h.Rule + ": " + h.Reason + "\n"
	}
	return s
}

func TestLevelsProvenByTheChart(t *testing.T) {
	iv := func(name, route string, count int) Medication {
		return Medication{name, route, count, T(), "J. Okafor"}
	}
	for _, c := range []struct {
		name, want string
		trip       Trip
		change     func(*Trip)
	}{
		{"ALS procedure, emergency", "A0427", emergency(), func(t *Trip) { t.Care.Procedures = []Procedure{{"IV access", "J. Okafor"}} }},
		{"ALS procedure beats an unlisted one", "A0427", emergency(), func(t *Trip) {
			t.Care.Procedures = []Procedure{{"Capnography", "J. Okafor"}, {"IV access", "J. Okafor"}}
		}},
		{"ALS procedure, scheduled", "A0426", discharge(), func(t *Trip) { t.Care.Procedures = []Procedure{{"IV access", "J. Okafor"}} }},
		{"911 but not at once", "A0428", discharge(), func(t *Trip) { t.Call.EmergencyLine, t.Call.ImmediateResponse = T(), F() }},
		{"assessment needed by the call", "A0427", emergency(), func(t *Trip) { t.Care.ALSAssessmentBy, t.Call.ALSAssessmentNeededByCall = "J. Okafor", T() }},
		{"assessment not needed", "A0429", emergency(), func(t *Trip) { t.Care.ALSAssessmentBy, t.Call.ALSAssessmentNeededByCall = "J. Okafor", F() }},
		{"assessment on a scheduled trip", "A0428", discharge(), func(t *Trip) { t.Care.ALSAssessmentBy = "J. Okafor" }},
		{"three IV doses", "A0433", emergency(), func(t *Trip) {
			t.Care.Medications = []Medication{iv("epinephrine", "iv_push", 2), iv("dopamine", "iv_infusion", 5)}
		}},
		{"fluids do not count", "A0427", emergency(), func(t *Trip) {
			t.Care.Procedures = []Procedure{{"IV access", "J. Okafor"}}
			t.Care.Medications = []Medication{iv("Normal Saline", "iv_infusion", 1), iv("Dextrose 50%", "iv_push", 1), iv("epinephrine", "iv_push", 2)}
		}},
		{"mouth and muscle do not count", "A0429", emergency(), func(t *Trip) {
			t.Care.Medications = []Medication{iv("aspirin", "oral", 4), iv("naloxone", "intramuscular", 3)}
		}},
		{"part doses do not count", "A0427", emergency(), func(t *Trip) {
			t.Care.Procedures = []Procedure{{"IV access", "J. Okafor"}}
			t.Care.Medications = []Medication{{"adenosine", "iv_push", 3, F(), "J. Okafor"}}
		}},
		{"specialty care", "A0434", emergency(), func(t *Trip) {
			t.Origin.Kind = "hospital"
			t.Care.SpecialtyCare = &SpecialtyCare{T(), "R. Vance, critical care nurse", "ventilator and drip care"}
		}},
		{"within paramedic scope", "A0429", emergency(), func(t *Trip) { t.Care.SpecialtyCare = &SpecialtyCare{F(), "J. Okafor", "oxygen"} }},
		{"died after loading", "A0429", emergency(), func(t *Trip) { t.Outcome = DiedAfterLoading; t.Signature = nil }},
	} {
		t.Run(c.name, func(t *testing.T) {
			trip := c.trip
			c.change(&trip)
			if got := ready(t, check(t, trip)).Lines[0].HCPCS; got != c.want {
				t.Errorf("got %s, want %s", got, c.want)
			}
		})
	}
	for p := range als2Procedures {
		trip := emergency()
		trip.Care.Procedures = []Procedure{{p, "J. Okafor"}}
		if got := ready(t, check(t, trip)).Lines[0].HCPCS; got != "A0433" {
			t.Errorf("%s gave %s", p, got)
		}
	}
}

func TestFixesWhatTheRecordsProve(t *testing.T) {
	trip := emergency()
	trip.Draft = &Draft{HCPCS: "A0427", Modifiers: []string{"SH"}, MileageUnits: q("12")}
	r := check(t, trip)
	cl := ready(t, r)
	for field, want := range map[string]string{"hcpcs": "A0429", "modifiers": "RH", "mileage_units": "9.4"} {
		if f := fixed(r, field); f == nil || f.After != want {
			t.Errorf("%s: %+v", field, f)
		}
	}
	if cl.Lines[0].HCPCS != "A0429" {
		t.Error("the claim kept the unproven code")
	}

	// Died before loading: basic rate, QL, no miles.
	trip = emergency()
	trip.Outcome, trip.Patient.DeathDate, trip.Signature = DiedBeforeLoading, "2026-12-01", nil
	trip.Care.Procedures = []Procedure{{"IV access", "J. Okafor"}}
	trip.Draft = &Draft{HCPCS: "A0427", Modifiers: []string{"RH"}, MileageUnits: q("4")}
	r = check(t, trip)
	cl = ready(t, r)
	if len(cl.Lines) != 1 || cl.Lines[0].HCPCS != "A0429" || cl.Lines[0].Modifiers[0] != "QL" || cl.Ambulance.Transported {
		t.Errorf("%+v", cl.Lines)
	}
	if fixed(r, "mileage_units") == nil {
		t.Error("the removed mileage line was not reported")
	}

	// Two patients on board.
	trip = emergency()
	trip.PatientsOnBoard = 2
	if m := ready(t, check(t, trip)).Lines[1].Modifiers; strings.Join(m, " ") != "RH GM" {
		t.Error(m)
	}

	// The same diagnosis twice, and a wrong filing code.
	trip = emergency()
	trip.Diagnoses, trip.Payers[0].FilingCode = []string{"M25.551", "m25551"}, "16"
	r = check(t, trip)
	if cl = ready(t, r); len(cl.Diagnoses) != 1 || cl.Payer.FilingCode != "MB" || fixed(r, "diagnoses") == nil || fixed(r, "claim_filing_code") == nil {
		t.Errorf("%+v", r.Fixes)
	}
}

func TestIdentityFixedOnlyWhenOneDetailDiffers(t *testing.T) {
	base := Eligibility{"2026-12-02", "0K41RT7WE29", "Calloway", "Denise", "1948-03-09", "F"}
	for field, change := range map[string]func(*Eligibility){
		"member_id": func(e *Eligibility) { e.MemberID = "0K41RT7WE92" }, "last_name": func(e *Eligibility) { e.LastName = "Callaway" },
		"first_name": func(e *Eligibility) { e.FirstName = "Denyse" }, "birth_date": func(e *Eligibility) { e.BirthDate = "1948-09-03" }, "sex": func(e *Eligibility) { e.Sex = "M" },
	} {
		trip := emergency()
		id := ready(t, check(t, trip)).ClaimID
		e := base
		change(&e)
		trip.Payers[0].Eligibility = &e
		r := check(t, trip)
		cl := ready(t, r)
		if fixed(r, field) == nil {
			t.Errorf("%s was not fixed", field)
		}
		s := cl.Payer.Subscriber
		if cl.Payer.MemberID != e.MemberID || s.LastName != e.LastName || s.FirstName != e.FirstName || s.BirthDate != e.BirthDate || s.Sex != e.Sex {
			t.Errorf("%s: the claim does not match the payer's record", field)
		}
		if cl.ClaimID != id {
			t.Errorf("%s: a correction must not change the claim_id", field)
		}
	}
	trip := commercial(emergency())
	trip.Payers[0].Subscriber = &Subscriber{"01", "Calloway", "Martin", "1946-01-02", "M", tx}
	trip.Payers[0].Eligibility = &Eligibility{"2026-12-02", "0RP51720486", "Calloway", "Marten", "1946-01-02", "M"}
	if cl := ready(t, check(t, trip)); cl.Payer.Subscriber.FirstName != "Marten" || cl.Patient.FirstName != "Denise" {
		t.Error("the policy holder's name should change, not the patient's")
	}
}

func TestPayerOrder(t *testing.T) {
	job := func(size int, basis string, job *bool) func(*Trip) {
		return func(t *Trip) {
			t.Patient.MedicareBasis = basis
			t.Payers = append(t.Payers, Payer{Kind: Commercial, Name: "Job Plan", OfficeAllyID: "TESTJOB", MemberID: "0JOB1", Active: T(), TexasRegulated: T(), GroupPlan: &GroupPlan{job, &size, F()}})
		}
	}
	for _, c := range []struct {
		name, first string
		change      func(*Trip)
	}{
		{"age, 20 employees", "Job Plan", job(20, "age", T())},
		{"age, 19 employees", "Medicare Part B", job(19, "age", T())},
		{"age, retired", "Medicare Part B", job(900, "age", F())},
		{"disability, 100 employees", "Job Plan", job(100, "disability", T())},
		{"disability, 99 employees", "Medicare Part B", job(99, "disability", T())},
		{"kidney, month 30", "Job Plan", func(t *Trip) { job(3, "esrd", F())(t); t.Patient.ESRDMedicareStart = "2024-07-01" }},
		{"kidney, month 31", "Medicare Part B", func(t *Trip) { job(3, "esrd", F())(t); t.Patient.ESRDMedicareStart = "2024-06-01" }},
		{"Medicaid listed first", "Medicare Part B", func(t *Trip) {
			t.Payers = append([]Payer{{Kind: TexasMedicaid, Name: "Texas Medicaid", OfficeAllyID: "TESTTXM", MemberID: "012345678", Active: T()}}, t.Payers...)
		}},
		{"supplement listed first", "Medicare Part B", func(t *Trip) {
			t.Payers = append([]Payer{{Kind: MedicareSupp, Name: "Supplement", OfficeAllyID: "TESTSUP", MemberID: "0S1", FilingCode: "CI", Active: T()}}, t.Payers...)
		}},
		{"inactive plan dropped", "Medicare Part B", func(t *Trip) {
			t.Payers = append([]Payer{{Kind: Commercial, Name: "Old Plan", Active: F()}}, t.Payers...)
		}},
		{"car insurance not for this injury", "Medicare Part B", func(t *Trip) {
			t.Payers = append(t.Payers, Payer{Kind: AutoNoFault, Name: "Pelican Auto", Active: T(), CoversThisInjury: F()})
		}},
		{"car insurance for this injury", "Pelican Auto", func(t *Trip) {
			t.Payers = append(t.Payers, Payer{Kind: AutoNoFault, Name: "Pelican Auto", OfficeAllyID: "TESTPEL", MemberID: "0P1", FilingCode: "AM", Active: T(), CoversThisInjury: T(), Contract: &Contract{Source: "policy letter", FilingLimitDays: n(90)}})
			t.Accident = &Accident{"auto", "2026-12-01", "TX"}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			trip := emergency()
			trip.Mileage.Charted = q("9.3")
			c.change(&trip)
			cl := ready(t, check(t, trip))
			if cl.Payer.Name != c.first || cl.Payer.Position != "P" {
				t.Errorf("billed %s as %s, want %s first", cl.Payer.Name, cl.Payer.Position, c.first)
			}
		})
	}
	trip := commercial(emergency())
	second := trip.Payers[0]
	second.Name, second.OfficeAllyID = "Second Plan", "TESTTWO"
	trip.Payers, trip.PayerOrderProof = append(trip.Payers, second), "both plans confirmed by phone on 2026-12-03"
	if cl := ready(t, check(t, trip)); cl.Payer.Name != "Meridian Health Plan" || len(cl.OtherPayers) != 1 {
		t.Error("a proven order should be used")
	}
}

func secondary() Trip {
	t := emergency()
	t.Mileage.Charted = q("10")
	size := 50
	t.Payers = append([]Payer{{Kind: Commercial, Name: "Job Plan", OfficeAllyID: "TESTJOB", MemberID: "0JOB1", Active: T(), GroupPlan: &GroupPlan{T(), &size, F()},
		Adjudication: &Adjudication{"2026-12-10", []AdjudicatedLine{{"A0429", 60000, []Adjustment{{"CO", "45", 40000}, {"PR", "2", 15000}}}, {"A0425", 12000, []Adjustment{{"CO", "45", 10000}}}}}}}, t.Payers...)
	return t
}

func TestSecondPayer(t *testing.T) {
	cl := ready(t, check(t, secondary()))
	if cl.Payer.Kind != Medicare || cl.Payer.Position != "S" || cl.Payer.InsuranceType != "12" || cl.OtherPayers[0].Adjudication == nil {
		t.Errorf("%+v", cl.Payer)
	}
	for want, change := range map[string]func(*Adjudication){
		"add up to": func(a *Adjudication) { a.Lines[0].PaidCents++ }, "same lines": func(a *Adjudication) { a.Lines = a.Lines[:1] },
		"answered for A0428": func(a *Adjudication) { a.Lines[0].HCPCS = "A0428" }, "group or reason": func(a *Adjudication) { a.Lines[0].Adjustments[0].Group = "XX" },
	} {
		trip := secondary()
		change(trip.Payers[0].Adjudication)
		if r := check(t, trip); !strings.Contains(holds(r), want) {
			t.Errorf("want %q, got %s", want, holds(r))
		}
	}
	for basis, code := range map[string]string{"disability": "43", "esrd": "13"} {
		trip := secondary()
		size := 200
		trip.Payers[0].GroupPlan.EmployerSize, trip.Patient.MedicareBasis, trip.Patient.ESRDMedicareStart = &size, basis, "2026-01-01"
		if got := ready(t, check(t, trip)).Payer.InsuranceType; got != code {
			t.Errorf("%s gave %s", basis, got)
		}
	}
	for kind, code := range map[string]string{AutoNoFault: "14", WorkersComp: "15", Liability: "47"} {
		trip := secondary()
		trip.Payers[0].Kind, trip.Payers[0].CoversThisInjury, trip.Payers[0].FilingCode = kind, T(), "AM"
		if got := ready(t, check(t, trip)).Payer.InsuranceType; got != code {
			t.Errorf("%s gave %s", kind, got)
		}
	}
	// Texas Medicaid after Medicare: 95 days from Medicare's answer, not from the trip.
	trip := emergency()
	trip.DateOfService, trip.Signature.SignedDate, trip.Mileage.Charted = "2026-06-01", "2026-06-01", q("10")
	trip.Payers[0].Adjudication = &Adjudication{"2026-12-10", []AdjudicatedLine{{"A0429", 115000, nil}, {"A0425", 22000, nil}}}
	trip.Payers = append(trip.Payers, Payer{Kind: TexasMedicaid, Name: "Texas Medicaid", OfficeAllyID: "TESTTXM", MemberID: "012345678", Active: T()})
	if r := check(t, trip); r.Status != Ready || r.FilingDeadline != "2027-03-15" {
		t.Errorf("%s %s", r.FilingDeadline, holds(r))
	}
}

func TestCertificationThatPasses(t *testing.T) {
	for name, change := range map[string]func(*Trip){
		"exactly 48 hours":       func(t *Trip) { t.PCS.SignedDate, t.PCS.SignedTime = "2026-12-03", "09:40" },
		"signed before the trip": func(t *Trip) { t.PCS.SignedDate = "2026-11-28" },
		"no physician care":      func(t *Trip) { t.PCS, t.Patient.UnderPhysicianCare = nil, F() },
		"nurse, doctor unavailable": func(t *Trip) {
			t.PCS = &PCS{SignerName: "B. Cho", SignerRole: "registered_nurse", SignerEmployer: "treating_facility", KnowsPatient: T(), PhysicianUnavailable: T(), SignedDate: "2026-12-10", CertifiesNecessity: T()}
		},
		"never came, proof of asking": func(t *Trip) {
			t.DateOfService, t.Signature.SignedDate, t.PCS = "2026-11-02", "2026-11-02", nil
			t.PCSAttempts = []PCSAttempt{{"2026-11-10", "Dr. Reyes", "signed_return_receipt"}}
		},
	} {
		trip := discharge()
		change(&trip)
		if r := check(t, trip); r.Status != Ready {
			t.Errorf("%s: %s", name, holds(r))
		}
	}
	trip := dialysis()
	trip.PCS.SignedDate = "2026-10-02" // exactly 60 days
	ready(t, check(t, trip))
	if c := ready(t, check(t, discharge())); c.PCSNote != "PCS ON FILE 20261202" {
		t.Error(c.PCSNote)
	}
}

func TestSignaturesThatPass(t *testing.T) {
	crew := &Signature{Kind: "crew", CrewMember: "J. Okafor", CrewStatementDate: "2026-12-01", WhyPatientCouldNot: "altered mental status", NobodyElseCouldSign: T(), ReceivingFacility: "St. Brendan", ReceivedDate: "2026-12-01", ReceivedTime: "09:40", FacilityProof: "facility_statement", FacilityProofDate: "2026-12-01", ReleasesInformation: T()}
	later := *crew
	later.FacilityProof, later.FacilityProofDate = "admission_sheet", "2026-12-08"
	for rel := range signerRelations {
		trip := emergency()
		trip.Signature = &Signature{Kind: "representative", SignerName: "P. Doe", Relationship: rel, WhyPatientCouldNot: "asleep", SignedDate: "2026-12-01", AuthorizesBilling: T(), ReleasesInformation: T()}
		ready(t, check(t, trip))
	}
	for _, s := range []*Signature{crew, &later} {
		trip := emergency()
		trip.Signature = s
		ready(t, check(t, trip))
	}
}

func TestRepeatingTripsFoundInHistory(t *testing.T) {
	leg := func(id string, d Date) PriorClaim {
		return PriorClaim{ClaimID: id, AgencyID: "BAY", TripID: id, MemberID: "0K41RT7WE29", DateOfService: d, HCPCS: "A0428", RouteModifier: "HH", Status: "paid"}
	}
	add := func(days ...Date) func(*Batch) {
		return func(b *Batch) {
			for i, d := range days {
				b.History = append(b.History, leg("h"+string(rune('a'+i)), d))
			}
		}
	}
	r := check(t, discharge(), add("2026-11-24", "2026-11-24", "2026-11-27", "2026-11-27", "2026-11-29"))
	if fixed(r, "call.repetitive") == nil || !strings.Contains(holds(r), "authorization") {
		t.Errorf("three round trips in 10 days: %+v %s", r.Fixes, holds(r))
	}
	r = check(t, discharge(), add("2026-12-01", "2026-11-22", "2026-11-22", "2026-11-14", "2026-11-14"))
	if fixed(r, "call.repetitive") == nil {
		t.Error("one round trip a week for three weeks was missed")
	}
	r = check(t, discharge(), add("2026-11-21", "2026-11-21", "2026-11-27"))
	if fixed(r, "call.repetitive") != nil {
		t.Error("too few trips were called repeating")
	}
	trip := dialysis()
	trip.Authorizations, trip.RepetitiveBefore = nil, n(5)
	ready(t, check(t, trip)) // the sixth one-way trip
}

func TestAuthorizationThatPasses(t *testing.T) {
	trip := medicaid(discharge())
	trip.Mileage.Charted = q("9.3")
	trip.Authorizations = []Authorization{{"texas_medicaid", "TESTPAN1", "approved", "2026-12-01", "2026-12-01", "facility"}}
	if c := ready(t, check(t, trip)); c.Authorization != "TESTPAN1" {
		t.Error(c.Authorization)
	}
	trip.Authorizations, trip.Payers[0].QMBOnly = nil, T()
	ready(t, check(t, trip))
	trip = commercial(discharge())
	ready(t, check(t, trip))
	trip.Payers[0].Contract.AuthForNonEmergency = T()
	trip.Authorizations = []Authorization{{"plan", "TESTAUTH", "approved", "2026-12-01", "2026-12-01", "facility"}}
	if c := ready(t, check(t, trip)); c.Authorization != "TESTAUTH" {
		t.Error(c.Authorization)
	}
}

func TestDuplicates(t *testing.T) {
	first := ready(t, check(t, emergency()))
	prior := func(p PriorClaim) func(*Batch) { return func(b *Batch) { b.History = []PriorClaim{p} } }
	if r := check(t, emergency(), prior(PriorClaim{ClaimID: first.ClaimID, Status: "accepted"})); !strings.Contains(holds(r), "already sent") {
		t.Error(holds(r))
	}
	ready(t, check(t, emergency(), prior(PriorClaim{ClaimID: first.ClaimID, Status: "rejected"})))
	other := PriorClaim{ClaimID: "X", AgencyID: "BAY", TripID: "900", MemberID: "0K41-RT7-WE29", DateOfService: "2026-12-01", HCPCS: "A0429", RouteModifier: "RH", Status: "paid"}
	if r := check(t, emergency(), prior(other)); !strings.Contains(holds(r), "there were two trips") {
		t.Error(holds(r))
	}
	other.RouteModifier = "HR"
	ready(t, check(t, emergency(), prior(other)))
	twin := emergency()
	twin.TripID = "1001b"
	b := &Batch{AsOf: "2026-12-18", TestData: true, Agencies: []Agency{sampleAgency()}, Trips: []Trip{emergency(), twin}}
	rep := b.Check()
	if rep.Counts.Held != 2 || rep.Counts.Ready != 0 {
		t.Errorf("twins in one batch: %+v", rep.Counts)
	}
}

func TestDeadlines(t *testing.T) {
	for dos, want := range map[Date]Date{
		"2026-12-01": "2027-12-01",
		"2024-02-29": "2025-02-28", // February 29 rule
		"2025-12-12": "2026-12-14", // Saturday
		"2024-07-04": "2025-07-07", // Friday holiday, then a weekend
		"2024-12-25": "2025-12-26", // Christmas
		"2025-11-26": "2026-11-27", // Thanksgiving
		"2024-01-20": "2025-01-21", // third Monday of January
		"2025-05-25": "2026-05-26", // Memorial Day
		"2025-09-07": "2026-09-08", // Labor Day
		"2025-10-12": "2026-10-13", // Columbus Day
		"2022-01-01": "2023-01-03", // Sunday, then the holiday moved to Monday
	} {
		if got := MedicareDeadline(dos); got != want {
			t.Errorf("trip %s: got %s, want %s", dos, got, want)
		}
	}
	// The deadline day itself is still in time.
	trip := emergency()
	trip.DateOfService, trip.Signature.SignedDate = "2025-12-18", "2025-12-18"
	r := check(t, trip)
	ready(t, r)
	if len(r.Notes) == 0 {
		t.Error("a close deadline should be pointed out")
	}
	trip = medicaid(emergency())
	trip.Mileage.Charted = q("9.3")
	trip.DateOfService, trip.Payers[0].AddedDate = "2026-03-02", "2026-11-20"
	if r := check(t, trip); r.FilingDeadline != "2027-02-23" {
		t.Errorf("added date: %s", r.FilingDeadline)
	}
	trip.DateOfService, trip.Payers[0].AddedDate = "2026-01-05", "2026-11-20"
	if r := check(t, trip); r.FilingDeadline != "2027-01-05" {
		t.Errorf("365-day cap: %s", r.FilingDeadline)
	}
	trip = commercial(emergency())
	trip.Payers[0].Contract, trip.Payers[0].TexasRegulated = nil, T()
	if r := check(t, trip); r.Status != Ready || r.FilingDeadline != "2027-03-06" {
		t.Errorf("Texas plan: %s %s", r.FilingDeadline, holds(r))
	}
}

func TestMedicareMiles(t *testing.T) {
	for in, want := range map[string]string{"0.01": "0.1", "4.1": "4.1", "4.11": "4.2", "9.31": "9.4", "99.9": "99.9", "99.91": "100", "100": "100", "100.1": "101", "998.5": "999"} {
		if got := MedicareMiles(*q(in)).String(); got != want {
			t.Errorf("%s became %s, want %s", in, got, want)
		}
	}
}

func TestCoveredRoutes(t *testing.T) {
	kinds := []string{"diagnostic_site", "custodial_facility", "hospital_dialysis", "hospital", "dialysis_center", "skilled_nursing", "physician_office", "residence", "scene", "physician_stop"}
	want := map[string]bool{}
	for _, r := range strings.Fields("DH EH GH HH JH NH PH RH SH DN EN GN HN JN NN PN RN SN HR HE NR NE EG RG HG NG EJ RJ HJ NJ GE GR JE JR ND NP") {
		want[r] = true
	}
	for _, o := range kinds {
		for _, d := range kinds {
			if o == "physician_stop" {
				continue
			}
			trip := emergency()
			trip.Origin.Kind, trip.Destination.Kind = o, d
			trip.Origin.IsPatientsHome, trip.Destination.IsPatientsHome, trip.Patient.ESRD = T(), T(), T()
			trip.SNFStay, trip.TransportReason = &SNFStay{PartA: F()}, "nearest_facility"
			pair := placeLetter[o] + placeLetter[d]
			if got := check(t, trip).Status == Ready; got != want[pair] {
				t.Errorf("%s: covered is %v, want %v", pair, got, want[pair])
			}
		}
	}
	for ex, kinds := range map[string][2]string{"admission_day": {"hospital", "skilled_nursing"}, "discharge_home": {"skilled_nursing", "residence"}, "excluded_hospital_service": {"skilled_nursing", "hospital"}} {
		trip := emergency()
		trip.Origin.Kind, trip.Destination.Kind, trip.Destination.IsPatientsHome, trip.TransportReason = kinds[0], kinds[1], T(), "nearest_facility"
		trip.SNFStay = &SNFStay{T(), ex}
		ready(t, check(t, trip))
	}
	trip := dialysis()
	trip.Origin.Kind, trip.SNFStay = "skilled_nursing", &SNFStay{PartA: T()}
	ready(t, check(t, trip)) // dialysis is outside the Part A payment
}

func TestNothingToBill(t *testing.T) {
	for _, o := range []string{NoTransport, DiedBeforeCall} {
		trip := emergency()
		trip.Outcome = o
		if r := check(t, trip); r.Status != NotBillable || len(r.Notes) != 1 {
			t.Errorf("%s: %+v", o, r)
		}
	}
}

func TestInputIsStrict(t *testing.T) {
	for _, s := range []string{
		`{"as_of":"2026-12-18","agencies":[],"trips":[],"typo":1}`, `{"as_of":"12/18/2026"}`, `{"as_of":"2026-02-30"}`, `{"agencies":[]}`,
		`{"as_of":"2026-12-18","trips":[{"agency_id":"NOPE","trip_id":"1"}]}`, `{"as_of":"2026-12-18","agencies":[{"agency_id":"A"},{"agency_id":"A"}]}`,
		`{"as_of":"2026-12-18","agencies":[{"agency_id":"A"}],"trips":[{"agency_id":"A","trip_id":"1"},{"agency_id":"A","trip_id":"1"}]}`,
		`{"as_of":"2026-12-18","agencies":[{"agency_id":7}]}`, `{"as_of":"2026-12-18"} {}`, `{"as_of":20261218}`,
		`{"as_of":"2026-12-18","agencies":[{"agency_id":"A"}],"trips":[{"agency_id":"A","trip_id":"1","mileage":{"charted_miles":-4}}]}`,
	} {
		if _, err := ReadBatch(strings.NewReader(s)); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}

func TestEmptyRecordsNeverCrashOrPass(t *testing.T) {
	b, err := ReadBatch(strings.NewReader(`{"as_of":"2026-12-18","agencies":[{"agency_id":"A"}],"trips":[{"agency_id":"A","trip_id":"1"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if r := b.Check().Results[0]; r.Status != Held {
		t.Errorf("an empty trip was %s", r.Status)
	}
	// Remove one top-level field at a time from a good trip. Nothing may crash.
	raw, _ := json.Marshal(dialysis())
	var m map[string]json.RawMessage
	json.Unmarshal(raw, &m)
	for k := range m {
		if k == "agency_id" || k == "trip_id" {
			continue
		}
		c := map[string]json.RawMessage{}
		for k2, v := range m {
			if k2 != k {
				c[k2] = v
			}
		}
		j, _ := json.Marshal(c)
		var trip Trip
		if err := json.Unmarshal(j, &trip); err != nil {
			t.Fatal(err)
		}
		r := check(t, trip)
		if _, fine := map[string]bool{"pickup_time": true, "dropoff_time": true, "care": true, "transport_reason": true}[k]; r.Status == Ready && !fine {
			t.Errorf("the trip passed without %s", k)
		}
	}
}

func TestRecordsAreNotChanged(t *testing.T) {
	b := &Batch{AsOf: "2026-12-18", TestData: true, Agencies: []Agency{sampleAgency()}, Trips: []Trip{emergency(), secondary()}}
	b.Trips[1].TripID = "2"
	b.Trips[0].Payers[0].Eligibility = &Eligibility{"2026-12-02", "0K41RT7WE92", "Calloway", "Denise", "1948-03-09", "F"}
	before, _ := json.Marshal(b)
	b.Check()
	if after, _ := json.Marshal(b); !bytes.Equal(before, after) {
		t.Error("checking changed the trip records")
	}
}

func TestSourcesAreReal(t *testing.T) {
	for _, s := range AllSources() {
		if strings.HasPrefix(s.ID, "U") {
			continue
		}
		if !strings.HasPrefix(s.URL, "https://") || s.Title == "" || s.Section == "" {
			t.Errorf("source %s is incomplete", s.ID)
		}
	}
	code := ""
	for _, f := range []string{"engine.go", "rules.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		code += string(b)
	}
	seen := map[string]bool{}
	for _, u := range Unverified {
		if u.Topic == "" || u.WhatWeDo == "" || seen[u.ID] {
			t.Errorf("unverified item %s is incomplete or repeated", u.ID)
		}
		seen[u.ID] = true
	}
}

func TestNPICheckDigit(t *testing.T) {
	// 1234567893 is the worked example CMS uses for the check digit.
	for npi, want := range map[string]bool{"1234567893": true, "1234567890": false, "9000000015": true, "123": false, "12345678X3": false} {
		if NPIValid(npi) != want {
			t.Errorf("%s: want %v", npi, want)
		}
	}
}

func TestTexasMedicaidOneClaimADay(t *testing.T) {
	one := medicaid(emergency())
	one.Mileage.Charted = q("9.3")
	two := one
	two.TripID, two.Origin.Kind = "1001b", "scene" // a different route on the same day
	b := &Batch{AsOf: "2026-12-18", TestData: true, Agencies: []Agency{sampleAgency()}, Trips: []Trip{one, two}}
	if r := b.Check(); r.Counts.Held != 2 || !strings.Contains(holds(r.Results[0]), "one claim") {
		t.Errorf("%+v", r.Counts)
	}
	b.Trips = b.Trips[:1]
	b.History = []PriorClaim{{ClaimID: "X", AgencyID: "BAY", TripID: "900", MemberID: "012345678", DateOfService: "2026-12-01", HCPCS: "A0427", RouteModifier: "SH", Status: "sent"}}
	if r := b.Check().Results[0]; !strings.Contains(holds(r), "one claim") {
		t.Error(holds(r))
	}
	transfer := medicaid(discharge())
	transfer.Destination.Kind, transfer.Mileage.Charted = "hospital", q("9.3")
	if r := check(t, transfer); !strings.Contains(holds(r), "first hospital lacked") {
		t.Error(holds(r))
	}
}

func TestSmallerBranches(t *testing.T) {
	trip := discharge()
	trip.Necessity.CannotGetUpAlone, trip.Necessity.CannotWalk, trip.Necessity.CannotSit = T(), T(), T()
	c := ready(t, check(t, trip))
	if !has(c.Ambulance.ConditionCodes, "12") {
		t.Errorf("bed-confined is missing: %v", c.Ambulance.ConditionCodes)
	}
	trip.Patient.FacilityResident, trip.PCS = F(), nil // at home and under a physician's care
	r := check(t, trip)
	if h := r.Holds[0]; h.Rule != "pcs" || h.Sources[len(h.Sources)-1].ID != "U11" {
		t.Errorf("%+v", h)
	}
	r = check(t, commercial(emergency()), func(b *Batch) { b.Agencies[0].AcceptsAssignment = F() })
	if c := ready(t, r); c.AssignmentCode != "C" {
		t.Error(c.AssignmentCode)
	}
	r = check(t, emergency(), func(b *Batch) { b.Agencies[0].MapTolerancePct = n(15); b.Trips[0].Mileage.Mapped = q("9.9") })
	ready(t, r) // the map shows a little more than the chart
	trip = dialysis()
	trip.Authorizations = append([]Authorization{{Kind: "plan", Number: "OTHER"}}, trip.Authorizations...)
	if c := ready(t, check(t, trip)); c.Authorization != "TESTUTN0001" {
		t.Error("the wrong authorization was used")
	}
	// Two policies with one company keep separate claim IDs.
	two := commercial(emergency())
	two.Payers = append(two.Payers, two.Payers[0])
	two.Payers[1].MemberID, two.PayerOrderProof = "0RP5", "confirmed by phone"
	first := ready(t, check(t, two))
	paid := &Adjudication{Date: "2026-12-10"}
	for _, l := range first.Lines {
		paid.Lines = append(paid.Lines, AdjudicatedLine{HCPCS: l.HCPCS, PaidCents: l.ChargeCents})
	}
	two.Payers[0].Adjudication = paid
	if second := ready(t, check(t, two)); second.ClaimID == first.ClaimID {
		t.Error("the second policy reused the first claim_id")
	}
}

// ---- Answers a person can give (world/BUGS.md 6, 12, 18) ----

func held(r Result, rule string) string {
	for _, h := range r.Holds {
		if h.Rule == rule {
			return h.Reason
		}
	}
	return ""
}

func TestOldCertificationUnderAPlan(t *testing.T) {
	trip := func(signed string, valid *int, repeat *bool) Trip {
		x := commercial(discharge())
		x.Payers[0].Kind = MedicareAdvantage
		x.Payers[0].Contract.PCSForNonEmergency, x.Payers[0].Contract.PCSValidDays = T(), valid
		x.Call.Repetitive = repeat
		x.PCS.SignedDate, x.PCS.ObtainedDate = Date(signed), Date(signed)
		return x
	}
	day := trip("2026-11-01", nil, T()).DateOfService
	for _, c := range []struct {
		name   string
		ago    int
		valid  *int
		repeat *bool
		stop   bool
	}{
		{"60 days", 60, nil, T(), false}, {"61 days", 61, nil, T(), true}, {"61 days, one trip", 61, nil, F(), false},
		{"the plan allows 90", 61, n(90), T(), false}, {"the plan allows 30", 31, n(30), T(), true},
	} {
		if got := held(check(t, trip(string(day.Add(-c.ago)), c.valid, c.repeat)), "pcs"); (got != "") != c.stop {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}

func TestAgencyThatNeverBillsRefusals(t *testing.T) {
	x := commercial(emergency())
	x.Outcome = NoTransport
	for _, c := range []struct {
		bills *bool
		want  string
	}{{nil, Held}, {T(), Held}, {F(), NotBillable}} {
		r := check(t, x, func(b *Batch) { b.Agencies[0].BillsNoTransport = c.bills })
		if r.Status != c.want {
			t.Errorf("%v: %s", c.bills, r.Status)
		}
	}
	if r := check(t, commercial(emergency()), func(b *Batch) { b.Agencies[0].BillsNoTransport = F() }); r.Status != Ready {
		t.Errorf("a real transport must still be billed: %+v", r.Holds)
	}
}

func TestMilesToTheNearerFacility(t *testing.T) {
	x := emergency()
	x.NearestAppropriate, x.TransportReason = F(), "preferred_physician"
	if held(check(t, x), "origin_destination") == "" {
		t.Fatal("it must stop until a person answers")
	}
	x.Mileage.ToNearest = q("4.02")
	r := check(t, x)
	if r.Status != Ready || r.Claim.Lines[1].Units.String() != "4.1" {
		t.Fatalf("%+v %+v", r.Holds, r.Claim)
	}
	x.Mileage.ToNearest = q("12")
	if held(check(t, x), "mileage") == "" {
		t.Error("the nearer one cannot be farther away")
	}
	x.NearestAppropriate, x.Mileage.ToNearest = T(), q("1")
	if r := check(t, x); r.Claim.Lines[1].Units.String() != "9.4" {
		t.Error("the answer counts only when a nearer one could have helped")
	}
}

func TestTwoRealTripsOnOneDay(t *testing.T) {
	a, b := emergency(), emergency()
	b.TripID = "1002"
	both := func(x, y Trip) *Report {
		return (&Batch{AsOf: "2026-12-18", TestData: true, Agencies: []Agency{sampleAgency()}, Trips: []Trip{x, y}}).Check()
	}
	if r := both(a, b); r.Counts.Held != 2 {
		t.Fatalf("%+v", r.Counts)
	}
	b.SeparateFrom = []SeparateTrip{{TripID: "1001"}}
	if r := both(a, b); r.Counts.Held != 2 {
		t.Error("somebody must put their name to it")
	}
	b.SeparateFrom[0].By = "D. Biller"
	if r := both(a, b); r.Counts.Ready != 2 {
		t.Errorf("%+v", r.Results)
	}
	past := func(x *Batch) {
		x.History = []PriorClaim{{ClaimID: "OLD", AgencyID: "BAY", TripID: "1001", MemberID: b.Payers[0].MemberID, DateOfService: b.DateOfService, HCPCS: "A0429", RouteModifier: "RH", Status: "accepted"}}
	}
	if r := check(t, b, past); r.Status != Ready {
		t.Errorf("already billed, and confirmed to be another trip: %+v", r.Holds)
	}
	b.SeparateFrom[0].TripID = "9999"
	if r := check(t, b, past); r.Status != Held {
		t.Error("a word about some other trip settles nothing")
	}
}

// From 100 miles Medicare is charged whole miles. The supplement's claim must
// show the same charge, or the two do not add up (world/BUGS.md 23).
func TestNextPayerIsChargedTheSameMiles(t *testing.T) {
	x := emergency()
	x.Mileage.Charted = q("120.4")
	first := ready(t, check(t, x))
	if first.Lines[1].Units.String() != "121" {
		t.Fatalf("Medicare: %s miles", first.Lines[1].Units)
	}
	lines := []AdjudicatedLine{}
	for _, l := range first.Lines {
		lines = append(lines, AdjudicatedLine{l.HCPCS, l.ChargeCents - 1000, []Adjustment{{"PR", "2", 1000}}})
	}
	x.Payers[0].Adjudication = &Adjudication{"2026-12-10", lines}
	x.Payers = append(x.Payers, Payer{Kind: MedicareSupp, Name: "Silver Example", OfficeAllyID: "TESTSUP", MemberID: "0SUP1", Active: T(), FilingCode: "CI",
		Contract: &Contract{Source: "Silver contract", FilingLimitDays: n(365), AuthForNonEmergency: F(), PCSForNonEmergency: F()}})
	if second := ready(t, check(t, x)); second.TotalCents != first.TotalCents {
		t.Errorf("Medicare was charged %d and the supplement %d", first.TotalCents, second.TotalCents)
	}
}
