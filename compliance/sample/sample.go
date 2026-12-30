// Package sample holds made-up agencies, trips and claims. Every person, place
// and number is invented. NPIs start with 9, which no real one does.
package sample

import "loadedmile/compliance/engine"

const (
	AgencyID = "BAY"
	AsOf     = engine.Date("2026-12-30")
	Day      = engine.Date("2026-12-14")
	ListDate = engine.Date("2026-12-10")
)

func Yes() *bool { b := true; return &b }
func No() *bool  { b := false; return &b }

func miles(tenths int64) *engine.Quantity { q := engine.Quantity(tenths * 100); return &q }

func Agency() engine.Agency {
	limit := 15
	return engine.Agency{AgencyID: AgencyID, Name: "Bayline EMS", NPI: "9000000015", TaxID: "00-1234567", Address: address("12 Dock St", "77089"),
		InstitutionBased: No(), AcceptsAssignment: Yes(), ALSProcedures: []string{"iv_access", "cardiac_monitor"}, BLSProcedures: []string{"vital_signs", "splinting", "oxygen"},
		PricesCents: map[string]int64{"A0425": 2200, "A0426": 110000, "A0427": 165000, "A0428": 87500, "A0429": 115000, "A0433": 195000, "A0434": 230000}, MapTolerancePct: &limit}
}

func address(street, zip string) engine.Address {
	return engine.Address{Street: street, City: "Houston", State: "TX", Zip: zip}
}

var (
	hospital = engine.Place{Kind: "hospital", Name: "St. Brendan Medical Center", Address: address("4100 Heron Bay Ln", "77030")}
	dialysis = engine.Place{Kind: "dialysis_center", Name: "Harbor Kidney Center", Address: address("88 Pelican Way", "77034")}
)

func home(street string) engine.Place {
	return engine.Place{Kind: "residence", Name: "Home", Address: address(street, "77089"), IsPatientsHome: Yes()}
}

// Staff is the agency's list: a paramedic, two EMTs and a supplier.
func Staff() engine.StaffIn {
	cert := func(level, no string) []engine.Certificate {
		return []engine.Certificate{{Level: level, Number: no, State: "TX", From: "2024-01-01", To: "2028-01-01"}}
	}
	return engine.StaffIn{AgencyID: AgencyID, Staff: []engine.Staff{
		{StaffID: "S1", LastName: "Okafor", FirstName: "Jonah", ChartName: "J. Okafor", BirthDate: "1988-04-02", NPI: "9000000023", Certificates: cert("paramedic", "P-1001")},
		{StaffID: "S2", LastName: "Lindqvist", FirstName: "Tove", ChartName: "T. Lindqvist", BirthDate: "1992-11-19", Certificates: cert("emt", "E-2002")},
		{StaffID: "S3", LastName: "Marchetti", FirstName: "Rosa", ChartName: "R. Marchetti", BirthDate: "1979-07-30", Certificates: cert("emt", "E-2003")},
		{StaffID: "V1", BusinessName: "Gulf Linen Supply"},
	}}
}

// ExclusionList is a made-up file in the columns OIG uses. Nobody on it is real.
const ExclusionList = `LASTNAME,FIRSTNAME,MIDNAME,BUSNAME,GENERAL,SPECIALTY,UPIN,NPI,DOB,ADDRESS,CITY,STATE,ZIP,EXCLTYPE,EXCLDATE,REINDATE,WAIVERDATE,WVRSTATE
"QUILLFEATHER","AMBROSE","T","","IND- LIC HC SERV PRO","NURSE/NURSES AIDE","","0000000000","19710304","1 NOWHERE RD","NOTOWN","TX","00000","1128b4","20250820","00000000","00000000",""
"MARCHETTI","ROSA","L","","EMPLOYEE","EMT","","0000000000","19550101","2 NOWHERE RD","NOTOWN","TX","00000","1128a1","20240120","00000000","00000000",""
"","","","MADE UP MEDICAL LLC","OTHER BUSINESS","AMBULANCE COMPANY","","0000000000","","3 NOWHERE RD","NOTOWN","TX","00000","1128a1","20230320","00000000","00000000",""
`

// People may each do one kind of thing, apart from the manager.
func People() engine.PeopleSetIn {
	p := func(id, name string, may ...string) engine.PersonIn {
		return engine.PersonIn{PersonID: id, Name: name, May: may, Passphrase: Pass(id)}
	}
	return engine.PeopleSetIn{People: []engine.PersonIn{
		p("maria", "Maria Delacroix", "manage", "claims"), p("sam", "Sam Whitlock", "refunds", "packets", "disclosures"), p("ines", "Ines Obando", "samples", "screens"),
	}}
}

// Pass is a made-up passphrase for a made-up person.
func Pass(id string) string { return id + " likes made-up data" }

func Sign(id string) engine.Signer { return engine.Signer{By: id, Passphrase: Pass(id)} }

// Item is one claim with its chart.
type Item struct {
	Trip  engine.Trip
	Claim engine.Claim
	Note  engine.ChartNote
}

// Bill makes the claim that truly matches the chart.
func bill(t engine.Trip, claimID, code string) engine.Claim {
	p := t.Payers[0]
	who := engine.ClaimPerson{LastName: t.Patient.LastName, FirstName: t.Patient.FirstName, BirthDate: t.Patient.BirthDate, Sex: t.Patient.Sex, Address: t.Patient.Address}
	letter := map[string]string{"residence": "R", "hospital": "H", "dialysis_center": "J", "skilled_nursing": "N", "scene": "S"}
	route := letter[t.Origin.Kind] + letter[t.Destination.Kind]
	m := *t.Mileage.Charted
	price := Agency().PricesCents
	c := engine.Claim{ClaimID: claimID, AgencyID: t.AgencyID, TripID: t.TripID, TestData: true, DateOfService: t.DateOfService, FilingDeadline: t.DateOfService.Add(365),
		Agency: engine.ClaimAgency{Name: Agency().Name, NPI: Agency().NPI, TaxID: Agency().TaxID, Address: Agency().Address}, Patient: who,
		Payer:       engine.ClaimPayer{Position: "P", Kind: p.Kind, Name: p.Name, OfficeAllyID: p.OfficeAllyID, MemberID: p.MemberID, FilingCode: "MB", Relationship: "18", Subscriber: who},
		OtherPayers: []engine.ClaimPayer{}, Diagnoses: t.Diagnoses, AssignmentCode: "A", AssignsBenefit: true, ReleaseCode: "Y",
		Lines:     []engine.ClaimLine{{HCPCS: code, Modifiers: []string{route}, Units: 1000, ChargeCents: price[code]}, {HCPCS: "A0425", Modifiers: []string{route}, Units: m, ChargeCents: price["A0425"] * int64(m) / 1000}},
		Ambulance: engine.Ambulance{Origin: t.Origin, Destination: t.Destination, Miles: m, PatientsOnBoard: 1, Transported: true, ConditionCodes: []string{}}}
	for _, l := range c.Lines {
		c.TotalCents += l.ChargeCents
	}
	return c
}

func patientSigned(on engine.Date) *engine.Signature {
	return &engine.Signature{Kind: "patient", SignedDate: on, AuthorizesBilling: Yes(), AssignsBenefits: Yes(), ReleasesInformation: Yes()}
}

func trip(id string, last, first string, born engine.Date, member string) engine.Trip {
	return engine.Trip{AgencyID: AgencyID, TripID: id, DateOfService: Day, PickupTime: "09:05", DropoffTime: "09:41", Vehicle: "ground", Outcome: "transported",
		Patient:         engine.Patient{LastName: last, FirstName: first, BirthDate: born, Sex: "F", Address: address("2716 Juniper Pass", "77089")},
		PatientsOnBoard: 1, Crew: []engine.CrewMember{{Name: "J. Okafor", Level: "paramedic"}, {Name: "T. Lindqvist", Level: "emt"}},
		Origin: home("2716 Juniper Pass"), Destination: hospital, NearestAppropriate: Yes(),
		Mileage: engine.Mileage{OdometerAtPickup: miles(482102), OdometerAtDestination: miles(482196), Charted: miles(94), Mapped: miles(91)},
		Payers:  []engine.Payer{{Kind: "medicare", Name: "Medicare Part B", OfficeAllyID: "T0001", MemberID: member, Active: Yes()}}, Signature: patientSigned(Day)}
}

// Emergency is a 911 call: chest pain, a paramedic, an IV and a heart monitor.
func Emergency(id string) Item {
	t := trip("T-"+id, "Pickering", "Dale", "1944-07-15", "0F62-HN3-DA80")
	t.Call = engine.Call{EmergencyLine: Yes(), ImmediateResponse: Yes(), ALSAssessmentNeededByCall: Yes()}
	t.Care = engine.Care{ALSAssessmentBy: "J. Okafor", Procedures: []engine.Procedure{{Name: "iv_access", DoneBy: "J. Okafor"}, {Name: "cardiac_monitor", DoneBy: "J. Okafor"}}, Medications: []engine.Medication{}}
	t.Necessity = engine.Necessity{Reason: "crushing chest pain with sweating, needs a heart monitor on the way", Stretcher: Yes()}
	t.Diagnoses = []string{"R07.9"}
	return Item{t, bill(t, "C-"+id, "A0427"), engine.ChartNote{AgencyID: AgencyID, TripID: t.TripID, Narrative: "Found on the couch, pale and sweating. Pain 9 of 10 since 08:30. Twelve lead done.", CodedBy: "nadia"}}
}

// Dialysis is a repeating, non-emergency trip with a certification and approval.
func Dialysis(id string) Item {
	t := trip("T-"+id, "Abernathy", "Lucille", "1950-02-11", "0K11-AB2-CD34")
	t.PickupTime, t.DropoffTime = "06:10", "06:35"
	t.Patient.ESRD, t.Patient.UnderPhysicianCare = Yes(), Yes()
	t.Call = engine.Call{EmergencyLine: No(), ImmediateResponse: No(), Scheduled: Yes(), Repetitive: Yes()}
	t.Crew = []engine.CrewMember{{Name: "R. Marchetti", Level: "emt"}, {Name: "T. Lindqvist", Level: "emt"}}
	t.Care = engine.Care{Procedures: []engine.Procedure{{Name: "vital_signs", DoneBy: "R. Marchetti"}}, Medications: []engine.Medication{}}
	t.Origin, t.Destination = home("51 Sorrel Ct"), dialysis
	t.Mileage = engine.Mileage{OdometerAtPickup: miles(110000), OdometerAtDestination: miles(110063), Charted: miles(63), Mapped: miles(60)}
	t.Necessity = engine.Necessity{Reason: "contracted legs and a stage 4 sacral wound, cannot bear weight or be seated upright", CannotGetUpAlone: Yes(), CannotWalk: Yes(), CannotSit: Yes(), Stretcher: Yes()}
	t.Diagnoses = []string{"N18.6"}
	t.PCS = &engine.PCS{SignerName: "Dr. P. Ramaswamy", SignerRole: "attending_physician", SignerEmployer: "attending_physician", SignedDate: "2026-11-20", ObtainedDate: "2026-11-21", CertifiesNecessity: Yes()}
	n := 12
	t.RepetitiveBefore = &n
	t.Authorizations = []engine.Authorization{{Kind: "medicare_rsnat", Number: "UTN-77", Decision: "approved", ValidFrom: "2026-11-25", ValidTo: "2027-01-24"}}
	c := bill(t, "C-"+id, "A0428")
	c.Authorization, c.PCSNote = "UTN-77", "PCS ON FILE 20261120"
	c.Ambulance.ConditionCodes = []string{"04", "12"}
	return Item{t, c, engine.ChartNote{AgencyID: AgencyID, TripID: t.TripID, Narrative: "Moved from bed by draw sheet. Dressing on the sacral wound checked.", CodedBy: "nadia"}}
}

// Discharge goes from hospital to home, certified by the hospital's nurse.
func Discharge(id string) Item {
	t := trip("T-"+id, "Castellanos", "Ruben", "1939-09-08", "0M77-ZZ9-QQ10")
	t.PickupTime, t.DropoffTime = "14:00", "14:32"
	t.Patient.UnderPhysicianCare, t.Patient.FacilityResident = Yes(), No()
	t.Call = engine.Call{EmergencyLine: No(), ImmediateResponse: No(), Scheduled: Yes(), Repetitive: No()}
	t.Care = engine.Care{Procedures: []engine.Procedure{{Name: "vital_signs", DoneBy: "T. Lindqvist"}}, Medications: []engine.Medication{}}
	t.Origin, t.Destination = hospital, home("9 Larkspur Row")
	t.Mileage = engine.Mileage{OdometerAtPickup: miles(300000), OdometerAtDestination: miles(300118), Charted: miles(118), Mapped: miles(115)}
	t.Necessity = engine.Necessity{Reason: "new hip replacement with a fall risk, must stay flat on the way home", CannotGetUpAlone: Yes(), CannotWalk: Yes(), CannotSit: Yes(), Stretcher: Yes()}
	t.Diagnoses = []string{"Z47.1"}
	t.PCS = &engine.PCS{SignerName: "K. Osei", SignerRole: "registered_nurse", SignerEmployer: "treating_facility", KnowsPatient: Yes(), PhysicianUnavailable: Yes(), SignedDate: Day, CertifiesNecessity: Yes()}
	return Item{t, bill(t, "C-"+id, "A0428"), engine.ChartNote{AgencyID: AgencyID, TripID: t.TripID, CodedBy: "nadia"}}
}

// CrewSigned is an unconscious patient whose crew signed with the hospital's proof.
func CrewSigned(id string) Item {
	i := Emergency(id)
	t := &i.Trip
	t.Patient.LastName, t.Patient.FirstName, t.Patient.BirthDate = "Vandermolen", "Greta", "1961-03-27"
	t.Payers[0].MemberID = "0V55-GR3-TA61"
	t.PickupTime, t.DropoffTime = "11:10", "11:30"
	t.Necessity = engine.Necessity{Reason: "unconscious after a seizure, airway had to be watched", Unconscious: Yes(), Stretcher: Yes()}
	t.Diagnoses = []string{"R56.9"}
	t.Signature = &engine.Signature{Kind: "crew", WhyPatientCouldNot: "unconscious", CrewMember: "J. Okafor", CrewStatementDate: Day, NobodyElseCouldSign: Yes(), ReceivingFacility: hospital.Name, ReceivedDate: Day, ReceivedTime: "11:30", FacilityProof: "admission_sheet", FacilityProofDate: "2026-12-16"}
	i.Claim = bill(*t, "C-"+id, "A0427")
	i.Claim.AssignsBenefit = false
	i.Claim.Ambulance.ConditionCodes = []string{"05"}
	i.Note.Narrative = "Found on the kitchen floor after a seizure. Did not wake on the way. Airway held open."
	return i
}

// Medicaid is a non-emergency Texas Medicaid trip with prior authorization.
func Medicaid(id string) Item {
	i := Discharge(id)
	t := &i.Trip
	t.Patient.LastName, t.Patient.FirstName, t.Patient.BirthDate = "Huckaby", "Noreen", "1988-12-02"
	t.PickupTime, t.DropoffTime = "16:00", "16:30"
	t.Payers = []engine.Payer{{Kind: "texas_medicaid", Name: "Texas Medicaid", OfficeAllyID: "T0002", MemberID: "000000512", Active: Yes()}}
	t.PCS = nil
	t.Authorizations = []engine.Authorization{{Kind: "texas_medicaid", Number: "TXA-9", Decision: "approved", ValidFrom: Day, ValidTo: Day, RequestedBy: "facility"}}
	i.Claim = bill(*t, "C-"+id, "A0428")
	i.Claim.Authorization = "TXA-9"
	return i
}

// Commercial is a 911 trip paid by a private plan.
func Commercial(id string) Item {
	i := Emergency(id)
	t := &i.Trip
	t.Patient.LastName, t.Patient.FirstName, t.Patient.BirthDate = "Featherstone", "Imani", "1995-05-21"
	t.PickupTime, t.DropoffTime = "20:15", "20:44"
	t.Payers = []engine.Payer{{Kind: "commercial", Name: "Lone Prairie Health", OfficeAllyID: "T0003", MemberID: "LPH-88121", Active: Yes()}}
	i.Claim = bill(*t, "C-"+id, "A0427")
	i.Note.Narrative = "Short of breath at work, wheezing on both sides. Heart monitor on."
	t.Necessity.Reason = "severe asthma attack, needed oxygen and a heart monitor on the way"
	return i
}

// Good is one of each kind. Every one passes.
func Good() []Item {
	return []Item{Emergency("1"), Dialysis("2"), Discharge("3"), CrewSigned("4"), Medicaid("5"), Commercial("6")}
}

// Input puts items into the shape the check action reads.
func Input(items ...Item) engine.CheckIn {
	in := engine.CheckIn{AsOf: AsOf, Agencies: []engine.Agency{Agency()}}
	seen := map[string]bool{}
	for _, i := range items {
		if i.Trip.TripID != "" && !seen[i.Trip.TripID] {
			seen[i.Trip.TripID] = true
			in.Trips = append(in.Trips, i.Trip)
			in.ChartNotes = append(in.ChartNotes, i.Note)
		}
		in.Claims = append(in.Claims, i.Claim)
	}
	return in
}

// Batch is the good claims and three bad ones, to try the program with.
func Batch() engine.CheckIn {
	upcoded := on(Emergency, func(i *Item) {
		basicCare(i)
		rename(i, "Thistlewood", "0T10-AA1-BB22", "07:00", "07:25")
	})("7")
	miles := on(Discharge, func(i *Item) {
		billMiles(i, 190)
		rename(i, "Brackenridge", "0B20-CC3-DD44", "17:10", "17:40")
	})("8")
	walked := on(Discharge, func(i *Item) {
		i.Note.Narrative = "Patient walked to the stretcher with a steady gait."
		rename(i, "Nightingale", "0N30-EE5-FF66", "18:10", "18:40")
	})("9")
	return Input(append(Good(), upcoded, miles, walked)...)
}

func rename(i *Item, last, member, from, to string) {
	i.Trip.Patient.LastName, i.Claim.Patient.LastName, i.Claim.Payer.Subscriber.LastName = last, last, last
	i.Trip.Payers[0].MemberID, i.Claim.Payer.MemberID = member, member
	i.Trip.PickupTime, i.Trip.DropoffTime = from, to
}
