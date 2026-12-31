package engine

// A *bool is used wherever "nobody recorded it" must stay different from "no".

type Batch struct {
	AsOf     Date         `json:"as_of"`
	TestData bool         `json:"test_data"`
	Agencies []Agency     `json:"agencies"`
	Trips    []Trip       `json:"trips"`
	History  []PriorClaim `json:"history,omitempty"`

	// JoinTexasDays puts every trip a Texas Medicaid patient took on one day on one
	// claim, as the handbook asks. Whoever reads the claims must then expect more
	// than one trip on a claim. Without it such trips are held.
	JoinTexasDays bool `json:"join_texas_days,omitempty"`
	// WantEmergencyCodes holds a Texas Medicaid emergency without one of its codes, instead of a note.
	WantEmergencyCodes bool `json:"want_emergency_codes,omitempty"`

	// Refile gives a trip a different last day to file, by trip_id. A payer that
	// denied a claim sets its own day for the corrected one.
	Refile map[string]Date `json:"-"`

	// OnPaper makes claims for the paper form, which has room for a longer note.
	OnPaper bool `json:"-"`
}

type Address struct {
	Street string `json:"street"`
	City   string `json:"city"`
	State  string `json:"state"`
	Zip    string `json:"zip"`
}

type Agency struct {
	AgencyID          string           `json:"agency_id"`
	Name              string           `json:"name"`
	NPI               string           `json:"npi"`
	TaxID             string           `json:"tax_id"`
	Taxonomy          string           `json:"taxonomy,omitempty"`
	Address           Address          `json:"address"`
	InstitutionBased  *bool            `json:"institution_based"`
	AcceptsAssignment *bool            `json:"accepts_assignment,omitempty"`
	ALSProcedures     []string         `json:"als_procedures"`
	BLSProcedures     []string         `json:"bls_procedures"`
	PricesCents       map[string]int64 `json:"prices_cents"`
	MapTolerancePct   *int             `json:"map_tolerance_percent,omitempty"`

	ALSAgreements []string `json:"als_agreements,omitempty"` // agencies with a written agreement to share calls

	BillsEveryoneForCare    *bool `json:"bills_everyone_for_care_without_transport,omitempty"`
	BillsEveryoneForWaiting *bool `json:"bills_everyone_for_waiting,omitempty"`

	TexasMedicaidSince Date `json:"texas_medicaid_enrolled_on,omitempty"` // the day Texas Medicaid finished the enrollment of a new agency

	Institution *Institution `json:"institution,omitempty"` // only when institution_based is true
}

// Institution is the hospital or nursing facility that owns the ambulance, as it
// bills. Its billing office knows the codes.
type Institution struct {
	Name          string  `json:"name"`
	NPI           string  `json:"npi"`
	TaxID         string  `json:"tax_id"`
	Taxonomy      string  `json:"taxonomy,omitempty"`
	Address       Address `json:"address"`
	BillType      string  `json:"bill_type"`            // 13, 22, 23, 83 or 85
	Arrangement   string  `json:"arrangement"`          // own or arranged
	VisitUrgent   string  `json:"visit_type_emergency"` // priority of visit
	VisitPlanned  string  `json:"visit_type_planned"`
	PointOfOrigin string  `json:"point_of_origin"`
	PatientStatus string  `json:"patient_status"`
	OnlyAmbulance *bool   `json:"only_ambulance_within_35_miles,omitempty"` // a critical access hospital that says so is paid its cost
}

// Attending is the physician in charge of the patient's care.
type Attending struct {
	LastName  string `json:"last_name"`
	FirstName string `json:"first_name"`
	NPI       string `json:"npi"`
}

type Trip struct {
	AgencyID           string          `json:"agency_id"`
	TripID             string          `json:"trip_id"`
	DateOfService      Date            `json:"date_of_service"`
	PickupTime         string          `json:"pickup_time,omitempty"`
	DropoffTime        string          `json:"dropoff_time,omitempty"`
	Vehicle            string          `json:"vehicle"`
	Outcome            string          `json:"outcome"`
	NoTransportReason  string          `json:"no_transport_reason,omitempty"`
	InPlace            *InPlace        `json:"treatment_in_place,omitempty"`
	Patient            Patient         `json:"patient"`
	PatientsOnBoard    int             `json:"patients_on_board"`
	OtherPatients      []OtherPatient  `json:"other_patients,omitempty"`
	Call               Call            `json:"call"`
	Crew               []CrewMember    `json:"crew"`
	Care               Care            `json:"care"`
	Origin             Place           `json:"origin"`
	Destination        Place           `json:"destination"`
	NearestAppropriate *bool           `json:"nearest_appropriate"`
	NearestFacility    *NearerPlace    `json:"nearest_facility,omitempty"`
	HandedToAir        *bool           `json:"handed_to_air_ambulance,omitempty"`
	TransportReason    string          `json:"transport_reason,omitempty"`
	ServiceLacked      string          `json:"service_first_hospital_lacked,omitempty"`
	Mileage            Mileage         `json:"mileage"`
	Necessity          Necessity       `json:"necessity"`
	SNFStay            *SNFStay        `json:"snf_stay,omitempty"`
	InpatientStay      *InpatientStay  `json:"inpatient_stay,omitempty"`
	Diagnoses          []string        `json:"diagnoses"`
	EmergencyCode      string          `json:"emergency_condition_code,omitempty"`
	Symptoms           []string        `json:"symptoms,omitempty"` // what the crew charted beside the diagnoses
	Accident           *Accident       `json:"accident,omitempty"`
	PCS                *PCS            `json:"pcs,omitempty"`
	PCSAttempts        []PCSAttempt    `json:"pcs_attempts,omitempty"`
	Attending          *Attending      `json:"attending_physician,omitempty"`
	Signature          *Signature      `json:"signature,omitempty"`
	Authorizations     []Authorization `json:"authorizations,omitempty"`
	RepetitiveBefore   *int            `json:"repetitive_one_way_trips_before,omitempty"`
	Payers             []Payer         `json:"payers"`
	PayerOrderProof    string          `json:"payer_order_proof,omitempty"`
	Answers            []Answer        `json:"answers,omitempty"`
	Extras             *Extras         `json:"extras,omitempty"`
	PatientPaidCents   int64           `json:"patient_paid_cents,omitempty"` // for this trip, and not given back
	Draft              *Draft          `json:"draft,omitempty"`
}

// Questions a named person can settle, so the same hold does not come back.
const (
	SeparateTrips   = "separate_trips"     // these really were different trips
	SignerIsNotCrew = "signer_is_not_crew" // the certification's signer only shares a name with the crew
	CopyOf          = "copy_of"            // this trip is a second entry of the trip named, so it is not billed
	BillForDenial   = "bill_for_denial"    // Medicare never covers this trip, and is billed so that it says so
	NoMedicareClaim = "no_medicare_claim"  // Medicare never covers this trip, and is not billed

	LiabilityWithdrawn = "liability_claim_withdrawn" // the agency gave up its claim against the liability insurer, to bill Medicare
	DenialIsFinal      = "medicare_denial_is_final"  // a judge has decided the appeal, or the denial was for no Part B or for the destination
)

// Answer is what a person found out, and what it rests on.
type Answer struct {
	Question   string   `json:"question"`
	TripIDs    []string `json:"trip_ids,omitempty"`
	Basis      string   `json:"basis"`
	AnsweredBy string   `json:"answered_by"`
	AnsweredOn Date     `json:"answered_on"`
}

// NearerPlace is the closest facility that could have given the care, when the
// ambulance went farther.
type NearerPlace struct {
	Name        string   `json:"name"`
	LoadedMiles Quantity `json:"loaded_miles"`
	Basis       string   `json:"basis"`
	AnsweredBy  string   `json:"answered_by"`
	AnsweredOn  Date     `json:"answered_on"`
}

type Patient struct {
	LastName           string  `json:"last_name"`
	FirstName          string  `json:"first_name"`
	MiddleName         string  `json:"middle_name,omitempty"`
	BirthDate          Date    `json:"birth_date"`
	DeathDate          Date    `json:"death_date,omitempty"`
	DeathTime          string  `json:"death_time,omitempty"`
	Sex                string  `json:"sex"`
	Address            Address `json:"address"`
	WeightLb           int     `json:"weight_lb,omitempty"`
	ESRD               *bool   `json:"esrd,omitempty"`
	FacilityResident   *bool   `json:"facility_resident,omitempty"`
	UnderPhysicianCare *bool   `json:"under_physician_care,omitempty"`
	MedicareBasis      string  `json:"medicare_basis,omitempty"`
	ESRDMedicareStart  Date    `json:"esrd_medicare_start,omitempty"`
}

// OtherPatient shared the ambulance. Texas Medicaid wants each one named.
type OtherPatient struct {
	Name           string `json:"name"`
	MedicaidNumber string `json:"medicaid_number,omitempty"`
	NotMedicaid    bool   `json:"not_a_medicaid_client,omitempty"`
}

type Call struct {
	EmergencyLine             *bool `json:"emergency_line"`
	ImmediateResponse         *bool `json:"immediate_response"`
	ALSAssessmentNeededByCall *bool `json:"als_assessment_needed_by_call,omitempty"`
	Scheduled                 *bool `json:"scheduled,omitempty"`
	Repetitive                *bool `json:"repetitive,omitempty"`
}

type CrewMember struct {
	Name       string `json:"name"`
	Level      string `json:"level"`
	FromAgency string `json:"from_agency,omitempty"` // another agency's paramedic who rode along
}

type Care struct {
	ALSAssessmentBy string         `json:"als_assessment_by,omitempty"`
	Procedures      []Procedure    `json:"procedures"`
	Medications     []Medication   `json:"medications"`
	SpecialtyCare   *SpecialtyCare `json:"specialty_care,omitempty"`
}

type Procedure struct {
	Name   string `json:"name"`
	DoneBy string `json:"done_by"`
}

type Medication struct {
	Name             string `json:"name"`
	Route            string `json:"route"`
	Administrations  int    `json:"administrations"`
	FullProtocolDose *bool  `json:"full_protocol_dose"`
	DoneBy           string `json:"done_by"`
}

type SpecialtyCare struct {
	BeyondParamedicScope *bool  `json:"beyond_paramedic_scope"`
	Provider             string `json:"provider"`
	Care                 string `json:"care"`
}

type Place struct {
	Kind           string  `json:"kind"`
	Name           string  `json:"name"`
	Address        Address `json:"address"`
	IsPatientsHome *bool   `json:"is_patients_home,omitempty"`
	NPI            string  `json:"npi,omitempty"` // of a hospital. Texas Medicaid asks for it

	MilitaryHospital *bool `json:"military_hospital,omitempty"`
}

type Mileage struct {
	OdometerAtPickup      *Quantity `json:"odometer_at_pickup,omitempty"`
	OdometerAtDestination *Quantity `json:"odometer_at_destination,omitempty"`
	Charted               *Quantity `json:"charted_miles,omitempty"`
	Mapped                *Quantity `json:"mapped_miles,omitempty"`
	ToPickup              *Quantity `json:"miles_to_pickup,omitempty"` // only used when the patient died before loading
}

type Necessity struct {
	CannotGetUpAlone *bool  `json:"cannot_get_up_without_help,omitempty"`
	CannotWalk       *bool  `json:"cannot_walk,omitempty"`
	CannotSit        *bool  `json:"cannot_sit_in_chair,omitempty"`
	Reason           string `json:"why_other_transport_unsafe,omitempty"`
	Stretcher        *bool  `json:"moved_by_stretcher,omitempty"`
	Unconscious      *bool  `json:"unconscious_or_in_shock,omitempty"`
	Restrained       *bool  `json:"physically_restrained,omitempty"`
	Bleeding         *bool  `json:"visible_bleeding,omitempty"`
}

type SNFStay struct {
	PartA     *bool  `json:"part_a_covered"`
	Exclusion string `json:"billing_exclusion,omitempty"`
}

type InpatientStay struct {
	Admitted   Date `json:"admitted"`
	Discharged Date `json:"discharged,omitempty"`
}

type Accident struct {
	Kind  string `json:"kind"`
	Date  Date   `json:"date"`
	State string `json:"state,omitempty"`
}

type PCS struct {
	SignerName           string `json:"signer_name"`
	SignerRole           string `json:"signer_role"`
	SignerEmployer       string `json:"signer_employer"`
	KnowsPatient         *bool  `json:"signer_knows_patient,omitempty"`
	PhysicianUnavailable *bool  `json:"attending_physician_could_not_sign,omitempty"`
	SignedDate           Date   `json:"signed_date"`
	SignedTime           string `json:"signed_time,omitempty"`
	ObtainedDate         Date   `json:"obtained_date,omitempty"`
	CertifiesNecessity   *bool  `json:"certifies_necessity"`
}

type PCSAttempt struct {
	Date  Date   `json:"date"`
	To    string `json:"to"`
	Proof string `json:"proof"`
}

type Signature struct {
	CoversLaterTrips   *bool  `json:"covers_later_trips,omitempty"` // the form says it holds until it is taken back
	Kind               string `json:"kind"`
	SignerName         string `json:"signer_name,omitempty"`
	Relationship       string `json:"relationship,omitempty"`
	SignedDate         Date   `json:"signed_date,omitempty"`
	AuthorizesBilling  *bool  `json:"authorizes_billing,omitempty"`
	WhyPatientCouldNot string `json:"why_patient_could_not_sign,omitempty"`

	CrewMember          string `json:"crew_member,omitempty"`
	CrewStatementDate   Date   `json:"crew_statement_date,omitempty"`
	NobodyElseCouldSign *bool  `json:"nobody_else_could_sign,omitempty"`
	ReceivingFacility   string `json:"receiving_facility,omitempty"`
	ReceivedDate        Date   `json:"received_date,omitempty"`
	ReceivedTime        string `json:"received_time,omitempty"`
	FacilityProof       string `json:"facility_proof,omitempty"`
	FacilityProofDate   Date   `json:"facility_proof_date,omitempty"`

	AssignsBenefits     *bool `json:"assigns_benefits,omitempty"`
	ReleasesInformation *bool `json:"releases_information,omitempty"`
}

type Authorization struct {
	Kind           string `json:"kind"`
	Number         string `json:"number"`
	Decision       string `json:"decision"`
	ValidFrom      Date   `json:"valid_from,omitempty"`
	ValidTo        Date   `json:"valid_to,omitempty"`
	RequestedBy    string `json:"requested_by,omitempty"`
	ExtraAttendant *bool  `json:"covers_extra_attendant,omitempty"`
}

type Payer struct {
	Kind             string        `json:"kind"`
	Name             string        `json:"name"`
	OfficeAllyID     string        `json:"office_ally_payer_id"`
	MemberID         string        `json:"member_id"`
	GroupNumber      string        `json:"group_number,omitempty"`
	Active           *bool         `json:"active_on_date_of_service"`
	FilingCode       string        `json:"claim_filing_code,omitempty"`
	Subscriber       *Subscriber   `json:"subscriber,omitempty"`
	Eligibility      *Eligibility  `json:"eligibility,omitempty"`
	GroupPlan        *GroupPlan    `json:"group_plan,omitempty"`
	CoversThisInjury *bool         `json:"covers_this_injury,omitempty"`
	QMBOnly          *bool         `json:"qmb_only,omitempty"`
	StarPlus         *bool         `json:"star_plus,omitempty"`
	ClaimNumber      string        `json:"claim_number,omitempty"`        // the insurer's own number for this accident
	Employer         *Employer     `json:"employer,omitempty"`            // workers_comp: whom the insurance belongs to
	NoContract       *bool         `json:"no_contract,omitempty"`         // medicare_advantage: the agency has no contract with the plan
	TexasPlan        *bool         `json:"texas_medicaid_plan,omitempty"` // other_medicaid: a health plan runs this Texas Medicaid or CHIP
	AddedDate        Date          `json:"eligibility_added_date,omitempty"`
	TexasRegulated   *bool         `json:"texas_regulated_plan,omitempty"`
	Contract         *Contract     `json:"contract,omitempty"`
	Adjudication     *Adjudication `json:"adjudication,omitempty"`
	BilledOn         Date          `json:"billed_on,omitempty"` // when this payer was billed, while it has not answered
	PhoneDenial      *PhoneDenial  `json:"phone_denial,omitempty"`

	Phone   string   `json:"payer_phone,omitempty"` // Texas Medicaid wants both when this payer went first
	Address *Address `json:"payer_address,omitempty"`
}

type Subscriber struct {
	Relationship string  `json:"patient_relationship_code"`
	LastName     string  `json:"last_name"`
	FirstName    string  `json:"first_name"`
	BirthDate    Date    `json:"birth_date"`
	Sex          string  `json:"sex"`
	Address      Address `json:"address"`
}

// Employer is where the patient was hurt at work.
type Employer struct {
	Name    string  `json:"name"`
	Address Address `json:"address"`
}

type Eligibility struct {
	CheckedDate Date   `json:"checked_date"`
	MemberID    string `json:"member_id"`
	LastName    string `json:"last_name"`
	FirstName   string `json:"first_name"`
	BirthDate   Date   `json:"birth_date"`
	Sex         string `json:"sex"`
}

type GroupPlan struct {
	CurrentEmployment *bool `json:"from_current_employment"`
	EmployerSize      *int  `json:"employer_size"`
	MultiEmployer     *bool `json:"multi_employer"`
}

type Contract struct {
	Source              string   `json:"source"`
	FilingLimitDays     *int     `json:"filing_limit_days,omitempty"`
	AuthForNonEmergency *bool    `json:"authorization_for_non_emergency,omitempty"`
	PCSForNonEmergency  *bool    `json:"pcs_for_non_emergency,omitempty"`
	PCSRepeatDays       *int     `json:"pcs_days_for_repeating_trips,omitempty"`
	PaysNoTransport     *bool    `json:"pays_without_transport,omitempty"`
	LettersNoTransport  string   `json:"letters_without_transport,omitempty"` // none or pickup_twice
	ClaimForm           string   `json:"claim_form,omitempty"`                // professional or institutional
	SharedRide          string   `json:"shared_ride,omitempty"`               // gm or none
	DenialFirst         *bool    `json:"medicare_denial_first,omitempty"`     // for a call without a transport: it wants Medicare's refusal first
	SeparateLines       []string `json:"separate_lines,omitempty"`            // codes beside the ride and the miles that the plan pays by themselves

	TermSources map[string]string `json:"term_sources,omitempty"` // where one term was read, by its field name, when not in source
}

// Per says where a term was read.
func (c *Contract) Per(term string) string {
	if s := c.TermSources[term]; !blank(s) {
		return s
	}
	return c.Source
}

// sourced leaves out every term that nobody can point to.
func (c *Contract) sourced() *Contract {
	if c == nil || !blank(c.Source) {
		return c
	}
	x := Contract{TermSources: c.TermSources}
	if !blank(c.Per(AskDeadline)) {
		x.FilingLimitDays = c.FilingLimitDays
	}
	if !blank(c.Per(AskAuth)) {
		x.AuthForNonEmergency = c.AuthForNonEmergency
	}
	if !blank(c.Per(AskPCS)) {
		x.PCSForNonEmergency = c.PCSForNonEmergency
	}
	if !blank(c.Per("pcs_days_for_repeating_trips")) {
		x.PCSRepeatDays = c.PCSRepeatDays
	}
	if !blank(c.Per(AskNoTransport)) {
		x.PaysNoTransport = c.PaysNoTransport
	}
	if !blank(c.Per(AskLetters)) {
		x.LettersNoTransport = c.LettersNoTransport
	}
	if !blank(c.Per(AskForm)) {
		x.ClaimForm = c.ClaimForm
	}
	if !blank(c.Per(AskShared)) {
		x.SharedRide = c.SharedRide
	}
	if !blank(c.Per("separate_lines")) {
		x.SeparateLines = c.SeparateLines
	}
	if !blank(c.Per(AskDenialFirst)) {
		x.DenialFirst = c.DenialFirst
	}
	return &x
}

// PhoneDenial is an insurer's no, given by phone. Texas Medicaid takes one.
type PhoneDenial struct {
	On        Date   `json:"on"`
	SpokeWith string `json:"spoke_with"`
	Reason    string `json:"reason"`
}

type Adjudication struct {
	Date  Date              `json:"date"`
	Lines []AdjudicatedLine `json:"lines"`
	Dates []Date            `json:"line_dates,omitempty"` // when the lines were answered on different days: one for each line
}

type AdjudicatedLine struct {
	HCPCS       string       `json:"hcpcs"`
	PaidCents   int64        `json:"paid_cents"`
	Adjustments []Adjustment `json:"adjustments"`
}

type Adjustment struct {
	Group       string `json:"group"`
	Reason      string `json:"reason"`
	AmountCents int64  `json:"amount_cents"`
}

// Draft is what a person or another program had already coded. The engine
// compares it with the records and reports every change.
type Draft struct {
	HCPCS        string    `json:"hcpcs,omitempty"`
	Modifiers    []string  `json:"modifiers,omitempty"`
	MileageUnits *Quantity `json:"mileage_units,omitempty"`
	PayerOrder   []string  `json:"payer_order,omitempty"`
}

type PriorClaim struct {
	ClaimID       string `json:"claim_id"`
	AgencyID      string `json:"agency_id"`
	TripID        string `json:"trip_id"`
	MemberID      string `json:"member_id"`
	NPI           string `json:"npi"`
	DateOfService Date   `json:"date_of_service"`
	HCPCS         string `json:"hcpcs"`
	RouteModifier string `json:"route_modifier"`
	TotalCents    int64  `json:"total_cents"`
	Status        string `json:"status"`
}

// ---- Output ----

type Report struct {
	AsOf    Date     `json:"as_of"`
	Counts  Counts   `json:"counts"`
	Results []Result `json:"results"`
	Notices []string `json:"notices,omitempty"` // about the program and not about one trip
}

type Counts struct {
	Ready       int `json:"ready"`
	Held        int `json:"held"`
	NotBillable int `json:"not_billable"`
}

const (
	Ready       = "ready"
	Held        = "held"
	NotBillable = "not_billable"
)

type Result struct {
	AgencyID       string  `json:"agency_id"`
	TripID         string  `json:"trip_id"`
	ClaimID        string  `json:"claim_id"`
	Status         string  `json:"status"`
	FilingDeadline Date    `json:"filing_deadline,omitempty"`
	Checks         []Check `json:"checks"`
	Fixes          []Fix   `json:"fixes"`
	Holds          []Hold  `json:"holds"`
	Notes          []Note  `json:"notes"`
	Claim          *Claim  `json:"claim,omitempty"`
	BilledWith     string  `json:"billed_with_trip_id,omitempty"` // ready, and on the claim of this other trip
	PaperOnly      bool    `json:"paper_only,omitempty"`          // held only because the payer wants it on paper. Print it

	texasDay  string // agency, member and day of a Texas Medicaid trip
	texasNext string // the same, while another payer has to answer first
	with      string // that payer
}

type Check struct {
	Rule   string `json:"rule"`
	Status string `json:"status"` // pass, fixed, held, not_needed
	Reason string `json:"reason"`
}

type Fix struct {
	Rule    string   `json:"rule"`
	Field   string   `json:"field"`
	Before  string   `json:"before"`
	After   string   `json:"after"`
	Reason  string   `json:"reason"`
	Sources []Source `json:"sources"`
}

type Hold struct {
	Rule    string   `json:"rule"`
	Reason  string   `json:"reason"`
	Sources []Source `json:"sources"`
	Ask     *Ask     `json:"ask,omitempty"` // set when the billing office can settle it
}

// Ask is a question behind a hold that the billing office can answer from a
// contract, a map or a phone call. Facts only the crew knows are never asked here.
type Ask struct {
	What      string   `json:"what"`
	PayerID   string   `json:"office_ally_payer_id,omitempty"` // a term of this plan, good for every trip
	PayerName string   `json:"payer_name,omitempty"`
	TripIDs   []string `json:"trip_ids,omitempty"` // the trips it is about, in order
}

// Answerable says whether an answer has something to be kept under: the plan's payer
// ID, or the trips. Without that the hold is one like any other.
func (a *Ask) Answerable() bool { return a != nil && (a.PayerID != "" || len(a.TripIDs) > 0) }

// How a payer wants a ride with several patients marked.
const (
	SharedGM   = "gm"
	SharedNone = "none"
)

// What a plan's contract can be asked for.
const (
	AskNoTransport = "pays_without_transport"
	AskLetters     = "letters_without_transport"
	AskForm        = "claim_form"
	AskAuth        = "authorization_for_non_emergency"
	AskPCS         = "pcs_for_non_emergency"
	AskDeadline    = "filing_limit_days"
	AskFilingCode  = "claim_filing_code"
	AskShared      = "shared_ride"
	AskDenialFirst = "medicare_denial_first"
)

// What can be asked about a trip, besides SeparateTrips and SignerIsNotCrew.
const (
	AskEmergencyCode = "emergency_condition_code"
	AskNearer        = "nearest_facility"
	AskNotCovered    = "medicare_never_covers" // answered by BillForDenial or NoMedicareClaim
	AskLacked        = "service_first_hospital_lacked"
)

type Note struct {
	Rule    string   `json:"rule"`
	Text    string   `json:"text"`
	Sources []Source `json:"sources"`
}

// Claim carries everything the 837P needs, so it can be sent again exactly as
// it was, and compared field by field with a later version.
type Claim struct {
	ClaimID        string       `json:"claim_id"`
	AgencyID       string       `json:"agency_id"`
	TripID         string       `json:"trip_id"`
	TestData       bool         `json:"test_data"`
	DateOfService  Date         `json:"date_of_service"`
	FilingDeadline Date         `json:"filing_deadline"`
	Agency         ClaimAgency  `json:"agency"`
	Patient        ClaimPerson  `json:"patient"`
	Payer          ClaimPayer   `json:"payer"`
	OtherPayers    []ClaimPayer `json:"other_payers"`
	Lines          []ClaimLine  `json:"lines"`
	TotalCents     int64        `json:"total_cents"`
	Diagnoses      []string     `json:"diagnoses"`
	Authorization  string       `json:"authorization,omitempty"`
	PCSNote        string       `json:"pcs_note,omitempty"`
	Note           string       `json:"claim_note,omitempty"`
	Frequency      string       `json:"frequency_code,omitempty"`              // empty means 1, an original
	OriginalNumber string       `json:"original_payer_claim_number,omitempty"` // the payer's number for the claim a 7 replaces
	AssignmentCode string       `json:"assignment_code"`
	AssignsBenefit bool         `json:"assigns_benefits"`
	ReleaseCode    string       `json:"release_code"`
	Accident       *Accident    `json:"accident,omitempty"`
	AdmittedOn     Date         `json:"admitted_on,omitempty"`        // to a hospital, when the trip was within the stay
	PatientPaid    int64        `json:"patient_paid_cents,omitempty"` // toward this claim
	Ambulance      Ambulance    `json:"ambulance"`
	Institutional  *Hospital    `json:"institutional,omitempty"` // set when it goes as an institutional claim (837I)
	Trips          []ClaimTrip  `json:"trips,omitempty"`         // only when the claim holds several: each trip, the first one included
}

// OnCondition says whether Medicare is asked to pay because this insurer kept silent,
// and gives the day its 120 days were over.
func (c *Claim) OnCondition(p *ClaimPayer) Date {
	if c.Payer.Kind != Medicare || p.Adjudication != nil || p.BilledOn == "" {
		return ""
	}
	return p.BilledOn.Add(promptDays)
}

// ClaimTrip is one of several trips on a claim. Its lines carry its trip_id.
type ClaimTrip struct {
	TripID        string    `json:"trip_id"`
	Ambulance     Ambulance `json:"ambulance"`
	Authorization string    `json:"authorization,omitempty"`
	Note          string    `json:"claim_note,omitempty"`
	Diagnoses     []int     `json:"diagnosis_pointers"` // places in the claim's diagnoses, from 1
}

type ClaimAgency struct {
	Name     string  `json:"name"`
	NPI      string  `json:"npi"`
	TaxID    string  `json:"tax_id"`
	Taxonomy string  `json:"taxonomy,omitempty"`
	Address  Address `json:"address"`
}

type ClaimPerson struct {
	LastName   string  `json:"last_name"`
	FirstName  string  `json:"first_name"`
	MiddleName string  `json:"middle_name,omitempty"`
	BirthDate  Date    `json:"birth_date"`
	DeathDate  Date    `json:"death_date,omitempty"`
	Sex        string  `json:"sex"`
	Address    Address `json:"address"`
}

type ClaimPayer struct {
	Position      string        `json:"position"` // P, S or T
	Kind          string        `json:"kind"`
	Name          string        `json:"name"`
	OfficeAllyID  string        `json:"office_ally_payer_id"`
	MemberID      string        `json:"member_id"`
	GroupNumber   string        `json:"group_number,omitempty"`
	FilingCode    string        `json:"claim_filing_code"`
	InsuranceType string        `json:"insurance_type_code,omitempty"`
	Relationship  string        `json:"patient_relationship_code"`
	Subscriber    ClaimPerson   `json:"subscriber"`
	Adjudication  *Adjudication `json:"adjudication,omitempty"`
	BilledOn      Date          `json:"billed_on,omitempty"` // silent for 110 days, or for 120 before Medicare
	PhoneDenial   *PhoneDenial  `json:"phone_denial,omitempty"`

	Phone   string   `json:"payer_phone,omitempty"`
	Address *Address `json:"payer_address,omitempty"`

	ClaimNumber string    `json:"claim_number,omitempty"`
	Employer    *Employer `json:"employer,omitempty"`
}

type ClaimLine struct {
	TripID      string   `json:"trip_id,omitempty"` // only when the claim holds several trips
	HCPCS       string   `json:"hcpcs"`
	Modifiers   []string `json:"modifiers"`
	Units       Quantity `json:"units"`
	ChargeCents int64    `json:"charge_cents"`
}

type Ambulance struct {
	Origin          Place    `json:"origin"`
	Destination     Place    `json:"destination"`
	Miles           Quantity `json:"miles"`
	WeightLb        int      `json:"weight_lb,omitempty"`
	TransportCode   string   `json:"transport_reason_code,omitempty"`
	ConditionCodes  []string `json:"condition_codes"`
	PatientsOnBoard int      `json:"patients_on_board"`
	Transported     bool     `json:"transported"`
	Emergency       bool     `json:"emergency,omitempty"` // an emergency call that was answered at once
}
