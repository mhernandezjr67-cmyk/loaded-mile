// Package owed works out what Texas law makes a private plan pay for a ground
// ambulance trip, by when, and what is still missing. See README.md.
package owed

// Case is one claim and what the plan has done with it.
type Case struct {
	AgencyID     string `json:"agency_id"`
	TripID       string `json:"trip_id"`
	ClaimID      string `json:"claim_id"`
	PayerID      string `json:"payer_id"`
	PayerName    string `json:"payer_name"`
	PlanKind     string `json:"plan_kind"`
	Network      string `json:"network"`
	Emergency    *bool  `json:"emergency"`
	Resident     *bool  `json:"resident,omitempty"`
	PickupPlace  string `json:"pickup_place,omitempty"`
	ServiceDate  string `json:"service_date"`
	PickupZIP    string `json:"pickup_zip"`
	PickupState  string `json:"pickup_state"`
	NPI          string `json:"npi,omitempty"`
	SentAs       string `json:"sent_as"`
	ReceivedDate string `json:"received_date,omitempty"`
	PaidDate     string `json:"paid_date,omitempty"`
	BalancePaid  string `json:"balance_paid_date,omitempty"`
	Denied       bool   `json:"denied,omitempty"`
	Lines        []Line `json:"lines"`

	// Refused is the day the plan first said no to a claim it paid later.
	Refused string `json:"refused_date,omitempty"`
	// Payments are the days new money came. Money that was taken back and paid
	// again counts on the first day only. With them, the lines hold how things
	// stand now, and paid_date is the first of these days.
	Payments []Payment `json:"payments,omitempty"`
}

// Payment is money of the plan that had not been paid before.
type Payment struct {
	Date  string `json:"date"`
	Cents int64  `json:"cents"`
}

// Line is one line of the claim. The amounts from the plan are its first answer.
type Line struct {
	LineID          string `json:"line_id"`
	HCPCS           string `json:"hcpcs"`
	Units           string `json:"units"`
	BilledCents     int64  `json:"billed_cents"`
	MedicareCents   int64  `json:"medicare_cents,omitempty"`
	ContractedCents int64  `json:"contracted_cents,omitempty"`
	LocalCents      *int64 `json:"local_cents,omitempty"`
	AllowedCents    int64  `json:"allowed_cents"`
	PaidCents       int64  `json:"paid_cents"`
	PatientCents    int64  `json:"patient_cents"`
}

// Place is a city, county or district that gave Texas its rates.
type Place struct {
	Name  string  `json:"name"`
	Lists []Rates `json:"lists"`
}

// Rates is what one place published for one year: where it applies, and cents for
// one unit of each code. Other is the price for people who do not live there,
// where that is different.
type Rates struct {
	AppliesFrom string           `json:"applies_from"`
	ZIPs        []string         `json:"zips"`
	NPIs        []string         `json:"npis,omitempty"`
	Cents       map[string]int64 `json:"cents"`
	Other       map[string]int64 `json:"nonresident_cents,omitempty"`
}

// Table is every published rate the program knows.
type Table struct {
	Source   string  `json:"source"`
	Complete string  `json:"complete_through"`
	Places   []Place `json:"places"`
}

// Result is what came of one case.
type Result struct {
	AgencyID      string    `json:"agency_id"`
	TripID        string    `json:"trip_id"`
	ClaimID       string    `json:"claim_id"`
	PayerID       string    `json:"payer_id"`
	AsOf          string    `json:"as_of"`
	Result        string    `json:"result"`
	Basis         string    `json:"basis,omitempty"`
	LawfulCents   int64     `json:"lawful_cents"`
	AllowedCents  int64     `json:"allowed_cents"`
	ShortCents    int64     `json:"short_cents"`
	Lines         []LineOut `json:"lines"`
	PayBy         string    `json:"pay_by,omitempty"`
	DaysLate      int       `json:"days_late"`
	Penalty       *Penalty  `json:"penalty,omitempty"`
	Why           []string  `json:"why"`
	Ask           []Ask     `json:"ask"`
	Demand        string    `json:"demand_draft,omitempty"`
	NeedsApproval bool      `json:"needs_approval"`
}

// LineOut is the lawful price of one line and where it comes from.
type LineOut struct {
	LineID      string `json:"line_id"`
	HCPCS       string `json:"hcpcs"`
	LawfulCents int64  `json:"lawful_cents"`
	ShortCents  int64  `json:"short_cents"`
	From        string `json:"from"`
}

// Penalty is what a plan under contract owes on top for paying late.
type Penalty struct {
	Cents              int64  `json:"cents"`
	StateInterestCents int64  `json:"state_interest_cents"`
	StillGrowing       bool   `json:"still_growing"`
	NoticeBy           string `json:"notice_by,omitempty"`
	Parts              []Part `json:"parts"`
}

// Part is one late amount: what came late, or what is short.
type Part struct {
	What      string `json:"what"`
	Late      int    `json:"late_by_days"`
	BaseCents int64  `json:"base_cents"`
	Percent   int    `json:"percent"`
	Cents     int64  `json:"part_cents"`
}

// Ask is a fact only a person can find.
type Ask struct {
	Code string `json:"code"`
	Say  string `json:"say"`
}
