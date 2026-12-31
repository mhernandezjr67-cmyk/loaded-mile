package flow

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The stages, in order.
const (
	Received        = "received"
	QA              = "qa"
	Authorization   = "authorization"
	InsuranceReview = "insurance_review"
	Coding          = "coding"
	Filing          = "filing"
	Transmission    = "transmission"
	AwaitingPayment = "awaiting_payment"
	Appeal          = "appeal"
	Invoicing       = "invoicing"
	Finished        = "finished"
)

// Stages lists them all.
var Stages = []string{Received, QA, Authorization, InsuranceReview, Coding, Filing, Transmission, AwaitingPayment, Appeal, Invoicing, Finished}

// Payer kinds, as the claims folder names them.
const (
	Medicare      = "medicare"
	Advantage     = "medicare_advantage"
	Supplement    = "medicare_supplement"
	TexasMedicaid = "texas_medicaid"
	OtherMedicaid = "other_medicaid"
	Commercial    = "commercial"
	Auto          = "auto_no_fault"
	Liability     = "liability"
	WorkersComp   = "workers_comp"
	VA            = "va"
)

var payerKinds = []string{Medicare, Advantage, Supplement, TexasMedicaid, OtherMedicaid, Commercial, Auto, Liability, WorkersComp, VA}

// Chart is the part of a trip that core reads. The whole chart is kept as it
// was sent; the fields match the claims folder's trip.
type Chart struct {
	AgencyID      string `json:"agency_id"`
	TripID        string `json:"trip_id"`
	DateOfService string `json:"date_of_service"`
	PickupTime    string `json:"pickup_time"`
	DropoffTime   string `json:"dropoff_time"`
	Vehicle       string `json:"vehicle"`
	Outcome       string `json:"outcome"`
	Patient       struct {
		LastName     string  `json:"last_name"`
		FirstName    string  `json:"first_name"`
		BirthDate    string  `json:"birth_date"`
		DeathDate    string  `json:"death_date"`
		Address      Address `json:"address"`
		Language     string  `json:"language"`
		Email        string  `json:"email"`
		EmailConsent bool    `json:"email_consent"`
		Phone        string  `json:"phone"`
		TextConsent  bool    `json:"text_consent"`
		GuardianName string  `json:"guardian_name"`
		DoctorCare   *bool   `json:"under_physician_care"`
		// Why the patient has Medicare: age, disability or esrd (kidney failure).
		MedicareBasis string `json:"medicare_basis"`
		ESRDStart     string `json:"esrd_medicare_start"`
	} `json:"patient"`
	Call struct {
		ImmediateResponse *bool `json:"immediate_response"`
		Repetitive        *bool `json:"repetitive"`
		ALSNeeded         *bool `json:"als_assessment_needed_by_call"`
	} `json:"call"`
	Crew []struct {
		Name  string `json:"name"`
		Level string `json:"level"`
	} `json:"crew"`
	Care struct {
		ALSAssessmentBy string `json:"als_assessment_by"`
		Procedures      []struct {
			Name   string `json:"name"`
			DoneBy string `json:"done_by"`
		} `json:"procedures"`
		Medications []struct {
			Name             string `json:"name"`
			Administrations  int    `json:"administrations"`
			Route            string `json:"route"`
			FullProtocolDose *bool  `json:"full_protocol_dose"`
			DoneBy           string `json:"done_by"`
		} `json:"medications"`
		SpecialtyCare json.RawMessage `json:"specialty_care"`
	} `json:"care"`
	Origin      Place  `json:"origin"`
	Destination Place  `json:"destination"`
	Nearest     *bool  `json:"nearest_appropriate"`
	Lacked      string `json:"service_first_hospital_lacked"` // why a patient was moved from one hospital to another
	Mileage     struct {
		Pickup  json.Number `json:"odometer_at_pickup"`
		Dropoff json.Number `json:"odometer_at_destination"`
		Charted json.Number `json:"charted_miles"`
	} `json:"mileage"`
	Necessity struct {
		Reason string `json:"why_other_transport_unsafe"`
	} `json:"necessity"`
	PCS *struct {
		SignerName     string `json:"signer_name"`
		SignerRole     string `json:"signer_role"`
		SignerEmployer string `json:"signer_employer"`
		KnowsPatient   *bool  `json:"signer_knows_patient"`
		NoPhysician    *bool  `json:"attending_physician_could_not_sign"`
		SignedDate     string `json:"signed_date"`
		SignedTime     string `json:"signed_time"`
		Certifies      *bool  `json:"certifies_necessity"`
	} `json:"pcs"`
	Signature *struct {
		Kind              string `json:"kind"`
		SignedDate        string `json:"signed_date"`
		Authorizes        *bool  `json:"authorizes_billing"`
		WhyNot            string `json:"why_patient_could_not_sign"`
		CrewMember        string `json:"crew_member"`
		CrewStatementDate string `json:"crew_statement_date"`
		NobodyElse        *bool  `json:"nobody_else_could_sign"`
		ReceivingFacility string `json:"receiving_facility"`
		ReceivedDate      string `json:"received_date"`
		ReceivedTime      string `json:"received_time"`
		FacilityProof     string `json:"facility_proof"`
		FacilityProofDate string `json:"facility_proof_date"`
	} `json:"signature"`
	Authorizations  []Auth  `json:"authorizations"`
	Payers          []Payer `json:"payers"`
	PayerOrderProof string  `json:"payer_order_proof"`

	// Only a person or core itself adds these. They live in fixes.
	Level           string `json:"core_level"`             // a code a person chose
	SeparateTrip    bool   `json:"core_separate_trip"`     // a person said it is not a duplicate
	OutcomeOK       bool   `json:"core_outcome_ok"`        // a person said a trip where the patient died may be billed
	MilesOK         bool   `json:"core_miles_ok"`          // a person settled the mileage
	NearestOK       bool   `json:"core_nearest_ok"`        // a person entered the miles Medicare pays
	FileAnyway      bool   `json:"core_file_anyway"`       // a person knows why a late claim is still good
	SelfPay         bool   `json:"core_self_pay"`          // nobody found coverage
	SignatureOnFile bool   `json:"core_signature_on_file"` // a person has the paper
	PCSOnFile       bool   `json:"core_pcs_on_file"`
}

type Address struct {
	Street string `json:"street"`
	City   string `json:"city"`
	State  string `json:"state"`
	Zip    string `json:"zip"`
}

type Place struct {
	Kind    string  `json:"kind"`
	Name    string  `json:"name"`
	Address Address `json:"address"`
}

type Auth struct {
	Kind      string `json:"kind"` // payer kind
	Number    string `json:"number"`
	Decision  string `json:"decision"` // approved, denied
	ValidFrom string `json:"valid_from,omitempty"`
	ValidTo   string `json:"valid_to,omitempty"`
}

type Payer struct {
	Kind           string     `json:"kind"`
	Name           string     `json:"name"`
	PayerID        string     `json:"office_ally_payer_id"`
	MemberID       string     `json:"member_id"`
	GroupNumber    string     `json:"group_number,omitempty"`
	Active         *bool      `json:"active_on_date_of_service,omitempty"`
	QMB            bool       `json:"qmb_only,omitempty"`
	TexasPlan      *bool      `json:"texas_medicaid_plan,omitempty"` // other_medicaid: a health plan runs this Texas Medicaid or CHIP
	TexasRegulated *bool      `json:"texas_regulated_plan,omitempty"`
	InNetwork      *bool      `json:"in_network,omitempty"`
	AddedDate      string     `json:"eligibility_added_date,omitempty"` // when Medicaid was given after the trip
	Contract       *Terms     `json:"contract,omitempty"`
	GroupPlan      *GroupPlan `json:"group_plan,omitempty"`
}

// Terms is what the agency's contract with a plan says. It never overrules
// Medicare or Texas Medicaid, whose terms are law.
type Terms struct {
	Source          string `json:"source"`
	FilingLimitDays *int   `json:"filing_limit_days,omitempty"`
	AuthNonEmerg    *bool  `json:"authorization_for_non_emergency,omitempty"`
	PCSNonEmerg     *bool  `json:"pcs_for_non_emergency,omitempty"`
}

// terms gives the contract, if there is one that says where it comes from.
func (p *Payer) terms() Terms {
	if p.Contract == nil || strings.TrimSpace(p.Contract.Source) == "" || oneOf(p.Kind, Medicare, TexasMedicaid) {
		return Terms{}
	}
	return *p.Contract
}

func (p Payer) key() string { return p.Kind + ":" + strings.ToUpper(strings.TrimSpace(p.MemberID)) }
func (p Payer) medicaid() bool {
	return p.Kind == TexasMedicaid || p.Kind == OtherMedicaid
}

// Line is one charge on a claim.
type Line struct {
	Code        string `json:"code"`
	Modifiers   string `json:"modifiers"`
	Description string `json:"description"`
	Spanish     string `json:"description_es"`
	Quantity    string `json:"quantity"` // text, because miles have tenths
	ChargeCents int64  `json:"charge_cents"`
}

// State is where the work on a trip stands.
type State struct {
	Payer         int             `json:"payer"`                     // which payer is billed now
	Checked       []string        `json:"checked,omitempty"`         // payers already found active, by key
	Searched      bool            `json:"searched,omitempty"`        // looked for unknown coverage
	AskedPapers   []string        `json:"asked_papers,omitempty"`    // papers we asked for
	AskedOn       string          `json:"asked_on,omitempty"`        // when
	AuthAskedOn   string          `json:"auth_asked_on,omitempty"`   // when we first asked for authorization
	Lines         []Line          `json:"lines,omitempty"`           // the coded trip
	ClaimID       string          `json:"claim_id,omitempty"`        // the claim being worked
	Replaces      string          `json:"replaces,omitempty"`        // the next claim corrects this one
	Appeals       int             `json:"appeals,omitempty"`         // appeals written for this claim
	AppealWords   string          `json:"appeal_words,omitempty"`    // the letter
	LostSeen      int             `json:"lost_seen,omitempty"`       // tries the clearinghouse lost that a person was told about
	AppealReady   bool            `json:"appeal_ready,omitempty"`    // waiting to go out
	WaitUntil     string          `json:"wait_until,omitempty"`      // a person chose to wait for the payer
	Balances      int             `json:"balances,omitempty"`        // balances made for patient billing
	Balance       *PatientBalance `json:"balance,omitempty"`         // the one on its way, kept word for word so a retry is the same message
	BalanceSent   bool            `json:"balance_sent,omitempty"`    // the latest one was taken
	RefileEventID string          `json:"refile_event_id,omitempty"` // patient billing asked for this claim
	CheckChart    bool            `json:"check_chart,omitempty"`     // the chart changed while the claim was out
	KnownPayers   int             `json:"known_payers,omitempty"`
	Second        *ClaimAnswer    `json:"second,omitempty"`       // an answer nobody waited for, until a person says what to do
	Forwarded     string          `json:"forwarded,omitempty"`    // the claim its payer passed on to ForwardedTo
	ForwardedTo   string          `json:"forwarded_to,omitempty"` // the next payer, by key
}

// Trip is one trip while it is being worked on.
type Trip struct {
	ID, Stage, Status, Outcome string
	Raw                        map[string]json.RawMessage // chart as sent
	Fixes                      map[string]json.RawMessage
	Chart                      Chart // chart with fixes laid over it
	State                      State
	ChartHash                  []byte
	PersonKey, Name            string
	ServiceDate                time.Time
	NextAt                     time.Time
	Attempts, Dropped          int
	Token                      int64
	Leased                     bool
	StageSince                 time.Time
}

func (tr *Trip) overlay() error {
	m := maps.Clone(tr.Raw)
	maps.Copy(m, tr.Fixes)
	j, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tr.Chart = Chart{}
	return json.Unmarshal(j, &tr.Chart)
}

// fix lays a value over one top-level part of the chart.
func (tr *Trip) fix(key string, v any) error {
	j, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if tr.Fixes == nil {
		tr.Fixes = map[string]json.RawMessage{}
	}
	tr.Fixes[key] = j
	return tr.overlay()
}

func (tr *Trip) payer() *Payer {
	if tr.State.Payer < len(tr.Chart.Payers) {
		return &tr.Chart.Payers[tr.State.Payer]
	}
	return nil
}

const tripColumns = `trip_id, stage, status, outcome, chart, fixes, state, chart_hash, person_key, patient_name,
	date_of_service, next_at, attempts, dropped, lease_token, lease_until > clock_timestamp(), stage_since`

func scanTrip(row pgx.Row) (*Trip, error) {
	tr := &Trip{}
	var chart, fixes, state []byte
	err := row.Scan(&tr.ID, &tr.Stage, &tr.Status, &tr.Outcome, &chart, &fixes, &state, &tr.ChartHash, &tr.PersonKey, &tr.Name,
		&tr.ServiceDate, &tr.NextAt, &tr.Attempts, &tr.Dropped, &tr.Token, &tr.Leased, &tr.StageSince)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("trip")
	}
	if err != nil {
		return nil, err
	}
	if err := errors.Join(json.Unmarshal(chart, &tr.Raw), json.Unmarshal(fixes, &tr.Fixes), json.Unmarshal(state, &tr.State)); err != nil {
		return nil, err
	}
	return tr, tr.overlay()
}

// Trip loads a trip and locks it until the transaction ends.
func (t *Tx) Trip(id string) (*Trip, error) {
	return scanTrip(t.QueryRow(t.ctx, "SELECT "+tripColumns+" FROM trips WHERE agency_id=$1 AND trip_id=$2 FOR UPDATE", t.Agency.ID, id))
}

func (t *Tx) save(tr *Trip) error {
	fixes, err1 := json.Marshal(tr.Fixes)
	state, err2 := json.Marshal(tr.State)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	return t.exec(`UPDATE trips SET stage=$3, status=$4, outcome=$5, fixes=$6, state=$7, next_at=$8, attempts=$9, dropped=$10,
		lease_token=lease_token+1, lease_until='-infinity', stage_since=$11 WHERE agency_id=$1 AND trip_id=$2`,
		t.Agency.ID, tr.ID, tr.Stage, tr.Status, tr.Outcome, fixes, state, tr.NextAt, tr.Attempts, tr.Dropped, tr.StageSince)
}

// Claim is one claim to one payer.
type Claim struct {
	ID, TripID, PayerKey           string
	Payer                          Payer
	Frequency, Replaces            string
	Lines                          []Line
	Charge                         int64
	Status, PayerRef               string
	CreatedOn                      time.Time
	SentOn, AnsweredOn             *time.Time
	Paid, Adjustment               int64
	Deductible, Coinsurance, Copay int64
	DenialReason, DenialText       string
	Forwarded                      bool   // its payer passed it on to the next one
	ForwardedFrom                  string // the claim whose payer sent this one, instead of us
}

func (t *Tx) claims(trip string) ([]Claim, error) {
	rows, err := t.Query(t.ctx, `SELECT claim_id, trip_id, payer_key, payer, frequency, replaces, lines, charge_cents, status, payer_ref,
		created_on, sent_on, answered_on, paid_cents, adjustment_cents, deductible_cents, coinsurance_cents, copay_cents, denial_reason, denial_text,
		forwarded, forwarded_from FROM claims WHERE agency_id=$1 AND trip_id=$2 ORDER BY created_on, made`, t.Agency.ID, trip)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (c Claim, err error) {
		var payer, lines []byte
		if err = r.Scan(&c.ID, &c.TripID, &c.PayerKey, &payer, &c.Frequency, &c.Replaces, &lines, &c.Charge, &c.Status, &c.PayerRef,
			&c.CreatedOn, &c.SentOn, &c.AnsweredOn, &c.Paid, &c.Adjustment, &c.Deductible, &c.Coinsurance, &c.Copay, &c.DenialReason, &c.DenialText, &c.Forwarded, &c.ForwardedFrom); err != nil {
			return
		}
		return c, errors.Join(json.Unmarshal(payer, &c.Payer), json.Unmarshal(lines, &c.Lines))
	})
}

func (t *Tx) claim(tr *Trip, id string) (*Claim, error) {
	all, err := t.claims(tr.ID)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == id {
			return &all[i], nil
		}
	}
	return nil, notFound("claim")
}

// tenths reads miles in tenths, rounding any part of a tenth up.
func tenths(n json.Number) (int64, bool) {
	t, ok := thousandths(n)
	return upToTenth(t), ok
}

func thousandths(n json.Number) (int64, bool) {
	if n == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil || f < 0 || f > 1e7 {
		return 0, false
	}
	return int64(math.Round(f * 1000)), true
}

func upToTenth(thousandths int64) int64 { return (thousandths + 99) / 100 }

// miles gives the loaded miles in tenths: what the odometer shows, or what the
// crew charted. n is 0 when there are none or the two disagree.
func (c *Chart) miles() (n int64, why string) {
	charted, haveC := tenths(c.Mileage.Charted)
	a, haveA := thousandths(c.Mileage.Pickup)
	b, haveB := thousandths(c.Mileage.Dropoff)
	haveC = haveC && charted > 0
	switch {
	case haveC && (c.MilesOK || !haveA || !haveB):
		return charted, ""
	case haveA && haveB && b <= a:
		return 0, "The odometer at the destination is not higher than at pickup. Ask the crew."
	case haveA && haveB && haveC && charted != upToTenth(b-a):
		return 0, "The crew charted " + miles(charted) + " miles but the odometer shows " + miles(upToTenth(b-a)) + ". Ask them which is right."
	case haveA && haveB:
		return upToTenth(b - a), ""
	}
	return 0, "There are no miles on the chart."
}

func miles(tenths int64) string {
	sign := ""
	if tenths < 0 {
		sign, tenths = "-", -tenths
	}
	return sign + strconv.FormatInt(tenths/10, 10) + "." + strconv.FormatInt(tenths%10, 10)
}

func isTrue(b *bool) bool { return b != nil && *b }
func ptr[T any](v T) *T   { return &v }

func personKey(last, first, birth string) string {
	n := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }
	return n(last) + "|" + n(first) + "|" + birth
}

// canonical gives the same hash for the same chart, whatever the order of its
// fields or its spacing.
func canonical(raw []byte) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	j, err := json.Marshal(v)
	return hash(string(j)), err
}
