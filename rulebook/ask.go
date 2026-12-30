package rulebook

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Request is one question about one trip.
type Request struct {
	Question string `json:"question"`
	Payer    string `json:"payer"` // medicare, texas_medicaid or an agency's own payer_id
	AgencyID string `json:"agency_id,omitempty"`
	TripID   string `json:"trip_id,omitempty"`
	ClaimID  string `json:"claim_id,omitempty"`
	TripDate Date   `json:"trip_date"`
	RuleID   string `json:"rule_id,omitempty"` // for the question "rule"
	Trip     Trip   `json:"trip"`
}

// Trip holds the recorded facts. A pointer is used wherever "nobody wrote it
// down" must stay different from "no".
type Trip struct {
	Vehicle            string           `json:"vehicle,omitempty"`
	HCPCS              string           `json:"hcpcs,omitempty"`
	EmergencyResponse  *bool            `json:"emergency_response,omitempty"`
	EmergencyCondition *bool            `json:"emergency_condition,omitempty"`
	ALSAssessment      *bool            `json:"als_assessment,omitempty"`
	ALSIntervention    *bool            `json:"als_intervention,omitempty"`
	IVMedicationDoses  *int             `json:"iv_medication_doses,omitempty"`
	ALS2Procedures     *[]string        `json:"als2_procedures,omitempty"`
	SpecialtyCare      *bool            `json:"specialty_care,omitempty"`
	PatientDied        string           `json:"patient_died,omitempty"`
	Origin             string           `json:"origin,omitempty"`
	Destination        string           `json:"destination,omitempty"`
	NearestAppropriate *bool            `json:"nearest_appropriate,omitempty"`
	MilesToNearest     *Miles           `json:"miles_to_nearest,omitempty"`
	LoadedMiles        *Miles           `json:"loaded_miles,omitempty"`
	PatientsHome       *bool            `json:"home_is_patients,omitempty"`
	ESRD               *bool            `json:"esrd,omitempty"`
	NotAvailableAtSNF  *bool            `json:"service_not_available_at_snf,omitempty"`
	SNFPartAStay       *bool            `json:"snf_part_a_stay,omitempty"`
	HospitalInpatient  *bool            `json:"hospital_inpatient,omitempty"`
	PatientsOnBoard    int              `json:"patients_on_board,omitempty"`
	AllTexasMedicaid   *bool            `json:"all_patients_texas_medicaid,omitempty"`
	PickupZip          string           `json:"pickup_zip,omitempty"`
	ChargesCents       map[string]int64 `json:"charges_cents,omitempty"`
	Supplies           map[string]int   `json:"supplies,omitempty"`
	CMSDataPenalty     *bool            `json:"cms_data_penalty,omitempty"`
	InstitutionBased   *bool            `json:"institution_based,omitempty"`
	UnderArrangement   *bool            `json:"under_arrangement,omitempty"`
	Repetitive         *bool            `json:"repetitive,omitempty"`
	RoundTripNumber    int              `json:"round_trip_number,omitempty"`
	FacilityResident   *bool            `json:"facility_resident,omitempty"`
	UnderPhysicianCare *bool            `json:"under_physician_care,omitempty"`
	PCS                *PCS             `json:"pcs,omitempty"`
	PCSAttempts        *bool            `json:"pcs_attempts_documented,omitempty"`
	Signature          *Signature       `json:"signature,omitempty"`
	Authorization      *Authorization   `json:"authorization,omitempty"`
	QMBOnly            *bool            `json:"qmb_only,omitempty"`
	OutOfStateTrip     *bool            `json:"out_of_state_trip,omitempty"`
	OutOfStateProvider *bool            `json:"out_of_state_provider,omitempty"`
	ProviderNearTexas  *bool            `json:"provider_near_texas_border,omitempty"`
	PaperClaim         *bool            `json:"paper_claim,omitempty"`
	SubmitDate         Date             `json:"submit_date,omitempty"`
	AppealLevel        string           `json:"appeal_level,omitempty"`
	NoticeDate         Date             `json:"notice_date,omitempty"`
	ReceivedDate       Date             `json:"received_date,omitempty"`
	AmountInDispute    int64            `json:"amount_in_dispute_cents,omitempty"`
	MedicareDecision   Date             `json:"medicare_decision_date,omitempty"`
	OtherPayerDecision Date             `json:"other_payer_decision_date,omitempty"`
	EligibilityAdded   Date             `json:"eligibility_added_date,omitempty"`
}

type PCS struct {
	SignerRole string `json:"signer_role"`
	SignedDate Date   `json:"signed_date"`
}

type Signature struct {
	Signer              string `json:"signer"`
	PatientCannotSign   *bool  `json:"patient_cannot_sign,omitempty"`
	CrewStatement       *bool  `json:"crew_statement,omitempty"`
	NobodyElseCouldSign *bool  `json:"nobody_else_could_sign,omitempty"`
	TripDetailsKept     *bool  `json:"trip_details_kept,omitempty"`
	FacilityProof       string `json:"facility_proof,omitempty"`
	ProviderSigned      *bool  `json:"provider_signed,omitempty"`
}

type Authorization struct {
	Number        string `json:"number,omitempty"`
	Decision      string `json:"decision,omitempty"`
	Kind          string `json:"kind,omitempty"`
	RequestedDate Date   `json:"requested_date,omitempty"`
	SignerRole    string `json:"signer_role,omitempty"`
	SignedDate    Date   `json:"signed_date,omitempty"`
	ValidFrom     Date   `json:"valid_from,omitempty"`
	ValidTo       Date   `json:"valid_to,omitempty"`
}

const (
	Answered    = "answered"     // every rule is confirmed and every fact is there
	NeedsPerson = "needs_person" // a fact is missing or a person must judge
	Refused     = "refused"      // no confirmed rule covers this
)

// Answer always says which rule versions it used. Only act on it without a
// person when Automatic is true.
type Answer struct {
	Question    string             `json:"question"`
	Payer       string             `json:"payer"`
	AgencyID    string             `json:"agency_id,omitempty"`
	TripID      string             `json:"trip_id,omitempty"`
	ClaimID     string             `json:"claim_id,omitempty"`
	TripDate    Date               `json:"trip_date"`
	BookVersion string             `json:"book_version"`
	Status      string             `json:"status"`
	Automatic   bool               `json:"automatic"`
	Result      map[string]any     `json:"result"`
	Why         []string           `json:"why"`
	Missing     []string           `json:"missing"`
	Rules       []UsedRule         `json:"rules"`
	Contract    *UsedContract      `json:"contract,omitempty"`
	Parts       map[string]*Answer `json:"parts,omitempty"`
}

type UsedRule struct {
	Version   string `json:"version"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	StartDate Date   `json:"start_date"`
	EndDate   Date   `json:"end_date"`
	EndBasis  string `json:"end_basis"`
	Source    string `json:"source"`
	URL       string `json:"url"`
}

type stop struct{} // ends one question early; see run

type asker struct {
	b *Book
	q Request
	t *Trip
	a *Answer
}

var claimParts = []string{"level", "mileage", "modifiers", "destination", "pcs", "signature", "prior_auth", "filing_deadline", "price"}

// Ask answers one question.
func (b *Book) Ask(q Request) *Answer {
	a := &Answer{Question: q.Question, Payer: q.Payer, AgencyID: q.AgencyID, TripID: q.TripID, ClaimID: q.ClaimID, TripDate: q.TripDate,
		BookVersion: b.version, Status: Answered, Result: map[string]any{}, Why: []string{}, Missing: []string{}, Rules: []UsedRule{}}
	x := &asker{b: b, q: q, t: &q.Trip, a: a}
	x.run()
	a.Automatic = a.Status == Answered
	return a
}

func (x *asker) run() {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(stop); !ok {
				panic(r)
			}
		}
	}()
	if x.q.TripDate == "" {
		x.need(false, "trip_date")
		x.halt()
	}
	if x.q.Question == "claim" {
		x.claim()
		return
	}
	if x.q.Question == "rule" {
		r := x.use(x.q.RuleID)
		x.a.Result = map[string]any{"rule_id": r.RuleID, "title": r.Title, "statement": r.Statement, "params": r.Params}
		return
	}
	var ask func()
	switch x.q.Payer {
	case Medicare:
		ask = map[string]func(){"level": func() { x.medicareLevel() }, "mileage": func() { x.medicareMileage() }, "modifiers": x.medicareModifiers,
			"destination": x.medicareDestination, "pcs": x.medicarePCS, "signature": x.medicareSignature, "prior_auth": x.medicarePriorAuth,
			"filing_deadline": x.medicareFiling, "appeal_deadline": x.medicareAppeal, "price": x.medicarePrice}[x.q.Question]
	case TexasMedicaid:
		ask = map[string]func(){"level": func() { x.texasLevel() }, "mileage": func() { x.texasMileage() }, "modifiers": x.texasModifiers,
			"destination": x.texasDestination, "pcs": x.texasPCS, "signature": x.texasSignature, "prior_auth": x.texasPriorAuth,
			"filing_deadline": x.texasFiling, "appeal_deadline": x.texasAppeal, "price": x.texasPrice}[x.q.Question]
	default:
		x.contract()
		return
	}
	if ask == nil {
		x.refuse(fmt.Sprintf("%q is not a question this rulebook answers.", x.q.Question))
	}
	ask()
}

func (x *asker) refuse(why string) {
	x.a.Status = Refused
	x.a.Result = map[string]any{}
	x.say(why)
	panic(stop{})
}

// person marks the answer as needing someone, and carries on so that the
// answer shows as much as is known.
func (x *asker) person(why string) {
	if x.a.Status == Answered {
		x.a.Status = NeedsPerson
	}
	x.say(why)
}

func (x *asker) say(why string) {
	if !slices.Contains(x.a.Why, why) {
		x.a.Why = append(x.a.Why, why)
	}
}

// need records a missing fact. halt then stops if any fact was missing.
func (x *asker) need(known bool, field string) {
	if !known && !slices.Contains(x.a.Missing, field) {
		x.a.Missing = append(x.a.Missing, field)
	}
}

func (x *asker) halt() {
	if len(x.a.Missing) > 0 {
		x.person("The record does not have: " + strings.Join(x.a.Missing, ", ") + ".")
		panic(stop{})
	}
}

// find returns the version in force on a date, or nil.
func (b *Book) find(id string, on Date) *Rule {
	for _, r := range b.rules[id] {
		if r.covers(on) {
			return r
		}
	}
	return nil
}

func (x *asker) use(id string) *Rule { return x.useOn(id, x.q.TripDate) }

func (x *asker) useOn(id string, on Date) *Rule {
	r := x.b.find(id, on)
	if r == nil {
		x.refuse(fmt.Sprintf("No rule %q is recorded for %s. A person must confirm the rule for that date.", id, on))
	}
	x.cite(r)
	if r.Status != Verified {
		x.refuse("The rule \"" + r.Title + "\" is not confirmed for " + string(on) + ": " + r.WhyNot)
	}
	return r
}

func (x *asker) cite(r *Rule) {
	for _, u := range x.a.Rules {
		if u.Version == r.Version() {
			return
		}
	}
	c := r.Sources[0]
	s := x.b.sources[c.SourceID]
	x.a.Rules = append(x.a.Rules, UsedRule{Version: r.Version(), Title: r.Title, Status: r.Status, StartDate: r.StartDate, EndDate: r.EndDate, EndBasis: r.EndBasis, Source: s.Title + ", " + c.Section, URL: s.URL})
}

// claim asks everything needed to file one claim and joins the answers.
func (x *asker) claim() {
	x.a.Parts = map[string]*Answer{}
	rank := map[string]int{Answered: 0, NeedsPerson: 1, Refused: 2}
	q := x.q
	for _, part := range claimParts {
		q.Question = part
		a := x.b.Ask(q)
		if part == "level" && a.Status == Answered {
			code, _ := a.Result["hcpcs"].(string)
			if q.Trip.HCPCS != "" && q.Trip.HCPCS != code {
				a.Status, a.Automatic = NeedsPerson, false
				a.Why = append(a.Why, "The claim says "+q.Trip.HCPCS+" but the record supports "+orNone(code)+".")
			}
			q.Trip.HCPCS = code
		}
		x.a.Parts[part] = a
		if rank[a.Status] > rank[x.a.Status] {
			x.a.Status = a.Status
		}
		for _, w := range a.Why {
			if a.Status != Answered {
				x.say(part + ": " + w)
			}
		}
		for _, m := range a.Missing {
			x.need(false, m)
		}
		for _, u := range a.Rules {
			if !slices.ContainsFunc(x.a.Rules, func(v UsedRule) bool { return v.Version == u.Version }) {
				x.a.Rules = append(x.a.Rules, u)
			}
		}
		if a.Contract != nil {
			x.a.Contract = a.Contract
		}
		if a.Result["billable"] == false {
			x.a.Result["billable"] = false
			x.say(strings.Join(a.Why, " "))
			return
		}
	}
	for name, from := range map[string][2]string{"hcpcs": {"level", "hcpcs"}, "miles": {"mileage", "units"}, "modifiers": {"modifiers", "modifiers"},
		"file_by": {"filing_deadline", "due"}, "allowed_cents": {"price", "allowed_cents"}} {
		if v, ok := x.a.Parts[from[0]].Result[from[1]]; ok {
			x.a.Result[name] = v
		}
	}
}

func orNone(s string) string {
	if s == "" {
		return "no code"
	}
	return s
}

// plain turns an answer into the maps and numbers its JSON would hold.
func plain(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out any
	json.Unmarshal(raw, &out)
	return out
}
