// Package series looks after patients who ride by ambulance again and again. It
// notices when rides are repeating under Medicare's rule, prepares the prior
// authorization request, counts rides against the approval, and says what has to
// be renewed, and when. See README.md.
package series

// Case is one patient at one agency.
type Case struct {
	Agency         Agency          `json:"agency"`
	Patient        Patient         `json:"patient"`
	Rides          []Ride          `json:"rides"`
	Certifications []Certification `json:"certifications"`
	Records        []Record        `json:"records"`
	Requests       []Request       `json:"requests"`
}

type Agency struct {
	AgencyID         string `json:"agency_id"`
	Name             string `json:"name"`
	NPI              string `json:"npi"`
	Address          string `json:"address"`
	ContactName      string `json:"contact_name"`
	ContactPhone     string `json:"contact_phone"`
	GaragedState     string `json:"garaged_state"`
	InstitutionBased bool   `json:"institution_based"`
	FraudReview      bool   `json:"under_fraud_review"` // by a Unified Program Integrity Contractor
}

type Patient struct {
	PatientID         string `json:"patient_id"`
	LastName          string `json:"last_name"`
	FirstName         string `json:"first_name"`
	BirthDate         string `json:"birth_date"`
	MedicareNumber    string `json:"medicare_number"`
	Railroad          bool   `json:"railroad_medicare"`
	MedicareAdvantage bool   `json:"medicare_advantage"`
	Chronic           bool   `json:"chronic"` // the records say it will not get better
}

// Ride is one way: a round trip is two of them.
type Ride struct {
	TripID        string `json:"trip_id"`
	ServiceDate   string `json:"service_date"`
	PickupTime    string `json:"pickup_time,omitempty"`
	From          string `json:"from"`
	To            string `json:"to"`
	HCPCS         string `json:"hcpcs"`
	Scheduled     bool   `json:"scheduled"`
	Status        string `json:"status"` // done, planned or cancelled
	OtherSupplier bool   `json:"other_supplier,omitempty"`
}

type Certification struct {
	DocumentID    string `json:"document_id"`
	SignedDate    string `json:"signed_date"`
	SignerName    string `json:"signer_name"`
	SignerRole    string `json:"signer_role"`
	Credentials   string `json:"credentials"`
	SignerNPI     string `json:"signer_npi"`
	SignerAddress string `json:"signer_address"`
}

// Record is a paper from the medical record.
type Record struct {
	DocumentID    string `json:"document_id"`
	Date          string `json:"date"`
	What          string `json:"what"`
	FromClinician bool   `json:"from_clinician"`
}

// Request is one prior authorization request and what Medicare said.
type Request struct {
	RequestID  string `json:"request_id"`
	HCPCS      string `json:"hcpcs"`
	StartDate  string `json:"start_date"`
	Rides      int    `json:"rides_requested"`
	SentDate   string `json:"sent_date"`
	Decision   string `json:"decision"` // empty while waiting, affirmed, non_affirmed, rejected or cancelled
	DecidedOn  string `json:"decided_date,omitempty"`
	Number     string `json:"unique_tracking_number,omitempty"`
	From       string `json:"approved_from,omitempty"`
	To         string `json:"approved_to,omitempty"`
	RidesGiven int    `json:"rides_approved,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// Result is what to do for one patient.
type Result struct {
	AgencyID   string     `json:"agency_id"`
	PatientID  string     `json:"patient_id"`
	AsOf       string     `json:"as_of"`
	Repeating  bool       `json:"repeating"`
	Since      string     `json:"repeating_since,omitempty"`
	Why        string     `json:"why"`
	Rides      []RideOut  `json:"rides"`
	Approvals  []Approval `json:"approvals"`
	Work       []Work     `json:"work"`
	NewRequest *Draft     `json:"new_request,omitempty"`
}

// RideOut says how one ride may be billed.
type RideOut struct {
	TripID        string `json:"trip_id"`
	ServiceDate   string `json:"service_date"`
	Billing       string `json:"billing"`
	Number        string `json:"unique_tracking_number,omitempty"`
	Before        int    `json:"repetitive_one_way_trips_before"`
	Certification string `json:"certification,omitempty"`
	Say           string `json:"say"`
}

// Approval is how much of an approval is left.
type Approval struct {
	Number string `json:"unique_tracking_number"`
	From   string `json:"approved_from"`
	To     string `json:"approved_to"`
	Given  int    `json:"rides_approved"`
	Used   int    `json:"rides_used"`
	Booked int    `json:"rides_planned"`
	Left   int    `json:"rides_left"`
}

// Work is something for a person to do.
type Work struct {
	What    string `json:"what"`
	About   string `json:"about,omitempty"`
	DueDate string `json:"due_date"`
	Late    bool   `json:"late"`
	Say     string `json:"say"`
}

// Draft is the next request, as far as the facts go.
type Draft struct {
	Kind        string   `json:"kind"` // initial or resubmission
	PriorNumber string   `json:"prior_tracking_number,omitempty"`
	HCPCS       string   `json:"hcpcs"`
	StartDate   string   `json:"start_date"`
	EndDate     string   `json:"end_date"`
	Rides       int      `json:"one_way_rides"`
	Route       []string `json:"route"`
	SendTo      Office   `json:"send_to"`
	Agency      Agency   `json:"agency"`
	Patient     Patient  `json:"patient"`
	Physician   string   `json:"physician"`
	NPI         string   `json:"physician_npi"`
	Address     string   `json:"physician_address"`
	Attach      []string `json:"attach"`
	Missing     []string `json:"missing"`
	Notes       []string `json:"notes"`
	Ready       bool     `json:"ready"`
}

// Office is the Medicare contractor that decides.
type Office struct {
	Name    string `json:"name"`
	Phone   string `json:"phone"`
	Fax     string `json:"fax"`
	Address string `json:"address"`
}
