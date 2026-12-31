// Package payments posts 835 payment files to ambulance claims, balances them
// to the bank, and works out what happens next for every dollar.
//
// It never sends anything. It prepares documents and proposals, and a named
// person approves every appeal, refund and write-off.
package payments

// Input is everything one run needs. See README.md for each field.
type Input struct {
	AsOf            string           `json:"as_of"`
	Policy          *Policy          `json:"policy,omitempty"`
	Agencies        []Agency         `json:"agencies"`
	Payers          []Payer          `json:"payers"`
	Patients        []Patient        `json:"patients"`
	Trips           []Trip           `json:"trips"`
	Claims          []Claim          `json:"claims"`
	Deposits        []Deposit        `json:"deposits"`
	PatientPayments []PatientPayment `json:"patient_payments"`
	PaymentFiles    []PaymentFile    `json:"payment_files"`
	Approvers       []Approver       `json:"approvers"`
	Decisions       []Decision       `json:"decisions"`
	Placements      []Placement      `json:"placements,omitempty"`
	State           *State           `json:"state,omitempty"`
}

type Policy struct {
	UnderpaymentToleranceCents int64 `json:"underpayment_tolerance_cents"` // per claim line
	DepositWaitDays            int   `json:"deposit_wait_days"`
	// DisputeWaitDays is how long the next payer's claim waits while a short
	// payment is disputed, because the dispute may change what is left to bill.
	DisputeWaitDays int `json:"dispute_wait_days,omitempty"`
}

type Agency struct {
	AgencyID     string           `json:"agency_id"`
	Name         string           `json:"name"`
	PayeeIDs     []string         `json:"payee_ids"`               // NPI and other numbers payers use for the agency
	ChargesCents map[string]int64 `json:"charges_cents,omitempty"` // price list by code, used only to reprice a corrected level
}

type Payer struct {
	PayerID             string     `json:"payer_id"`
	Name                string     `json:"name"`
	Kind                string     `json:"kind"` // medicare, medicare_advantage, medicaid, commercial, auto, supplement, workers_comp
	RemitIDs            []string   `json:"remit_ids"`
	PayDays             int        `json:"pay_days"`
	AppealDays          int        `json:"appeal_days"`
	FilingDays          int        `json:"filing_days"`
	CorrectionDays      int        `json:"correction_days"`
	TakebackDisputeDays int        `json:"takeback_dispute_days"`
	AcceptsReplacement  bool       `json:"accepts_replacement"` // takes frequency code 7
	Contracts           []Contract `json:"contracts"`
}

type Contract struct {
	ContractID       string           `json:"contract_id"`
	AgencyID         string           `json:"agency_id,omitempty"` // empty: every agency
	From             string           `json:"from"`
	To               string           `json:"to,omitempty"`
	Method           string           `json:"method"` // fee_schedule, percent_of_charge, patient_share
	RatesCents       map[string]int64 `json:"rates_cents,omitempty"`
	PercentBps       int64            `json:"percent_bps,omitempty"`
	CoinsuranceBps   int64            `json:"coinsurance_bps,omitempty"`
	SequestrationBps int64            `json:"sequestration_bps,omitempty"`
	DialysisCutBps   int64            `json:"dialysis_cut_bps,omitempty"`
	Areas            []Area           `json:"areas,omitempty"` // prices that depend on the pickup ZIP code
	SharedRide       *SharedRide      `json:"shared_ride,omitempty"`
	// Authorization says whether the plan wants one for a trip that is not an
	// emergency. Leave it out when nobody has checked.
	Authorization *bool `json:"authorization_for_non_emergency,omitempty"`
}

// SharedRide is what a payer pays for each patient when more than one is on board.
// The miles are divided among them. Medicare's own rule (42 CFR 414.610(c)(6)) and
// Texas Medicaid's (ambulance handbook, 2.2.6.1) are used when a contract with one
// of them says nothing. For any other payer nothing is assumed.
type SharedRide struct {
	TwoBaseBps  int64 `json:"two_base_bps"`
	MoreBaseBps int64 `json:"more_base_bps"`
}

// Area holds the prices of a fee schedule for some pickup ZIP codes. A code it
// does not list keeps the contract's price.
type Area struct {
	Zips            []string         `json:"zips"` // five digits
	RatesCents      map[string]int64 `json:"rates_cents,omitempty"`
	FirstMilesTenth int64            `json:"first_miles_tenths,omitempty"` // Medicare pays more for the first 17 miles from a rural ZIP
	FirstMileCents  int64            `json:"first_mile_cents,omitempty"`
}

type Patient struct {
	PatientID         string       `json:"patient_id"`
	LastName          string       `json:"last_name"`
	FirstName         string       `json:"first_name"`
	BirthDate         string       `json:"birth_date"`
	GuarantorName     string       `json:"guarantor_name,omitempty"`
	Deceased          bool         `json:"deceased,omitempty"`
	CoverageCheckedOn string       `json:"coverage_checked_on,omitempty"` // last look for Medicaid, QMB and other coverage
	Protections       []Protection `json:"protections,omitempty"`
}

type Protection struct {
	Kind string `json:"kind"` // qmb, medicaid, workers_comp, bankruptcy, hardship, accident_claim, in_custody, membership
	From string `json:"from"`
	To   string `json:"to,omitempty"`
}

type Trip struct {
	TripID           string     `json:"trip_id"`
	AgencyID         string     `json:"agency_id"`
	PatientID        string     `json:"patient_id"`
	ServiceDate      string     `json:"service_date"`
	RoundTripID      string     `json:"round_trip_id,omitempty"`
	OriginType       string     `json:"origin_type"`      // one modifier letter
	DestinationType  string     `json:"destination_type"` // one modifier letter
	PickupZip        string     `json:"pickup_zip"`
	LoadedMilesTenth int64      `json:"loaded_miles_tenths"`
	Emergency        bool       `json:"emergency"`
	PatientsOnBoard  int        `json:"patients_on_board,omitempty"` // 2 or more: they shared the ride, and payers pay less for each
	Documents        []Document `json:"documents"`
}

type Document struct {
	DocumentID      string   `json:"document_id"`
	Kind            string   `json:"kind"` // run_report, dispatch_record, physician_certification, signature, prior_authorization, authorization_not_needed, filing_acceptance, eligibility, abn
	Date            string   `json:"date"`
	PayerID         string   `json:"payer_id,omitempty"`
	MemberID        string   `json:"member_id,omitempty"`
	Reference       string   `json:"reference,omitempty"`
	From            string   `json:"from,omitempty"`
	To              string   `json:"to,omitempty"`
	LevelCode       string   `json:"level_code,omitempty"` // level of service the run report supports
	Primary         bool     `json:"primary,omitempty"`    // eligibility: this payer was primary
	NoCoverageFound bool     `json:"no_coverage_found,omitempty"`
	Signed          bool     `json:"signed,omitempty"`
	Supports        []string `json:"supports,omitempty"`    // denial causes the document answers
	Contradicts     []string `json:"contradicts,omitempty"` // denial causes the document proves right
	Facts           []string `json:"facts,omitempty"`       // the record's own words; appeals quote only these
}

type Claim struct {
	ClaimID         string      `json:"claim_id"`
	AgencyID        string      `json:"agency_id"`
	PatientID       string      `json:"patient_id"`
	Coverages       []Coverage  `json:"coverages"` // in billing order; empty means self-pay
	PickupZip       string      `json:"pickup_zip"`
	Lines           []ClaimLine `json:"lines"`
	FrequencyCode   string      `json:"frequency_code,omitempty"`
	OriginalPayerNo string      `json:"original_payer_claim_number,omitempty"`
}

type Coverage struct {
	PayerID       string `json:"payer_id"`
	MemberID      string `json:"member_id"`
	Authorization string `json:"authorization,omitempty"`
	SubmittedOn   string `json:"submitted_on,omitempty"`
	// ClaimNumbers are the other numbers this payer was given for this claim. A
	// second payer's claim usually goes out under a number of its own.
	ClaimNumbers []string `json:"claim_numbers,omitempty"`
	// AllowedCents is the exact price of each line, by line_id, when a rulebook
	// has priced this claim. It stands in for the rates of a fee_schedule.
	AllowedCents map[string]int64 `json:"allowed_cents,omitempty"`
}

type ClaimLine struct {
	LineID          string   `json:"line_id"`
	TripID          string   `json:"trip_id"`
	Code            string   `json:"code"`
	Modifiers       []string `json:"modifiers"`
	UnitsTenths     int64    `json:"units_tenths"`
	UnitChargeCents int64    `json:"unit_charge_cents"`
	ChargeCents     int64    `json:"charge_cents"`
}

type Deposit struct {
	DepositID   string `json:"deposit_id"`
	AgencyID    string `json:"agency_id"`
	Date        string `json:"date"`
	AmountCents int64  `json:"amount_cents"`
	Trace       string `json:"trace,omitempty"`
	// Traces lists every payment in the deposit when it holds more than one, such
	// as a stack of checks. Use it instead of Trace.
	Traces  []string `json:"traces,omitempty"`
	PayerID string   `json:"payer_id,omitempty"`
}

type PatientPayment struct {
	PatientPaymentID string `json:"patient_payment_id"`
	ClaimID          string `json:"claim_id"`
	Date             string `json:"date"`
	AmountCents      int64  `json:"amount_cents"`
}

type PaymentFile struct {
	FileName string `json:"file_name"`
	Content  string `json:"content"`
}

// Approver is a person who may decide. A name that is not listed decides nothing.
type Approver struct {
	Person string   `json:"person"`
	May    []string `json:"may"` // appeal, refund, write_off
}

type Decision struct {
	ApprovalID  string `json:"approval_id"`
	Decision    string `json:"decision"` // approve or reject
	Person      string `json:"person"`
	Date        string `json:"date"`
	AmountCents int64  `json:"amount_cents"` // must repeat the amount shown
	Note        string `json:"note,omitempty"`
}

// State is what the engine remembers. Pass the last output's state back in.
type State struct {
	Version  int                 `json:"version"`
	Postings []Posting           `json:"postings"`
	Payments []*PaymentRecord    `json:"payments"`
	Rejected []FileResult        `json:"rejected_files"`
	Shown    map[string]Proposal `json:"shown_approvals"`
	Actions  []Action            `json:"actions"`
	Prepared map[string]string   `json:"prepared"` // document id to the date it was first prepared
}

type Adjustment struct {
	Group       string `json:"group"`
	Reason      string `json:"reason"`
	AmountCents int64  `json:"amount_cents"`
}

// Posting is one claim line's share of one payer answer. Postings are only ever added.
type Posting struct {
	PostingID    string       `json:"posting_id"`
	AnswerID     string       `json:"answer_id"` // one CLP in one payment
	Reverses     string       `json:"reverses_answer_id,omitempty"`
	AgencyID     string       `json:"agency_id"`
	TripID       string       `json:"trip_id"`
	ClaimID      string       `json:"claim_id"`
	LineID       string       `json:"line_id"`
	PayerID      string       `json:"payer_id"`
	PayerClaimNo string       `json:"payer_claim_number"`
	ClaimRef     string       `json:"claim_ref,omitempty"` // the number the payer answered under, when it is not our claim_id
	Trace        string       `json:"trace"`
	FileName     string       `json:"file_name"`
	Date         string       `json:"date"`
	ClaimStatus  string       `json:"claim_status"`
	PaidCode     string       `json:"paid_code"`
	ChargeCents  int64        `json:"charge_cents"`
	PaidCents    int64        `json:"paid_cents"`
	Adjustments  []Adjustment `json:"adjustments"`
	Remarks      []string     `json:"remarks,omitempty"`
	BillFirst    string       `json:"payer_to_bill_first,omitempty"` // whom this payer names as the one that comes before it
	Split        bool         `json:"split,omitempty"`               // shared out by the engine, not itemised by the payer
}

// Placement is a person's word on whose money an answer is, when the payer lost
// our claim number and nothing else in the file settles it. The lines must still
// fit the claim: a placement never makes a wrong amount or code post.
type Placement struct {
	AgencyID     string `json:"agency_id"`
	PayerID      string `json:"payer_id"`
	Trace        string `json:"trace"`
	ClaimRef     string `json:"claim_ref"`          // as the payer wrote it, from the held item
	PayerClaimNo string `json:"payer_claim_number"` // likewise
	ClaimID      string `json:"claim_id"`           // ours
	Person       string `json:"person"`             // exactly as in approvers
	Date         string `json:"date"`
	Note         string `json:"note,omitempty"`
}

type HeldItem struct {
	Code        string `json:"code"`
	ClaimRef    string `json:"claim_ref"` // as the payer wrote it
	Line        int    `json:"line,omitempty"`
	AmountCents int64  `json:"amount_cents"`
	Why         string `json:"why"`
	ClaimID     string `json:"claim_id,omitempty"` // when the claim is known

	// What the file says about it, so a person can look for the trip.
	PayerClaimNo string `json:"payer_claim_number,omitempty"`
	PatientName  string `json:"patient_name,omitempty"`
	ServiceDate  string `json:"service_date,omitempty"`
}

type ProviderAdjustment struct {
	Code        string `json:"code"`
	Reference   string `json:"reference"`
	AmountCents int64  `json:"amount_cents"` // as sent: positive lowers the deposit
	Meaning     string `json:"meaning"`
	ClaimID     string `json:"claim_id,omitempty"`
}

// PaymentRecord is one BPR/TRN payment and how it balances.
type PaymentRecord struct {
	PaymentID      string               `json:"payment_id"`
	FileName       string               `json:"file_name"`
	AgencyID       string               `json:"agency_id"`
	PayerID        string               `json:"payer_id"`
	Trace          string               `json:"trace"`
	Date           string               `json:"date"`
	PaymentCents   int64                `json:"payment_cents"`
	ClaimPaidCents int64                `json:"claim_paid_cents"`
	PostedCents    int64                `json:"posted_cents"`
	HeldCents      int64                `json:"held_cents"`
	ProviderCents  int64                `json:"provider_adjustment_cents"`
	FileOffByCents int64                `json:"file_off_by_cents"` // payment less what its own claims and adjustments add to
	Provider       []ProviderAdjustment `json:"provider_adjustments"`
	Held           []HeldItem           `json:"held"`
	Problems       []string             `json:"problems"`
	Answers        []string             `json:"answers"`
	DepositID      string               `json:"deposit_id,omitempty"`
	MoreDeposits   []string             `json:"more_deposit_ids,omitempty"` // further bank lines with the same trace, added to the first
	DepositCents   int64                `json:"deposit_cents"`
	BankOffByCents int64                `json:"bank_off_by_cents"` // deposit less every payment under its trace
	MatchedBy      string               `json:"matched_by,omitempty"`
	Status         string               `json:"status"` // balanced, balanced_with_held_money, out_of_balance, waiting_for_deposit, no_money_expected

	disputes bool // this copy doubts something an earlier copy posted
}

type FileResult struct {
	FileName  string   `json:"file_name"`
	Status    string   `json:"status"` // posted, partly_posted, held, nothing_new, rejected
	Payments  []string `json:"payment_ids"`
	NewLines  int      `json:"new_postings"`
	OldLines  int      `json:"already_posted"`
	HeldLines int      `json:"held"`
	Problems  []string `json:"problems"`
}

type Proposal struct {
	ApprovalID  string `json:"approval_id"`
	Type        string `json:"type"` // appeal, refund, write_off
	AgencyID    string `json:"agency_id"`
	ClaimID     string `json:"claim_id"`
	AmountCents int64  `json:"amount_cents"`
	Party       string `json:"party,omitempty"` // refund: who gets it (a payer_id or "patient")
	Subject     string `json:"subject"`         // the denial, underpayment or balance it settles
	Why         string `json:"why"`
	Status      string `json:"status"` // waiting, approved, rejected
	Person      string `json:"person,omitempty"`
	DecidedOn   string `json:"decided_on,omitempty"`
}

type Action struct {
	Proposal
	Note string `json:"note,omitempty"`
}

type Output struct {
	AsOf            string           `json:"as_of"`
	Files           []FileResult     `json:"files"`
	Payments        []*PaymentRecord `json:"payments"`
	Claims          []ClaimAccount   `json:"claims"`
	Trips           []TripAccount    `json:"trips"`
	Denials         []Denial         `json:"denials"`
	CorrectedClaims []CorrectedClaim `json:"corrected_claims"`
	Appeals         []Appeal         `json:"appeals"`
	Underpayments   []Underpayment   `json:"underpayments"`
	Takebacks       []Takeback       `json:"takebacks"`
	Credits         []Credit         `json:"credits"`
	Missing         []MissingPayment `json:"missing_payments"`
	NextPayerClaims []NextPayerClaim `json:"next_payer_claims"`
	Statements      []Statement      `json:"patient_statements"`
	NotBilled       []NotBilled      `json:"patient_not_billed"`
	Approvals       []Proposal       `json:"approvals"`
	Exceptions      []Exception      `json:"exceptions"`
	Totals          Totals           `json:"totals"`
	State           *State           `json:"state"`
}

// ClaimAccount obeys: charge + payer_credit + patient_credit =
// payer_paid + contractual + patient_paid + written_off + open_payer + open_denied + open_patient.
type ClaimAccount struct {
	ClaimID            string `json:"claim_id"`
	AgencyID           string `json:"agency_id"`
	ChargeCents        int64  `json:"charge_cents"`
	PayerPaidCents     int64  `json:"payer_paid_cents"`   // less refunds to payers
	ContractualCents   int64  `json:"contractual_cents"`  // reductions the payer's answer requires
	PatientPaidCents   int64  `json:"patient_paid_cents"` // less refunds to the patient
	WrittenOffCents    int64  `json:"written_off_cents"`
	OpenPayerCents     int64  `json:"open_payer_cents"`   // no answer yet
	OpenDeniedCents    int64  `json:"open_denied_cents"`  // denied and still being worked
	OpenPatientCents   int64  `json:"open_patient_cents"` // patient share, whoever ends up paying it
	PayerCreditCents   int64  `json:"payer_credit_cents"`
	PatientCreditCents int64  `json:"patient_credit_cents"`
	WithheldCents      int64  `json:"withheld_cents"` // kept back from payments for other claims, without a reversal; the part beyond a credit is not in payer_paid
	Next               string `json:"next"`
}

type TripAccount struct {
	TripID            string   `json:"trip_id"`
	AgencyID          string   `json:"agency_id"`
	RoundTripID       string   `json:"round_trip_id,omitempty"`
	ClaimIDs          []string `json:"claim_ids"`
	ChargeCents       int64    `json:"charge_cents"`
	PayerPaidCents    int64    `json:"payer_paid_cents"` // before refunds
	ContractualCents  int64    `json:"contractual_cents"`
	PatientShareCents int64    `json:"patient_share_cents"`
	DeniedCents       int64    `json:"denied_cents"`
	NoAnswerCents     int64    `json:"no_answer_cents"`
}

type Denial struct {
	DenialID    string   `json:"denial_id"`
	AgencyID    string   `json:"agency_id"`
	ClaimID     string   `json:"claim_id"`
	TripIDs     []string `json:"trip_ids"`
	LineIDs     []string `json:"line_ids"`
	PayerID     string   `json:"payer_id"`
	Cause       string   `json:"cause"`
	Codes       []string `json:"codes"`
	Remarks     []string `json:"remarks,omitempty"`
	BillFirst   string   `json:"payer_to_bill_first,omitempty"` // whom this payer names as the one that comes before it
	AmountCents int64    `json:"amount_cents"`
	Date        string   `json:"date"`
	Action      string   `json:"action"` // correct_claim, appeal, gather_records, bill_facility, write_off_review, person_review
	Why         string   `json:"why"`
	RespondBy   string   `json:"respond_by,omitempty"`
}

type Change struct {
	Field      string `json:"field"`
	LineID     string `json:"line_id,omitempty"`
	From       string `json:"from"`
	To         string `json:"to"`
	TripID     string `json:"trip_id"`
	DocumentID string `json:"document_id,omitempty"` // empty: the trip record itself
}

type CorrectedClaim struct {
	CorrectedClaimID string   `json:"corrected_claim_id"`
	DenialID         string   `json:"denial_id"`
	AgencyID         string   `json:"agency_id"`
	ClaimID          string   `json:"claim_id"`
	PayerID          string   `json:"payer_id"`
	Submission       string   `json:"submission"` // new_claim or replacement
	Changes          []Change `json:"changes"`
	Claim            Claim    `json:"claim"`
	SendBy           string   `json:"send_by,omitempty"`
	PreparedOn       string   `json:"prepared_on"`
	Status           string   `json:"status"` // always prepared: this engine sends nothing
}

type Evidence struct {
	DocumentID string   `json:"document_id"`
	TripID     string   `json:"trip_id,omitempty"`
	Kind       string   `json:"kind"`
	Date       string   `json:"date"`
	Facts      []string `json:"facts"`
}

type Appeal struct {
	AppealID        string     `json:"appeal_id"`
	ApprovalID      string     `json:"approval_id,omitempty"`
	AgencyID        string     `json:"agency_id"`
	ClaimID         string     `json:"claim_id"`
	PayerID         string     `json:"payer_id"`
	Subject         string     `json:"subject"`
	Cause           string     `json:"cause"`
	AmountCents     int64      `json:"amount_cents"`
	Evidence        []Evidence `json:"evidence"`
	MissingEvidence []string   `json:"missing_evidence"`
	Letter          string     `json:"letter,omitempty"`
	SendBy          string     `json:"send_by,omitempty"`
	Status          string     `json:"status"` // needs_evidence, waiting_for_approval, approved_to_send
}

type Underpayment struct {
	UnderpaymentID    string   `json:"underpayment_id"`
	AgencyID          string   `json:"agency_id"`
	ClaimID           string   `json:"claim_id"`
	TripIDs           []string `json:"trip_ids"`
	PayerID           string   `json:"payer_id"`
	ContractID        string   `json:"contract_id"`
	Kinds             []string `json:"kinds"` // below_contract, lower_level_paid, sequestration_too_high, patient_share_not_covered
	ExpectedPaidCents int64    `json:"expected_paid_cents"`
	PaidCents         int64    `json:"paid_cents"`
	ShortCents        int64    `json:"short_cents"`
	Status            string   `json:"status"` // open, appeal_approved, accepted
}

type Takeback struct {
	TakebackID  string `json:"takeback_id"`
	AgencyID    string `json:"agency_id"`
	ClaimID     string `json:"claim_id,omitempty"`
	PayerID     string `json:"payer_id"`
	Trace       string `json:"trace"`
	Date        string `json:"date"`
	Kind        string `json:"kind"` // reversed, duplicate_recovered, withheld_without_reversal
	AmountCents int64  `json:"amount_cents"`
	RespondBy   string `json:"respond_by,omitempty"`
	Why         string `json:"why"`
}

type Credit struct {
	AgencyID    string `json:"agency_id"`
	ClaimID     string `json:"claim_id"`
	Owner       string `json:"owner"` // a payer_id or "patient"
	AmountCents int64  `json:"amount_cents"`
	Why         string `json:"why"`
	Status      string `json:"status"` // refund_proposed, waiting_on_payer, waiting_for_deposit
}

type MissingPayment struct {
	Kind        string `json:"kind"` // no_answer, line_not_answered, deposit_without_file, file_without_deposit
	AgencyID    string `json:"agency_id"`
	ClaimID     string `json:"claim_id,omitempty"`
	TripID      string `json:"trip_id,omitempty"`
	PayerID     string `json:"payer_id,omitempty"`
	Reference   string `json:"reference,omitempty"`
	AmountCents int64  `json:"amount_cents"`
	DaysOld     int    `json:"days_old"`
	Why         string `json:"why"`
}

type PriorPayer struct {
	PayerID   string      `json:"payer_id"`
	PaidCents int64       `json:"paid_cents"`
	Date      string      `json:"date"`
	Lines     []PriorLine `json:"lines"`
}

type PriorLine struct {
	LineID      string       `json:"line_id"`
	PaidCents   int64        `json:"paid_cents"`
	Adjustments []Adjustment `json:"adjustments"`
}

type NextPayerClaim struct {
	NextPayerClaimID string       `json:"next_payer_claim_id"`
	AgencyID         string       `json:"agency_id"`
	ClaimID          string       `json:"claim_id"`
	PayerID          string       `json:"payer_id"`
	MemberID         string       `json:"member_id"`
	Order            int          `json:"order"` // 2 second, 3 third
	ChargeCents      int64        `json:"charge_cents"`
	RemainingCents   int64        `json:"remaining_cents"`
	Submission       string       `json:"submission"`                            // new_claim, or replacement when this payer answered on numbers that changed since
	OriginalPayerNo  string       `json:"original_payer_claim_number,omitempty"` // replacement: the answer it replaces
	PriorPayers      []PriorPayer `json:"prior_payers"`
	SendBy           string       `json:"send_by,omitempty"`
	PreparedOn       string       `json:"prepared_on"`
	Status           string       `json:"status"`
}

type StatementLine struct {
	TripID      string `json:"trip_id"`
	LineID      string `json:"line_id"`
	AmountCents int64  `json:"amount_cents"`
	Reason      string `json:"reason"`
}

type Statement struct {
	StatementID      string          `json:"statement_id"`
	AgencyID         string          `json:"agency_id"`
	ClaimID          string          `json:"claim_id"`
	PatientID        string          `json:"patient_id"`
	BillTo           string          `json:"bill_to"`
	AmountCents      int64           `json:"amount_cents"`
	Lines            []StatementLine `json:"lines"`
	PatientPaidCents int64           `json:"patient_paid_cents"`
	PreparedOn       string          `json:"prepared_on"`
	Status           string          `json:"status"`
}

type NotBilled struct {
	AgencyID    string `json:"agency_id"`
	ClaimID     string `json:"claim_id"`
	PatientID   string `json:"patient_id"`
	AmountCents int64  `json:"amount_cents"`
	Rule        string `json:"rule"`
	Final       bool   `json:"final"` // true: the patient does not owe it; false: wait or ask a person
	Why         string `json:"why"`
}

type Exception struct {
	Code        string `json:"code"`
	AgencyID    string `json:"agency_id,omitempty"`
	FileName    string `json:"file_name,omitempty"`
	Trace       string `json:"trace,omitempty"`
	ClaimID     string `json:"claim_id,omitempty"`
	ClaimRef    string `json:"claim_ref,omitempty"`
	AmountCents int64  `json:"amount_cents"`
	Why         string `json:"why"`
}

type Totals struct {
	DepositCents          int64 `json:"deposit_cents"`
	PaymentCents          int64 `json:"payment_cents"`
	PostedCents           int64 `json:"posted_cents"`
	HeldCents             int64 `json:"held_cents"`
	ProviderCents         int64 `json:"provider_adjustment_cents"`
	FileOffByCents        int64 `json:"file_off_by_cents"`
	PatientStatementCents int64 `json:"patient_statement_cents"`
}
