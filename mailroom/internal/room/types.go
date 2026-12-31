// Package room runs the mailroom: it takes a file in, reads it, ties it to a
// trip, and either sends it on as JSON or puts it in front of a person.
package room

import "loadedmile/mailroom/internal/match"

const Schema = "loadedmile.mailroom.document/1"

// Box is a place on a page as shares of its width and height, so it holds at
// any size. X, Y, W and H are on the straightened picture the mailroom saves.
// Original gives the same place as four corners on the page as it arrived.
type Box struct {
	Page     int           `json:"page"` // page of this document, from 1
	X        float64       `json:"x"`
	Y        float64       `json:"y"`
	W        float64       `json:"w"`
	H        float64       `json:"h"`
	Original [4][2]float64 `json:"original"`
}

type Fact struct {
	Name       string  `json:"name"`
	Type       string  `json:"type"`
	Value      any     `json:"value"`
	AsRead     string  `json:"as_read"`
	Confidence float64 `json:"confidence"`
	Checked    string  `json:"checked"`                 // trip_list, read_twice, read_once, readings_differ or person
	Other      any     `json:"other_reading,omitempty"` // what the second look gave, when it differed
	Box        *Box    `json:"box"`
}

type Source struct {
	File        string `json:"file"`
	SHA256      string `json:"sha256"`
	Attachment  string `json:"attachment,omitempty"`
	Channel     string `json:"channel"`
	ReceivedOn  string `json:"received_on"`
	Pages       []int  `json:"pages"`
	PagesInFile int    `json:"pages_in_file"`
}

type Match struct {
	Status   string         `json:"status"` // trip, patient, lines, unsure or none
	AgencyID string         `json:"agency_id"`
	TripID   string         `json:"trip_id"`
	ClaimID  string         `json:"claim_id"`
	Patient  *match.Patient `json:"patient"`
	TripIDs  []string       `json:"trip_ids"`
	Agreed   []string       `json:"agreed"`
	Differs  []string       `json:"differs"`
}

type Line struct {
	AgencyID         string `json:"agency_id"`
	TripID           string `json:"trip_id"`
	ClaimID          string `json:"claim_id"`
	PatientName      string `json:"patient_name"`
	ServiceDate      string `json:"service_date"`
	BilledCents      *int64 `json:"billed_cents"`
	AllowedCents     *int64 `json:"allowed_cents"`
	PaidCents        *int64 `json:"paid_cents"`
	PatientOwesCents *int64 `json:"patient_owes_cents"`
	Matched          bool   `json:"matched"`
	Box              *Box   `json:"box"`
}

type Signature struct {
	Present  string `json:"present"` // yes, no or unclear
	How      string `json:"how,omitempty"`
	SignedOn string `json:"signed_on,omitempty"`
	Box      *Box   `json:"box"`
	// Who signed a patient signature form: patient, representative or crew.
	Who string `json:"who,omitempty"`
}

// Signer is one place to sign on a patient signature form.
type Signer struct {
	Who      string `json:"who"` // patient, representative, crew or facility
	Present  string `json:"present"`
	SignedOn string `json:"signed_on,omitempty"`
	Box      *Box   `json:"box"`
}

type Deadline struct {
	ReplyBy     string `json:"reply_by"`
	For         string `json:"for"` // reply, appeal or call
	How         string `json:"how"` // stated, counted or person
	CountedFrom string `json:"counted_from,omitempty"`
	Days        int    `json:"days,omitempty"`
	WorkingDays bool   `json:"working_days,omitempty"`
	Quote       string `json:"quote"`
	Box         *Box   `json:"box"`
}

type Requested struct {
	RecordType string `json:"record_type"` // empty when not recognized
	AsRead     string `json:"as_read"`
	Box        *Box   `json:"box"`
}

type Reason struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type PageOut struct {
	Page          int     `json:"page"`
	FilePage      int     `json:"file_page"`
	Image         string  `json:"image"`
	TurnedDegrees int     `json:"turned_degrees"`
	TiltDegrees   float64 `json:"tilt_degrees"`
}

type Change struct {
	Field string `json:"field"`
	From  any    `json:"from"`
	To    any    `json:"to"`
}

type Reviewed struct {
	By      string   `json:"by"`
	At      string   `json:"at"`
	Note    string   `json:"note,omitempty"`
	Changes []Change `json:"changes"`
}

// Document is the JSON the mailroom gives for each paper.
type Document struct {
	Schema         string      `json:"schema"`
	DocID          string      `json:"doc_id"`
	Status         string      `json:"status"` // clear, review or handled
	Kind           string      `json:"kind"`
	KindConfidence float64     `json:"kind_confidence"`
	Source         Source      `json:"source"`
	Match          Match       `json:"match"`
	Facts          []Fact      `json:"facts"`
	NotFound       []string    `json:"not_found"` // facts this kind usually carries that were not found
	PaymentLines   []Line      `json:"payment_lines"`
	Signature      *Signature  `json:"signature"`
	Signers        []Signer    `json:"signers,omitempty"` // on a signature form, every place to sign
	Deadline       *Deadline   `json:"deadline"`
	OtherDeadlines []Deadline  `json:"other_deadlines"`
	Requested      []Requested `json:"requested_records"`
	ReplyDraft     string      `json:"reply_draft,omitempty"`
	Related        []string    `json:"related"`
	Reasons        []Reason    `json:"reasons"` // why a person must look; empty when clear
	Pages          []PageOut   `json:"pages"`
	Reviewed       *Reviewed   `json:"reviewed"`

	mailbox string // agency_id from the note beside the file
}

// Meta is the optional note beside a file, named <file>.meta.json.
type Meta struct {
	Channel    string `json:"channel"`     // mail, fax, email or pdf
	ReceivedOn string `json:"received_on"` // YYYY-MM-DD
	AgencyID   string `json:"agency_id"`   // whose mailbox it came to
}

// Intake is one line of intake.jsonl. Every page of every file is counted, so
// nothing can go missing without a trace.
type Intake struct {
	File       string   `json:"file"`
	SHA256     string   `json:"sha256"`
	ReceivedOn string   `json:"received_on"`
	Pages      int      `json:"pages"`
	BlankPages int      `json:"blank_pages"`
	FaxCovers  int      `json:"fax_covers"`
	Documents  []string `json:"documents"`
	SeenBefore bool     `json:"seen_before"`
	Problem    string   `json:"problem,omitempty"`
}
