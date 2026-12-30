// Package match ties a document to the patient and trip it is about.
package match

type Agency struct {
	AgencyID string `json:"agency_id"`
	Name     string `json:"name"`
}

type Patient struct {
	Name string `json:"name"` // Last, First Middle
	DOB  string `json:"dob"`  // YYYY-MM-DD
}

type Record struct {
	Type string `json:"type"`
	File string `json:"file"`
}

type Trip struct {
	AgencyID         string   `json:"agency_id"`
	TripID           string   `json:"trip_id"`
	ClaimID          string   `json:"claim_id,omitempty"`
	Patient          Patient  `json:"patient"`
	ServiceDate      string   `json:"service_date"`
	Origin           string   `json:"origin,omitempty"`
	Destination      string   `json:"destination,omitempty"`
	Payer            string   `json:"payer,omitempty"`
	MemberID         string   `json:"member_id,omitempty"`
	PayerClaimNumber string   `json:"payer_claim_number,omitempty"`
	AuthNumber       string   `json:"auth_number,omitempty"`
	Repetitive       bool     `json:"repetitive,omitempty"`
	ChargeCents      int64    `json:"charge_cents,omitempty"`
	Records          []Record `json:"records,omitempty"`
}

// Book is trips.json: what the mailroom knows before the mail comes.
type Book struct {
	Agencies []Agency `json:"agencies"`
	Trips    []Trip   `json:"trips"`
}
